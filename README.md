# ✨ Vibe Coding Creations
*Curated & Crafted by Antonio Nwozo*

A portfolio hub of modern, AI-assisted "vibe coding" applications, interactive dashboards, and cloud/network engineering interfaces.

---

## 🚀 Projects Index

| # | Project Name | Tech Stack | Highlights |
| :---: | :--- | :--- | :--- |
| **01** | **[NewConnect Wireless Showcase](./projects/01-newconnect-wireless-showcase)** | React 18, Tailwind CSS, Lucide, Vite | Carrier-grade fixed-wireless & mmWave hardware catalog (Siklu, Ubiquiti, Mimosa) with deep technical specs. |
| **02** | **[AetherVault Command Center](./projects/02-aethervault-command-center)** | React, TypeScript, Framer Motion, Tailwind, Vite | Cybernetic Disaster Recovery HUD with live telemetry tickers, RPO/RTO streaming, and multi-stage failover simulation. |
| **03** | **[Harborline](./projects/03-harborline)** | Go, Python (scikit-learn), Three.js, SSE, SHA-256 ledger | Cross-rail protection for bank, exchange and wallet: takeover detection, pre-sign crypto blocking, scam holds, tamper-evident audit, 3D demo. |

---

## 📡 01. NewConnect Wireless Showcase
An interactive, high-end dark-mode showcase platform for carrier-grade microwave and millimeter-wave (mmWave) wireless infrastructure.
- **Hardware Catalog:** Siklu EtherHaul 8010 FX (10 Gbps E-Band), Ubiquiti AirFiber 60 XR, Mimosa, and IgniteNet.
- **Deep Technical Specs:** Dynamic modal cards inspecting frequency bands, full-duplex throughput, link budgets, and sub-10-microsecond latency profiles.
- **Run Locally:**
  ```bash
  cd projects/01-newconnect-wireless-showcase
  npm install
  npm run dev
  ```

---

## 🛡️ 02. AetherVault Command Center
A high-tech cybernetic Disaster Recovery simulation HUD and telemetry command center.
- **Live State Machine:** Real-time stream tracking `ACTIVE_SYNC` $\to$ `QUIESCE_AND_SNAPSHOT` $\to$ `HYDRATING_TARGET` $\to$ `DNS_CUTOVER` $\to$ `TARGET_SECURED`.
- **Telemetry Stream:** Live fluctuating RPO (`0.1s - 0.5s`) and estimated RTO countdown.
- **Physics & Motion:** Custom cybernetic radar rings, glowing status badges, and smooth state transitions powered by Framer Motion.
- **Run Locally:**
  ```bash
  cd projects/02-aethervault-command-center
  npm install
  npm run dev
  ```

---

## 🌊 03. Harborline
*Your bank wrote a disclaimer. We wrote a promise.* A backup plan for the backup plan when bank accounts get hacked.
- **Sentinel (Go):** Real-time detection engine. Rules catch account-takeover patterns (new device + large transfer, SIM swap + transfer, payment velocity), score risk with a model-or-heuristic fallback, and stream alerts live.
- **Panic Button & Bridge Funds:** One call locks every linked account, opens a case, files the dispute and sends capped emergency funds.
- **Digital Assets:** Blocks drainer signatures before signing (decoded into plain English), catches look-alike addresses, and pauses bank → exchange → new-wallet cash-outs for a trusted contact.
- **Risk Model:** Calibrated gradient-boosted model in Python that gives an independent second opinion with plain-English reason codes, quality-gated and documented in a model card.
- **Enterprise Controls:** One threat level across rails, silent duress lockdown, API-key auth, and a SHA-256 hash-chained decision ledger with a verify endpoint.
- **3D Demo:** Three stories (account takeover, wallet drain, scam in progress), with money visibly flowing and freezing mid-flight. Runs standalone or live against Sentinel.
- **Run Locally:**
  ```bash
  cd projects/03-harborline/services/sentinel
  make test    # tests with race detector
  make demo    # then open http://localhost:5173/?live=1
  ```
