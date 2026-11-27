// Package chain explains crypto actions in plain English and spots the two
// tricks behind most retail crypto theft:
//
//   - drainer signatures: a harmless-looking request that actually grants a
//     stranger permission to take tokens later (permit, approve, delegation)
//   - address poisoning: a destination built to look like one the customer
//     already uses, so a quick glance at the first and last characters passes
package chain

import (
	"fmt"
	"strings"

	"harborline/sentinel/internal/signal"
)

// Danger grades what a signature could do if the other side is hostile.
type Danger int

const (
	Safe        Danger = iota // nothing beyond the stated action
	Caution                   // limited permission
	Drain                     // could take a whole token balance
	TotalAccess               // could take everything in the wallet
)

// Intent is what a wallet request really does.
type Intent struct {
	Danger  Danger `json:"-"`
	Level   string `json:"level"`   // safe, caution, drain, total_access
	Summary string `json:"summary"` // one sentence a customer can understand
}

var levelNames = [...]string{"safe", "caution", "drain", "total_access"}

// Decode explains a wallet_signature signal.
func Decode(s signal.Signal) Intent {
	who := signal.ShortAddress(s.Spender)
	if who == "" {
		who = "this contract"
	}
	asset := s.Asset
	if asset == "" {
		asset = "this token"
	}
	mk := func(d Danger, msg string) Intent { return Intent{Danger: d, Level: levelNames[d], Summary: msg} }

	switch s.Method {
	case signal.MethodDelegate7702:
		return mk(TotalAccess, fmt.Sprintf("Hands control of your whole wallet to %s. It could move every coin and token you hold.", who))
	case signal.MethodSetApprovalForAll:
		return mk(Drain, fmt.Sprintf("Lets %s move every item in this NFT collection out of your wallet, now or later.", who))
	case signal.MethodPermit, signal.MethodPermit2, signal.MethodApprove, signal.MethodIncreaseAllowance:
		gasless := ""
		if s.Method == signal.MethodPermit || s.Method == signal.MethodPermit2 {
			gasless = " It costs nothing to sign, which is why scammers like it."
		}
		if s.Unlimited {
			return mk(Drain, fmt.Sprintf("Lets %s take ALL of your %s, now or later, without asking you again.%s", who, asset, gasless))
		}
		return mk(Caution, fmt.Sprintf("Lets %s spend up to %s of your %s.%s", who, signal.Dollars(s.AmountCents), asset, gasless))
	case signal.MethodTransfer:
		return mk(Safe, fmt.Sprintf("Sends %s in %s to %s.", signal.Dollars(s.AmountCents), asset, signal.ShortAddress(s.ToAddress)))
	}
	return mk(Caution, "Wallet request of a type we could not fully decode.")
}

// Normalize lower-cases an address and drops a 0x prefix.
func Normalize(a string) string {
	a = strings.ToLower(strings.TrimSpace(a))
	return strings.TrimPrefix(a, "0x")
}

// LookAlike reports whether candidate imitates known: same first and last
// four characters (what wallets show), but a different address.
func LookAlike(candidate, known string) bool {
	c, k := Normalize(candidate), Normalize(known)
	if c == k || len(c) < 12 || len(k) < 12 {
		return false
	}
	return c[:4] == k[:4] && c[len(c)-4:] == k[len(k)-4:]
}

// DiffCount counts differing characters between two same-length addresses.
func DiffCount(a, b string) int {
	x, y := Normalize(a), Normalize(b)
	if len(x) != len(y) {
		if len(x) > len(y) {
			return len(x)
		}
		return len(y)
	}
	n := 0
	for i := range x {
		if x[i] != y[i] {
			n++
		}
	}
	return n
}

// FindImpersonated returns the saved address that candidate imitates, if any.
func FindImpersonated(candidate string, saved []string) (string, bool) {
	for _, k := range saved {
		if LookAlike(candidate, k) {
			return k, true
		}
	}
	return "", false
}

// IsKnown reports whether addr is in saved (case-insensitive).
func IsKnown(addr string, saved []string) bool {
	n := Normalize(addr)
	for _, k := range saved {
		if Normalize(k) == n {
			return true
		}
	}
	return false
}
