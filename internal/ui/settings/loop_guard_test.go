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

	if host.prefs.Agent.LoopGuardRepeatCount != kongproto.DefaultLoopGuardRepeatCount {
		t.Fatalf("default loop guard repeat count = %d, want %d", host.prefs.Agent.LoopGuardRepeatCount, kongproto.DefaultLoopGuardRepeatCount)
	}

	inc, ok := tt.AccessByRole(ui.RoleButton, "Increase")
	if !ok {
		t.Fatalf("missing Increase button: %v", tt.Texts())
	}
	tt.ClickAt(inc.Bounds.X+inc.Bounds.W/2, inc.Bounds.Y+inc.Bounds.H/2)
	tt.Frame()
	if host.prefs.Agent.LoopGuardRepeatCount != 5 {
		t.Fatalf("loop guard repeat count after Increase = %d, want 5", host.prefs.Agent.LoopGuardRepeatCount)
	}

	dec, ok := tt.AccessByRole(ui.RoleButton, "Decrease")
	if !ok {
		t.Fatalf("missing Decrease button: %v", tt.Texts())
	}
	tt.ClickAt(dec.Bounds.X+dec.Bounds.W/2, dec.Bounds.Y+dec.Bounds.H/2)
	tt.Frame()
	if host.prefs.Agent.LoopGuardRepeatCount != 4 {
		t.Fatalf("loop guard repeat count after Decrease = %d, want 4", host.prefs.Agent.LoopGuardRepeatCount)
	}

	field, ok := tt.AccessByRole(ui.RoleTextField, "")
	if !ok {
		t.Fatalf("missing repeat count text field %q", tx.SessionsLoopGuardCount())
	}
	tt.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("10")
	tt.Frame()
	if host.prefs.Agent.LoopGuardRepeatCount != 10 {
		t.Fatalf("loop guard repeat count after typing 10 = %d, want 10", host.prefs.Agent.LoopGuardRepeatCount)
	}

	host.prefs.Agent.LoopGuardRepeatCount = 7
	tt.Frame()
	synced, ok := tt.AccessByRole(ui.RoleTextField, "")
	if !ok {
		t.Fatalf("missing repeat count text field after external update")
	}
	if synced.Value != "7" {
		t.Fatalf("loop guard repeat count displayed = %q, want %q", synced.Value, "7")
	}
}
