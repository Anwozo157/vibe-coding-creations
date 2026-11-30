package detect

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"harborline/sentinel/internal/alerts"
	"harborline/sentinel/internal/ledger"
	"harborline/sentinel/internal/rules"
	"harborline/sentinel/internal/scoring"
	"harborline/sentinel/internal/signal"
	"harborline/sentinel/internal/store"
)

const (
	saved    = "0x7a3F5c1E9b2D4a8F6c0E1b3D5f7A9c2E4b6D9c21"
	poisoned = "0x7a3F0d9B2e6C8a1F4b7E3c5A9d2F6e8B1a4C9c21"
	stranger = "0xB41c8e2D6f0A3b9C7e5D1a4F8c2E6b0D3f9A7e55"
)

type rig struct {
	p   *Processor
	st  *store.Memory
	hub *alerts.Hub
	led *ledger.Ledger
	now time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{st: store.NewMemory(200), hub: alerts.NewHub(), led: ledger.New(), now: time.Date(2026, 11, 27, 2, 0, 0, 0, time.UTC)}
	r.p = &Processor{Rules: rules.New(rules.DefaultConfig()), Scorer: scoring.Heuristic{}, Store: r.st, Pub: r.hub,
		Freezer: LogFreezer{}, Ledger: r.led, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AlertRisk: 0.7,
		Now: func() time.Time { return r.now }}
	r.st.SaveAddress("u", saved)
	r.st.SetGuardian("u", "Maria N.")
	return r
}

// step advances the clock and processes a signal.
func (r *rig) step(t *testing.T, after time.Duration, s signal.Signal) Outcome {
	t.Helper()
	r.now = r.now.Add(after)
	s.UserID = "u"
	out, err := r.p.Process(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestScamInProgressIsHeldNotBlocked(t *testing.T) {
	r := newRig(t)
	r.step(t, 0, signal.Signal{Type: signal.Transfer, AccountName: "Everyday Checking", AmountCents: 980_000, Payee: "Exchange", PayeeType: signal.PayeeExchange})
	out := r.step(t, 30*time.Minute, signal.Signal{Type: signal.CryptoWithdrawal, AccountID: "x", AccountName: "Crypto Exchange", AmountCents: 980_000, Asset: "USDT", ToAddress: stranger})
	if out.Decision.Action != Hold || out.Decision.HoldID == "" {
		t.Fatalf("customer-authorised cash-out should be held for the trusted contact, got %+v", out.Decision)
	}
	h, _ := r.st.GetHold(out.Decision.HoldID)
	if h.Guardian != "Maria N." || h.Until.Sub(r.now) != 24*time.Hour {
		t.Fatalf("hold should name the guardian and last 24h: %+v", h)
	}
	if _, err := r.p.ResolveHold(context.Background(), h.ID, false, "Maria N."); err != nil {
		t.Fatal(err)
	}
	if h, _ = r.st.GetHold(h.ID); h.Status != "cancelled" {
		t.Fatalf("declined hold should be cancelled, got %s", h.Status)
	}
	if _, err := r.p.ResolveHold(context.Background(), h.ID, true, "someone"); err != ErrHoldDecided {
		t.Fatalf("a decided hold cannot be decided again, got %v", err)
	}
}

func TestWalletDrainIsBlockedBeforeSigning(t *testing.T) {
	r := newRig(t)
	r.step(t, 0, signal.Signal{Type: signal.Breach})
	out := r.step(t, time.Minute, signal.Signal{Type: signal.WalletSignature, AccountName: "Wallet", Method: signal.MethodPermit2,
		Spender: stranger, Asset: "USDC", Unlimited: true, Origin: "claim-eth-rewards.xyz"})
	if out.Decision.Action != Block || out.Decision.Intent == "" || out.Posture.Level.String() != "elevated" {
		t.Fatalf("drainer signature should be blocked with a plain-English intent, got %+v / %+v", out.Decision, out.Posture)
	}
	out = r.step(t, time.Minute, signal.Signal{Type: signal.CryptoWithdrawal, AccountName: "Exchange", AmountCents: 620_000, Asset: "USDC", ToAddress: poisoned})
	if out.Decision.Action != Block || out.Decision.LookAlikeOf != saved {
		t.Fatalf("poisoned address should be blocked and name the address it copies, got %+v", out.Decision)
	}
}

func TestPostureTurnsAWarningIntoABlock(t *testing.T) {
	r := newRig(t)
	// Calm: a medium new-address withdrawal only warns.
	out := r.step(t, 0, signal.Signal{Type: signal.CryptoWithdrawal, AmountCents: 150_000, Asset: "ETH", ToAddress: stranger})
	if out.Decision.Action != Warn {
		t.Fatalf("calm posture should warn, got %s", out.Decision.Action)
	}
	// After a SIM swap the same move is a takeover risk and is stopped.
	r.step(t, time.Hour, signal.Signal{Type: signal.SIMSwap})
	out = r.step(t, time.Minute, signal.Signal{Type: signal.CryptoWithdrawal, AmountCents: 150_000, Asset: "ETH", ToAddress: stranger})
	if out.Decision.Action != Block || !rules.Has(out.Findings, "sim_swap_then_crypto") {
		t.Fatalf("after a SIM swap it should block, got %s %+v", out.Decision.Action, out.Findings)
	}
}

func TestDuressIsSilentOnTheCustomerScreen(t *testing.T) {
	r := newRig(t)
	r.step(t, 0, signal.Signal{Type: signal.Login, AccountID: "chk", AccountName: "Checking"})
	r.step(t, 0, signal.Signal{Type: signal.Login, AccountID: "ex", AccountName: "Exchange", Rail: signal.RailExchange})

	customer, stop1 := r.hub.Subscribe("u")
	defer stop1()
	ops, stop2 := r.hub.Subscribe(OpsChannel("u"))
	defer stop2()

	out := r.step(t, time.Minute, signal.Signal{Type: signal.Duress})
	if out.Decision.Action != Lockdown {
		t.Fatalf("duress should lock down, got %s", out.Decision.Action)
	}
	for _, a := range r.st.Accounts("u") {
		if !a.Locked {
			t.Fatalf("%s should be locked", a.ID)
		}
	}
	select {
	case e := <-customer:
		t.Fatalf("customer screen must show nothing during duress, got %q", e.Title)
	default:
	}
	select {
	case e := <-ops:
		if e.Kind != alerts.KindLockdown || e.Guardian != "Maria N." {
			t.Fatalf("ops should get the lockdown, got %+v", e)
		}
	default:
		t.Fatal("ops channel got nothing")
	}
}

func TestEveryDecisionIsInTheLedger(t *testing.T) {
	r := newRig(t)
	r.step(t, 0, signal.Signal{Type: signal.Login, AccountID: "chk"})
	r.step(t, 0, signal.Signal{Type: signal.Breach})
	out := r.step(t, 0, signal.Signal{Type: signal.WalletSignature, Method: signal.MethodDelegate7702, Spender: stranger})
	rep := r.led.Verify()
	if !rep.OK || rep.Entries != 3 || rep.Head != out.Decision.LedgerHash {
		t.Fatalf("ledger should hold all 3 decisions and end at the last one: %+v vs %s", rep, out.Decision.LedgerHash)
	}
	head, _ := r.led.Head()
	if head.RulesVersion != rules.Version || head.Action != "block" {
		t.Fatalf("ledger entry should carry the rules version and action: %+v", head)
	}
}

// stubModel answers like the Python scorer would.
type stubModel struct {
	risk  float64
	label string
	got   scoring.Input
}

func (m *stubModel) Score(_ context.Context, in scoring.Input) (scoring.Result, error) {
	m.got = in
	return scoring.Result{Risk: m.risk, Model: "hl-gbm-1.0", Top: []string{"x"},
		Factors: []scoring.Factor{{Name: "x", Label: m.label, Impact: 1}}}, nil
}

func TestModelAloneWarnsButNeverBlocks(t *testing.T) {
	r := newRig(t)
	m := &stubModel{risk: 0.93, label: "Money arrived from your bank and is going straight out"}
	r.p.Scorer = m
	// A small send to the saved address: no rule fires, but the model is worried.
	out := r.step(t, 0, signal.Signal{Type: signal.CryptoWithdrawal, AmountCents: 5_000, Asset: "ETH", ToAddress: saved})
	if out.Decision.Action != Warn || !rules.Has(out.Findings, "model_risk") {
		t.Fatalf("model alone should warn with its own reason, got %s %+v", out.Decision.Action, out.Findings)
	}
	if out.Event == nil || out.Event.Model != "hl-gbm-1.0" || out.Event.Factors[0] != m.label {
		t.Fatalf("event should name the model and its reason: %+v", out.Event)
	}
	if len(m.got.SavedAddresses) != 1 || m.got.SavedAddresses[0] != saved {
		t.Fatalf("scorer should receive the saved addresses, got %v", m.got.SavedAddresses)
	}
	head, _ := r.led.Head()
	if head.Model != "hl-gbm-1.0" {
		t.Fatalf("ledger should record which model scored it, got %q", head.Model)
	}
}

func TestModelAgreeingWithARuleEscalates(t *testing.T) {
	r := newRig(t)
	r.p.Scorer = &stubModel{risk: 0.91, label: "Address you have never sent to"}
	// A medium rule (new address) plus a worried model becomes high: paused, not just warned.
	out := r.step(t, 0, signal.Signal{Type: signal.CryptoWithdrawal, AmountCents: 150_000, Asset: "ETH", ToAddress: stranger})
	if out.Decision.Action != Hold {
		t.Fatalf("rule + model agreement should pause it, got %s", out.Decision.Action)
	}
	// A calm model leaves the same medium rule at a warning.
	r2 := newRig(t)
	r2.p.Scorer = &stubModel{risk: 0.03}
	out = r2.step(t, 0, signal.Signal{Type: signal.CryptoWithdrawal, AmountCents: 150_000, Asset: "ETH", ToAddress: stranger})
	if out.Decision.Action != Warn {
		t.Fatalf("a calm model should leave it as a warning, got %s", out.Decision.Action)
	}
}
