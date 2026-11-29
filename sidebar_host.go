package main

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	sidebarui "kong/internal/ui/chat/sidebar"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
)

func (a *app) sidebarUI() *sidebarui.Controller {
	if a.subsystems.sidebar == nil {
		a.subsystems.sidebar = sidebarui.New(&sidebarHost{a: a}, &a.agent.sidebarSearch, &a.agent.sidebarShelves, &a.agent.paletteNav.PaletteState, &a.agent.searchQuery)
	}
	return a.subsystems.sidebar
}

type sidebarHost struct {
	a *app
}

func (h *sidebarHost) Tx(c *ui.Context) locales.Messages              { return h.a.tx(c) }
func (h *sidebarHost) EffectiveLocale(c *ui.Context) string          { return h.a.effectiveLocale(c) }
func (h *sidebarHost) IsDesktopPlatform() bool                       { return h.a.isDesktopPlatform() }
func (h *sidebarHost) UseTouchUI(c *ui.Context) bool                 { return h.a.useTouchUI(c) }
func (h *sidebarHost) UsesPhoneSessionRoot() bool                    { return h.a.usesPhoneSessionRoot() }
func (h *sidebarHost) PhoneWorkspace() bool                          { return h.a.compactNavA.phoneWorkspace }
func (h *sidebarHost) TouchControlSize(c *ui.Context, d float32) float32 {
	return h.a.touchControlSize(c, d)
}
func (h *sidebarHost) TouchHapticLight(c *ui.Context)                  { h.a.touchHapticLight(c) }
func (h *sidebarHost) TouchHapticSelection(c *ui.Context)              { h.a.touchHapticSelection(c) }
func (h *sidebarHost) Material() int                                 { return h.a.material }
func (h *sidebarHost) SetMaterial(m int)                             { h.a.material = m }
func (h *sidebarHost) Motion() int                                   { return h.a.motion }
func (h *sidebarHost) Viewport() kit.ViewportProfile                 { return h.a.viewport }
func (h *sidebarHost) EffectiveSidebarWidth(winW float32) float32    { return h.a.effectiveSidebarWidth(winW) }
func (h *sidebarHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}
func (h *sidebarHost) RuntimeReady() bool                            { return h.a.winLifecycle.runtimeReady }
func (h *sidebarHost) CompactSidebarOpen() bool                      { return h.a.compactNavA.compactSidebarOpen }
func (h *sidebarHost) SetCompactSidebarOpen(open bool)               { h.a.compactNavA.compactSidebarOpen = open }
func (h *sidebarHost) SetPreferencesScheme(scheme int)               { h.a.prefs.Interface.Scheme = scheme }
func (h *sidebarHost) PreferencesLayout() int                        { return h.a.prefs.Interface.Layout }
func (h *sidebarHost) PreferencesChanged()                           { h.a.preferencesChanged() }

func (h *sidebarHost) IndexRevision() uint64                         { return h.a.agent.index.Revision }
func (h *sidebarHost) IndexProjects() []agentproto.Project           { return h.a.agent.index.Projects }
func (h *sidebarHost) IndexSessions() []agentproto.Session           { return h.a.agent.index.Sessions }
func (h *sidebarHost) IndexArchivedSessions() []agentproto.Session   { return h.a.agent.index.ArchivedSessions }
func (h *sidebarHost) ConfirmedOfflineRemoteHostsHash() uint64       { return h.a.confirmedOfflineRemoteHostsHash() }
func (h *sidebarHost) FindProject(id string) (agentproto.Project, bool) {
	return h.a.agentFindProject(id)
}
func (h *sidebarHost) FindSession(id string) (agentproto.Session, bool) {
	return h.a.agentFindSession(id)
}
func (h *sidebarHost) UserProjects() []agentproto.Project            { return h.a.agentUserProjects() }
func (h *sidebarHost) HasCreationProject() bool                      { return h.a.hasCreationProject() }
func (h *sidebarHost) FilteredProjects(q string) []agentproto.Project { return h.a.agentFilteredProjects(q) }
func (h *sidebarHost) ScopedFilterProjects() []agentproto.Project    { return h.a.agentScopedFilterProjects() }
func (h *sidebarHost) MatchingSessions(q string) []agentproto.Session { return h.a.agentMatchingSessions(q) }
func (h *sidebarHost) SessionMatchesQuery(sess agentproto.Session, proj agentproto.Project, q string) bool {
	return h.a.agentSessionMatchesQuery(sess, proj, q)
}
func (h *sidebarHost) IsMachineInScope(sid string) bool              { return h.a.agentIsMachineInScope(sid) }
func (h *sidebarHost) IsSessionInScope(sess agentproto.Session) bool { return h.a.agentIsSessionInScope(sess) }
func (h *sidebarHost) SingleMachineFilterID() string                 { return h.a.agentSingleMachineFilterID() }
func (h *sidebarHost) ClearMachineFilter()                           { h.a.agentClearMachineFilter() }
func (h *sidebarHost) ToggleMachineFilter(sid string)                { h.a.agentToggleMachineFilter(sid) }
func (h *sidebarHost) ClearProjectFilter()                           { h.a.agentClearProjectFilter() }
func (h *sidebarHost) ToggleProjectFilter(pid string)                { h.a.agentToggleProjectFilter(pid) }
func (h *sidebarHost) SetSingleProjectFilter(pid string)             { h.a.agentSetSingleProjectFilter(pid) }
func (h *sidebarHost) ClearSidebarFilters()                          { h.a.agentClearSidebarFilters() }
func (h *sidebarHost) PinnedSessionMoveBounds(id string) (bool, bool) { return h.a.agentPinnedSessionMoveBounds(id) }
func (h *sidebarHost) CachedGitBranchForProject(p agentproto.Project) (string, bool) {
	return h.a.agentCachedGitBranchForProject(p)
}
func (h *sidebarHost) SyncPending(c *ui.Context, projectID string) bool {
	return h.a.agentPendingOpActive(c, agentPendingOpKey(agentPendingSync, projectID))
}
func (h *sidebarHost) WorktreeSidebarLabel(sess agentproto.Session) string {
	return worktreeui.SidebarSessionLabel(sess)
}
func (h *sidebarHost) EngineDisplayLabel(tx locales.Messages, engine string) string {
	return h.a.engineDisplayLabel(tx, engine)
}
func (h *sidebarHost) SessionTitleText(title string) string          { return agentSessionTitleText(title) }
func (h *sidebarHost) TitleRegenBlockedReason(tx locales.Messages, sess agentproto.Session, turnRunning bool) string {
	return agentTitleRegenBlockedReason(tx, sess, turnRunning)
}
func (h *sidebarHost) IsUntouchedEmptySession(s agentproto.Session) bool { return isUntouchedEmptySession(s) }
func (h *sidebarHost) SessionCopyID(s agentproto.Session) string         { return agentSessionCopyID(s) }
func (h *sidebarHost) FormatTurnStallText(tx locales.Messages, now time.Time, stall *agentproto.SessionStallState) string {
	return formatAgentTurnStallText(tx, now, stall)
}
func (h *sidebarHost) BuildSessionReference(sess agentproto.Session, projectName string) any {
	return h.a.buildAgentSessionReference(sess, projectName)
}
func (h *sidebarHost) SessionViewInfo(sessionID string) sidebarui.SessionViewInfo {
	sv := h.a.agent.sessions[sessionID]
	if sv == nil {
		return sidebarui.SessionViewInfo{}
	}
	return sidebarui.SessionViewInfo{
		PendingRequests: len(sv.pendingRequests),
		Goal:            sv.goal,
		HasSwarmBoard:   sv.schedUI.swarmBoard != nil,
	}
}

func (h *sidebarHost) HasRemoteHosts() bool          { return h.a.hasRemoteHosts() }
func (h *sidebarHost) HasIngressGatewayTarget() bool { return h.a.hasIngressGatewayTarget() }
func (h *sidebarHost) IngressPresenceState() kongproto.NodePresenceState {
	h.a.gw.mu.RLock()
	defer h.a.gw.mu.RUnlock()
	return h.a.gw.ingressPresence.state
}
func (h *sidebarHost) LocalServerConnected() bool                    { return h.a.server.connected }
func (h *sidebarHost) LocalServerConnecting() bool                   { return h.a.server.connecting }
func (h *sidebarHost) ServerLabel(serverID string) string            { return h.a.serverLabel(serverID) }
func (h *sidebarHost) IsRemoteHostConfirmedOffline(sid string) bool  { return h.a.isRemoteHostConfirmedOffline(sid) }
func (h *sidebarHost) RemoteHosts() []sidebarui.RemoteHostInfo {
	snaps := h.a.remoteHostsSnapshot()
	out := make([]sidebarui.RemoteHostInfo, len(snaps))
	for i, rec := range snaps {
		conn, _ := h.a.remoteConnSnapshot(rec.ID)
		out[i] = sidebarui.RemoteHostInfo{
			ID:               rec.ID,
			Label:            rec.Label,
			Disabled:         rec.Disabled,
			Connected:        conn.connected,
			Connecting:       conn.connecting,
			PresenceState:    conn.presence.state,
			ConfirmedOffline: h.a.isRemoteHostConfirmedOffline(rec.ID),
		}
	}
	return out
}

func (h *sidebarHost) ActiveSidebarSessionID() string {
	return h.a.activeSidebarSessionID(h.a.ensureLayout())
}

func (h *sidebarHost) PaletteWorkspaceState() sidebarui.PaletteWorkspaceState {
	wl := h.a.ensureLayout()
	tx := h.a.msg()
	ws := sidebarui.PaletteWorkspaceState{
		WindowCount:    len(wl.Windows),
		BlockCount:     len(wl.Blocks),
		ActiveWindowID: wl.ActiveWindowID,
	}
	if win := wl.activeWindow(); win != nil {
		ws.ActiveBlockID = win.FocusedBlockID
		if blk := wl.Blocks[ws.ActiveBlockID]; blk != nil {
			if blk.Kind == blockKindAgentChat && blk.SessionID != "" {
				ws.ActiveSession, ws.HasActiveSession = h.a.agentFindSession(blk.SessionID)
			} else if blk.AgentSessionID != "" {
				ws.ActiveSession, ws.HasActiveSession = h.a.agentFindSession(blk.AgentSessionID)
			} else if chatBlk := h.a.primaryChatBlockInWindow(win); chatBlk != nil && chatBlk.SessionID != "" {
				ws.ActiveSession, ws.HasActiveSession = h.a.agentFindSession(chatBlk.SessionID)
			}
		}
		if ws.ActiveBlockID != "" {
			if chatBlk := h.a.resolveWorkspaceChatBlock(win, ws.ActiveBlockID); chatBlk != nil {
				_, root, _, hasProj := h.a.agentBlockEffectiveServerAndRoot(chatBlk)
				remoteLabel := ""
				if hostRec, ok := h.a.remoteDesktop().SessionHost(chatBlk.ID); ok {
					remoteLabel = hostRec.Label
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
			collectLeafBlockIDs(layer.Layout, &ids)
			for _, bid := range ids {
				addTerm(bid, wl.Blocks[bid], w, "")
			}
		}
	}
	for sKey, st := range h.a.paneMaps.sessionLayouts {
		if st == nil {
			continue
		}
		for bid, blk := range st.Blocks {
			addTerm(bid, blk, nil, sKey)
		}
	}
	return ws
}

func (h *sidebarHost) SplitFocusedBlock(blockID, direction string) {
	wl := h.a.ensureLayout()
	newID := wl.splitBlock(blockID, direction, blockKindAgentChat)
	if newID != "" {
		if win := wl.activeWindow(); win != nil {
			win.FocusedBlockID = newID
		}
		h.a.recordWorkspaceNav()
	}
}
func (h *sidebarHost) SwapWithNextBlock(blockID string) { h.a.ensureLayout().swapWithNext(blockID) }
func (h *sidebarHost) FocusTerminalBlock(te sidebarui.TerminalEntry) {
	wl := h.a.ensureLayout()
	if te.WindowID != "" {
		for _, w := range wl.Windows {
			if w.ID != te.WindowID {
				continue
			}
			wl.ActiveWindowID = w.ID
			for _, l := range w.Layers {
				var lids []string
				collectLeafBlockIDs(l.Layout, &lids)
				for _, id := range lids {
					if id == te.BlockID {
						l.Minimized = false
						break
					}
				}
			}
			w.FocusedBlockID = te.BlockID
			h.a.term.MarkPendingFocus(te.BlockID, true)
			h.a.recordWorkspaceNav()
			return
		}
	}
	if te.TerminalID != "" {
		h.a.focusTerminalBySessionID(te.TerminalID)
		return
	}
	if te.AgentSessionID != "" {
		h.a.bindActivePaneToSession(te.AgentSessionID)
	} else if te.StashKey != "" {
		if rest, ok := cutPrefix(te.StashKey, "draft:"); ok {
			if parts := splitN2(rest, ":"); len(parts) == 2 {
				cid := te.DraftChatBlockID
				if cid == "" {
					cid = parts[0]
				}
				if chatBlk := wl.Blocks[cid]; chatBlk != nil && chatBlk.Kind == blockKindAgentChat {
					if cw := wl.windowContainingBlock(cid); cw != nil {
						wl.ActiveWindowID = cw.ID
					}
					h.a.switchChatBlockToDraft(chatBlk, parts[1])
				}
			}
		}
	}
	if w := wl.windowContainingBlock(te.BlockID); w != nil {
		wl.ActiveWindowID = w.ID
		for _, l := range w.Layers {
			var lids []string
			collectLeafBlockIDs(l.Layout, &lids)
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
	h.a.recordWorkspaceNav()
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

func (h *sidebarHost) OpenTerminal(mode, dir string)             { h.a.openNewTerminalInWorkspace(mode, dir) }
func (h *sidebarHost) TerminalFind(blockID string)               { h.a.term.OpenFind(blockID) }
func (h *sidebarHost) TerminalClear(blockID, termID string)      { h.a.term.ClearBlock(blockID, termID) }
func (h *sidebarHost) TerminalRestart(blockID string)            { h.a.term.RestartBlock(blockID) }
func (h *sidebarHost) OpenExplorerPath(rootPath string)          { h.a.explorer().OpenExplorerInWorkspace("", rootPath) }
func (h *sidebarHost) CreateSession(projectID, blockID string)   { h.a.agentCreateSession(projectID, blockID) }
func (h *sidebarHost) SelectProjectForPane(blockID, pid string)  { h.a.agentSelectProjectForPane(blockID, pid) }
func (h *sidebarHost) OpenProjectPicker(blockID string)          { h.a.agentOpenProjectPicker(blockID) }
func (h *sidebarHost) OpenRemoteProjectPicker(sid, bid string)   { h.a.openRemoteProjectPicker(sid, bid) }
func (h *sidebarHost) RemoveProject(projectID string)            { h.a.agentRemoveProject(projectID) }
func (h *sidebarHost) ToggleProjectPin(projectID string)         { h.a.agentToggleProjectPin(projectID) }
func (h *sidebarHost) SetRememberedNewSessionProjectID(p string) { h.a.setRememberedNewSessionProjectID(p) }
func (h *sidebarHost) BindActivePaneToSession(sid string)        { h.a.bindActivePaneToSession(sid) }
func (h *sidebarHost) EnterPhoneThreadView()                     { h.a.enterPhoneThreadView() }
func (h *sidebarHost) RenameSession(sid, title string)           { h.a.agentRenameSession(sid, title) }
func (h *sidebarHost) RegenerateSessionTitle(sid string)         { h.a.agentRegenerateSessionTitle(sid) }
func (h *sidebarHost) ForkSession(sid, targetBlk string)         { h.a.agentForkSession(sid, targetBlk) }
func (h *sidebarHost) RequestArchiveWithCheck(sid string)        { h.a.worktreeUI().RequestArchiveWithCheck(sid) }
func (h *sidebarHost) MovePinnedSession(sid string, d int)       { h.a.agentMovePinnedSession(sid, d) }
func (h *sidebarHost) SetSessionPinned(sid string, p bool)       { h.a.agentSetSessionPinned(sid, p) }
func (h *sidebarHost) ToggleSessionPin(sid string)               { h.a.agentToggleSessionPin(sid) }
func (h *sidebarHost) SetSessionSettled(sid string, s bool)      { h.a.agentSetSessionSettled(sid, s) }
func (h *sidebarHost) ToggleSessionSettled(sid string)           { h.a.agentToggleSessionSettled(sid) }
func (h *sidebarHost) SetSessionUnread(sid string, u bool)       { h.a.agentSetSessionUnread(sid, u) }
func (h *sidebarHost) ToggleSessionUnread(sid string)            { h.a.agentToggleSessionUnread(sid) }
func (h *sidebarHost) TriggerShortcutNewSession()                { h.a.triggerShortcutNewSession() }
func (h *sidebarHost) TriggerSidebarPullRefresh()                { h.a.triggerSidebarPullRefresh() }
func (h *sidebarHost) CanOpenInLocalHostShell(sid string) bool   { return h.a.canOpenInLocalHostShell(sid) }

func (h *sidebarHost) ToggleSidebar()                            { h.a.toggleSidebar() }
func (h *sidebarHost) ToggleWorkspaceRightPanel(bid string)      { h.a.toggleWorkspaceRightPanel(bid) }
func (h *sidebarHost) ToggleWorkspaceTerminalSplit(bid string)   { h.a.toggleWorkspaceTerminalSplit(bid) }
func (h *sidebarHost) EnsureSwarmBoardSplitOpen(bid, sid string) { h.a.ensureSwarmBoardSplitOpen(bid, sid) }
func (h *sidebarHost) StepContentWidth(delta float64)            { h.a.stepContentWidth(delta) }
func (h *sidebarHost) ExecuteShortcut(id string) bool            { return h.a.executeShortcut(id) }
func (h *sidebarHost) ShortcutDisplayFor(id string) string       { return h.a.shortcutDisplayFor(id) }
func (h *sidebarHost) OpenSettings()                             { h.a.openSettings() }
func (h *sidebarHost) OpenAppearanceTypographySettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("appearance"))
	h.a.settings.NavigateSubpage("appearance_advanced")
	h.a.openSettings()
}
func (h *sidebarHost) OpenUsageModal()                           { h.a.usage.OpenModal() }
func (h *sidebarHost) UsageOpen() bool                           { return h.a.usage.Open }
func (h *sidebarHost) OpenScheduledTasks()                       { h.a.scheduledTasks().OpenSettings(localServerID, "") }
func (h *sidebarHost) OpenCreationSession(forceNew bool)         { h.a.creation.OpenSession(forceNew) }
func (h *sidebarHost) OpenCreationWorkshop()                     { h.a.creation.OpenWorkshop() }
func (h *sidebarHost) DrainCreationMain()                        { h.a.creation.DrainMain() }
func (h *sidebarHost) OpenRemoteDesktop(chatID string)           { h.a.remoteDesktop().OpenForBlock(chatID) }
func (h *sidebarHost) OpenWorkspaceGitAction(c *ui.Context, chatID, action string) {
	h.a.threadDetails().OpenWorkspaceGitAction(c, chatID, action)
}
func (h *sidebarHost) OpenWorkspaceBranchPopover(c *ui.Context, chatID string) {
	h.a.threadDetails().OpenWorkspacePopover(c, chatID, "branches")
}
func (h *sidebarHost) StartSideChat(chatID string)               { h.a.companion().StartSideChat(chatID, "") }
func (h *sidebarHost) ShowActionBlockedToast(t, r string)        { h.a.shell().ActionBlockedToast(t, r) }
func (h *sidebarHost) ReopenOnboarding()                         { h.a.shell().ReopenOnboarding() }
func (h *sidebarHost) StartScreensaver()                         { h.a.shell().StartScreensaver() }
func (h *sidebarHost) RenderSidebarUpdateButton(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages) {
	h.a.shell().RenderSidebarUpdateButton(c, t, p, tx)
}
func (h *sidebarHost) RenderSidebarExtensionActions(c *ui.Context, t *ui.Theme, p kit.Palette, buttonSize, btnRadius, actionGap float32, disableMotion bool) {
	h.a.subsystems.extUI.RenderSidebarActions(c, t, p, buttonSize, btnRadius, actionGap, disableMotion)
}
func (h *sidebarHost) OpenFeedbackDialog(hasPendingCrash bool) {
	h.a.shell().OpenFeedbackDialogWithTrigger(hasPendingCrash, false, "sidebar")
}
func (h *sidebarHost) FeedbackState() (open bool, hasPendingCrash bool) {
	sh := h.a.shell()
	return sh.Feedback.Open, sh.Feedback.Capture.PendingCrash != nil
}

func convertActionSheetItems(items []kit.ActionSheetItem) []phoneActionSheetItem {
	out := make([]phoneActionSheetItem, len(items))
	for i, it := range items {
		out[i] = phoneActionSheetItem{
			label:       it.Label,
			subtitle:    it.Subtitle,
			icon:        it.Icon,
			destructive: it.Destructive,
			disabled:    it.Disabled,
			checked:     it.Checked,
			separator:   it.Separator,
			run:         it.Run,
		}
	}
	return out
}

func (h *sidebarHost) AttachAdaptiveContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items []kit.ActionSheetItem) {
	h.a.attachAdaptiveContextMenu(c, p, el, key, title, convertActionSheetItems(items))
}
func (h *sidebarHost) AttachAdaptiveContextMenuLazy(c *ui.Context, p kit.Palette, el ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	h.a.attachAdaptiveContextMenuLazy(c, p, el, key, title, func() []phoneActionSheetItem {
		return convertActionSheetItems(build())
	})
}
func (h *sidebarHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32) {
	return h.a.configureAdaptiveDialog(c, backdrop, panel, maxDesktopW)
}
func (h *sidebarHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	h.a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{
		sheet:         opts.Sheet,
		borderColor:   opts.BorderColor,
		desktopRadius: opts.DesktopRadius,
		topPad:        opts.TopPad,
		horizPad:      opts.HorizPad,
		bottomPad:     opts.BottomPad,
	})
}
func (h *sidebarHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool {
	return h.a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{
		key:         opts.Key,
		sheet:       opts.Sheet,
		open:        opts.Open,
		onDismiss:   opts.OnDismiss,
		baseAlpha:   opts.BaseAlpha,
		borderColor: opts.BorderColor,
	})
}
func (h *sidebarHost) MobileSwipeRowWrap(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, spec kit.MobileSwipeRowSpec, buildRow func(ui.Element, ui.Color, func() bool) ui.Element) {
	h.a.mobileSwipeRowWrap(c, t, p, tx, mobileSwipeRowSpec{
		rowKey:      spec.RowKey,
		sess:        spec.Sess,
		turnRunning: spec.TurnRunning,
		sessRowH:    spec.SessRowH,
		sessRadius:  spec.SessRadius,
		actionLabel: spec.ActionLabel,
		actionIcon:  spec.ActionIcon,
	}, buildRow)
}
