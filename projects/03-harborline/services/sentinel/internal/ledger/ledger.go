// Package ledger is Sentinel's tamper-evident decision record. Every decision
// (allow, warn, block, hold, lockdown, bridge) is appended with the SHA-256 of
// the entry before it, so changing or deleting any past entry breaks every
// hash after it. A bank's risk team or an auditor can re-check the whole chain
// with one call, and see which rules version made each call.
package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// Genesis is the "previous hash" of the first entry.
const Genesis = "0000000000000000000000000000000000000000000000000000000000000000"

// Entry is one recorded decision.
type Entry struct {
	Seq          int64     `json:"seq"`
	At           time.Time `json:"at"`
	UserID       string    `json:"user_id"`
	SignalID     string    `json:"signal_id,omitempty"`
	Action       string    `json:"action"`
	Severity     string    `json:"severity,omitempty"`
	Risk         float64   `json:"risk,omitempty"`
	Rules        []string  `json:"rules,omitempty"`
	RulesVersion string    `json:"rules_version"`
	Model        string    `json:"model,omitempty"`
	Detail       string    `json:"detail,omitempty"`
	Prev         string    `json:"prev"`
	Hash         string    `json:"hash"`
}

// digest hashes every field except Hash itself, in a fixed order.
func digest(e Entry) string {
	e.Hash = ""
	b, _ := json.Marshal(e) // struct field order is fixed, so output is canonical
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Ledger is an append-only, in-memory chain. A database-backed version keeps
// the same contract and adds periodic anchoring of the head hash.
type Ledger struct {
	mu      sync.RWMutex
	entries []Entry
}

func New() *Ledger { return &Ledger{} }

// Append records e and returns it with Seq, Prev and Hash filled in.
func (l *Ledger) Append(e Entry) Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	e.Seq = int64(len(l.entries) + 1)
	e.Prev = Genesis
	if n := len(l.entries); n > 0 {
		e.Prev = l.entries[n-1].Hash
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	e.At = e.At.UTC().Truncate(time.Microsecond)
	e.Hash = digest(e)
	l.entries = append(l.entries, e)
	return e
}

// Head returns the latest entry.
func (l *Ledger) Head() (Entry, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.entries) == 0 {
		return Entry{}, false
	}
	return l.entries[len(l.entries)-1], true
}

// Entries returns entries for one user (or all users when userID is ""),
// newest first, up to limit (0 = all).
func (l *Ledger) Entries(userID string, limit int) []Entry {
	l.mu.RLock()
	defer l.mu.RUnlock()
	var out []Entry
	for i := len(l.entries) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if userID == "" || l.entries[i].UserID == userID {
			out = append(out, l.entries[i])
		}
	}
	return out
}

// Report is the result of re-checking the chain.
type Report struct {
	OK       bool   `json:"ok"`
	Entries  int    `json:"entries"`
	Head     string `json:"head,omitempty"`
	BrokenAt int64  `json:"broken_at,omitempty"`
	Problem  string `json:"problem,omitempty"`
}

// Verify recomputes every hash and link.
func (l *Ledger) Verify() Report {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return VerifyChain(l.entries)
}

// VerifyChain checks any slice of entries in order, e.g. one exported to an auditor.
func VerifyChain(es []Entry) Report {
	prev := Genesis
	for i, e := range es {
		if e.Seq != int64(i+1) {
			return Report{Entries: len(es), BrokenAt: e.Seq, Problem: fmt.Sprintf("entry %d is out of sequence", e.Seq)}
		}
		if e.Prev != prev {
			return Report{Entries: len(es), BrokenAt: e.Seq, Problem: fmt.Sprintf("entry %d does not link to the entry before it", e.Seq)}
		}
		if digest(e) != e.Hash {
			return Report{Entries: len(es), BrokenAt: e.Seq, Problem: fmt.Sprintf("entry %d was changed after it was recorded", e.Seq)}
		}
		prev = e.Hash
	}
	r := Report{OK: true, Entries: len(es)}
	if len(es) > 0 {
		r.Head = es[len(es)-1].Hash
	}
	return r
}

// tamperForTest lets tests prove that edits are caught.
func (l *Ledger) tamperForTest(seq int64, detail string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries[seq-1].Detail = detail
}
