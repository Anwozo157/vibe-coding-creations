# Sentinel API contract

Base URL in development: `http://localhost:8080`. All bodies are JSON. Money is always US-dollar value in **cents**, for bank and crypto alike, so risk compares on one scale. Rules version: `2026.11-r2`.

## Endpoints

| Method | Path | What it does |
| --- | --- | --- |
| GET | `/healthz` | Liveness check (never needs a key) |
| POST | `/v1/signals` | Ingest one signal from any rail; returns findings, score, posture and decision |
| POST | `/v1/precheck` | For wallets and exchanges: ask before letting a signature, withdrawal, new address or transfer through. Answers with `proceed` and a plain-English explanation |
| GET | `/v1/users/{user}/stream` | Live feed for the app (Server-Sent Events) |
| GET | `/v1/users/{user}/events` | Last 100 feed events, newest first |
| GET | `/v1/users/{user}/accounts` | Linked accounts, their rail and lock status |
| GET | `/v1/users/{user}/posture` | Current threat level across all rails, with reasons |
| POST | `/v1/users/{user}/guardian` | Set the trusted contact `{"name": "Maria N."}` |
| POST | `/v1/users/{user}/addresses` | Save a trusted withdrawal address `{"address": "0x…"}` |
| POST | `/v1/users/{user}/panic` | Lock every account (bank lock, exchange withdrawal freeze, wallet revoke queue), open a case, dispute the flagged transfer |
| POST | `/v1/users/{user}/bridge` | Send bridge funds against the open case (cap $5,000) |
| POST | `/v1/holds/{id}/decision` | Trusted contact answers a hold `{"release": false, "by": "Maria N."}` |
| GET | `/v1/audit?user=&limit=` | Decision ledger entries, newest first |
| GET | `/v1/audit/verify` | Recompute every hash and link; returns `ok`, `entries`, `head`, or where it broke |
| POST | `/v1/demo/{user}/reset` | Demo only: clear the user, link 5 sample accounts, save a cold-wallet address, name a trusted contact |
| POST | `/v1/demo/{user}/scenario/{name}` | Demo only: play `takeover`, `wallet` or `scam` through the real pipeline |

## Signal

```json
{
  "user_id": "tony",
  "account_id": "acct_wallet",
  "account_name": "Self-Custody Wallet",
  "rail": "wallet",
  "type": "wallet_signature",
  "method": "permit2",
  "spender": "0x3f9A2b7C1d8E4f6A0b5C9e3D7a1F2c8B6d4Ec4e1",
  "asset": "USDC",
  "unlimited": true,
  "amount_cents": 1825000,
  "chain": "ethereum",
  "origin": "claim-eth-rewards.xyz"
}
```

| `type` | Rail | Required extras |
| --- | --- | --- |
| `login`, `device_change`, `sim_swap`, `contact_change`, `breach` | identity | none |
| `transfer` | bank | `amount_cents`; optional `payee_type`: `person`, `exchange`, `crypto_atm` |
| `address_added` | exchange | `to_address` |
| `crypto_withdrawal` | exchange or wallet | `amount_cents`, `to_address`, `asset` |
| `wallet_signature` | wallet | `method` (`permit`, `permit2`, `approve`, `increase_allowance`, `set_approval_for_all`, `eip7702_delegate`, `transfer`) and `spender` (or `to_address` for `transfer`) |
| `duress` | customer | none. Triggers a silent lockdown |

`id` and `at` are filled in when missing. Unknown fields are rejected.

## Decisions

Every processed signal gets a decision, recorded in the ledger:

| `action` | Meaning |
| --- | --- |
| `allow` | No warning signs |
| `warn` | Proceeds, customer is told why |
| `alert` | Urgent; customer can press the panic button |
| `block` | Stopped before it happened (drainer signature, look-alike address, crypto out during a takeover) |
| `hold` | Paused for the cooling-off period (`HOLD_FOR`, default 24 h) until the trusted contact answers |
| `lockdown` | Every account locked (panic button or duress) |

`POST /v1/precheck` → `200 OK`

```json
{
  "proceed": false,
  "decision": {
    "action": "block",
    "explanation": "Wallet request blocked before signing. Nothing left the wallet.",
    "intent": "Lets 0x3f9A…c4e1 take ALL of your USDC, now or later, without asking you again. It costs nothing to sign, which is why scammers like it.",
    "posture": "elevated",
    "risk": 0.75,
    "ledger_seq": 13,
    "ledger_hash": "9b1e…"
  },
  "reasons": ["Lets 0x3f9A…c4e1 take ALL of your USDC, …"]
}
```

Errors: `400` malformed JSON, `401` missing or wrong API key, `404` unknown hold or scenario, `409` action not possible (panic with no accounts, bridge before a case or over the cap, hold already decided), `422` invalid signal. Every error body is `{"error": "plain-English reason"}`.

## Stream events

Each SSE message has `event: <kind>` and `data: <Event JSON>`.

| Kind | When | Useful fields |
| --- | --- | --- |
| `signal` | Anything observed | `title`, `severity` |
| `posture` | Threat level went up | `posture`, `reasons` |
| `alert` | Urgent warning | `risk`, `reasons` |
| `block` | Stopped before it happened | `intent`, `to_address`, `look_alike_of` |
| `hold` | Paused for the trusted contact | `hold_id`, `guardian`, `reasons` |
| `release` | Hold answered | `title` says released or cancelled |
| `lockdown`, `case`, `bridge` | Panic button flow | `case_id`, `amount_cents` |

Decision events carry `ledger_seq` and `ledger_hash`, plus `model` (which scorer rated it) and `factors` (the model's own reasons, independent of the rules). During a duress lockdown nothing is sent to the customer's stream; events go to the `ops:{user}` stream for the response team. A comment ping is sent every 15 s.

## Rules (fast path)

| Rule | Fires when | Severity |
| --- | --- | --- |
| `new_device_large_transfer` / `_crypto` | Over $1,000 out within 60 min of a new device | High |
| `sim_swap_then_transfer` / `_crypto` / `_address` | Money out, or a new withdrawal address, within 24 h of a SIM swap | High |
| `contact_change_then_…` | Same, after an email or phone change | High |
| `new_device_then_address` | Withdrawal address saved within 60 min of a new device | High |
| `transfer_velocity` | 3 or more transfers within 10 min | High |
| `cash_out_chain` | Crypto to a never-used address within 6 h of a bank transfer into the customer's exchange covering at least half of it | High |
| `address_poisoning` | Destination copies a saved address's first and last 4 characters but differs in between | High |
| `drainer_signature` | Unlimited permit/permit2/approve, collection-wide NFT approval, or EIP-7702 delegation | High |
| `duress` | Duress PIN entered | High |
| `posture_escalation` | A medium finding on a money move while the threat level is raised | High |
| `model_risk` | No rule fired, but the risk model rates a money move 0.70 or more (reason text carries the model's own reasons) | Medium |
| `large_new_payee` | $2,500 or more to a never-paid payee | Medium |
| `crypto_atm_payment` | $500 or more into a crypto ATM | Medium |
| `new_address_withdrawal` | $1,000 or more to a never-used address | Medium |
| `sim_swap`, `contact_change`, `breach_exposure` | The warning sign itself | Medium |
| `new_device`, `limited_approval` | A new device; a capped token approval | Low |

## Threat level (posture)

| Warning sign | Points | Counts for |
| --- | --- | --- |
| SIM swap | 3 | 24 h |
| Contact change | 2 | 24 h |
| Data leak | 2 | 7 days |
| New device | 1 | 1 h |
| Duress | 10 | 72 h |

2 or more points = **elevated**, 5 or more = **critical**.

## Configuration

| Env var | Default | Meaning |
| --- | --- | --- |
| `ADDR` | `:8080` | Listen address |
| `API_KEY` | empty | When set, every `/v1` route needs `Authorization: Bearer <key>` (streams may use `?key=`) |
| `SCORER_URL` | empty | Risk model service (`services/scorer`); empty uses the built-in heuristic |
| `SCORER_TIMEOUT` | `300ms` | How long to wait for the model before falling back to the heuristic |
| `ALERT_RISK` | `0.7` | Score that raises an alert on its own |
| `HOLD_FOR` | `24h` | Cooling-off length for holds |
| `ALLOW_ORIGIN` | `*` | CORS origin for the browser app; set to your domain in production |
| `DEMO` | `on` | Set to `off` in production to remove `/v1/demo/*` |
| `LOG_LEVEL` | `info` | `debug` logs every request |

## Risk model contract

Sentinel calls `POST {SCORER_URL}/score` for every signal with `{"signal", "history", "findings", "saved_addresses"}` and expects `{"risk": 0–1, "top_factors": [...], "factors": [{"name", "label", "impact"}], "model": "..."}`. A response without `model`, or a risk outside 0–1, counts as a failure. On any failure or timeout Sentinel scores with `heuristic-v1` and logs a warning. See `services/scorer/README.md` for how the score feeds decisions.
