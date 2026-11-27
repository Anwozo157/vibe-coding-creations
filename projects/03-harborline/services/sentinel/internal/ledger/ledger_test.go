package ledger

import (
	"encoding/json"
	"sync"
	"testing"
)

func fill(l *Ledger, n int) {
	for i := 0; i < n; i++ {
		l.Append(Entry{UserID: "u", Action: "allow", RulesVersion: "test"})
	}
}

func TestChainLinksAndVerifies(t *testing.T) {
	l := New()
	fill(l, 5)
	r := l.Verify()
	if !r.OK || r.Entries != 5 {
		t.Fatalf("fresh chain should verify: %+v", r)
	}
	es := l.Entries("", 0)
	if es[len(es)-1].Prev != Genesis || es[0].Prev != es[1].Hash {
		t.Fatal("entries are not linked")
	}
	if head, _ := l.Head(); head.Hash != r.Head {
		t.Fatal("report head should be the last hash")
	}
}

func TestTamperIsCaught(t *testing.T) {
	l := New()
	fill(l, 6)
	l.tamperForTest(3, "quietly edited")
	r := l.Verify()
	if r.OK || r.BrokenAt != 3 {
		t.Fatalf("edit to entry 3 should be caught there, got %+v", r)
	}
}

func TestExportedChainVerifies(t *testing.T) {
	l := New()
	fill(l, 4)
	// Round-trip through JSON, as an auditor's export would.
	b, _ := json.Marshal(reverse(l.Entries("", 0)))
	var es []Entry
	if err := json.Unmarshal(b, &es); err != nil {
		t.Fatal(err)
	}
	if r := VerifyChain(es); !r.OK {
		t.Fatalf("exported chain should verify: %+v", r)
	}
	es = append(es[:1], es[2:]...) // delete an entry
	if r := VerifyChain(es); r.OK {
		t.Fatal("a deleted entry should break the chain")
	}
}

func TestConcurrentAppends(t *testing.T) {
	l := New()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); fill(l, 10) }()
	}
	wg.Wait()
	if r := l.Verify(); !r.OK || r.Entries != 200 {
		t.Fatalf("concurrent appends broke the chain: %+v", r)
	}
}

func reverse(es []Entry) []Entry {
	out := make([]Entry, len(es))
	for i, e := range es {
		out[len(es)-1-i] = e
	}
	return out
}
