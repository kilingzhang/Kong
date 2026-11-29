package main

import (
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"testing"
)

// Setup banners block sending, so they belong next to the input rather than at
// the top of a long transcript that scrolls out of view while the user is at
// the bottom of the conversation.
func TestAgentSessionSetupBannersSitAboveComposer(t *testing.T) {
	_, a, tt, _, _, _ := newM2AppHarness(t, nil)
	tx := a.msg()
	const nearComposerY = float32(380)
	requireNearComposer := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("expected %q to render, texts=%v", label, tt.Texts())
		}
		if r.Y < nearComposerY {
			t.Fatalf("expected %q above the composer, got y=%.1f", label, r.Y)
		}
	}
	savePNG := func(name string) {
		t.Helper()
		dir := os.Getenv("KONG_RENDER_DIR")
		if dir == "" {
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		tt.Frame()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: ""}
	tt.Frame()
	requireNearComposer(tx.CodexStatusMissingBinary())
	savePNG("banner-01-missing-binary")

	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{RequiresOpenaiAuth: true, SignedIn: false},
	}
	tt.Frame()
	requireNearComposer(tx.CodexStatusAuthRequired())

	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
	}
	a.chatCtrl().State.ProviderStat.DaemonErr = "IPC socket disconnected"
	tt.Frame()
	requireNearComposer("IPC socket disconnected")
	savePNG("banner-02-daemon-error")
}
