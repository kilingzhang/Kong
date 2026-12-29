package main

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	chat "kong/internal/ui/chat"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
)

type mobileFeedCache struct {
	pendingItemsValid bool
	pendingItemsSig   uint64
	pendingItemsLoc   string
	pendingItems      []kit.MobileApprovalCardItem
}

func (h *workspaceHost) mobileFeedSignature() uint64 {
	cc := h.a.chatCtrl()
	sessions := cc.AgentVisibleSessions()
	var sig uint64 = 14695981039346656037
	mix := func(v uint64) {
		sig ^= v
		sig *= 1099511628211
	}
	mix(cc.State.Index.Revision)
	mix(cc.IndexMutationSeq())
	mix(cc.PendingRequestsRev())
	mix(cc.GatewayStateRev())
	mix(cc.GitBranchCacheRev())
	mix(uint64(len(sessions)))
	mixString := func(value string) {
		for i := 0; i < len(value); i++ {
			mix(uint64(value[i]) + 1)
		}
		mix(uint64(len(value)))
	}
	if h.a.gw.BootstrapStore != nil {
		store := h.a.gw.BootstrapStore
		gateways := store.List()
		mix(uint64(len(gateways)))
		for _, gw := range gateways {
			mixString(gw.ID)
			mixString(gw.HostID)
			mixString(gw.Label)
			if gw.Card != nil {
				mixString(gw.Card.Label)
				mixString(gw.Card.Capabilities.Hostname)
			}
		}
		mixString(store.SelectedGatewayID())
	}
	for i := range sessions {
		s := &sessions[i]
		mix(uint64(len(s.ID)))
		if len(s.Status) > 0 {
			mix(uint64(s.Status[0]) | (uint64(len(s.Status)) << 8))
		}
		mix(uint64(s.PendingCount + s.FlowsWaiting))
		mixString(s.Branch)
		mixString(s.WorktreePath)
		if s.ArchivedAt != nil {
			mix(1)
		}
		if s.SettledAt != nil {
			mix(2)
		}
		if sv := cc.State.Sessions[s.ID]; sv != nil {
			mix(uint64(len(sv.PendingRequests)) ^ (sv.ContentSeq << 8))
			// How a chat translates shows only in the request that waits in it.
			if len(sv.PendingRequests) > 0 {
				if tp := h.a.translation().PrefsForSession(s.ID); tp.Enabled {
					mixString(tp.ReadingMode)
				}
			}
		}
	}
	return sig
}

func (h *workspaceHost) MobilePendingApprovalItems(tx locales.Messages) []kit.MobileApprovalCardItem {
	if h == nil || h.a == nil {
		return nil
	}
	sig := h.mobileFeedSignature()
	loc := h.a.prefs.Interface.Language
	if h.feedCache.pendingItemsValid && h.feedCache.pendingItemsSig == sig && h.feedCache.pendingItemsLoc == loc {
		return h.feedCache.pendingItems
	}
	sessions := h.a.chatCtrl().AgentVisibleSessions()
	var out []kit.MobileApprovalCardItem
	for i := range sessions {
		sess := sessions[i]
		if sess.ArchivedAt != nil || sess.SettledAt != nil {
			continue
		}
		sv := h.a.chatCtrl().State.Sessions[sess.ID]
		if sv == nil || len(sv.PendingRequests) == 0 {
			continue
		}
		sid := kit.AgentSessionServerID(sess)
		hostLbl := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), h.a.gwMgr().ServerLabelOrEmpty(sid))
		engLbl := h.a.settingsCtrl().EngineDisplayLabel(tx, sess.EffectiveEngine())
		req := sv.PendingRequests[0]
		tp := h.a.translation().PrefsForSession(sess.ID)
		title, summary, cmdPreview, danger := describeMobilePendingRequest(tx, tp.Enabled, tp.ReadingMode, req)
		sessTitle := chat.AgentSessionTitleText(sess.Title)
		if strings.TrimSpace(sessTitle) == "" {
			sessTitle = tx.AgentNewSession()
		}
		projBranch := ""
		if strings.TrimSpace(sess.WorktreePath) == "" && strings.TrimSpace(sess.Branch) == "" {
			if proj, ok := h.a.chatCtrl().AgentFindProject(sess.ProjectID); ok && strings.TrimSpace(proj.RootPath) != "" {
				projBranch, _ = h.a.chatCtrl().AgentGitBranchForProject(proj)
			}
		}
		checkout := kit.ResolveSessionCheckoutDisplay(sess, projBranch)
		out = append(out, kit.MobileApprovalCardItem{
			SessionID:      sess.ID,
			SessionTitle:   sessTitle,
			HostLabel:      hostLbl,
			Branch:         checkout.Label,
			IsWorktree:     checkout.IsWorktree,
			Engine:         engLbl,
			RequestID:      req.ID,
			Kind:           string(req.Kind),
			Asks:           agentproto.PendingRequestIsUserInput(req),
			Title:          title,
			Summary:        summary,
			CommandPreview: cmdPreview,
			RiskDanger:     danger,
			QueueLen:       len(sv.PendingRequests),
		})
	}
	h.feedCache.pendingItemsValid = true
	h.feedCache.pendingItemsSig = sig
	h.feedCache.pendingItemsLoc = loc
	h.feedCache.pendingItems = out
	return out
}

func describeMobilePendingRequest(tx locales.Messages, transEnabled bool, readingMode string, req agentproto.PendingRequest) (title, summary, cmdPreview string, danger bool) {
	title = tx.AgentReqCommandTitle()
	qSummary, rSummary := translationui.PendingRequestDisplaySummary(transEnabled, readingMode, req)
	switch req.Kind {
	case agentproto.PendingRequestCommandExecution:
		title = tx.AgentReqCommandTitle()
		cmdPreview = strings.TrimSpace(req.Command)
		summary = rSummary
		if summary == "" {
			summary = strings.TrimSpace(req.Cwd)
		}
	case agentproto.PendingRequestFileChange:
		title = tx.AgentReqFileChangeTitle()
		summary = rSummary
		if len(req.Changes) > 0 {
			cmdPreview = strings.TrimSpace(req.Changes[0].Path)
		}
	case agentproto.PendingRequestPermissions:
		title = tx.AgentReqPermissionsTitle()
		summary = rSummary
	case agentproto.PendingRequestUserInput:
		title = tx.AgentReqUserInputTitle()
		summary = qSummary
	case agentproto.PendingRequestMcpElicitation:
		title, summary = tx.AgentReqMcpTitle(), rSummary
	case agentproto.PendingRequestDynamicToolCall:
		title = tx.AgentReqDynamicToolTitle()
		cmdPreview = strings.TrimSpace(req.ToolName)
		summary = strings.TrimSpace(req.ToolArguments)
	}
	lower := strings.ToLower(cmdPreview)
	if strings.Contains(lower, "rm ") || strings.Contains(lower, "--force") ||
		strings.Contains(lower, "reset --hard") || strings.Contains(lower, "drop ") {
		danger = true
	}
	return title, summary, cmdPreview, danger
}

func (h *workspaceHost) MobileWaitingCount(c *ui.Context) int { return h.a.sidebarUI().PhoneWaiting(c) }

func (h *workspaceHost) MobileSessionsFilter(c *ui.Context, t *ui.Theme, p kit.Palette) kit.PhoneTopBarUtilityItem {
	return h.a.sidebarUI().PhoneFilterItem(c, t, p)
}

func (h *workspaceHost) MobileRenderSessionsScope(c *ui.Context, t *ui.Theme, p kit.Palette) {
	h.a.sidebarUI().RenderPhoneFilterScope(c, t, p)
}

// What Pulse shows beside the sessions.

func (h *sidebarHost) PulseApprovals(c *ui.Context) []string { return h.a.wsCtrl().PulseApprovals(c) }
func (h *sidebarHost) RenderPulseApprovals(c *ui.Context, t *ui.Theme, p kit.Palette) {
	h.a.wsCtrl().RenderPulseApprovals(c, t, p)
}
func (h *sidebarHost) PulseScreens() int { return h.a.wsCtrl().PulseScreens() }
func (h *sidebarHost) RenderPulseScreens(c *ui.Context, t *ui.Theme, p kit.Palette) {
	h.a.wsCtrl().RenderPulseScreens(c, t, p)
}
func (h *sidebarHost) PulseBots() (bots, attention int) { return h.a.wsCtrl().PulseBots() }
func (h *sidebarHost) RenderPulseBots(c *ui.Context, p kit.Palette) {
	h.a.wsCtrl().RenderPulseBots(c, p)
}

func (h *workspaceHost) MobileRespondApproval(sessionID, requestID string, decision agentproto.RequestDecision) {
	if h == nil || h.a == nil {
		return
	}
	h.a.chatCtrl().AgentRespondRequest(sessionID, requestID, decision)
}

func hostRecordFromBootstrapGateway(gw gateway.BootstrapGateway) kongproto.HostRecord {
	var cardLabel, cardHostname string
	if gw.Card != nil {
		cardLabel = gw.Card.Label
		cardHostname = gw.Card.Capabilities.Hostname
	}
	return kongproto.HostRecord{
		ID:              gw.ID,
		HostID:          kit.FirstNonEmptyString(gw.HostID, gw.ID),
		Label:           kit.FirstDisplayHostLabel(gw.Label, cardLabel, cardHostname),
		Endpoints:       slices.Clone(gw.Endpoints),
		IrohRelayURLs:   slices.Clone(gw.IrohRelayURLs),
		IrohDirectAddrs: slices.Clone(gw.IrohDirectAddrs),
		Source:          gw.Source,
		Card:            gw.Card,
	}
}

func (h *workspaceHost) MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo {
	if h == nil || h.a == nil {
		return nil
	}
	src := h.a.remoteDesktop().ResidentSessions()
	out := make([]kit.MobileResidentRDInfo, len(src))
	for i, s := range src {
		out[i] = kit.MobileResidentRDInfo{
			Key:              s.Key,
			HostID:           s.HostID,
			Label:            kit.DisplayHostLabel(s.Label),
			Phase:            s.Phase,
			Tier:             s.Tier,
			Controlling:      s.Controlling,
			Active:           s.Active,
			PiP:              s.PiP,
			ReconnectAttempt: s.ReconnectAttempt,
		}
	}
	return out
}

func (h *workspaceHost) MobileOpenRemoteDesktopHost(hostID string) {
	if h == nil || h.a == nil {
		return
	}
	h.a.openRemoteDesktopOn(hostID)
}

// openRemoteDesktopOn opens the screen of the user's computer with this ID, or
// brings back its open session. On a phone, the local server's ID is the
// computer the phone goes through.
func (a *app) openRemoteDesktopOn(hostID string) {
	target := strings.TrimSpace(hostID)
	unresolvedLocal := !a.wsCtrl().IsDesktopPlatform() && strings.EqualFold(target, kit.LocalServerID)
	if unresolvedLocal {
		if gwID, _, _, _, _ := a.gwMgr().ActiveGatewaySummary(); strings.TrimSpace(gwID) != "" {
			target = strings.TrimSpace(gwID)
			unresolvedLocal = false
		}
	}
	for _, rec := range a.gwMgr().RemoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if strings.EqualFold(rec.ID, target) || strings.EqualFold(rec.HostID, target) {
			a.remoteDesktop().ResumeHost(rec)
			return
		}
	}
	for _, rec := range a.remoteDesktop().EnabledHosts() {
		if unresolvedLocal || strings.EqualFold(rec.ID, target) || strings.EqualFold(rec.HostID, target) {
			a.remoteDesktop().ResumeHost(rec)
			return
		}
	}
	if !a.wsCtrl().IsDesktopPlatform() && a.gw.BootstrapStore != nil {
		var matched *gateway.BootstrapGateway
		selectedID := strings.TrimSpace(a.gw.BootstrapStore.SelectedGatewayID())
		for _, gw := range a.gw.BootstrapStore.List() {
			gwCopy := gw
			if unresolvedLocal {
				if matched == nil || (selectedID != "" && strings.EqualFold(gw.ID, selectedID)) {
					matched = &gwCopy
				}
				continue
			}
			if strings.EqualFold(gw.ID, target) || (gw.HostID != "" && strings.EqualFold(gw.HostID, target)) {
				matched = &gwCopy
				break
			}
		}
		if matched != nil {
			a.remoteDesktop().ResumeHost(hostRecordFromBootstrapGateway(*matched))
			return
		}
	}
}

func (h *workspaceHost) MobileToggleRemoteDesktopPiP(sessionKey string) {
	if h == nil || h.a == nil {
		return
	}
	h.a.remoteDesktop().ToggleFloatingPiPForSession(sessionKey)
}

func (h *workspaceHost) MobileDisconnectRemoteDesktop(sessionKey string) {
	if h == nil || h.a == nil {
		return
	}
	h.a.remoteDesktop().DisconnectSession(sessionKey, true)
}

func (h *workspaceHost) MobileUserProjects() []agentproto.Project {
	if h == nil || h.a == nil {
		return nil
	}
	return h.a.sidebarUI().ProjectsByRecentUse(h.a.chatCtrl().AgentUserProjects())
}

func (h *workspaceHost) MobileRefreshControl() *ui.RefreshState {
	if h == nil || h.a == nil {
		return nil
	}
	return &h.a.chatCtrl().State.SidebarShelves.SidebarRefresh
}

func (h *workspaceHost) MobileTriggerRefresh() {
	if h == nil || h.a == nil {
		return
	}
	h.a.triggerSidebarPullRefresh()
}

func (h *workspaceHost) MobileServerLabel(serverID string) string {
	if h == nil || h.a == nil {
		return ""
	}
	return kit.DisplayHostLabel(h.a.gwMgr().ServerLabelOrEmpty(serverID))
}

func (h *workspaceHost) MobileEngineDisplayLabel(tx locales.Messages, engine string) string {
	if h == nil || h.a == nil {
		return engine
	}
	return h.a.settingsCtrl().EngineDisplayLabel(tx, engine)
}

func (h *workspaceHost) MobileEnsureEnginesForProject(projectID string) {
	if h == nil || h.a == nil {
		return
	}
	sid := localServerID
	if strings.TrimSpace(projectID) != "" {
		sid, _ = kit.SplitServerEntityID(projectID)
	}
	h.a.chatCtrl().EnsureModelCatalogsForServerAsync(sid)
}

func (h *workspaceHost) MobileProjectBranch(proj agentproto.Project) (string, bool) {
	if h == nil || h.a == nil || strings.TrimSpace(proj.RootPath) == "" {
		return "", false
	}
	return h.a.chatCtrl().AgentGitBranchForProject(proj)
}

func (h *workspaceHost) MobileFetchProjectBranches(proj agentproto.Project, onDone func(kongrpc.FSGitBranchesOutput, error)) {
	if h == nil || h.a == nil || strings.TrimSpace(proj.RootPath) == "" {
		if onDone != nil {
			onDone(kongrpc.FSGitBranchesOutput{}, nil)
		}
		return
	}
	sid, _ := kit.SplitServerEntityID(proj.ID)
	h.a.chatCtrl().FetchGitBranchesForServer(sid, proj.RootPath, onDone)
}

func (h *workspaceHost) MobileOpenSessionInThread(sessionID string) {
	if h == nil || h.a == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	h.a.chatCtrl().BindWorkspaceSession(sessionID, "")
}

func (h *workspaceHost) MobileCreateCrossDeviceSession(projectID, branch string, useWorktree bool) string {
	if h == nil || h.a == nil {
		return ""
	}
	chatCtrl := h.a.chatCtrl()
	wsCtrl := h.a.wsCtrl()
	projID := strings.TrimSpace(projectID)
	if projID == "" {
		if def, ok := chatCtrl.AgentDefaultProject(); ok {
			projID = def.ID
		}
	}
	if projID == "" {
		projs := chatCtrl.AgentUserProjects()
		if len(projs) > 0 {
			projID = projs[0].ID
		}
	}
	win := wsCtrl.EnsureLayout().ShowSessions()
	var targetID string
	if chatBlk := chatCtrl.PrimaryChatBlockInWindow(win); chatBlk != nil {
		targetID = chatBlk.ID
	}
	if projID != "" {
		chatCtrl.AgentCreateSession(projID, targetID)
		if targetID == "" && win != nil {
			if chatBlk := chatCtrl.PrimaryChatBlockInWindow(win); chatBlk != nil {
				targetID = chatBlk.ID
			}
		}
	}
	if targetID != "" {
		pv := chatCtrl.State.EnsurePaneView(targetID)
		pv.WtPicker.UseProject(projID)
		if useWorktree {
			pv.WtPicker.Mode = agentproto.WorkspaceStrategyWorktree
			pv.WtPicker.BaseBranch = strings.TrimSpace(branch)
		} else {
			pv.WtPicker.Mode = agentproto.WorkspaceStrategyLocal
		}
	}
	wsCtrl.EnterPhoneThreadView()
	return targetID
}

func (h *workspaceHost) MobileSideChatsFor(parentSessionID string) []agentproto.Session {
	if h == nil || h.a == nil {
		return nil
	}
	return h.a.companion().SideChatsFor(parentSessionID)
}

func (h *workspaceHost) MobileToggleAppearance(c *ui.Context) {
	if h == nil || h.a == nil {
		return
	}
	if c != nil && c.Theme().Dark {
		h.a.prefs.Interface.Scheme = 1
	} else {
		h.a.prefs.Interface.Scheme = 2
	}
	h.a.preferencesChanged()
}

func (h *workspaceHost) MobileRenderUsageTab(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) {
	if h == nil || h.a == nil {
		return
	}
	h.a.usage.RenderPhoneTab(c, t, p, m, barHeight)
}

func (h *workspaceHost) MobileActivateUsageTab() {
	if h == nil || h.a == nil {
		return
	}
	h.a.usage.ActivateEmbedded()
}

func (h *workspaceHost) MobileDeactivateUsageTab() {
	if h == nil || h.a == nil {
		return
	}
	h.a.usage.DeactivateEmbedded()
}

func (h *workspaceHost) MobileScrollUsageTabToTop(disableMotion bool) {
	if h == nil || h.a == nil {
		return
	}
	h.a.usage.ScrollToTop(h.a.agentScrollGlideAnim(), disableMotion)
}

func (h *workspaceHost) SessionPinned(sessionID string) bool {
	if h == nil || h.a == nil || sessionID == "" {
		return false
	}
	sess, ok := h.a.chatCtrl().AgentFindSession(sessionID)
	return ok && sess.PinnedAt != nil
}

func (h *workspaceHost) ToggleSessionPin(sessionID string) {
	if h == nil || h.a == nil || sessionID == "" {
		return
	}
	h.a.chatCtrl().AgentToggleSessionPin(sessionID)
}

func (h *workspaceHost) SessionCopyID(sessionID string) string {
	if h == nil || h.a == nil || sessionID == "" {
		return ""
	}
	sess, ok := h.a.chatCtrl().AgentFindSession(sessionID)
	if !ok {
		return ""
	}
	return agentSessionCopyID(sess)
}

func (h *workspaceHost) RenameSession(sessionID, title string) {
	if h == nil || h.a == nil || sessionID == "" {
		return
	}
	h.a.chatCtrl().AgentRenameSession(sessionID, title)
}

func (h *workspaceHost) RegenerateSessionTitle(sessionID string) {
	if h == nil || h.a == nil || sessionID == "" {
		return
	}
	h.a.chatCtrl().AgentRegenerateSessionTitle(sessionID)
}

func (h *workspaceHost) RequestArchiveWithCheck(sessionID string) {
	if h == nil || h.a == nil || sessionID == "" {
		return
	}
	h.a.worktreeUI().RequestArchiveWithCheck(sessionID)
}

func (h *workspaceHost) SetSessionSettled(sessionID string, settled bool) {
	h.a.chatCtrl().AgentSetSessionSettled(sessionID, settled)
}

func (h *workspaceHost) SetSessionUnread(sessionID string, unread bool) {
	h.a.chatCtrl().AgentSetSessionUnread(sessionID, unread)
}

func (h *remoteDesktopHost) ActiveSessionReplyNotice(tx locales.Messages) (string, string, bool) {
	if h == nil || h.a == nil {
		return "", "", false
	}
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return "", "", false
	}
	chatBlk := h.a.chatCtrl().PrimaryChatBlockInWindow(win)
	if chatBlk == nil || chatBlk.SessionID == "" {
		return "", "", false
	}
	sess, ok := h.a.chatCtrl().AgentFindSession(chatBlk.SessionID)
	if !ok {
		return "", "", false
	}
	sv := h.a.chatCtrl().State.Sessions[sess.ID]
	hasPending := sess.PendingCount > 0 || (sv != nil && len(sv.PendingRequests) > 0)
	if !hasPending && !sess.HasUnread {
		return "", sess.ID, false
	}
	return tx.MobileRDReturnAgentReplied(), sess.ID, true
}

func (h *remoteDesktopHost) SendSnapshotToActiveSession(pngBytes []byte, windowTitle string) bool {
	if h == nil || h.a == nil || len(pngBytes) == 0 {
		return false
	}
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	chatBlk := h.a.chatCtrl().PrimaryChatBlockInWindow(win)
	if chatBlk == nil {
		return false
	}
	ownerKey := kit.FirstNonEmptyString(chatBlk.SessionID, chatBlk.ID)
	savedPath, err := h.a.chatCtrl().AgentSavePastedBytes(ownerKey, "rd-snapshot", ".png", pngBytes)
	if err != nil {
		return false
	}
	name := filepath.Base(savedPath)
	if clean := strings.TrimSpace(windowTitle); clean != "" {
		name = clean + ".png"
	}
	h.a.chatCtrl().AgentAttachMedia(chatBlk.ID, agentproto.MediaInput{
		Kind:     agentproto.MediaKindLocalImage,
		Path:     savedPath,
		Name:     name,
		Detail:   agentproto.ImageDetailAuto,
		MimeType: "image/png",
	})
	if h.a.wsCtrl().UsesPhoneSessionRoot() {
		h.a.wsCtrl().EnterPhoneThreadView()
	}
	h.a.shell().QueueToast("success", h.a.msg().MobileRDSnapshotSentToast(), "")
	h.a.invalidateAllWindows()
	return true
}

func (h *workspaceHost) SessionDevices(tx locales.Messages, sess agentproto.Session) kit.SessionDevices {
	return h.a.chatCtrl().SessionDevices(tx, sess)
}
