package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (h *workspaceHost) MobilePendingApprovalItems(tx locales.Messages) []kit.MobileApprovalCardItem {
	if h == nil || h.a == nil {
		return nil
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
		hostLbl := h.a.gwMgr().ServerLabel(sid)
		engLbl := h.a.settingsCtrl().EngineDisplayLabel(tx, sess.EffectiveEngine())
		req := sv.PendingRequests[0]
		title, summary, cmdPreview, danger := describeMobilePendingRequest(tx, req)
		sessTitle := sess.Title
		if strings.TrimSpace(sessTitle) == "" {
			sessTitle = tx.AgentNewSession()
		}
		out = append(out, kit.MobileApprovalCardItem{
			SessionID:      sess.ID,
			SessionTitle:   sessTitle,
			HostLabel:      hostLbl,
			Branch:         strings.TrimSpace(sess.Branch),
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
	return out
}

func describeMobilePendingRequest(tx locales.Messages, req agentproto.PendingRequest) (title, summary, cmdPreview string, danger bool) {
	title = tx.AgentReqCommandTitle()
	switch req.Kind {
	case agentproto.PendingRequestCommandExecution:
		title = tx.AgentReqCommandTitle()
		cmdPreview = strings.TrimSpace(req.Command)
		summary = strings.TrimSpace(req.Reason)
		if summary == "" {
			summary = strings.TrimSpace(req.Cwd)
		}
	case agentproto.PendingRequestFileChange:
		title = tx.AgentReqFileChangeTitle()
		summary = strings.TrimSpace(req.Reason)
		if len(req.Changes) > 0 {
			cmdPreview = strings.TrimSpace(req.Changes[0].Path)
		}
	case agentproto.PendingRequestPermissions:
		title = tx.AgentReqPermissionsTitle()
		summary = strings.TrimSpace(req.Reason)
	case agentproto.PendingRequestUserInput:
		title = tx.AgentReqUserInputTitle()
		if len(req.Questions) > 0 {
			summary = strings.TrimSpace(req.Questions[0].Question)
		}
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
	runningByServer := make(map[string]int)
	for _, sess := range h.a.chatCtrl().AgentVisibleSessions() {
		if sess.ArchivedAt == nil && sess.Status == "running" {
			runningByServer[kit.AgentSessionServerID(sess)]++
		}
	}
	rdActiveByHost := make(map[string]bool)
	for _, rd := range h.a.remoteDesktop().ResidentSessions() {
		if rd.HostID != "" {
			rdActiveByHost[rd.HostID] = true
		}
		if rd.Key != "" {
			rdActiveByHost[rd.Key] = true
		}
	}

	var out []kit.MobileHostCardItem
	if h.a.gwMgr().HasControlBackendFor(localServerID) || h.a.wsCtrl().IsDesktopPlatform() {
		conn, _ := h.a.gwMgr().RemoteConnSnapshot(localServerID)
		item := buildMobileHostCard(mobileHostCardInput{
			label:          h.a.gwMgr().LocalDeviceName(),
			id:             localServerID,
			isLocal:        true,
			conn:           conn,
			card:           conn.Status.NodeCard,
			transportLabel: kit.TransportBadgeText(tx, "local"),
			runningCount:   runningByServer[localServerID],
		})
		out = append(out, item)
	}
	for _, rec := range h.a.gwMgr().RemoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		conn, _ := h.a.gwMgr().RemoteConnSnapshot(rec.ID)
		kind := h.a.gwMgr().HostTransportKind(rec, conn)
		card := rec.Card
		if card == nil {
			card = conn.Status.NodeCard
		}
		lbl := kit.FirstNonEmptyString(h.a.gwMgr().ServerLabel(rec.ID), rec.Label, rec.HostID, rec.ID)
		hostID := kit.FirstNonEmptyString(rec.HostID, rec.ID)
		rdActive := rdActiveByHost[rec.ID] || rdActiveByHost[hostID]
		item := buildMobileHostCard(mobileHostCardInput{
			label:          lbl,
			id:             rec.ID,
			hostID:         hostID,
			conn:           conn,
			card:           card,
			transportLabel: kit.TransportBadgeText(tx, kind),
			runningCount:   runningByServer[rec.ID],
			rdActive:       rdActive,
		})
		out = append(out, item)
	}
	return out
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
		Label:          in.label,
		TransportLabel: in.transportLabel,
		Online:         in.conn.Connected,
		Connecting:     in.conn.Connecting,
		IsLocal:        in.isLocal,
		RDActive:       in.rdActive,
		RunningCount:   in.runningCount,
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
			Label:            s.Label,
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
		if target == "" || strings.EqualFold(rec.ID, target) || strings.EqualFold(rec.HostID, target) {
			h.a.remoteDesktop().OpenHostWithViewMode(rec, viewMode)
			return
		}
	}
	h.MobileOpenPairHostEntry()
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

func (h *workspaceHost) MobileOpenPairHostEntry() {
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

func (h *workspaceHost) MobileUserProjects() []agentproto.Project {
	if h == nil || h.a == nil {
		return nil
	}
	return h.a.chatCtrl().AgentUserProjects()
}

func (h *workspaceHost) MobileVisibleSessions() []agentproto.Session {
	if h == nil || h.a == nil {
		return nil
	}
	return h.a.chatCtrl().AgentVisibleSessions()
}

func (h *workspaceHost) MobileServerLabel(serverID string) string {
	if h == nil || h.a == nil {
		return serverID
	}
	return h.a.gwMgr().ServerLabel(serverID)
}

func (h *workspaceHost) MobileEngineDisplayLabel(tx locales.Messages, engine string) string {
	if h == nil || h.a == nil {
		return engine
	}
	return h.a.settingsCtrl().EngineDisplayLabel(tx, engine)
}

func (h *workspaceHost) MobileAvailableEngines(tx locales.Messages, projectID string) []kit.MobileEngineOption {
	if h == nil || h.a == nil {
		return nil
	}
	sid := localServerID
	if strings.TrimSpace(projectID) != "" {
		sid, _ = kit.SplitServerEntityID(projectID)
	}
	sc := h.a.settingsCtrl()
	candidates := []string{
		agentproto.EngineCodex,
		agentproto.EngineClaude,
		agentproto.EngineAntigravity,
		agentproto.EngineOpenCode,
		agentproto.EngineCursor,
		agentproto.EnginePi,
		agentproto.EngineKimi,
	}
	out := make([]kit.MobileEngineOption, 0, len(candidates))
	for _, drv := range candidates {
		installed, known := sc.EngineInstalledStatusForServer(sid, drv)
		if !installed && known && drv != agentproto.EngineCodex {
			continue
		}
		if !installed && !known && drv != agentproto.EngineCodex && drv != agentproto.EngineClaude {
			continue
		}
		out = append(out, kit.MobileEngineOption{
			ID:        drv,
			Label:     sc.EngineDisplayLabel(tx, drv),
			Installed: installed,
		})
	}
	return out
}

func (h *workspaceHost) MobileOpenSessionInThread(sessionID string) {
	if h == nil || h.a == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return
	}
	chatBlk := h.a.chatCtrl().PrimaryChatBlockInWindow(win)
	if chatBlk != nil {
		h.a.chatCtrl().SwitchBlockSession(chatBlk, sessionID)
		win.FocusedBlockID = chatBlk.ID
	}
	h.a.wsCtrl().EnterPhoneThreadView()
	h.a.invalidateAllWindows()
}

func (h *workspaceHost) MobileCreateCrossDeviceSession(projectID, branch, engine, prompt string, useWorktree bool) string {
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
	wl := wsCtrl.EnsureLayout()
	win := wl.ActiveWindow()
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
		if strings.TrimSpace(engine) != "" {
			pv.PickerUI.EngineOverride = strings.TrimSpace(engine)
		}
		if useWorktree {
			pv.WtPicker.Mode = agentproto.WorkspaceStrategyWorktree
			if strings.TrimSpace(branch) != "" {
				pv.WtPicker.BaseBranch = strings.TrimSpace(branch)
			}
		} else {
			pv.WtPicker.Mode = agentproto.WorkspaceStrategyLocal
		}
		if trimmed := strings.TrimSpace(prompt); trimmed != "" {
			chatCtrl.AgentSubmitPrompt(targetID, trimmed, false)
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

func (h *workspaceHost) MobileStartSideChatWithPrompt(chatBlockID, prompt string) {
	if h == nil || h.a == nil || chatBlockID == "" {
		return
	}
	wsCtrl := h.a.wsCtrl()
	prevModal := wsCtrl.PhoneShell.ActiveModal
	prevTab := wsCtrl.PhoneShell.WorkspaceSheetTab
	h.a.companion().StartSideChat(chatBlockID, prompt)
	if prevModal == kit.PhoneModalWorkspace {
		wsCtrl.PhoneShell.ActiveModal = kit.PhoneModalWorkspace
		wsCtrl.PhoneShell.WorkspaceSheetTab = prevTab
	}
}

func (h *workspaceHost) MobilePromoteSideChat(sessionID string) {
	if h == nil || h.a == nil || sessionID == "" {
		return
	}
	h.a.companion().PromoteSideChat(sessionID)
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

func (h *workspaceHost) RDRenderCompactStage(c *ui.Context, p kit.Palette, availW, availH float32) bool {
	if h == nil || h.a == nil {
		return false
	}
	return h.a.remoteDesktop().RenderCompactStage(c, p, availW, availH)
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
