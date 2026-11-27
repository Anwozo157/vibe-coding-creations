// Package posture keeps one threat level for a customer's whole financial
// life. A SIM swap seen on the phone raises protection on the bank, the
// exchange and the wallet at the same moment, because a takeover rarely
// stays on one rail.
package posture

import (
	"encoding/json"
	"fmt"
	"time"

	"harborline/sentinel/internal/signal"
)

// Level is the customer's current threat posture.
type Level int

const (
	Calm     Level = iota // normal protection
	Elevated              // warnings become blocks on risky crypto actions
	Critical              // outbound money is held until the customer is safe
)

func (l Level) String() string { return [...]string{"calm", "elevated", "critical"}[l] }

func (l Level) MarshalJSON() ([]byte, error) { return json.Marshal(l.String()) }

// Posture is the level plus why.
type Posture struct {
	Level   Level    `json:"level"`
	Score   int      `json:"score"`
	Reasons []string `json:"reasons,omitempty"`
}

// Weight and how long each precursor keeps the customer on alert.
var weights = map[signal.Type]struct {
	points int
	ttl    time.Duration
	why    string
}{
	signal.SIMSwap:       {3, 24 * time.Hour, "SIM swap on your number"},
	signal.ContactChange: {2, 24 * time.Hour, "contact details changed"},
	signal.DeviceChange:  {1, time.Hour, "new device signed in"},
	signal.Breach:        {2, 7 * 24 * time.Hour, "your login appeared in a data leak"},
	signal.Duress:        {10, 72 * time.Hour, "duress PIN entered"},
}

// Window is the longest history Assess needs.
const Window = 7 * 24 * time.Hour

// Assess computes the posture at time now from recent precursors.
func Assess(now time.Time, history []signal.Signal) Posture {
	p := Posture{}
	seen := map[signal.Type]bool{}
	for i := len(history) - 1; i >= 0; i-- {
		h := history[i]
		w, ok := weights[h.Type]
		if !ok || seen[h.Type] || h.At.After(now) || now.Sub(h.At) > w.ttl {
			continue
		}
		seen[h.Type] = true
		p.Score += w.points
		p.Reasons = append(p.Reasons, w.why)
	}
	switch {
	case p.Score >= 5:
		p.Level = Critical
	case p.Score >= 2:
		p.Level = Elevated
	}
	return p
}

// Describe is a one-line explanation for the customer.
func (p Posture) Describe() string {
	switch p.Level {
	case Critical:
		return fmt.Sprintf("Protection is at its highest level: %s.", join(p.Reasons))
	case Elevated:
		return fmt.Sprintf("Protection raised across all your accounts: %s.", join(p.Reasons))
	}
	return "Normal protection."
}

func join(xs []string) string {
	switch len(xs) {
	case 0:
		return "no recent warning signs"
	case 1:
		return xs[0]
	}
	out := ""
	for i, x := range xs {
		switch {
		case i == 0:
			out = x
		case i == len(xs)-1:
			out += " and " + x
		default:
			out += ", " + x
		}
	}
	return out
}
