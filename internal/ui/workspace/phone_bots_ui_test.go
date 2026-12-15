package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type phoneBotsTestHost struct {
	*fakeWorkspaceHost
	tx  locales.Messages
	met int
	// sides are the turns between Bots and Sessions, waiting marks a Bot that
	// has something for the user.
	sides   []bool
	waiting bool
}

func (h *phoneBotsTestHost) Tx(*ui.Context) locales.Messages { return h.tx }
func (h *phoneBotsTestHost) AnySessionRunning() bool         { return false }
func (h *phoneBotsTestHost) Material() int                   { return 1 }
func (h *phoneBotsTestHost) MobileMeetBot()                  { h.met++ }
func (h *phoneBotsTestHost) ShowSide(bots bool)              { h.sides = append(h.sides, bots) }
func (h *phoneBotsTestHost) BotsWaiting() bool               { return h.waiting }
func (h *phoneBotsTestHost) MobileRenderBots(c *ui.Context, _ kit.Palette) {
	ui.Text(c, "bot list stand-in")
}

// TestPhoneBotsTabFrame covers what the tab adds around the bot list: its
// title and New Bot above it.
func TestPhoneBotsTabFrame(t *testing.T) {
	tx := locales.In("en")
	host := &phoneBotsTestHost{fakeWorkspaceHost: newFakeWorkspaceHost(), tx: tx}
	host.viewport = kit.ViewportProfile{
		WindowW: 402, WindowH: 874, SafeTop: 59, SafeBottom: 34,
		UsableW: 402, UsableH: 781, PhoneLayout: true,
	}
	ctrl := New(host)
	nonDesktop := false
	ctrl.NavB.PlatformDesktopOverride = &nonDesktop
	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.SetWorkspacePresentation(c, true, false, false)
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Fill().Background(kit.PhonePageCanvas(c.Theme().Dark, p)).Children(func() {
			ctrl.RenderPhoneBotsTab(c, c.Theme(), p, 44)
		})
	}, 402, 874, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	list, ok := tt.Find("bot list stand-in")
	add, ok2 := tt.AccessByRole(ui.RoleButton, tx.BotsNewBot())
	if !ok || !ok2 || list.Y < add.Bounds.Y+add.Bounds.H || add.Bounds.Y < 59 {
		t.Fatalf("the list starts under the top bar: list=%+v new bot=%+v texts=%v", list, add.Bounds, tt.Texts())
	}
	tt.ClickAt(add.Bounds.X+add.Bounds.W/2, add.Bounds.Y+add.Bounds.H/2)
	tt.Frame()
	if host.met != 1 {
		t.Fatalf("New Bot should start a meeting, got %d calls", host.met)
	}
}

// TestSideSwitch turns the Mac's sidebar between Bots and Sessions, and marks
// Bots from the other side when one has something for the user.
func TestSideSwitch(t *testing.T) {
	tx := locales.In("en")
	host := &phoneBotsTestHost{fakeWorkspaceHost: newFakeWorkspaceHost(), tx: tx}
	ctrl := New(host)
	tt := ui.NewTester(func(c *ui.Context) {
		ctrl.renderSideSwitch(c, kit.Colors(c.Theme().Dark))
	}, 280, 60)
	tt.Frame()
	press := func(name string) {
		t.Helper()
		box, ok := tt.Find(name)
		if !ok {
			t.Fatalf("%q is missing, texts=%v", name, tt.Texts())
		}
		tt.ClickAt(box.X+box.W/2, box.Y+box.H/2)
		tt.Frame()
	}
	_, before := tt.Access(tx.BotsSideNew())
	host.waiting = true
	tt.Frame()
	if _, marked := tt.Access(tx.BotsSideNew()); before || !marked {
		t.Errorf("mark before = %v, while a Bot waits = %v", before, marked)
	}
	press(tx.BotsSideSessions())
	if len(host.sides) != 0 {
		t.Fatalf("sides = %v", host.sides)
	}
	press(tx.BotsTitle())
	if len(host.sides) != 1 || !host.sides[0] {
		t.Fatalf("sides = %v", host.sides)
	}
}
