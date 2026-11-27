# Harborline for digital assets

**One shield over the bank, the exchange and the wallet.**

## Why crypto needs a different approach

A stolen bank transfer can be disputed. A crypto transfer is final: there is no Regulation E, no chargeback and no bank to refund it. So for digital assets Harborline puts almost all of its weight on stopping things **before** they happen, and keeps bridge money for the bank rail, where refunds repay it.

## What the market offers today

Protection exists, but every product guards one place:

| Product | What it covers | Where it stops |
| --- | --- | --- |
| Coinbase One account protection | Tiers up to $250,000 | Only transfers signed solely by Coinbase |
| Crypto.com account protection | Up to $1 million | Only if the customer completed specific security steps |
| MetaMask Transaction Shield | $9.99/mo, up to $10,000 | Only transactions MetaMask approved, about 55% of them |
| Kerberus Sentinel3 | Browser extension, up to $30,000 | Only sites it failed to flag |
| Coincover, Nexus Mutual | Insurance-style cover | Fine print; losses under duress often excluded |

Sources: Insurance Journal / Bloomberg (Mar 2026), Kerberus docs, Coincover. Figures change often, so verify them on official pages before using them in a pitch.

Scam Sniffer counted **$83.85M** stolen through crypto phishing in 2025 across **106,106 victims**. Permit-style signatures caused the largest losses, and attacks are moving toward social engineering, which a single wallet cannot see.

## What Harborline does that others do not

| # | Capability | Why it is different | In the code |
| --- | --- | --- | --- |
| 1 | **Cross-rail cash-out detection** | The usual scam route is bank → the customer's own exchange → a brand-new wallet within hours. A bank sees only the first hop and a wallet only the last. Harborline sees the chain. | `rules`: `cash_out_chain` |
| 2 | **One threat level for every rail** | A SIM swap or data leak raises protection on the bank, the exchange and the wallet at the same moment. While it is raised, medium-risk crypto actions are treated as high. | `posture` package |
| 3 | **Blocked before signing, in plain English** | Wallet requests are decoded into a sentence a person understands, such as "Lets 0x3f9a… take ALL of your USDC, now or later." Unlimited permits, approvals, NFT collection approvals and EIP-7702 delegations are stopped. | `chain.Decode`, `drainer_signature` |
| 4 | **Look-alike address check** | Catches addresses built to copy a saved one: matching first and last characters, different middle. It shows exactly which characters differ. | `chain.LookAlike`, `address_poisoning` |
| 5 | **Cooling-off holds with a trusted contact** | When the customer is the one sending (scam coaching, not takeover), Sentinel does not override them. It pauses the move and asks a person they chose. This mirrors the trusted-contact and temporary-hold rules brokerages already use for elder financial exploitation (FINRA Rules 4512 and 2165). | `detect.Hold`, `ResolveHold` |
| 6 | **Duress PIN** | A decoy code silently locks every account and alerts the trusted contact and response team, while the customer's own screen shows nothing unusual. Insurers commonly exclude losses under duress; this addresses the gap directly. | `detect.duress`, ops channel |
| 7 | **Tamper-evident decision ledger** | Every decision is chained with SHA-256 and records the rules version that made it. Editing or deleting any entry breaks the chain, and `/v1/audit/verify` proves it in one call. This is what model-risk and audit teams ask for first. | `ledger` package |

## How decisions are made

| Situation | Action | Why |
| --- | --- | --- |
| Drainer signature (unlimited permit, collection approval, 7702 delegation) | **Block** | Nothing has moved yet; stopping costs the customer nothing |
| Withdrawal to a look-alike address | **Block** | It is a mistake the customer would never choose knowingly |
| Crypto withdrawal while takeover signs are active | **Block** | Someone else is probably in control |
| Cash-out chain with no takeover signs | **Hold** for 24 h + trusted contact | The customer is likely being coached; a second person breaks the spell |
| Medium risk at critical threat level | **Hold** | Highest protection until the customer is safe |
| Medium risk otherwise | **Warn** | Inform, do not obstruct |

## Honest limits

- Harborline can block a signature only inside a wallet that calls `/v1/precheck` (its own wallet extension or a partner wallet), and can hold an exchange withdrawal only where the exchange integrates. Elsewhere it alerts and guides.
- Revoking approvals still needs one signature from the customer.
- Recovering stolen crypto is rare. Harborline traces and reports, but it does not promise recovery.
- Regulatory references (FINRA rules, Regulation E, the UK's APP reimbursement rules) are context for the pitch, not legal advice. Review them with counsel.

## Who buys this

- **Consumers** holding both bank and crypto accounts, especially people targeted by investment and romance scams.
- **Credit unions and community banks** that see members wiring savings to exchanges and cannot see what happens next. Harborline gives them the rest of the chain under their own brand.
- **Exchanges and wallets** that want a neutral, cross-rail risk signal before releasing withdrawals.
