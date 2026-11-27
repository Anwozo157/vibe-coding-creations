package rules

import (
	"strings"
	"testing"
	"time"

	"harborline/sentinel/internal/signal"
)

var t0 = time.Date(2026, 11, 27, 2, 14, 0, 0, time.UTC)

func sig(id string, typ signal.Type, at time.Duration, cents int64) signal.Signal {
	return signal.Signal{ID: id, UserID: "u1", Type: typ, At: t0.Add(at), AmountCents: cents}
}

func fired(fs []Finding, rule string) bool {
	for _, f := range fs {
		if f.Rule == rule {
			return true
		}
	}
	return false
}

func TestRules(t *testing.T) {
	e := New(DefaultConfig())
	cases := []struct {
		name    string
		history []signal.Signal
		s       signal.Signal
		rule    string
		want    bool
		sev     Severity
	}{
		{"new device then large transfer within 60 min", []signal.Signal{sig("d", signal.DeviceChange, 0, 0)},
			sig("t", signal.Transfer, 20*time.Minute, 485_000), "new_device_large_transfer", true, High},
		{"new device but transfer is small", []signal.Signal{sig("d", signal.DeviceChange, 0, 0)},
			sig("t", signal.Transfer, 5*time.Minute, 50_000), "new_device_large_transfer", false, None},
		{"new device more than 60 min ago", []signal.Signal{sig("d", signal.DeviceChange, 0, 0)},
			sig("t", signal.Transfer, 61*time.Minute, 485_000), "new_device_large_transfer", false, None},
		{"exactly $1,000 is not over the threshold", []signal.Signal{sig("d", signal.DeviceChange, 0, 0)},
			sig("t", signal.Transfer, time.Minute, 100_000), "new_device_large_transfer", false, None},
		{"SIM swap within 24 h then any transfer", []signal.Signal{sig("s", signal.SIMSwap, 0, 0)},
			sig("t", signal.Transfer, 23*time.Hour, 1_000), "sim_swap_then_transfer", true, High},
		{"SIM swap 25 h ago does not count", []signal.Signal{sig("s", signal.SIMSwap, 0, 0)},
			sig("t", signal.Transfer, 25*time.Hour, 1_000), "sim_swap_then_transfer", false, None},
		{"contact change then transfer", []signal.Signal{sig("c", signal.ContactChange, 0, 0)},
			sig("t", signal.Transfer, time.Hour, 1_000), "contact_change_then_transfer", true, High},
		{"signals after the transfer are ignored", []signal.Signal{sig("s", signal.SIMSwap, time.Hour, 0)},
			sig("t", signal.Transfer, 0, 1_000), "sim_swap_then_transfer", false, None},
		{"breach is medium", nil, sig("b", signal.Breach, 0, 0), "breach_exposure", true, Medium},
		{"SIM swap alone is medium", nil, sig("s", signal.SIMSwap, 0, 0), "sim_swap", true, Medium},
		{"three transfers in 10 min", []signal.Signal{sig("a", signal.Transfer, 0, 100), sig("b", signal.Transfer, 4*time.Minute, 100)},
			sig("c", signal.Transfer, 9*time.Minute, 100), "transfer_velocity", true, High},
		{"plain login does nothing", nil, sig("l", signal.Login, 0, 0), "", false, None},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := e.Evaluate(c.s, c.history)
			if c.rule != "" && fired(fs, c.rule) != c.want {
				t.Fatalf("rule %s fired=%v, want %v (findings %+v)", c.rule, !c.want, c.want, fs)
			}
			if got := Highest(fs); got != c.sev && (c.want || c.rule == "") {
				t.Fatalf("highest severity %v, want %v", got, c.sev)
			}
		})
	}
}

func TestLargeNewPayee(t *testing.T) {
	s := sig("t", signal.Transfer, 0, 300_000)
	s.NewPayee = true
	if !fired(New(DefaultConfig()).Evaluate(s, nil), "large_new_payee") {
		t.Fatal("expected large_new_payee")
	}
}

func TestFullTakeoverIsHighAndSortedFirst(t *testing.T) {
	h := []signal.Signal{sig("d", signal.DeviceChange, 0, 0), sig("s", signal.SIMSwap, time.Minute, 0)}
	s := sig("t", signal.Transfer, 2*time.Minute, 485_000)
	s.NewPayee = true
	fs := New(DefaultConfig()).Evaluate(s, append(h, s))
	if len(fs) < 3 || fs[0].Severity != High {
		t.Fatalf("want several findings led by high, got %+v", fs)
	}
	if fs[len(fs)-1].Severity != Medium {
		t.Fatalf("medium finding should sort last, got %+v", fs)
	}
}

func TestSeverityJSONRoundTrip(t *testing.T) {
	for _, s := range []Severity{None, Low, Medium, High} {
		b, _ := s.MarshalJSON()
		var got Severity
		if err := got.UnmarshalJSON(b); err != nil || got != s {
			t.Fatalf("%v round-tripped to %v (%v)", s, got, err)
		}
	}
	var s Severity
	if s.UnmarshalJSON([]byte(`"catastrophic"`)) == nil {
		t.Fatal("unknown severity should error")
	}
}

const (
	savedAddr    = "0x7a3F5c1E9b2D4a8F6c0E1b3D5f7A9c2E4b6D9c21"
	poisonedAddr = "0x7a3F0d9B2e6C8a1F4b7E3c5A9d2F6e8B1a4C9c21"
	strangerAddr = "0xB41c8e2D6f0A3b9C7e5D1a4F8c2E6b0D3f9A7e55"
)

func crypto(id string, at time.Duration, cents int64, to string) signal.Signal {
	return signal.Signal{ID: id, UserID: "u1", Type: signal.CryptoWithdrawal, At: t0.Add(at), AmountCents: cents, ToAddress: to, Asset: "USDT"}
}

func TestCryptoRules(t *testing.T) {
	e := New(DefaultConfig())
	ctx := func(h ...signal.Signal) Context { return Context{History: h, SavedAddresses: []string{savedAddr}} }
	toExchange := signal.Signal{ID: "b", UserID: "u1", Type: signal.Transfer, At: t0, AmountCents: 980_000, PayeeType: signal.PayeeExchange}

	cases := []struct {
		name string
		s    signal.Signal
		c    Context
		rule string
		want bool
	}{
		{"cash-out chain: bank → exchange → new wallet", crypto("w", 40*time.Minute, 980_000, strangerAddr), ctx(toExchange), "cash_out_chain", true},
		{"no chain to a saved address", crypto("w", 40*time.Minute, 980_000, savedAddr), ctx(toExchange), "cash_out_chain", false},
		{"no chain after the window", crypto("w", 7*time.Hour, 980_000, strangerAddr), ctx(toExchange), "cash_out_chain", false},
		{"no chain when the bank leg is small", crypto("w", time.Hour, 980_000, strangerAddr),
			ctx(signal.Signal{ID: "b", Type: signal.Transfer, At: t0, AmountCents: 100_000, PayeeType: signal.PayeeExchange}), "cash_out_chain", false},
		{"poisoned withdrawal", crypto("w", 0, 620_000, poisonedAddr), ctx(), "address_poisoning", true},
		{"poisoned address being saved", signal.Signal{ID: "a", UserID: "u1", Type: signal.AddressAdded, At: t0, ToAddress: poisonedAddr}, ctx(), "address_poisoning", true},
		{"new address is medium", crypto("w", 0, 150_000, strangerAddr), ctx(), "new_address_withdrawal", true},
		{"small new address is fine", crypto("w", 0, 5_000, strangerAddr), ctx(), "new_address_withdrawal", false},
		{"SIM swap then crypto out", crypto("w", time.Hour, 5_000, savedAddr), ctx(sig("s", signal.SIMSwap, 0, 0)), "sim_swap_then_crypto", true},
		{"SIM swap then new address saved", signal.Signal{ID: "a", UserID: "u1", Type: signal.AddressAdded, At: t0.Add(time.Hour), ToAddress: strangerAddr},
			ctx(sig("s", signal.SIMSwap, 0, 0)), "sim_swap_then_address", true},
		{"crypto ATM payment", signal.Signal{ID: "t", UserID: "u1", Type: signal.Transfer, At: t0, AmountCents: 200_000, PayeeType: signal.PayeeCryptoATM}, ctx(), "crypto_atm_payment", true},
		{"unlimited permit2 is a drainer", signal.Signal{ID: "x", UserID: "u1", Type: signal.WalletSignature, At: t0, Method: signal.MethodPermit2,
			Spender: strangerAddr, Asset: "USDC", Unlimited: true}, ctx(), "drainer_signature", true},
		{"capped approve is only low", signal.Signal{ID: "x", UserID: "u1", Type: signal.WalletSignature, At: t0, Method: signal.MethodApprove,
			Spender: strangerAddr, Asset: "USDC", AmountCents: 1000}, ctx(), "limited_approval", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := e.EvaluateContext(c.s, c.c)
			if Has(fs, c.rule) != c.want {
				t.Fatalf("rule %s fired=%v, want %v; findings %+v", c.rule, !c.want, c.want, fs)
			}
		})
	}
}

func TestPoisoningIsHighAndExplainsTheDifference(t *testing.T) {
	fs := New(DefaultConfig()).EvaluateContext(crypto("w", 0, 620_000, poisonedAddr), Context{SavedAddresses: []string{savedAddr}})
	if Highest(fs) != High || !strings.Contains(fs[0].Reason, "characters in the middle are different") {
		t.Fatalf("got %+v", fs)
	}
	if Has(fs, "new_address_withdrawal") {
		t.Fatal("poisoning should replace the generic new-address finding")
	}
}
