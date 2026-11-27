// Package detect is the pipeline every signal goes through, whatever door it
// came in by (HTTP today, Kafka in production):
//
//	store → rules → score → decide → publish
//
// It also runs the customer's actions: the panic button and bridge funds.
package detect

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"harborline/sentinel/internal/alerts"
	"harborline/sentinel/internal/rules"
	"harborline/sentinel/internal/scoring"
	"harborline/sentinel/internal/signal"
	"harborline/sentinel/internal/store"
)

// Freezer locks an account at the provider (card network or partner bank).
// Harborline can freeze cards and partner accounts; it cannot stop a transfer
// already sent from another bank, which is why disputes and bridge funds exist.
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

// Outcome is what happened to one signal.
type Outcome struct {
	Signal   signal.Signal   `json:"signal"`
	Findings []rules.Finding `json:"findings"`
	Score    scoring.Result  `json:"score"`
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
	Log       *slog.Logger
	Now       func() time.Time
	AlertRisk float64 // a score at or above this alerts even if no rule is high
}

var ErrNoAccounts = errors.New("no linked accounts to lock yet")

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
	history := p.Store.Recent(s.UserID, s.At.Add(-p.Rules.MaxWindow()))
	p.Store.AddSignal(s)

	findings := p.Rules.Evaluate(s, history)
	score, err := p.Scorer.Score(ctx, s, history, findings)
	if err != nil {
		return Outcome{}, fmt.Errorf("score: %w", err)
	}
	out := Outcome{Signal: s, Findings: findings, Score: score}

	sev := rules.Highest(findings)
	p.emit(alerts.Event{Kind: alerts.KindSignal, UserID: s.UserID, AccountID: s.AccountID, AccountName: s.AccountName,
		SignalID: s.ID, Severity: sev, Title: s.Summary(), AmountCents: s.AmountCents, At: s.At})

	if sev >= rules.Medium || score.Risk >= p.AlertRisk {
		if sev < rules.High && score.Risk >= p.AlertRisk {
			sev = rules.High
		}
		reasons := make([]string, 0, len(findings))
		for _, f := range findings {
			reasons = append(reasons, f.Reason)
		}
		title := "Heads up: " + s.Summary()
		if sev == rules.High {
			title = "Threat caught on " + nonEmpty(s.AccountName, "your account")
			if s.Type != signal.Transfer {
				title = "Possible account takeover in progress"
			}
		}
		e := p.emit(alerts.Event{Kind: alerts.KindAlert, UserID: s.UserID, AccountID: s.AccountID, AccountName: s.AccountName,
			SignalID: s.ID, Severity: sev, Risk: score.Risk, Title: title, Reasons: reasons, AmountCents: s.AmountCents})
		out.Alerted, out.Event = true, &e
		p.Log.Info("alert", "user", s.UserID, "severity", sev.String(), "risk", score.Risk, "model", score.Model)
	}
	return out, nil
}

// PanicResult is what the panic button did.
type PanicResult struct {
	Locked []store.Account `json:"locked"`
	Case   store.Case      `json:"case"`
}

// Panic locks every linked account, opens a recovery case and, if the latest
// alert was a transfer, records it as disputed.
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
				Severity: rules.High, Title: nonEmpty(a.Name, a.ID) + " could not be locked automatically. A specialist is calling your bank."})
			continue
		}
		res.Locked = append(res.Locked, locked)
		p.emit(alerts.Event{Kind: alerts.KindLockdown, UserID: userID, AccountID: a.ID, AccountName: a.Name,
			Title: nonEmpty(a.Name, a.ID) + " locked."})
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
	p.emit(alerts.Event{Kind: alerts.KindCase, UserID: userID, CaseID: c.ID, AmountCents: c.DisputedCents, Title: title})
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
	p.emit(alerts.Event{Kind: alerts.KindBridge, UserID: userID, CaseID: c.ID, AmountCents: cents, Title: title})
	return c, nil
}

func nonEmpty(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}
