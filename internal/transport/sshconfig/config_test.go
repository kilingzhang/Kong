package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTermGuardBlockForOS(t *testing.T) {
	unixBlock := termGuardBlockForOS("darwin")
	if !strings.Contains(unixBlock, `exec "test \"$TERM\" = xterm-ghostty"`) {
		t.Fatalf("unexpected unix TERM guard block:\n%s", unixBlock)
	}
	winBlock := termGuardBlockForOS("windows")
	if !strings.Contains(winBlock, `cmd /c if \"%TERM%\"==\"xterm-ghostty\"`) {
		t.Fatalf("unexpected windows TERM guard block:\n%s", winBlock)
	}
}

func TestSetTermFallbackGuardIdempotent(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), ".ssh", "config")
	initial := "Host prod\n    HostName 10.0.0.2\n"
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := SetTermFallbackGuard(cfg, true); err != nil {
		t.Fatalf("enable guard: %v", err)
	}
	if err := SetTermFallbackGuard(cfg, true); err != nil {
		t.Fatalf("re-enable guard: %v", err)
	}
	data, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Count(text, termGuardBegin) != 1 || !strings.Contains(text, "Host prod") {
		t.Fatalf("unexpected config after enable:\n%s", text)
	}

	if err := SetTermFallbackGuard(cfg, false); err != nil {
		t.Fatalf("disable guard: %v", err)
	}
	data, err = os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	text = string(data)
	if strings.Contains(text, termGuardBegin) || !strings.Contains(text, "Host prod") {
		t.Fatalf("unexpected config after disable:\n%s", text)
	}
}
