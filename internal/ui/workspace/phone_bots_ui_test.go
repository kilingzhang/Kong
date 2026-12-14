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
	opened  []string
}

func (h *phoneBotsTestHost) Tx(*ui.Context) locales.Messages { return h.tx }
func (h *phoneBotsTestHost) AnySessionRunning() bool         { return false }
func (h *phoneBotsTestHost) Material() int                   { return 1 }
func (h *phoneBotsTestHost) MobileBotCards() ([]kit.MobileBotCardItem, bool) {
	return h.cards, h.loaded
}
func (h *phoneBotsTestHost) MobileCreateBot()                    { h.created++ }
func (h *phoneBotsTestHost) MobileOpenSessionInThread(id string) { h.opened = append(h.opened, id) }
func (h *phoneBotsTestHost) MobileRenderAssistantIntro(c *ui.Context, p kit.Palette) {
	ui.Text(c, "intro stand-in")
}
func (h *phoneBotsTestHost) MobileRenderBotActivity(c *ui.Context, p kit.Palette, chatSessionID string) {
	ui.Text(c, "activity stand-in "+chatSessionID)
}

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

func tapAccess(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	btn, ok := tt.AccessByRole(ui.RoleButton, name)
	if !ok {
		t.Fatalf("button %q missing; texts=%v", name, tt.Texts())
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	tt.Frame()
}

// TestPhoneAssistantTabShowsTheIntroOnceAHostAnswers keeps the introduction
// hidden until a host has answered, so the phone never offers to start an
// assistant with nowhere to run it.
func TestPhoneAssistantTabShowsTheIntroOnceAHostAnswers(t *testing.T) {
	tx := locales.In("en")
	host := &phoneBotsTestHost{fakeWorkspaceHost: newFakeWorkspaceHost(), tx: tx}
	tt := renderPhoneBotsTester(t, host)
	if tt.HasText("intro stand-in") {
		t.Fatal("the introduction must wait until a host has answered")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsNewBot()); ok {
		t.Fatal("New bot must wait for the assistant")
	}

	host.loaded = true
	tt.Frame()
	if !tt.HasText("intro stand-in") {
		t.Fatalf("expected the introduction once a host answered; texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsNewBot()); ok {
		t.Fatal("New bot must wait for the assistant")
	}
}

// TestPhoneAssistantTabHome is the page under the assistant chat: the
// assistant card, its Activity, the other bots, and New bot.
func TestPhoneAssistantTabHome(t *testing.T) {
	tx := locales.In("en")
	host := &phoneBotsTestHost{fakeWorkspaceHost: newFakeWorkspaceHost(), tx: tx, loaded: true, cards: []kit.MobileBotCardItem{
		{ServerID: kit.LocalServerID, BotID: "b2", Name: "Reviewer", Role: "Reviews every PR", ChatSessionID: "chat-b2", Enabled: true, State: "quiet", AvatarSeed: 2},
		{ServerID: kit.LocalServerID, BotID: "b1", Name: "Assistant", ChatSessionID: "chat-b1", Enabled: true, State: "quiet", AvatarSeed: 1,
			Assistant: true, LatestStatus: "update", LatestHeadline: "Two PRs are ready for review", LatestAtMs: 1},
	}}
	tt := renderPhoneBotsTester(t, host)
	if tt.HasText("intro stand-in") || !tt.HasText("activity stand-in chat-b1") {
		t.Fatalf("expected the assistant Activity, not the introduction; texts=%v", tt.Texts())
	}
	head, ok := tt.AccessByRole(ui.RoleButton, "Assistant")
	if !ok || head.Description != "Two PRs are ready for review" {
		t.Fatalf("assistant card = %+v %v, want the latest headline", head, ok)
	}
	others, ok := tt.Find(tx.BotsOtherBots())
	reviewer, ok2 := tt.AccessByRole(ui.RoleButton, "Reviewer")
	if !ok || !ok2 || reviewer.Bounds.Y <= others.Y || others.Y <= head.Bounds.Y {
		t.Fatalf("other bots must follow the assistant under their title; texts=%v", tt.Texts())
	}

	tapAccess(t, tt, tx.BotsMessagePlaceholder("Assistant"))
	tapAccess(t, tt, "Assistant")
	if len(host.opened) != 2 || host.opened[0] != "chat-b1" || host.opened[1] != "chat-b1" {
		t.Fatalf("the message field and the card should open the assistant chat, opened=%v", host.opened)
	}
	tapAccess(t, tt, tx.BotsNewBot())
	if host.created != 1 {
		t.Fatalf("New bot should open the create sheet, got %d calls", host.created)
	}
}
