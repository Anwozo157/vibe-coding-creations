# Harborline

**Your bank wrote a disclaimer. We wrote a promise.**

Harborline is a "backup plan for the backup plan" for everyday people whose money lives on screens. It watches linked accounts and the warning signs that come *before* theft, lets a customer lock everything with one tap, runs the bank dispute for them, and pays bridge money within hours so they still have money tomorrow.

| | |
| --- | --- |
| **Demo** | [`demo/index.html`](./demo/index.html): 3D shield, simulated attack, panic button, bridge funds |
| **Detection engine** | [`services/sentinel`](./services/sentinel): Go service with rules engine, scoring, live alert stream |
| **API contract** | [`services/sentinel/docs/API.md`](./services/sentinel/docs/API.md) |
| **Build prompts** | [`docs/BUILD_PROMPT.md`](./docs/BUILD_PROMPT.md): design system, stack and the prompt for every phase |
| **Business plan** | Live doc in Claude ([open](https://claude.ai/artifact/Fqx3wkDPbxTMaDevfBg3HE)); the full planning conversation is in [`docs/CONVERSATION.md`](./docs/CONVERSATION.md) |

## Run the demo

**Simulation only** (no setup): open `demo/index.html` in a browser and press **Play full demo**.

**Live, on the real Go engine:**

```bash
cd services/sentinel
make demo          # starts Sentinel on :8080 and serves the page on :5173
# open http://localhost:5173/?live=1
```

The header chip turns green and reads **Live · Sentinel engine**. Every alert, risk score and reason you see now comes from the Go service. If Sentinel is not running, the page says so and falls back to the built-in simulation, so a presentation never stalls.

**Presenting tip:** press **Play full demo** and talk over it. It runs the whole story in about 20 seconds: new device in Phoenix → SIM swap → $4,850 transfer caught at risk 0.98 → panic button locks four accounts and files the dispute → $2,500 bridge funds arrive.

## How it fits together

```mermaid
flowchart LR
  P[Plaid / carrier / breach feeds] -->|signals| I[Ingest<br/>HTTP today, Kafka next]
  I --> R[Rules engine<br/>Go, microseconds]
  R --> S[Scorer<br/>Python model, Go heuristic fallback]
  S --> D{Medium or high?}
  D -->|yes| A[Alert]
  D -->|no| F[Feed only]
  A --> H[Hub → SSE stream]
  F --> H
  H --> UI[3D shield app]
  UI -->|panic| L[Lock accounts + open case + dispute]
  L -->|bridge| B[Bridge funds<br/>Stripe next]
```

| Piece | What it is | Why this choice |
| --- | --- | --- |
| **Go** (`services/sentinel`) | The always-on core: takes in signals, runs rules, streams alerts, handles the panic button and bridge funds | Handles thousands of connections cheaply, compiles to one small binary, and its strict types catch money bugs before release |
| **Rules engine** | Seven plain checks, such as "transfer over $1,000 within 60 min of a new device" | Instant, and every alert comes with reasons a customer can read |
| **Scorer** | Calls the Python model when `SCORER_URL` is set; otherwise a built-in heuristic | If the model is slow or down, customers still get alerts |
| **Server-Sent Events** | The live feed from server to app | One-way, plain HTTP, reconnects automatically, no extra library |
| **Interfaces** | `Store`, `Publisher`, `Freezer`, `Scorer` | Memory versions run today with zero setup; PostgreSQL, Redis, card-freeze and Kafka adapters slot in without touching the pipeline |
| **Three.js** (demo) | The 3D shield and orbiting account tiles | Same engine React Three Fiber uses in the production app |

## Honest limits

- Harborline can see money move and freeze cards or partner accounts. It **cannot block a transfer already sent from another bank**. Disputes and bridge funds cover that gap, and the demo shows the disputed $4,850 leaving the account.
- All account data in the demo is sample data.
- Today Sentinel keeps data in memory. PostgreSQL, Redis and Kafka adapters are the next build step.

## Status

- [x] Phase 1: investor demo (3D shield, auto-play, live mode)
- [x] Phase 2: Go detection core: rules, scoring with fallback, alert stream, panic, bridge, tests, Dockerfile
- [ ] Phase 2b: PostgreSQL, Redis and Kafka adapters
- [ ] Phase 3: Python scoring service (FastAPI + XGBoost)
- [ ] Phase 4: customer app (Next.js + React Three Fiber, then React Native)
- [ ] Phase 5: response-team command centre

```bash
cd services/sentinel && make test   # unit + end-to-end tests, race detector on
```
