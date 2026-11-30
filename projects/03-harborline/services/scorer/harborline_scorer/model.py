"""Train, save, load and explain the Harborline risk model."""

from __future__ import annotations

import hashlib
import io
import json
import math
import time
from dataclasses import dataclass, field
from pathlib import Path

import joblib
import numpy as np
from sklearn.calibration import CalibratedClassifierCV
from sklearn.ensemble import HistGradientBoostingClassifier
from sklearn.metrics import brier_score_loss, precision_score, recall_score, roc_auc_score
from sklearn.model_selection import train_test_split

from . import MODEL_ID
from .features import FEATURES, INDEX, NO_WARNING_MINUTES, Request, extract
from .synth import FRAUD_STORIES, generate

ALERT_THRESHOLD = 0.70  # Sentinel's ALERT_RISK default
MODEL_FILE = "model.joblib"
META_FILE = "model.json"

# Explanations are "what if" questions asked of the raw request: what would the
# risk be without the SIM swap, or if the address were not a look-alike? Each
# entry is (name, applies(features), counterfactual(request) -> request).
NEUTRAL_ADDRESS = "0x" + "5" * 40


def _drop(kinds):
    def edit(req: Request) -> Request:
        return Request(req.signal, [h for h in req.history if h.get("type") not in kinds], req.saved_addresses)
    return edit


def _sig(**changes):
    def edit(req: Request) -> Request:
        return Request(dict(req.signal, **changes), req.history, req.saved_addresses)
    return edit


def _known_destination(req: Request) -> Request:
    return Request(req.signal, req.history, list(req.saved_addresses) + [req.signal.get("to_address", "")])


def _known_spender(req: Request) -> Request:
    seen = {"type": "wallet_signature", "method": "approve", "spender": req.signal.get("spender"),
            "at": "2026-01-01T00:00:00Z", "id": "cf_prior_approval"}
    return Request(req.signal, list(req.history) + [seen], req.saved_addresses)


def _no_recent_outbound(req: Request) -> Request:
    from .features import OUTBOUND, parse_time
    now = parse_time(req.signal.get("at"))
    keep = [h for h in req.history if not (h.get("type") in OUTBOUND and now - parse_time(h.get("at")) <= 3600)]
    return Request(req.signal, keep, req.saved_addresses)


def _no_topup(req: Request) -> Request:
    keep = [h for h in req.history if not (h.get("type") == "transfer" and h.get("payee_type") == "exchange")]
    return Request(req.signal, keep, req.saved_addresses)


on = lambda f: (lambda x: x[INDEX[f]] > 0)
FACTORS = [
    ("lookalike_address", on("dest_lookalike"), _sig(to_address=NEUTRAL_ADDRESS)),
    ("drain_permission", lambda x: x[INDEX["signature_danger"]] >= 2, _sig(method="approve", unlimited=False)),
    ("new_spender", on("spender_new"), _known_spender),
    ("sim_swap_recent", on("sim_swap_24h"), _drop({"sim_swap"})),
    ("contact_change_recent", on("contact_change_24h"), _drop({"contact_change"})),
    ("new_device_recent", on("new_device_24h"), _drop({"device_change"})),
    ("data_leak_this_week", on("breach_7d"), _drop({"breach"})),
    ("bank_to_exchange_then_out", on("bank_to_exchange_ratio_6h"), _no_topup),
    ("crypto_atm", on("payee_crypto_atm"), _sig(payee_type="person")),
    ("new_payee", on("new_payee"), _sig(new_payee=False)),
    ("new_destination", lambda x: x[INDEX["dest_new"]] > 0 and not x[INDEX["dest_lookalike"]], _known_destination),
    ("rapid_outbound", on("outbound_1h"), _no_recent_outbound),
    ("large_amount", lambda x: x[INDEX["log_amount"]] > 3.0, None),  # amount edit needs the model's baseline
]


def factor_label(name: str, x: np.ndarray) -> str:
    v = lambda f: x[INDEX[f]]
    dollars = 10 ** v("log_amount") - 1
    return {
        "lookalike_address": "Address imitates one you saved",
        "drain_permission": "Request hands over the whole wallet" if v("signature_danger") >= 3
                            else "Request could take your whole token balance",
        "new_spender": "Contract you have never approved before",
        "sim_swap_recent": "SIM swap on your number " + ("in the last hour" if v("sim_swap_1h") else "in the last day"),
        "contact_change_recent": "Contact details changed in the last day",
        "new_device_recent": "New device signed in " + ("in the last hour" if v("new_device_1h") else "in the last day"),
        "data_leak_this_week": "Your login was exposed in a data leak this week",
        "bank_to_exchange_then_out": "Money arrived from your bank and is going straight out",
        "crypto_atm": "Payment into a crypto ATM",
        "new_payee": "Payee you have never paid",
        "new_destination": "Address you have never sent to",
        "rapid_outbound": "Another money move minutes earlier" if v("outbound_1h") == 1
                          else f"{int(v('outbound_1h'))} other money moves in the last hour",
        "large_amount": (f"Large balance at risk (${dollars:,.0f})" if v("type_wallet_signature")
                         else f"Large amount (${dollars:,.0f})"),
    }.get(name, name)


@dataclass
class Model:
    clf: CalibratedClassifierCV
    baseline: np.ndarray
    metrics: dict = field(default_factory=dict)
    trained_at: str = ""
    seed: int = 0
    sha256: str = ""

    # -- scoring ----------------------------------------------------------
    def _logit(self, X: np.ndarray) -> np.ndarray:
        """Average raw log-odds of the boosted trees inside the calibrator.

        Calibrated probabilities saturate near 0 and 1, so explanations use the
        smoother raw margin underneath."""
        return np.mean([c.estimator.decision_function(X) for c in self.clf.calibrated_classifiers_], axis=0)

    def risk(self, X: np.ndarray) -> np.ndarray:
        return self.clf.predict_proba(X)[:, 1]

    def explain(self, req: Request, x: np.ndarray, top: int = 3) -> list[dict]:
        """Ask "what if" for each factor that is present: rebuild the request
        without it, score again on the model's log-odds, and rank by the fall."""
        names, rows = [], []
        for name, present, edit in FACTORS:
            if not present(x):
                continue
            if edit is None:  # large amount: the everyday amount for this kind of move
                r = x.copy(); r[INDEX["log_amount"]] = self.baseline[INDEX["log_amount"]]
            else:
                r = np.array(extract(edit(req)), dtype=float)
            names.append(name); rows.append(r)
        if not rows:
            return []
        margins = self._logit(np.vstack([x] + rows))
        out = [{"name": n, "label": factor_label(n, x), "impact": round(float(margins[0] - m), 3)}
               for n, m in zip(names, margins[1:]) if margins[0] - m > 0.05]
        out.sort(key=lambda f: -f["impact"])
        return out[:top]

    def score(self, req: Request) -> dict:
        x = np.array(extract(req), dtype=float)
        p = float(self.risk(x.reshape(1, -1))[0])
        factors = self.explain(req, x) if p >= 0.2 else []
        return {"risk": round(p, 3), "top_factors": [f["name"] for f in factors], "factors": factors, "model": MODEL_ID}


# -- training ----------------------------------------------------------------

def build_dataset(n_stories: int, seed: int):
    examples = generate(n_stories, seed)
    X = np.array([extract(Request(e.request["signal"], e.request["history"], e.request["saved_addresses"])) for e in examples])
    y = np.array([e.label for e in examples])
    stories = np.array([e.story for e in examples])
    return X, y, stories


def everyday_baseline(X: np.ndarray, y: np.ndarray) -> np.ndarray:
    """What an ordinary money move looks like: no warning signs, a typical amount."""
    b = np.zeros(X.shape[1])
    b[INDEX["log_minutes_since_warning"]] = math.log10(1 + NO_WARNING_MINUTES)
    moves = (y == 0) & (X[:, INDEX["type_other"]] == 0)
    b[INDEX["log_amount"]] = float(np.median(X[moves, INDEX["log_amount"]]))
    return b


def train(n_stories: int = 24000, seed: int = 20261130) -> Model:
    X, y, stories = build_dataset(n_stories, seed)
    Xtr, Xte, ytr, yte, _, ste = train_test_split(X, y, stories, test_size=0.2, random_state=seed, stratify=y)
    gbm = HistGradientBoostingClassifier(max_iter=300, learning_rate=0.08, max_leaf_nodes=31, min_samples_leaf=30,
                                         l2_regularization=1.0, random_state=seed)
    clf = CalibratedClassifierCV(estimator=gbm, method="isotonic", cv=3)
    clf.fit(Xtr, ytr)
    model = Model(clf=clf, baseline=everyday_baseline(Xtr, ytr), seed=seed,
                  trained_at=time.strftime("%Y-%m-%d", time.gmtime()))
    p = model.risk(Xte)
    alert = p >= ALERT_THRESHOLD
    money = Xte[:, INDEX["type_other"]] == 0
    per_story = {}
    for name in sorted(set(ste)):
        # Fraud stories: how many attacker steps were caught. Everyday stories:
        # how many ordinary steps raised a false alarm.
        m = (ste == name) & (yte == (1 if name in FRAUD_STORIES else 0))
        per_story[name] = {"examples": int(m.sum()), "mean_risk": round(float(p[m].mean()), 3),
                           "alert_rate": round(float(alert[m].mean()), 3), "fraud": name in FRAUD_STORIES}
    model.metrics = {
        "train_examples": int(len(ytr)), "test_examples": int(len(yte)), "fraud_share": round(float(y.mean()), 3),
        "roc_auc": round(float(roc_auc_score(yte, p)), 4),
        "precision_at_0_70": round(float(precision_score(yte, alert)), 4),
        "recall_at_0_70": round(float(recall_score(yte, alert)), 4),
        "money_moves_roc_auc": round(float(roc_auc_score(yte[money], p[money])), 4),
        "brier": round(float(brier_score_loss(yte, p)), 4),
        "false_alarm_rate_at_0_70": round(float(alert[yte == 0].mean()), 4),
        "drain_recall_without_warning": _drain_recall(Xte, yte, ste, alert),
        "label_noise": 0.015,
        "per_story": per_story,
    }
    return model


def _drain_recall(X, y, stories, alert) -> float:
    """Recall on wallet drains that came with no warning sign: the case behaviour
    alone cannot settle, and the reason a contract-reputation feed is next."""
    quiet = (stories == "wallet_drain") & (y == 1) & (X[:, INDEX["breach_7d"]] == 0) & \
            (X[:, INDEX["log_minutes_since_warning"]] >= math.log10(1 + NO_WARNING_MINUTES) - 1e-9)
    return round(float(alert[quiet].mean()), 3) if quiet.any() else 1.0


# -- persistence -------------------------------------------------------------

def save(model: Model, folder: str | Path) -> Path:
    folder = Path(folder)
    folder.mkdir(parents=True, exist_ok=True)
    path = folder / MODEL_FILE
    joblib.dump({"clf": model.clf, "baseline": model.baseline}, path)
    model.sha256 = hashlib.sha256(path.read_bytes()).hexdigest()
    meta = {"model": MODEL_ID, "sha256": model.sha256, "trained_at": model.trained_at, "seed": model.seed,
            "features": FEATURES, "metrics": model.metrics}
    (folder / META_FILE).write_text(json.dumps(meta, indent=2))
    return path


def load(folder: str | Path) -> Model:
    """Load a model this service trained itself. The file's SHA-256 must match
    the one recorded at training time, so a swapped or edited file is refused
    before it is ever unpickled."""
    folder = Path(folder)
    meta = json.loads((folder / META_FILE).read_text())
    raw = (folder / MODEL_FILE).read_bytes()
    digest = hashlib.sha256(raw).hexdigest()
    if digest != meta.get("sha256"):
        raise RuntimeError("model file does not match its recorded SHA-256; retrain with `make train`")
    if meta.get("features") != FEATURES:
        raise RuntimeError("model was trained on a different feature list; retrain with `make train`")
    data = joblib.load(io.BytesIO(raw))  # the bytes that were just checked
    return Model(clf=data["clf"], baseline=data["baseline"], metrics=meta["metrics"], trained_at=meta["trained_at"],
                 seed=meta["seed"], sha256=digest)
