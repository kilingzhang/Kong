//go:build !ios && !android

package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func TestReadPiStatusParsesConfigWithoutSecrets(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)

	writePiTestFile(t, filepath.Join(dir, "auth.json"), `{
		"google-ai-ultra": {"type": "oauth", "access": "SECRET_ACCESS", "refresh": "SECRET_REFRESH"}
	}`)
	writePiTestFile(t, filepath.Join(dir, "settings.json"), `{
		"defaultProvider": "magpie",
		"defaultModel": "zcode/GLM-5.3-Flash",
		"defaultThinkingLevel": "max"
	}`)
	writePiTestFile(t, filepath.Join(dir, "models.json"), `{
		"providers": {
			"magpie": {
				"name": "magpie",
				"api": "openai-completions",
				"baseUrl": "http://127.0.0.1:3425/v1",
				"apiKey": "SECRET_API_KEY",
				"models": [
					{"id": "zcode/GLM-5.3-Flash", "name": "GLM 5.3 Flash", "reasoning": true, "input": ["text", "image"]},
					{"id": "deepseek/deepseek-v4.1", "name": "DeepSeek V4.1", "reasoning": false, "input": ["text"]}
				]
			}
		}
	}`)

	st := readPiStatus()
	if st.ConfigDir != dir || st.AuthPath != filepath.Join(dir, "auth.json") {
		t.Fatalf("unexpected config paths: %+v", st)
	}
	if len(st.AuthProviders) != 1 || st.AuthProviders[0].Provider != "google-ai-ultra" || st.AuthProviders[0].Type != "oauth" {
		t.Fatalf("unexpected auth providers: %+v", st.AuthProviders)
	}
	if st.DefaultProvider != "magpie" || st.DefaultModel != "zcode/GLM-5.3-Flash" || st.DefaultThinking != "max" {
		t.Fatalf("unexpected defaults: provider=%q model=%q thinking=%q", st.DefaultProvider, st.DefaultModel, st.DefaultThinking)
	}
	if len(st.ModelProviders) != 1 {
		t.Fatalf("model providers = %+v", st.ModelProviders)
	}
	provider := st.ModelProviders[0]
	if provider.Name != "magpie" || !provider.HasAPIKey || provider.ModelCount != 2 || provider.BaseURL != "http://127.0.0.1:3425/v1" {
		t.Fatalf("unexpected model provider: %+v", provider)
	}
	if len(st.Models) != 2 || st.Models[0].Model != "zcode/GLM-5.3-Flash" || len(st.Models[0].SupportedEfforts) == 0 {
		t.Fatalf("unexpected models: %+v", st.Models)
	}
	if len(st.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", st.Warnings)
	}

	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SECRET_ACCESS", "SECRET_REFRESH", "SECRET_API_KEY"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("status leaked %q: %s", secret, raw)
		}
	}

	st.Installed = true
	st.AuthStatus = agentproto.ExternalCLIAuthAuthenticated
	snap := agentproto.BuildPiProviderStatusSnapshot(st)
	if snap.Driver != agentproto.EnginePi || !snap.Ready || !snap.Authenticated || len(snap.Models) != 2 {
		t.Fatalf("unexpected Pi snapshot: %+v", snap)
	}
	if strings.Contains(string(snap.Detail), "SECRET_") {
		t.Fatalf("snapshot detail leaked credentials: %s", snap.Detail)
	}
}

func TestPiStatusWithoutServiceReadsLocalConfiguration(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	writePiTestFile(t, filepath.Join(dir, "auth.json"), `{"local": {"type": "api_key"}}`)
	writePiTestFile(t, filepath.Join(dir, "settings.json"), `{"defaultProvider": "local", "defaultModel": "qwen"}`)
	writePiTestFile(t, filepath.Join(dir, "models.json"), `{
		"providers": {"local": {"baseUrl": "http://localhost:11434/v1", "models": [{"id": "qwen", "name": "Qwen"}]}}
	}`)

	driver := NewDriver(Options{})
	snap, err := driver.Status(context.Background(), agentproto.ProviderStatusOptions{})
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	st, ok := agentproto.DecodeProviderStatusDetail[agentproto.PiStatus](snap)
	if !ok {
		t.Fatalf("missing Pi detail: %s", snap.Detail)
	}
	if st.DefaultModel != "qwen" || st.AuthStatus != agentproto.ExternalCLIAuthAuthenticated || len(st.Models) != 1 {
		t.Fatalf("unexpected status detail: %+v", st)
	}
	if snap.Installed {
		t.Fatalf("driver without a service must not invent an installed binary: %+v", snap)
	}
}

func writePiTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
