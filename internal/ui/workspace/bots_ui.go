package workspace

import "kong/internal/ui/kit"

// The Bots side of the app has its own window in the layout. The bots UI draws
// the pane of a Bot's chat in the frame.

// BotsHost draws the Bots side inside the frame.
type BotsHost interface {
	// BotsWaiting reports that a Bot needs the user or has something new.
	BotsWaiting() bool
	// RenderBotPane draws a Bot's chat with its header and profile.
	RenderBotPane(args PageArgs)
	// RenderBotPhoneHeader draws the phone's navigation bar after its back button.
	RenderBotPhoneHeader(p kit.Palette, chat func() string)
	// MobileRenderBots draws the phone's list of Bots, and MobileMeetBot starts
	// the chat with a new one.
	MobileRenderBots(p kit.Palette)
	MobileMeetBot()
	// MobileBotHasProfile reports whether the shown chat's Bot has a profile to
	// swipe to. MobilePullBotProfile shows it x into the screen from the right,
	// and opens it once it is there.
	MobileBotHasProfile() bool
	MobilePullBotProfile(x float32, there bool)
	// MobileWaitingBots counts the Bots with something new, and those that need
	// the user. MobileRenderWaitingBots lists them.
	MobileWaitingBots() (bots, attention int)
	MobileRenderWaitingBots(p kit.Palette)
}

// isBotPane reports whether blk is the chat on the Bots side.
func isBotPane(win *kit.WorkspaceWindow, blk *kit.UIBlock) bool {
	return win.IsBots() && blk.Kind == kit.BlockKindAgentChat && !blk.Companion
}
