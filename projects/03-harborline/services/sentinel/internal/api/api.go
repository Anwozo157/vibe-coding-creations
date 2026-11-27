// Package api is Sentinel's HTTP surface. See docs/API.md for the contract.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"harborline/sentinel/internal/alerts"
	"harborline/sentinel/internal/detect"
	"harborline/sentinel/internal/scenario"
	"harborline/sentinel/internal/signal"
	"harborline/sentinel/internal/store"
)

// Server holds the handlers' dependencies.
type Server struct {
	Proc        *detect.Processor
	Store       store.Store
	Hub         *alerts.Hub
	Log         *slog.Logger
	AllowOrigin string // CORS origin for the browser demo; empty disables CORS
	DemoEnabled bool   // exposes /v1/demo/* routes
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
	mux.HandleFunc("GET /v1/users/{user}/stream", s.stream)
	mux.HandleFunc("GET /v1/users/{user}/events", s.events)
	mux.HandleFunc("GET /v1/users/{user}/accounts", s.accounts)
	mux.HandleFunc("POST /v1/users/{user}/panic", s.panic)
	mux.HandleFunc("POST /v1/users/{user}/bridge", s.bridge)
	if s.DemoEnabled {
		mux.HandleFunc("POST /v1/demo/{user}/reset", s.demoReset)
		mux.HandleFunc("POST /v1/demo/{user}/attack", s.demoAttack)
	}
	return s.cors(s.logged(mux))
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
	if err := scenario.Link(r.Context(), s.Proc, user); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": s.Store.Accounts(user)})
}

func (s *Server) demoAttack(w http.ResponseWriter, r *http.Request) {
	user := r.PathValue("user")
	s.stopScenario(user)
	if len(s.Store.Accounts(user)) == 0 {
		if err := scenario.Link(r.Context(), s.Proc, user); err != nil {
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
		if err := scenario.Run(ctx, s.Proc, scenario.AccountTakeover(user)); err != nil && !errors.Is(err, context.Canceled) {
			s.Log.Error("scenario failed", "user", user, "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "attack started", "user": user})
}

// --- helpers ---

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
			h.Set("Access-Control-Allow-Headers", "Content-Type")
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
