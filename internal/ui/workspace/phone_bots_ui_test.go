package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type phoneBotsTestHost struct {
	*fakeWorkspaceHost
	tx      locales.Messages
	cards   []kit.MobileBotCardItem
	loaded  bool
	created int
}

func (h *phoneBotsTestHost) Tx(*ui.Context) locales.Messages { return h.tx }
func (h *phoneBotsTestHost) AnySessionRunning() bool         { return false }
func (h *phoneBotsTestHost) Material() int                   { return 1 }
func (h *phoneBotsTestHost) MobileBotCards() ([]kit.MobileBotCardItem, bool) {
	return h.cards, h.loaded
}
func (h *phoneBotsTestHost) MobileCreateBot() { h.created++ }

func renderPhoneBotsTester(t *testing.T, host *phoneBotsTestHost) *ui.Tester {
	t.Helper()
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
			ctrl.RenderPhoneBotsTab(c, c.Theme(), p, kit.Metrics(true), 44)
		})
	}, 402, 874, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	return tt
}

// TestPhoneBotsEmptyWaitsForAHost keeps Create hidden until a host has
// answered, so the phone never offers a bot with nowhere to run it.
func TestPhoneBotsEmptyWaitsForAHost(t *testing.T) {
	tx := locales.In("en")
	host := &phoneBotsTestHost{fakeWorkspaceHost: newFakeWorkspaceHost(), tx: tx}
	tt := renderPhoneBotsTester(t, host)
	if !tt.HasText(tx.BotsPhoneEmptyTitle()) {
		t.Fatalf("expected the empty title while loading; texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsCreate()); ok {
		t.Fatal("Create a bot must wait until a host has answered")
	}

	host.loaded = true
	tt.Frame()
	btn, ok := tt.AccessByRole(ui.RoleButton, tx.BotsCreate())
	if !ok {
		t.Fatalf("expected Create a bot once a host answered; texts=%v", tt.Texts())
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	tt.Frame()
	if host.created != 1 {
		t.Fatalf("expected Create a bot to open create, got %d calls", host.created)
	}
}
