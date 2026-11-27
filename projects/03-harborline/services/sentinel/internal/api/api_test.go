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
	"harborline/sentinel/internal/rules"
	"harborline/sentinel/internal/scoring"
	"harborline/sentinel/internal/store"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := store.NewMemory(100)
	hub := alerts.NewHub()
	proc := &detect.Processor{Rules: rules.New(rules.DefaultConfig()), Scorer: scoring.Heuristic{}, Store: st,
		Pub: hub, Freezer: detect.LogFreezer{}, Log: log, AlertRisk: 0.7}
	s := &Server{Proc: proc, Store: st, Hub: hub, Log: log, AllowOrigin: "*", DemoEnabled: true, Heartbeat: time.Hour}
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
