package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"harborline/sentinel/internal/alerts"
	"harborline/sentinel/internal/detect"
	"harborline/sentinel/internal/ledger"
	"harborline/sentinel/internal/rules"
	"harborline/sentinel/internal/scoring"
	"harborline/sentinel/internal/store"
)

func newTestServer(t *testing.T) *httptest.Server {
	return newTestServerWith(t, "")
}

func newTestServerWith(t *testing.T, apiKey string) *httptest.Server {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := store.NewMemory(100)
	hub := alerts.NewHub()
	led := ledger.New()
	proc := &detect.Processor{Rules: rules.New(rules.DefaultConfig()), Scorer: scoring.Heuristic{}, Store: st,
		Pub: hub, Freezer: detect.LogFreezer{}, Ledger: led, Log: log, AlertRisk: 0.7}
	s := &Server{Proc: proc, Store: st, Hub: hub, Ledger: led, Log: log, AllowOrigin: "*", DemoEnabled: true,
		APIKey: apiKey, Heartbeat: time.Hour}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func post(t *testing.T, url, body string) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestTakeoverEndToEnd(t *testing.T) {
	ts := newTestServer(t)
	u := ts.URL + "/v1/signals"
	for _, b := range []string{
		`{"user_id":"tony","account_id":"chk","account_name":"Everyday Checking","type":"login"}`,
		`{"user_id":"tony","account_id":"chk","account_name":"Everyday Checking","type":"device_change","device":"Windows laptop","location":"Phoenix, AZ"}`,
		`{"user_id":"tony","type":"sim_swap"}`,
	} {
		if r, out := post(t, u, b); r.StatusCode != http.StatusAccepted {
			t.Fatalf("status %d: %v", r.StatusCode, out)
		}
	}
	r, out := post(t, u, `{"user_id":"tony","account_id":"chk","account_name":"Everyday Checking","type":"transfer","amount_cents":485000,"payee":"J. Doe","new_payee":true}`)
	if r.StatusCode != http.StatusAccepted || out["alerted"] != true {
		t.Fatalf("transfer should alert: %d %v", r.StatusCode, out)
	}
	alert := out["alert"].(map[string]any)
	if alert["severity"] != "high" || alert["risk"].(float64) < 0.9 {
		t.Fatalf("want high risk alert, got %v", alert)
	}

	// Panic locks the account and disputes the flagged transfer.
	r, out = post(t, ts.URL+"/v1/users/tony/panic", "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("panic: %d %v", r.StatusCode, out)
	}
	c := out["case"].(map[string]any)
	if c["disputed_cents"].(float64) != 485000 || len(out["locked"].([]any)) != 1 {
		t.Fatalf("unexpected panic result %v", out)
	}

	// Bridge funds respect the cap and are sent once.
	if r, _ := post(t, ts.URL+"/v1/users/tony/bridge", `{"amount_cents":900000}`); r.StatusCode != http.StatusConflict {
		t.Fatalf("over-cap bridge should be refused, got %d", r.StatusCode)
	}
	if r, out := post(t, ts.URL+"/v1/users/tony/bridge", `{"amount_cents":250000}`); r.StatusCode != http.StatusOK || out["status"] != "bridged" {
		t.Fatalf("bridge: %d %v", r.StatusCode, out)
	}
	if r, _ := post(t, ts.URL+"/v1/users/tony/bridge", `{"amount_cents":250000}`); r.StatusCode != http.StatusConflict {
		t.Fatal("second bridge should be refused")
	}
}

func TestValidationErrors(t *testing.T) {
	ts := newTestServer(t)
	cases := map[string]int{
		`{"user_id":"x","type":"teleport"}`:      http.StatusUnprocessableEntity,
		`{"user_id":"x","type":"transfer"}`:      http.StatusUnprocessableEntity,
		`{"user_id":"x","type":"login","hax":1}`: http.StatusBadRequest,
		`not json`:                               http.StatusBadRequest,
		``:                                       http.StatusBadRequest,
	}
	for body, want := range cases {
		if r, out := post(t, ts.URL+"/v1/signals", body); r.StatusCode != want || out["error"] == "" {
			t.Errorf("%q: got %d %v, want %d", body, r.StatusCode, out, want)
		}
	}
	if r, _ := post(t, ts.URL+"/v1/users/nobody/panic", ""); r.StatusCode != http.StatusConflict {
		t.Errorf("panic with no accounts should be 409, got %d", r.StatusCode)
	}
}

func TestStreamDeliversDemoAttack(t *testing.T) {
	ts := newTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/users/demo/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type %q", ct)
	}

	if r, _ := post(t, ts.URL+"/v1/demo/demo/reset", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("reset %d", r.StatusCode)
	}
	if r, _ := post(t, ts.URL+"/v1/demo/demo/attack", ""); r.StatusCode != http.StatusAccepted {
		t.Fatalf("attack %d", r.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	var high bool
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.HasPrefix(line, []byte("data: ")) {
			continue
		}
		var e alerts.Event
		if err := json.Unmarshal(line[6:], &e); err != nil {
			t.Fatal(err)
		}
		if e.Kind == alerts.KindAlert && e.Severity == rules.High && e.AmountCents == 485000 {
			high = true
			break
		}
	}
	if !high {
		t.Fatal("stream never delivered the high-severity transfer alert")
	}
}

func TestCORSPreflight(t *testing.T) {
	ts := newTestServer(t)
	req, _ := http.NewRequest(http.MethodOptions, ts.URL+"/v1/signals", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight: %d %v", resp.StatusCode, resp.Header)
	}
}

// collect plays a demo scenario and gathers stream events until stop says so.
func collect(t *testing.T, ts *httptest.Server, user, name string, stop func([]alerts.Event) bool) []alerts.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/users/"+user+"/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if r, _ := post(t, ts.URL+"/v1/demo/"+user+"/reset", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("reset %d", r.StatusCode)
	}
	if r, out := post(t, ts.URL+"/v1/demo/"+user+"/scenario/"+name, ""); r.StatusCode != http.StatusAccepted {
		t.Fatalf("scenario %s: %d %v", name, r.StatusCode, out)
	}
	var got []alerts.Event
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.HasPrefix(line, []byte("data: ")) {
			continue
		}
		var e alerts.Event
		if err := json.Unmarshal(line[6:], &e); err != nil {
			t.Fatal(err)
		}
		got = append(got, e)
		if stop(got) {
			return got
		}
	}
	t.Fatalf("stream ended before the scenario finished; got %d events", len(got))
	return nil
}

func count(es []alerts.Event, k alerts.Kind) int {
	n := 0
	for _, e := range es {
		if e.Kind == k {
			n++
		}
	}
	return n
}

func TestWalletScenarioBlocksTwice(t *testing.T) {
	ts := newTestServer(t)
	es := collect(t, ts, "w1", "wallet", func(es []alerts.Event) bool { return count(es, alerts.KindBlock) == 2 })
	var sig, poison alerts.Event
	for _, e := range es {
		if e.Kind == alerts.KindBlock && e.Intent != "" {
			sig = e
		}
		if e.Kind == alerts.KindBlock && e.LookAlikeOf != "" {
			poison = e
		}
	}
	if !strings.Contains(sig.Intent, "ALL of your USDC") || sig.Posture != "elevated" || sig.LedgerHash == "" {
		t.Fatalf("drainer block should explain intent under elevated posture: %+v", sig)
	}
	if poison.ToAddress == poison.LookAlikeOf || poison.LookAlikeOf == "" {
		t.Fatalf("poison block should show both addresses: %+v", poison)
	}
	if count(es, alerts.KindPosture) != 1 {
		t.Fatal("the data leak should raise posture exactly once")
	}
}

func TestScamScenarioHoldsThenGuardianDeclines(t *testing.T) {
	ts := newTestServer(t)
	es := collect(t, ts, "s1", "scam", func(es []alerts.Event) bool { return count(es, alerts.KindRelease) == 1 })
	var hold, rel alerts.Event
	for _, e := range es {
		switch e.Kind {
		case alerts.KindHold:
			hold = e
		case alerts.KindRelease:
			rel = e
		}
	}
	if hold.HoldID == "" || hold.Guardian != "Maria N." || !strings.Contains(strings.Join(hold.Reasons, " "), "bank → exchange") {
		t.Fatalf("hold should name the guardian and the cash-out chain: %+v", hold)
	}
	if rel.HoldID != hold.HoldID || !strings.Contains(rel.Title, "declined") {
		t.Fatalf("guardian should decline the same hold: %+v", rel)
	}
	// The whole story is in a ledger that still verifies.
	resp, err := http.Get(ts.URL + "/v1/audit/verify")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var rep struct {
		OK      bool `json:"ok"`
		Entries int  `json:"entries"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&rep)
	if !rep.OK || rep.Entries < 7 {
		t.Fatalf("audit should verify with every decision recorded: %+v", rep)
	}
}

func TestPrecheck(t *testing.T) {
	ts := newTestServer(t)
	post(t, ts.URL+"/v1/users/p1/addresses", `{"address":"0x7a3F5c1E9b2D4a8F6c0E1b3D5f7A9c2E4b6D9c21"}`)
	r, out := post(t, ts.URL+"/v1/precheck", `{"user_id":"p1","type":"wallet_signature","method":"eip7702_delegate","spender":"0x3f9A2b7C1d8E4f6A0b5C9e3D7a1F2c8B6d4Ec4e1"}`)
	d, _ := out["decision"].(map[string]any)
	if r.StatusCode != http.StatusOK || out["proceed"] != false || d["action"] != "block" || !strings.Contains(d["intent"].(string), "whole wallet") {
		t.Fatalf("7702 delegation should be blocked with an explanation: %d %v", r.StatusCode, out)
	}
	r, out = post(t, ts.URL+"/v1/precheck", `{"user_id":"p1","type":"crypto_withdrawal","amount_cents":5000,"asset":"ETH","to_address":"0x7a3F5c1E9b2D4a8F6c0E1b3D5f7A9c2E4b6D9c21"}`)
	if r.StatusCode != http.StatusOK || out["proceed"] != true {
		t.Fatalf("a small send to the saved address should proceed: %d %v", r.StatusCode, out)
	}
	if r, _ := post(t, ts.URL+"/v1/precheck", `{"user_id":"p1","type":"login"}`); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("precheck should refuse non-money signals, got %d", r.StatusCode)
	}
}

func TestAPIKey(t *testing.T) {
	ts := newTestServerWith(t, "s3cret")
	if r, _ := post(t, ts.URL+"/v1/signals", `{"user_id":"k","type":"login"}`); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing key should be 401, got %d", r.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/signals", strings.NewReader(`{"user_id":"k","type":"login"}`))
	req.Header.Set("Authorization", "Bearer s3cret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("right key should pass, got %d", resp.StatusCode)
	}
	if resp, err := http.Get(ts.URL + "/healthz"); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatal("health check stays open for load balancers")
	}
}
