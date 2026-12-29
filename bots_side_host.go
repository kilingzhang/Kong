package main

import (
	"github.com/egoist/mygo/ui"
	botsui "kong/internal/ui/bots"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

// The Bots side of the app: its part of the sidebar, its pane, and the phone's
// Bots tab.

// OpenMeeting shows the Bots side without a chat, where a Bot to be says hello.
func (h *botsUIHost) OpenMeeting() {
	ws, cc := h.a.wsCtrl(), h.a.chatCtrl()
	ws.NavA.CompactSidebarOpen = false
	if blk := ws.EnsureLayout().ShowBots(); blk != nil && blk.SessionID != "" {
		cc.SwitchBlockSession(blk, "")
	}
	ws.EnterPhoneThreadView()
	cc.SyncAgentAttachments()
	cc.RecordWorkspaceNav()
	h.a.invalidateAllWindows()
}

func (h *botsUIHost) InMeeting() bool {
	blk, shown := h.a.shownBotBlock()
	return shown && blk.SessionID == "" && h.a.botsUI().Meeting()
}

func (h *botsUIHost) ShownChat() string {
	if blk, shown := h.a.shownBotBlock(); shown {
		return blk.SessionID
	}
	return ""
}

// shownBotBlock returns the block of the Bots side if the user looks at it.
func (a *app) shownBotBlock() (*kit.UIBlock, bool) {
	ws := a.wsCtrl()
	wl := ws.EnsureLayout()
	if !wl.InBots() || ws.UsesPhoneSessionRoot() && ws.NavA.PhoneOnSessionList {
		return nil, false
	}
	blk := wl.BotChatBlock()
	return blk, blk != nil
}

// OpenFile shows a Bot's file as a Right Panel tab of its chat.
func (h *botsUIHost) OpenFile(serverID, folder, name string) {
	if blk, shown := h.a.shownBotBlock(); shown {
		h.a.explorer().OpenFilePreviewFromBlock(blk.ID, folder, kit.FilePreviewTarget{ServerID: serverID, Path: kit.JoinRemoteOrLocalPath(folder, name)})
	}
}

func (h *botsUIHost) Photo(serverID, path string) ui.ImageSource {
	if img := h.a.toolCards().LoadImageThumbForServer(serverID, path); img != nil && img.OK {
		return img.Src
	}
	return nil
}

func (h *botsUIHost) OpenPhotos(serverID string, paths []string, index int) {
	h.a.toolCards().OpenPictures(serverID, paths, index)
}

func (h *botsUIHost) BotNow(chatSessionID string) kit.BotNow {
	n := h.a.chatCtrl().BotNow(h.a.msg(), chatSessionID)
	if blk, shown := h.a.shownBotBlock(); shown && blk.SessionID == chatSessionID {
		n.Typing = h.a.chatCtrl().WritingIn(blk.ID)
	}
	return n
}
func (h *botsUIHost) Material() int                       { return h.a.material }
func (h *botsUIHost) Viewport() kit.ViewportProfile       { return h.a.viewport }
func (h *botsUIHost) ShortcutDisplayFor(id string) string { return h.a.shortcutDisplayFor(id) }

func (h *workspaceHost) BotsWaiting() bool { return h.a.bots().Roster().Unread() > 0 }

// RenderBotPane draws the pane of a Bot's chat. Without a chat it is the
// meeting with a new Bot, or it turns to the main Bot as soon as that is known.
func (h *workspaceHost) RenderBotPane(c *ui.Context, p kit.Palette, args workspace.BotPaneArgs) {
	bots := h.a.botsUI()
	body := args.Body
	if args.Block.SessionID == "" {
		body = func(float32) { bots.RenderMeeting(c, p) }
		if e, ok := h.a.bots().Primary(); ok && !bots.Meeting() {
			h.a.postHubUIUpdate(func() {
				if blk, shown := h.a.shownBotBlock(); shown && blk.SessionID == "" && !bots.Meeting() {
					h.a.chatCtrl().BindActivePaneToSession(e.ChatSessionID)
				}
			})
		}
	}
	if h.a.wsCtrl().UsesPhoneSessionRoot() {
		body(args.Width)
		return
	}
	bots.RenderPane(c, p, botsui.PaneArgs{
		Chat: args.Block.SessionID, Width: args.Width, Left: args.Left, Right: args.Right, Lead: args.Lead, Body: body,
	})
}

func (h *workspaceHost) RenderBotPhoneHeader(c *ui.Context, p kit.Palette, chatSessionID string) {
	h.a.botsUI().RenderPhoneHeader(c, p, chatSessionID)
}
func (h *workspaceHost) MobileMeetBot() { h.a.botsUI().MeetNew() }
func (h *workspaceHost) MobileRenderBots(c *ui.Context, p kit.Palette) {
	h.a.botsUI().RenderPhoneHome(c, p)
}
func (h *workspaceHost) MobileBotHasProfile() bool { return h.a.botsUI().HasPhoneProfile() }
func (h *workspaceHost) MobilePullBotProfile(x float32, there bool) {
	h.a.botsUI().PullPhoneProfile(x, there)
}
func (h *workspaceHost) MobileWaitingBots() (bots, attention int) { return h.a.botsUI().Waiting() }
func (h *workspaceHost) MobileRenderWaitingBots(c *ui.Context, p kit.Palette) {
	h.a.botsUI().RenderWaiting(c, p)
}

// renderBotsSidebar draws the Bots side of the sidebar.
func (a *app) renderBotsSidebar(c *ui.Context, p kit.Palette) {
	bots := a.botsUI()
	ui.Column(c.Key("bots-sidebar")).Grow(1).MinHeight(0).MinWidth(0).Padding(workspace.SidebarBodyTop, 8, 6, 8).Children(func() {
		bots.RenderSidebar(c, p)
		ui.Row(c.Key("bots-foot")).FillWidth().Shrink(0).Padding(4, 0, 0, 0).Children(func() {
			bots.RenderAppsButton(c, p, kit.WorkspaceControlSize(c, 32))
		})
	})
}
