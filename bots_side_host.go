package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	botsui "kong/internal/ui/bots"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	n := h.a.chatCtrl().BotNow(h.a.tx(), chatSessionID)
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
func (h *workspaceHost) RenderBotPane(a workspace.PageArgs) {
	bots, ws, cc := h.a.botsUI(), h.a.wsCtrl(), h.a.chatCtrl()
	chat := func() string { return a.Block.SessionID }
	live.Sync(func() {
		if e, ok := h.a.bots().Primary(); ok && chat() == "" && !bots.Meeting() {
			h.a.postHubUIUpdate(func() {
				if blk, shown := h.a.shownBotBlock(); shown && blk.SessionID == "" && !bots.Meeting() {
					cc.BindActivePaneToSession(e.ChatSessionID)
				}
			})
		}
	})
	body := func(width func() float32) {
		live.Show(func() bool { return chat() == "" }, func() { bots.RenderMeeting(a.Palette) }, func() {
			cc.RenderAgentChatBlock(a.Theme, a.Palette, a.Metrics, a.Block, width)
		})
	}
	live.Show(ws.UsesPhoneSessionRoot, func() { body(a.W) }, func() {
		bots.RenderPane(a.Palette, botsui.PaneArgs{Chat: chat, Width: a.W, Left: a.Left, Right: a.Right, Lead: a.Lead, Body: body})
	})
}

func (h *workspaceHost) RenderBotPhoneHeader(p kit.Palette, chat func() string) {
	h.a.botsUI().RenderPhoneHeader(p, chat)
}
func (h *workspaceHost) MobileMeetBot() { h.a.botsUI().MeetNew() }
func (h *workspaceHost) MobileRenderBots(p kit.Palette) {
	h.a.botsUI().RenderPhoneHome(p)
}
func (h *workspaceHost) MobileBotHasProfile() bool { return h.a.botsUI().HasPhoneProfile() }
func (h *workspaceHost) MobilePullBotProfile(x float32, there bool) {
	h.a.botsUI().PullPhoneProfile(x, there)
}
func (h *workspaceHost) MobileWaitingBots() (bots, attention int) { return h.a.botsUI().Waiting() }
func (h *workspaceHost) MobileRenderWaitingBots(p kit.Palette) {
	h.a.botsUI().RenderWaiting(p)
}

// renderBotsSidebar draws the Bots side of the sidebar.
func (a *app) renderBotsSidebar(p kit.Palette) {
	bots := a.botsUI()
	ui.Column().Key("bots-sidebar").Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Padding(workspace.SidebarBodyTop, 8, 6, 8)).Children(func() {
		bots.RenderSidebar(p)
		ui.Row().Key("bots-foot").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(4, 0, 0, 0)).Children(func() {
			bots.RenderAppsButton(p, kit.WorkspaceControlSize(32))
		})
	})
}
