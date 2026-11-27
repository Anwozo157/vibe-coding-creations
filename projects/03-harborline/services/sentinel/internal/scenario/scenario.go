// Package scenario feeds realistic, clearly fake signals into the real
// pipeline so the demo shows Sentinel actually detecting each attack.
package scenario

import (
	"context"
	"errors"
	"time"

	"harborline/sentinel/internal/detect"
	"harborline/sentinel/internal/signal"
	"harborline/sentinel/internal/store"
)

// Sample data. Addresses are made up; none belongs to a real person.
const (
	Guardian        = "Maria N."
	SavedColdWallet = "0x7a3F5c1E9b2D4a8F6c0E1b3D5f7A9c2E4b6D9c21" // customer's own hardware wallet
	PoisonedAddress = "0x7a3F0d9B2e6C8a1F4b7E3c5A9d2F6e8B1a4C9c21" // built to look like it
	DrainerSpender  = "0x3f9A2b7C1d8E4f6A0b5C9e3D7a1F2c8B6d4Ec4e1"
	ScamWallet      = "0xB41c8e2D6f0A3b9C7e5D1a4F8c2E6b0D3f9A7e55"
)

// DemoAccounts are the sample accounts used in the investor demo.
var DemoAccounts = []struct{ ID, Name, Rail string }{
	{"acct_checking", "Everyday Checking", signal.RailBank},
	{"acct_savings", "High-Yield Savings", signal.RailBank},
	{"acct_visa", "Visa Credit", signal.RailBank},
	{"acct_exchange", "Crypto Exchange", signal.RailExchange},
	{"acct_wallet", "Self-Custody Wallet", signal.RailWallet},
}

// Step is one scripted signal, or the trusted contact answering a hold.
type Step struct {
	After       time.Duration
	Signal      *signal.Signal
	ResolveHold bool // answer the most recent hold
	Release     bool
	By          string
}

// Link records a routine sign-in on each demo account, saves the customer's
// own cold-wallet address and names their trusted contact.
func Link(ctx context.Context, p *detect.Processor, st store.Store, userID string) error {
	st.SetGuardian(userID, Guardian)
	st.SaveAddress(userID, SavedColdWallet)
	for _, a := range DemoAccounts {
		if _, err := p.Process(ctx, signal.Signal{UserID: userID, AccountID: a.ID, AccountName: a.Name, Rail: a.Rail,
			Type: signal.Login, Device: "iPhone 16", Location: "Hyattsville, MD", Source: "harborline"}); err != nil {
			return err
		}
	}
	return nil
}

func sig(s signal.Signal) *signal.Signal { return &s }

// Names lists the scenarios the demo can play.
var Names = []string{"takeover", "wallet", "scam"}

// ErrUnknown is returned for a scenario name that does not exist.
var ErrUnknown = errors.New("unknown scenario; use takeover, wallet or scam")

// Build returns the steps for a named scenario.
func Build(name, userID string) ([]Step, error) {
	switch name {
	case "takeover":
		return AccountTakeover(userID), nil
	case "wallet":
		return WalletDrain(userID), nil
	case "scam":
		return ScamInProgress(userID), nil
	}
	return nil, ErrUnknown
}

// AccountTakeover is the classic bank sequence: new device, SIM swap, money out.
func AccountTakeover(userID string) []Step {
	return []Step{
		{After: 0, Signal: sig(signal.Signal{UserID: userID, AccountID: "acct_checking", AccountName: "Everyday Checking", Rail: signal.RailBank,
			Type: signal.DeviceChange, Device: "Windows laptop", Location: "Phoenix, AZ", Source: "plaid"})},
		{After: 1100 * time.Millisecond, Signal: sig(signal.Signal{UserID: userID, Type: signal.SIMSwap, Source: "carrier"})},
		{After: 1100 * time.Millisecond, Signal: sig(signal.Signal{UserID: userID, AccountID: "acct_checking", AccountName: "Everyday Checking", Rail: signal.RailBank,
			Type: signal.Transfer, AmountCents: 485_000, Payee: "J. Doe, Zelle", PayeeType: signal.PayeePerson, NewPayee: true, Source: "plaid"})},
	}
}

// WalletDrain: a leak raises protection everywhere, then a fake "claim
// rewards" site asks for an unlimited Permit2 approval, then a poisoned
// address is used for a withdrawal. Both are stopped before anything moves.
func WalletDrain(userID string) []Step {
	return []Step{
		{After: 0, Signal: sig(signal.Signal{UserID: userID, Type: signal.Breach, Source: "spycloud"})},
		{After: 1300 * time.Millisecond, Signal: sig(signal.Signal{UserID: userID, AccountID: "acct_wallet", AccountName: "Self-Custody Wallet", Rail: signal.RailWallet,
			Type: signal.WalletSignature, Method: signal.MethodPermit2, Spender: DrainerSpender, Asset: "USDC", Unlimited: true,
			AmountCents: 1_825_000, Chain: "ethereum", Origin: "claim-eth-rewards.xyz", Source: "wallet"})},
		{After: 3400 * time.Millisecond, Signal: sig(signal.Signal{UserID: userID, AccountID: "acct_exchange", AccountName: "Crypto Exchange", Rail: signal.RailExchange,
			Type: signal.CryptoWithdrawal, AmountCents: 620_000, Asset: "USDC", ToAddress: PoisonedAddress, Chain: "ethereum", Source: "exchange"})},
	}
}

// ScamInProgress: the customer is being coached. Money moves from the bank to
// their own exchange account, then out to a wallet they have never used.
// No takeover signs, so Sentinel pauses it for the trusted contact instead of
// overriding the customer, and the contact declines.
func ScamInProgress(userID string) []Step {
	return []Step{
		{After: 0, Signal: sig(signal.Signal{UserID: userID, AccountID: "acct_checking", AccountName: "Everyday Checking", Rail: signal.RailBank,
			Type: signal.Transfer, AmountCents: 980_000, Payee: "Crypto Exchange", PayeeType: signal.PayeeExchange, Source: "plaid"})},
		{After: 1500 * time.Millisecond, Signal: sig(signal.Signal{UserID: userID, AccountID: "acct_exchange", AccountName: "Crypto Exchange", Rail: signal.RailExchange,
			Type: signal.CryptoWithdrawal, AmountCents: 980_000, Asset: "USDT", ToAddress: ScamWallet, Chain: "tron", Source: "exchange"})},
		{After: 4200 * time.Millisecond, ResolveHold: true, Release: false, By: Guardian},
	}
}

// Run plays steps in order, stopping early if ctx is cancelled.
func Run(ctx context.Context, p *detect.Processor, steps []Step) error {
	lastHold := ""
	for _, st := range steps {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(st.After):
		}
		if st.ResolveHold {
			if lastHold == "" {
				return errors.New("scenario tried to answer a hold, but no hold was created")
			}
			if _, err := p.ResolveHold(ctx, lastHold, st.Release, st.By); err != nil {
				return err
			}
			continue
		}
		out, err := p.Process(ctx, *st.Signal)
		if err != nil {
			return err
		}
		if out.Decision.HoldID != "" {
			lastHold = out.Decision.HoldID
		}
	}
	return nil
}
