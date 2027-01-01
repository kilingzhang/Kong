package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func TestInWindowSettingsResizePreservesPageAndDraft(t *testing.T) {
	host := newFakeHost()
	host.motion = int(kit.MotionOff)
	host.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SinglePane: true, PhoneLayout: true}
	settings := New(host)
	settings.OpenInWindow()
	if !settings.Nav.ShowCategories {
		t.Fatal("first phone opening must show categories")
	}
	settings.Navigate(CategoryIndex("appearance"))
	settings.NavigateSubpage("appearance_advanced")
	settings.Nav.ShowCategories = false
	settings.ThemeEditor.Draft.Name = "unsaved theme"
	view := func() {
		c := ui.Current()
		settings.RenderInWindow(kit.Colors(c.Theme().Dark))
	}
	tester := ui.NewTester(view, 390, 844)
	for _, width := range []int{390, 1000, 390} {
		host.viewport = kit.ViewportProfile{
			WindowW: float32(width), WindowH: 844, UsableW: float32(width), UsableH: 844,
			SinglePane: width < kit.PhoneWorkspaceWidth, PhoneLayout: width < kit.PhoneWorkspaceWidth,
		}
		tester.Resize(float32(width), 844)
		tester.Frame()
		settings.OpenInWindow()
		if !settings.Window.InWindowOpen || settings.Nav.ShowCategories || settings.Nav.Subpage != "appearance_advanced" || settings.Nav.Selected != CategoryIndex("appearance") {
			t.Fatalf("resize to %d changed settings navigation: %+v", width, settings.Nav)
		}
		if settings.ThemeEditor.Draft.Name != "unsaved theme" {
			t.Fatal("resize lost unsaved draft")
		}
		if !tester.HasText(settings.pageTitle(host.Tx(), settings.currentPage())) {
			t.Fatalf("resize to %d hid current page", width)
		}
	}
}

func TestInWindowSettingsTitlebarClearance(t *testing.T) {
	for _, desktop := range []bool{true, false} {
		name := map[bool]string{true: "desktop", false: "mobile"}[desktop]
		t.Run(name, func(t *testing.T) {
			host := newFakeHost()
			host.desktop = desktop
			host.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 824, SafeTop: 20, SinglePane: true, PhoneLayout: true}
			settings := New(host)
			settings.OpenInWindow()
			tester := ui.NewTester(func() {
				c := ui.Current()
				settings.RenderInWindow(kit.Colors(c.Theme().Dark))
			}, 390, 844)
			tester.SetTitleBar(ui.TitleBar{Height: 44, Left: 80, Right: 120})
			tester.Frame()
			done, ok := tester.Find(host.Tx().SettingsDone())
			minimumY := float32(20)
			if desktop {
				minimumY = 44
			}
			if !ok || done.Y < minimumY || done.Y >= minimumY+54 {
				t.Fatalf("settings action overlaps titlebar or ignores safe area: %+v", done)
			}
			if directory := os.Getenv("KONG_RENDER_DIR"); directory != "" {
				if err := os.MkdirAll(directory, 0o755); err != nil {
					t.Fatal(err)
				}
				file, err := os.Create(filepath.Join(directory, "settings-titlebar-"+name+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				if err := png.Encode(file, tester.Image()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// TestLinkedScheduledTaskOpensWhenItsListArrives checks a link to a scheduled
// task before Kong has the list of its computer, and that leaving the page
// gives it up.
func TestLinkedScheduledTaskOpensWhenItsListArrives(t *testing.T) {
	list := ScheduledTasksServerSnapshot{Loaded: true, TimeZone: "UTC", Tasks: []agentproto.ScheduledTask{{ID: "nightly", Title: "Nightly"}}}
	open := func() (*fakeHost, *Controller, *ui.Tester) {
		host := newFakeHost()
		host.schedTasks = map[string]ScheduledTasksServerSnapshot{"studio": {Loading: true}}
		s := New(host)
		s.PickScheduledTasksComputer("studio")
		s.EnterScheduledTasksPage()
		s.EditScheduledTask("studio", "nightly")
		tt := ui.NewTester(func() {
			c := ui.Current()
			s.RenderScheduledTasksPage(kit.Colors(c.Theme().Dark), ScheduledTasksPageArgs{HeaderH: live.Just(float32(44))})
		}, 1000, 800)
		tt.Frame()
		if s.SchedTasks.EditorUI.EditorOpen {
			t.Fatal("the editor opened without the task")
		}
		return host, s, tt
	}

	host, s, tt := open()
	host.schedTasks["studio"] = list
	tt.Frame()
	if ed := s.SchedTasks.EditorUI; !ed.EditorOpen || ed.Draft.EditingID != "nightly" {
		t.Fatalf("the task did not open: open=%v editing=%q", ed.EditorOpen, ed.Draft.EditingID)
	}

	host, s, tt = open()
	s.EnterScheduledTasksPage()
	host.schedTasks["studio"] = list
	tt.Frame()
	if s.SchedTasks.EditorUI.EditorOpen {
		t.Fatal("a task given up opened later")
	}
}

// TestPhonesOwnComputerHasAPath checks that Back from the settings of the
// computer a phone goes through leads to that computer's page, as it does for
// the others.
func TestPhonesOwnComputerHasAPath(t *testing.T) {
	host := newFakeHost()
	host.desktop = false
	host.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SinglePane: true, PhoneLayout: true}
	s := New(host)
	for _, device := range []string{kit.LocalServerID, "studio"} {
		s.OpenDeviceSettingsForHost(device, "agents")
		if s.EffectiveSettingsTarget() != device || s.Nav.ShowCategories {
			t.Fatalf("%s: agents of %q, %+v", device, s.EffectiveSettingsTarget(), s.Nav)
		}
		s.navigateUp()
		if s.Nav.Subpage != devicePagePrefix+device || s.Nav.ShowCategories {
			t.Fatalf("%s: back went to %+v", device, s.Nav)
		}
	}
}
