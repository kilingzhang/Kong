package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// The Bots side of the app has its own window in the layout. This file puts the
// pane of a Bot's chat into the frame, whose content the bots UI draws.

// BotsHost draws the Bots side inside the frame.
type BotsHost interface {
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
	// MobileBotHasProfile reports whether the shown chat's Bot has a profile to
	// swipe to. MobilePullBotProfile shows it x into the screen from the right,
	// and opens it once it is there.
	MobileBotHasProfile() bool
	MobilePullBotProfile(x float32, there bool)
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
	args.Left, args.Right, args.Lead = w.paneHeaderRoom(c, spec, blk)
	w.host.RenderBotPane(c, spec.p, args)
}

// paneHeaderRoom is the room the window's buttons take at the left and the right
// of a pane's header, and the button that opens the sidebar of a narrow window,
// if the pane has it.
func (w *Controller) paneHeaderRoom(c *ui.Context, spec leafPaneRenderSpec, blk *kit.UIBlock) (left, right float32, lead func()) {
	bar := c.TitleBar()
	if spec.isTopLeft {
		left = spec.titleRoom
	}
	if spec.isTopRight && w.IsDesktopPlatform() {
		right = float32(bar.Right)
	}
	if blk.ID == w.NavA.CompactTogglePane {
		left = 4
		if w.IsDesktopPlatform() && bar.Left > 0 {
			left = float32(bar.Left) + 8
		}
		lead = func() { w.CompactSidebarToggle(c, spec.p, false) }
	}
	return left, right, lead
}
