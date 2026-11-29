package main

import (
	"context"
	"encoding/json"
	"github.com/egoist/mygo"
	"kong/internal/ui/kit"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

func (a *app) bindTerminalConn(blockID string, gen uint64, conn *kongrpc.StreamConn, info kongproto.SessionInfo, remote bool) {
	blk, _, stash := a.findTerminalBlock(blockID)
	a.term.mu.Lock()
	v := a.term.views[blockID]
	if blk == nil || v == nil {
		a.term.mu.Unlock()
		_ = conn.Close()
		if blk == nil {
			a.closeTerminalBackendSession(info.ID, remote)
		}
		return
	}
	if blk.TerminalID != "" && blk.TerminalID != info.ID {
		a.term.mu.Unlock()
		_ = conn.Close()
		a.closeTerminalBackendSession(info.ID, remote)
		return
	}
	if stash == nil && v.attachGen != gen {
		a.term.mu.Unlock()
		_ = conn.Close()
		return
	}
	blk.TerminalID = info.ID
	if strings.TrimSpace(info.Cwd) != "" {
		a.setTerminalBlockCwd(blk, info.Cwd)
	}
	if info.ProjectID != "" {
		blk.ProjectID = info.ProjectID
	}
	needSyncAgentSess := blk.AgentSessionID != "" && info.AgentSessionID != blk.AgentSessionID
	if info.AgentSessionID != "" && blk.AgentSessionID == "" {
		blk.AgentSessionID = info.AgentSessionID
	}

	// If this block was parked into a session stash while connect was in flight,
	// save its TerminalID & metadata and drop the client stream with zero background redraws.
	if stash != nil {
		v.terminalID = info.ID
		v.info = info
		v.hasInfo = true
		v.lastBellSeq = info.BellSeq
		v.attaching = false
		v.errMsg = ""
		v.chrome.attachedRemote = remote
		a.term.sessions[info.ID] = info
		a.term.mu.Unlock()
		_ = conn.Close()
		if needSyncAgentSess {
			a.bindTerminalAgentSession(info.ID, blk.AgentSessionID, remote)
		}
		return
	}
	if v.attachGen != gen {
		a.term.mu.Unlock()
		_ = conn.Close()
		return
	}
	a.term.mu.Unlock()

	term, structOpts, err := a.newClientTerminal(blockID, conn, info.ID, remote)
	if err != nil {
		_ = conn.Close()
		v.attaching = false
		v.errMsg = err.Error()
		a.invalidateAllWindows()
		return
	}
	conn.BindTerminal(term)

	a.term.mu.Lock()
	if cur := a.term.views[blockID]; cur == nil || cur.attachGen != gen {
		a.term.mu.Unlock()
		_ = term.Close()
		_ = conn.Close()
		return
	}
	if v.term != nil {
		_ = v.term.Close()
	}
	if v.conn != nil {
		_ = v.conn.Close()
	}
	v.term = term
	a.startPlatformTerminal(blockID, term)
	v.conn = conn
	v.terminalID = info.ID
	v.info = info
	v.hasInfo = true
	v.lastBellSeq = info.BellSeq
	v.attaching = false
	v.errMsg = ""
	v.chrome.attachedRemote = remote
	v.chrome.appliedStruct = structOpts
	a.term.sessions[info.ID] = info
	a.term.mu.Unlock()

	if needSyncAgentSess {
		a.bindTerminalAgentSession(info.ID, blk.AgentSessionID, remote)
	}
	if v.staging.findOpen && strings.TrimSpace(v.staging.findQuery) != "" {
		term.Search(v.staging.findQuery)
	}
	a.invalidateAllWindows()
}

func (a *app) reattachTerminalView(blockID string, v *terminalBlockView) {
	if v == nil {
		return
	}
	if v.term != nil {
		_ = v.term.Close()
		v.term = nil
	}
	if v.conn != nil {
		_ = v.conn.Close()
		v.conn = nil
	}
	v.attaching = false
	v.staging.surfaceSized = false
	if a.layout != nil {
		if blk := a.layout.Blocks[blockID]; blk != nil {
			a.attachTerminalClient(blk, v)
		}
	}
}

func (a *app) clearTerminalBlock(blockID, terminalID string, remote bool) {
	v := a.term.views[blockID]
	if terminalID == "" && v != nil {
		terminalID = v.terminalID
	}
	if terminalID == "" {
		return
	}
	if v != nil && v.conn != nil {
		_ = v.conn.ClearScreen()
	}
	sid, rawID := splitServerEntityID(terminalID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	go func(nodeID, id string) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = a.callServerNode(ctx, nodeID, "terminal.clear", map[string]string{"terminal_id": id}, nil)
	}(sid, rawID)
}

func (a *app) restartTerminalBlock(blockID string) {
	if a.layout == nil {
		return
	}
	blk := a.layout.Blocks[blockID]
	if blk == nil || blk.Kind != blockKindTerminal {
		return
	}
	v := a.term.views[blockID]
	if v == nil {
		v = a.ensureTerminalViewStruct(blockID)
	}
	v.exitApplied = false
	v.errMsg = ""
	v.unreadBell = false
	v.staging.surfaceSized = false

	targetSID := serverIDForBlock(blk)
	cwd := a.terminalLiveCwd(v, blk)
	if cwd == "" {
		cwd, _ = a.activeTerminalContext(blk)
	}
	_, rawTermID := splitServerEntityID(blk.TerminalID)
	params := kongproto.RestartParams{
		TerminalID: rawTermID,
		Cwd:        cwd,
		Command:    a.terminalCreateParamsForServer(targetSID, cwd, blk.ProjectID, blk.AgentSessionID, blk.TerminalCommand).Command,
	}

	if (v.chrome.attachedRemote || targetSID != localServerID) && a.hasControlBackendFor(targetSID) && rawTermID != "" {
		serverGen := a.serverGenFor(targetSID)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var info kongproto.SessionInfo
			_, err := a.callServerNode(ctx, targetSID, "terminal.restart", params, &info)
			qInfo := qualifySingleTerminalInfo(targetSID, info)
			a.agentRunOnMain(func() {
				if a.serverGenFor(targetSID) != serverGen {
					return
				}
				if err != nil {
					v.errMsg = err.Error()
					a.invalidateAllWindows()
					return
				}
				a.applyTerminalMeta(blockID, qInfo)
				v.pendingFocus = true
				a.invalidateAllWindows()
			})
		}()
		return
	}
	blk.TerminalID = ""
	a.reattachTerminalView(blockID, v)
	v.pendingFocus = true
	a.invalidateAllWindows()
}

func (a *app) openTerminalLink(blockID, link string) bool {
	var blk *UIBlock
	if a.layout != nil {
		blk = a.layout.Blocks[blockID]
	}
	v := a.term.views[blockID]
	baseDir := ""
	if v != nil {
		baseDir = a.terminalLiveCwd(v, blk)
	}
	if baseDir == "" && blk != nil {
		baseDir = a.terminalBlockCwd(blk)
	}
	target, ok := kit.ParseFilePreviewTarget(link, baseDir)
	if !ok {
		return false
	}
	a.explorer().OpenFilePreviewFromBlock(blockID, baseDir, target)
	return true
}

func (a *app) applyTerminalTitle(blockID, title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	a.term.mu.Lock()
	v := a.term.views[blockID]
	changed := v != nil && v.info.Title != title
	if v != nil {
		v.info.Title = title
		v.hasInfo = true
	}
	a.term.mu.Unlock()
	if changed {
		a.invalidateAllWindows()
	}
}

func (a *app) applyTerminalMeta(blockID string, info kongproto.SessionInfo) {
	a.term.mu.Lock()
	v := a.term.views[blockID]
	if a.term.sessions == nil {
		a.term.sessions = make(map[string]kongproto.SessionInfo)
	}
	a.term.sessions[info.ID] = info
	if v != nil {
		wasExited := v.hasInfo && v.info.Exited
		v.info = info
		v.hasInfo = true
		if info.Exited && !wasExited {
			a.term.mu.Unlock()
			a.maybeApplyTerminalExitBehavior(blockID, info.ExitCode)
			a.invalidateAllWindows()
			return
		}
		if !info.Exited {
			v.exitApplied = false
		}
	}
	a.term.mu.Unlock()
	if blk, _, _ := a.findTerminalBlock(blockID); blk != nil && strings.TrimSpace(info.Cwd) != "" {
		a.setTerminalBlockCwd(blk, info.Cwd)
	}
	a.invalidateAllWindows()
}

func (a *app) applyTerminalSessionIndex(list []kongproto.SessionInfo) {
	a.term.mu.Lock()
	next := make(map[string]kongproto.SessionInfo, len(list)+len(a.term.sessions))
	for k, existing := range a.term.sessions {
		if strings.HasPrefix(k, "@") {
			next[k] = existing
		}
	}
	for _, info := range list {
		next[info.ID] = info
	}
	a.term.sessions = next
	var liveCwds []struct {
		blockID string
		cwd     string
	}
	for blockID, v := range a.term.views {
		if v == nil || v.terminalID == "" {
			continue
		}
		if info, ok := next[v.terminalID]; ok {
			v.info = info
			v.hasInfo = true
			if strings.TrimSpace(info.Cwd) != "" {
				liveCwds = append(liveCwds, struct {
					blockID string
					cwd     string
				}{blockID: blockID, cwd: info.Cwd})
			}
		}
	}
	a.term.mu.Unlock()
	for _, item := range liveCwds {
		if blk, _, _ := a.findTerminalBlock(item.blockID); blk != nil {
			a.setTerminalBlockCwd(blk, item.cwd)
		}
	}
	a.invalidateAllWindows()
}

func (a *app) isTerminalBlockFocusedAndActive(blockID string) bool {
	if a.layout == nil {
		return false
	}
	win := a.layout.activeWindow()
	if win == nil || win.FocusedBlockID != blockID || a.layout.Blocks[blockID] == nil {
		return false
	}
	if a.win == nil {
		return true
	}
	return mygo.FocusedWindow() == a.win && !a.winLifecycle.windowMinimized
}

func (a *app) focusTerminalBySessionID(terminalID string) {
	if terminalID == "" || a.layout == nil {
		return
	}
	focusInWindows := func() bool {
		for _, w := range a.layout.Windows {
			for _, l := range w.Layers {
				var ids []string
				collectLeafBlockIDs(l.Layout, &ids)
				for _, id := range ids {
					if blk := a.layout.Blocks[id]; blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID {
						a.layout.ActiveWindowID = w.ID
						l.Minimized = false
						w.FocusedBlockID = id
						if v := a.term.views[id]; v != nil {
							v.unreadBell = false
							v.pendingFocus = true
						}
						a.invalidateAllWindows()
						return true
					}
				}
			}
		}
		return false
	}
	if focusInWindows() {
		return
	}
	var agentSessionID string
	var draftChatID, draftProjID string
	for key, st := range a.term.sessionLayouts {
		if st == nil {
			continue
		}
		for _, blk := range st.Blocks {
			if blk != nil && blk.Kind == blockKindTerminal && blk.TerminalID == terminalID {
				if blk.AgentSessionID != "" {
					agentSessionID = blk.AgentSessionID
				} else if rest, ok := strings.CutPrefix(key, "draft:"); ok {
					if parts := strings.SplitN(rest, ":", 2); len(parts) == 2 {
						draftChatID = parts[0]
						draftProjID = parts[1]
					}
				}
				break
			}
		}
		if agentSessionID != "" || draftChatID != "" {
			break
		}
	}
	if agentSessionID == "" {
		a.term.mu.Lock()
		if info, ok := a.term.sessions[terminalID]; ok && info.AgentSessionID != "" {
			agentSessionID = info.AgentSessionID
		}
		a.term.mu.Unlock()
	}
	if agentSessionID != "" {
		a.bindActivePaneToSession(agentSessionID)
		_ = focusInWindows()
		return
	}
	if draftChatID != "" {
		if chatBlk := a.layout.Blocks[draftChatID]; chatBlk != nil && chatBlk.Kind == blockKindAgentChat {
			if win := a.layout.windowContainingBlock(draftChatID); win != nil {
				a.layout.ActiveWindowID = win.ID
			}
			a.switchChatBlockToDraft(chatBlk, draftProjID)
			_ = focusInWindows()
		}
	}
}

func (a *app) handleTerminalEvent(ev kongproto.Event) {
	if ev.TerminalID == "" {
		return
	}
	matchingBlocks := a.matchingTerminalBlockIDs(ev.TerminalID)

	a.term.mu.Lock()
	info := a.term.sessions[ev.TerminalID]
	info.ID = ev.TerminalID
	switch ev.Kind {
	case "title":
		info.Title = ev.Title
	case "cwd":
		info.Cwd = ev.Cwd
	case "bell":
		info.BellSeq++
	case "exited":
		info.Exited = true
		info.ExitCode = ev.ExitCode
	}
	a.term.sessions[ev.TerminalID] = info
	for _, bid := range matchingBlocks {
		if v := a.term.views[bid]; v != nil {
			v.info = info
			v.hasInfo = true
			if ev.Kind == "bell" && !a.isTerminalBlockFocusedAndActive(bid) {
				v.unreadBell = true
			}
		}
	}
	a.term.mu.Unlock()
	if ev.Kind == "cwd" && strings.TrimSpace(ev.Cwd) != "" {
		for _, bid := range matchingBlocks {
			if blk, _, _ := a.findTerminalBlock(bid); blk != nil {
				a.setTerminalBlockCwd(blk, ev.Cwd)
			}
		}
	}

	tx := a.msg()
	sessTitle := strings.TrimSpace(info.Title)
	if sessTitle == "" {
		sessTitle = tx.TerminalPaneTitle()
	}

	switch ev.Kind {
	case "bell":
		if a.prefs.Notifications.Terminal && a.prefs.Notifications.Done.Enabled {
			anyFocused := false
			for _, bid := range matchingBlocks {
				if a.isTerminalBlockFocusedAndActive(bid) {
					anyFocused = true
					break
				}
			}
			if !anyFocused {
				tid := ev.TerminalID
				a.HandleActivity(ActivityEvent{
					ID:          "term-bell-" + tid,
					Title:       sessTitle,
					Body:        tx.TerminalBellNotice(),
					Status:      "done",
					ActionLabel: tx.TerminalOpenAction(),
					OnAction:    func() { a.focusTerminalBySessionID(tid) },
				})
			}
		}
	case "notify":
		if a.prefs.Notifications.Terminal && a.prefs.Notifications.Done.Enabled {
			tid := ev.TerminalID
			title := strings.TrimSpace(ev.Title)
			if title == "" {
				title = sessTitle
			}
			a.HandleActivity(ActivityEvent{
				ID:          "term-notify-" + tid,
				Title:       title,
				Body:        strings.TrimSpace(ev.Body),
				Status:      "done",
				ActionLabel: tx.TerminalOpenAction(),
				OnAction:    func() { a.focusTerminalBySessionID(tid) },
			})
		}
	case "exited":
		for _, bid := range matchingBlocks {
			a.maybeApplyTerminalExitBehavior(bid, ev.ExitCode)
		}
	}
	a.invalidateAllWindows()
}

func (a *app) maybeApplyTerminalExitBehavior(blockID string, exitCode int) {
	v := a.term.views[blockID]
	if v == nil || v.exitApplied {
		return
	}
	shouldClose := false
	switch a.prefs.Terminal.ExitBehavior {
	case "close-always":
		shouldClose = true
	case "close-clean":
		shouldClose = exitCode == 0
	}
	if !shouldClose || a.layout == nil {
		return
	}
	v.exitApplied = true
	if a.layout.Blocks[blockID] != nil {
		if win := a.layout.windowContainingBlock(blockID); win != nil && win.ID == a.layout.ActiveWindowID {
			if a.layout.closeBlock(blockID) {
				a.recordWorkspaceNav()
				a.invalidateAllWindows()
			}
			return
		}
	}
	_, stashKey, stash := a.findTerminalBlock(blockID)
	if stash != nil {
		a.removeStashedPane(stashKey, stash, blockID)
	}
}

func (a *app) onTerminalServerConnected(list []kongproto.SessionInfo) {
	a.applyTerminalSessionIndex(list)
	var toReattach []struct {
		id string
		v  *terminalBlockView
	}
	a.term.mu.Lock()
	for id, v := range a.term.views {
		if v == nil || a.layout == nil {
			continue
		}
		blk := a.layout.Blocks[id]
		if blk == nil || serverIDForBlock(blk) != localServerID {
			continue
		}
		if v.chrome.attachedRemote || v.term == nil {
			toReattach = append(toReattach, struct {
				id string
				v  *terminalBlockView
			}{id: id, v: v})
		}
	}
	a.term.mu.Unlock()
	for _, item := range toReattach {
		a.reattachTerminalView(item.id, item.v)
	}
	a.reconcileServerSessionTerminals(list)
}

func (a *app) onTerminalServerDisconnected() {
	var localViewIDs map[string]bool
	if a.layout != nil {
		localViewIDs = make(map[string]bool)
		for id, blk := range a.layout.Blocks {
			if blk != nil && serverIDForBlock(blk) != localServerID {
				localViewIDs[id] = false
			}
		}
		for _, st := range a.term.sessionLayouts {
			if st == nil {
				continue
			}
			for id, blk := range st.Blocks {
				if blk != nil && serverIDForBlock(blk) != localServerID {
					localViewIDs[id] = false
				}
			}
		}
		for _, hidden := range a.paneMaps.hiddenRightPanels {
			if hidden == nil {
				continue
			}
			for id, blk := range hidden.SubBlocks {
				if blk != nil && serverIDForBlock(blk) != localServerID {
					localViewIDs[id] = false
				}
			}
		}
	}
	a.term.mu.Lock()
	for id, v := range a.term.views {
		if v == nil || !v.chrome.attachedRemote {
			continue
		}
		if keepAlive, found := localViewIDs[id]; found && !keepAlive {
			continue
		}
		v.attachGen++
		v.attaching = false
		if v.term != nil {
			_ = v.term.Close()
			v.term = nil
		}
		if v.conn != nil {
			_ = v.conn.Close()
			v.conn = nil
		}
	}
	a.term.mu.Unlock()
}

func (a *app) handleTerminalServerEvent(evType string, data json.RawMessage) {
	switch evType {
	case "terminal_index_changed":
		var payload struct {
			Terminals []kongproto.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(data, &payload) == nil {
			a.applyTerminalSessionIndex(payload.Terminals)
		}
	case "terminal_event":
		var ev kongproto.Event
		if json.Unmarshal(data, &ev) == nil {
			a.handleTerminalEvent(ev)
		}
	}
}

func formatTerminalShortCwd(cwd string) string {
	return pathfmt.ShortenHome(cwd)
}
