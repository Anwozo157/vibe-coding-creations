"""The exact situations from the investor demo, built the way Sentinel sends
them, plus everyday controls. Used as quality gates when training and in tests."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone

# Same sample data as sentinel/internal/scenario/scenario.go.
SAVED = "0x7a3F5c1E9b2D4a8F6c0E1b3D5f7A9c2E4b6D9c21"
POISONED = "0x7a3F0d9B2e6C8a1F4b7E3c5A9d2F6e8B1a4C9c21"
DRAINER = "0x3f9A2b7C1d8E4f6A0b5C9e3D7a1F2c8B6d4Ec4e1"
SCAM_WALLET = "0xB41c8e2D6f0A3b9C7e5D1a4F8c2E6b0D3f9A7e55"
T0 = datetime(2026, 11, 27, 7, 14, 0, tzinfo=timezone.utc)


def _iso(t: datetime) -> str:
    return t.strftime("%Y-%m-%dT%H:%M:%S.%f") + "000Z"


class _Timeline:
    def __init__(self):
        self.t = T0
        self.events: list[dict] = []
        for acct, name, rail in [("acct_checking", "Everyday Checking", "bank"), ("acct_savings", "High-Yield Savings", "bank"),
                                 ("acct_visa", "Visa Credit", "bank"), ("acct_exchange", "Crypto Exchange", "exchange"),
                                 ("acct_wallet", "Self-Custody Wallet", "wallet")]:
            self.add({"type": "login", "account_id": acct, "account_name": name, "rail": rail, "device": "iPhone 16"})

    def add(self, sig: dict, after: float = 0.0) -> dict:
        self.t += timedelta(seconds=after)
        sig = dict(sig, id=f"sig_{len(self.events)}", user_id="demo", at=_iso(self.t))
        self.events.append(sig)
        return sig

    def request(self, sig: dict) -> dict:
        hist = [e for e in self.events if e is not sig]
        return {"signal": sig, "history": hist, "findings": [], "saved_addresses": [SAVED]}


def fraud_cases() -> dict[str, dict]:
    out = {}
    tl = _Timeline()
    tl.add({"type": "device_change", "account_id": "acct_checking", "device": "Windows laptop", "location": "Phoenix, AZ"}, 1)
    tl.add({"type": "sim_swap"}, 1.1)
    s = tl.add({"type": "transfer", "account_id": "acct_checking", "amount_cents": 485000, "payee": "J. Doe, Zelle",
                "payee_type": "person", "new_payee": True}, 1.1)
    out["takeover: $4,850 transfer"] = tl.request(s)

    tl = _Timeline()
    tl.add({"type": "breach"}, 1)
    s = tl.add({"type": "wallet_signature", "account_id": "acct_wallet", "method": "permit2", "spender": DRAINER,
                "asset": "USDC", "unlimited": True, "amount_cents": 1825000, "origin": "claim-eth-rewards.xyz"}, 1.3)
    out["wallet drain: unlimited permit2"] = tl.request(s)
    s = tl.add({"type": "crypto_withdrawal", "account_id": "acct_exchange", "amount_cents": 620000, "asset": "USDC",
                "to_address": POISONED}, 3.4)
    out["wallet drain: look-alike withdrawal"] = tl.request(s)

    tl = _Timeline()
    tl.add({"type": "transfer", "account_id": "acct_checking", "amount_cents": 980000, "payee": "Crypto Exchange",
            "payee_type": "exchange"}, 1)
    s = tl.add({"type": "crypto_withdrawal", "account_id": "acct_exchange", "amount_cents": 980000, "asset": "USDT",
                "to_address": SCAM_WALLET}, 1.5)
    out["scam: bank → exchange → new wallet"] = tl.request(s)
    return out


def everyday_cases() -> dict[str, dict]:
    out = {}
    tl = _Timeline()
    s = tl.add({"type": "transfer", "account_id": "acct_checking", "amount_cents": 180000, "payee": "Landlord",
                "payee_type": "person"}, 3600)
    out["rent to a known payee"] = tl.request(s)

    tl = _Timeline()
    s = tl.add({"type": "crypto_withdrawal", "account_id": "acct_exchange", "amount_cents": 300000, "asset": "BTC",
                "to_address": SAVED}, 3600)
    out["send to own cold wallet"] = tl.request(s)

    tl = _Timeline()
    s = tl.add({"type": "transfer", "account_id": "acct_checking", "amount_cents": 200000, "payee": "Crypto Exchange",
                "payee_type": "exchange"}, 3600)
    out["exchange top-up"] = tl.request(s)

    tl = _Timeline()
    tl.add({"type": "device_change", "account_id": "acct_checking", "device": "iPhone 17"}, 3600)
    s = tl.add({"type": "transfer", "account_id": "acct_checking", "amount_cents": 20000, "payee": "Grocer",
                "payee_type": "person"}, 600)
    out["new phone, then groceries"] = tl.request(s)
    return out


def over_escalation_cases() -> dict[str, dict]:
    """Medium on their own: Sentinel only warns. The model must keep each under
    0.70, or it would turn ordinary large payments into alerts."""
    out = {}
    for label, cents in [("$1,500 to a new address", 150000), ("$6,200 to a new address", 620000)]:
        tl = _Timeline()
        s = tl.add({"type": "crypto_withdrawal", "account_id": "acct_exchange", "amount_cents": cents, "asset": "ETH",
                    "to_address": "0x1111222233334444555566667777888899990000"}, 3600)
        out[label + ", nothing else odd"] = tl.request(s)
    tl = _Timeline()
    s = tl.add({"type": "transfer", "account_id": "acct_checking", "amount_cents": 485000, "payee": "Contractor",
                "payee_type": "person", "new_payee": True}, 3600)
    out["$4,850 to a new payee, nothing else odd"] = tl.request(s)
    return out


def lookalike_only_case() -> dict:
    """Address poisoning with no other warning sign: the look-alike alone must carry it."""
    tl = _Timeline()
    s = tl.add({"type": "crypto_withdrawal", "account_id": "acct_exchange", "amount_cents": 620000, "asset": "USDC",
                "to_address": POISONED}, 3600)
    return tl.request(s)
