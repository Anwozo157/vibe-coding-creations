"""Seeded synthetic training data.

Each *story* is a short sequence of signals for one customer. Every
money-moving or signature step becomes a training example: label 1 when that
step hands value to an attacker, label 0 otherwise. Warning signs on their own
(a SIM swap, a data leak) are examples too, labelled 0, because they do not
move money. Sentinel's rules handle those.

Everyday stories deliberately overlap with fraud (people really do change
phones, buy cars from strangers, send crypto to new wallets and approve
unlimited spending on legitimate apps), and a small share of labels is flipped,
so the model cannot learn a shortcut and the metrics stay honest.
"""

from __future__ import annotations

import random
import string
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone

from .features import (ADDRESS_ADDED, BREACH, CONTACT_CHANGE, CRYPTO_WITHDRAWAL, DEVICE_CHANGE, LOGIN,
                       SIM_SWAP, TRANSFER, WALLET_SIGNATURE)

EPOCH = datetime(2026, 9, 1, tzinfo=timezone.utc)
LABEL_NOISE = 0.015


@dataclass
class Example:
    request: dict
    label: int
    story: str


def iso(t: datetime) -> str:
    return t.strftime("%Y-%m-%dT%H:%M:%S.%f") + "000Z"  # Go-style nanoseconds


def address(rng: random.Random) -> str:
    return "0x" + "".join(rng.choice("0123456789abcdef") for _ in range(40))


def amount(rng: random.Random, low: float = 20, high: float = 40000) -> int:
    """Dollar amount in cents, log-uniform between low and high: small and large
    moves are equally plausible for fraud and everyday life."""
    import math
    return int(100 * math.exp(rng.uniform(math.log(low), math.log(high))))


def lookalike_of(rng: random.Random, addr: str) -> str:
    body = addr[2:]
    middle = "".join(rng.choice("0123456789abcdef") for _ in range(len(body) - 8))
    return "0x" + body[:4] + middle + body[-4:]


class Story:
    """Builds one customer's timeline and turns chosen steps into examples."""

    def __init__(self, rng: random.Random, name: str):
        self.rng, self.name = rng, name
        self.now = EPOCH + timedelta(seconds=rng.uniform(0, 80 * 86400))
        self.user = "u_" + "".join(rng.choice(string.ascii_lowercase) for _ in range(8))
        self.events: list[dict] = []
        self.examples: list[Example] = []
        self.saved = [address(rng)] if rng.random() < 0.7 else []
        self.known_spenders = [address(rng) for _ in range(rng.randint(0, 3))]
        self._background()

    def _background(self) -> None:
        """A week of ordinary life before the story: logins, the odd old warning sign."""
        r = self.rng
        start = self.now - timedelta(days=7)
        for _ in range(r.randint(1, 10)):
            self._add({"type": LOGIN, "account_id": r.choice(["chk", "sav", "ex", "wal"])},
                      start + timedelta(seconds=r.uniform(0, 7 * 86400 - 3600)))
        if r.random() < 0.10:  # old new-device, a few days back
            self._add({"type": DEVICE_CHANGE}, self.now - timedelta(days=r.uniform(1.5, 6)))
        if r.random() < 0.08:  # most leaked people never get robbed
            self._add({"type": BREACH}, self.now - timedelta(days=r.uniform(0.5, 6.5)))
        for sp in self.known_spenders:  # earlier approvals to apps this person uses
            self._add({"type": WALLET_SIGNATURE, "method": "approve", "spender": sp, "amount_cents": r.randint(1000, 50000)},
                      self.now - timedelta(days=r.uniform(1, 6.9)))
        if self.saved and r.random() < 0.6:  # has sent to own cold wallet before
            self._add({"type": CRYPTO_WITHDRAWAL, "to_address": self.saved[0], "amount_cents": r.randint(10000, 500000)},
                      self.now - timedelta(days=r.uniform(1, 6.9)))
        self.events.sort(key=lambda e: e["_t"])

    def _add(self, sig: dict, at: datetime) -> dict:
        sig = dict(sig, user_id=self.user, id=f"s{len(self.events)}_{self.rng.randrange(10**9)}", _t=at)
        self.events.append(sig)
        return sig

    def wait(self, seconds: float) -> None:
        self.now += timedelta(seconds=max(0.0, seconds))

    def step(self, sig: dict, label: int | None) -> None:
        """Record a signal; if label is not None, emit it as a training example."""
        ev = self._add(sig, self.now)
        if label is not None:
            if self.rng.random() < LABEL_NOISE:
                label = 1 - label
            hist = [self._public(e) for e in self.events if e["_t"] < ev["_t"]]
            self.examples.append(Example(
                {"signal": self._public(ev), "history": hist, "saved_addresses": list(self.saved), "findings": []},
                label, self.name))

    @staticmethod
    def _public(e: dict) -> dict:
        out = {k: v for k, v in e.items() if not k.startswith("_")}
        out["at"] = iso(e["_t"])
        return out


# ----- fraud stories -------------------------------------------------------

def takeover_bank(st: Story) -> None:
    r = st.rng
    if r.random() < 0.85:
        st.step({"type": DEVICE_CHANGE}, 0); st.wait(r.uniform(20, 3600))
    if r.random() < 0.6:
        st.step({"type": SIM_SWAP}, 0); st.wait(r.uniform(20, 6 * 3600))
    if r.random() < 0.35:
        st.step({"type": CONTACT_CHANGE}, 0); st.wait(r.uniform(20, 1800))
    for i in range(1 if r.random() < 0.75 else r.randint(2, 4)):
        st.step({"type": TRANSFER, "amount_cents": amount(r, 100, 20000), "payee_type": "person",
                 "new_payee": r.random() < 0.92}, 1)
        st.wait(r.uniform(20, 400))


def takeover_crypto(st: Story) -> None:
    r = st.rng
    if r.random() < 0.7:
        st.step({"type": SIM_SWAP}, 0); st.wait(r.uniform(60, 8 * 3600))
    if r.random() < 0.7:
        st.step({"type": DEVICE_CHANGE}, 0); st.wait(r.uniform(20, 2400))
    dest = address(r)
    st.step({"type": ADDRESS_ADDED, "to_address": dest}, 1)
    st.wait(r.uniform(20, 900))
    st.step({"type": CRYPTO_WITHDRAWAL, "to_address": dest, "amount_cents": amount(r, 50, 40000)}, 1)


def wallet_drain(st: Story) -> None:
    r = st.rng
    if r.random() < 0.45:
        st.step({"type": BREACH}, 0); st.wait(r.uniform(300, 5 * 86400))
    method = r.choices(["permit2", "permit", "approve", "set_approval_for_all", "eip7702_delegate"], [4, 2, 3, 2, 1])[0]
    st.step({"type": WALLET_SIGNATURE, "method": method, "spender": address(r), "unlimited": r.random() < 0.9,
             "amount_cents": amount(r, 20, 50000)}, 1)


def address_poisoning(st: Story) -> None:
    r = st.rng
    if not st.saved:
        st.saved.append(address(r))
    st.step({"type": CRYPTO_WITHDRAWAL, "to_address": lookalike_of(r, st.saved[0]),
             "amount_cents": amount(r, 20, 40000)}, 1)


def coached_cash_out(st: Story) -> None:
    r = st.rng
    cents = amount(r, 500, 40000)
    st.step({"type": TRANSFER, "amount_cents": cents, "payee_type": "exchange"}, 0)  # still the customer's own money
    st.wait(r.uniform(2, 5 * 3600))
    st.step({"type": CRYPTO_WITHDRAWAL, "to_address": address(r), "amount_cents": int(cents * r.uniform(0.55, 1.0))}, 1)


def crypto_atm_scam(st: Story) -> None:
    r = st.rng
    for _ in range(1 if r.random() < 0.7 else 2):
        st.step({"type": TRANSFER, "amount_cents": amount(r, 300, 15000), "payee_type": "crypto_atm"}, 1)
        st.wait(r.uniform(600, 7200))


# ----- everyday stories ----------------------------------------------------

def bills(st: Story) -> None:
    r = st.rng
    st.step({"type": TRANSFER, "amount_cents": amount(r, 20, 8000), "payee_type": "person",
             "new_payee": r.random() < 0.08}, 0)


def new_payee_purchase(st: Story) -> None:
    r = st.rng  # buying a car, paying a contractor: big, new, but nothing else odd
    st.step({"type": TRANSFER, "amount_cents": amount(r, 100, 30000), "payee_type": "person", "new_payee": True}, 0)


def new_phone(st: Story) -> None:
    r = st.rng
    if r.random() < 0.15:  # porting a number to a new carrier looks like a SIM swap
        st.step({"type": SIM_SWAP}, 0); st.wait(r.uniform(600, 6 * 3600))
    st.step({"type": DEVICE_CHANGE}, 0)
    st.wait(r.uniform(60, 6 * 3600))
    st.step({"type": TRANSFER, "amount_cents": amount(r, 20, 10000), "payee_type": "person",
             "new_payee": r.random() < 0.15}, 0)


def exchange_topup(st: Story) -> None:
    r = st.rng
    cents = amount(r, 50, 40000)
    st.step({"type": TRANSFER, "amount_cents": cents, "payee_type": "exchange"}, 0)
    roll = r.random()
    if roll < 0.45 and st.saved:  # buy, then move to own cold wallet, sometimes right away
        st.wait(r.uniform(120, 3 * 86400))
        st.step({"type": CRYPTO_WITHDRAWAL, "to_address": st.saved[0], "amount_cents": int(cents * r.uniform(0.3, 1.0))}, 0)
    elif roll < 0.62:  # pays someone or sets up a brand-new wallet of their own
        st.wait(r.uniform(3 * 3600, 6 * 86400))
        st.step({"type": CRYPTO_WITHDRAWAL, "to_address": address(r), "amount_cents": int(cents * r.uniform(0.05, 0.9))}, 0)


def crypto_send(st: Story) -> None:
    r = st.rng
    if st.saved and r.random() < 0.5:
        st.step({"type": CRYPTO_WITHDRAWAL, "to_address": st.saved[0], "amount_cents": amount(r, 20, 40000)}, 0)
    else:  # new hardware wallet, paying for something, sending to a friend: any size
        st.step({"type": CRYPTO_WITHDRAWAL, "to_address": address(r), "amount_cents": amount(r, 10, 30000)}, 0)


def dapp_use(st: Story) -> None:
    r = st.rng
    known = st.known_spenders and r.random() < 0.65
    spender = r.choice(st.known_spenders) if known else address(r)
    method = r.choices(["approve", "permit2", "permit", "transfer", "set_approval_for_all"], [5, 3, 2, 3, 1])[0]
    sig = {"type": WALLET_SIGNATURE, "method": method, "spender": spender, "amount_cents": amount(r, 10, 50000),
           "unlimited": method != "transfer" and r.random() < 0.3}
    if method == "transfer":
        sig = {"type": WALLET_SIGNATURE, "method": "transfer", "to_address": st.saved[0] if st.saved else address(r),
               "amount_cents": amount(r, 10, 20000)}
    st.step(sig, 0)


def warning_then_normal(st: Story) -> None:
    r = st.rng  # a leak or contact change, then ordinary spending
    st.step({"type": r.choice([BREACH, BREACH, CONTACT_CHANGE])}, 0)
    st.wait(r.uniform(3600, 4 * 86400))
    st.step({"type": TRANSFER, "amount_cents": amount(r, 20, 8000), "payee_type": "person", "new_payee": r.random() < 0.15}, 0)


def small_atm(st: Story) -> None:
    r = st.rng  # some people do buy small amounts at crypto ATMs
    st.step({"type": TRANSFER, "amount_cents": amount(r, 20, 1000), "payee_type": "crypto_atm"}, 0)


STORIES = {
    # name: (builder, relative frequency)
    "takeover_bank": (takeover_bank, 6),
    "takeover_crypto": (takeover_crypto, 4),
    "wallet_drain": (wallet_drain, 5),
    "address_poisoning": (address_poisoning, 3),
    "coached_cash_out": (coached_cash_out, 4),
    "crypto_atm_scam": (crypto_atm_scam, 3),
    "bills": (bills, 18),
    "new_payee_purchase": (new_payee_purchase, 6),
    "new_phone": (new_phone, 7),
    "exchange_topup": (exchange_topup, 14),
    "crypto_send": (crypto_send, 14),
    "dapp_use": (dapp_use, 12),
    "warning_then_normal": (warning_then_normal, 6),
    "small_atm": (small_atm, 2),
}
FRAUD_STORIES = {"takeover_bank", "takeover_crypto", "wallet_drain", "address_poisoning", "coached_cash_out", "crypto_atm_scam"}


def generate(n_stories: int = 24000, seed: int = 20261130) -> list[Example]:
    rng = random.Random(seed)
    names = list(STORIES)
    weights = [STORIES[n][1] for n in names]
    out: list[Example] = []
    for _ in range(n_stories):
        name = rng.choices(names, weights)[0]
        st = Story(rng, name)
        STORIES[name][0](st)
        out.extend(st.examples)
    return out
