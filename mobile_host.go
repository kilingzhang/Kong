package main

import (
	"fmt"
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

	hostCardsValid bool
	hostCardsSig   uint64
	hostCardsLoc   string
	hostCards      []kit.MobileHostCardItem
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
		mix(uint64(s.PendingCount))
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
			if tp := h.a.translation().PrefsForSession(s.ID); tp.Enabled {
				mixString(tp.ReadingMode)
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

func (h *workspaceHost) MobileTotalPendingCount() int {
	if h == nil || h.a == nil {
		return 0
	}
	total := 0
	for _, sess := range h.a.chatCtrl().AgentVisibleSessions() {
		if sess.ArchivedAt != nil || sess.SettledAt != nil {
			continue
		}
		if sv := h.a.chatCtrl().State.Sessions[sess.ID]; sv != nil && len(sv.PendingRequests) > 0 {
			total += len(sv.PendingRequests)
			continue
		}
		if sess.PendingCount > 0 {
			total += sess.PendingCount
		}
	}
	return total
}

func (h *workspaceHost) MobileRespondApproval(sessionID, requestID string, decision agentproto.RequestDecision) {
	if h == nil || h.a == nil {
		return
	}
	h.a.chatCtrl().AgentRespondRequest(sessionID, requestID, decision)
}

func (h *workspaceHost) MobileHostCards(tx locales.Messages) []kit.MobileHostCardItem {
	if h == nil || h.a == nil {
		return nil
	}
	rds := h.a.remoteDesktop().ResidentSessions()
	// Hash resident desktop identities, not just the count, so swapping one
	// device for another cannot reuse stale host cards.
	rdIDs := make([]string, 0, len(rds))
	for _, rd := range rds {
		rdIDs = append(rdIDs, rd.HostID+"\x00"+rd.Key)
	}
	slices.Sort(rdIDs)
	var rdSig uint64 = 14695981039346656037
	for _, id := range rdIDs {
		for i := 0; i < len(id); i++ {
			rdSig = (rdSig ^ uint64(id[i])) * 1099511628211
		}
		rdSig = (rdSig ^ 0xff) * 1099511628211
	}
	sig := h.mobileFeedSignature() ^ rdSig
	if h.a.wsCtrl().IsDesktopPlatform() {
		sig ^= 0x55aa
	}
	if h.a.gwMgr().HasControlBackendFor(localServerID) {
		sig ^= 0x1337
	}
	loc := h.a.prefs.Interface.Language
	if h.feedCache.hostCardsValid && h.feedCache.hostCardsSig == sig && h.feedCache.hostCardsLoc == loc {
		return h.feedCache.hostCards
	}
	runningByServer := make(map[string]int)
	for _, sess := range h.a.chatCtrl().AgentVisibleSessions() {
		if sess.ArchivedAt == nil && sess.Status == "running" {
			runningByServer[kit.AgentSessionServerID(sess)]++
		}
	}
	rdActiveByHost := make(map[string]bool)
	for _, rd := range rds {
		if rd.HostID != "" {
			rdActiveByHost[rd.HostID] = true
		}
		if rd.Key != "" {
			rdActiveByHost[rd.Key] = true
		}
	}

	isDesktop := h.a.wsCtrl().IsDesktopPlatform()
	var out []kit.MobileHostCardItem
	if h.a.gwMgr().HasControlBackendFor(localServerID) || isDesktop {
		conn, _ := h.a.gwMgr().RemoteConnSnapshot(localServerID)
		lbl := kit.DisplayHostLabel(h.a.gwMgr().LocalDeviceName())
		// The computer a phone goes through is not local to it: its card
		// names the road only once the link reports one.
		route := ""
		var ingressHostID string
		if conn.Status.NodeCard != nil {
			ingressHostID = strings.TrimSpace(conn.Status.NodeCard.HostID)
		}
		if !isDesktop {
			gwID, gwLabel, gwRoute, _, _ := h.a.gwMgr().ActiveGatewaySummary()
			var cardLabel, cardHostname string
			if conn.Status.NodeCard != nil {
				cardLabel = conn.Status.NodeCard.Label
				cardHostname = conn.Status.NodeCard.Capabilities.Hostname
			}
			lbl = kit.FirstDisplayHostLabel(gwLabel, cardLabel, cardHostname, h.a.gwMgr().ServerLabelOrEmpty(localServerID))
			if strings.TrimSpace(gwRoute) != "" {
				route = strings.TrimSpace(gwRoute)
			}
			if ingressHostID == "" {
				ingressHostID = strings.TrimSpace(gwID)
			}
		}
		if lbl == "" {
			if isDesktop {
				lbl = tx.ServerThisDeviceHeading()
			} else {
				lbl = tx.GatewayIngressTitle()
			}
		}
		rdActive := rdActiveByHost[localServerID] || (ingressHostID != "" && rdActiveByHost[ingressHostID])
		item := buildMobileHostCard(mobileHostCardInput{
			label:          lbl,
			id:             localServerID,
			hostID:         ingressHostID,
			isLocal:        isDesktop,
			conn:           conn,
			card:           conn.Status.NodeCard,
			transportLabel: kit.TransportBadgeText(tx, route),
			runningCount:   runningByServer[localServerID],
			rdActive:       rdActive,
		})
		out = append(out, item)
	}
	for _, rec := range h.a.gwMgr().RemoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		conn, _ := h.a.gwMgr().RemoteConnSnapshot(rec.ID)
		transportLabel := ""
		if conn.Connected {
			transportLabel = kit.TransportBadgeText(tx, conn.LinkPath)
		}
		card := rec.Card
		if card == nil {
			card = conn.Status.NodeCard
		}
		var cardLabel, cardHostname string
		if card != nil {
			cardLabel = card.Label
			cardHostname = card.Capabilities.Hostname
		}
		lbl := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), rec.Label, cardLabel, cardHostname, h.a.gwMgr().ServerLabelOrEmpty(rec.ID))
		hostID := kit.FirstNonEmptyString(rec.HostID, rec.ID)
		rdActive := rdActiveByHost[rec.ID] || rdActiveByHost[hostID]
		item := buildMobileHostCard(mobileHostCardInput{
			label:          lbl,
			id:             rec.ID,
			hostID:         hostID,
			conn:           conn,
			card:           card,
			transportLabel: transportLabel,
			runningCount:   runningByServer[rec.ID],
			rdActive:       rdActive,
		})
		out = append(out, item)
	}
	if !isDesktop {
		known := make(map[string]bool, len(out)*2)
		for _, item := range out {
			for _, key := range []string{item.ID, item.HostID} {
				if key = strings.ToLower(strings.TrimSpace(key)); key != "" {
					known[key] = true
				}
			}
		}
		out = append(out, h.mobileBootstrapHostCards(tx, runningByServer, rdActiveByHost, known)...)
	}
	h.feedCache.hostCardsValid = true
	h.feedCache.hostCardsSig = sig
	h.feedCache.hostCardsLoc = loc
	h.feedCache.hostCards = out
	return out
}

func (h *workspaceHost) mobileBootstrapHostCards(tx locales.Messages, runningByServer map[string]int, rdActiveByHost map[string]bool, known map[string]bool) []kit.MobileHostCardItem {
	if h == nil || h.a == nil || h.a.gw.BootstrapStore == nil {
		return nil
	}
	gateways := h.a.gw.BootstrapStore.List()
	if len(gateways) == 0 {
		return nil
	}
	activeID, gwLabel, gwRoute, _, _ := h.a.gwMgr().ActiveGatewaySummary()
	selectedID := strings.TrimSpace(h.a.gw.BootstrapStore.SelectedGatewayID())
	localConn, _ := h.a.gwMgr().RemoteConnSnapshot(kit.LocalServerID)
	selectedKey := ""
	for _, gw := range gateways {
		for _, want := range []string{strings.TrimSpace(activeID), selectedID} {
			if want != "" && (strings.EqualFold(gw.ID, want) || (gw.HostID != "" && strings.EqualFold(gw.HostID, want))) {
				selectedKey = strings.ToLower(strings.TrimSpace(kit.FirstNonEmptyString(gw.ID, gw.HostID)))
				break
			}
		}
		if selectedKey != "" {
			break
		}
	}
	out := make([]kit.MobileHostCardItem, 0, len(gateways))
	seen := make(map[string]bool, len(gateways)*2)
	for _, gw := range gateways {
		duplicate := false
		for _, key := range []string{gw.ID, gw.HostID} {
			key = strings.ToLower(strings.TrimSpace(key))
			if key != "" && (known[key] || seen[key]) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		for _, key := range []string{gw.ID, gw.HostID} {
			if key = strings.ToLower(strings.TrimSpace(key)); key != "" {
				seen[key] = true
			}
		}
		isSelected := selectedKey != "" &&
			(strings.EqualFold(strings.ToLower(strings.TrimSpace(gw.ID)), selectedKey) ||
				(gw.HostID != "" && strings.EqualFold(strings.ToLower(strings.TrimSpace(gw.HostID)), selectedKey)))
		hostID := kit.FirstNonEmptyString(gw.HostID, gw.ID)
		var conn gateway.ServerConnState
		transportLabel := ""
		if isSelected {
			conn = localConn
			conn.Connected = false
			transportLabel = kit.TransportBadgeText(tx, gwRoute)
		}
		var cardLabel, cardHostname string
		if gw.Card != nil {
			cardLabel = gw.Card.Label
			cardHostname = gw.Card.Capabilities.Hostname
		}
		lbl := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), gw.Label, cardLabel, cardHostname)
		if isSelected && strings.TrimSpace(gwLabel) != "" {
			lbl = kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), gw.Label, cardLabel, cardHostname, gwLabel)
		}
		running := max(runningByServer[gw.ID], runningByServer[hostID])
		if isSelected {
			running = max(running, runningByServer[kit.LocalServerID])
		}
		rdActive := rdActiveByHost[gw.ID] || rdActiveByHost[hostID] || (isSelected && rdActiveByHost[kit.LocalServerID])
		item := buildMobileHostCard(mobileHostCardInput{
			label:          lbl,
			id:             gw.ID,
			hostID:         hostID,
			conn:           conn,
			card:           gw.Card,
			transportLabel: transportLabel,
			runningCount:   running,
			rdActive:       rdActive,
		})
		if isSelected {
			out = append([]kit.MobileHostCardItem{item}, out...)
		} else {
			out = append(out, item)
		}
	}
	return out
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

type mobileHostCardInput struct {
	label          string
	id             string
	hostID         string
	isLocal        bool
	conn           gateway.ServerConnState
	card           *kongproto.NodeCard
	transportLabel string
	runningCount   int
	rdActive       bool
}

func buildMobileHostCard(in mobileHostCardInput) kit.MobileHostCardItem {
	item := kit.MobileHostCardItem{
		ID:             in.id,
		HostID:         in.hostID,
		Label:          kit.DisplayHostLabel(in.label),
		TransportLabel: in.transportLabel,
		Online:         in.conn.Connected,
		// A connected host is online, whatever a connect in flight says, so
		// the status text and the dot never disagree.
		Connecting:   in.conn.Connecting && !in.conn.Connected,
		IsLocal:      in.isLocal,
		RDActive:     in.rdActive,
		RunningCount: in.runningCount,
	}
	if in.card != nil {
		item.Platform = kit.FirstNonEmptyString(in.card.Platform, in.card.Capabilities.OS)
		if in.card.Hardware != nil {
			item.Chip = strings.TrimSpace(in.card.Hardware.Chip)
			if in.card.Hardware.MemoryBytes > 0 {
				gb := float64(in.card.Hardware.MemoryBytes) / (1024 * 1024 * 1024)
				item.MemoryLabel = fmt.Sprintf("%.0f GB", gb)
			}
		}
		if item.Chip == "" {
			item.Chip = strings.TrimSpace(in.card.Capabilities.Arch)
		}
	}
	return item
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

func (h *workspaceHost) MobileOpenRemoteDesktopHost(hostID string, viewMode string) {
	if h == nil || h.a == nil {
		return
	}
	target := strings.TrimSpace(hostID)
	unresolvedLocal := !h.a.wsCtrl().IsDesktopPlatform() && strings.EqualFold(target, kit.LocalServerID)
	if unresolvedLocal {
		if gwID, _, _, _, _ := h.a.gwMgr().ActiveGatewaySummary(); strings.TrimSpace(gwID) != "" {
			target = strings.TrimSpace(gwID)
			unresolvedLocal = false
		}
	}
	for _, rec := range h.a.gwMgr().RemoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if target == "" || strings.EqualFold(rec.ID, target) || strings.EqualFold(rec.HostID, target) {
			h.a.remoteDesktop().OpenHostWithViewMode(rec, viewMode)
			return
		}
	}
	for _, rec := range h.a.remoteDesktop().EnabledHosts() {
		if target == "" || unresolvedLocal || strings.EqualFold(rec.ID, target) || strings.EqualFold(rec.HostID, target) {
			h.a.remoteDesktop().OpenHostWithViewMode(rec, viewMode)
			return
		}
	}
	if !h.a.wsCtrl().IsDesktopPlatform() && h.a.gw.BootstrapStore != nil {
		var matched *gateway.BootstrapGateway
		selectedID := strings.TrimSpace(h.a.gw.BootstrapStore.SelectedGatewayID())
		for _, gw := range h.a.gw.BootstrapStore.List() {
			gwCopy := gw
			if target == "" || unresolvedLocal {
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
			h.a.remoteDesktop().OpenHostWithViewMode(hostRecordFromBootstrapGateway(*matched), viewMode)
			return
		}
	}
	h.MobileOpenJoinEntry()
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

func (h *workspaceHost) MobileOpenJoinEntry() {
	if h == nil || h.a == nil {
		return
	}
	if !h.a.wsCtrl().IsDesktopPlatform() {
		h.a.openMobileQRScanner()
		return
	}
	h.a.settingsCtrl().OpenSettingsCategory("devices")
	h.a.openSettings()
}

func (h *workspaceHost) MobileOpenNetworkPage() {
	if h == nil || h.a == nil {
		return
	}
	h.a.subsystems.devices.OpenNetworkPage()
}

func (h *workspaceHost) MobileOpenDevicePage(serverID string) {
	if h == nil || h.a == nil {
		return
	}
	h.a.subsystems.devices.OpenDevicePage(normalizeServerID(serverID))
}

func (h *workspaceHost) MobileUserProjects() []agentproto.Project {
	if h == nil || h.a == nil {
		return nil
	}
	return h.a.sidebarUI().ProjectsByRecentUse(h.a.chatCtrl().AgentUserProjects())
}

func (h *workspaceHost) MobileVisibleSessions() []agentproto.Session {
	if h == nil || h.a == nil {
		return nil
	}
	return h.a.chatCtrl().AgentVisibleSessions()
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
