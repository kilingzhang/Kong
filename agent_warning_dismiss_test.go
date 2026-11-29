package main

import (
	"context"
	"image/png"
	"kong/internal/agentproto"
	settingsui "kong/internal/ui/settings"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestAgentWarningDismissClearsServiceState(t *testing.T) {
	h, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	const warning = "Combined user instructions use 35287 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."
	if live, ok := a.chatCtrl().AgentFindSession(sess.ID); ok {
		sess = live
	}
	if sess.ActiveNativeThreadID() == "" {
		t.Fatal("harness session has no thread id")
	}

	h.tr.emitNotify(context.Background(), "warning", map[string]any{
		"threadId": sess.ActiveNativeThreadID(),
		"message":  warning,
	})
	h.waitForEvent(t, a, tt, "warning")
	tt.Frame()

	dismiss, ok := tt.Find(a.msg().AgentDismissNotice())
	if !ok {
		t.Fatalf("expected the warning dismiss button to render, texts=%v", tt.Texts())
	}
	tt.ClickAt(dismiss.X+dismiss.W/2, dismiss.Y+dismiss.H/2)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	if len(sv.Warnings) != 0 {
		t.Fatalf("dismiss should clear the rendered warning, got %v", sv.Warnings)
	}
	hyd, err := h.svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Warnings) != 0 {
		t.Fatalf("dismiss should clear the service warning list, got %v", hyd.Warnings)
	}

	const refreshed = "Combined user instructions use 35320 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."
	h.tr.emitNotify(context.Background(), "warning", map[string]any{
		"threadId": sess.ActiveNativeThreadID(),
		"message":  refreshed,
	})
	tt.Frame()
	if len(sv.Warnings) != 0 {
		t.Fatalf("dismissed warning class should not reappear after the byte count changes, got %v", sv.Warnings)
	}
}

func TestAgentWarningDismissedEventClearsOtherSessionView(t *testing.T) {
	_, a, _, _, _, _ := newM2AppHarness(t, nil)
	const warning = "Combined user instructions use 35287 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."
	const otherSession = "sess-other-window"
	sv := a.chatCtrl().State.EnsureSessionView(otherSession)
	sv.Warnings = []string{warning}

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:       "warning_dismissed",
		SessionID:  otherSession,
		WarningKey: agentproto.SessionWarningKey(warning),
	})
	if len(sv.Warnings) != 0 {
		t.Fatalf("warning_dismissed should clear the same warning class in another session view, got %v", sv.Warnings)
	}
}

func TestHideSessionWarningsFiltersAllWarningsInDisplayLayer(t *testing.T) {
	_, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	const (
		modelMismatch   = "This session was recorded with model `gpt-6.2-astra` but is resuming with `auto/deepseek-v4.1-flash`. Consider switching back to `gpt-6.2-astra` as it may affect Codex performance."
		serviceTier     = "Configured service tier `priority` is not advertised as supported for model `auto/deepseek-v4.1-flash` and will be omitted from requests."
		unstableFeature = "Under-development features enabled: chronicle. Under-development features are incomplete and may behave unpredictably."
		quotaWarning    = "Approaching quota"
		turnErr         = "Turn failed with authentication error"
	)
	sv.Warnings = []string{modelMismatch, serviceTier, unstableFeature, quotaWarning}
	sv.TurnError = turnErr
	tt.Frame()
	for _, want := range []string{modelMismatch, serviceTier, unstableFeature, quotaWarning, turnErr} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q before enabling UI warning filter", want)
		}
	}

	a.prefs.Interface.HideModelServiceTierWarnings = true
	a.preferencesChanged()
	tt.Frame()
	for _, hidden := range []string{modelMismatch, serviceTier, unstableFeature, quotaWarning} {
		if tt.HasText(hidden) {
			t.Fatalf("warning %q remained visible after enabling UI warning filter", hidden)
		}
	}
	if !tt.HasText(turnErr) {
		t.Fatal("error banner must remain visible when filtering warnings")
	}
	if len(sv.Warnings) != 4 {
		t.Fatalf("display filtering should not discard warning state, got %v", sv.Warnings)
	}

	a.prefs.Interface.HideModelServiceTierWarnings = false
	a.preferencesChanged()
	tt.Frame()
	for _, want := range []string{modelMismatch, serviceTier, unstableFeature, quotaWarning} {
		if !tt.HasText(want) {
			t.Fatalf("expected warning %q to reappear when disabling UI warning filter", want)
		}
	}
}

func TestInterfaceHideModelServiceTierWarningsSetting(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)
	gw := newFakeGateway("host:warn-dismiss")
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setTestGateway(gw)
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	a.settings.NavigateSubpage("sessions_advanced")

	tt := testpreview.NewTester(t, a.settingsView, 900, 1100)
	tt.SetDark(false)
	tt.Frame()
	var sw ui.AccessInfo
	found := false
	for range 8 {
		info, ok := tt.AccessByRole(ui.RoleSwitch, a.msg().InterfaceHideModelServiceTierWarnings())
		if ok && info.Bounds.Y >= 40 && info.Bounds.Y+info.Bounds.H <= 1090 {
			sw, found = info, true
			break
		}
		tt.Scroll(500, 700, 0, 600)
		tt.Frame()
	}
	if !found {
		t.Fatalf("missing %q switch, texts=%v", a.msg().InterfaceHideModelServiceTierWarnings(), tt.Texts())
	}
	if sw.Checked {
		t.Fatal("model and service tier warning switch should default off")
	}

	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	if !a.prefs.Interface.HideModelServiceTierWarnings {
		t.Fatal("switch did not enable warning suppression")
	}
	if gw.bootstrap.MeshProfile == nil || !gw.bootstrap.MeshProfile.Interface.HideModelServiceTierWarnings {
		t.Fatal("warning suppression was not persisted to MeshProfile")
	}
	if _, err := os.Stat(prefsPath); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "settings-interface-hide-model-service-tier-warnings.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
