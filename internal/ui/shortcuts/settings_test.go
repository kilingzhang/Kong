package shortcuts

import (
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The settings page records keys for an action, which run it from then on.
func TestRecordingAShortcut(t *testing.T) {
	fh := &fakeHost{}
	fh.prefs.Shortcuts = prefs.DefaultShortcutPreferences()
	ctl := New(fh)
	tt := ui.NewTester(func() {
		p := kit.Colors(kit.IsDark())
		ctl.Register()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20)).Children(func() { ctl.RenderSettings(p, p.Pane) })
	}, 900, 580)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	key := func() string { return Key(fh.prefs.Shortcuts, "client.sidebar.toggle") }

	click("Filter Shortcuts")
	tt.Type("Toggle Sidebar")
	tt.Frame()
	click("Change the shortcut for Toggle Sidebar")
	if ctl.Recording != "client.sidebar.toggle" {
		t.Fatalf("recording %q", ctl.Recording)
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyK)
	tt.Frame()
	if key() != "cmd+shift+k" || ctl.Recording != "" || fh.sidebarToggled != 0 {
		t.Fatalf("recorded %q, recording %q, ran %d times", key(), ctl.Recording, fh.sidebarToggled)
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyK)
	if fh.sidebarToggled != 1 {
		t.Fatalf("the recorded keys ran it %d times", fh.sidebarToggled)
	}

	click("Change the shortcut for Toggle Sidebar")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if key() != "cmd+shift+k" || ctl.Recording != "" {
		t.Fatalf("Escape left %q, recording %q", key(), ctl.Recording)
	}
	click("Change the shortcut for Toggle Sidebar")
	click("Remove shortcut from Toggle Sidebar")
	if key() != "" {
		t.Fatalf("removed, it is %q", key())
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyK)
	if fh.sidebarToggled != 1 {
		t.Fatal("removed keys still run it")
	}

	// Keys another action takes first are said to be in conflict.
	fh.prefs.Shortcuts.Set("client.sidebar.toggle", "cmd+shift+k")
	fh.prefs.Shortcuts.Set("client.settings", "cmd+shift+k")
	live.Changed()
	tt.Frame()
	if want := fh.Tx().ShortcutsConflict(ActionTitle("en", mustAction(t, "client.settings"))); !tt.HasText(want) {
		t.Errorf("no %q in %q", want, tt.Texts())
	}

	// Leaving the page while it records gives the keys back.
	click("Change the shortcut for Toggle Sidebar")
	click("Filter Shortcuts")
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("settings")
	tt.Frame()
	if ctl.Recording != "" {
		t.Error("looking for another shortcut goes on recording")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("reads nothing follows: %v", u)
	}
}

func mustAction(t *testing.T, id string) Action {
	t.Helper()
	a, ok := ActionByID(id)
	if !ok {
		t.Fatalf("no action %s", id)
	}
	return a
}
