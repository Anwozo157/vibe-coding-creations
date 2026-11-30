// Package alerts fans events out to every screen a customer has open. The
// in-memory Hub here is swapped for Redis pub/sub when Sentinel runs as
// several copies behind a load balancer.
package alerts

import (
	"sync"
	"time"

	"harborline/sentinel/internal/rules"
)

// Kind tells the app how to draw an event.
type Kind string

const (
	KindSignal   Kind = "signal"   // something was observed
	KindAlert    Kind = "alert"    // something looks wrong
	KindLockdown Kind = "lockdown" // an account was locked
	KindCase     Kind = "case"     // a recovery case was opened or updated
	KindBridge   Kind = "bridge"   // bridge funds were sent
	KindBlock    Kind = "block"    // a wallet request or withdrawal was stopped before it happened
	KindHold     Kind = "hold"     // an outbound move is paused for the trusted contact
	KindRelease  Kind = "release"  // a hold was resolved (released or cancelled)
	KindPosture  Kind = "posture"  // the customer's threat level changed
)

// Event is one line in the customer's live feed.
type Event struct {
	ID          string         `json:"id"`
	Kind        Kind           `json:"kind"`
	UserID      string         `json:"user_id"`
	AccountID   string         `json:"account_id,omitempty"`
	AccountName string         `json:"account_name,omitempty"`
	SignalID    string         `json:"signal_id,omitempty"`
	Severity    rules.Severity `json:"severity"`
	Risk        float64        `json:"risk,omitempty"`
	Title       string         `json:"title"`
	Reasons     []string       `json:"reasons,omitempty"`
	AmountCents int64          `json:"amount_cents,omitempty"`
	CaseID      string         `json:"case_id,omitempty"`
	HoldID      string         `json:"hold_id,omitempty"`
	Posture     string         `json:"posture,omitempty"`
	Intent      string         `json:"intent,omitempty"`        // plain-English decode of a wallet request
	ToAddress   string         `json:"to_address,omitempty"`    // destination being checked
	LookAlikeOf string         `json:"look_alike_of,omitempty"` // saved address it imitates
	Guardian    string         `json:"guardian,omitempty"`
	Model       string         `json:"model,omitempty"`   // which scorer rated it
	Factors     []string       `json:"factors,omitempty"` // the model's own reasons, independent of the rules
	LedgerSeq   int64          `json:"ledger_seq,omitempty"`
	LedgerHash  string         `json:"ledger_hash,omitempty"`
	At          time.Time      `json:"at"`
}

// Publisher delivers events to subscribers.
type Publisher interface {
	Publish(e Event)
}

// Hub is an in-process Publisher with per-customer subscriptions.
type Hub struct {
	mu   sync.RWMutex
	subs map[string]map[chan Event]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[string]map[chan Event]struct{}{}} }

// Subscribe returns a channel of the customer's events and a cancel func.
func (h *Hub) Subscribe(userID string) (<-chan Event, func()) {
	ch := make(chan Event, 64)
	h.mu.Lock()
	if h.subs[userID] == nil {
		h.subs[userID] = map[chan Event]struct{}{}
	}
	h.subs[userID][ch] = struct{}{}
	h.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs[userID], ch)
			if len(h.subs[userID]) == 0 {
				delete(h.subs, userID)
			}
			h.mu.Unlock()
			close(ch)
		})
	}
}

// Publish never blocks: a screen that cannot keep up misses events rather
// than slowing alerts for everyone else. History is always in the store.
func (h *Hub) Publish(e Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs[e.UserID] {
		select {
		case ch <- e:
		default:
		}
	}
}

// Subscribers reports how many screens a customer has open.
func (h *Hub) Subscribers(userID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs[userID])
}
