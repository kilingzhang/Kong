package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// The Bots side of the app has its own window in the layout. This file puts it
// into the frame: the switch above the sidebar, and the pane of a Bot's chat,
// whose content the bots UI draws.

// BotsHost draws the Bots side inside the frame.
type BotsHost interface {
	// ShowSide turns the app to its Bots side, or back to the sessions.
	ShowSide(bots bool)
	// BotsWaiting reports that a Bot needs the user or has something new.
	BotsWaiting() bool
	// RenderBotPane draws a Bot's chat with its header and profile.
	RenderBotPane(c *ui.Context, p kit.Palette, args BotPaneArgs)
	// RenderBotPhoneHeader draws the phone's navigation bar after its back button.
	RenderBotPhoneHeader(c *ui.Context, p kit.Palette, chatSessionID string)
	// MobileRenderBots draws the phone's list of Bots, and MobileMeetBot starts
	// the chat with a new one.
	MobileRenderBots(c *ui.Context, p kit.Palette)
	MobileMeetBot()
	// MobileWaitingBots counts the Bots with something new, and those that need
	// the user. MobileRenderWaitingBots lists them.
	MobileWaitingBots() (bots, attention int)
	MobileRenderWaitingBots(c *ui.Context, p kit.Palette)
}

// BotPaneArgs describe the pane of a Bot's chat.
type BotPaneArgs struct {
	Block *kit.UIBlock
	Width float32
	// Left and Right are the room the window's buttons take in the header, and
	// Lead draws the sidebar button of a narrow window, if it has one.
	Left, Right float32
	Lead        func()
	// Body draws the chat in the given width.
	Body func(width float32)
}

// renderSideSwitch turns the app between Bots and Sessions.
func (w *Controller) renderSideSwitch(c *ui.Context, p kit.Palette) {
	tx := w.host.Tx(c)
	side := 1
	if w.EnsureLayout().InBots() {
		side = 0
	}
	was := side
	ui.Box(c.Key("sidebar-sides")).FillWidth().Padding(2, 8, 6, 8).Shrink(0).Children(func() {
		kit.SegmentedControlBase(c, "sidebar-side", kit.MotionSelectionGlideAnim(kit.MotionMode(w.host.Motion())), 8, true, &side,
			tx.BotsTitle(), tx.BotsSideSessions()).FillWidth().Label(tx.BotsSideLabel())
		if was == 1 && w.host.BotsWaiting() {
			ui.Row(c).Absolute().PassThrough().Top(0).Bottom(4).Left(8).WidthPercent(50).Justify(ui.End).AlignItems(ui.Center).Padding(0, 22, 0, 0).Children(func() {
				ui.Box(c.Key("sidebar-bots-dot")).Size(7, 7).Radius(3.5).Background(p.Accent).IgnoreInput(true).Label(tx.BotsSideNew())
			})
		}
	})
	if side != was {
		w.TouchHapticSelection(c)
		w.host.ShowSide(side == 0)
	}
}

// isBotPane reports whether blk is the chat on the Bots side.
func isBotPane(win *kit.WorkspaceWindow, blk *kit.UIBlock) bool {
	return win.IsBots() && blk.Kind == kit.BlockKindAgentChat && !blk.Companion
}

// renderBotLeaf draws the pane of a Bot's chat.
func (w *Controller) renderBotLeaf(c *ui.Context, spec leafPaneRenderSpec, blk *kit.UIBlock, leafW float32, fadeContent bool) {
	width := leafW
	if spec.availW > 0 {
		width = spec.availW
	}
	body := func(width float32) {
		w.host.RenderAgentChatBlock(c, spec.t, spec.p, spec.m, blk, fadeContent, width)
	}
	if w.UsesPhoneSessionRoot() {
		w.host.RenderBotPane(c, spec.p, BotPaneArgs{Block: blk, Width: width, Body: body})
		return
	}
	args := BotPaneArgs{Block: blk, Width: width, Body: body}
	bar := c.TitleBar()
	if spec.isTopLeft {
		args.Left = max(0, 1-spec.shown) * w.titleBarInset(c)
	}
	if spec.isTopRight && w.IsDesktopPlatform() {
		args.Right = float32(bar.Right)
	}
	if blk.ID == w.NavA.CompactTogglePane {
		args.Left = 4
		if w.IsDesktopPlatform() && bar.Left > 0 {
			args.Left = float32(bar.Left) + 8
		}
		args.Lead = func() { w.CompactSidebarToggle(c, spec.p, false) }
	}
	w.host.RenderBotPane(c, spec.p, args)
}

// titleBarInset is the room the window's buttons and the sidebar button take
// at the start of a pane's header while the sidebar is hidden.
func (w *Controller) titleBarInset(c *ui.Context) float32 {
	bar, inset := c.TitleBar(), float32(116)
	switch {
	case !w.IsDesktopPlatform():
		return w.TouchControlSize(c, 28) + 8
	case w.host.FullScreen():
		return 40
	case bar.Left > 0:
		return max(inset, max(float32(bar.Left)+8, 84)+36)
	case bar.Right > 0:
		return 88
	}
	return inset
}
