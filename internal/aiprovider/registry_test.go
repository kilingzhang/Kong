package aiprovider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestValidateEndpointURL(t *testing.T) {
	t.Parallel()

	got, err := ValidateEndpointURL(" https://api.example.com/v1/// ", "base URL")
	if err != nil || got != "https://api.example.com/v1" {
		t.Fatalf("ValidateEndpointURL valid = (%q, %v), want https://api.example.com/v1", got, err)
	}
	for _, bad := range []string{
		"",
		"not-a-url",
		"ftp://example.com/v1",
		"https://user:pass@example.com/v1",
		"https://example.com/v1?foo=bar",
		"https://example.com/v1#frag",
	} {
		if _, err := ValidateEndpointURL(bad, "base URL"); err == nil {
			t.Fatalf("expected ValidateEndpointURL(%q) to fail", bad)
		}
	}
}

func TestOpenAICompatibleProviderOperationsAndMasking(t *testing.T) {
	t.Parallel()

	const secretKey = "sk-super-secret-token"
	var modelsStatus atomic.Int32
	modelsStatus.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer "+secretKey {
			http.Error(w, "unauthorized: "+gotAuth, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			if st := int(modelsStatus.Load()); st != http.StatusOK {
				http.Error(w, "upstream echoed "+secretKey, st)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{
					{"id": "gpt-4o-mini"},
					{"id": "gpt-4o-mini"},
					{"id": "deepseek-chat"},
				},
			})
		case "/v1/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "deepseek-chat",
				"choices": []map[string]any{
					{"message": map[string]string{"content": "hello back"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p, err := NewOpenAICompatibleProvider(OpenAICompatibleConfig{
		ID:           "local",
		BaseURL:      srv.URL + "/v1",
		DefaultModel: "deepseek-chat",
		APIKey:       secretKey,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	models, err := p.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 2 || models[0] != "gpt-4o-mini" || models[1] != "deepseek-chat" {
		t.Fatalf("unexpected models: %v", models)
	}

	probe, err := p.TestConnection(ctx)
	if err != nil || !probe.OK || probe.Model != "deepseek-chat" || len(probe.Models) != 2 {
		t.Fatalf("TestConnection: probe=%+v err=%v", probe, err)
	}

	resp, err := p.Complete(ctx, ChatRequest{
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil || resp.Model != "deepseek-chat" || resp.Text != "hello back" {
		t.Fatalf("Complete: resp=%+v err=%v", resp, err)
	}

	// When /models is 404, TestConnection falls back to Complete when DefaultModel is set.
	modelsStatus.Store(http.StatusNotFound)
	fallbackProbe, err := p.TestConnection(ctx)
	if err != nil || !fallbackProbe.OK || fallbackProbe.Model != "deepseek-chat" {
		t.Fatalf("TestConnection completion fallback failed: probe=%+v err=%v", fallbackProbe, err)
	}

	// Secret must never leak in error strings.
	modelsStatus.Store(http.StatusInternalServerError)
	if _, err := p.ListModels(ctx); err == nil || strings.Contains(err.Error(), secretKey) {
		t.Fatalf("ListModels error leaked secret or unexpectedly succeeded: %v", err)
	}
}

// A model that thinks before it answers is asked not to, in the word it takes,
// and one that will not hear of it is asked plainly. What it takes is asked for
// once, and an error that has another reason is not asked about again.
func TestAQuickAnswerIsAskedForInTheWordTheModelTakes(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model  string `json:"model"`
			Effort string `json:"reasoning_effort"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		asked = append(asked, in.Model+":"+in.Effort)
		switch {
		case in.Model == "down":
			http.Error(w, "no room", http.StatusServiceUnavailable)
		case in.Model == "low" && in.Effort == "none", in.Model == "plain" && in.Effort != "":
			http.Error(w, "unsupported value", http.StatusBadRequest)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": "ok"}}}})
		}
	}))
	defer srv.Close()
	p, err := NewOpenAICompatibleProvider(OpenAICompatibleConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		model string
		quick bool
		want  string
		fails bool
	}{
		{"new", true, "new:none", false}, {"new", false, "new:", false},
		{"low", true, "low:none low:low", false}, {"low", true, "low:low", false},
		{"plain", true, "plain:none plain:low plain:", false}, {"plain", true, "plain:", false},
		{"down", true, "down:none", true},
	} {
		asked = nil
		_, err := p.Complete(context.Background(), ChatRequest{Model: c.model, Quick: c.quick, Messages: []ChatMessage{{Role: "user", Content: "hi"}}})
		if got := strings.Join(asked, " "); got != c.want || (err != nil) != c.fails {
			t.Errorf("%s, quick %v: asked %q, %v, want %q", c.model, c.quick, got, err, c.want)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	if _, err := p.Complete(ctx, ChatRequest{Model: "new"}); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "took too long") {
		t.Errorf("too late: %v", err)
	}
}

func TestSystemOneProviderCircuitAndProbe(t *testing.T) {
	t.Parallel()

	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sys-secret" {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		if fail.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{
				"q1": map[string]any{"type": "noul", "noul": 0.85},
			},
		})
	}))
	defer srv.Close()

	now := time.Unix(1_700_000_000, 0)
	drv, err := NewSystemOneProvider(SystemOneDriverConfig{
		Endpoint:         srv.URL,
		Model:            kongproto.DefaultSystemOneModel,
		Token:            "sys-secret",
		Timeout:          time.Second,
		CircuitCooldown:  5 * time.Minute,
		ExplicitEndpoint: false,
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	res, err := drv.EvaluateNoul(ctx, NoulRequest{
		State:     map[string]any{"ok": true},
		Questions: map[string]NoulQuestion{"q1": {Type: "noul", Instructions: "check"}},
	})
	if err != nil || res.Answers["q1"].Noul != 0.85 {
		t.Fatalf("EvaluateNoul: res=%+v err=%v", res, err)
	}

	// Failure opens circuit for 5m.
	fail.Store(true)
	if _, err := drv.EvaluateNoul(ctx, NoulRequest{Questions: map[string]NoulQuestion{"q1": {Type: "noul"}}}); err == nil {
		t.Fatal("expected EvaluateNoul error when server failed")
	}
	if drv.CanEvaluate(now.Add(2 * time.Minute)) {
		t.Fatal("expected circuit breaker open at +2m")
	}

	// Recovery still allows TestConnection probe directly without touching circuit state.
	fail.Store(false)
	probe, err := drv.TestConnection(ctx)
	if err != nil || !probe.OK {
		t.Fatalf("TestConnection failed after backend recovery: probe=%+v err=%v", probe, err)
	}
	if drv.CanEvaluate(now.Add(2 * time.Minute)) {
		t.Fatal("TestConnection must not reset circuit breaker")
	}
	if !drv.CanEvaluate(now.Add(5 * time.Minute)) {
		t.Fatal("expected circuit breaker closed after cooldown")
	}
}

type stubChatDriver struct {
	id, proto string
}

func (s *stubChatDriver) ID() string       { return s.id }
func (s *stubChatDriver) Protocol() string { return s.proto }
func (s *stubChatDriver) TestConnection(context.Context) (ProbeResult, error) {
	return ProbeResult{OK: true}, nil
}
func (s *stubChatDriver) ListModels(context.Context) ([]string, error) { return []string{"stub-1"}, nil }
func (s *stubChatDriver) Complete(context.Context, ChatRequest) (ChatResponse, error) {
	return ChatResponse{Model: "stub-1", Text: "ok"}, nil
}

func TestRegistryLifecycleAndCustomProtocol(t *testing.T) {
	t.Parallel()

	reg := NewRegistry(nil)
	reg.RegisterChatDriver("custom_proto", func(cfg kongproto.AIProviderConfig, apiKey string, _ *http.Client) (ChatCompleter, error) {
		return &stubChatDriver{id: cfg.ID, proto: "custom_proto"}, nil
	})

	cfg := kongproto.NodeAIConfig{
		DefaultProviderID: "p1",
		Providers: []kongproto.AIProviderConfig{
			{ID: "p1", Name: "Primary", Protocol: kongproto.AIProtocolOpenAICompatible, Enabled: true, BaseURL: "http://127.0.0.1:3425/v1"},
			{ID: "p2", Name: "Disabled", Protocol: kongproto.AIProtocolOpenAICompatible, Enabled: false, BaseURL: "http://127.0.0.1:3426/v1"},
			{ID: "p3", Name: "Custom", Protocol: "custom_proto", Enabled: true, BaseURL: "http://127.0.0.1:3427"},
		},
		SystemOne: kongproto.SystemOneConfig{
			Enabled:   true,
			Endpoint:  kongproto.DefaultSystemOneURL,
			Model:     kongproto.DefaultSystemOneModel,
			TimeoutMs: kongproto.DefaultSystemOneTimeoutMs,
		},
	}
	reg.Configure(cfg, map[string]string{"p1": "k1"}, "tok-1")

	drv, gotCfg, err := reg.Chat("default")
	if err != nil || gotCfg.ID != "p1" || drv.ID() != "p1" {
		t.Fatalf("Chat(default) = (%v, %+v, %v)", drv, gotCfg, err)
	}
	id, proto := ProviderSummary(drv)
	if id != "p1" || proto != kongproto.AIProtocolOpenAICompatible {
		t.Fatalf("ProviderSummary = (%q, %q)", id, proto)
	}
	if _, _, err := reg.Chat("p2"); err != ErrProviderDisabled {
		t.Fatalf("expected ErrProviderDisabled for p2, got %v", err)
	}
	if _, _, err := reg.Chat("missing"); err != ErrProviderNotFound {
		t.Fatalf("expected ErrProviderNotFound, got %v", err)
	}
	cDrv, _, err := reg.Chat("p3")
	if err != nil || cDrv.Protocol() != "custom_proto" {
		t.Fatalf("expected registered custom driver, got (%v, %v)", cDrv, err)
	}
	sysBefore, _, ok := reg.SystemOne()
	if !ok || sysBefore == nil {
		t.Fatal("expected enabled SystemOne evaluator")
	}

	// Unchanged SystemOne config preserves exact instance.
	cfg.Providers[0].Name = "Renamed"
	reg.Configure(cfg, map[string]string{"p1": "k1"}, "tok-1")
	sysAfter, _, ok := reg.SystemOne()
	if !ok || sysAfter != sysBefore {
		t.Fatal("expected SystemOne instance preserved when its settings are unchanged")
	}

	// Disabling SystemOne detaches active evaluator.
	cfg.SystemOne.Enabled = false
	reg.Configure(cfg, map[string]string{"p1": "k1"}, "tok-1")
	if _, _, ok := reg.SystemOne(); ok {
		t.Fatal("expected disabled SystemOne to return ok=false")
	}
}
