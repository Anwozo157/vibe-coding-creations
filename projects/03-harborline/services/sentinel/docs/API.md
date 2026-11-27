# Sentinel API contract

Base URL in development: `http://localhost:8080`. All bodies are JSON. Money is always in **cents**.

| Method | Path | What it does |
| --- | --- | --- |
| GET | `/healthz` | Liveness check |
| POST | `/v1/signals` | Ingest one signal; returns the findings, score and any alert |
| GET | `/v1/users/{user}/stream` | Live feed for the app (Server-Sent Events) |
| GET | `/v1/users/{user}/events` | Last 100 feed events, newest first |
| GET | `/v1/users/{user}/accounts` | Linked accounts and lock status |
| POST | `/v1/users/{user}/panic` | Lock every account, open a case, dispute the flagged transfer |
| POST | `/v1/users/{user}/bridge` | Send bridge funds against the open case (cap $5,000) |
| POST | `/v1/demo/{user}/reset` | Demo only: clear the user and link four sample accounts |
| POST | `/v1/demo/{user}/attack` | Demo only: play a scripted account takeover through the real pipeline |

## Signal

```json
{
  "user_id": "tony",
  "account_id": "acct_checking",
  "account_name": "Everyday Checking",
  "type": "transfer",
  "amount_cents": 485000,
  "payee": "J. Doe, Zelle",
  "new_payee": true,
  "device": "Windows laptop",
  "location": "Phoenix, AZ",
  "source": "plaid"
}
```

`type` is one of `login`, `device_change`, `sim_swap`, `contact_change`, `transfer`, `breach`. `id` and `at` are filled in when missing. Unknown fields are rejected.

## Responses

`POST /v1/signals` → `202 Accepted`

```json
{
  "signal": { "...": "the stored signal" },
  "findings": [
    {"rule": "new_device_large_transfer", "severity": "high", "reason": "$4,850.00 transfer 2 min after a new device signed in"}
  ],
  "score": {"risk": 0.98, "top_factors": ["new_device_large_transfer", "sim_swap_then_transfer", "large_new_payee"], "model": "heuristic-v1"},
  "alerted": true,
  "alert": {"kind": "alert", "severity": "high", "title": "Threat caught on Everyday Checking", "...": "..."}
}
```

Errors: `400` malformed JSON, `422` invalid signal, `409` action not possible yet (e.g. panic with no linked accounts, bridge before a case, bridge over the cap or sent twice). Every error body is `{"error": "plain-English reason"}`.

## Stream events

Each SSE message has `event: <kind>` and `data: <Event JSON>`. Kinds: `signal`, `alert`, `lockdown`, `case`, `bridge`. A comment ping is sent every 15 s to keep proxies from closing the connection.

## Rules (fast path)

| Rule | Fires when | Severity |
| --- | --- | --- |
| `new_device_large_transfer` | Transfer over $1,000 within 60 min of a new device | High |
| `sim_swap_then_transfer` | Any transfer within 24 h of a SIM swap | High |
| `contact_change_then_transfer` | Any transfer within 24 h of an email/phone change | High |
| `transfer_velocity` | 3 or more transfers within 10 min | High |
| `large_new_payee` | $2,500 or more to a never-paid payee | Medium |
| `sim_swap`, `contact_change`, `breach_exposure` | The precursor itself | Medium |
| `new_device` | A device not seen before | Low |

An alert is raised for any medium or high finding, or when the risk score reaches `ALERT_RISK` (default 0.7).

## Configuration

| Env var | Default | Meaning |
| --- | --- | --- |
| `ADDR` | `:8080` | Listen address |
| `SCORER_URL` | empty | Python model service; empty uses the built-in heuristic |
| `ALERT_RISK` | `0.7` | Score that raises an alert on its own |
| `ALLOW_ORIGIN` | `*` | CORS origin for the browser app; set to your domain in production |
| `DEMO` | `on` | Set to `off` in production to remove `/v1/demo/*` |
| `LOG_LEVEL` | `info` | `debug` logs every request |
