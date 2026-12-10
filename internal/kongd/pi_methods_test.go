//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

func TestPiRPCEndpointsExposeSafeStatus(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR", "PI_CODING_AGENT_DIR"} {
		t.Setenv(name, "")
	}
	stateDir := t.TempDir()
	piConfigDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", piConfigDir)

	fakeBin := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '1.8.0'; exit 0; fi\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(piConfigDir, "auth.json"), []byte(`{
		"google-ai-ultra": {"type": "oauth", "access": "SECRET-ACCESS", "refresh": "SECRET-REFRESH"}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(piConfigDir, "models.json"), []byte(`{
		"providers": {
			"magpie": {
				"name": "magpie",
				"api": "openai-completions",
				"baseUrl": "http://127.0.0.1:3425/v1",
				"apiKey": "SECRET-API-KEY",
				"models": [
					{"id": "zcode/GLM-5.3-Flash", "name": "GLM 5.3 Flash", "reasoning": true},
					{"id": "kimi-k2", "name": "Kimi K2"}
				]
			}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(piConfigDir, "settings.json"), []byte(`{
		"defaultProvider": "magpie",
		"defaultModel": "zcode/GLM-5.3-Flash",
		"defaultThinkingLevel": "max"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.agent.Close() })
	t.Cleanup(func() { _ = srv.terms.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	peer := newTestConn("test-peer", kongproto.Principal{}, nil)
	call := func(method string, params any) json.RawMessage {
		t.Helper()
		b, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("marshal %s: %v", method, err)
		}
		res, apiErr := srv.dispatchProviderMethod(ctx, peer.cl, method, b)
		if apiErr != nil {
			t.Fatalf("RPC %s failed: %+v", method, apiErr)
		}
		return res
	}
	decodePi := func(raw json.RawMessage, label string) (agentproto.PiStatus, agentproto.ProviderStatusSnapshot) {
		t.Helper()
		var snap agentproto.ProviderStatusSnapshot
		if err := json.Unmarshal(raw, &snap); err != nil {
			t.Fatalf("unmarshal %s: %v", label, err)
		}
		st, ok := agentproto.DecodeProviderStatusDetail[agentproto.PiStatus](snap)
		if !ok {
			t.Fatalf("missing pi detail in %s: %+v", label, snap)
		}
		return st, snap
	}

	if _, err := srv.agent.ConfigureExternalCLIBinary(ctx, agentproto.EnginePi, agentproto.ProviderBinaryConfig{
		Mode:             agentproto.BinaryModeCustom,
		CustomBinaryPath: fakeBin,
	}); err != nil {
		t.Fatalf("ConfigureExternalCLIBinary: %v", err)
	}

	statusRaw := call("provider.status", map[string]any{"driver": agentproto.EnginePi})
	st, snap := decodePi(statusRaw, "provider.status")
	assertPiStatus(t, st, snap)

	refreshRaw := call("provider.refresh", map[string]any{
		"driver":         agentproto.EnginePi,
		"force":          true,
		"refresh_models": true,
	})
	refreshSt, refreshSnap := decodePi(refreshRaw, "provider.refresh")
	assertPiStatus(t, refreshSt, refreshSnap)

	for _, raw := range []json.RawMessage{statusRaw, refreshRaw} {
		if strings.Contains(string(raw), "SECRET") {
			t.Fatalf("Pi provider status leaked a credential: %s", raw)
		}
	}
}

func assertPiStatus(t *testing.T, st agentproto.PiStatus, snap agentproto.ProviderStatusSnapshot) {
	t.Helper()
	if !st.Installed || st.Version != "1.8.0" {
		t.Fatalf("unexpected Pi install status: %+v", st)
	}
	if st.ConfigDir != os.Getenv("PI_CODING_AGENT_DIR") {
		t.Fatalf("config dir = %q, want %q", st.ConfigDir, os.Getenv("PI_CODING_AGENT_DIR"))
	}
	if len(st.AuthProviders) != 1 || st.AuthProviders[0].Provider != "google-ai-ultra" || st.AuthProviders[0].Type != "oauth" {
		t.Fatalf("unexpected Pi auth providers: %+v", st.AuthProviders)
	}
	if st.DefaultProvider != "magpie" || st.DefaultModel != "zcode/GLM-5.3-Flash" || st.DefaultThinking != "max" {
		t.Fatalf("unexpected Pi defaults: provider=%q model=%q thinking=%q", st.DefaultProvider, st.DefaultModel, st.DefaultThinking)
	}
	if len(st.ModelProviders) != 1 || st.ModelProviders[0].Name != "magpie" || st.ModelProviders[0].ModelCount != 2 || !st.ModelProviders[0].HasAPIKey {
		t.Fatalf("unexpected Pi model providers: %+v", st.ModelProviders)
	}
	if len(st.Models) != 2 {
		t.Fatalf("Pi models = %d, want 2: %+v", len(st.Models), st.Models)
	}
	if !snap.Installed || !snap.Authenticated || !snap.Ready {
		t.Fatalf("unexpected Pi snapshot flags: %+v", snap)
	}
	if len(snap.Models) != 2 {
		t.Fatalf("Pi snapshot models = %d, want 2", len(snap.Models))
	}
}
