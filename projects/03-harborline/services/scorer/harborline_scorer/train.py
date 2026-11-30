"""Train the model, check the quality gates, save it and write the model card.

    python -m harborline_scorer.train            # train into ./models
    python -m harborline_scorer.train --card     # also rewrite MODEL_CARD.md
"""

from __future__ import annotations

import argparse
import sys
import time
from pathlib import Path

from . import MODEL_ID
from .demo_cases import everyday_cases, fraud_cases, lookalike_only_case, over_escalation_cases
from .features import FEATURES, parse_request
from .model import ALERT_THRESHOLD, Model, save, train

# Hard gates fail the build. Recall is a stated target with a hard floor: the
# gap to the target is explained in the model card, never hidden by moving it.
GATES = {"roc_auc": 0.95, "precision_at_0_70": 0.90, "recall_at_0_70": 0.80}
TARGETS = {"recall_at_0_70": 0.85}
FRAUD_MIN, EVERYDAY_MAX = 0.80, 0.30


def check_gates(model: Model) -> tuple[list[str], dict]:
    """Return (failures, demo scores)."""
    failures = [f"{k} {model.metrics[k]} < {v}" for k, v in GATES.items() if model.metrics[k] < v]
    scores = {"fraud": {}, "everyday": {}}
    for name, body in fraud_cases().items():
        r = model.score(parse_request(body)); scores["fraud"][name] = r
        if r["risk"] < FRAUD_MIN:
            failures.append(f"demo '{name}' scored {r['risk']} < {FRAUD_MIN}")
    for name, body in everyday_cases().items():
        r = model.score(parse_request(body)); scores["everyday"][name] = r
        if r["risk"] > EVERYDAY_MAX:
            failures.append(f"everyday '{name}' scored {r['risk']} > {EVERYDAY_MAX}")
    scores["over_escalation"] = {}
    for name, body in over_escalation_cases().items():
        r = model.score(parse_request(body)); scores["over_escalation"][name] = r
        if r["risk"] >= ALERT_THRESHOLD:
            failures.append(f"'{name}' scored {r['risk']} ≥ {ALERT_THRESHOLD}: the model would over-escalate")
    r = model.score(parse_request(lookalike_only_case())); scores["lookalike_only"] = r
    if r["risk"] < FRAUD_MIN or (r["top_factors"][:1] != ["lookalike_address"]):
        failures.append(f"look-alike with nothing else odd scored {r['risk']} led by {r['top_factors'][:1]}: "
                        "the look-alike itself must carry it")
    return failures, scores


def model_card(model: Model, scores: dict) -> str:
    m = model.metrics
    rows = "\n".join(
        f"| {name.replace('_', ' ')} | {'fraud' if s['fraud'] else 'everyday'} | {s['examples']:,} | {s['mean_risk']:.2f} | {s['alert_rate']:.0%} |"
        for name, s in sorted(m["per_story"].items(), key=lambda kv: (not kv[1]["fraud"], kv[0])))
    demo = "\n".join(f"| {n} | {r['risk']:.2f} | {', '.join(f['label'] for f in r['factors']) or '—'} |"
                     for n, r in {**scores["fraud"], **scores["everyday"]}.items())
    feats = ", ".join(f"`{f}`" for f in FEATURES)
    return f"""# Model card: {MODEL_ID}

**Purpose.** Score how likely one money move or wallet signature is to hand value to an attacker, as a second opinion beside Sentinel's rules. Sentinel alerts when the score reaches {ALERT_THRESHOLD:.2f} even if no rule fired as high.

**Algorithm.** scikit-learn `HistGradientBoostingClassifier` (histogram gradient-boosted trees: the same family as XGBoost and LightGBM), wrapped in 3-fold isotonic calibration so a score of 0.9 means about 9 in 10 similar cases were fraud.

**Inputs.** {len(FEATURES)} features of raw behaviour: {feats}. Sentinel's rule findings are deliberately **not** inputs, so the model is an independent opinion rather than an echo of the rules.

**Explanations.** For each score of 0.20 or more, the model asks "what if" for every warning sign present: the request is rebuilt without the SIM swap, with an ordinary address instead of the look-alike, without the money that arrived from the bank, and so on, then scored again. The three biggest falls in the model's log-odds are returned as reasons with plain-English labels, the way banks give reason codes for decisions.

**Training data.** {m['train_examples']:,} training and {m['test_examples']:,} test examples from a seeded synthetic generator (seed {model.seed}): six fraud stories and eight everyday stories, with deliberate overlap (porting a number looks like a SIM swap, people buy cars from strangers and approve unlimited spending on real apps) and {m['label_noise']:.1%} of labels flipped. Fraud share: {m['fraud_share']:.1%}.

## Results on held-out synthetic data

| Metric | Result | Gate |
| --- | --- | --- |
| ROC AUC | {m['roc_auc']:.4f} | ≥ {GATES['roc_auc']} |
| Precision at {ALERT_THRESHOLD:.2f} | {m['precision_at_0_70']:.4f} | ≥ {GATES['precision_at_0_70']} |
| Recall at {ALERT_THRESHOLD:.2f} | {m['recall_at_0_70']:.4f} | target {TARGETS['recall_at_0_70']} ({'met' if m['recall_at_0_70'] >= TARGETS['recall_at_0_70'] else '**missed**, see below'}); floor {GATES['recall_at_0_70']} |
| False alarms on everyday steps at {ALERT_THRESHOLD:.2f} | {m['false_alarm_rate_at_0_70']:.2%} | — |
| ROC AUC, money moves only | {m['money_moves_roc_auc']:.4f} | — |
| Brier score (lower is better) | {m['brier']:.4f} | — |

**Where recall falls short.** The model catches {m['drain_recall_without_warning']:.0%} of wallet drains that come with no warning sign beforehand. To behaviour alone, an unlimited approval to a brand-new contract looks the same whether it is a drainer or a new app the customer is trying. Sentinel's `drainer_signature` rule blocks these requests regardless, so the product catches them; the model alone does not. Closing the gap needs a contract-reputation feed (contract age, verified status, known-drainer lists), the next feature to add.

Per story, fraud rows count the attacker's steps (alerted = caught); everyday rows count ordinary steps (alerted = false alarm).

| Story | Kind | Steps | Mean risk | Alerted at {ALERT_THRESHOLD:.2f} |
| --- | --- | --- | --- | --- |
{rows}

## Demo situations

| Situation | Risk | Top factors |
| --- | --- | --- |
{demo}
{chr(10).join(f"| {n} | {r['risk']:.2f} | stays under {ALERT_THRESHOLD:.2f}, so Sentinel only warns |" for n, r in scores['over_escalation'].items())}
| Look-alike address, nothing else odd | {scores['lookalike_only']['risk']:.2f} | {', '.join(f['label'] for f in scores['lookalike_only']['factors'])} |

## Limits

- **These metrics prove the pipeline, not real-world accuracy.** The data is synthetic. Real accuracy needs labelled cases from pilot customers; retraining on them is one command.
- The model never sees the website behind a signature request; domain reputation would be a strong next feature.
- Synthetic everyday behaviour is simpler than real life, so expect more false alarms on real data until the model is retrained.
- Models are trained locally from the seed and never committed. `GET /model` reports the SHA-256 of the file being served, and the service refuses a file whose hash does not match.
"""


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--out", default="models")
    ap.add_argument("--stories", type=int, default=24000)
    ap.add_argument("--seed", type=int, default=20261130)
    ap.add_argument("--card", action="store_true", help="rewrite MODEL_CARD.md")
    a = ap.parse_args(argv)
    t0 = time.time()
    model = train(a.stories, a.seed)
    save(model, a.out)
    failures, scores = check_gates(model)
    m = model.metrics
    print(f"{MODEL_ID}: AUC {m['roc_auc']} precision {m['precision_at_0_70']} recall {m['recall_at_0_70']} "
          f"(target {TARGETS['recall_at_0_70']}) false alarms {m['false_alarm_rate_at_0_70']:.2%} "
          f"in {time.time() - t0:.1f}s, sha256 {model.sha256[:12]}")
    for kind in ("fraud", "everyday"):
        for name, r in scores[kind].items():
            print(f"  {kind:8} {r['risk']:.3f}  {name}  ← {', '.join(f['label'] for f in r['factors'])}")
    for name, r in scores["over_escalation"].items():
        print(f"  medium   {r['risk']:.3f}  {name}")
    r = scores["lookalike_only"]
    print(f"  fraud    {r['risk']:.3f}  look-alike, nothing else odd  ← {', '.join(f['label'] for f in r['factors'])}")
    if a.card:
        Path("MODEL_CARD.md").write_text(model_card(model, scores))
    if failures:
        print("QUALITY GATES FAILED:\n  " + "\n  ".join(failures), file=sys.stderr)
        return 1
    print("All quality gates passed.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
