// Package signal defines the events Sentinel watches: everything that can
// happen to a customer's money or identity, from a login to a transfer.
package signal

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Type is the kind of event. Precursors (device, SIM, contact, breach) usually
// arrive before money moves, which is where Harborline gets its head start.
type Type string

const (
	Login         Type = "login"          // a sign-in to a linked account
	DeviceChange  Type = "device_change"  // a device never seen before signs in
	SIMSwap       Type = "sim_swap"       // carrier reports the phone number moved to a new SIM
	ContactChange Type = "contact_change" // email or phone on the bank account changed
	Transfer      Type = "transfer"       // money leaving an account
	Breach        Type = "breach"         // customer's email or password found in a leak
)

var known = map[Type]bool{Login: true, DeviceChange: true, SIMSwap: true, ContactChange: true, Transfer: true, Breach: true}

// Signal is one observed event. Amounts are in cents to avoid float rounding.
type Signal struct {
	ID          string    `json:"id"`
	UserID      string    `json:"user_id"`
	AccountID   string    `json:"account_id,omitempty"`
	AccountName string    `json:"account_name,omitempty"`
	Type        Type      `json:"type"`
	At          time.Time `json:"at"`
	AmountCents int64     `json:"amount_cents,omitempty"`
	Device      string    `json:"device,omitempty"`
	Location    string    `json:"location,omitempty"`
	Payee       string    `json:"payee,omitempty"`
	NewPayee    bool      `json:"new_payee,omitempty"`
	Source      string    `json:"source,omitempty"` // e.g. plaid, carrier, spycloud
}

// Validate checks the fields every pipeline stage relies on.
func (s Signal) Validate() error {
	var errs []error
	if strings.TrimSpace(s.UserID) == "" {
		errs = append(errs, errors.New("user_id is required"))
	}
	if !known[s.Type] {
		errs = append(errs, fmt.Errorf("type %q is not one of login, device_change, sim_swap, contact_change, transfer, breach", s.Type))
	}
	if s.Type == Transfer && s.AmountCents <= 0 {
		errs = append(errs, errors.New("transfer needs a positive amount_cents"))
	}
	if s.AmountCents < 0 {
		errs = append(errs, errors.New("amount_cents cannot be negative"))
	}
	return errors.Join(errs...)
}

// Dollars formats cents as $1,234.56.
func Dollars(cents int64) string {
	neg := cents < 0
	if neg {
		cents = -cents
	}
	whole := fmt.Sprintf("%d", cents/100)
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	out := fmt.Sprintf("$%s.%02d", b.String(), cents%100)
	if neg {
		out = "-" + out
	}
	return out
}

// Summary is the plain-English line shown in the customer's feed.
func (s Signal) Summary() string {
	acct := s.AccountName
	if acct == "" {
		acct = "a linked account"
	}
	where := ""
	if s.Location != "" {
		where = ", " + s.Location
	}
	switch s.Type {
	case Login:
		return fmt.Sprintf("Sign-in to %s%s.", acct, where)
	case DeviceChange:
		dev := s.Device
		if dev == "" {
			dev = "an unknown device"
		}
		return fmt.Sprintf("New device signed in to %s: %s%s.", acct, dev, where)
	case SIMSwap:
		return "Your mobile carrier reports a SIM swap request on your number."
	case ContactChange:
		return fmt.Sprintf("Contact details changed on %s.", acct)
	case Transfer:
		to := "a payee"
		if s.Payee != "" {
			to = s.Payee
		}
		if s.NewPayee {
			to = "a new payee (" + to + ")"
		}
		return fmt.Sprintf("Transfer of %s to %s started from %s.", Dollars(s.AmountCents), to, acct)
	case Breach:
		return "Your email and a password were found in a new data leak."
	}
	return string(s.Type)
}
