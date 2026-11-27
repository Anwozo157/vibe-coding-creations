package posture

import (
	"testing"
	"time"

	"harborline/sentinel/internal/signal"
)

var now = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

func at(t signal.Type, ago time.Duration) signal.Signal {
	return signal.Signal{UserID: "u", Type: t, At: now.Add(-ago)}
}

func TestAssess(t *testing.T) {
	cases := []struct {
		name    string
		history []signal.Signal
		want    Level
	}{
		{"nothing", nil, Calm},
		{"routine logins", []signal.Signal{at(signal.Login, time.Minute)}, Calm},
		{"new device alone", []signal.Signal{at(signal.DeviceChange, time.Minute)}, Calm},
		{"breach this week", []signal.Signal{at(signal.Breach, 3*24*time.Hour)}, Elevated},
		{"breach expired", []signal.Signal{at(signal.Breach, 8*24*time.Hour)}, Calm},
		{"SIM swap", []signal.Signal{at(signal.SIMSwap, time.Hour)}, Elevated},
		{"SIM swap + contact change", []signal.Signal{at(signal.SIMSwap, time.Hour), at(signal.ContactChange, time.Minute)}, Critical},
		{"duress", []signal.Signal{at(signal.Duress, time.Minute)}, Critical},
		{"repeats count once", []signal.Signal{at(signal.Breach, time.Hour), at(signal.Breach, time.Minute)}, Elevated},
		{"future signals ignored", []signal.Signal{at(signal.SIMSwap, -time.Hour)}, Calm},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Assess(now, c.history).Level; got != c.want {
				t.Fatalf("got %v want %v", got, c.want)
			}
		})
	}
}

func TestDescribe(t *testing.T) {
	p := Assess(now, []signal.Signal{at(signal.SIMSwap, time.Hour), at(signal.Breach, time.Hour)})
	if p.Level != Critical || p.Describe() == "" {
		t.Fatalf("unexpected %+v", p)
	}
}
