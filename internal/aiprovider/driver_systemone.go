package aiprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

const (
	defaultSystemOneTimeout  = kongproto.DefaultSystemOneTimeoutMs * time.Millisecond
	defaultSystemOneCooldown = 5 * time.Minute
)

// SystemOneDriverConfig configures a SystemOne Noul evaluation client.
type SystemOneDriverConfig struct {
	Endpoint         string
	Model            string
	Token            string
	Timeout          time.Duration
	CircuitCooldown  time.Duration
	ExplicitEndpoint bool
	HTTPClient       *http.Client
	Now              func() time.Time
}

// SystemOneProvider implements NoulEvaluator against a SystemOne endpoint.
type SystemOneProvider struct {
	cfg              SystemOneDriverConfig
	mu               sync.Mutex
	circuitOpenUntil time.Time
}

// NewSystemOneProvider constructs a validated SystemOne Noul driver.
func NewSystemOneProvider(cfg SystemOneDriverConfig) (*SystemOneProvider, error) {
	endpoint, err := ValidateEndpointURL(cfg.Endpoint, "SystemOne endpoint")
	if err != nil {
		return nil, err
	}
	cfg.Endpoint = endpoint
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.Model == "" {
		cfg.Model = kongproto.DefaultSystemOneModel
	}
	cfg.Token = strings.TrimSpace(cfg.Token)
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultSystemOneTimeout
	}
	if cfg.CircuitCooldown <= 0 {
		cfg.CircuitCooldown = defaultSystemOneCooldown
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	return &SystemOneProvider{cfg: cfg}, nil
}

func (p *SystemOneProvider) ID() string       { return "systemone" }
func (p *SystemOneProvider) Protocol() string { return kongproto.AIProtocolSystemOne }

func (p *SystemOneProvider) currentTime() time.Time {
	if p != nil && p.cfg.Now != nil {
		return p.cfg.Now()
	}
	return time.Now()
}

// CanEvaluate reports whether the endpoint circuit breaker allows a call at now.
func (p *SystemOneProvider) CanEvaluate(now time.Time) bool {
	if p == nil || p.cfg.Endpoint == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.circuitOpenUntil.IsZero() || !now.Before(p.circuitOpenUntil)
}

// NoteFailure opens the circuit breaker for non-explicit endpoints after a request failure.
func (p *SystemOneProvider) NoteFailure(now time.Time) {
	if p == nil || p.cfg.ExplicitEndpoint {
		return
	}
	p.mu.Lock()
	p.circuitOpenUntil = now.Add(p.cfg.CircuitCooldown)
	p.mu.Unlock()
}

func (p *SystemOneProvider) EvaluateNoul(ctx context.Context, req NoulRequest) (NoulResponse, error) {
	now := p.currentTime()
	if !p.CanEvaluate(now) {
		return NoulResponse{}, ErrCircuitOpen
	}
	resp, err := p.doEvaluate(ctx, req)
	if err != nil {
		p.NoteFailure(p.currentTime())
		return NoulResponse{}, err
	}
	return resp, nil
}

// EvaluateNoulBestEffort evaluates a request without opening the shared circuit
// breaker on failure. Search is latency-bounded and must not disable the
// post-turn triage path for five minutes when a query times out.
func (p *SystemOneProvider) EvaluateNoulBestEffort(ctx context.Context, req NoulRequest) (NoulResponse, error) {
	if !p.CanEvaluate(p.currentTime()) {
		return NoulResponse{}, ErrCircuitOpen
	}
	return p.doEvaluate(ctx, req)
}

func (p *SystemOneProvider) doEvaluate(ctx context.Context, req NoulRequest) (NoulResponse, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.cfg.Model
	}
	if model == "" {
		model = kongproto.DefaultSystemOneModel
	}
	reqCtx, cancel := context.WithTimeout(ctx, p.cfg.Timeout)
	defer cancel()

	body := map[string]any{
		"model":     model,
		"state":     req.State,
		"questions": req.Questions,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return NoulResponse{}, err
	}
	started := time.Now()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.cfg.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return NoulResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.cfg.Token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.cfg.Token)
	}
	resp, err := p.cfg.HTTPClient.Do(httpReq)
	if err != nil {
		return NoulResponse{}, fmt.Errorf("connect to %s: %s", p.cfg.Endpoint, redactSecret(err.Error(), p.cfg.Token, 300))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return NoulResponse{}, fmt.Errorf("read SystemOne response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return NoulResponse{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, redactSecret(string(raw), p.cfg.Token, 300))
	}
	var parsed struct {
		Answers map[string]NoulAnswer `json:"answers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return NoulResponse{}, fmt.Errorf("parse SystemOne response: %w", err)
	}
	if parsed.Answers == nil {
		return NoulResponse{}, errors.New("SystemOne response missing answers")
	}
	return NoulResponse{
		Model:     model,
		Answers:   parsed.Answers,
		LatencyMs: max(int64(1), time.Since(started).Milliseconds()),
	}, nil
}

func (p *SystemOneProvider) TestConnection(ctx context.Context) (ProbeResult, error) {
	started := time.Now()
	resp, err := p.doEvaluate(ctx, NoulRequest{
		Model: p.cfg.Model,
		State: map[string]any{"probe": true},
		Questions: map[string]NoulQuestion{
			"health_check": {
				Type:         "noul",
				Instructions: "Connectivity check. Reply quickly.",
				Criteria: map[string]string{
					"true":  "Health check probe received.",
					"false": "Not applicable.",
				},
			},
		},
	})
	if err != nil {
		return ProbeResult{
			Endpoint:  p.cfg.Endpoint,
			Model:     p.cfg.Model,
			LatencyMs: time.Since(started).Milliseconds(),
		}, err
	}
	return ProbeResult{
		OK:        true,
		Endpoint:  p.cfg.Endpoint,
		Model:     resp.Model,
		LatencyMs: max(int64(1), resp.LatencyMs),
	}, nil
}
