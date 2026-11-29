//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestParseCLIModelsOutput(t *testing.T) {
	raw := "\x1b[1mAvailable models\x1b[0m\n\n" +
		"auto - Auto (default)\n" +
		"composer-2.5 - Composer 2.5\n" +
		"grok-4.7-low-fast - Grok 4.7  Low Fast\u200b\u200b\n" +
		"openai/gpt-5.4\n" +
		"anthropic/claude-sonnet-4-5\n"

	got := parseCLIModelsOutput(raw)
	if len(got) != 5 {
		t.Fatalf("parsed %d models, want 5: %+v", len(got), got)
	}
	if got[0].Model != "auto" || got[0].DisplayName != "Auto" || !got[0].IsDefault {
		t.Fatalf("unexpected model[0]: %+v", got[0])
	}
	if got[2].Model != "grok-4.7-low-fast" || got[2].DisplayName != "Grok 4.7 Low Fast" {
		t.Fatalf("expected cleaned zero-width spaces and collapsed whitespace, got %+v", got[2])
	}
	if got[3].Model != "openai/gpt-5.4" || got[3].DisplayName != "openai/gpt-5.4" {
		t.Fatalf("unexpected provider/model slug: %+v", got[3])
	}
}

func TestExternalEngineModelsDiskCacheAndBinaryResolution(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	probeCountFile := filepath.Join(tmp, "probe-count")
	cursorBin := filepath.Join(binDir, "cursor-agent")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo \"2026.07.09-a3815c0\"; exit 0; fi\n" +
		"if [ \"$1\" = \"models\" ]; then echo x >> \"" + probeCountFile + "\"; printf 'Available models\\n\\nauto - Auto (default)\\ncomposer-2.5 - Composer 2.5\\n'; exit 0; fi\n" +
		"exit 0\n"
	if err := os.WriteFile(cursorBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	stateDir := filepath.Join(tmp, "state")
	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ConfigureExternalCLIBinary(context.Background(), agentproto.EngineCursor, agentproto.ProviderBinaryConfig{
		Mode:             agentproto.BinaryModeCustom,
		CustomBinaryPath: cursorBin,
	}); err != nil {
		svc.Close()
		t.Fatalf("ConfigureExternalCLIBinary: %v", err)
	}

	if gotPath := svc.ResolveExternalCLIBinaryPath(context.Background(), agentproto.EngineCursor); gotPath != cursorBin {
		svc.Close()
		t.Fatalf("ResolveExternalCLIBinaryPath = %q, want %q", gotPath, cursorBin)
	}

	models, err := svc.ExternalEngineModels(context.Background(), agentproto.EngineCursor, true)
	if err != nil {
		svc.Close()
		t.Fatalf("ExternalEngineModels: %v", err)
	}
	if len(models) != 2 || models[0].Model != "auto" || !models[0].IsDefault || models[1].Model != "composer-2.5" {
		svc.Close()
		t.Fatalf("unexpected models: %+v", models)
	}
	svc.Close()

	// Restart a fresh Service on the same StateDir: non-refresh query must hit disk cache with 0 CLI probes!
	svc2, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()

	cachedModels, err := svc2.ExternalEngineModels(context.Background(), agentproto.EngineCursor, false)
	if err != nil {
		t.Fatalf("ExternalEngineModels after restart: %v", err)
	}
	if len(cachedModels) != 2 || cachedModels[1].Model != "composer-2.5" {
		t.Fatalf("expected disk-cached models after restart, got %+v", cachedModels)
	}
	rawCount, err := os.ReadFile(probeCountFile)
	if err != nil {
		t.Fatalf("read probe count: %v", err)
	}
	if string(rawCount) != "x\n" {
		t.Fatalf("expected exactly 1 probe across service restart, got %q", string(rawCount))
	}
}

func TestDetectExternalCLIAuthStatus(t *testing.T) {
	home := t.TempDir()
	emptyEnv := []string{"HOME=" + home}

	// Unauthenticated baseline when HOME is empty and no API key env is set.
	if got := detectExternalCLIAuthStatus(agentproto.EngineGrok, emptyEnv); got != agentproto.ExternalCLIAuthUnauthenticated {
		t.Fatalf("grok empty auth = %q, want %q", got, agentproto.ExternalCLIAuthUnauthenticated)
	}
	if got := detectExternalCLIAuthStatus(agentproto.EngineOpenCode, emptyEnv); got != agentproto.ExternalCLIAuthUnauthenticated {
		t.Fatalf("opencode empty auth = %q, want %q", got, agentproto.ExternalCLIAuthUnauthenticated)
	}
	if got := detectExternalCLIAuthStatus(agentproto.EnginePi, emptyEnv); got != agentproto.ExternalCLIAuthUnauthenticated {
		t.Fatalf("pi empty auth = %q, want %q", got, agentproto.ExternalCLIAuthUnauthenticated)
	}
	if got := detectExternalCLIAuthStatus(agentproto.EngineKimi, emptyEnv); got != agentproto.ExternalCLIAuthUnauthenticated {
		t.Fatalf("kimi empty auth = %q, want %q", got, agentproto.ExternalCLIAuthUnauthenticated)
	}
	// Cursor on macOS may store tokens in Keychain, so empty files must remain "" (unknown), not unauthenticated.
	wantCursorEmpty := agentproto.ExternalCLIAuthUnauthenticated
	if runtime.GOOS == "darwin" {
		wantCursorEmpty = ""
	}
	if got := detectExternalCLIAuthStatus(agentproto.EngineCursor, emptyEnv); got != wantCursorEmpty {
		t.Fatalf("cursor empty auth = %q, want %q", got, wantCursorEmpty)
	}

	// Env API keys mark drivers authenticated without touching disk.
	if got := detectExternalCLIAuthStatus(agentproto.EngineGrok, append(emptyEnv, "XAI_API_KEY=xai-test")); got != agentproto.ExternalCLIAuthAuthenticated {
		t.Fatalf("grok env auth = %q, want authenticated", got)
	}
	if got := detectExternalCLIAuthStatus(agentproto.EngineCursor, append(emptyEnv, "CURSOR_API_KEY=cur-test")); got != agentproto.ExternalCLIAuthAuthenticated {
		t.Fatalf("cursor env auth = %q, want authenticated", got)
	}
	if got := detectExternalCLIAuthStatus(agentproto.EnginePi, append(emptyEnv, "ANTHROPIC_API_KEY=sk-ant-test")); got != agentproto.ExternalCLIAuthAuthenticated {
		t.Fatalf("pi env auth = %q, want authenticated", got)
	}

	// Local credential files mark drivers authenticated passively.
	mustWrite := func(rel, content string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(".grok/auth.json", `{"oidc":{"refresh_token":"rt-123"}}`)
	mustWrite(".local/share/opencode/auth.json", `{"openai":{"type":"api","key":"sk-123"}}`)
	mustWrite(".pi/agent/auth.json", `{"anthropic":{"type":"oauth","refresh":"r-123"}}`)
	mustWrite(".kimi/config.toml", "[providers.moonshot]\napi_key = \"sk-kimi-123\"\n")

	for _, drv := range []string{agentproto.EngineGrok, agentproto.EngineOpenCode, agentproto.EnginePi, agentproto.EngineKimi} {
		if got := detectExternalCLIAuthStatus(drv, emptyEnv); got != agentproto.ExternalCLIAuthAuthenticated {
			t.Fatalf("%s file auth = %q, want authenticated", drv, got)
		}
	}
}
