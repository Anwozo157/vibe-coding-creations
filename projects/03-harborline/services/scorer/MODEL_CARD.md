# Model card: hl-gbm-1.0

**Purpose.** Score how likely one money move or wallet signature is to hand value to an attacker, as a second opinion beside Sentinel's rules. Sentinel alerts when the score reaches 0.70 even if no rule fired as high.

**Algorithm.** scikit-learn `HistGradientBoostingClassifier` (histogram gradient-boosted trees: the same family as XGBoost and LightGBM), wrapped in 3-fold isotonic calibration so a score of 0.9 means about 9 in 10 similar cases were fraud.

**Inputs.** 24 features of raw behaviour: `type_transfer`, `type_crypto_withdrawal`, `type_wallet_signature`, `type_address_added`, `type_other`, `log_amount`, `payee_exchange`, `payee_crypto_atm`, `new_payee`, `signature_danger`, `spender_new`, `dest_new`, `dest_lookalike`, `dest_saved`, `sim_swap_1h`, `sim_swap_24h`, `contact_change_24h`, `new_device_1h`, `new_device_24h`, `breach_7d`, `log_minutes_since_warning`, `outbound_10m`, `outbound_1h`, `bank_to_exchange_ratio_6h`. Sentinel's rule findings are deliberately **not** inputs, so the model is an independent opinion rather than an echo of the rules.

**Explanations.** For each score of 0.20 or more, the model asks "what if" for every warning sign present: the request is rebuilt without the SIM swap, with an ordinary address instead of the look-alike, without the money that arrived from the bank, and so on, then scored again. The three biggest falls in the model's log-odds are returned as reasons with plain-English labels, the way banks give reason codes for decisions.

**Training data.** 29,036 training and 7,260 test examples from a seeded synthetic generator (seed 20261130): six fraud stories and eight everyday stories, with deliberate overlap (porting a number looks like a SIM swap, people buy cars from strangers and approve unlimited spending on real apps) and 1.5% of labels flipped. Fraud share: 21.4%.

## Results on held-out synthetic data

| Metric | Result | Gate |
| --- | --- | --- |
| ROC AUC | 0.9643 | ≥ 0.95 |
| Precision at 0.70 | 0.9675 | ≥ 0.9 |
| Recall at 0.70 | 0.8227 | target 0.85 (**missed**, see below); floor 0.8 |
| False alarms on everyday steps at 0.70 | 0.75% | — |
| ROC AUC, money moves only | 0.9707 | — |
| Brier score (lower is better) | 0.0310 | — |

**Where recall falls short.** The model catches 10% of wallet drains that come with no warning sign beforehand. To behaviour alone, an unlimited approval to a brand-new contract looks the same whether it is a drainer or a new app the customer is trying. Sentinel's `drainer_signature` rule blocks these requests regardless, so the product catches them; the model alone does not. Closing the gap needs a contract-reputation feed (contract age, verified status, known-drainer lists), the next feature to add.

Per story, fraud rows count the attacker's steps (alerted = caught); everyday rows count ordinary steps (alerted = false alarm).

| Story | Kind | Steps | Mean risk | Alerted at 0.70 |
| --- | --- | --- | --- | --- |
| address poisoning | fraud | 137 | 0.98 | 100% |
| coached cash out | fraud | 199 | 0.92 | 96% |
| crypto atm scam | fraud | 168 | 0.88 | 74% |
| takeover bank | fraud | 453 | 0.88 | 90% |
| takeover crypto | fraud | 336 | 0.92 | 94% |
| wallet drain | fraud | 206 | 0.75 | 52% |
| bills | everyday | 834 | 0.02 | 0% |
| crypto send | everyday | 642 | 0.03 | 0% |
| dapp use | everyday | 554 | 0.11 | 1% |
| exchange topup | everyday | 1,074 | 0.02 | 0% |
| new payee purchase | everyday | 248 | 0.04 | 0% |
| new phone | everyday | 666 | 0.04 | 1% |
| small atm | everyday | 85 | 0.18 | 1% |
| warning then normal | everyday | 528 | 0.02 | 0% |

## Demo situations

| Situation | Risk | Top factors |
| --- | --- | --- |
| takeover: $4,850 transfer | 0.96 | Payee you have never paid, SIM swap on your number in the last hour, Large amount ($4,850) |
| wallet drain: unlimited permit2 | 0.98 | Your login was exposed in a data leak this week, Contract you have never approved before, Request could take your whole token balance |
| wallet drain: look-alike withdrawal | 0.99 | Address imitates one you saved, Your login was exposed in a data leak this week |
| scam: bank → exchange → new wallet | 0.96 | Address you have never sent to, Money arrived from your bank and is going straight out, Large amount ($9,800) |
| rent to a known payee | 0.02 | — |
| send to own cold wallet | 0.01 | — |
| exchange top-up | 0.01 | — |
| new phone, then groceries | 0.08 | — |
| $1,500 to a new address, nothing else odd | 0.03 | stays under 0.70, so Sentinel only warns |
| $6,200 to a new address, nothing else odd | 0.03 | stays under 0.70, so Sentinel only warns |
| $4,850 to a new payee, nothing else odd | 0.04 | stays under 0.70, so Sentinel only warns |
| Look-alike address, nothing else odd | 0.99 | Address imitates one you saved, Large amount ($6,200) |

## Limits

- **These metrics prove the pipeline, not real-world accuracy.** The data is synthetic. Real accuracy needs labelled cases from pilot customers; retraining on them is one command.
- The model never sees the website behind a signature request; domain reputation would be a strong next feature.
- Synthetic everyday behaviour is simpler than real life, so expect more false alarms on real data until the model is retrained.
- Models are trained locally from the seed and never committed. `GET /model` reports the SHA-256 of the file being served, and the service refuses a file whose hash does not match.
