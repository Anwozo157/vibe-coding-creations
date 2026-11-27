package rules

import (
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
