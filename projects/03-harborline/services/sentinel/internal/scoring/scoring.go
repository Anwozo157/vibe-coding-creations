// Package scoring turns findings into a 0–1 risk score. In production the
// score comes from the Python model service (Phase 3); if that service is slow
// or down, a built-in heuristic answers so a customer is never left unalerted.
package scoring

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"time"

	"harborline/sentinel/internal/rules"
	"harborline/sentinel/internal/signal"
)

// Factor is one reason behind a model score, in plain English.
type Factor struct {
	Name   string  `json:"name"`
	Label  string  `json:"label"`
	Impact float64 `json:"impact"`
}

// Result is a risk score plus the factors that drove it.
type Result struct {
	Risk    float64  `json:"risk"`
	Top     []string `json:"top_factors"`
	Factors []Factor `json:"factors,omitempty"`
	Model   string   `json:"model"`
}

// Labels returns the factors' plain-English labels.
func (r Result) Labels() []string {
	out := make([]string, 0, len(r.Factors))
	for _, f := range r.Factors {
		out = append(out, f.Label)
	}
	return out
}

// Input is everything a scorer may look at for one signal. History holds the
// customer's earlier signals only; SavedAddresses are the withdrawal addresses
// they trust, so a model can spot look-alikes and known destinations.
type Input struct {
	Signal         signal.Signal   `json:"signal"`
	History        []signal.Signal `json:"history"`
	Findings       []rules.Finding `json:"findings"`
	SavedAddresses []string        `json:"saved_addresses"`
}

// Scorer is anything that can score a signal.
type Scorer interface {
	Score(ctx context.Context, in Input) (Result, error)
}

// Heuristic scores from the rule findings alone. Each finding adds weight; the
// result is squashed so several medium findings can still reach "high".
type Heuristic struct{}

func (Heuristic) Score(_ context.Context, in Input) (Result, error) {
	s, history, fs := in.Signal, in.History, in.Findings
	w := map[rules.Severity]float64{rules.Low: 0.4, rules.Medium: 1.0, rules.High: 2.2}
	sum := 0.0
	var top []string
	for _, f := range fs {
		sum += w[f.Severity]
		if len(top) < 3 {
			top = append(top, f.Rule)
		}
	}
	// Recent precursors raise the stakes on any money movement.
	if s.Type.Outbound() || s.Type == signal.WalletSignature || s.Type == signal.AddressAdded {
		for _, h := range history {
			if s.At.Sub(h.At) <= time.Hour && !h.At.After(s.At) &&
				(h.Type == signal.SIMSwap || h.Type == signal.DeviceChange || h.Type == signal.ContactChange) {
				sum += 0.3
			}
		}
	}
	risk := 1 - math.Exp(-sum/1.6)
	risk = math.Round(risk*100) / 100
	return Result{Risk: risk, Top: top, Model: "heuristic-v1"}, nil
}

// HTTP calls the Python scoring service at POST {BaseURL}/score.
type HTTP struct {
	BaseURL string
	Client  *http.Client
}

func NewHTTP(baseURL string, timeout time.Duration) *HTTP {
	return &HTTP{BaseURL: baseURL, Client: &http.Client{Timeout: timeout}}
}

func (h *HTTP) Score(ctx context.Context, in Input) (Result, error) {
	if in.History == nil {
		in.History = []signal.Signal{}
	}
	if in.SavedAddresses == nil {
		in.SavedAddresses = []string{}
	}
	body, err := json.Marshal(in)
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.BaseURL+"/score", bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.Client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("scoring service returned %s", resp.Status)
	}
	var r Result
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return Result{}, fmt.Errorf("decode score: %w", err)
	}
	if r.Risk < 0 || r.Risk > 1 {
		return Result{}, fmt.Errorf("risk %v out of range", r.Risk)
	}
	if r.Model == "" {
		return Result{}, fmt.Errorf("scoring service did not name its model")
	}
	return r, nil
}

// Fallback tries Primary and answers with Secondary when Primary fails.
type Fallback struct {
	Primary, Secondary Scorer
	Log                *slog.Logger
}

func (f Fallback) Score(ctx context.Context, in Input) (Result, error) {
	r, err := f.Primary.Score(ctx, in)
	if err == nil {
		return r, nil
	}
	if f.Log != nil {
		f.Log.Warn("model scorer failed, using fallback", "err", err, "signal", in.Signal.ID)
	}
	return f.Secondary.Score(ctx, in)
}
