# Phase 3 build prompt: Harborline risk-scoring model

Paste the context block from `docs/BUILD_PROMPT.md` first, then this. This is the **reviewed** version; the review notes at the bottom say what changed from the first draft and why.

---

## Goal

Build `services/scorer`, the machine-learning half of Harborline's detection. Sentinel (Go) already calls `POST {SCORER_URL}/score` with a 300 ms timeout and falls back to a built-in heuristic if the call fails. Today the heuristic answers every call, so crypto blocks show a flat risk of 0.75. After this phase every score comes from a trained model, is calibrated (0.9 means roughly 9 in 10 similar cases were fraud), and arrives with the top factors behind it in plain English.

The model is a **second, independent opinion**. Sentinel's rules explain decisions; the model looks only at raw behaviour, so when both agree, the signal is strong, and when the model is worried about something no rule covers, Sentinel escalates.

## What to build

1. **Service:** Python, standard-library HTTP server (no web framework). `POST /score`, `GET /healthz`, `GET /model` (version, training date, metrics, model file SHA-256). Reject bad input with 400 and a plain-English error; never 500 on odd input.
2. **Model:** scikit-learn `HistGradientBoostingClassifier` (histogram gradient-boosted trees, the same family as XGBoost and LightGBM), wrapped in isotonic calibration.
3. **Features (raw behaviour only, no rule flags):**
   - The event: type, log of dollar amount, payee type, new payee, unlimited approval, signature danger level (none / limited / drain / total access), rail.
   - Destination: never sent to before, look-alike of a saved address, is a saved address.
   - Warning signs: SIM swaps, contact changes, new devices and data leaks in the last hour, day and week; minutes since the most recent one.
   - Velocity: outbound moves in the last 10 minutes and the last hour.
   - Cross-rail: dollars moved bank → the customer's exchange in the last 6 hours, as a share of this amount.
4. **Synthetic data:** a seeded generator that plays fraud stories (account takeover, wallet drain, address poisoning, coached cash-out, crypto-ATM scam, slow-burn takeover) and everyday activity (rent, payroll moves, topping up an exchange and buying, sending to your own cold wallet, a new phone, small dapp approvals, a leak followed by normal life), with label noise and overlapping cases so the model cannot score 100%.
5. **Explanations:** top three factors per score by baseline substitution: reset each feature to its everyday value and measure how far the risk falls. Each factor has a short human label.
6. **Response contract:** `{"risk": 0–1, "top_factors": ["sim_swap_recent", ...], "factors": [{"name", "label", "impact"}], "model": "<version>"}`. Sentinel reads `risk`, `top_factors` and `model` and ignores the rest.
7. **Tests:** pytest for features, quality gates, API contract, and a check that the exact JSON Sentinel sends is accepted.
8. **Ops:** Dockerfile, `make train`, `make serve`, `make test`, model card with metrics.

## Sentinel changes

- Send the customer's saved addresses with each score request (`saved_addresses`), so the model can see look-alikes and known destinations.
- Put the model version on alert, block and hold events (`model`), so the app can show "Scored by `<model>`".
- `make demo` starts the scorer and points Sentinel at it; if Python is missing, the demo still runs on the heuristic.

## Quality gates (on held-out synthetic data)

- ROC AUC ≥ 0.95.
- At Sentinel's 0.70 alert threshold: precision ≥ 0.90 and recall ≥ 0.85.
- Each money-moving or signature step in the three demo stories scores ≥ 0.80; everyday controls (rent, cold-wallet send, exchange top-up, new phone) score ≤ 0.30.
- A medium-only case with no warning signs (a $1,500 withdrawal to a new address) stays below 0.70, so the model does not over-escalate.
- p95 `/score` latency under 50 ms, well inside the 300 ms budget.
- Same seed, same model, same metrics.

## Honest limits to state in the model card

Metrics on synthetic data prove the pipeline, features and explanations work. They do not measure real-world accuracy. Real accuracy needs labelled cases from pilot customers; the model card says so, and retraining is one command once that data exists.

---

## Review notes (first draft → this version)

| # | Found in review | Change |
| --- | --- | --- |
| 1 | FastAPI and XGBoost cannot be installed in this build environment, and every extra dependency is more for a bank's security review to approve | Standard-library HTTP server; scikit-learn's histogram gradient boosting, same algorithm family |
| 2 | Draft fed Sentinel's rule flags in as features, so the model would just learn the rules back: circular, not a second opinion | Raw behaviour only |
| 3 | Sentinel does not send saved addresses, so "look-alike" and "known destination" could not be computed | Sentinel sends `saved_addresses` |
| 4 | Alert events do not carry the model name, so the demo could not show it | Add `model` to events |
| 5 | Shipping a trained model as a pickle in git means loading a file that can run code | Models are trained locally from the seed (seconds) and never committed; `/model` reports the file's SHA-256 |
| 6 | Draft's "every fraud step ≥ 0.80" included non-money steps like a data leak | Gate applies to money-moving and signature steps |
| 7 | A real model plus Sentinel's 0.70 escalation could turn ordinary medium warnings into alerts | Added the over-escalation gate |
| 8 | Synthetic metrics could be mistaken for real accuracy | Model card states the limit plainly |
