package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestLoopGuardSettingsCard(t *testing.T) {
	t.Parallel()

	host := newFakeHost()
	host.prefs.Interface.Language = "en"
	s := New(host)
	s.Navigate(CategoryIndex("sessions"))

	tt := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
	}, 920, 640, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()

	tx := locales.In("en")
	for _, want := range []string{
		tx.SessionsLoopGuardHeading(),
		tx.SessionsLoopGuardMode(),
		tx.SessionsLoopGuardModeObserve(),
		tx.SessionsLoopGuardModeBlock(),
		tx.SessionsLoopGuardCount(),
		tx.SessionsLoopGuardCountUnit(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing loop guard text %q in texts=%v", want, tt.Texts())
		}
	}

	if host.prefs.Agent.LoopGuardMode != kongproto.LoopGuardModeBlock {
		t.Fatalf("default loop guard mode = %q, want block", host.prefs.Agent.LoopGuardMode)
	}
	observe, ok := tt.AccessByRole(ui.RoleRadio, tx.SessionsLoopGuardModeObserve())
	if !ok {
		t.Fatalf("missing Observe radio control: %v", tt.Texts())
	}
	tt.ClickAt(observe.Bounds.X+observe.Bounds.W/2, observe.Bounds.Y+observe.Bounds.H/2)
	tt.Frame()
	if host.prefs.Agent.LoopGuardMode != kongproto.LoopGuardModeObserve {
		t.Fatalf("loop guard mode after click = %q, want observe", host.prefs.Agent.LoopGuardMode)
	}
}
