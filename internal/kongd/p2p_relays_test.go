package kongd

import (
	"context"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNormalizeCustomIrohRelaysAndFormatting(t *testing.T) {
	// 1. Legacy CSV migration
	legacy, csv, err := meshconn.NormalizeCustomIrohRelays(nil, "https://203.0.113.10:7842/, https://198.51.100.20:7842/")
	if err != nil {
		t.Fatalf("NormalizeCustomIrohRelays(legacy): %v", err)
	}
	if len(legacy) != 2 {
		t.Fatalf("expected 2 relays, got %d", len(legacy))
	}
	if csv != "https://203.0.113.10:7842/, https://198.51.100.20:7842/" {
		t.Fatalf("unexpected csv: %q", csv)
	}
	if legacy[0].ID == "" || legacy[1].ID == "" || legacy[0].ID == legacy[1].ID {
		t.Fatalf("expected distinct stable IDs, got %+v", legacy)
	}

	// 2. Structured list with deduplication, disable toggle, and alias formatting
	structured := []kongproto.CustomIrohRelay{
		{Name: "  示例中继 · 甲地 ", URL: "HTTPS://203.0.113.10:7842/", Enabled: true},
		{Name: "Duplicate SZ", URL: "https://203.0.113.10:7842", Enabled: false},
		{Name: "示例中继 · 乙地", URL: "https://198.51.100.20:7842/", Enabled: false},
	}
	norm, enabledCSV, err := meshconn.NormalizeCustomIrohRelays(structured, "")
	if err != nil {
		t.Fatalf("NormalizeCustomIrohRelays(structured): %v", err)
	}
	if len(norm) != 2 {
		t.Fatalf("expected deduped length 2, got %d: %+v", len(norm), norm)
	}
	if norm[0].Name != "示例中继 · 甲地" {
		t.Fatalf("expected trimmed name, got %q", norm[0].Name)
	}
	if enabledCSV != "https://203.0.113.10:7842/" {
		t.Fatalf("expected only enabled relay in CSV, got %q", enabledCSV)
	}

	// 3. Alias formatting & default port stripping
	if got := meshconn.FormatIrohRelayLabel("https://203.0.113.10:7842/", norm); got != "示例中继 · 甲地" {
		t.Fatalf("FormatIrohRelayLabel(matched) = %q, want 示例中继 · 甲地", got)
	}
	if got := meshconn.FormatIrohRelayLabel("https://usw1-1.relay.n0.iroh.link./", norm); got != "usw1-1.relay.n0.iroh.link" {
		t.Fatalf("FormatIrohRelayLabel(default) = %q", got)
	}
	if got := meshconn.FormatIrohRelayLabel("https://1.2.3.4:7842/", nil); got != "1.2.3.4:7842" {
		t.Fatalf("FormatIrohRelayLabel(custom port) = %q", got)
	}

	// 4. Reject invalid schemes
	if _, _, err := meshconn.NormalizeCustomIrohRelays([]kongproto.CustomIrohRelay{{URL: "ftp://bad.example.com", Enabled: true}}, ""); err == nil {
		t.Fatal("expected error for ftp:// relay URL")
	}

	// 5. ServerSettings.Equal treats nil vs empty IrohRelays identically
	a := defaultServerSettings()
	b := a
	b.IrohRelays = []kongproto.CustomIrohRelay{}
	if !a.Equal(b) {
		t.Fatal("expected nil and empty IrohRelays to be Equal")
	}
	b.IrohRelays = norm
	if a.Equal(b) {
		t.Fatal("expected differing IrohRelays to not be Equal")
	}
}

func TestProbeSingleIrohRelay(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ping" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	res := meshconn.ProbeSingleIrohRelay(context.Background(), srv.URL)
	if !res.Reachable || res.RTTMs <= 0 {
		t.Fatalf("expected reachable single relay probe, got %+v", res)
	}

	bad := meshconn.ProbeSingleIrohRelay(context.Background(), "not-a-url")
	if bad.Reachable || bad.Error == "" {
		t.Fatalf("expected validation error for invalid URL, got %+v", bad)
	}
}

func TestCustomRelayAuthTokenHandlingAndRedaction(t *testing.T) {
	relays := []kongproto.CustomIrohRelay{
		{ID: "r1", Name: "TX", URL: "https://198.51.100.20:7842/", Token: "secret-tok-123", Enabled: true},
	}
	if pub := meshconn.EffectiveIrohRelayCSV(relays, ""); pub != "https://198.51.100.20:7842/" {
		t.Fatalf("public CSV leaked token: %q", pub)
	}
	if dial := meshconn.EffectiveIrohRelayDialCSV(relays, ""); dial != "https://198.51.100.20:7842/?token=secret-tok-123" {
		t.Fatalf("dial CSV missing token: %q", dial)
	}

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	res := meshconn.ProbeSingleIrohRelayWithToken(context.Background(), srv.URL, "secret-tok-123")
	if !res.Reachable {
		t.Fatalf("expected reachable token probe, got %+v", res)
	}
	if gotAuth != "Bearer secret-tok-123" {
		t.Fatalf("expected Bearer auth header, got %q", gotAuth)
	}
	if res.URL != srv.URL {
		t.Fatalf("expected redacted URL %q in probe result, got %q", srv.URL, res.URL)
	}
}
