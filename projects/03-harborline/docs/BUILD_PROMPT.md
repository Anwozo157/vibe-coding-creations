# Harborline — Master Build Prompt

Use this prompt with Claude (or any coding agent) to build each part of Harborline. Phase 1 is the demo; later phases reuse the same context block.

---

## Context (paste at the top of every build session)

You are building **Harborline**, a consumer financial-protection service. Tagline: *"Your bank wrote a disclaimer. We wrote a promise."* It is a "backup plan for the backup plan" for everyday people whose money lives on screens.

Harborline does four things:
1. **Watches** linked bank and card accounts and the signals that come *before* theft: leaked passwords, SIM swaps, changed email or phone, new devices, unusual transfers.
2. **Locks down** with a one-tap panic button that freezes cards and opens a case.
3. **Responds** with a 24/7 team that files bank disputes and reports inside the legal deadlines (e.g. Regulation E).
4. **Bridges** with emergency funds paid within hours while the bank investigates, repaid from the bank's refund.

Honest limit: an outside app can see money move but cannot block a transfer at another bank. Design and copy must never claim otherwise. Early warnings, card-freeze APIs and bridge money close that gap.

## Design system: "the vault in calm water"

- **Feeling:** a private bank, not a cyber fortress. Calm, premium, reassuring, enterprise-grade.
- **Palette:** deep navy fading to sapphire and sky blue; frosted glass panels; white type; warm gold used only for "your money is safe" moments; soft amber for threats. **Never alarm red.**
- **Hero:** a glass 3D shield that slowly breathes. Linked accounts orbit it as glass tiles. A threatened tile pulses amber and the shield reaches out to wrap it.
- **Panic button:** tactile glass; a calm ripple spreads out as each account visibly locks, ending with "You're protected."
- **Motion:** slow, eased, purposeful. Respect `prefers-reduced-motion`.
- **Type:** a refined display face for headlines, a clean sans for UI, tabular numbers for money.

## Tech stack

| Layer | Choice | Why |
| --- | --- | --- |
| Core services | **Go** | Thousands of concurrent connections, millisecond flagging, single binary |
| Fraud models | **Python** (scikit-learn, XGBoost) | Best ML tooling; served behind a small API that Go calls |
| Event stream | Kafka | Conveyor belt moving every signal between services |
| Data | PostgreSQL, Redis | Accounts/cases; fast real-time state |
| Integrations | Plaid, Persona, SpyCloud, Stripe, Twilio | Accounts, identity, breaches, payouts, alerts |
| Web | Next.js, React, React Three Fiber, Framer Motion, Tailwind | Customer app and team command centre |
| Mobile | React Native | iPhone and Android from one codebase |
| Infra | AWS, Kubernetes, Vault | Encrypted, audited (SOC 2) |

**Threat flow:** Ingest (Go → Kafka) → Score (Go rules + Python model) → Alert (Go + Redis, WebSocket to the shield) → Act (panic button, card freeze, case) → Recover (Stripe payout, logged).

---

## Phase 1 prompt — Investor demo (built)

> Build a single-page interactive demo of Harborline using Three.js. Show the glass shield breathing at the centre with four linked accounts orbiting as glass tiles. Include a side panel with a live signal feed and a protected-balance total. Provide buttons to (1) simulate an attack: a new device in another state logs in, a SIM swap is detected, and a $4,850 transfer is attempted; the targeted tile pulses amber and the shield wraps it; (2) press the panic button: a ripple locks each account in turn and shows "You're protected"; (3) release bridge funds: $2,500 arrives, shown in gold. Add a Reset. Follow the design system above, work at phone width, and label everything clearly as a simulation with sample data.

## Phase 2 prompt — Go detection core

> In Go, create a service `sentinel` that consumes events from a Kafka topic `signals` (types: login, device_change, sim_swap, contact_change, transfer, breach). Implement a rules engine with these starting rules: new device + transfer > $1,000 within 60 minutes = high; SIM swap or contact change within 24 hours before any transfer = high; breach of a linked email = medium. For high-risk events, call the Python scoring API at `/score`, write the event and score to PostgreSQL, publish to Redis channel `alerts:{user_id}`, and expose a WebSocket at `/ws` that streams alerts to the app. Include unit tests for each rule, structured logging, and a Dockerfile. Explain each package and why it was chosen.

## Phase 3 prompt — Python scoring service

> In Python with FastAPI, build `/score`, which takes an event plus the user's last 30 days of signals and returns a 0–1 risk score with the top three contributing features. Start with a simple XGBoost model trained on synthetic data, with a script to generate that data and a clear path to retrain on real cases.

## Phase 4 prompt — Customer app

> In Next.js with React Three Fiber, rebuild the Phase 1 demo as the real customer dashboard, connected to the `sentinel` WebSocket. Add Plaid Link onboarding, case status, a document vault and bridge-fund history. Then port it to React Native.

## Phase 5 prompt — Team command centre

> Build a dark-mode console for the response team: a 3D globe of live incidents, a case queue sorted by risk and legal deadline, one-click dispute letter generation and bridge-fund approval with two-person sign-off.
