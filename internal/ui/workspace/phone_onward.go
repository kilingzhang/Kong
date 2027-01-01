package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// phoneOnward is the page after a chat, which a swipe to the left leads to: the
// chat's workspace, or the profile of a Bot. A swipe to the right goes back from
// it, and from the chat to the list.
type phoneOnward struct {
	chat  string // the block whose workspace it is
	bot   bool   // it is a Bot's profile
	x     float32
	there bool   // the finger let go, and the page is in
	made  string // the panel this swipe made, for a chat that had none
}

func (o phoneOnward) leads() bool { return o.bot || o.chat != "" }

// phoneOnwardFrom is where a swipe to the left leads from what the phone shows,
// while a finger may start one.
func (w *Controller) phoneOnwardFrom(c *ui.Context) phoneOnward {
	win := w.EnsureLayout().ActiveWindow()
	if win == nil || !kit.HasTouchPointer(c) {
		return phoneOnward{}
	}
	if win.IsBots() {
		return phoneOnward{bot: w.host.MobileBotHasProfile()}
	}
	if win.Side() != "" {
		return phoneOnward{}
	}
	chat := w.ResolveWorkspaceChatBlock(win, win.FocusedBlockID)
	if chat == nil || chat.ID != win.FocusedBlockID {
		return phoneOnward{}
	}
	return phoneOnward{chat: chat.ID, made: w.PhoneShell.onward.made}
}

// followPhoneOnward keeps up with the finger. A panel is made for a chat that
// had none, and goes again when the finger turns back.
func (w *Controller) followPhoneOnward(o phoneOnward) {
	if o.bot || w.PhoneShell.onward.bot {
		if o.x > 0 || w.PhoneShell.onward.x > 0 {
			w.host.MobilePullBotProfile(o.x, o.there)
		}
	} else if win := w.EnsureLayout().ActiveWindow(); o.x > 0.5 && o.made == "" {
		if w.FindOwnedRightPanelBlock(win, w.EnsureLayout().Blocks[o.chat]) == nil {
			o.made = w.EnsureWorkspaceRightPanelOpen(o.chat)
			win.FocusedBlockID = o.chat
		}
	} else if o.made != "" && o.x <= 0.5 {
		if rp := w.RightPanels[o.made]; rp == nil || len(rp.Surfaces) == 0 {
			w.CloseEmptyRightPanel(o.made)
		}
		o.made = ""
	}
	if o.there {
		o.made = ""
	}
	w.PhoneShell.onward = o
}

// renderPhoneOnward draws the chat and, while a finger takes it to the left, the
// workspace that comes in from the right.
func (w *Controller) renderPhoneOnward(c *ui.Context, nav *phoneWorkspacePageNavState, args phoneWorkspacePageArgs) {
	on := w.PhoneShell.onward
	thread := args.RenderThread(on.x > 0.5)
	if on.x <= 0.5 || !thread.Valid() {
		return
	}
	shown := min(1, on.x/max(1, args.WindowW))
	// The chat goes slower than the finger, as it does when the button opens it.
	thread.Cache().Translate(-on.x*kit.PageBelowShift, 0)
	ui.Box(c.Key("phone-ws-page-scrim")).Absolute().Fill().ZIndex(3).Background(ui.RGBA(0, 0, 0, 0.16*shown)).IgnoreInput(true)
	wl := w.EnsureLayout()
	panel := w.FindOwnedRightPanelBlock(wl.ActiveWindow(), wl.Blocks[on.chat])
	if on.bot || panel == nil {
		return
	}
	over := ui.Column(c.Key("phone-ws-page-host")).Absolute().Fill().ZIndex(4).Background(args.ThreadBg).Clip().
		BorderWidth(0, 0, 0, 0.5).BorderColor(args.Pal.Border.Alpha(0.75)).
		Translate(args.WindowW-on.x, 0).Shadow(-10, 0, 24, 0, ui.RGBA(0, 0, 0, 0.24*shown)).IgnoreInput(true)
	w.renderPhoneWorkspaceBodyHost(c, over, panel, args, false, true)
	if on.there {
		nav.skipNextAnim = true
		w.PhoneShell.onward = phoneOnward{}
		w.TouchHapticLight(c)
		w.EnsureWorkspaceRightPanelOpen(on.chat)
		c.Invalidate()
	}
}
