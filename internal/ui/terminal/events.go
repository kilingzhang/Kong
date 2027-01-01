package terminal

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func (c *Controller) bindConn(blockID string, gen uint64, conn *kongrpc.StreamConn, info kongproto.SessionInfo, remote bool) {
	meta, parked, ok := c.host.FindTerminalBlock(blockID)
	c.mu.Lock()
	v := c.views[blockID]
	if !ok || v == nil {
		c.mu.Unlock()
		_ = conn.Close()
		if !ok {
			c.closeBackendSession(info.ID)
		}
		return
	}
	if meta.TerminalID != "" && meta.TerminalID != info.ID {
		c.mu.Unlock()
		_ = conn.Close()
		c.closeBackendSession(info.ID)
		return
	}
	if !parked && v.attachGen != gen {
		c.mu.Unlock()
		_ = conn.Close()
		return
	}
	c.host.SetBlockTerminalID(blockID, info.ID)
	if strings.TrimSpace(info.Cwd) != "" {
		c.host.SetBlockCwd(blockID, info.Cwd)
	}
	if info.ProjectID != "" {
		c.host.SetBlockProjectID(blockID, info.ProjectID)
	}
	needSyncAgentSess := meta.AgentSessionID != "" && info.AgentSessionID != meta.AgentSessionID
	if info.AgentSessionID != "" && meta.AgentSessionID == "" {
		c.host.SetBlockAgentSessionID(blockID, info.AgentSessionID)
	}

	// If this block was parked into a session stash while connect was in flight,
	// save its TerminalID & metadata and drop the client stream with zero background redraws.
	if parked {
		v.TerminalID = info.ID
		v.Info = info
		v.HasInfo = true
		v.lastBellSeq = info.BellSeq
		v.Attaching = false
		v.ErrMsg = ""
		v.chrome.attachedRemote = remote
		c.sessions[info.ID] = info
		c.mu.Unlock()
		_ = conn.Close()
		if needSyncAgentSess {
			c.BindAgentSession(info.ID, meta.AgentSessionID, remote)
		}
		return
	}
	if v.attachGen != gen {
		c.mu.Unlock()
		_ = conn.Close()
		return
	}
	c.mu.Unlock()

	term, structOpts, err := c.newClientTerminal(blockID, conn, info.ID, remote)
	if err != nil {
		_ = conn.Close()
		v.Attaching = false
		v.ErrMsg = err.Error()
		c.host.InvalidateAllWindows()
		return
	}
	conn.BindTerminal(term)

	c.mu.Lock()
	if cur := c.views[blockID]; cur == nil || cur.attachGen != gen {
		c.mu.Unlock()
		_ = term.Close()
		_ = conn.Close()
		return
	}
	if v.Term != nil {
		_ = v.Term.Close()
	}
	if v.Conn != nil {
		_ = v.Conn.Close()
	}
	v.Term = term
	c.startPlatform(blockID, term)
	v.Conn = conn
	c.tellInView(v)
	v.TerminalID = info.ID
	v.Info = info
	v.HasInfo = true
	v.lastBellSeq = info.BellSeq
	v.Attaching = false
	v.ErrMsg = ""
	v.chrome.attachedRemote = remote
	v.chrome.appliedStruct = structOpts
	c.sessions[info.ID] = info
	c.mu.Unlock()

	if needSyncAgentSess {
		c.BindAgentSession(info.ID, meta.AgentSessionID, remote)
	}
	if v.Staging.FindOpen && strings.TrimSpace(v.Staging.FindQuery) != "" {
		term.Search(v.Staging.FindQuery)
	}
	c.host.InvalidateAllWindows()
}

// ReattachView closes existing handles on v and reattaches blockID to its server session.
func (c *Controller) ReattachView(blockID string, v *BlockView) {
	if c == nil || c.host == nil || v == nil {
		return
	}
	if v.Term != nil {
		_ = v.Term.Close()
		v.Term = nil
	}
	if v.Conn != nil {
		_ = v.Conn.Close()
		v.Conn = nil
	}
	v.Attaching = false
	v.Staging.SurfaceSized = false
	if meta, parked, ok := c.host.FindTerminalBlock(blockID); ok && !parked {
		c.AttachClient(meta, v)
	}
}

// ClearBlock clears the active terminal viewport and scrolls backend history.
func (c *Controller) ClearBlock(blockID, terminalID string) {
	if c == nil || c.host == nil {
		return
	}
	v := c.View(blockID)
	if terminalID == "" && v != nil {
		terminalID = v.TerminalID
	}
	if terminalID == "" {
		return
	}
	if v != nil && v.Conn != nil {
		_ = v.Conn.ClearScreen()
	}
	sid, rawID := kit.SplitServerEntityID(terminalID)
	if !c.host.HasControlBackendFor(sid) {
		return
	}
	go func(nodeID, id string) {
		ctx := context.Background()
		_ = c.host.CallServerNode(ctx, nodeID, "terminal.clear", map[string]string{"terminal_id": id}, nil)
	}(sid, rawID)
}

// RestartBlock restarts a remote or local exited terminal session in place.
func (c *Controller) RestartBlock(blockID string) {
	if c == nil || c.host == nil {
		return
	}
	meta, parked, ok := c.host.FindTerminalBlock(blockID)
	if !ok || parked {
		return
	}
	v := c.EnsureView(blockID)
	v.exitApplied = false
	v.ErrMsg = ""
	v.UnreadBell = false
	v.Staging.SurfaceSized = false

	targetSID := kit.NormalizeServerID(meta.ServerID)
	cwd := c.LiveCwd(blockID, meta.Cwd)
	if cwd == "" {
		cwd = c.host.ResolveRestartCwd(blockID)
	}
	_, rawTermID := kit.SplitServerEntityID(meta.TerminalID)
	params := kongproto.RestartParams{
		TerminalID: rawTermID,
		Cwd:        cwd,
		Command:    c.CreateParamsForServer(targetSID, cwd, meta.ProjectID, meta.AgentSessionID, meta.Command).Command,
	}

	if (v.chrome.attachedRemote || targetSID != kit.LocalServerID) && c.host.HasControlBackendFor(targetSID) && rawTermID != "" {
		serverGen := c.host.ServerGenFor(targetSID)
		go func() {
			ctx := context.Background()
			var info kongproto.SessionInfo
			err := c.host.CallServerNode(ctx, targetSID, "terminal.restart", params, &info)
			qInfo := c.host.QualifyTerminalInfo(targetSID, info)
			c.host.RunOnMain(func() {
				if c.host.ServerGenFor(targetSID) != serverGen {
					return
				}
				if err != nil {
					v.ErrMsg = err.Error()
					c.host.InvalidateAllWindows()
					return
				}
				c.applyMeta(blockID, qInfo)
				v.PendingFocus = true
				c.host.InvalidateAllWindows()
			})
		}()
		return
	}
	c.host.SetBlockTerminalID(blockID, "")
	c.ReattachView(blockID, v)
	v.PendingFocus = true
	c.host.InvalidateAllWindows()
}

// OpenLink resolves a clicked file link against blockID's live working
// directory. A web address printed by a terminal on another Mac belongs to
// that Mac, so it opens in the built-in browser there, not in this Mac's.
func (c *Controller) OpenLink(blockID, link string) bool {
	if web, ok := webLink(link); ok {
		if !c.host.IsRemoteBlock(blockID) {
			return false
		}
		meta, _, _ := c.host.FindTerminalBlock(blockID)
		return c.host.OpenInternalBrowserURL(blockID, meta.ServerID, web)
	}
	baseDir, serverID := "", ""
	if meta, _, ok := c.host.FindTerminalBlock(blockID); ok {
		serverID = meta.ServerID
		baseDir = c.LiveCwd(blockID, meta.Cwd)
		if baseDir == "" {
			baseDir = meta.Cwd
		}
	}
	target, ok := kit.ParseFilePreviewTarget(link, baseDir)
	if !ok {
		return false
	}
	target.ServerID = serverID
	c.host.OpenFilePreviewFromBlock(blockID, baseDir, target)
	return true
}

func webLink(link string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Host == "" || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return "", false
	}
	return u.String(), true
}

func (c *Controller) applyTitle(blockID, title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	c.mu.Lock()
	v := c.views[blockID]
	changed := v != nil && v.Info.Title != title
	if v != nil {
		v.Info.Title = title
		v.HasInfo = true
	}
	c.mu.Unlock()
	if changed {
		c.host.InvalidateAllWindows()
	}
}

func (c *Controller) applyMeta(blockID string, info kongproto.SessionInfo) {
	c.mu.Lock()
	v := c.views[blockID]
	if c.sessions == nil {
		c.sessions = make(map[string]kongproto.SessionInfo)
	}
	c.sessions[info.ID] = info
	if v != nil {
		wasExited := v.HasInfo && v.Info.Exited
		v.Info = info
		v.HasInfo = true
		if info.Exited && !wasExited {
			c.mu.Unlock()
			c.maybeApplyExitBehavior(blockID, info.ExitCode)
			c.host.InvalidateAllWindows()
			return
		}
		if !info.Exited {
			v.exitApplied = false
		}
	}
	c.mu.Unlock()
	if strings.TrimSpace(info.Cwd) != "" {
		c.host.SetBlockCwd(blockID, info.Cwd)
	}
	c.host.InvalidateAllWindows()
}

// ownTerminals names the terminals of the connected server as this client knows
// them: their chats can live on other computers.
func (c *Controller) ownTerminals(list []kongproto.SessionInfo) []kongproto.SessionInfo {
	out := make([]kongproto.SessionInfo, len(list))
	for i, info := range list {
		out[i] = c.host.QualifyTerminalInfo(kit.LocalServerID, info)
	}
	return out
}

func (c *Controller) applySessionIndex(list []kongproto.SessionInfo) {
	c.mu.Lock()
	next := make(map[string]kongproto.SessionInfo, len(list)+len(c.sessions))
	for k, existing := range c.sessions {
		if strings.HasPrefix(k, "@") {
			next[k] = existing
		}
	}
	for _, info := range list {
		next[info.ID] = info
	}
	c.sessions = next
	var liveCwds []struct {
		blockID string
		cwd     string
	}
	for blockID, v := range c.views {
		if v == nil || v.TerminalID == "" {
			continue
		}
		if info, ok := next[v.TerminalID]; ok {
			v.Info = info
			v.HasInfo = true
			if strings.TrimSpace(info.Cwd) != "" {
				liveCwds = append(liveCwds, struct {
					blockID string
					cwd     string
				}{blockID: blockID, cwd: info.Cwd})
			}
		}
	}
	c.mu.Unlock()
	for _, item := range liveCwds {
		c.host.SetBlockCwd(item.blockID, item.cwd)
	}
	c.host.InvalidateAllWindows()
}

// ApplyRemoteSessionIndex replaces session metadata cached for remote sid and
// updates matching live terminal block cwds.
func (c *Controller) ApplyRemoteSessionIndex(sid string, qualified []kongproto.SessionInfo) {
	if c == nil || c.host == nil {
		return
	}
	var liveCwds []struct {
		blockID string
		cwd     string
	}
	c.mu.Lock()
	if c.sessions == nil {
		c.sessions = make(map[string]kongproto.SessionInfo)
	}
	prefix := "@" + sid + "/"
	for k := range c.sessions {
		if strings.HasPrefix(k, prefix) {
			delete(c.sessions, k)
		}
	}
	for _, info := range qualified {
		c.sessions[info.ID] = info
	}
	for blockID, v := range c.views {
		if v == nil || !strings.HasPrefix(v.TerminalID, prefix) {
			continue
		}
		if info, ok := c.sessions[v.TerminalID]; ok {
			v.Info = info
			v.HasInfo = true
			if strings.TrimSpace(info.Cwd) != "" {
				liveCwds = append(liveCwds, struct {
					blockID string
					cwd     string
				}{blockID: blockID, cwd: info.Cwd})
			}
		}
	}
	c.mu.Unlock()

	for _, item := range liveCwds {
		c.host.SetBlockCwd(item.blockID, item.cwd)
	}
}

// HandleEvent applies an incoming terminal title, cwd, bell, notify, or exited event.
func (c *Controller) HandleEvent(ev kongproto.Event) {
	if c == nil || c.host == nil || ev.TerminalID == "" {
		return
	}
	matchingBlocks := c.host.MatchingTerminalBlockIDs(ev.TerminalID)

	c.mu.Lock()
	info := c.sessions[ev.TerminalID]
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
	c.sessions[ev.TerminalID] = info
	for _, bid := range matchingBlocks {
		if v := c.views[bid]; v != nil {
			v.Info = info
			v.HasInfo = true
			if ev.Kind == "bell" && !c.host.IsBlockFocusedAndActive(bid) {
				v.UnreadBell = true
			}
		}
	}
	c.mu.Unlock()
	if ev.Kind == "cwd" && strings.TrimSpace(ev.Cwd) != "" {
		for _, bid := range matchingBlocks {
			c.host.SetBlockCwd(bid, ev.Cwd)
		}
	}

	tx := c.host.Tx()
	sessTitle := strings.TrimSpace(info.Title)
	if sessTitle == "" {
		sessTitle = tx.TerminalPaneTitle()
	}

	notif := c.host.NotificationPrefs()
	switch ev.Kind {
	case "bell":
		if notif.Terminal && notif.Done.Enabled {
			anyFocused := false
			for _, bid := range matchingBlocks {
				if c.host.IsBlockFocusedAndActive(bid) {
					anyFocused = true
					break
				}
			}
			if !anyFocused {
				tid := ev.TerminalID
				c.host.HandleActivity(ActivityEvent{
					ID:          "term-bell-" + tid,
					Title:       live.Of(func() string { return sessTitle }),
					Body:        tx.TerminalBellNotice(),
					Status:      "done",
					ActionLabel: tx.TerminalOpenAction(),
					OnAction:    func() { c.host.FocusTerminalBySessionID(tid) },
				})
			}
		}
	case "notify":
		if notif.Terminal && notif.Done.Enabled {
			tid := ev.TerminalID
			title := strings.TrimSpace(ev.Title)
			if title == "" {
				title = sessTitle
			}
			c.host.HandleActivity(ActivityEvent{
				ID:          "term-notify-" + tid,
				Title:       live.Of(func() string { return title }),
				Body:        strings.TrimSpace(ev.Body),
				Status:      "done",
				ActionLabel: tx.TerminalOpenAction(),
				OnAction:    func() { c.host.FocusTerminalBySessionID(tid) },
			})
		}
	case "exited":
		for _, bid := range matchingBlocks {
			c.maybeApplyExitBehavior(bid, ev.ExitCode)
		}
	}
	c.host.InvalidateAllWindows()
}

func (c *Controller) maybeApplyExitBehavior(blockID string, exitCode int) {
	c.mu.Lock()
	v := c.views[blockID]
	if v == nil || v.exitApplied {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	shouldClose := false
	switch c.host.TerminalPrefs().ExitBehavior {
	case "close-always":
		shouldClose = true
	case "close-clean":
		shouldClose = exitCode == 0
	}
	if !shouldClose {
		return
	}
	v.exitApplied = true
	_, parked, ok := c.host.FindTerminalBlock(blockID)
	if !ok {
		return
	}
	if !parked {
		if c.host.CloseBlock(blockID) {
			c.host.RecordWorkspaceNav()
			c.host.InvalidateAllWindows()
		}
		return
	}
	c.host.RemoveStashedPane(blockID)
}

// OnServerConnected syncs session metadata after local server reconnect and
// reattaches live local terminal blocks.
func (c *Controller) OnServerConnected(list []kongproto.SessionInfo) {
	if c == nil || c.host == nil {
		return
	}
	list = c.ownTerminals(list)
	c.applySessionIndex(list)
	var toReattach []struct {
		id string
		v  *BlockView
	}
	c.mu.Lock()
	for id, v := range c.views {
		if v == nil {
			continue
		}
		meta, parked, ok := c.host.FindTerminalBlock(id)
		if !ok || parked || kit.NormalizeServerID(meta.ServerID) != kit.LocalServerID {
			continue
		}
		if v.chrome.attachedRemote || v.Term == nil {
			toReattach = append(toReattach, struct {
				id string
				v  *BlockView
			}{id: id, v: v})
		}
	}
	c.mu.Unlock()
	for _, item := range toReattach {
		c.ReattachView(item.id, item.v)
	}
	c.host.ReconcileServerSessionTerminals(list)
}

// OnServerDisconnected closes client terminal streams attached to the local
// server while leaving remote-node terminals untouched.
func (c *Controller) OnServerDisconnected() {
	if c == nil || c.host == nil {
		return
	}
	c.mu.Lock()
	for id, v := range c.views {
		if v == nil || !v.chrome.attachedRemote {
			continue
		}
		if c.host.IsRemoteBlock(id) {
			continue
		}
		v.attachGen++
		v.Attaching = false
		if v.Term != nil {
			_ = v.Term.Close()
			v.Term = nil
		}
		if v.Conn != nil {
			_ = v.Conn.Close()
			v.Conn = nil
		}
	}
	c.mu.Unlock()
}

// HandleServerEvent decodes terminal_index_changed and terminal_event payloads.
func (c *Controller) HandleServerEvent(evType string, data json.RawMessage) {
	if c == nil {
		return
	}
	switch evType {
	case "terminal_index_changed":
		var payload struct {
			Terminals []kongproto.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(data, &payload) == nil {
			c.applySessionIndex(c.ownTerminals(payload.Terminals))
		}
	case "terminal_event":
		var ev kongproto.Event
		if json.Unmarshal(data, &ev) == nil {
			c.HandleEvent(ev)
		}
	}
}
