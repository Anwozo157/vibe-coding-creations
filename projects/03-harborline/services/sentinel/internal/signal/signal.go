// Package signal defines the events Sentinel watches: everything that can
// happen to a customer's money or identity, across three rails:
//
//	bank      logins, devices, contact changes, transfers
//	exchange  deposits, withdrawal addresses, withdrawals
//	wallet    signature requests (approvals, permits, delegations), sends
//
// Seeing all three rails at once is what lets Harborline spot patterns that a
// bank, an exchange or a wallet cannot see on its own.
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
	// Identity and bank rail.
	Login         Type = "login"          // a sign-in to a linked account
	DeviceChange  Type = "device_change"  // a device never seen before signs in
	SIMSwap       Type = "sim_swap"       // carrier reports the phone number moved to a new SIM
	ContactChange Type = "contact_change" // email or phone on an account changed
	Transfer      Type = "transfer"       // money leaving a bank account
	Breach        Type = "breach"         // customer's email or password found in a leak

	// Exchange and wallet rail.
	AddressAdded     Type = "address_added"     // a new withdrawal address saved on an exchange
	CryptoWithdrawal Type = "crypto_withdrawal" // crypto sent from an exchange or wallet to an address
	WalletSignature  Type = "wallet_signature"  // a dapp asks the wallet to sign something

	// Customer safety.
	Duress Type = "duress" // the customer entered their duress PIN
)

var known = map[Type]bool{Login: true, DeviceChange: true, SIMSwap: true, ContactChange: true, Transfer: true,
	Breach: true, AddressAdded: true, CryptoWithdrawal: true, WalletSignature: true, Duress: true}

// Outbound reports whether the signal moves value away from the customer.
func (t Type) Outbound() bool { return t == Transfer || t == CryptoWithdrawal }

// Precursor reports whether the signal often comes before an account takeover.
func (t Type) Precursor() bool {
	return t == SIMSwap || t == ContactChange || t == DeviceChange || t == Breach || t == Duress
}

// Rails an account can live on.
const (
	RailBank     = "bank"
	RailExchange = "exchange"
	RailWallet   = "wallet"
)

// Payee kinds for bank transfers.
const (
	PayeePerson    = "person"
	PayeeExchange  = "exchange"   // the customer's own crypto exchange account
	PayeeCryptoATM = "crypto_atm" // cash or transfer into a crypto kiosk
)

// Wallet signature methods Sentinel understands. In production these come from
// decoding the transaction or typed data the dapp asked the wallet to sign.
const (
	MethodPermit            = "permit"               // EIP-2612 gasless approval
	MethodPermit2           = "permit2"              // Uniswap Permit2 approval
	MethodApprove           = "approve"              // ERC-20 approve
	MethodIncreaseAllowance = "increase_allowance"   // ERC-20 increaseAllowance
	MethodSetApprovalForAll = "set_approval_for_all" // NFT collection-wide approval
	MethodDelegate7702      = "eip7702_delegate"     // hand the account's code to a contract
	MethodTransfer          = "transfer"             // a plain send
)

var knownMethods = map[string]bool{MethodPermit: true, MethodPermit2: true, MethodApprove: true,
	MethodIncreaseAllowance: true, MethodSetApprovalForAll: true, MethodDelegate7702: true, MethodTransfer: true}

// Signal is one observed event. Amounts are US-dollar value in cents, so bank
// and crypto risk compare on one scale.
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
	PayeeType   string    `json:"payee_type,omitempty"` // person, exchange, crypto_atm
	NewPayee    bool      `json:"new_payee,omitempty"`
	Source      string    `json:"source,omitempty"` // e.g. plaid, carrier, spycloud, wallet
	Rail        string    `json:"rail,omitempty"`   // bank, exchange or wallet (the account's kind)

	// Crypto fields.
	Chain     string `json:"chain,omitempty"`      // ethereum, base, solana...
	Asset     string `json:"asset,omitempty"`      // USDC, ETH...
	ToAddress string `json:"to_address,omitempty"` // destination of a withdrawal or send
	Method    string `json:"method,omitempty"`     // wallet signature method
	Spender   string `json:"spender,omitempty"`    // who gains permission from a signature
	Unlimited bool   `json:"unlimited,omitempty"`  // approval with no cap
	Origin    string `json:"origin,omitempty"`     // website that asked for the signature
}

// Validate checks the fields every pipeline stage relies on.
func (s Signal) Validate() error {
	var errs []error
	if strings.TrimSpace(s.UserID) == "" {
		errs = append(errs, errors.New("user_id is required"))
	}
	if !known[s.Type] {
		errs = append(errs, fmt.Errorf("type %q is not a known signal type", s.Type))
	}
	if s.Type.Outbound() && s.AmountCents <= 0 {
		errs = append(errs, fmt.Errorf("%s needs a positive amount_cents", s.Type))
	}
	if s.AmountCents < 0 {
		errs = append(errs, errors.New("amount_cents cannot be negative"))
	}
	if (s.Type == CryptoWithdrawal || s.Type == AddressAdded) && strings.TrimSpace(s.ToAddress) == "" {
		errs = append(errs, fmt.Errorf("%s needs to_address", s.Type))
	}
	if s.Type == WalletSignature {
		if !knownMethods[s.Method] {
			errs = append(errs, fmt.Errorf("method %q is not a known wallet signature method", s.Method))
		}
		if s.Method != MethodTransfer && strings.TrimSpace(s.Spender) == "" {
			errs = append(errs, errors.New("wallet_signature needs the spender that gains permission"))
		}
		if s.Method == MethodTransfer && strings.TrimSpace(s.ToAddress) == "" {
			errs = append(errs, errors.New("a transfer signature needs to_address"))
		}
	}
	switch s.Rail {
	case "", RailBank, RailExchange, RailWallet:
	default:
		errs = append(errs, fmt.Errorf("rail %q is not bank, exchange or wallet", s.Rail))
	}
	switch s.PayeeType {
	case "", PayeePerson, PayeeExchange, PayeeCryptoATM:
	default:
		errs = append(errs, fmt.Errorf("payee_type %q is not person, exchange or crypto_atm", s.PayeeType))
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

// ShortAddress renders 0x7a3f…9c21 the way wallets show addresses.
func ShortAddress(a string) string {
	if len(a) <= 12 {
		return a
	}
	return a[:6] + "…" + a[len(a)-4:]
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
	asset := s.Asset
	if asset == "" {
		asset = "crypto"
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
		switch {
		case s.PayeeType == PayeeExchange:
			to = "your exchange account (" + to + ")"
		case s.PayeeType == PayeeCryptoATM:
			to = "a crypto ATM (" + to + ")"
		case s.NewPayee:
			to = "a new payee (" + to + ")"
		}
		return fmt.Sprintf("Transfer of %s to %s started from %s.", Dollars(s.AmountCents), to, acct)
	case Breach:
		return "Your email and a password were found in a new data leak."
	case AddressAdded:
		return fmt.Sprintf("New withdrawal address %s saved on %s.", ShortAddress(s.ToAddress), acct)
	case CryptoWithdrawal:
		return fmt.Sprintf("Withdrawal of %s in %s from %s to %s.", Dollars(s.AmountCents), asset, acct, ShortAddress(s.ToAddress))
	case WalletSignature:
		site := s.Origin
		if site == "" {
			site = "a website"
		}
		return fmt.Sprintf("%s asked %s to sign a %s request.", site, acct, strings.ReplaceAll(s.Method, "_", " "))
	case Duress:
		return "Duress PIN entered."
	}
	return string(s.Type)
}
