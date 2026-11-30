# Harborline scorer

The machine-learning half of Harborline's detection. Sentinel (Go) asks it to rate every signal; it answers with a calibrated risk from 0 to 1 and the reasons behind it in plain English. See [`MODEL_CARD.md`](./MODEL_CARD.md) for what the model is, how well it does, and where it falls short.

```bash
make train   # train from the seed into ./models and check the quality gates (about 5 seconds)
make serve   # serve on 127.0.0.1:8000 (trains first if no model exists)
make test    # 24 tests: features, quality gates, explanations, latency, tamper check, HTTP contract
make card    # retrain and rewrite MODEL_CARD.md
```

Run it with Sentinel: `cd ../sentinel && make demo`, or set `SCORER_URL=http://localhost:8000` when starting Sentinel. `../../scripts/e2e.sh` runs both together through all three demo stories, then switches the model off to prove Sentinel falls back.

## How it works

| Piece | File | What it does |
| --- | --- | --- |
| Features | `harborline_scorer/features.py` | Turns one request into 24 numbers describing raw behaviour. The same code runs in training and serving, so they cannot drift |
| Training data | `harborline_scorer/synth.py` | Seeded stories: 6 kinds of fraud, 8 kinds of everyday life, deliberately overlapping, with 1.5% of labels flipped |
| Model | `harborline_scorer/model.py` | Histogram gradient-boosted trees with isotonic calibration; "what if" explanations; SHA-256-checked loading |
| Gates | `harborline_scorer/train.py`, `demo_cases.py` | Fails the build if accuracy drops, a demo attack scores under 0.80, an everyday move scores over 0.30, or an ordinary large payment would be escalated |
| Service | `harborline_scorer/server.py` | Standard-library HTTP: `POST /score`, `GET /healthz`, `GET /model` |

### Why these choices

- **Gradient-boosted trees** are the standard for fraud scoring on tabular data: fast, accurate, and robust to features on different scales. scikit-learn's version is the same family as XGBoost and LightGBM and needs nothing extra installed.
- **Calibration** makes the number honest: 0.9 means about 9 in 10 similar cases were fraud, so Sentinel's 0.70 threshold means something.
- **Raw behaviour only.** Sentinel's rule findings are sent but ignored, so the model is an independent second opinion rather than an echo of the rules.
- **"What if" explanations.** For each reason present (the SIM swap, the look-alike address, the money arriving from the bank), the request is rebuilt without it and scored again. The biggest drops become the reasons. Banks call these reason codes; regulators expect them for decisions that affect customers.
- **No pickles in git.** A saved model file can run code when loaded, so models are always trained locally from the seed, and the service refuses any file whose hash does not match the one recorded when it was trained.
- **Standard-library HTTP.** One less dependency for a bank's security review to approve.

### How Sentinel uses the score

| Rules | Model | Result |
| --- | --- | --- |
| A high rule fired | anything | Rule decides (block, hold or alert) |
| A medium rule fired | 0.70 or more | Escalated to high: the two opinions agree |
| A medium rule fired | under 0.70 | Warning only |
| Nothing fired | 0.70 or more on a money move | Warning with the model's own reasons; the model alone never blocks |
| Model down or slow (over 300 ms) | — | Sentinel uses its built-in heuristic and logs it; no alert is missed |

## Request and response

```json
POST /score
{"signal": {...}, "history": [...], "saved_addresses": ["0x7a3F…9c21"], "findings": [...]}

200 OK
{"risk": 0.989,
 "top_factors": ["lookalike_address", "data_leak_this_week"],
 "factors": [{"name": "lookalike_address", "label": "Address imitates one you saved", "impact": 2.41}, ...],
 "model": "hl-gbm-1.0"}
```

Bad input gets `400` with `{"error": "plain-English reason"}`.
