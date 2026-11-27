// Package store keeps signals, events and recovery cases. Memory is the
// zero-setup version used for demos and tests; PostgreSQL implements the same
// interface in production.
package store

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"harborline/sentinel/internal/alerts"
	"harborline/sentinel/internal/signal"
)

// Account is what Sentinel knows about one linked account.
type Account struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Locked   bool      `json:"locked"`
	LockedAt time.Time `json:"locked_at,omitzero"`
}

// Case tracks one recovery from first alert to refund.
type Case struct {
	ID             string    `json:"id"`
	UserID         string    `json:"user_id"`
	Status         string    `json:"status"` // open, disputed, bridged, refunded, closed
	DisputedCents  int64     `json:"disputed_cents"`
	BridgedCents   int64     `json:"bridged_cents"`
	OpenedAt       time.Time `json:"opened_at"`
	TriggerEventID string    `json:"trigger_event_id,omitempty"`
}

// Store is the persistence contract.
type Store interface {
	AddSignal(s signal.Signal)
	Recent(userID string, since time.Time) []signal.Signal
	AddEvent(e alerts.Event)
	Events(userID string, limit int) []alerts.Event
	Accounts(userID string) []Account
	LockAccount(userID, accountID string, at time.Time) (Account, bool)
	OpenCase(userID string, at time.Time, triggerID string) Case
	UpdateCase(c Case) error
	LatestCase(userID string) (Case, bool)
	Reset(userID string)
}

// Memory is a thread-safe in-memory Store.
type Memory struct {
	mu       sync.Mutex
	perUser  int
	signals  map[string][]signal.Signal
	events   map[string][]alerts.Event
	accounts map[string]map[string]*Account
	cases    map[string][]Case
	caseSeq  int
}

// NewMemory keeps up to perUser signals and events per customer.
func NewMemory(perUser int) *Memory {
	return &Memory{perUser: perUser, signals: map[string][]signal.Signal{}, events: map[string][]alerts.Event{},
		accounts: map[string]map[string]*Account{}, cases: map[string][]Case{}, caseSeq: 20416}
}

func trim[T any](xs []T, n int) []T {
	if len(xs) > n {
		return append([]T(nil), xs[len(xs)-n:]...)
	}
	return xs
}

func (m *Memory) AddSignal(s signal.Signal) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.signals[s.UserID] = trim(append(m.signals[s.UserID], s), m.perUser)
	if s.AccountID != "" {
		if m.accounts[s.UserID] == nil {
			m.accounts[s.UserID] = map[string]*Account{}
		}
		a := m.accounts[s.UserID][s.AccountID]
		if a == nil {
			a = &Account{ID: s.AccountID}
			m.accounts[s.UserID][s.AccountID] = a
		}
		if s.AccountName != "" {
			a.Name = s.AccountName
		}
	}
}

func (m *Memory) Recent(userID string, since time.Time) []signal.Signal {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []signal.Signal
	for _, s := range m.signals[userID] {
		if !s.At.Before(since) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Memory) AddEvent(e alerts.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events[e.UserID] = trim(append(m.events[e.UserID], e), m.perUser)
}

// Events returns the newest events first.
func (m *Memory) Events(userID string, limit int) []alerts.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.events[userID]
	out := make([]alerts.Event, 0, len(src))
	for i := len(src) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		out = append(out, src[i])
	}
	return out
}

func (m *Memory) Accounts(userID string) []Account {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Account, 0, len(m.accounts[userID]))
	for _, a := range m.accounts[userID] {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// LockAccount returns the account and whether this call locked it.
func (m *Memory) LockAccount(userID, accountID string, at time.Time) (Account, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accounts[userID][accountID]
	if a == nil {
		return Account{}, false
	}
	if a.Locked {
		return *a, false
	}
	a.Locked, a.LockedAt = true, at
	return *a, true
}

func (m *Memory) OpenCase(userID string, at time.Time, triggerID string) Case {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.caseSeq++
	c := Case{ID: fmt.Sprintf("HL-%d", m.caseSeq), UserID: userID, Status: "open", OpenedAt: at, TriggerEventID: triggerID}
	m.cases[userID] = append(m.cases[userID], c)
	return c
}

func (m *Memory) UpdateCase(c Case) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, x := range m.cases[c.UserID] {
		if x.ID == c.ID {
			m.cases[c.UserID][i] = c
			return nil
		}
	}
	return fmt.Errorf("case %s not found", c.ID)
}

func (m *Memory) LatestCase(userID string) (Case, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cs := m.cases[userID]
	if len(cs) == 0 {
		return Case{}, false
	}
	return cs[len(cs)-1], true
}

// Reset clears one customer's data (used by the demo's Reset button).
func (m *Memory) Reset(userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.signals, userID)
	delete(m.events, userID)
	delete(m.accounts, userID)
	delete(m.cases, userID)
}
