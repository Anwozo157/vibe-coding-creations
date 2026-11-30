# Harborline

**Your bank wrote a disclaimer. We wrote a promise.**

Harborline is a "backup plan for the backup plan" for everyday people whose money lives on screens: in bank accounts, on crypto exchanges and in self-custody wallets. It watches all three at once, catches the warning signs that come *before* theft, stops crypto attacks before anything is signed, pauses scams mid-flight for a trusted second opinion, and pays bridge money when bank funds are taken.

| | |
| --- | --- |
| **Demo** | [`demo/index.html`](./demo/index.html): 3D shield with three stories: account takeover, wallet drain, scam in progress |
| **Detection engine** | [`services/sentinel`](./services/sentinel): Go service with cross-rail rules, threat level, crypto decoder, holds, duress lockdown and a hash-chained decision ledger |
| **Risk model** | [`services/scorer`](./services/scorer): Python gradient-boosted model, calibrated, with plain-English reason codes. [Model card](./services/scorer/MODEL_CARD.md) |
| **Digital-asset strategy** | [`docs/DIGITAL_ASSETS.md`](./docs/DIGITAL_ASSETS.md): competitors, what nobody else does, decision policy, honest limits |
| **API contract** | [`services/sentinel/docs/API.md`](./services/sentinel/docs/API.md) |
| **Build prompts** | [`docs/BUILD_PROMPT.md`](./docs/BUILD_PROMPT.md) |
| **Business plan** | Live doc in Claude ([open](https://claude.ai/artifact/Fqx3wkDPbxTMaDevfBg3HE)); the planning conversation is in [`docs/CONVERSATION.md`](./docs/CONVERSATION.md) |

## What nobody else does

1. **Cross-rail cash-out detection.** Scams cash out bank → exchange → new wallet within hours. Banks see the first hop, wallets the last. Harborline sees the chain and pauses it.
2. **One threat level for every rail.** A SIM swap or data leak raises protection on the bank, exchange and wallet at once.
3. **Blocked before signing, in plain English.** "Lets 0x3f9a… take ALL of your USDC, now or later." Drainer permits, approvals and EIP-7702 delegations are stopped.
4. **Look-alike address check** that shows exactly which characters differ.
5. **Cooling-off holds with a trusted contact**, modelled on brokerage elder-fraud rules.
6. **Duress PIN**: silent lockdown while the screen looks normal.
7. **Tamper-evident decision ledger**: SHA-256 chained, rules-versioned, verifiable with one call.

## Run the demo

**Simulation only** (no setup): open `demo/index.html` in a browser and press **Play full demo · all 3 stories**.

**Live, on the real Go engine:**

```bash
cd services/sentinel
make demo          # starts Sentinel on :8080 and serves the page on :5173
# open http://localhost:5173/?live=1
```

`make demo` also starts the risk model when scikit-learn is installed. The header chip turns green and reads **Live · Sentinel engine**. Every decision, rule, risk score, model reason and ledger hash now comes from the running services. If Sentinel is not running, the page says so and falls back to the built-in simulation, so a presentation never stalls.

**Presenting:** pick a story at the top or play all three (about a minute). Talking points for each:

| Story | What the audience sees | The line to say |
| --- | --- | --- |
| Account takeover | New device, SIM swap, $4,850 caught at risk 0.98; panic button locks bank, exchange and wallet; dispute filed; $2,500 bridge | "Your bank's terms say you're on your own. We say you still have money tomorrow." |
| Wallet drain | Data leak raises protection everywhere; a fake rewards site's unlimited Permit2 is blocked with a plain-English decode; a poisoned address is blocked with the differing characters highlighted | "Stopped before it started. Nothing was signed, nothing was sent." |
| Scam in progress | $9,800 flows bank → exchange, then freezes mid-flight on its way to a stranger's wallet; trusted contact declines; money stays put | "A bank sees one hop and a wallet sees another. We see the whole chain." |

## How it fits together

```mermaid
flowchart LR
  B[Bank feeds<br/>Plaid] --> I
  X[Exchange feeds] --> I
  W[Wallet extension<br/>POST /v1/precheck] --> I
  C[Carrier + breach feeds] --> I
  I[Ingest] --> P[Threat level<br/>one per customer]
  P --> R[Rules engine<br/>cross-rail, explainable]
  R --> S[Risk model hl-gbm-1.0<br/>Python, Go fallback]
  S --> D{Decide}
  D -->|block| BL[Stopped before it happens]
  D -->|hold| H[Cooling-off + trusted contact]
  D -->|alert| A[Panic button → lock, dispute, bridge]
  D --> L[(Decision ledger<br/>SHA-256 chain)]
  BL --> SSE[Live stream → 3D app]
  H --> SSE
  A --> SSE
```

| Piece | What it is | Why this choice |
| --- | --- | --- |
| **Go** (`services/sentinel`) | The always-on core | Thousands of connections cheaply, one small binary, strict types that catch money bugs |
| **`posture`** | One threat level per customer across rails | Takeovers rarely stay on one rail |
| **`rules`** | 22 explainable rules, versioned (`2026.11-r2`) | Instant, and every decision has reasons a customer or examiner can read |
| **`chain`** | Wallet-request decoder and look-alike check | Turns hex into a sentence people understand |
| **`ledger`** | Append-only SHA-256 chain of every decision | Audit and model-risk teams can prove nothing was changed |
| **`services/scorer`** | Calibrated gradient-boosted trees with "what if" reason codes | An independent second opinion: when model and rules agree, Sentinel escalates; the model alone only warns |
| **Server-Sent Events** | Live feed to the app | One-way, plain HTTP, reconnects automatically |
| **Interfaces** | `Store`, `Publisher`, `Freezer`, `Scorer` | In-memory today; PostgreSQL, Redis, Kafka and provider adapters slot in without touching the pipeline |
| **Three.js** (demo) | Shield, orbiting accounts, money flows | Same engine React Three Fiber uses in the production app |

## Honest limits

- Harborline cannot reverse a transfer already sent from another bank or a crypto transaction already on chain. It focuses on stopping things first; disputes and bridge funds cover bank losses.
- Blocking a signature needs a wallet that calls `/v1/precheck`; holding a withdrawal needs an exchange integration. Elsewhere it alerts and guides.
- All demo data is sample data; addresses are made up.
- Sentinel keeps data in memory today. Persistent adapters, OIDC/mTLS auth and ledger anchoring are next.

## Status

- [x] Phase 1: investor demo (3D shield, three stories, auto-play, live mode, ledger panel)
- [x] Phase 2: Go detection core: rules, scoring with fallback, alert stream, panic, bridge
- [x] Phase 2c: digital assets: cross-rail rules, threat level, decoder, poisoning check, holds, duress, ledger, precheck API, API key auth
- [ ] Phase 2b: PostgreSQL, Redis and Kafka adapters
- [x] Phase 3: risk model: calibrated gradient boosting, reason codes, quality gates, model card, end-to-end test ([prompt and review](./docs/prompts/PHASE_3_SCORING.md))
- [ ] Phase 3b: contract-reputation feed (closes the model's main gap, see the model card)
- [ ] Phase 4: customer app and wallet extension
- [ ] Phase 5: response-team command centre

```bash
cd services/sentinel && make test   # Go: 70 test cases, race detector on
cd services/scorer && make test     # Python: 24 tests
scripts/e2e.sh                      # both services together, all three stories, then model-down fallback
```
