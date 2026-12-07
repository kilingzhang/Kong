package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestAntigravityAutoCompactDraftConversion(t *testing.T) {
	t.Parallel()
	saved := agentproto.AntigravityAuthConfig{Method: agentproto.AntigravityAuthOAuthPersonal}

	next, bad := antigravityAutoCompactConfigFromDraft(saved, " 200000 ")
	if bad != "" || next.AutoCompactWindow != 200000 {
		t.Fatalf("valid draft = %+v bad=%q", next, bad)
	}
	if next.Method != saved.Method {
		t.Fatalf("draft conversion must preserve the saved auth method: %+v", next)
	}

	next, bad = antigravityAutoCompactConfigFromDraft(saved, "abc")
	if bad != "abc" || next.AutoCompactWindow != 0 {
		t.Fatalf("non-numeric draft = %+v bad=%q", next, bad)
	}
	next, bad = antigravityAutoCompactConfigFromDraft(saved, "-5")
	if bad != "-5" {
		t.Fatalf("negative draft must be rejected, bad=%q", bad)
	}

	cleared, bad := antigravityAutoCompactConfigFromDraft(
		agentproto.AntigravityAuthConfig{AutoCompactWindow: 300000}, "")
	if bad != "" || cleared.AutoCompactWindow != 0 {
		t.Fatalf("blank draft must reset to default: %+v bad=%q", cleared, bad)
	}
	if got := antigravityAutoCompactInputFromSaved(0); got != "" {
		t.Fatalf("zero saved window should render empty, got %q", got)
	}
	if got := antigravityAutoCompactInputFromSaved(200000); got != "200000" {
		t.Fatalf("saved window should render as decimal, got %q", got)
	}
}

func newAntigravityAdvancedTester(t *testing.T, status agentproto.AntigravityStatus) (*ui.Tester, *Controller, *fakeHost) {
	t.Helper()
	host := newFakeHost()
	host.agyStatus = status
	host.agyLoaded = true
	s := New(host)
	s.Navigate(CategoryIndex("agents"))
	s.NavigateSubpage("agent_antigravity")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
	}, 920, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	return tt, s, host
}

func TestAntigravityAdvancedSectionShowsAppliedWindow(t *testing.T) {
	t.Parallel()
	status := agentproto.AntigravityStatus{}
	status.AuthConfig.AutoCompactWindow = 200000
	tt, _, host := newAntigravityAdvancedTester(t, status)
	tx := host.Msg()

	if !tt.HasText(tx.AgyAccountAutoCompactTitle()) || !tt.HasText(tx.AgyAccountAutoCompactDesc()) {
		t.Fatalf("missing auto-compact row: %v", tt.Texts())
	}
	if !tt.HasText(tx.AgyAccountAutoCompactAppliedFmt("200000")) {
		t.Fatalf("missing applied status: %v", tt.Texts())
	}
	if tt.HasText(tx.AgyAccountAutoCompactPending()) {
		t.Fatalf("pending status must not show when the window is applied: %v", tt.Texts())
	}
}

func TestAntigravityAdvancedSectionShowsPendingWindow(t *testing.T) {
	t.Parallel()
	status := agentproto.AntigravityStatus{}
	status.AuthConfig.AutoCompactWindow = 200000
	status.AutoCompactPending = true
	tt, _, host := newAntigravityAdvancedTester(t, status)
	tx := host.Msg()

	if !tt.HasText(tx.AgyAccountAutoCompactPending()) {
		t.Fatalf("missing pending status: %v", tt.Texts())
	}
	if tt.HasText(tx.AgyAccountAutoCompactAppliedFmt("200000")) {
		t.Fatalf("applied status must not show while pending: %v", tt.Texts())
	}
}

func TestAntigravityAdvancedSectionRejectsInvalidWindow(t *testing.T) {
	t.Parallel()
	tt, s, host := newAntigravityAdvancedTester(t, agentproto.AntigravityStatus{})
	tx := host.Msg()

	field, ok := tt.AccessByRole(ui.RoleTextField, tx.AgyAccountAutoCompactTitle())
	if !ok || field.Bounds.W <= 0 {
		t.Fatalf("missing auto-compact field: %v", tt.Texts())
	}
	tt.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("auto-compact field did not take focus")
	}
	tt.Type("abc")
	tt.Frame()
	saveBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgyAccountSaveAction())
	if !ok {
		t.Fatalf("missing save button: %v", tt.Texts())
	}
	tt.ClickAt(saveBtn.Bounds.X+saveBtn.Bounds.W/2, saveBtn.Bounds.Y+saveBtn.Bounds.H/2)
	tt.Frame()

	form := s.agyFormForServer(s.SettingsPreviewServerID())
	if form.FeedbackErr == "" {
		t.Fatalf("invalid window must be rejected: %v", tt.Texts())
	}
	if len(host.toasts) == 0 {
		t.Fatalf("invalid window must queue a toast: %v", host.toasts)
	}
}
