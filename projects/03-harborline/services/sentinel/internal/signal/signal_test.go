package signal

import "testing"

func TestDollars(t *testing.T) {
	for cents, want := range map[int64]string{0: "$0.00", 5: "$0.05", 485_000: "$4,850.00", 123_456_789: "$1,234,567.89", -250: "-$2.50"} {
		if got := Dollars(cents); got != want {
			t.Errorf("Dollars(%d)=%s want %s", cents, got, want)
		}
	}
}

func TestValidate(t *testing.T) {
	if err := (Signal{UserID: "u", Type: Login}).Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []Signal{
		{Type: Login},                   // no user
		{UserID: "u", Type: "teleport"}, // unknown type
		{UserID: "u", Type: Transfer},   // no amount
		{UserID: "u", Type: Login, AmountCents: -1},
	}
	for i, s := range bad {
		if s.Validate() == nil {
			t.Errorf("case %d should fail validation", i)
		}
	}
}

func TestSummary(t *testing.T) {
	s := Signal{Type: Transfer, AmountCents: 485_000, Payee: "J. Doe", NewPayee: true, AccountName: "Everyday Checking"}
	want := "Transfer of $4,850.00 to a new payee (J. Doe) started from Everyday Checking."
	if got := s.Summary(); got != want {
		t.Fatalf("got %q", got)
	}
}
