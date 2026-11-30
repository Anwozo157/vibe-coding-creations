import json
import threading
import urllib.error
import urllib.request
from http.server import ThreadingHTTPServer

import pytest

from harborline_scorer.demo_cases import fraud_cases
from harborline_scorer.server import make_handler


@pytest.fixture(scope="module")
def base(model):
    srv = ThreadingHTTPServer(("127.0.0.1", 0), make_handler(model))
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    yield f"http://127.0.0.1:{srv.server_address[1]}"
    srv.shutdown()


def post(url, body):
    data = body if isinstance(body, bytes) else json.dumps(body).encode()
    req = urllib.request.Request(url, data=data, headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req) as r:
            return r.status, json.loads(r.read())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read())


def test_health_and_model(base):
    with urllib.request.urlopen(base + "/healthz") as r:
        assert json.loads(r.read())["model"] == "hl-gbm-1.0"
    with urllib.request.urlopen(base + "/model") as r:
        info = json.loads(r.read())
    assert info["metrics"]["roc_auc"] > 0.95


def test_score_contract(base):
    code, r = post(base + "/score", fraud_cases()["takeover: $4,850 transfer"])
    assert code == 200 and set(r) >= {"risk", "top_factors", "model"} and 0 <= r["risk"] <= 1
    assert r["risk"] >= 0.8 and len(r["factors"]) >= 1


def test_exact_payload_sentinel_sends(base):
    """Field for field what Go's scoring.HTTP marshals, including extras the model ignores."""
    body = {
        "signal": {"id": "sig_9", "user_id": "demo", "account_id": "acct_exchange", "account_name": "Crypto Exchange",
                   "type": "crypto_withdrawal", "at": "2026-11-27T07:14:05.123456789Z", "amount_cents": 620000,
                   "source": "exchange", "rail": "exchange", "chain": "ethereum", "asset": "USDC",
                   "to_address": "0x7a3F0d9B2e6C8a1F4b7E3c5A9d2F6e8B1a4C9c21"},
        "history": [{"id": "sig_1", "user_id": "demo", "type": "breach", "at": "2026-11-27T07:14:00.5Z", "source": "spycloud"}],
        "findings": [{"rule": "address_poisoning", "severity": "high", "reason": "…"}],
        "saved_addresses": ["0x7a3F5c1E9b2D4a8F6c0E1b3D5f7A9c2E4b6D9c21"],
    }
    code, r = post(base + "/score", body)
    assert code == 200 and r["top_factors"][0] == "lookalike_address"


def test_errors_are_plain(base):
    assert post(base + "/score", b"not json")[0] == 400
    code, r = post(base + "/score", {"signal": {"type": "teleport"}})
    assert code == 400 and "not known" in r["error"]
