package chat

import (
	"context"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	companionui "kong/internal/ui/chat/companion"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// chatShown is what the pane of a chat is built for. It is the same for as long
// as the chat goes on, also as the computer makes the session of a new one.
type chatShown struct {
	Kind chatShownKind
	View *SessionView
	// Root is the folder of the project, and Server and Files the computers that
	// the chat and its files are on.
	Root, Server, Files string
	// Creation is a chat in which Kong works on itself, and Workflow one of a run.
	Creation, Workflow bool
	chatSort
	ForkedFrom string
}

// chatSort says whose chat it is, if not the user's own with an agent.
type chatSort struct{ Bot, Side, Sub, Provider, Helper bool }

type chatShownKind uint8

const (
	// showsNothing is for a pane without a project.
	showsNothing chatShownKind = iota
	// showsNewChat is a chat in which nothing was said yet, and showsBegunChat
	// one of them that the computer has made already.
	showsNewChat
	showsBegunChat
	showsChat
	// showsRoom is a group in the place of the chat.
	showsRoom
)

// chatShown is how a session is shown with its messages.
func (a *Controller) chatShown(sess agentproto.Session, sv *SessionView) chatShown {
	proj, _ := a.AgentFindProject(sess.ProjectID)
	server, _ := kit.SplitServerEntityID(sess.ID)
	return chatShown{
		Kind: showsChat, View: sv, Root: proj.RootPath, Server: server, Files: kit.SessionFilesServerID(sess),
		Creation: sess.IsCreation() || proj.IsCreation(), Workflow: companionui.IsWorkflowSession(sess),
		chatSort:   chatSort{Bot: sess.IsBotChat(), Side: sess.IsSideChat(), Sub: sess.IsSubagent(), Provider: sess.IsProviderNativeSubagent(), Helper: sess.IsHelper()},
		ForkedFrom: strings.TrimSpace(sess.Lineage.ForkedFromID),
	}
}

// paneSession is the session that a pane shows, with what was said in it. One
// that the computer is still making has no ID.
func (a *Controller) paneSession(blk *kit.UIBlock, pv *PaneView) (sess agentproto.Session, sv *SessionView, ok bool) {
	if sess, ok = a.AgentFindSession(blk.SessionID); ok {
		return sess, a.State.EnsureSessionView(sess.ID), true
	}
	at := &pv.Creating
	starts := at.CreatingSession && at.CreatingSessionView != nil
	if kit.IsDraftSideChatBlock(blk) {
		if sess, ok = a.Host.Companion().DraftSideChatPreviewSession(blk.ID); ok {
			if starts {
				sess.Status = "running"
				return sess, at.CreatingSessionView, true
			}
			if at.Drafted == nil {
				at.Drafted = NewAgentSessionView()
				at.Drafted.Hydration.Hydrated = true
			}
			return sess, at.Drafted, true
		}
		return agentproto.Session{}, nil, false
	}
	if !starts {
		return agentproto.Session{}, nil, false
	}
	proj, ok := a.AgentFindProject(at.CreatingProjectID)
	if !ok {
		return agentproto.Session{}, nil, false
	}
	return agentproto.Session{
		ProjectID:     proj.ID,
		UserSelection: agentproto.ExecutionProfile{ID: agentproto.ProfileSlotInherit, Model: at.CreatingModel, Effort: at.CreatingEffort},
		RuntimeMode:   at.CreatingSandbox,
		Status:        "running",
	}, at.CreatingSessionView, true
}

// untouched reports whether nothing was said in a session yet, which then shows
// the page of a new chat. A chat with a Bot offers things to ask instead.
func (a *Controller) untouched(sess agentproto.Session, sv *SessionView) bool {
	return !sess.IsHiddenChild() && !sess.IsBotChat() && strings.TrimSpace(sess.ActiveNativeThreadID()) == "" &&
		len(sv.Items) == 0 && len(sv.Sched.QueuedTurns) == 0 && len(sv.Sched.PendingSystemEvents) == 0 &&
		len(a.Host.Outbox().EntriesForSession(sess.ID)) == 0 && sess.MessageCount == 0 &&
		sv.TurnError == "" && sv.Hydration.RetryNotice == "" && !sv.Truncated && sess.Status != "running" &&
		a.Host.WorktreeUI().SetupSnapshot(sess.ID) == nil && !a.startedFlow(sess)
}

// newChatProject is the project that a new chat in the pane is for, if there is
// one to take. A chat docked beside a folder is for that folder.
func (a *Controller) newChatProject(blk *kit.UIBlock) (agentproto.Project, bool) {
	if proj, ok := a.AgentPaneProject(blk); ok {
		return proj, true
	}
	root := strings.TrimSpace(blk.ExplorerRoot)
	if !kit.IsWorkbenchDockedChatBlock(blk) || root == "" && blk.WorkbenchMode != kit.WorkbenchModeHost {
		return agentproto.Project{}, false
	}
	if root == "" {
		root = "~"
	}
	proj := agentproto.Project{Name: kit.RemotePathBase(root), RootPath: root}
	if proj.Name == "" || proj.Name == "." || proj.Name == "/" || root == "~" {
		proj.Name = a.gwMgr.ServerLabel(kit.ServerIDForBlock(blk))
	}
	return proj, true
}

func (a *Controller) paneShows(blk *kit.UIBlock, pv *PaneView) chatShown {
	if blk.RoomID != "" {
		return chatShown{Kind: showsRoom}
	}
	sess, sv, ok := a.paneSession(blk, pv)
	if !ok {
		if _, ok := a.newChatProject(blk); ok {
			return chatShown{Kind: showsNewChat}
		}
		return chatShown{}
	}
	now := a.chatShown(sess, sv)
	if a.untouched(sess, sv) {
		now.Kind = showsBegunChat
	}
	return now
}

// RenderAgentChatBlock draws the pane of a chat.
func (a *Controller) RenderAgentChatBlock(t *ui.Theme, p kit.Palette, _ kit.UIMetrics, blk *kit.UIBlock, paneW func() float32) {
	pv := a.State.EnsurePaneView(blk.ID)
	live.Sync(func() { a.followPane(blk, pv) })
	ui.Column().Key("chat-root-"+blk.ID).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		ui.Watch(kit.Space(), func(room, _ ui.Size) { a.Host.ChatPaneRoom(blk.ID, room) })
		live.From(func() chatShown { return a.paneShows(blk, pv) }, func(now chatShown) {
			look := a.lookHere()
			sess := live.Memo(func() agentproto.Session { sess, _, _ := a.paneSession(blk, pv); return sess })
			cp := chatPane{look: look, Blk: blk, Pv: pv, Sv: now.View, Sess: sess, Root: now.Root, Bot: now.Bot, PaneW: paneW}
			switch now.Kind {
			case showsRoom:
				a.Host.RenderRoomPane(RoomPaneOpts{Theme: t, Palette: p, Tx: look.Tx, Block: blk, PaneW: paneW})
				return
			case showsNothing:
				noChat{look: look, Blk: blk, Pv: pv}.render()
			case showsNewChat:
				newChat{chatPane: cp, Proj: live.Memo(func() agentproto.Project { proj, _ := a.newChatProject(blk); return proj })}.render()
			case showsBegunChat:
				cp.over()
				newChat{chatPane: cp, Begun: true, Proj: live.Memo(func() agentproto.Project { proj, _ := a.AgentFindProject(sess().ProjectID); return proj })}.render()
			case showsChat:
				cp.over()
				cp.chat(now)
			}
			a.Host.RenderTDResidentOverlay(TDResidentOverlayOpts{Theme: t, Palette: p, Tx: look.Tx, Block: blk, PaneW: paneW})
		})
		_, _, inactive, _ := a.Host.MainSurfaces(t, p)
		kit.RenderInactivePaneFadeScrim(t.Dark, p, inactive)
	})
}

// followPane keeps the pane in step with the session it shows.
func (a *Controller) followPane(blk *kit.UIBlock, pv *PaneView) {
	if blk.RoomID == "" && blk.SessionID != "" {
		// The chat on screen became a group: show the group in its place.
		if key := a.chatGroupKey(blk, blk.SessionID); key != "" {
			blk.RoomID = key
			live.Changed()
		}
	}
	a.showRoomHome(blk)
	if blk.RoomID != "" {
		return
	}
	sess, sv, ok := a.paneSession(blk, pv)
	if !ok {
		return
	}
	a.ensurePaneComposerDraftRestored(blk, pv, "")
	if sess.ID != "" && !sv.Hydration.Hydrated && !sv.Hydration.AttachInFlight && a.gwMgr.IsInlineTestGateway() {
		owner, _ := kit.SplitServerEntityID(sess.ID)
		if hyd, _, err := a.chatPort().AttachSession(context.Background(), owner, agentchat.AttachRequest{SessionID: sess.ID, Hydrate: true}); err == nil {
			a.ApplyAgentHydrateResult(hyd)
		}
	}
	if a.untouched(sess, sv) {
		if pv.Reading.HeldIn != "" && pv.Reading.HeldIn != sess.ID {
			pv.letGo()
		}
		pv.Shown = sess.ID
	}
}

// over is what stands over any chat: the chats beside the same one, or the group
// that the session belongs to.
func (cp chatPane) over() {
	if cp.Host.IsCompanionBlock(cp.Blk) {
		live.From(cp.sid, func(sid string) {
			cp.Host.Companion().RenderCompanionTabStrip(companionui.CompanionTabStripArgs{
				Theme: cp.T, Palette: cp.P, Tones: cp.Tones, Tx: cp.Tx, BlockID: cp.Blk.ID, SessionID: sid,
			})
		})
		return
	}
	live.From(cp.sid, func(sid string) {
		if sid != "" {
			cp.Host.RenderRoomMemberLine(RoomMemberLineOpts{Palette: cp.P, Tones: cp.Tones, Tx: cp.Tx, BlockID: cp.Blk.ID, SessionID: sid})
		}
	})
}

// chat draws the messages of a chat, and the box for the next one.
func (cp chatPane) chat(now chatShown) {
	m := cp.messages(false)
	// A member of a hive has a line of its own over its chat.
	if now.Helper && !now.Bot && !cp.Host.IsCompanionBlock(cp.Blk) {
		live.Show(func() bool { return cp.Host.RoomMemberName(cp.sid()) == "" }, func() { m.strip(cp.ownerBar) })
	}
	if now.ForkedFrom != "" {
		m.strip(cp.forkedFrom)
	}
	view := ui.Box().Key("chat-view-"+cp.Blk.ID).Style(s.Grow(1), s.Basis(0), s.MinHeight(0), s.MinWidth(0), s.Overflow(s.Clip))
	view.Children(func() { cp.view(m, view) })
	offInside := func() bool {
		return now.Creation && !cp.creationEnabledForProject(cp.Sess().ProjectID) && !cp.Sess().HasActiveWork()
	}
	live.Show(offInside, func() {
		cp.RenderNotice("creation-disabled-"+cp.sid(), "info", cp.Tx.CreationModeDisabled())
	}, func() {
		live.From(cp.written, cp.writes)
	})
	live.Show(func() bool { return !cp.Host.Viewport().DockedComposer }, func() {
		cp.sideOrb(func() float32 {
			box := cp.Pv.ComposerH
			if box <= 0 {
				box = 112
			}
			return max(158, box+14)
		})
	})
}

// strip is a line over the messages, as wide as they are.
func (m *messageList) strip(line func()) {
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.PaddingTop(8), s.PaddingBottom(2),
		s.PaddingLeft(func() float32 { return m.column().Left }), s.PaddingRight(func() float32 { return m.column().Right })).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(line)
	})
}

// view is the part that scrolls, and what floats over it.
func (cp chatPane) view(m *messageList, box ui.Element) {
	m.render()
	// Not on the list, which scrolls by what it hears itself.
	box.OnScroll(m.onScroll())
	if cp.Bot {
		dim := kit.PaneDim()
		_, _, inactive, _ := cp.Host.MainSurfaces(cp.T, cp.P)
		live.From(func() bool { return dim() > .5 }, func(back bool) {
			if back {
				cp.botChatEdges(inactive)
			} else {
				cp.botChatEdges(cp.P.Canvas)
			}
		})
	} else {
		live.Show(func() bool { return cp.Host.Viewport().DockedComposer }, func() { kit.RenderMobileTopScrollEdge(cp.P.Canvas, 18) })
	}
	m.turnsBeside()
	m.floatsOver()
	cp.followSelection(box, cp.Pv.Messages)
	cp.cardViewer()
	live.Show(func() bool { return cp.Host.Viewport().DockedComposer }, func() { cp.sideOrb(cp.mobileFloatingBottomInset) })
}

// sideOrb is the button for how the chat is translated.
func (cp chatPane) sideOrb(bottom func() float32) {
	cp.Host.Translation().RenderSideOrb(translationui.SideOrbOpts{
		P: cp.P, Secondary: cp.Tones.Secondary, Tertiary: cp.Tones.Tertiary, CardBorder: cp.Tones.CardBorder, Tx: cp.Tx, BlockID: cp.Blk.ID, Pane: &cp.Pv.TransUI,
		Chat: func() translationui.PaneChat {
			return translationui.PaneChat{SessionID: cp.Blk.SessionID, Engine: cp.engine(), HasMessages: len(cp.Sv.Items) > 0 || cp.Sess().MessageCount > 0}
		},
		BottomOffset: bottom,
	})
}
