package main

import (
	"context"
	"iter"
	chat "kong/internal/ui/chat"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	sidebarui "kong/internal/ui/chat/sidebar"
	"kong/internal/ui/kit"
	roomui "kong/internal/ui/room"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
)

func (a *app) sidebarUI() *sidebarui.Controller {
	if a.subsystems.sidebar == nil {
		a.subsystems.sidebar = sidebarui.New(&sidebarHost{a: a}, &a.chatCtrl().State.SidebarSearch, &a.chatCtrl().State.SidebarShelves, &a.chatCtrl().State.PaletteNav.PaletteState, &a.chatCtrl().State.SearchQuery)
	}
	return a.subsystems.sidebar
}

type sidebarHost struct {
	a *app
}

func (h *sidebarHost) Tx(c *ui.Context) locales.Messages    { return h.a.tx(c) }
func (h *sidebarHost) EffectiveLocale(c *ui.Context) string { return h.a.effectiveLocale(c) }
func (h *sidebarHost) IsDesktopPlatform() bool              { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *sidebarHost) UseTouchUI(c *ui.Context) bool        { return h.a.wsCtrl().UseTouchUI(c) }
func (h *sidebarHost) UsesPhoneSessionRoot() bool           { return h.a.wsCtrl().UsesPhoneSessionRoot() }
func (h *sidebarHost) PhoneBottomDockActive() bool          { return h.a.wsCtrl().UsesPhoneSessionRoot() }
func (h *sidebarHost) PhoneWorkspace() bool                 { return h.a.wsCtrl().NavA.PhoneWorkspace }
func (h *sidebarHost) TouchControlSize(c *ui.Context, d float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, d)
}
func (h *sidebarHost) TouchHapticLight(c *ui.Context)     { h.a.wsCtrl().TouchHapticLight(c) }
func (h *sidebarHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *sidebarHost) Material() int                      { return h.a.material }
func (h *sidebarHost) SetMaterial(m int)                  { h.a.material = m }
func (h *sidebarHost) Motion() int                        { return h.a.motion }
func (h *sidebarHost) Viewport() kit.ViewportProfile      { return h.a.viewport }
func (h *sidebarHost) EffectiveSidebarWidth(winW float32) float32 {
	return h.a.wsCtrl().EffectiveSidebarWidth(winW)
}
func (h *sidebarHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}
func (h *sidebarHost) RuntimeReady() bool              { return h.a.winLifecycle.runtimeReady }
func (h *sidebarHost) CompactSidebarOpen() bool        { return h.a.wsCtrl().NavA.CompactSidebarOpen }
func (h *sidebarHost) SetCompactSidebarOpen(open bool) { h.a.wsCtrl().NavA.CompactSidebarOpen = open }
func (h *sidebarHost) SetPreferencesScheme(scheme int) { h.a.prefs.Interface.Scheme = scheme }
func (h *sidebarHost) PreferencesChanged()             { h.a.preferencesChanged() }

func (h *sidebarHost) IndexRevision() uint64      { return h.a.chatCtrl().State.Index.Revision }
func (h *sidebarHost) IndexMutationSeq() uint64   { return h.a.chatCtrl().IndexMutationSeq() }
func (h *sidebarHost) GatewayStateRev() uint64    { return h.a.chatCtrl().GatewayStateRev() }
func (h *sidebarHost) PendingRequestsRev() uint64 { return h.a.chatCtrl().PendingRequestsRev() }
func (h *sidebarHost) IndexProjects() []agentproto.Project {
	return h.a.chatCtrl().State.Index.Projects
}
func (h *sidebarHost) IndexSessions() []agentproto.Session {
	return h.a.chatCtrl().AgentVisibleSessions()
}
func (h *sidebarHost) SessionRows() *agentproto.SessionRows { return h.a.chatCtrl().AgentSessionRows() }
func (h *sidebarHost) IndexArchivedSessions() []agentproto.Session {
	return h.a.chatCtrl().AgentVisibleArchivedSessions()
}
func (h *sidebarHost) ConfirmedOfflineRemoteHostsHash() uint64 {
	return h.a.gwMgr().ConfirmedOfflineRemoteHostsHash()
}
func (h *sidebarHost) FindProject(id string) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentFindProject(id)
}
func (h *sidebarHost) FindSession(id string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSession(id)
}
func (h *sidebarHost) UserProjects() []agentproto.Project { return h.a.chatCtrl().AgentUserProjects() }
func (h *sidebarHost) CreationModeEnabled() bool          { return h.a.creationModeEnabled() }
func (h *sidebarHost) FilteredProjects(q string) []agentproto.Project {
	return h.a.chatCtrl().AgentFilteredProjects(q)
}
func (h *sidebarHost) ScopedFilterProjects() []agentproto.Project {
	return h.a.chatCtrl().AgentScopedFilterProjects()
}
func (h *sidebarHost) MatchingSessions(q string) []agentproto.Session {
	return h.a.chatCtrl().AgentMatchingSessions(q)
}
func (h *sidebarHost) SessionMatchesQuery(sess agentproto.Session, proj agentproto.Project, q string) bool {
	return h.a.chatCtrl().AgentSessionMatchesQuery(sess, proj, q)
}
func (h *sidebarHost) SessionSearchScope() agentproto.SessionSearchScope {
	return h.a.chatCtrl().AgentSessionSearchScope()
}
func (h *sidebarHost) CycleSessionSearchScope(query string, composing bool) agentproto.SessionSearchScope {
	return h.a.chatCtrl().AgentCycleSessionSearchScope(query, composing)
}
func (h *sidebarHost) SessionSearchOpenedBy() string {
	return h.a.chatCtrl().AgentSessionSearchOpenedBy()
}
func (h *sidebarHost) CycleSessionSearchOpenedBy(query string) string {
	return h.a.chatCtrl().AgentCycleSessionSearchOpenedBy(query)
}
func (h *sidebarHost) SearchedSessions(archived bool) iter.Seq[*agentproto.Session] {
	return h.a.chatCtrl().AgentSearchedSessions(archived)
}
func (h *sidebarHost) SessionOwnerName(tx locales.Messages, sess agentproto.Session) string {
	return h.a.chatCtrl().AgentSessionOwnerName(tx, sess)
}
func (h *sidebarHost) SessionSearchSemanticEnabled() bool {
	return h.a.chatCtrl().AgentSessionSearchSemanticEnabled()
}
func (h *sidebarHost) SessionSearchSemanticAvailable() bool {
	return h.a.chatCtrl().AgentSessionSearchSemanticAvailable()
}
func (h *sidebarHost) ToggleSessionSearchSemantic(query string) bool {
	return h.a.chatCtrl().AgentToggleSessionSearchSemantic(query)
}
func (h *sidebarHost) SessionSearchQueryChanged(query string, composing bool) {
	h.a.chatCtrl().AgentSessionSearchQueryChanged(query, composing)
}
func (h *sidebarHost) SessionSearchWarmUp() {
	h.a.chatCtrl().AgentSessionSearchWarmUp()
}
func (h *sidebarHost) SessionSearchHit(query, sessionID string) (agentproto.SessionSearchHit, bool) {
	return h.a.chatCtrl().AgentSessionSearchHit(query, sessionID)
}
func (h *sidebarHost) SessionSearchSessions(query string) []agentproto.Session {
	return h.a.chatCtrl().AgentSessionSearchSessions(query)
}
func (h *sidebarHost) SessionSearchRev() uint64 {
	return h.a.chatCtrl().AgentSessionSearchRev()
}
func (h *sidebarHost) SessionSearchBusy() bool {
	return h.a.chatCtrl().AgentSessionSearchBusy()
}
func (h *sidebarHost) SessionSearchNotice() string {
	return h.a.chatCtrl().AgentSessionSearchNotice()
}
func (h *sidebarHost) IsMachineInScope(sid string) bool {
	return h.a.chatCtrl().AgentIsMachineInScope(sid)
}
func (h *sidebarHost) IsSessionInScope(sess agentproto.Session) bool {
	return h.a.chatCtrl().AgentIsSessionInScope(sess)
}
func (h *sidebarHost) SingleMachineFilterID() string {
	return h.a.chatCtrl().AgentSingleMachineFilterID()
}
func (h *sidebarHost) ClearMachineFilter()            { h.a.chatCtrl().AgentClearMachineFilter() }
func (h *sidebarHost) ToggleMachineFilter(sid string) { h.a.chatCtrl().AgentToggleMachineFilter(sid) }
func (h *sidebarHost) ClearProjectFilter()            { h.a.chatCtrl().AgentClearProjectFilter() }
func (h *sidebarHost) ToggleProjectFilter(pid string) { h.a.chatCtrl().AgentToggleProjectFilter(pid) }
func (h *sidebarHost) SetSingleProjectFilter(pid string) {
	h.a.chatCtrl().AgentSetSingleProjectFilter(pid)
}
func (h *sidebarHost) ClearSidebarFilters() { h.a.chatCtrl().AgentClearSidebarFilters() }
func (h *sidebarHost) PinnedSessionMoveBounds(id string) (bool, bool) {
	return h.a.chatCtrl().AgentPinnedSessionMoveBounds(id)
}
func (h *sidebarHost) CachedGitBranchForProject(p agentproto.Project) (string, bool) {
	return h.a.chatCtrl().AgentCachedGitBranchForProject(p)
}
func (h *sidebarHost) ActiveGitBranchForProject(p agentproto.Project) (string, bool) {
	return h.a.chatCtrl().AgentGitBranchForProject(p)
}
func (h *sidebarHost) GitBranchCacheRev() uint64 {
	return h.a.chatCtrl().GitBranchCacheRev()
}
func (h *sidebarHost) SyncPending(c *ui.Context, projectID string) bool {
	return h.a.chatCtrl().AgentPendingOpActive(c, chat.AgentPendingOpKey(chat.AgentPendingSync, projectID))
}
func (h *sidebarHost) EngineDisplayLabel(tx locales.Messages, engine string) string {
	return h.a.settingsCtrl().EngineDisplayLabel(tx, engine)
}
func (h *sidebarHost) EffectiveSessionEngine(sess agentproto.Session) string {
	return h.a.chatCtrl().AgentSessionEffectiveEngine(sess)
}
func (h *sidebarHost) SessionSelectionDisplay(tx locales.Messages, sess agentproto.Session) sidebarui.SessionSelectionDisplay {
	return h.a.chatCtrl().AgentSessionSelectionDisplay(tx, sess)
}
func (h *sidebarHost) SessionTitleText(title string) string { return chat.AgentSessionTitleText(title) }
func (h *sidebarHost) TitleRegenBlockedReason(tx locales.Messages, sess agentproto.Session) string {
	return chat.AgentTitleRegenBlockedReason(tx, sess)
}
func (h *sidebarHost) IsUntouchedEmptySession(s agentproto.Session) bool {
	return chat.IsUntouchedEmptySession(s)
}
func (h *sidebarHost) SessionCopyID(s agentproto.Session) string { return agentSessionCopyID(s) }
func (h *sidebarHost) FormatTurnStallText(tx locales.Messages, now time.Time, stall *agentproto.SessionStallState) string {
	return chat.FormatAgentTurnStallText(tx, now, stall)
}
func (h *sidebarHost) BuildSessionReference(sess agentproto.Session, projectName string) any {
	return h.a.chatCtrl().BuildAgentSessionReference(sess, projectName)
}
func (h *sidebarHost) ResolveSessionDragTarget(rawID, serverOrHostID string) string {
	return h.a.chatCtrl().ResolveAgentSessionReferenceTarget(&chat.AgentSessionReference{
		SessionID: rawID,
		ServerID:  serverOrHostID,
	})
}
func (h *sidebarHost) SidebarSessionGroups() map[string]string {
	return h.a.chatCtrl().AgentSidebarSessionGroups()
}
func (h *sidebarHost) SetSidebarSessionGroup(childID, parentID string) {
	h.a.chatCtrl().AgentSetSessionSidebarGroup(childID, parentID)
}
func (h *sidebarHost) SessionViewInfo(sessionID string) sidebarui.SessionViewInfo {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return sidebarui.SessionViewInfo{}
	}
	approvals := 0
	for _, req := range sv.PendingRequests {
		if !agentproto.PendingRequestIsUserInput(req) {
			approvals++
		}
	}
	return sidebarui.SessionViewInfo{
		PendingRequests:  len(sv.PendingRequests),
		PendingApprovals: approvals,
		Goal:             sv.Goal,
	}
}
func (h *sidebarHost) SessionPreviewInfo(sessionID string) sidebarui.SessionPreview {
	return h.a.chatCtrl().AgentSessionPreviewInfo(sessionID)
}
func (h *sidebarHost) RenderSessionPreviewMarkdown(c *ui.Context, t *ui.Theme, sess agentproto.Session, src string, maxLines int, textColor ui.Color) ui.Element {
	return h.a.chatCtrl().AgentPreviewMarkdown(c, t, sess, src, maxLines, textColor)
}
func (h *sidebarHost) RenderSessionTitleMarkdown(c *ui.Context, opts sidebarui.SessionTitleMarkdownOpts) ui.Element {
	return h.a.chatCtrl().AgentSessionTitleMarkdown(c, chat.AgentSessionTitleMarkdownOpts{
		Theme: opts.Theme, Session: opts.Session, Source: opts.Source,
		FontSize: opts.FontSize, FontWeight: opts.FontWeight,
		MaxLines: opts.MaxLines, TextColor: opts.TextColor,
	})
}

func (h *sidebarHost) HasRemoteHosts() bool          { return h.a.gwMgr().HasRemoteHosts() }
func (h *sidebarHost) HasIngressGatewayTarget() bool { return h.a.gwMgr().HasIngressGatewayTarget() }
func (h *sidebarHost) IngressPresenceState() kongproto.NodePresenceState {
	h.a.gw.Mu.RLock()
	defer h.a.gw.Mu.RUnlock()
	return h.a.gw.IngressPresence.State
}
func (h *sidebarHost) LocalServerConnected() bool         { return h.a.server.Connected }
func (h *sidebarHost) LocalServerConnecting() bool        { return h.a.server.Connecting }
func (h *sidebarHost) ServerLabel(serverID string) string { return h.a.gwMgr().ServerLabel(serverID) }
func (h *sidebarHost) DeviceSummary(tx locales.Messages, p kit.Palette, serverID string) (kit.DeviceSummary, bool) {
	return h.a.subsystems.devices.Summary(tx, p, serverID)
}

func (h *sidebarHost) IsRemoteHostConfirmedOffline(sid string) bool {
	return h.a.gwMgr().IsRemoteHostConfirmedOffline(sid)
}
func (h *sidebarHost) RemoteHosts() []sidebarui.RemoteHostInfo {
	snaps := h.a.gwMgr().RemoteHostsSnapshot()
	out := make([]sidebarui.RemoteHostInfo, len(snaps))
	for i, rec := range snaps {
		conn, _ := h.a.gwMgr().RemoteConnSnapshot(rec.ID)
		out[i] = sidebarui.RemoteHostInfo{
			ID:               rec.ID,
			Label:            kit.HostRecordDisplayLabel(rec),
			Disabled:         rec.Disabled,
			Connected:        conn.Connected,
			Connecting:       conn.Connecting,
			PresenceState:    conn.Presence.State,
			ConfirmedOffline: h.a.gwMgr().IsRemoteHostConfirmedOffline(rec.ID),
		}
	}
	return out
}

func (h *sidebarHost) SidebarRooms() []sidebarui.RoomRow {
	entries := h.a.rooms().Shown()
	if len(entries) == 0 {
		return nil
	}
	out := make([]sidebarui.RoomRow, 0, len(entries))
	for _, e := range entries {
		if e.Bot != "" {
			continue // a bot's room shows only in its chat (docs/specs/hive.md 7.6)
		}
		if e.Home == "" {
			continue
		}
		tx := h.a.msg()
		r := sidebarui.RoomRow{Key: e.Key, Home: e.Home, Title: e.Title, ProjectID: e.ProjectID, State: e.State,
			Done: e.DoneCount(), Total: len(e.Tasks), ChangedMs: e.ChangedMs,
			Waiting: h.a.roomUI().NeedsYou(e, tx), Status: h.a.roomUI().SidebarStatus(e, tx)}
		r.Busy, r.BusySinceMs = h.a.roomBusy(e)
		r.Looks = roomui.Looks(e)
		out = append(out, r)
	}
	return out
}
func (h *sidebarHost) OpenRoom(roomKey string) { h.a.openRoom(roomKey) }
func (h *sidebarHost) DeleteRoom(roomKey string) {
	h.a.openRoom(roomKey)
	h.a.roomUI().AskDelete(roomKey)
}
func (h *sidebarHost) EndRoom(roomKey string) {
	h.a.openRoom(roomKey)
	h.a.roomUI().AskEnd(roomKey)
}
func (h *sidebarHost) RoomsRev() uint64 { return h.a.rooms().Rev() }
func (h *sidebarHost) ActiveSidebarSessionID() string {
	if h.a.wsCtrl().UsesPhoneSessionRoot() {
		return ""
	}
	return h.a.chatCtrl().ActiveSidebarSessionID(h.a.wsCtrl().EnsureLayout())
}

func (h *sidebarHost) PaletteCacheKey() (windowCount, blockCount int, activeWinID, activeBlkID, activeSessID string) {
	wl := h.a.wsCtrl().EnsureLayout()
	if h.a.wsCtrl().UsesPhoneSessionRoot() && h.a.wsCtrl().NavA.PhoneOnSessionList {
		return len(wl.SessionWindows()), len(wl.Blocks), wl.ActiveWindowID, "", ""
	}
	win := wl.ActiveWindow()
	if win != nil {
		activeBlkID = win.FocusedBlockID
		if blk := wl.Blocks[activeBlkID]; blk != nil {
			if blk.Kind == blockKindAgentChat && blk.SessionID != "" {
				activeSessID = blk.SessionID
			} else if blk.AgentSessionID != "" {
				activeSessID = blk.AgentSessionID
			} else if chatBlk := h.a.chatCtrl().PrimaryChatBlockInWindow(win); chatBlk != nil {
				activeSessID = chatBlk.SessionID
			}
		}
	}
	return len(wl.SessionWindows()), len(wl.Blocks), wl.ActiveWindowID, activeBlkID, activeSessID
}

func (h *sidebarHost) PaletteWorkspaceState() sidebarui.PaletteWorkspaceState {
	wl := h.a.wsCtrl().EnsureLayout()
	tx := h.a.msg()
	ws := sidebarui.PaletteWorkspaceState{
		WindowCount:    len(wl.SessionWindows()),
		BlockCount:     len(wl.Blocks),
		ActiveWindowID: wl.ActiveWindowID,
	}
	phoneHome := h.a.wsCtrl().UsesPhoneSessionRoot() && h.a.wsCtrl().NavA.PhoneOnSessionList
	if !phoneHome {
		if win := wl.ActiveWindow(); win != nil {
			ws.ActiveBlockID = win.FocusedBlockID
			if blk := wl.Blocks[ws.ActiveBlockID]; blk != nil {
				if blk.Kind == blockKindAgentChat && blk.SessionID != "" {
					ws.ActiveSession, ws.HasActiveSession = h.a.chatCtrl().AgentFindSession(blk.SessionID)
				} else if blk.AgentSessionID != "" {
					ws.ActiveSession, ws.HasActiveSession = h.a.chatCtrl().AgentFindSession(blk.AgentSessionID)
				} else if chatBlk := h.a.chatCtrl().PrimaryChatBlockInWindow(win); chatBlk != nil && chatBlk.SessionID != "" {
					ws.ActiveSession, ws.HasActiveSession = h.a.chatCtrl().AgentFindSession(chatBlk.SessionID)
				}
			}
			if ws.ActiveBlockID != "" {
				if chatBlk := h.a.wsCtrl().ResolveWorkspaceChatBlock(win, ws.ActiveBlockID); chatBlk != nil {
					_, root, _, hasProj := h.a.wsCtrl().AgentBlockEffectiveServerAndRoot(chatBlk)
					remoteLabel := ""
					if hostRec, ok := h.a.remoteDesktop().SessionHost(chatBlk.ID); ok {
						remoteLabel = kit.HostRecordDisplayLabel(hostRec)
					}
					canSideChat := false
					if chatBlk.SessionID != "" {
						canSideChat = h.a.companion().SideChatDisabledReason(tx, chatBlk.ID) == ""
					}
					ws.ActiveChat = &sidebarui.PaletteChatBlockInfo{
						BlockID:           chatBlk.ID,
						SessionID:         chatBlk.SessionID,
						HasProjectRoot:    hasProj && root != "",
						RemoteDesktopHost: remoteLabel,
						CanStartSideChat:  canSideChat,
					}
				}
			}
		}
		if activeTermBlk, _ := h.a.activeTerminalBlock(); activeTermBlk != nil {
			ws.ActiveTermBlkID = activeTermBlk.ID
			ws.ActiveTerminalID = activeTermBlk.TerminalID
		}
	}
	seenTerm := make(map[string]bool)
	addTerm := func(bid string, blk *UIBlock, win *WorkspaceWindow, stashKey string) {
		if blk == nil || blk.Kind != blockKindTerminal || seenTerm[bid] {
			return
		}
		seenTerm[bid] = true
		exited := false
		if v := h.a.term.View(bid); v != nil && v.HasInfo && v.Info.Exited {
			exited = true
		}
		winID := ""
		if win != nil {
			winID = win.ID
		}
		ws.Terminals = append(ws.Terminals, sidebarui.TerminalEntry{
			WindowID:         winID,
			BlockID:          bid,
			TerminalID:       blk.TerminalID,
			AgentSessionID:   blk.AgentSessionID,
			ProjectID:        blk.ProjectID,
			DraftChatBlockID: blk.DraftChatBlockID,
			StashKey:         stashKey,
			Title:            h.a.term.BlockTitle(tx, h.a.terminalBlockMeta(blk)),
			LiveCwd:          h.a.term.LiveCwd(bid, h.a.terminalBlockCwd(blk)),
			Exited:           exited,
			Active:           win != nil && win.ID == wl.ActiveWindowID && bid == ws.ActiveBlockID,
		})
	}
	for _, w := range wl.Windows {
		for _, layer := range w.Layers {
			var ids []string
			kit.CollectLeafBlockIDs(layer.Layout, &ids)
			for _, bid := range ids {
				addTerm(bid, wl.Blocks[bid], w, "")
			}
		}
	}
	for sKey, st := range h.a.wsCtrl().SessionLayouts {
		if st == nil {
			continue
		}
		for bid, blk := range st.Blocks {
			addTerm(bid, blk, nil, sKey)
		}
	}
	for _, wb := range h.a.wsCtrl().Workbenches {
		if wb == nil || wb.Layout == nil {
			continue
		}
		for bid, blk := range wb.Layout.Blocks {
			addTerm(bid, blk, nil, "")
		}
	}
	for _, parked := range h.a.wsCtrl().ParkedPrimaryChats {
		if parked == nil {
			continue
		}
		for bid, blk := range parked.Blocks {
			addTerm(bid, blk, nil, "")
		}
	}
	return ws
}

func (h *sidebarHost) SplitFocusedBlock(blockID, direction string) {
	wl := h.a.wsCtrl().EnsureLayout()
	if wl.Side() != "" {
		return
	}
	newID := wl.SplitBlock(blockID, direction, blockKindAgentChat)
	if newID != "" {
		if win := wl.ActiveWindow(); win != nil {
			win.FocusedBlockID = newID
		}
		h.a.chatCtrl().RecordWorkspaceNav()
	}
}
func (h *sidebarHost) SwapWithNextBlock(blockID string) {
	h.a.wsCtrl().EnsureLayout().SwapWithNext(blockID)
}
func (h *sidebarHost) FocusTerminalBlock(te sidebarui.TerminalEntry) {
	wl := h.a.wsCtrl().EnsureLayout()
	if te.WindowID != "" {
		for _, w := range wl.Windows {
			if w.ID != te.WindowID {
				continue
			}
			wl.ActiveWindowID = w.ID
			for _, l := range w.Layers {
				var lids []string
				kit.CollectLeafBlockIDs(l.Layout, &lids)
				for _, id := range lids {
					if id == te.BlockID {
						l.Minimized = false
						break
					}
				}
			}
			w.FocusedBlockID = te.BlockID
			h.a.term.MarkPendingFocus(te.BlockID, true)
			h.a.chatCtrl().RecordWorkspaceNav()
			if h.a.wsCtrl().UsesPhoneSessionRoot() {
				h.a.wsCtrl().EnterPhoneThreadView()
			}
			return
		}
	}
	if te.TerminalID != "" {
		h.a.focusTerminalBySessionID(te.TerminalID)
		if h.a.wsCtrl().UsesPhoneSessionRoot() {
			h.a.wsCtrl().EnterPhoneThreadView()
		}
		return
	}
	if te.AgentSessionID != "" {
		h.a.chatCtrl().BindActivePaneToSession(te.AgentSessionID)
	} else if te.StashKey != "" {
		if rest, ok := cutPrefix(te.StashKey, "draft:"); ok {
			if parts := splitN2(rest, ":"); len(parts) == 2 {
				cid := te.DraftChatBlockID
				if cid == "" {
					cid = parts[0]
				}
				if chatBlk := wl.Blocks[cid]; chatBlk != nil && chatBlk.Kind == blockKindAgentChat {
					if cw := wl.WindowContainingBlock(cid); cw != nil {
						wl.ActiveWindowID = cw.ID
					}
					h.a.chatCtrl().SwitchChatBlockToDraft(chatBlk, parts[1])
				}
			}
		}
	}
	if w := wl.WindowContainingBlock(te.BlockID); w != nil {
		wl.ActiveWindowID = w.ID
		for _, l := range w.Layers {
			var lids []string
			kit.CollectLeafBlockIDs(l.Layout, &lids)
			for _, id := range lids {
				if id == te.BlockID {
					l.Minimized = false
					break
				}
			}
		}
		w.FocusedBlockID = te.BlockID
		h.a.term.MarkPendingFocus(te.BlockID, true)
	}
	if h.a.wsCtrl().UsesPhoneSessionRoot() {
		h.a.wsCtrl().EnterPhoneThreadView()
	}
	h.a.chatCtrl().RecordWorkspaceNav()
}
func cutPrefix(s, p string) (string, bool) {
	if len(s) >= len(p) && s[:len(p)] == p {
		return s[len(p):], true
	}
	return s, false
}
func splitN2(s, sep string) []string {
	for i := 0; i <= len(s)-len(sep); i++ {
		if s[i:i+len(sep)] == sep {
			return []string{s[:i], s[i+len(sep):]}
		}
	}
	return []string{s}
}

func (h *sidebarHost) OpenTerminal(mode, dir string)        { h.a.openNewTerminalInWorkspace(mode, dir) }
func (h *sidebarHost) TerminalFind(blockID string)          { h.a.term.OpenFind(blockID) }
func (h *sidebarHost) TerminalClear(blockID, termID string) { h.a.term.ClearBlock(blockID, termID) }
func (h *sidebarHost) TerminalRestart(blockID string)       { h.a.term.RestartBlock(blockID) }
func (h *sidebarHost) OpenExplorerPath(rootPath string) {
	h.a.explorer().OpenExplorerInWorkspace("", rootPath)
	if h.a.wsCtrl().UsesPhoneSessionRoot() {
		h.a.wsCtrl().EnterPhoneThreadView()
	}
}
func (h *sidebarHost) CreateSession(projectID, blockID string) {
	h.a.chatCtrl().AgentCreateSession(projectID, blockID)
}
func (h *sidebarHost) SelectProjectForPane(blockID, pid string) {
	h.a.chatCtrl().AgentSelectProjectForPane(blockID, pid)
}
func (h *sidebarHost) OpenProjectPicker(blockID string) {
	h.a.chatCtrl().AgentOpenProjectPicker(blockID)
}
func (h *sidebarHost) OpenRemoteProjectPicker(sid, bid string) { h.a.openRemoteProjectPicker(sid, bid) }
func (h *sidebarHost) RemoveProject(projectID string)          { h.a.chatCtrl().AgentRemoveProject(projectID) }
func (h *sidebarHost) ToggleProjectPin(projectID string) {
	h.a.chatCtrl().AgentToggleProjectPin(projectID)
}
func (h *sidebarHost) ProjectUsedAt() map[string]int64 {
	return h.a.prefs.Composer.ProjectUsedAt
}
func (h *sidebarHost) SetRememberedNewSessionProjectID(p string) {
	h.a.gwMgr().SetRememberedNewSessionProjectID(p)
}
func (h *sidebarHost) BindActivePaneToSession(sid string) {
	h.a.chatCtrl().BindActivePaneToSession(sid)
}
func (h *sidebarHost) OpenSessionFromSearch(sid string) {
	h.a.chatCtrl().AgentOpenSessionFromSearch(sid)
}
func (h *sidebarHost) EnterPhoneThreadView()           { h.a.wsCtrl().EnterPhoneThreadView() }
func (h *sidebarHost) RenameSession(sid, title string) { h.a.chatCtrl().AgentRenameSession(sid, title) }
func (h *sidebarHost) RegenerateSessionTitle(sid string) {
	h.a.chatCtrl().AgentRegenerateSessionTitle(sid)
}
func (h *sidebarHost) ForkSession(sid, targetBlk string) {
	h.a.chatCtrl().AgentForkSession(sid, targetBlk)
}
func (h *sidebarHost) RequestArchiveWithCheck(sid string) {
	h.a.worktreeUI().RequestArchiveWithCheck(sid)
}
func (h *sidebarHost) MovePinnedSession(sid string, d int) {
	h.a.chatCtrl().AgentMovePinnedSession(sid, d)
}
func (h *sidebarHost) SetSessionPinned(sid string, p bool) {
	h.a.chatCtrl().AgentSetSessionPinned(sid, p)
}
func (h *sidebarHost) ToggleSessionPin(sid string) { h.a.chatCtrl().AgentToggleSessionPin(sid) }
func (h *sidebarHost) BotSourceForSession(sess agentproto.Session) (sidebarui.BotSourceInfo, bool) {
	if !sess.IsBotWork() {
		return sidebarui.BotSourceInfo{}, false
	}
	bots := h.a.bots()
	if bots == nil {
		return sidebarui.BotSourceInfo{}, false
	}
	e, ok := bots.Find(kit.AgentSessionServerID(sess), sess.BotID)
	if !ok {
		return sidebarui.BotSourceInfo{}, false
	}
	return sidebarui.BotSourceInfo{
		Name: strings.TrimSpace(e.Name),
		Face: kit.BotFace{BotAvatar: e.Avatar, Picture: bots.Picture(e), ID: e.ID, Still: true},
	}, true
}
func (h *sidebarHost) SetSessionShowInSessions(sid string, show bool) {
	h.a.chatCtrl().AgentSetSessionShowInSessions(sid, show)
}
func (h *sidebarHost) SetSessionSettled(sid string, s bool) {
	h.a.chatCtrl().AgentSetSessionSettled(sid, s)
}
func (h *sidebarHost) ToggleSessionSettled(sid string)  { h.a.chatCtrl().AgentToggleSessionSettled(sid) }
func (h *sidebarHost) BatchSettleSessions(ids []string) { h.a.chatCtrl().AgentBatchSettleSessions(ids) }
func (h *sidebarHost) SetSessionUnread(sid string, u bool) {
	h.a.chatCtrl().AgentSetSessionUnread(sid, u)
}
func (h *sidebarHost) ToggleSessionUnread(sid string) { h.a.chatCtrl().AgentToggleSessionUnread(sid) }
func (h *sidebarHost) TriggerShortcutNewSession()     { h.a.chatCtrl().TriggerShortcutNewSession() }
func (h *sidebarHost) TriggerSidebarPullRefresh()     { h.a.triggerSidebarPullRefresh() }
func (h *sidebarHost) CanOpenInLocalHostShell(sid string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(sid)
}

func (h *sidebarHost) ToggleSidebar() { h.a.wsCtrl().ToggleSidebar() }
func (h *sidebarHost) ToggleWorkspaceRightPanel(bid string) {
	h.a.wsCtrl().ToggleWorkspaceRightPanel(bid)
}
func (h *sidebarHost) ToggleWorkspaceTerminalSplit(bid string) {
	h.a.wsCtrl().ToggleWorkspaceTerminalSplit(bid)
}
func (h *sidebarHost) StepContentWidth(delta float64)      { h.a.stepContentWidth(delta) }
func (h *sidebarHost) ExecuteShortcut(id string) bool      { return h.a.executeShortcut(id) }
func (h *sidebarHost) ShortcutDisplayFor(id string) string { return h.a.shortcutDisplayFor(id) }
func (h *sidebarHost) OpenSettings()                       { h.a.openSettings() }
func (h *sidebarHost) OpenAppearanceTypographySettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("appearance"))
	h.a.settings.NavigateSubpage("appearance_advanced")
	h.a.settingsCtrl().OpenOnPage()
}
func (h *sidebarHost) OpenUsageModal() { h.a.usage.OpenModal() }
func (h *sidebarHost) UsageOpen() bool { return h.a.usage.IsVisible() }
func (h *sidebarHost) ConnectionsMonitorIndicator() sidebarui.ConnectionsIndicator {
	mgr := h.a.gwMgr()
	hosts := mgr.RemoteHostsSnapshot()
	ingStats, ingOK := mgr.ActiveIngressLinkStats()
	if len(hosts) == 0 && !ingOK {
		return sidebarui.ConnectionsIndicator{}
	}
	ind := sidebarui.ConnectionsIndicator{Visible: true}
	if ingOK {
		ind.AnyOnline = true
		ind.AnyRelay = kit.IsRelayPath(ingStats.PathKind)
	}
	for _, rec := range hosts {
		conn, ok := mgr.RemoteConnSnapshot(rec.ID)
		if !ok || !conn.Connected {
			continue
		}
		ind.AnyOnline = true
		ind.AnyRelay = ind.AnyRelay || kit.IsRelayPath(conn.LinkPath)
	}
	return ind
}
func (h *sidebarHost) RenderDevicesStatusPopover(c *ui.Context, p kit.Palette, anchor ui.Element, open *bool) {
	h.a.subsystems.devices.RenderStatusPopover(c, p, anchor, open)
}
func (h *sidebarHost) OpenScheduledTasks()               { h.a.scheduledTasks().Open(localServerID, "") }
func (h *sidebarHost) OpenCreationSession(forceNew bool) { h.a.creation.OpenSession(forceNew) }
func (h *sidebarHost) OpenCreationWorkshop()             { h.a.creation.OpenWorkshop() }
func (h *sidebarHost) DrainCreationMain()                { h.a.creation.DrainMain() }
func (h *sidebarHost) OpenRemoteDesktop(chatID string)   { h.a.remoteDesktop().OpenForBlock(chatID) }
func (h *sidebarHost) ResidentRemoteDesktops() []sidebarui.ResidentRemoteDesktopItem {
	src := h.a.remoteDesktop().ResidentSessions()
	if len(src) == 0 {
		return nil
	}
	out := make([]sidebarui.ResidentRemoteDesktopItem, len(src))
	for i, s := range src {
		out[i] = sidebarui.ResidentRemoteDesktopItem{
			Key:              s.Key,
			Label:            s.Label,
			Phase:            s.Phase,
			Tier:             s.Tier,
			Controlling:      s.Controlling,
			ReconnectAttempt: s.ReconnectAttempt,
			Active:           s.Active,
			PiP:              s.PiP,
		}
	}
	return out
}
func (h *sidebarHost) FocusRemoteDesktopSession(key string) {
	h.a.remoteDesktop().FocusSession(key)
}
func (h *sidebarHost) ToggleRemoteDesktopPiP(key string) {
	h.a.remoteDesktop().ToggleFloatingPiPForSession(key)
}
func (h *sidebarHost) DisconnectRemoteDesktopSession(key string) {
	h.a.remoteDesktop().DisconnectSession(key, true)
}
func (h *sidebarHost) OpenWorkbenches() []sidebarui.WorkbenchEntry {
	ws := h.a.wsCtrl()
	wbs := ws.ActiveWorkbenches()
	if len(wbs) == 0 {
		return nil
	}
	out := make([]sidebarui.WorkbenchEntry, 0, len(wbs))
	for _, wb := range wbs {
		running, unread := ws.WorkbenchChatActivity(wb)
		out = append(out, sidebarui.WorkbenchEntry{
			Key:           wb.Key,
			Mode:          wb.Mode,
			ServerID:      wb.ServerID,
			Title:         ws.WorkbenchTitle(wb),
			RootPath:      wb.RootPath,
			Active:        ws.IsWorkbenchActive(wb.Key),
			Running:       running,
			Unread:        unread,
			TerminalCount: ws.WorkbenchOpenTerminalCount(wb),
			HasRD:         ws.WorkbenchHasRemoteDesktop(wb),
			ChatOpen:      wb.ChatOpen,
			HostOnline:    h.a.gwMgr().HasControlBackendFor(wb.ServerID),
		})
	}
	return out
}
func (h *sidebarHost) FocusWorkbench(key string) {
	h.a.wsCtrl().ActivateWorkbench(key)
}
func (h *sidebarHost) CloseWorkbench(key string) {
	h.a.wsCtrl().CloseWorkbench(key)
}
func (h *sidebarHost) OpenDirWorkbench(serverID, rootPath, initialKind string) {
	h.a.wsCtrl().OpenDirWorkbench(serverID, rootPath, initialKind)
}
func (h *sidebarHost) OpenHostWorkbench(serverID, initialKind string) {
	h.a.wsCtrl().OpenHostWorkbench(serverID, initialKind)
}
func (h *sidebarHost) OpenFolderForWorkbench(serverID string) {
	sid := kit.NormalizeServerID(serverID)
	if sid != localServerID && !h.a.gwMgr().CanOpenInLocalHostShell(sid) {
		h.a.subsystems.devices.OpenRemoteFolderPicker(sid, func(chosenSID, chosenPath string) {
			h.a.wsCtrl().OpenDirWorkbench(chosenSID, chosenPath, "")
		})
		return
	}
	if !h.a.wsCtrl().IsDesktopPlatform() {
		return
	}
	tx := h.a.msg()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            h.a.win,
			Title:             tx.WorkbenchOpenFolder(),
			ButtonLabel:       tx.WorkbenchOpenHere(),
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		chosen := paths[0]
		mygo.RunOnMain(func() {
			h.a.wsCtrl().OpenDirWorkbench(localServerID, chosen, "")
		})
	}()
}
func (h *sidebarHost) ConnectedRemoteHostsForWorkbench() []sidebarui.WorkbenchHostChoice {
	hosts := h.a.gwMgr().RemoteHostsSnapshot()
	var out []sidebarui.WorkbenchHostChoice
	for _, host := range hosts {
		if host.Disabled || !h.a.gwMgr().HasControlBackendFor(host.ID) {
			continue
		}
		out = append(out, sidebarui.WorkbenchHostChoice{
			ServerID: host.ID,
			Label:    kit.FirstDisplayHostLabelOr(host.ID, host.Label),
		})
	}
	return out
}
func (h *sidebarHost) OpenWorkspaceGitAction(c *ui.Context, chatID, action string) {
	h.a.threadDetails().OpenWorkspaceGitAction(c, chatID, action)
}
func (h *sidebarHost) OpenWorkspaceBranchPopover(c *ui.Context, chatID string) {
	h.a.threadDetails().OpenWorkspacePopover(c, chatID, "branches")
}
func (h *sidebarHost) StartSideChat(chatID string)        { h.a.companion().StartSideChat(chatID, "") }
func (h *sidebarHost) ShowActionBlockedToast(t, r string) { h.a.shell().ActionBlockedToast(t, r) }
func (h *sidebarHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}
func (h *sidebarHost) ReopenOnboarding() { h.a.shell().ReopenOnboarding() }
func (h *sidebarHost) StartScreensaver() { h.a.shell().StartScreensaver() }
func (h *sidebarHost) RenderSidebarUpdateButton(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	h.a.shell().RenderSidebarUpdateButton(c, t, p, tx)
}
func (h *sidebarHost) OpenFeedbackDialog(hasPendingCrash bool) {
	h.a.shell().OpenFeedbackDialogWithTrigger(hasPendingCrash, false, "sidebar")
}
func (h *sidebarHost) FeedbackState() (open bool, hasPendingCrash bool) {
	sh := h.a.shell()
	return sh.Feedback.Open, sh.Feedback.Capture.PendingCrash != nil
}

func (h *sidebarHost) AttachAdaptiveContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveContextMenu(c, p, el, key, title, items)
}
func (h *sidebarHost) AttachAdaptiveContextMenuLazy(c *ui.Context, p kit.Palette, el ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveContextMenuLazy(c, p, el, key, title, build)
}
func (h *sidebarHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxDesktopW)
}
func (h *sidebarHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, opts)
}
func (h *sidebarHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, opts)
}
func (h *sidebarHost) RespondPendingQuick(req sidebarui.QuickRespondRequest) {
	h.a.chatCtrl().AgentQuickRespondPending(req)
}
func (h *sidebarHost) RetrySessionQuick(sessionID, engine, model, prompt string) {
	h.a.chatCtrl().AgentRetrySession(sessionID, engine, model, prompt)
}
func (h *sidebarHost) SendQuickReply(sessionID, prompt string) {
	h.a.chatCtrl().AgentQuickSendTurn(sessionID, prompt, "", "")
}
func (h *sidebarHost) AlternateModelsForSession(sess agentproto.Session) []sidebarui.RetryModelOption {
	return h.a.chatCtrl().AgentAlternateModelsForSession(sess)
}
func (h *sidebarHost) RemoveProjectApprovalRule(projectID, ruleID string) {
	h.a.chatCtrl().AgentRemoveProjectApprovalRule(projectID, ruleID)
}

func (a *app) triggerSidebarPullRefresh() {
	if a == nil {
		return
	}
	shelves := &a.chatCtrl().State.SidebarShelves
	if shelves.SidebarRefreshInFlight {
		return
	}
	shelves.SidebarRefreshInFlight = true
	shelves.SidebarRefreshSeq++
	seq := shelves.SidebarRefreshSeq
	a.gwMgr().RefreshServerStatus()
	a.chatCtrl().RefreshCodexStatusAsync()
	if a.winLifecycle.runtimeReady {
		a.cloudMesh().TriggerSync()
	}

	type refreshTarget struct {
		sid   string
		gen   uint64
		known kongproto.PeerIndexCursor
	}
	var targets []refreshTarget
	if a.gwMgr().HasControlBackendFor(localServerID) {
		targets = append(targets, refreshTarget{sid: localServerID, gen: a.gwMgr().ServerGenFor(localServerID)})
	}
	a.gw.Mu.RLock()
	for sid, st := range a.gw.Nodes {
		if st == nil || st.Summary.IsIngress || !st.Connected || st.Record.Disabled {
			continue
		}
		targets = append(targets, refreshTarget{sid: sid, gen: st.Gen})
	}
	a.gw.Mu.RUnlock()

	if len(targets) == 0 {
		shelves.SidebarRefreshInFlight = false
		shelves.SidebarRefresh.Refreshing = false
		a.invalidateAllWindows()
		return
	}
	for i := range targets {
		targets[i].known = a.gwMgr().AgentIndexCursor(targets[i].sid)
		a.bots().RefreshForServerAsync(targets[i].sid)
	}

	a.gwMgr().RunAgentRPC(func() {
		// Each device's list shows as soon as it arrives, so a slow device
		// holds back only the spinner.
		fetchOne := func(t refreshTarget) {
			take, err := a.gwMgr().FetchAgentIndex(context.Background(), t.sid, t.known)
			if err != nil {
				return
			}
			a.chatCtrl().AgentRunMain(func() {
				if a.gwMgr().ServerGenFor(t.sid) == t.gen {
					take()
					a.chatCtrl().SyncAgentAttachments()
				}
				a.invalidateAllWindows()
			})
		}
		if a.gwMgr().IsInlineTestGateway() {
			for _, target := range targets {
				fetchOne(target)
			}
		} else {
			var wg sync.WaitGroup
			for _, target := range targets {
				wg.Add(1)
				go func(t refreshTarget) {
					defer wg.Done()
					fetchOne(t)
				}(target)
			}
			wg.Wait()
		}
		a.chatCtrl().AgentRunMain(func() {
			// A newer pull owns the indicator; an older fetch must not clear it.
			if a.chatCtrl().State.SidebarShelves.SidebarRefreshSeq == seq {
				a.chatCtrl().State.SidebarShelves.SidebarRefreshInFlight = false
				a.chatCtrl().State.SidebarShelves.SidebarRefresh.Refreshing = false
			}
			a.invalidateAllWindows()
		})
	})
}

func (h *sidebarHost) OpenBotApps() { h.a.openBotApps() }

func (h *sidebarHost) SessionDevices(tx locales.Messages, sess agentproto.Session) kit.SessionDevices {
	return h.a.chatCtrl().SessionDevices(tx, sess)
}
