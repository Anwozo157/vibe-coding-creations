// Package api is Sentinel's HTTP surface. See docs/API.md for the contract.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"harborline/sentinel/internal/alerts"
	"harborline/sentinel/internal/detect"
	"harborline/sentinel/internal/ledger"
	"harborline/sentinel/internal/posture"
	"harborline/sentinel/internal/scenario"
	"harborline/sentinel/internal/signal"
	"harborline/sentinel/internal/store"
)

// Server holds the handlers' dependencies.
type Server struct {
	Proc        *detect.Processor
	Store       store.Store
	Hub         *alerts.Hub
	Ledger      *ledger.Ledger
	Log         *slog.Logger
	AllowOrigin string // CORS origin for the browser app; empty disables CORS
	DemoEnabled bool   // exposes /v1/demo/* routes
	APIKey      string // when set, every /v1 route needs it (Bearer header, or ?key= for streams)
	Heartbeat   time.Duration

	mu      sync.Mutex
	running map[string]context.CancelFunc // demo scenarios per user
}

const maxBody = 64 << 10

// Handler returns the routed, logged handler.
func (s *Server) Handler() http.Handler {
	if s.Heartbeat == 0 {
		s.Heartbeat = 15 * time.Second
	}
	s.running = map[string]context.CancelFunc{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /v1/signals", s.postSignal)
	mux.HandleFunc("POST /v1/precheck", s.precheck)
	mux.HandleFunc("GET /v1/users/{user}/stream", s.stream)
	mux.HandleFunc("GET /v1/users/{user}/events", s.events)
	mux.HandleFunc("GET /v1/users/{user}/accounts", s.accounts)
	mux.HandleFunc("GET /v1/users/{user}/posture", s.posture)
	mux.HandleFunc("POST /v1/users/{user}/guardian", s.setGuardian)
	mux.HandleFunc("POST /v1/users/{user}/addresses", s.saveAddress)
	mux.HandleFunc("POST /v1/users/{user}/panic", s.panic)
	mux.HandleFunc("POST /v1/users/{user}/bridge", s.bridge)
	mux.HandleFunc("POST /v1/holds/{id}/decision", s.holdDecision)
	mux.HandleFunc("GET /v1/audit", s.audit)
	mux.HandleFunc("GET /v1/audit/verify", s.auditVerify)
	if s.DemoEnabled {
		mux.HandleFunc("POST /v1/demo/{user}/reset", s.demoReset)
		mux.HandleFunc("POST /v1/demo/{user}/scenario/{name}", s.demoScenario)
		mux.HandleFunc("POST /v1/demo/{user}/attack", s.demoScenario) // kept for older demo pages
	}
	return s.cors(s.logged(s.auth(mux)))
}

func (s *Server) postSignal(w http.ResponseWriter, r *http.Request) {
	var sig signal.Signal
	if err := decode(w, r, &sig); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := s.Proc.Process(r.Context(), sig)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

// precheck is what a wallet extension or exchange calls before it lets a
// signature or withdrawal go through. It answers synchronously with the
// decision and a plain-English explanation to show the customer.
func (s *Server) precheck(w http.ResponseWriter, r *http.Request) {
	var sig signal.Signal
	if err := decode(w, r, &sig); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	switch sig.Type {
	case signal.WalletSignature, signal.CryptoWithdrawal, signal.AddressAdded, signal.Transfer:
	default:
		writeErr(w, http.StatusUnprocessableEntity, fmt.Errorf("precheck takes wallet_signature, crypto_withdrawal, address_added or transfer, not %q", sig.Type))
		return
	}
	out, err := s.Proc.Process(r.Context(), sig)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	reasons := make([]string, 0, len(out.Findings))
	for _, f := range out.Findings {
		reasons = append(reasons, f.Reason)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"proceed":  out.Decision.Action == detect.Allow || out.Decision.Action == detect.Warn,
		"decision": out.Decision,
		"reasons":  reasons,
	})
}

// stream sends the customer's events as Server-Sent Events. SSE is one-way,
// runs over plain HTTP, reconnects on its own and needs no extra library,
// which fits alerts flowing from server to app.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}
	user := r.PathValue("user")
	ch, cancel := s.Hub.Subscribe(user)
	defer cancel()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 2000\n: connected\n\n")
	fl.Flush()

	tick := time.NewTicker(s.Heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case e, ok := <-ch:
			if !ok {
				return
			}
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", e.ID, e.Kind, b)
			fl.Flush()
		}
	}
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"events": s.Store.Events(r.PathValue("user"), 100)})
}

func (s *Server) accounts(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"accounts": s.Store.Accounts(r.PathValue("user"))})
}

func (s *Server) posture(w http.ResponseWriter, r *http.Request) {
	user := r.PathValue("user")
	now := time.Now().UTC()
	p := posture.Assess(now, s.Store.Recent(user, now.Add(-posture.Window)))
	writeJSON(w, http.StatusOK, map[string]any{"posture": p, "description": p.Describe()})
}

func (s *Server) setGuardian(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decode(w, r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		writeErr(w, http.StatusUnprocessableEntity, errors.New("name is required"))
		return
	}
	s.Store.SetGuardian(r.PathValue("user"), strings.TrimSpace(body.Name))
	writeJSON(w, http.StatusOK, map[string]string{"guardian": strings.TrimSpace(body.Name)})
}

func (s *Server) saveAddress(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Address string `json:"address"`
	}
	if err := decode(w, r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(strings.TrimSpace(body.Address)) < 12 {
		writeErr(w, http.StatusUnprocessableEntity, errors.New("address looks too short"))
		return
	}
	user := r.PathValue("user")
	s.Store.SaveAddress(user, strings.TrimSpace(body.Address))
	writeJSON(w, http.StatusOK, map[string]any{"saved": s.Store.SavedAddresses(user)})
}

func (s *Server) panic(w http.ResponseWriter, r *http.Request) {
	res, err := s.Proc.Panic(r.Context(), r.PathValue("user"))
	if errors.Is(err, detect.ErrNoAccounts) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) bridge(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AmountCents int64 `json:"amount_cents"`
	}
	if err := decode(w, r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	c, err := s.Proc.Bridge(r.Context(), r.PathValue("user"), body.AmountCents)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) holdDecision(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Release bool   `json:"release"`
		By      string `json:"by"`
	}
	if err := decode(w, r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	h, err := s.Proc.ResolveHold(r.Context(), r.PathValue("id"), body.Release, strings.TrimSpace(body.By))
	switch {
	case errors.Is(err, detect.ErrHoldDecided):
		writeErr(w, http.StatusConflict, err)
	case err != nil:
		writeErr(w, http.StatusNotFound, err)
	default:
		writeJSON(w, http.StatusOK, h)
	}
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": s.Ledger.Entries(r.URL.Query().Get("user"), limit)})
}

func (s *Server) auditVerify(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Ledger.Verify())
}

func (s *Server) stopScenario(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.running[user]; c != nil {
		c()
		delete(s.running, user)
	}
}

func (s *Server) demoReset(w http.ResponseWriter, r *http.Request) {
	user := r.PathValue("user")
	s.stopScenario(user)
	s.Store.Reset(user)
	if err := scenario.Link(r.Context(), s.Proc, s.Store, user); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": s.Store.Accounts(user), "guardian": s.Store.Guardian(user)})
}

func (s *Server) demoScenario(w http.ResponseWriter, r *http.Request) {
	user, name := r.PathValue("user"), r.PathValue("name")
	if name == "" {
		name = "takeover"
	}
	steps, err := scenario.Build(name, user)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	s.stopScenario(user)
	if len(s.Store.Accounts(user)) == 0 {
		if err := scenario.Link(r.Context(), s.Proc, s.Store, user); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	s.mu.Lock()
	s.running[user] = cancel
	s.mu.Unlock()
	go func() {
		defer s.stopScenario(user)
		if err := scenario.Run(ctx, s.Proc, steps); err != nil && !errors.Is(err, context.Canceled) {
			s.Log.Error("scenario failed", "user", user, "scenario", name, "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "scenario started", "scenario": name, "user": user})
}

// --- middleware and helpers ---

// auth requires the API key on /v1 routes when one is configured. Browsers
// cannot set headers on EventSource, so streams may pass it as ?key=.
// Demo routes stay open only when no key is set.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.APIKey == "" || !strings.HasPrefix(r.URL.Path, "/v1/") || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got == "" && strings.HasSuffix(r.URL.Path, "/stream") {
			got = r.URL.Query().Get("key")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.APIKey)) != 1 {
			writeErr(w, http.StatusUnauthorized, errors.New("missing or wrong API key"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("request body is empty")
		}
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": strings.ReplaceAll(err.Error(), "\n", "; ")})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.AllowOrigin != "" {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", s.AllowOrigin)
			h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, code: 200}
		next.ServeHTTP(sw, r)
		s.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "status", sw.code, "dur", time.Since(start))
	})
}
