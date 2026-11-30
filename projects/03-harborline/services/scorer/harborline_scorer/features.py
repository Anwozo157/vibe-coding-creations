"""Turn one Sentinel score request into a fixed-length feature vector.

The same function runs at training time (on synthetic stories) and at serving
time (on Sentinel's JSON), so the two can never drift apart.

Features describe raw behaviour only. Sentinel's rule findings are accepted in
the request but deliberately not used: the model is a second, independent
opinion, not an echo of the rules.
"""

from __future__ import annotations

import math
from dataclasses import dataclass
from datetime import datetime, timezone
from typing import Any

# Signal types Sentinel sends (internal/signal/signal.go).
TRANSFER = "transfer"
CRYPTO_WITHDRAWAL = "crypto_withdrawal"
WALLET_SIGNATURE = "wallet_signature"
ADDRESS_ADDED = "address_added"
SIM_SWAP = "sim_swap"
CONTACT_CHANGE = "contact_change"
DEVICE_CHANGE = "device_change"
BREACH = "breach"
LOGIN = "login"
DURESS = "duress"
KNOWN_TYPES = {TRANSFER, CRYPTO_WITHDRAWAL, WALLET_SIGNATURE, ADDRESS_ADDED, SIM_SWAP,
               CONTACT_CHANGE, DEVICE_CHANGE, BREACH, LOGIN, DURESS}
OUTBOUND = {TRANSFER, CRYPTO_WITHDRAWAL}

MINUTE = 60.0
HOUR = 60 * MINUTE
DAY = 24 * HOUR
WEEK = 7 * DAY
NO_WARNING_MINUTES = WEEK / MINUTE  # "no warning sign this week"

# Order matters: it is the column order the model is trained on.
FEATURES = [
    "type_transfer",
    "type_crypto_withdrawal",
    "type_wallet_signature",
    "type_address_added",
    "type_other",
    "log_amount",            # log10(1 + dollars)
    "payee_exchange",
    "payee_crypto_atm",
    "new_payee",
    "signature_danger",      # 0 none, 1 limited, 2 drain, 3 total access
    "spender_new",           # approving a contract never approved before
    "dest_new",              # sending to an address never sent to before
    "dest_lookalike",        # address imitates a saved one
    "dest_saved",
    "sim_swap_1h",
    "sim_swap_24h",
    "contact_change_24h",
    "new_device_1h",
    "new_device_24h",
    "breach_7d",
    "log_minutes_since_warning",
    "outbound_10m",
    "outbound_1h",
    "bank_to_exchange_ratio_6h",  # $ moved bank -> own exchange in 6 h / this amount (capped at 3)
]
INDEX = {name: i for i, name in enumerate(FEATURES)}


class BadRequest(ValueError):
    """The request cannot be scored; the message is safe to show to the caller."""


def parse_time(value: Any) -> float:
    """Parse Go's RFC 3339 (nanosecond) timestamps to epoch seconds."""
    if isinstance(value, (int, float)):
        return float(value)
    if not isinstance(value, str) or not value:
        raise BadRequest("every signal needs an 'at' timestamp")
    s = value.strip().replace("Z", "+00:00")
    # Python accepts at most 6 fractional digits; Go may send 9.
    if "." in s:
        head, rest = s.split(".", 1)
        frac = "".join(ch for ch in rest if ch.isdigit())
        tz = rest[len(frac):]
        s = f"{head}.{frac[:6]}{tz}"
    try:
        dt = datetime.fromisoformat(s)
    except ValueError as exc:
        raise BadRequest(f"timestamp {value!r} is not RFC 3339") from exc
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return dt.timestamp()


def normalize(addr: str | None) -> str:
    a = (addr or "").strip().lower()
    return a[2:] if a.startswith("0x") else a


def looks_alike(candidate: str | None, known: str | None) -> bool:
    """Same rule as Sentinel's chain.LookAlike: first and last 4 match, rest differs."""
    c, k = normalize(candidate), normalize(known)
    if c == k or len(c) < 12 or len(k) < 12:
        return False
    return c[:4] == k[:4] and c[-4:] == k[-4:]


def signature_danger(sig: dict) -> int:
    """Mirror of Sentinel's chain.Decode danger levels."""
    method = sig.get("method", "")
    if method == "eip7702_delegate":
        return 3
    if method == "set_approval_for_all":
        return 2
    if method in ("permit", "permit2", "approve", "increase_allowance"):
        return 2 if sig.get("unlimited") else 1
    return 0


@dataclass
class Request:
    signal: dict
    history: list
    saved_addresses: list


def parse_request(body: Any) -> Request:
    if not isinstance(body, dict):
        raise BadRequest("request body must be a JSON object")
    sig = body.get("signal")
    if not isinstance(sig, dict):
        raise BadRequest("'signal' must be an object")
    if sig.get("type") not in KNOWN_TYPES:
        raise BadRequest(f"signal type {sig.get('type')!r} is not known")
    history = body.get("history") or []
    saved = body.get("saved_addresses") or []
    if not isinstance(history, list) or not all(isinstance(h, dict) for h in history):
        raise BadRequest("'history' must be a list of signal objects")
    if not isinstance(saved, list) or not all(isinstance(a, str) for a in saved):
        raise BadRequest("'saved_addresses' must be a list of strings")
    amount = sig.get("amount_cents", 0) or 0
    if not isinstance(amount, (int, float)) or amount < 0:
        raise BadRequest("'amount_cents' must be a non-negative number")
    return Request(sig, history, saved)


def extract(req: Request) -> list[float]:
    """Compute the feature vector for one request."""
    s = req.signal
    now = parse_time(s.get("at"))
    t = s.get("type")
    dollars = float(s.get("amount_cents", 0) or 0) / 100.0
    x = [0.0] * len(FEATURES)

    def put(name: str, value: float) -> None:
        x[INDEX[name]] = float(value)

    put("type_transfer", t == TRANSFER)
    put("type_crypto_withdrawal", t == CRYPTO_WITHDRAWAL)
    put("type_wallet_signature", t == WALLET_SIGNATURE)
    put("type_address_added", t == ADDRESS_ADDED)
    put("type_other", t not in (TRANSFER, CRYPTO_WITHDRAWAL, WALLET_SIGNATURE, ADDRESS_ADDED))
    put("log_amount", math.log10(1.0 + dollars))
    put("payee_exchange", s.get("payee_type") == "exchange")
    put("payee_crypto_atm", s.get("payee_type") == "crypto_atm")
    put("new_payee", bool(s.get("new_payee")))

    # Only the past counts. Sentinel sends history before this signal, but be safe.
    past = []
    for h in req.history:
        try:
            ht = parse_time(h.get("at"))
        except BadRequest:
            continue
        if ht <= now and h.get("id") != s.get("id"):
            past.append((now - ht, h))

    if t == WALLET_SIGNATURE:
        put("signature_danger", signature_danger(s))
        spender = normalize(s.get("spender"))
        seen = {normalize(h.get("spender")) for _, h in past if h.get("type") == WALLET_SIGNATURE}
        put("spender_new", bool(spender) and spender not in seen)

    dest = s.get("to_address")
    if dest:
        nd = normalize(dest)
        saved = {normalize(a) for a in req.saved_addresses}
        sent_before = {normalize(h.get("to_address")) for _, h in past
                       if h.get("type") in (CRYPTO_WITHDRAWAL, WALLET_SIGNATURE) and h.get("to_address")}
        put("dest_saved", nd in saved)
        put("dest_lookalike", any(looks_alike(dest, a) for a in req.saved_addresses))
        put("dest_new", nd not in saved and nd not in sent_before)

    def count(kind: str, within: float) -> int:
        return sum(1 for age, h in past if h.get("type") == kind and age <= within)

    put("sim_swap_1h", count(SIM_SWAP, HOUR))
    put("sim_swap_24h", count(SIM_SWAP, DAY))
    put("contact_change_24h", count(CONTACT_CHANGE, DAY))
    put("new_device_1h", count(DEVICE_CHANGE, HOUR))
    put("new_device_24h", count(DEVICE_CHANGE, DAY))
    put("breach_7d", count(BREACH, WEEK))

    warnings = [age for age, h in past if h.get("type") in (SIM_SWAP, CONTACT_CHANGE, DEVICE_CHANGE, BREACH, DURESS)]
    minutes = min(warnings) / MINUTE if warnings else NO_WARNING_MINUTES
    put("log_minutes_since_warning", math.log10(1.0 + min(minutes, NO_WARNING_MINUTES)))

    # Money moved into the customer's own exchange has not left them, so it is
    # not velocity; the cross-rail feature below covers that pattern.
    leaving = [age for age, h in past if h.get("type") in OUTBOUND and h.get("payee_type") != "exchange"]
    put("outbound_10m", sum(1 for age in leaving if age <= 10 * MINUTE))
    put("outbound_1h", sum(1 for age in leaving if age <= HOUR))

    if t == CRYPTO_WITHDRAWAL and dollars > 0:
        topped = sum(float(h.get("amount_cents", 0) or 0) / 100.0 for age, h in past
                     if h.get("type") == TRANSFER and h.get("payee_type") == "exchange" and age <= 6 * HOUR)
        put("bank_to_exchange_ratio_6h", min(3.0, topped / dollars))
    return x
