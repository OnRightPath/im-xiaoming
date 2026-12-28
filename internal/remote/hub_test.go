package remote

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPairSingleUseOwnershipAndExpiry(t *testing.T) {
	h := NewHub()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	pair := h.Issue(1)
	other := h.Issue(2)
	if len(pair.Code) != 12 || pair.ExpiresAt != now.Add(PairTTL) {
		t.Fatalf("invalid pair: %+v", pair)
	}
	const attempts = 24
	results := make(chan ExchangeResponse, attempts)
	var wg sync.WaitGroup
	for range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			grant, err := h.Exchange(strings.ToLower(pair.Code))
			if err == nil {
				results <- grant
			}
		}()
	}
	wg.Wait()
	close(results)
	var grants []ExchangeResponse
	for grant := range results {
		grants = append(grants, grant)
	}
	if len(grants) != 1 {
		t.Fatalf("pair exchanged %d times", len(grants))
	}
	if h.PairForUser(1) != nil || h.PairForUser(2) == nil {
		t.Fatal("consumed or unrelated pair remains available")
	}
	nodes := h.List(1)
	if len(nodes) != 1 || nodes[0].ID != grants[0].NodeID || nodes[0].Online {
		t.Fatalf("invalid owner nodes: %+v", nodes)
	}
	if len(h.List(2)) != 0 || h.Revoke(2, grants[0].NodeID) {
		t.Fatal("cross-owner access succeeded")
	}
	if !h.Revoke(1, grants[0].NodeID) || len(h.List(1)) != 0 {
		t.Fatal("revoke failed")
	}
	now = now.Add(PairTTL + time.Second)
	if _, err := h.Exchange(other.Code); err == nil {
		t.Fatal("expired code accepted")
	}
}

func TestIssueReplacesOnlyOutstandingCode(t *testing.T) {
	h := NewHub()
	first := h.Issue(1)
	second := h.Issue(1)
	other := h.Issue(2)
	if _, err := h.Exchange(first.Code); err == nil {
		t.Fatal("replaced code accepted")
	}
	if _, err := h.Exchange(second.Code); err != nil {
		t.Fatal("current code rejected")
	}
	h.RevokePair(1)
	if h.PairForUser(2) == nil {
		t.Fatal("unrelated pair revoked")
	}
	if _, err := h.Exchange(other.Code); err != nil {
		t.Fatal("unrelated code rejected")
	}
}
