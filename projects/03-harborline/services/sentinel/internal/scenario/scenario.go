// Package scenario feeds realistic, clearly fake signals into the real
// pipeline so the demo shows Sentinel actually detecting an attack.
package scenario

import (
	"context"
	"time"

	"harborline/sentinel/internal/detect"
	"harborline/sentinel/internal/signal"
)

// DemoAccounts are the sample accounts used in the investor demo.
var DemoAccounts = []struct{ ID, Name string }{
	{"acct_checking", "Everyday Checking"},
	{"acct_savings", "High-Yield Savings"},
	{"acct_visa", "Visa Credit"},
	{"acct_payroll", "Payroll Deposit"},
}

// Step is one scripted signal and the pause before it.
type Step struct {
	After  time.Duration
	Signal signal.Signal
}

// Link records a routine sign-in on each demo account so Sentinel knows them.
func Link(ctx context.Context, p *detect.Processor, userID string) error {
	for _, a := range DemoAccounts {
		if _, err := p.Process(ctx, signal.Signal{UserID: userID, AccountID: a.ID, AccountName: a.Name,
			Type: signal.Login, Device: "iPhone 16", Location: "Hyattsville, MD", Source: "plaid"}); err != nil {
			return err
		}
	}
	return nil
}

// AccountTakeover is the classic sequence: new device, SIM swap, then money out.
func AccountTakeover(userID string) []Step {
	return []Step{
		{0, signal.Signal{UserID: userID, AccountID: "acct_checking", AccountName: "Everyday Checking",
			Type: signal.DeviceChange, Device: "Windows laptop", Location: "Phoenix, AZ", Source: "plaid"}},
		{1100 * time.Millisecond, signal.Signal{UserID: userID, Type: signal.SIMSwap, Source: "carrier"}},
		{1100 * time.Millisecond, signal.Signal{UserID: userID, AccountID: "acct_checking", AccountName: "Everyday Checking",
			Type: signal.Transfer, AmountCents: 485_000, Payee: "J. Doe, Zelle", NewPayee: true, Source: "plaid"}},
	}
}

// Run plays steps in order, stopping early if ctx is cancelled.
func Run(ctx context.Context, p *detect.Processor, steps []Step) error {
	for _, st := range steps {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(st.After):
		}
		if _, err := p.Process(ctx, st.Signal); err != nil {
			return err
		}
	}
	return nil
}
