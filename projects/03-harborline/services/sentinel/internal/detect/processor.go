// Package detect is the pipeline every signal goes through, whatever door it
// came in by (HTTP today, Kafka in production):
//
//	posture → rules → score → decide → record (ledger) → publish
//
// It also runs the customer's actions: the panic button, bridge funds,
// cooling-off holds with a trusted contact, and the silent duress lockdown.
package detect

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"harborline/sentinel/internal/alerts"
	"harborline/sentinel/internal/chain"
	"harborline/sentinel/internal/ledger"
	"harborline/sentinel/internal/posture"
	"harborline/sentinel/internal/rules"
	"harborline/sentinel/internal/scoring"
	"harborline/sentinel/internal/signal"
	"harborline/sentinel/internal/store"
)

// Action is what Sentinel decided to do about a signal.
type Action string

const (
	Allow    Action = "allow"    // nothing to see
	Warn     Action = "warn"     // tell the customer, let it proceed
	Alert    Action = "alert"    // urgent alert; the customer can hit the panic button
	Block    Action = "block"    // stopped before it happened (wallet request, poisoned address)
	Hold     Action = "hold"     // paused for the trusted contact (cooling-off)
	Lockdown Action = "lockdown" // every account locked
)

// Freezer locks an account at the provider: card network, partner bank,
// exchange (withdrawal freeze) or wallet (revoke approvals). Harborline cannot
// stop a transfer already sent from another bank; disputes and bridge funds
// cover that gap.
type Freezer interface {
	Freeze(ctx context.Context, userID string, acct store.Account) error
}

// LogFreezer records the freeze without calling a provider (demo and tests).
type LogFreezer struct{ Log *slog.Logger }

func (f LogFreezer) Freeze(_ context.Context, userID string, a store.Account) error {
	if f.Log != nil {
		f.Log.Info("freeze requested", "user", userID, "account", a.ID)
	}
	return nil
}

// Decision is Sentinel's verdict on one signal.
type Decision struct {
	Action      Action  `json:"action"`
	Explanation string  `json:"explanation"`
	Intent      string  `json:"intent,omitempty"`
	LookAlikeOf string  `json:"look_alike_of,omitempty"`
	HoldID      string  `json:"hold_id,omitempty"`
	LedgerSeq   int64   `json:"ledger_seq"`
	LedgerHash  string  `json:"ledger_hash"`
	Posture     string  `json:"posture"`
	Risk        float64 `json:"risk"`
}

// Outcome is everything that happened to one signal.
type Outcome struct {
	Signal   signal.Signal   `json:"signal"`
	Findings []rules.Finding `json:"findings"`
	Score    scoring.Result  `json:"score"`
	Posture  posture.Posture `json:"posture"`
	Decision Decision        `json:"decision"`
	Alerted  bool            `json:"alerted"`
	Event    *alerts.Event   `json:"alert,omitempty"`
}

// Processor wires the stages together.
type Processor struct {
	Rules     *rules.Engine
	Scorer    scoring.Scorer
	Store     store.Store
	Pub       alerts.Publisher
	Freezer   Freezer
	Ledger    *ledger.Ledger
	Log       *slog.Logger
	Now       func() time.Time
	AlertRisk float64       // a score at or above this alerts even if no rule is high
	HoldFor   time.Duration // cooling-off length; default 24h
}

var (
	ErrNoAccounts  = errors.New("no linked accounts to lock yet")
	ErrHoldDecided = errors.New("this hold was already decided")
)

// OpsChannel is where events go that must not appear on the customer's own
// screen (for example during a duress lockdown, when someone may be watching it).
func OpsChannel(userID string) string { return "ops:" + userID }

func NewID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func (p *Processor) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now().UTC()
}

func (p *Processor) emit(e alerts.Event) alerts.Event {
	if e.ID == "" {
		e.ID = NewID("evt")
	}
	if e.At.IsZero() {
		e.At = p.now()
	}
	p.Store.AddEvent(e)
	p.Pub.Publish(e)
	return e
}

func (p *Processor) record(e ledger.Entry) ledger.Entry {
	e.RulesVersion = rules.Version
	if e.At.IsZero() {
		e.At = p.now()
	}
	return p.Ledger.Append(e)
}

func ruleNames(fs []rules.Finding) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		out = append(out, f.Rule)
	}
	return out
}

func reasons(fs []rules.Finding) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		out = append(out, f.Reason)
	}
	return out
}

// Process runs one signal through the pipeline.
func (p *Processor) Process(ctx context.Context, s signal.Signal) (Outcome, error) {
	if err := s.Validate(); err != nil {
		return Outcome{}, err
	}
	if s.ID == "" {
		s.ID = NewID("sig")
	}
	if s.At.IsZero() {
		s.At = p.now()
	}
	window := p.Rules.MaxWindow()
	if posture.Window > window {
		window = posture.Window
	}
	history := p.Store.Recent(s.UserID, s.At.Add(-window))
	before := posture.Assess(s.At, history)
	p.Store.AddSignal(s)
	after := posture.Assess(s.At, append(history, s))

	if s.Type == signal.Duress {
		return p.duress(ctx, s, after)
	}

	saved := p.Store.SavedAddresses(s.UserID)
	findings := p.Rules.EvaluateContext(s, rules.Context{History: history, SavedAddresses: saved})

	// One threat level across every rail: while it is raised, a medium
	// finding on anything that moves or exposes money is treated as high.
	movesMoney := s.Type.Outbound() || s.Type == signal.AddressAdded || s.Type == signal.WalletSignature
	if movesMoney && after.Level >= posture.Elevated && rules.Highest(findings) == rules.Medium {
		findings = append([]rules.Finding{{Rule: "posture_escalation", Severity: rules.High, Reason: after.Describe()}}, findings...)
	}

	score, err := p.Scorer.Score(ctx, scoring.Input{Signal: s, History: history, Findings: findings, SavedAddresses: saved})
	if err != nil {
		return Outcome{}, fmt.Errorf("score: %w", err)
	}
	// The model is a second opinion. When it agrees with a rule, the finding
	// becomes high. When it is worried and no rule fired, the customer is
	// warned with the model's own reasons, but nothing is blocked on the model alone.
	ruleFired := len(findings) > 0
	if !ruleFired && movesMoney && score.Risk >= p.AlertRisk {
		why := "Our risk model rates this unusual"
		if labels := score.Labels(); len(labels) > 0 {
			why += ": " + strings.Join(labels, "; ")
		}
		findings = append(findings, rules.Finding{Rule: "model_risk", Severity: rules.Medium,
			Reason: fmt.Sprintf("%s (risk %.2f).", why, score.Risk)})
	}
	sev := rules.Highest(findings)
	if sev < rules.High && score.Risk >= p.AlertRisk && ruleFired {
		sev = rules.High
	}

	out := Outcome{Signal: s, Findings: findings, Score: score, Posture: after}
	d := Decision{Action: Allow, Posture: after.Level.String(), Risk: score.Risk, Explanation: "No warning signs."}
	if s.Type == signal.WalletSignature {
		d.Intent = chain.Decode(s).Summary
	}
	if s.ToAddress != "" {
		if imp, ok := chain.FindImpersonated(s.ToAddress, saved); ok {
			d.LookAlikeOf = imp
		}
	}
	d.Action, d.Explanation = p.decide(s, findings, sev, after)

	// Feed line for the observation itself.
	p.emit(alerts.Event{Kind: alerts.KindSignal, UserID: s.UserID, AccountID: s.AccountID, AccountName: s.AccountName,
		SignalID: s.ID, Severity: sev, Title: s.Summary(), AmountCents: s.AmountCents, ToAddress: s.ToAddress, At: s.At})

	if after.Level > before.Level {
		p.emit(alerts.Event{Kind: alerts.KindPosture, UserID: s.UserID, Posture: after.Level.String(),
			Severity: rules.Medium, Title: after.Describe(), Reasons: after.Reasons})
	}

	// Record every decision, including "allow": an auditor needs the full picture.
	entry := ledger.Entry{UserID: s.UserID, SignalID: s.ID, Action: string(d.Action), Severity: sev.String(),
		Risk: score.Risk, Rules: ruleNames(findings), Model: score.Model, Detail: d.Explanation}

	if d.Action == Hold {
		g := p.Store.Guardian(s.UserID)
		h := p.Store.AddHold(store.Hold{UserID: s.UserID, SignalID: s.ID, AccountName: s.AccountName, Asset: s.Asset,
			ToAddress: s.ToAddress, AmountCents: s.AmountCents, Status: "pending", Guardian: g,
			Until: s.At.Add(p.holdFor()), Reasons: reasons(findings)})
		d.HoldID = h.ID
		entry.Detail = fmt.Sprintf("%s Hold %s.", d.Explanation, h.ID)
	}
	rec := p.record(entry)
	d.LedgerSeq, d.LedgerHash = rec.Seq, rec.Hash
	out.Decision = d

	if d.Action == Allow {
		return out, nil
	}
	kind, title := alerts.KindAlert, ""
	switch d.Action {
	case Block:
		kind, title = alerts.KindBlock, "Blocked before it happened"
	case Hold:
		kind, title = alerts.KindHold, "Paused: possible scam in progress"
	case Alert:
		title = alertTitle(s)
	case Warn:
		title = "Heads up: " + s.Summary()
	}
	e := p.emit(alerts.Event{Kind: kind, UserID: s.UserID, AccountID: s.AccountID, AccountName: s.AccountName,
		SignalID: s.ID, Severity: sev, Risk: score.Risk, Title: title, Reasons: reasons(findings),
		AmountCents: s.AmountCents, HoldID: d.HoldID, Intent: d.Intent, ToAddress: s.ToAddress,
		LookAlikeOf: d.LookAlikeOf, Guardian: p.Store.Guardian(s.UserID), Posture: d.Posture,
		Model: score.Model, Factors: score.Labels(), LedgerSeq: rec.Seq, LedgerHash: rec.Hash})
	out.Alerted, out.Event = true, &e
	p.Log.Info("decision", "user", s.UserID, "action", d.Action, "severity", sev.String(), "risk", score.Risk, "rules", ruleNames(findings))
	return out, nil
}

// decide maps findings to an action. The order matters: a poisoned address is
// a mistake to stop outright; a cash-out with no takeover signs is usually the
// customer being coached by a scammer, so it is paused for a second opinion
// rather than blocked against their will.
func (p *Processor) decide(s signal.Signal, fs []rules.Finding, sev rules.Severity, pst posture.Posture) (Action, string) {
	takeover := pst.Level >= posture.Elevated
	switch s.Type {
	case signal.WalletSignature:
		switch {
		case sev >= rules.High:
			return Block, "Wallet request blocked before signing. Nothing left the wallet."
		case sev >= rules.Low:
			return Warn, "Wallet request allowed with a warning."
		}
	case signal.AddressAdded:
		if sev >= rules.High {
			return Block, "New withdrawal address was not saved."
		}
	case signal.CryptoWithdrawal:
		switch {
		case rules.Has(fs, "address_poisoning"):
			return Block, "Withdrawal stopped: the address only imitates a saved one."
		case sev >= rules.High && takeover && !rules.Has(fs, "cash_out_chain"):
			return Block, "Withdrawal stopped: account takeover signs are active."
		case sev >= rules.High:
			return Hold, "Withdrawal paused for the cooling-off period while the trusted contact confirms."
		case sev == rules.Medium && pst.Level == posture.Critical:
			return Hold, "Withdrawal paused because protection is at its highest level."
		case sev == rules.Medium:
			return Warn, "Withdrawal allowed with a warning."
		}
	case signal.Transfer:
		switch {
		case sev >= rules.High:
			return Alert, "Transfer flagged. The customer was alerted and can lock everything."
		case sev == rules.Medium:
			return Warn, "Transfer allowed with a warning."
		}
	default:
		if sev >= rules.Medium {
			return Alert, "Warning sign recorded and the customer was alerted."
		}
	}
	return Allow, "No warning signs."
}

func (p *Processor) holdFor() time.Duration {
	if p.HoldFor > 0 {
		return p.HoldFor
	}
	return 24 * time.Hour
}

// ResolveHold records the trusted contact's (or customer's) decision.
func (p *Processor) ResolveHold(_ context.Context, id string, release bool, by string) (store.Hold, error) {
	h, ok := p.Store.GetHold(id)
	if !ok {
		return store.Hold{}, fmt.Errorf("hold %s not found", id)
	}
	if h.Status != "pending" {
		return h, ErrHoldDecided
	}
	h.Status, h.DecidedBy = "cancelled", by
	title := fmt.Sprintf("%s declined the withdrawal. It was cancelled and your %s stays where it is.", nonEmpty(by, "Your trusted contact"), signal.Dollars(h.AmountCents))
	if release {
		h.Status = "released"
		title = fmt.Sprintf("%s confirmed the withdrawal. %s was released.", nonEmpty(by, "Your trusted contact"), signal.Dollars(h.AmountCents))
	}
	if err := p.Store.UpdateHold(h); err != nil {
		return store.Hold{}, err
	}
	rec := p.record(ledger.Entry{UserID: h.UserID, SignalID: h.SignalID, Action: "hold_" + h.Status, Detail: title + " Hold " + h.ID + "."})
	p.emit(alerts.Event{Kind: alerts.KindRelease, UserID: h.UserID, HoldID: h.ID, AccountName: h.AccountName,
		AmountCents: h.AmountCents, Title: title, Guardian: by, LedgerSeq: rec.Seq, LedgerHash: rec.Hash})
	return h, nil
}

// duress locks everything without telling whoever may be holding the phone.
// Customer-facing events are suppressed; operations and the trusted contact
// get the full story on the ops channel.
func (p *Processor) duress(ctx context.Context, s signal.Signal, pst posture.Posture) (Outcome, error) {
	ops := OpsChannel(s.UserID)
	var locked int
	for _, a := range p.Store.Accounts(s.UserID) {
		acct, changed := p.Store.LockAccount(s.UserID, a.ID, s.At)
		if !changed {
			continue
		}
		if err := p.Freezer.Freeze(ctx, s.UserID, acct); err != nil {
			p.Log.Error("duress freeze failed", "user", s.UserID, "account", a.ID, "err", err)
			continue
		}
		locked++
	}
	g := nonEmpty(p.Store.Guardian(s.UserID), "the trusted contact")
	detail := fmt.Sprintf("Duress PIN: %d accounts locked silently; %s and the response team alerted.", locked, g)
	rec := p.record(ledger.Entry{UserID: s.UserID, SignalID: s.ID, Action: string(Lockdown), Severity: rules.High.String(),
		Rules: []string{"duress"}, Detail: detail})
	e := p.emit(alerts.Event{Kind: alerts.KindLockdown, UserID: ops, SignalID: s.ID, Severity: rules.High,
		Title: detail, Guardian: g, Posture: pst.Level.String(), LedgerSeq: rec.Seq, LedgerHash: rec.Hash})
	return Outcome{Signal: s, Findings: []rules.Finding{{Rule: "duress", Severity: rules.High, Reason: detail}}, Posture: pst,
		Decision: Decision{Action: Lockdown, Explanation: detail, LedgerSeq: rec.Seq, LedgerHash: rec.Hash, Posture: pst.Level.String()},
		Alerted:  true, Event: &e}, nil
}

// PanicResult is what the panic button did.
type PanicResult struct {
	Locked []store.Account `json:"locked"`
	Case   store.Case      `json:"case"`
}

func lockTitle(a store.Account) string {
	name := nonEmpty(a.Name, a.ID)
	switch a.Rail {
	case "exchange":
		return name + ": withdrawals frozen."
	case "wallet":
		return name + ": risky approvals queued to revoke. One signature confirms it."
	}
	return name + " locked."
}

// Panic locks every linked account, opens a case and, if the latest alert was
// a bank transfer, records it as disputed.
func (p *Processor) Panic(ctx context.Context, userID string) (PanicResult, error) {
	accts := p.Store.Accounts(userID)
	if len(accts) == 0 {
		return PanicResult{}, ErrNoAccounts
	}
	var res PanicResult
	for _, a := range accts {
		locked, changed := p.Store.LockAccount(userID, a.ID, p.now())
		if !changed {
			continue
		}
		if err := p.Freezer.Freeze(ctx, userID, locked); err != nil {
			p.Log.Error("freeze failed", "user", userID, "account", a.ID, "err", err)
			p.emit(alerts.Event{Kind: alerts.KindLockdown, UserID: userID, AccountID: a.ID, AccountName: a.Name,
				Severity: rules.High, Title: nonEmpty(a.Name, a.ID) + " could not be locked automatically. A specialist is calling the provider."})
			continue
		}
		res.Locked = append(res.Locked, locked)
		p.emit(alerts.Event{Kind: alerts.KindLockdown, UserID: userID, AccountID: a.ID, AccountName: a.Name, Title: lockTitle(locked)})
	}

	var trigger *alerts.Event
	for _, e := range p.Store.Events(userID, 50) {
		if e.Kind == alerts.KindAlert {
			e := e
			trigger = &e
			break
		}
	}
	c := p.Store.OpenCase(userID, p.now(), "")
	title := fmt.Sprintf("Case %s opened. A response specialist is assigned.", c.ID)
	if trigger != nil {
		c.TriggerEventID = trigger.ID
		if trigger.AmountCents > 0 {
			c.DisputedCents, c.Status = trigger.AmountCents, "disputed"
			title = fmt.Sprintf("Case %s opened. Dispute for %s filed with your bank under Regulation E.",
				c.ID, signal.Dollars(trigger.AmountCents))
		}
		_ = p.Store.UpdateCase(c)
	}
	res.Case = c
	rec := p.record(ledger.Entry{UserID: userID, Action: string(Lockdown), Detail: fmt.Sprintf("Panic button: %d accounts locked. %s", len(res.Locked), title)})
	p.emit(alerts.Event{Kind: alerts.KindCase, UserID: userID, CaseID: c.ID, AmountCents: c.DisputedCents, Title: title,
		LedgerSeq: rec.Seq, LedgerHash: rec.Hash})
	return res, nil
}

// MaxBridgeCents caps launch-phase bridge funds (see business plan §14).
const MaxBridgeCents = 500_000

// Bridge sends emergency funds against the open case.
func (p *Processor) Bridge(_ context.Context, userID string, cents int64) (store.Case, error) {
	c, ok := p.Store.LatestCase(userID)
	if !ok {
		return store.Case{}, errors.New("open a case with the panic button before sending bridge funds")
	}
	if cents <= 0 || cents > MaxBridgeCents {
		return store.Case{}, fmt.Errorf("bridge amount must be between $0.01 and %s", signal.Dollars(MaxBridgeCents))
	}
	if c.BridgedCents > 0 {
		return c, errors.New("bridge funds were already sent for this case")
	}
	c.BridgedCents, c.Status = cents, "bridged"
	if err := p.Store.UpdateCase(c); err != nil {
		return store.Case{}, err
	}
	title := fmt.Sprintf("Bridge funds of %s sent to your Harborline card. Available now.", signal.Dollars(cents))
	if c.DisputedCents > 0 {
		title += fmt.Sprintf(" Repaid when your bank refunds the disputed %s.", signal.Dollars(c.DisputedCents))
	}
	rec := p.record(ledger.Entry{UserID: userID, Action: "bridge", Detail: title + " Case " + c.ID + "."})
	p.emit(alerts.Event{Kind: alerts.KindBridge, UserID: userID, CaseID: c.ID, AmountCents: cents, Title: title,
		LedgerSeq: rec.Seq, LedgerHash: rec.Hash})
	return c, nil
}

// alertTitle names what happened without overstating it.
func alertTitle(s signal.Signal) string {
	switch s.Type {
	case signal.SIMSwap:
		return "SIM swap on your number: protection raised"
	case signal.ContactChange:
		return "Contact details changed: protection raised"
	case signal.Breach:
		return "Your login was exposed in a data leak"
	case signal.DeviceChange, signal.Login:
		return "Unfamiliar sign-in on " + nonEmpty(s.AccountName, "your account")
	}
	return "Threat caught on " + nonEmpty(s.AccountName, "your account")
}

func nonEmpty(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}
