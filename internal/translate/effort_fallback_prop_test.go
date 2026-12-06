package translate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"pgregory.net/rapid"
)

// effortGateway is a fake OpenAI-compatible gateway that accepts only some
// reasoning_effort values ("" means the field was omitted) and records every
// value it was asked for.
type effortGateway struct {
	mu       sync.Mutex
	accepted map[string]bool
	seen     []string
}

func (g *effortGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	effort, _ := body["reasoning_effort"].(string)
	g.mu.Lock()
	g.seen = append(g.seen, effort)
	ok := g.accepted[effort]
	g.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Unsupported value for reasoning_effort"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"text\":\"Hello\"}"}}]}`))
}

func (g *effortGateway) takeSeen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	seen := g.seen
	g.seen = nil
	return seen
}

// TestProp_ReasoningEffortFallbackPicksFastestAccepted is the rule behind
// 1874bf50: whatever subset of efforts a gateway accepts (omitting the field
// always works), a translation succeeds; it walks the fallback chain in order
// and stops at the first accepted effort, never skipping a faster one and
// never retrying one already rejected. When the effort was not configured, a
// later client for the same gateway and model goes straight to that effort.
func TestProp_ReasoningEffortFallbackPicksFastestAccepted(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		gw := &effortGateway{accepted: map[string]bool{
			"":     true,
			"none": rapid.Bool().Draw(rt, "acceptsNone"),
			"low":  rapid.Bool().Draw(rt, "acceptsLow"),
			"high": rapid.Bool().Draw(rt, "acceptsHigh"),
		}}
		srv := httptest.NewServer(gw) // a fresh URL keeps the shared effort cache per check
		defer srv.Close()
		configured := rapid.SampledFrom([]string{"", "none", "low", "high", " HIGH "}).Draw(rt, "configured")
		cfg := Config{BaseURL: srv.URL + "/v1", Model: "m", ReasoningEffort: configured}

		out, err := NewClient(cfg, srv.Client()).TranslateToEnglish(context.Background(), "你好")
		if err != nil || out != "Hello" {
			rt.Fatalf("TranslateToEnglish = (%q, %v)", out, err)
		}
		chain := effortFallbackChain(configured)
		first := slices.IndexFunc(chain, func(e string) bool { return gw.accepted[e] })
		if seen := gw.takeSeen(); !slices.Equal(seen, chain[:first+1]) {
			rt.Fatalf("configured %q, accepted %v: tried %q, want %q", configured, gw.accepted, seen, chain[:first+1])
		}

		if _, err := NewClient(cfg, srv.Client()).TranslateToEnglish(context.Background(), "再见"); err != nil {
			rt.Fatalf("second TranslateToEnglish: %v", err)
		}
		seen := gw.takeSeen()
		if configured == "" && !slices.Equal(seen, chain[first:first+1]) {
			rt.Fatalf("unconfigured second call tried %q, want only the remembered %q", seen, chain[first])
		}
		if configured != "" && !slices.Equal(seen, chain[:first+1]) {
			rt.Fatalf("configured %q second call tried %q, want the same walk %q", configured, seen, chain[:first+1])
		}
	})
}
