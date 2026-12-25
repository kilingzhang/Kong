package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestRuntimeRestartFeedback(t *testing.T) {
	t.Parallel()
	tx := newFakeHost().Msg()

	if got := runtimeRestartFeedback(tx, false, true, false); got != "" {
		t.Fatalf("deferred without force should open a dialog, not show text: %q", got)
	}
	if got := runtimeRestartFeedback(tx, true, false, false); got != tx.AgentRuntimeRestartDone() {
		t.Fatalf("restarted feedback = %q, want %q", got, tx.AgentRuntimeRestartDone())
	}
	if got := runtimeRestartFeedback(tx, true, false, true); got != tx.AgentRuntimeRestartDone() {
		t.Fatalf("forced restart feedback = %q, want %q", got, tx.AgentRuntimeRestartDone())
	}
	for _, restarted := range []bool{false, true} {
		if got := runtimeRestartFeedback(tx, restarted, true, true); got != tx.AgentRuntimeRestartKept() {
			t.Fatalf("kept process feedback (restarted %v) = %q, want %q", restarted, got, tx.AgentRuntimeRestartKept())
		}
	}
	if got := runtimeRestartFeedback(tx, false, false, false); got != tx.AgentRuntimeRestartNothing() {
		t.Fatalf("nothing-to-restart feedback = %q, want %q", got, tx.AgentRuntimeRestartNothing())
	}
}

func newAgentSubpageTester(t *testing.T, subpage string) (*ui.Tester, *Controller, *fakeHost) {
	t.Helper()
	host := newFakeHost()
	host.agyLoaded = true
	s := New(host)
	s.Navigate(CategoryIndex("agents"))
	s.NavigateSubpage(subpage)
	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
	}, 920, 900, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	return tt, s, host
}

func TestEveryAgentAdvancedOptionsOfferRestartNow(t *testing.T) {
	t.Parallel()
	for _, subpage := range []string{"agent_codex", "agent_claude", "agent_antigravity"} {
		subpage := subpage
		t.Run(subpage, func(t *testing.T) {
			t.Parallel()
			tt, _, host := newAgentSubpageTester(t, subpage)
			tx := host.Msg()
			btn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentRuntimeRestartAction())
			if !ok || btn.Bounds.W <= 0 || btn.Bounds.H <= 0 {
				t.Fatalf("missing restart button: %v", tt.Texts())
			}
			if !tt.HasText(tx.AgentRuntimeRestartTitle()) || !tt.HasText(tx.AgentRuntimeRestartDesc()) {
				t.Fatalf("missing restart row copy: %v", tt.Texts())
			}
		})
	}
}
