import pytest

from harborline_scorer.demo_cases import POISONED, SAVED, fraud_cases
from harborline_scorer.features import (FEATURES, INDEX, BadRequest, extract, looks_alike, parse_request, parse_time,
                                        signature_danger)


def test_go_timestamps():
    a = parse_time("2026-11-27T07:14:03.300000123Z")  # Go RFC 3339 with nanoseconds
    b = parse_time("2026-11-27T07:14:03.3Z")
    assert abs(a - b) < 1e-6
    assert parse_time("2026-11-27T02:14:03-05:00") == parse_time("2026-11-27T07:14:03Z")
    with pytest.raises(BadRequest):
        parse_time("yesterday")


def test_lookalike_matches_sentinel_rule():
    assert looks_alike(POISONED, SAVED)
    assert looks_alike(POISONED.upper().replace("0X", "0x"), SAVED)
    assert not looks_alike(SAVED, SAVED)
    assert not looks_alike("0x7a3f9c21", "0x7a3f00009c21")


@pytest.mark.parametrize("method,unlimited,level", [
    ("eip7702_delegate", False, 3), ("set_approval_for_all", False, 2), ("permit2", True, 2),
    ("approve", False, 1), ("transfer", False, 0)])
def test_signature_danger(method, unlimited, level):
    assert signature_danger({"method": method, "unlimited": unlimited}) == level


def test_demo_features():
    x = {name: extract(parse_request(body)) for name, body in fraud_cases().items()}
    t = x["takeover: $4,850 transfer"]
    assert t[INDEX["sim_swap_1h"]] == 1 and t[INDEX["new_device_1h"]] == 1 and t[INDEX["new_payee"]] == 1
    w = x["wallet drain: unlimited permit2"]
    assert w[INDEX["signature_danger"]] == 2 and w[INDEX["spender_new"]] == 1 and w[INDEX["breach_7d"]] == 1
    p = x["wallet drain: look-alike withdrawal"]
    assert p[INDEX["dest_lookalike"]] == 1 and p[INDEX["dest_saved"]] == 0
    s = x["scam: bank → exchange → new wallet"]
    assert s[INDEX["bank_to_exchange_ratio_6h"]] == 1.0 and s[INDEX["dest_new"]] == 1
    # Moving money into your own exchange is not "money leaving" velocity.
    assert s[INDEX["outbound_10m"]] == 0
    assert all(len(v) == len(FEATURES) for v in x.values())


def test_future_history_is_ignored():
    body = {"signal": {"type": "transfer", "at": "2026-11-27T07:00:00Z", "amount_cents": 100},
            "history": [{"type": "sim_swap", "at": "2026-11-27T08:00:00Z"}]}
    assert extract(parse_request(body))[INDEX["sim_swap_24h"]] == 0


@pytest.mark.parametrize("body,msg", [
    ([], "JSON object"), ({"signal": 1}, "'signal'"), ({"signal": {"type": "x"}}, "not known"),
    ({"signal": {"type": "login", "at": "2026-01-01T00:00:00Z"}, "history": "no"}, "'history'"),
    ({"signal": {"type": "transfer", "at": "2026-01-01T00:00:00Z", "amount_cents": -5}}, "non-negative")])
def test_bad_requests(body, msg):
    with pytest.raises(BadRequest, match=msg):
        parse_request(body)
