// Command sentinel runs Harborline's real-time detection service.
//
//	go run ./cmd/sentinel            # demo mode on :8080, heuristic scoring
//	SCORER_URL=http://localhost:8000 go run ./cmd/sentinel   # use the Python model
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"harborline/sentinel/internal/alerts"
	"harborline/sentinel/internal/api"
	"harborline/sentinel/internal/detect"
	"harborline/sentinel/internal/ledger"
	"harborline/sentinel/internal/rules"
	"harborline/sentinel/internal/scoring"
	"harborline/sentinel/internal/store"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	var scorer scoring.Scorer = scoring.Heuristic{}
	if u := os.Getenv("SCORER_URL"); u != "" {
		timeout, err := time.ParseDuration(env("SCORER_TIMEOUT", "300ms"))
		if err != nil || timeout <= 0 {
			log.Error("SCORER_TIMEOUT must be a positive duration such as 300ms", "value", os.Getenv("SCORER_TIMEOUT"))
			os.Exit(2)
		}
		scorer = scoring.Fallback{Primary: scoring.NewHTTP(u, timeout), Secondary: scoring.Heuristic{}, Log: log}
		log.Info("using model scorer with heuristic fallback", "url", u, "timeout", timeout)
	}
	alertRisk, err := strconv.ParseFloat(env("ALERT_RISK", "0.7"), 64)
	if err != nil {
		log.Error("ALERT_RISK must be a number between 0 and 1", "value", os.Getenv("ALERT_RISK"))
		os.Exit(2)
	}

	holdFor, err := time.ParseDuration(env("HOLD_FOR", "24h"))
	if err != nil || holdFor <= 0 {
		log.Error("HOLD_FOR must be a positive duration such as 24h", "value", os.Getenv("HOLD_FOR"))
		os.Exit(2)
	}

	st := store.NewMemory(500)
	hub := alerts.NewHub()
	led := ledger.New()
	proc := &detect.Processor{Rules: rules.New(rules.DefaultConfig()), Scorer: scorer, Store: st, Pub: hub,
		Freezer: detect.LogFreezer{Log: log}, Ledger: led, Log: log, AlertRisk: alertRisk, HoldFor: holdFor}
	srv := &api.Server{Proc: proc, Store: st, Hub: hub, Ledger: led, Log: log, APIKey: os.Getenv("API_KEY"),
		AllowOrigin: env("ALLOW_ORIGIN", "*"), DemoEnabled: env("DEMO", "on") == "on"}
	if srv.DemoEnabled && srv.APIKey != "" {
		log.Warn("demo routes are on while an API key is set; set DEMO=off in production")
	}

	addr := env("ADDR", ":8080")
	httpSrv := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 5 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		log.Info("sentinel listening", "addr", addr, "demo", srv.DemoEnabled, "auth", srv.APIKey != "", "rules", rules.Version)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server stopped", "err", err)
			stop()
		}
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdown)
	log.Info("sentinel stopped")
}
