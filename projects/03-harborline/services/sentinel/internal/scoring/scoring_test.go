package scoring

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"harborline/sentinel/internal/rules"
	"harborline/sentinel/internal/signal"
)

func TestHeuristicRanksTakeoverAboveBreach(t *testing.T) {
	ctx := context.Background()
	high := []rules.Finding{{Rule: "a", Severity: rules.High}, {Rule: "b", Severity: rules.High}, {Rule: "c", Severity: rules.Medium}}
	med := []rules.Finding{{Rule: "breach", Severity: rules.Medium}}
	r1, _ := Heuristic{}.Score(ctx, Input{Signal: signal.Signal{Type: signal.Transfer}, Findings: high})
	r2, _ := Heuristic{}.Score(ctx, Input{Signal: signal.Signal{Type: signal.Breach}, Findings: med})
	r0, _ := Heuristic{}.Score(ctx, Input{Signal: signal.Signal{Type: signal.Login}})
	if !(r1.Risk > 0.9 && r2.Risk < 0.7 && r0.Risk == 0) {
		t.Fatalf("unexpected risks: takeover %v breach %v login %v", r1.Risk, r2.Risk, r0.Risk)
	}
	if len(r1.Top) != 3 || r1.Model != "heuristic-v1" {
		t.Fatalf("bad result %+v", r1)
	}
}

func TestHTTPScorer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/score" || r.Method != http.MethodPost {
			http.Error(w, "nope", 404)
			return
		}
		var req Input
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Signal.UserID != "u1" || req.SavedAddresses[0] != "0xabc" {
			http.Error(w, "bad", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"risk": 0.81, "top_factors": []string{"sim_swap_recent"}, "model": "hl-gbm-1.0",
			"factors": []map[string]any{{"name": "sim_swap_recent", "label": "SIM swap on your number in the last hour", "impact": 1.2}}})
	}))
	defer srv.Close()
	r, err := NewHTTP(srv.URL, time.Second).Score(context.Background(), Input{Signal: signal.Signal{UserID: "u1"}, SavedAddresses: []string{"0xabc"}})
	if err != nil || r.Risk != 0.81 || r.Model != "hl-gbm-1.0" || r.Labels()[0] != "SIM swap on your number in the last hour" {
		t.Fatalf("got %+v err %v", r, err)
	}
}

func TestFallbackWhenModelIsDown(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	defer slow.Close()
	f := Fallback{Primary: NewHTTP(slow.URL, 20*time.Millisecond), Secondary: Heuristic{}}
	r, err := f.Score(context.Background(), Input{Signal: signal.Signal{Type: signal.Breach}, Findings: []rules.Finding{{Rule: "breach", Severity: rules.Medium}}})
	if err != nil || r.Model != "heuristic-v1" {
		t.Fatalf("expected heuristic fallback, got %+v err %v", r, err)
	}
}
