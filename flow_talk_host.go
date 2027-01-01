package main

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	workflowsui "kong/internal/ui/workflows"
	"kong/locales"
)

// The chat beside the canvas of the Workflow page (docs/specs/workflows.md
// 4.8). On a phone it is a screen of its own.

// talkRoomW is how wide the window is for the chat to open by itself: the list,
// the canvas, and the chat each have room.
const talkRoomW = float32(1440)

// Talk shows the chat about something that a computer keeps. What has none yet
// gets a new one, which begins with the user's first words.
func (h *workflowsUIHost) Talk(t workflowsui.Talk, front bool) {
	if front {
		h.showTalk(t, true)
		return
	}
	// The page is being drawn, which may not change the panes.
	h.a.agentRunOnMain(func() {
		if h.a.wsCtrl().EnsureLayout().InWorkflows() && h.TalkGoes() {
			h.showTalk(t, false)
		}
	})
}

func (h *workflowsUIHost) showTalk(t workflowsui.Talk, front bool) {
	cc, ws := h.a.chatCtrl(), h.a.wsCtrl()
	talk := t.About
	talk.Home = h.a.gwMgr().DeviceForServer(normalizeServerID(t.ServerID))
	var blk *kit.UIBlock
	if !ws.UsesPhoneSessionRoot() {
		if front {
			h.shutTalk(false)
		}
		if blk = ws.OpenWorkflowTalk(front); blk == nil {
			return
		}
	}
	// A Workflow that is only being said keeps the chat that is there.
	if at, sid, _ := h.Talked(); talk.About != agentproto.FlowTalkNew || at.About != talk.About || at.Project != talk.Project || sid != normalizeServerID(t.ServerID) {
		session := h.talkSession(t, front)
		switch {
		case session != "" && blk == nil:
			cc.BindActivePaneToSession(session)
			return
		case session != "":
			ws.TurnWorkflowTalk(session)
		default:
			blk = cc.StartTalkChat(talk, h.talkProject(t), blk)
		}
	}
	if front && blk != nil {
		// Its tab may be another by now.
		if now, _ := ws.WorkflowTalk(); now != nil {
			blk = now
		}
		cc.State.EnsurePaneView(blk.ID).FocusComposer()
	}
	h.a.invalidateAllWindows()
}

// talkSession is the chat that goes on about t: the one that started the run, or
// the last that was about it. fresh asks for a new Workflow, which gets a new
// chat unless one is drawing it right now.
func (h *workflowsUIHost) talkSession(t workflowsui.Talk, fresh bool) string {
	cc := h.a.chatCtrl()
	if t.Owner.SessionID != "" {
		id := h.nodeChat(t.ServerID, t.Owner)
		if _, ok := cc.AgentFindSessionAny(id); ok {
			return id
		}
	}
	var last agentproto.Session
	for _, sess := range cc.State.Index.Sessions {
		is := sess.Talk
		if is.About != t.About.About || h.talkServer(sess) != normalizeServerID(t.ServerID) || sess.UpdatedAt < last.UpdatedAt {
			continue
		}
		switch is.About {
		case agentproto.FlowTalkNew:
			if is.Project != t.About.Project || fresh && !sess.HasActiveWork() {
				continue
			}
		default:
			if is.ID != t.About.ID && (t.Base == "" || is.ID != t.Base) {
				continue
			}
		}
		last = sess
	}
	return last.ID
}

// talkServer is the computer that keeps what a chat is about.
func (h *workflowsUIHost) talkServer(sess agentproto.Session) string {
	if sess.Talk.Home != "" {
		return normalizeServerID(h.a.gwMgr().ServerIDForDevice(sess.Talk.Home))
	}
	sid, _ := splitServerEntityID(sess.ID)
	return normalizeServerID(sid)
}

// talkProject is where a new chat about t works: in the project t is for, or in
// one of the computer that keeps it.
func (h *workflowsUIHost) talkProject(t workflowsui.Talk) string {
	cc, sid := h.a.chatCtrl(), normalizeServerID(t.ServerID)
	if t.Project != "" {
		if id := qualifyServerEntityID(sid, t.Project); id != "" {
			if _, ok := cc.AgentFindProject(id); ok {
				return id
			}
		}
	}
	liked, ok := cc.AgentPreferredNewSessionProject()
	if at, _ := splitServerEntityID(liked.ID); ok && normalizeServerID(at) == sid {
		return liked.ID
	}
	if all := h.Projects(sid); len(all) > 0 {
		return qualifyServerEntityID(sid, all[0].ID)
	}
	return liked.ID
}

func (h *workflowsUIHost) TalkGoes() bool {
	ws := h.a.wsCtrl()
	if ws.UsesPhoneSessionRoot() {
		return false
	}
	if blk, _ := ws.WorkflowTalk(); blk != nil {
		// A chat that is being made is shown before the tab turns away.
		return !h.a.chatCtrl().State.EnsurePaneView(blk.ID).Creating.CreatingSession
	}
	vp := h.a.viewport
	return !h.a.prefs.Workflows.TalkShut && !vp.SlideOverInspector && vp.UsableW >= talkRoomW
}

func (h *workflowsUIHost) TalkBeside() bool {
	_, shows := h.a.wsCtrl().WorkflowTalk()
	return shows
}

func (h *workflowsUIHost) Talked() (about agentproto.FlowTalk, serverID string, busy bool) {
	blk, _ := h.a.wsCtrl().WorkflowTalk()
	if blk == nil {
		return about, "", false
	}
	cc := h.a.chatCtrl()
	about, busy = cc.TalkOf(blk)
	serverID = normalizeServerID(h.a.gwMgr().ServerIDForDevice(about.Home))
	if sess, ok := cc.AgentFindSession(blk.SessionID); ok {
		serverID = h.talkServer(sess)
	}
	return about, serverID, busy
}

func (h *workflowsUIHost) TalkWrite(words string) {
	if blk, _ := h.a.wsCtrl().WorkflowTalk(); blk != nil {
		h.a.chatCtrl().WriteTalk(blk, h.wrote, words)
		h.wrote = words
	}
}

// shutTalk remembers whether the user wants the chat beside the canvas away.
func (h *workflowsUIHost) shutTalk(shut bool) {
	if p := &h.a.prefs.Workflows; p.TalkShut != shut {
		p.TalkShut = shut
		h.a.persistDevicePreferences()
	}
}

func (h *workspaceHost) WorkflowTalkShut() { (&workflowsUIHost{a: h.a}).shutTalk(true) }

// FlowTalkNow is what the words of the chat in blk change now.
func (h *chatHost) FlowTalkNow(blk *kit.UIBlock, talk agentproto.FlowTalk) agentproto.FlowTalk {
	own := talk.About == ""
	if own {
		// The chat that started the run on the canvas beside it.
		if beside, _ := h.a.wsCtrl().WorkflowTalk(); beside == nil || beside != blk {
			return talk
		}
		talk = agentproto.FlowTalk{About: agentproto.FlowTalkRun, ID: h.a.workflowsUI().Run()}
	}
	if talk.About != agentproto.FlowTalkRun {
		return talk
	}
	e, ok := h.a.flows().Get(talk.ID)
	_, session := splitServerEntityID(blk.SessionID)
	if own && (!ok || e.Owner.Kind != agentproto.FlowOwnerChat || e.Owner.ID != session) || ok && e.Over() {
		return agentproto.FlowTalk{}
	}
	return talk
}

// renderFlowTalk draws what a chat about a Workflow or a run is about over its
// message box, where no canvas stands beside it.
func (h *chatHost) renderFlowTalk(args workflowsui.Args, blk *kit.UIBlock, sess func() agentproto.Session) {
	apart := func() bool { return !h.FlowCanvasBeside(blk) }
	live.Show(apart, func() {
		live.From(func() workflowsui.TalkArgs {
			return workflowsui.TalkArgs{Args: args, ServerID: (&workflowsUIHost{a: h.a}).talkServer(sess()), About: sess().Talk}
		}, h.a.workflowsUI().RenderTalk)
	})
}

// FlowTalkName is what a new chat about talk is called.
func (h *chatHost) FlowTalkName(tx locales.Messages, talk agentproto.FlowTalk) string {
	return h.a.workflowsUI().TalkName(tx, normalizeServerID(h.a.gwMgr().ServerIDForDevice(talk.Home)), talk)
}

// FlowCanvasBeside reports whether the canvas of the Workflow that blk makes
// stands beside it.
func (h *chatHost) FlowCanvasBeside(blk *kit.UIBlock) bool {
	beside, _ := h.a.wsCtrl().WorkflowTalk()
	return beside == blk
}

// RenderFlowTries draws how to begin a Workflow under the message box of a chat
// that makes one.
func (h *chatHost) RenderFlowTries(p kit.Palette, blk *kit.UIBlock, talk agentproto.FlowTalk) {
	h.a.workflowsUI().RenderTries(workflowsui.TriesArgs{
		Args:     workflowsui.Args{Theme: kit.Theme(), Palette: p, Tx: h.a.tx()},
		ServerID: normalizeServerID(h.a.gwMgr().ServerIDForDevice(talk.Home)), Project: talk.Project,
		Write: func(words string) { h.a.chatCtrl().WriteTalk(blk, "", words) },
	})
}
