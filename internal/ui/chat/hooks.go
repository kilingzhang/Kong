package chat

import (
	"context"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type agentHooksRPCRequest struct {
	serverID      string
	engine        string
	rawSessionID  string
	cwd           string
	threadID      string
	method        string
	targets       []agentproto.HookTrustTarget
	all           bool
	toggleKey     string
	toggleEnabled bool
	isList        bool
}

func (r agentHooksRPCRequest) targetKey() string {
	return agentHooksCacheKey(r.serverID, r.engine, r.cwd)
}

func (a *Controller) ensureHooksTargetState(key string, serverGen uint64) *agentchat.HooksTargetState {
	if a.State.StatCaches.HooksByTarget == nil {
		a.State.StatCaches.HooksByTarget = make(map[string]*agentchat.HooksTargetState)
	}
	st := a.State.StatCaches.HooksByTarget[key]
	if st == nil {
		st = &agentchat.HooksTargetState{ServerGen: serverGen}
		a.State.StatCaches.HooksByTarget[key] = st
		return st
	}
	if st.ServerGen != serverGen {
		st.ServerGen = serverGen
		st.Loaded = false
		st.Loading = false
		st.Mutating = false
		st.Err = ""
		st.Result = agentproto.HooksListResult{}
	}
	return st
}

func (a *Controller) agentBlockHooksTarget(blk *kit.UIBlock, pv *PaneView) (sid, engine, rawSessionID, cwd, threadID string) {
	sid = gateway.LocalServerID
	if blk == nil {
		return sid, agentproto.EngineCodex, "", "", ""
	}
	sid = a.Host.BlockWorkspaceServerID(blk)
	if proj, ok := a.AgentPaneProject(blk); ok {
		if psid, _ := kit.SplitServerEntityID(proj.ID); psid != "" {
			sid = psid
		}
		cwd = strings.TrimSpace(proj.RootPath)
	}
	sid = pathfmt.NormalizeServerID(sid)
	engine = a.effectivePaneEngine(blk, pv)
	if blk.SessionID != "" {
		// The agent runs where the chat is, which can be another computer than
		// the one with the project.
		sid, rawSessionID = kit.SplitServerEntityID(blk.SessionID)
		sid = pathfmt.NormalizeServerID(sid)
		if sess, ok := a.AgentFindSession(blk.SessionID); ok {
			if engine != "" {
				threadID = strings.TrimSpace(sess.NativeThreadIDForEngine(engine))
			}
			if threadID == "" && (engine == "" || strings.EqualFold(engine, sess.ActiveEngine())) {
				threadID = strings.TrimSpace(sess.ActiveNativeThreadID())
			}
			if wt := strings.TrimSpace(sess.WorktreePath); wt != "" {
				cwd = wt
			} else if cwd == "" && sess.ProjectID != "" {
				if proj, ok := a.AgentFindProject(sess.ProjectID); ok {
					cwd = strings.TrimSpace(proj.RootPath)
				}
			}
		}
	}
	return sid, engine, rawSessionID, cwd, threadID
}

func (a *Controller) agentBlockSupportsHooks(blockID string) bool {
	if a == nil || a.Host == nil || strings.TrimSpace(blockID) == "" {
		return false
	}
	wl := a.Host.EnsureLayout()
	if wl == nil {
		return false
	}
	blk := wl.Blocks[blockID]
	if blk == nil {
		return false
	}
	pv := a.State.Panes[blockID]
	return a.paneSupports(blk, pv, a.effectivePaneEngine(blk, pv), a.Host.SupportsHooksForServer)
}

func agentHooksCacheKey(sid, engine, cwd string) string {
	return pathfmt.NormalizeServerID(sid) + "\x00" + agentproto.NormalizeEngine(engine) + "\x00" + strings.TrimSpace(cwd)
}

func (a *Controller) AgentOpenHooksPopover(blk *kit.UIBlock, pv *PaneView) {
	if a == nil || blk == nil || pv == nil {
		return
	}
	pv.ReqDeck.ReviewPopoverOpen = false
	pv.ReqDeck.ContextPopoverOpen = false
	pv.ReqDeck.CreationPopoverOpen = false
	pv.ReqDeck.HooksPopoverOpen = true
	a.agentRefreshHooksForPane(blk, pv)
}

// AgentOpenHooksPopoverForBlock opens the composer /hooks popover for blockID.
func (a *Controller) AgentOpenHooksPopoverForBlock(blockID string) {
	if a == nil || a.Host == nil || strings.TrimSpace(blockID) == "" {
		return
	}
	wl := a.Host.EnsureLayout()
	if wl == nil {
		return
	}
	blk := wl.Blocks[blockID]
	if blk == nil {
		return
	}
	pv := a.State.EnsurePaneView(blockID)
	a.AgentOpenHooksPopover(blk, pv)
	a.Host.InvalidateAllWindows()
}

func (a *Controller) agentRefreshHooksForPane(blk *kit.UIBlock, pv *PaneView) {
	if a == nil || blk == nil {
		return
	}
	sid, engine, rawSessionID, cwd, threadID := a.agentBlockHooksTarget(blk, pv)
	a.agentRunHooksRPC(agentHooksRPCRequest{
		serverID:     sid,
		engine:       engine,
		rawSessionID: rawSessionID,
		cwd:          cwd,
		threadID:     threadID,
		method:       "provider.hooks.list",
		isList:       true,
	})
}

func (a *Controller) agentRunHooksRPC(req agentHooksRPCRequest) {
	if a == nil || a.gwMgr == nil {
		return
	}
	key := req.targetKey()
	gen := a.gwMgr.ServerGenFor(req.serverID)
	st := a.ensureHooksTargetState(key, gen)
	if (req.isList && st.Loading) || (!req.isList && st.Mutating) {
		return
	}
	if req.isList {
		st.Loading = true
	} else {
		st.Mutating = true
	}
	st.Err = ""
	a.Host.InvalidateAllWindows()

	if !a.gwMgr.HasControlBackendFor(req.serverID) {
		if req.isList {
			st.Loading = false
		} else {
			st.Mutating = false
		}
		st.Err = a.Host.Tx().ServerDisconnected()
		a.Host.InvalidateAllWindows()
		return
	}

	payload := map[string]any{
		"driver":     req.engine,
		"session_id": req.rawSessionID,
		"thread_id":  req.threadID,
	}
	if cwd := strings.TrimSpace(req.cwd); cwd != "" {
		payload["cwds"] = []string{cwd}
	}
	switch req.method {
	case "provider.hooks.trust":
		payload["targets"] = req.targets
		payload["all"] = req.all
	case "provider.hooks.set_enabled":
		payload["key"] = req.toggleKey
		payload["enabled"] = req.toggleEnabled
	}

	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentproto.HooksListResult
		err := a.gwMgr.CallServerNode(ctx, req.serverID, req.method, payload, &res)
		a.Host.RunOnCodexBinaryMain(func() {
			if a.gwMgr.ServerGenFor(req.serverID) != gen {
				return
			}
			cur := a.ensureHooksTargetState(key, gen)
			if req.isList {
				cur.Loading = false
			} else {
				cur.Mutating = false
			}
			if err != nil {
				cur.Err = err.Error()
				a.Host.InvalidateAllWindows()
				return
			}
			cur.Loaded = true
			cur.Err = ""
			cur.Result = res
			cur.UpdatedAt = time.Now()
			a.Host.InvalidateAllWindows()
		})
	})
}
