// Package rules is Sentinel's fast path: plain, explainable checks that run in
// microseconds on every signal, before any machine-learning model is asked.
// Every finding carries a reason a customer (or a bank examiner) can read.
package rules

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"harborline/sentinel/internal/chain"
	"harborline/sentinel/internal/signal"
)

// Version is recorded in the decision ledger with every decision, so any past
// call can be traced to the exact rule set that made it.
const Version = "2026.11-r2"

// Severity orders how urgently a finding needs the customer's attention.
type Severity int

const (
	None Severity = iota
	Low
	Medium
	High
)

var sevNames = [...]string{"none", "low", "medium", "high"}

func (s Severity) String() string { return sevNames[s] }

func (s Severity) MarshalJSON() ([]byte, error) { return json.Marshal(s.String()) }

// UnmarshalJSON accepts the names written by MarshalJSON, so findings and
// events round-trip through the Python scorer and the app unchanged.
func (s *Severity) UnmarshalJSON(b []byte) error {
	var name string
	if err := json.Unmarshal(b, &name); err != nil {
		return fmt.Errorf("severity must be a string: %w", err)
	}
	for i, n := range sevNames {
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

// Config holds the thresholds.
type Config struct {
	LargeTransferCents int64         // "large" outbound after a new device
	NewDeviceWindow    time.Duration // how far back a new device counts
	TakeoverWindow     time.Duration // how far back a SIM swap / contact change counts
	NewPayeeCents      int64         // new payee threshold on its own
	VelocityCount      int           // this many transfers...
	VelocityWindow     time.Duration // ...inside this window
	NewAddressCents    int64         // crypto withdrawal to a never-used address
	CashOutWindow      time.Duration // bank → exchange → new wallet within this window
	CryptoATMCents     int64         // payment into a crypto ATM
}

func DefaultConfig() Config {
	return Config{
		LargeTransferCents: 100_000, // $1,000
		NewDeviceWindow:    60 * time.Minute,
		TakeoverWindow:     24 * time.Hour,
		NewPayeeCents:      250_000, // $2,500
		VelocityCount:      3,
		VelocityWindow:     10 * time.Minute,
		NewAddressCents:    100_000, // $1,000
		CashOutWindow:      6 * time.Hour,
		CryptoATMCents:     50_000, // $500
	}
}

// Context is what the engine knows about the customer besides the signal.
type Context struct {
	History        []signal.Signal // the customer's earlier signals, any rail
	SavedAddresses []string        // withdrawal addresses the customer has used and trusts
}

// Engine evaluates a signal against the customer's recent history.
type Engine struct{ cfg Config }

func New(cfg Config) *Engine { return &Engine{cfg: cfg} }

// MaxWindow is how much history callers should pass in.
func (e *Engine) MaxWindow() time.Duration {
	w := e.cfg.TakeoverWindow
	for _, d := range []time.Duration{e.cfg.NewDeviceWindow, e.cfg.VelocityWindow, e.cfg.CashOutWindow} {
		if d > w {
			w = d
		}
	}
	return w
}

// Evaluate is EvaluateContext with history only.
func (e *Engine) Evaluate(s signal.Signal, history []signal.Signal) []Finding {
	return e.EvaluateContext(s, Context{History: history})
}

// EvaluateContext returns every rule that fired, most severe first.
func (e *Engine) EvaluateContext(s signal.Signal, c Context) []Finding {
	var out []Finding
	add := func(rule string, sev Severity, format string, args ...any) {
		out = append(out, Finding{rule, sev, fmt.Sprintf(format, args...)})
	}
	prior := func(t signal.Type, within time.Duration) *signal.Signal {
		var best *signal.Signal
		for i := range c.History {
			h := &c.History[i]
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
	what := "Transfer"
	if s.Type == signal.CryptoWithdrawal {
		what = "Crypto withdrawal"
	}

	// Takeover precursors raise the stakes on anything that moves money or
	// changes where money can go.
	takeoverChecks := func(action string) {
		if p := prior(signal.SIMSwap, e.cfg.TakeoverWindow); p != nil {
			add("sim_swap_then_"+ruleSuffix(s.Type), High, "%s %s after a SIM swap on your number", action, ago(s.At.Sub(p.At)))
		}
		if p := prior(signal.ContactChange, e.cfg.TakeoverWindow); p != nil {
			add("contact_change_then_"+ruleSuffix(s.Type), High, "%s %s after your contact details changed", action, ago(s.At.Sub(p.At)))
		}
	}

	switch s.Type {
	case signal.Transfer, signal.CryptoWithdrawal:
		if s.AmountCents > e.cfg.LargeTransferCents {
			if d := prior(signal.DeviceChange, e.cfg.NewDeviceWindow); d != nil {
				add("new_device_large_"+ruleSuffix(s.Type), High, "%s %s %s after a new device signed in",
					signal.Dollars(s.AmountCents), lower(what), ago(s.At.Sub(d.At)))
			}
		}
		takeoverChecks(what)
	}

	switch s.Type {
	case signal.Transfer:
		if s.NewPayee && s.AmountCents >= e.cfg.NewPayeeCents {
			add("large_new_payee", Medium, "%s to a payee you have never paid before", signal.Dollars(s.AmountCents))
		}
		if s.PayeeType == signal.PayeeCryptoATM && s.AmountCents >= e.cfg.CryptoATMCents {
			add("crypto_atm_payment", Medium, "%s into a crypto ATM. No real agency, bank or utility asks to be paid this way.", signal.Dollars(s.AmountCents))
		}
		n := 1
		for _, h := range c.History {
			if h.Type == signal.Transfer && h.ID != s.ID && !h.At.After(s.At) && s.At.Sub(h.At) <= e.cfg.VelocityWindow {
				n++
			}
		}
		if n >= e.cfg.VelocityCount {
			add("transfer_velocity", High, "%d transfers within %s", n, e.cfg.VelocityWindow)
		}

	case signal.CryptoWithdrawal:
		e.destinationChecks(s, c, add)
		if !chain.IsKnown(s.ToAddress, c.SavedAddresses) {
			// Cross-rail cash-out: money just moved from the bank into the
			// exchange and is now leaving to a wallet the customer never used.
			for _, h := range c.History {
				if h.Type == signal.Transfer && h.PayeeType == signal.PayeeExchange && !h.At.After(s.At) &&
					s.At.Sub(h.At) <= e.cfg.CashOutWindow && h.AmountCents*2 >= s.AmountCents {
					add("cash_out_chain", High, "%s moved bank → exchange → a wallet you have never used, %s after the bank transfer. Investment and impersonation scams cash out exactly this way.",
						signal.Dollars(s.AmountCents), ago(s.At.Sub(h.At)))
					break
				}
			}
		}

	case signal.AddressAdded:
		if imp, ok := chain.FindImpersonated(s.ToAddress, c.SavedAddresses); ok {
			add("address_poisoning", High, "The new address %s copies the start and end of your saved address %s, but %d characters in the middle are different.",
				signal.ShortAddress(s.ToAddress), signal.ShortAddress(imp), chain.DiffCount(s.ToAddress, imp))
		}
		if d := prior(signal.DeviceChange, e.cfg.NewDeviceWindow); d != nil {
			add("new_device_then_address", High, "New withdrawal address saved %s after a new device signed in", ago(s.At.Sub(d.At)))
		}
		takeoverChecks("New withdrawal address saved")

	case signal.WalletSignature:
		intent := chain.Decode(s)
		switch {
		case intent.Danger >= chain.Drain:
			add("drainer_signature", High, "%s", intent.Summary)
		case intent.Danger == chain.Caution:
			add("limited_approval", Low, "%s", intent.Summary)
		}
		if s.Method == signal.MethodTransfer {
			e.destinationChecks(s, c, add)
		}

	case signal.SIMSwap:
		add("sim_swap", Medium, "Your number moved to a new SIM. Account takeovers often start this way.")
	case signal.ContactChange:
		add("contact_change", Medium, "Email or phone on an account changed.")
	case signal.Breach:
		add("breach_exposure", Medium, "Your login details appeared in a data leak. Change that password.")
	case signal.DeviceChange:
		add("new_device", Low, "A device we have not seen before signed in.")
	case signal.Duress:
		add("duress", High, "Duress PIN entered. Silent lockdown started and your trusted contact was alerted.")
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Severity > out[j].Severity })
	return out
}

// destinationChecks looks at where crypto is going.
func (e *Engine) destinationChecks(s signal.Signal, c Context, add func(string, Severity, string, ...any)) {
	if imp, ok := chain.FindImpersonated(s.ToAddress, c.SavedAddresses); ok {
		add("address_poisoning", High, "%s only looks like your saved address %s. They match at the start and end, but %d characters in the middle are different.",
			signal.ShortAddress(s.ToAddress), signal.ShortAddress(imp), chain.DiffCount(s.ToAddress, imp))
		return
	}
	if !chain.IsKnown(s.ToAddress, c.SavedAddresses) && s.AmountCents >= e.cfg.NewAddressCents {
		add("new_address_withdrawal", Medium, "%s to an address you have never sent to before", signal.Dollars(s.AmountCents))
	}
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

// Has reports whether rule fired.
func Has(fs []Finding, rule string) bool {
	for _, f := range fs {
		if f.Rule == rule {
			return true
		}
	}
	return false
}

func ruleSuffix(t signal.Type) string {
	switch t {
	case signal.CryptoWithdrawal:
		return "crypto"
	case signal.AddressAdded:
		return "address"
	}
	return "transfer"
}

func lower(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]+32) + s[1:]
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
