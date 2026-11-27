package chain

import (
	"strings"
	"testing"

	"harborline/sentinel/internal/signal"
)

const (
	saved    = "0x7a3F5c1E9b2D4a8F6c0E1b3D5f7A9c2E4b6D9c21"
	poisoned = "0x7a3F0d9B2e6C8a1F4b7E3c5A9d2F6e8B1a4C9c21"
	other    = "0xB41c8e2D6f0A3b9C7e5D1a4F8c2E6b0D3f9A7e55"
)

func TestLookAlike(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{poisoned, saved, true},
		{strings.ToUpper(poisoned[2:]), saved, true}, // case and 0x do not matter
		{saved, saved, false},                        // the same address is not a look-alike
		{other, saved, false},
		{"0x7a3f9c21", "0x7a3f0000009c21", false}, // too short to judge
	}
	for _, c := range cases {
		if got := LookAlike(c.a, c.b); got != c.want {
			t.Errorf("LookAlike(%s, %s) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
	if n := DiffCount(poisoned, saved); n < 25 {
		t.Errorf("poisoned address should differ in most middle characters, got %d", n)
	}
	if imp, ok := FindImpersonated(poisoned, []string{other, saved}); !ok || imp != saved {
		t.Errorf("FindImpersonated = %q %v", imp, ok)
	}
	if !IsKnown(strings.ToLower(saved), []string{saved}) || IsKnown(poisoned, []string{saved}) {
		t.Error("IsKnown must match exactly, ignoring case only")
	}
}

func TestDecode(t *testing.T) {
	base := signal.Signal{Spender: "0x3f9A2b7C1d8E4f6A0b5C9e3D7a1F2c8B6d4Ec4e1", Asset: "USDC", AmountCents: 50_000}
	cases := []struct {
		method    string
		unlimited bool
		want      Danger
		phrase    string
	}{
		{signal.MethodPermit2, true, Drain, "ALL of your USDC"},
		{signal.MethodPermit, false, Caution, "up to $500.00"},
		{signal.MethodApprove, true, Drain, "without asking you again"},
		{signal.MethodSetApprovalForAll, false, Drain, "every item in this NFT collection"},
		{signal.MethodDelegate7702, false, TotalAccess, "whole wallet"},
	}
	for _, c := range cases {
		s := base
		s.Method, s.Unlimited = c.method, c.unlimited
		in := Decode(s)
		if in.Danger != c.want || !strings.Contains(in.Summary, c.phrase) {
			t.Errorf("%s unlimited=%v: got %v %q", c.method, c.unlimited, in.Danger, in.Summary)
		}
	}
	tr := Decode(signal.Signal{Method: signal.MethodTransfer, ToAddress: other, AmountCents: 100, Asset: "ETH"})
	if tr.Danger != Safe || tr.Level != "safe" {
		t.Errorf("plain transfer should decode as safe, got %+v", tr)
	}
}
