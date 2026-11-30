import time

import numpy as np
import pytest

from harborline_scorer.demo_cases import fraud_cases, lookalike_only_case
from harborline_scorer.features import parse_request
from harborline_scorer.model import load, save, train
from harborline_scorer.train import check_gates


def test_quality_gates(model):
    failures, _ = check_gates(model)
    assert failures == []


def test_calibrated_and_separated(model):
    m = model.metrics
    assert m["brier"] < 0.05
    assert m["false_alarm_rate_at_0_70"] < 0.02


def test_explanations_name_the_real_reason(model):
    r = model.score(parse_request(lookalike_only_case()))
    assert r["top_factors"][0] == "lookalike_address"
    assert r["factors"][0]["label"] == "Address imitates one you saved"
    scam = model.score(parse_request(fraud_cases()["scam: bank → exchange → new wallet"]))
    assert "bank_to_exchange_then_out" in scam["top_factors"]
    takeover = model.score(parse_request(fraud_cases()["takeover: $4,850 transfer"]))
    assert "sim_swap_recent" in takeover["top_factors"]


def test_same_seed_same_model():
    a, b = train(3000, seed=7), train(3000, seed=7)
    X = np.random.default_rng(0).random((50, a.baseline.size))
    assert np.array_equal(a.risk(X), b.risk(X))


def test_latency_budget(model):
    reqs = [parse_request(b) for b in fraud_cases().values()]
    times = []
    for i in range(200):
        t0 = time.perf_counter(); model.score(reqs[i % len(reqs)]); times.append(time.perf_counter() - t0)
    p95 = sorted(times)[int(len(times) * 0.95)] * 1000
    assert p95 < 50, f"p95 {p95:.1f} ms is over the 50 ms target"


def test_tampered_model_is_refused(model, tmp_path):
    save(model, tmp_path)
    load(tmp_path)  # untouched: fine
    path = tmp_path / "model.joblib"
    data = bytearray(path.read_bytes()); data[-10] ^= 0xFF
    path.write_bytes(bytes(data))
    with pytest.raises(RuntimeError, match="SHA-256"):
        load(tmp_path)
