// Package rules is Sentinel's fast path: plain, explainable checks that run in
// microseconds on every signal, before any machine-learning model is asked.
package rules

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"harborline/sentinel/internal/signal"
)

// Severity orders how urgently a finding needs the customer's attention.
type Severity int

const (
	None Severity = iota
	Low
	Medium
	High
)

func (s Severity) String() string {
	return [...]string{"none", "low", "medium", "high"}[s]
}

func (s Severity) MarshalJSON() ([]byte, error) { return json.Marshal(s.String()) }

// UnmarshalJSON accepts the names written by MarshalJSON, so findings and
// events round-trip through the Python scorer and the app unchanged.
func (s *Severity) UnmarshalJSON(b []byte) error {
	var name string
	if err := json.Unmarshal(b, &name); err != nil {
		return fmt.Errorf("severity must be a string: %w", err)
	}
	for i, n := range [...]string{"none", "low", "medium", "high"} {
		if n == name {
			*s = Severity(i)
			return nil
		}
	}
	return fmt.Errorf("unknown severity %q", name)
}

// Finding is one rule that fired, with a reason a person can read.
type Finding struct {
	Rule     string   `json:"rule"`
	Severity Severity `json:"severity"`
	Reason   string   `json:"reason"`
}

// Config holds the thresholds. Defaults come from the Phase 2 build prompt.
type Config struct {
	LargeTransferCents int64         // "large" transfer after a new device
	NewDeviceWindow    time.Duration // how far back a new device counts
	TakeoverWindow     time.Duration // how far back a SIM swap / contact change counts
	NewPayeeCents      int64         // new payee threshold on its own
	VelocityCount      int           // this many transfers...
	VelocityWindow     time.Duration // ...inside this window
}

func DefaultConfig() Config {
	return Config{
		LargeTransferCents: 100_000, // $1,000
		NewDeviceWindow:    60 * time.Minute,
		TakeoverWindow:     24 * time.Hour,
		NewPayeeCents:      250_000, // $2,500
		VelocityCount:      3,
		VelocityWindow:     10 * time.Minute,
	}
}

// Engine evaluates a signal against the customer's recent history.
type Engine struct{ cfg Config }

func New(cfg Config) *Engine { return &Engine{cfg: cfg} }

// MaxWindow is how much history callers should pass in.
func (e *Engine) MaxWindow() time.Duration {
	w := e.cfg.TakeoverWindow
	for _, d := range []time.Duration{e.cfg.NewDeviceWindow, e.cfg.VelocityWindow} {
		if d > w {
			w = d
		}
	}
	return w
}

// Evaluate returns every rule that fired, most severe first. history holds the
// same customer's earlier signals (it may include s itself; that is ignored).
func (e *Engine) Evaluate(s signal.Signal, history []signal.Signal) []Finding {
	var out []Finding
	prior := func(t signal.Type, within time.Duration) *signal.Signal {
		var best *signal.Signal
		for i := range history {
			h := &history[i]
			if h.ID == s.ID && h.ID != "" {
				continue
			}
			if h.Type != t || h.At.After(s.At) || s.At.Sub(h.At) > within {
				continue
			}
			if best == nil || h.At.After(best.At) {
				best = h
			}
		}
		return best
	}

	switch s.Type {
	case signal.Transfer:
		if s.AmountCents > e.cfg.LargeTransferCents {
			if d := prior(signal.DeviceChange, e.cfg.NewDeviceWindow); d != nil {
				out = append(out, Finding{"new_device_large_transfer", High,
					fmt.Sprintf("%s transfer %s after a new device signed in", signal.Dollars(s.AmountCents), ago(s.At.Sub(d.At)))})
			}
		}
		if p := prior(signal.SIMSwap, e.cfg.TakeoverWindow); p != nil {
			out = append(out, Finding{"sim_swap_then_transfer", High,
				fmt.Sprintf("Transfer %s after a SIM swap on your number", ago(s.At.Sub(p.At)))})
		}
		if p := prior(signal.ContactChange, e.cfg.TakeoverWindow); p != nil {
			out = append(out, Finding{"contact_change_then_transfer", High,
				fmt.Sprintf("Transfer %s after your contact details changed", ago(s.At.Sub(p.At)))})
		}
		if s.NewPayee && s.AmountCents >= e.cfg.NewPayeeCents {
			out = append(out, Finding{"large_new_payee", Medium,
				fmt.Sprintf("%s to a payee you have never paid before", signal.Dollars(s.AmountCents))})
		}
		n := 1
		for _, h := range history {
			if h.Type == signal.Transfer && h.ID != s.ID && !h.At.After(s.At) && s.At.Sub(h.At) <= e.cfg.VelocityWindow {
				n++
			}
		}
		if n >= e.cfg.VelocityCount {
			out = append(out, Finding{"transfer_velocity", High,
				fmt.Sprintf("%d transfers within %s", n, e.cfg.VelocityWindow)})
		}
	case signal.SIMSwap:
		out = append(out, Finding{"sim_swap", Medium, "Your number moved to a new SIM. Account takeovers often start this way."})
	case signal.ContactChange:
		out = append(out, Finding{"contact_change", Medium, "Email or phone on a bank account changed."})
	case signal.Breach:
		out = append(out, Finding{"breach_exposure", Medium, "Your login details appeared in a data leak. Change that password."})
	case signal.DeviceChange:
		out = append(out, Finding{"new_device", Low, "A device we have not seen before signed in."})
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Severity > out[j].Severity })
	return out
}

// Highest returns the top severity among findings.
func Highest(fs []Finding) Severity {
	top := None
	for _, f := range fs {
		if f.Severity > top {
			top = f.Severity
		}
	}
	return top
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "moments"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	default:
		return fmt.Sprintf("%.0f h", d.Hours())
	}
}
