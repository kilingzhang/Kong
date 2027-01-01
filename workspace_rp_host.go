package main

import (
	chat "kong/internal/ui/chat"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	browserui "kong/internal/ui/browser"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/kit"
	"kong/internal/ui/remotedesktop"
	"kong/internal/ui/simdevices"
	terminalui "kong/internal/ui/terminal"
	threaddetails "kong/internal/ui/threaddetails"
	"kong/internal/ui/workspace"
	"kong/locales"
)

func (a *app) termClearIcon() kit.IconRef {
	return terminalui.ClearIcon
}

func threaddetailsHeaderArgs(t *ui.Theme, p kit.Palette, tx locales.Messages, actionTone ui.Color, actionGap float32, canClosePane bool, leafW float32) threaddetails.HeaderActionsArgs {
	return threaddetails.HeaderActionsArgs{
		Theme:            t,
		Palette:          p,
		Tx:               tx,
		HeaderActionTone: actionTone,
		ActionGap:        actionGap,
		CanClosePane:     canClosePane,
		LeafW:            leafW,
	}
}

func (h *workspaceHost) RootCompanionParentID(sessionID string) string {
	return h.a.companion().RootCompanionParentID(sessionID)
}
func (h *workspaceHost) PruneSideChatTabs(blockID string) bool {
	return h.a.companion().PruneSideChatTabs(blockID)
}
func (h *workspaceHost) SideChatDisabledReason(tx locales.Messages, chatBlockID string) string {
	return h.a.companion().SideChatDisabledReason(tx, chatBlockID)
}
func (h *workspaceHost) SideChatAttentionKind(sessionID string) string {
	sess, ok := h.a.chatCtrl().AgentFindSession(sessionID)
	if !ok {
		return ""
	}
	return h.a.companion().SideChatAttentionKind(sess)
}
func (h *workspaceHost) StartSideChat(chatBlockID, arg string) {
	h.a.companion().StartSideChat(chatBlockID, arg)
}
func (h *workspaceHost) DraftSideChatPreviewSession(blockID string) (agentproto.Session, bool) {
	return h.a.companion().DraftSideChatPreviewSession(blockID)
}
func (h *workspaceHost) RenderSideChatHeader(c *ui.Context, opts workspace.SideChatHeaderOpts) {
	hdrArgs := companionui.HeaderArgs{
		Palette:          opts.Pal,
		Tones:            h.a.agentChatTones(opts.Theme, opts.Pal),
		Tx:               opts.Tx,
		BlockID:          opts.Blk.ID,
		Session:          opts.Sess,
		LeafW:            opts.LeafW,
		HeaderActionTone: opts.ActionTone,
		ShowUnzoom:       opts.ShowUnzoom,
		ShowClose:        opts.ShowClose,
	}
	if opts.Sess.IsSideChat() {
		h.a.companion().RenderSideChatHeader(c, hdrArgs)
		return
	}
	if ctrl := h.a.chatCtrl(); ctrl.AgentMayShowInList(opts.Sess) {
		hdrArgs.InList = agentproto.InUserList(&opts.Sess)
		hdrArgs.OnList = func() { ctrl.AgentSetSessionShowInSessions(opts.Sess.ID, !hdrArgs.InList) }
	}
	h.a.companion().RenderHelperHeader(c, hdrArgs)
}
func (h *workspaceHost) FormatSubagentSessionTitle(sess agentproto.Session) string {
	return companionui.FormatSubagentSessionTitle(sess)
}
func (h *workspaceHost) SubagentProviderIcon(sess agentproto.Session) kit.IconRef {
	return companionui.SubagentProviderIcon(sess.UserSelection.Model, sess.EffectiveEngine())
}

func (h *workspaceHost) GitPanelRenderBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blockID string, fadeContent bool, paneW float32) {
	h.a.gitPanel().RenderBlock(c, t, p, m, blockID, fadeContent, paneW)
}
func (h *workspaceHost) GitPanelRefreshPane(blockID string, force bool) {
	h.a.gitPanel().RefreshPane(blockID, force)
}
func (h *workspaceHost) GitPanelInitDiff(blockID, sid, root, base string) {
	gp := h.a.gitPanel().EnsurePane(blockID)
	gp.ServerID = sid
	gp.RootPath = root
	gp.BaseRef = base
}
func (h *workspaceHost) GitPanelToggleSoftWrap(blockID string) {
	if gp := h.a.gitPanel().Pane(blockID); gp != nil {
		gp.SoftWrap = !gp.SoftWrap
	}
}
func (h *workspaceHost) GitPanelSoftWrap(blockID string) bool {
	if gp := h.a.gitPanel().Pane(blockID); gp != nil {
		return gp.SoftWrap
	}
	return false
}
func (h *workspaceHost) GitSummary(sid, root, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	return h.a.chatCtrl().AgentGitSummaryForServer(sid, root, baseRef, force)
}

func (h *workspaceHost) LastGitSummary(sid, root, baseRef string) kongrpc.FSGitSummaryOutput {
	return h.a.chatCtrl().LastGitSummary(sid, root, baseRef)
}

func (h *workspaceHost) DestroyPanelSelection(blockID string) {
	h.a.chatCtrl().DestroyPanelSelection(blockID)
}
func (h *workspaceHost) AttachPanelSelectable(c *ui.Context, rpID string, source kit.TextSelectionSource, col ui.Element) {
	h.a.chatCtrl().AttachPanelSelectable(c, rpID, source, col)
}
func (h *workspaceHost) RenderPanelSelectionOverlay(c *ui.Context, host ui.Element, opts workspace.PanelSelectionOverlayOpts) {
	h.a.chatCtrl().RenderPanelSelectionOverlay(c, host, chat.PanelSelectionOverlayArgs{
		T: opts.Theme, P: opts.Pal, Tones: opts.Tones, Tx: opts.Tx,
		Blk: opts.Blk, OwnerChat: opts.OwnerChat, SurfaceKey: opts.SurfaceKey,
	})
}

func (h *workspaceHost) WireSupportsEngine(engine string) bool {
	return wireinspector.SupportsEngine(engine)
}
func (h *workspaceHost) WireFetchTrace(sessionID string, force bool) {
	h.a.wireInspector().FetchTrace(sessionID, force)
}
func (h *workspaceHost) WireRenderBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, fadeContent bool, paneW float32) {
	if blk == nil {
		return
	}
	h.a.wireInspector().RenderBlock(c, t, p, m, wireinspector.BlockRef{
		ID:             blk.ID,
		SessionID:      blk.SessionID,
		OwnerSessionID: blk.OwnerSessionID,
	}, fadeContent, paneW)
}
func (h *workspaceHost) CloseWireInspectorBlock(blk *kit.UIBlock) {
	h.a.closeWireInspectorBlock(blk)
}

func (h *workspaceHost) BrowserNewPage(title, url, nodeID string) any {
	page := &browserui.PageSurface{Title: title, BrowserURL: url, BrowserDraft: url, BrowserNodeID: nodeID}
	page.SetComputer(h.a.subsystems.browser.ComputerLabel(nodeID), h.a.subsystems.browser.RemoteServer(nodeID))
	return page
}
func (h *workspaceHost) BrowserDestroyPage(page any) {
	h.a.subsystems.browser.Destroy(browserPage(page))
}
func (h *workspaceHost) BrowserNavigate(page any, rawURL string) {
	h.a.subsystems.browser.Navigate(browserPage(page), rawURL)
}
func (h *workspaceHost) BrowserPageTitle(page any) string {
	return browserPage(page).TabTitle(h.a.msg())
}
func (h *workspaceHost) BrowserPageURL(page any) string {
	if p := browserPage(page); p != nil {
		return p.BrowserURL
	}
	return ""
}
func (h *workspaceHost) BrowserFocusAddress(page any) {
	h.a.subsystems.browser.FocusAddress(browserPage(page))
}
func (h *workspaceHost) BrowserReloadPage(page any) {
	h.a.subsystems.browser.ReloadPage(browserPage(page))
}
func (h *workspaceHost) BrowserHandleFindShortcut(page any, op string) bool {
	return h.a.subsystems.browser.HandleFindShortcut(browserPage(page), op)
}
func (h *workspaceHost) BrowserPageStreams(page any) bool {
	pg := browserPage(page)
	return pg != nil && pg.Remote != nil
}
func (h *workspaceHost) BrowserFindOpen(page any) bool {
	return h.a.subsystems.browser.FindOpen(browserPage(page))
}
func (h *workspaceHost) BrowserRenderPanel(c *ui.Context, pageAny any, opts workspace.BrowserRenderOpts) any {
	page := browserPage(pageAny)
	if page == nil {
		page = &browserui.PageSurface{}
	}
	h.a.subsystems.browser.RenderPanel(c, page, browserui.PanelOpts{
		Theme:          opts.Theme,
		Palette:        opts.Pal,
		SecondaryTone:  opts.Tones.Secondary,
		TertiaryTone:   opts.Tones.Tertiary,
		PopoverBorder:  opts.Surf.PopoverBorder,
		HeaderHairline: opts.Surf.HeaderHairline,
		SegmentTrackBg: opts.Surf.SegmentTrackBg,
		Tx:             opts.Tx,
		SurfaceID:      opts.SurfID,
		ServerID:       opts.ServerID,
		AnchorBlockID:  opts.AnchorBlockID,
		HostLabel:      opts.HostLabel,
		MonoFont:       opts.MonoFont,
		DevServerPorts: opts.DevPorts,
		PaneWidth:      opts.PaneWidth,
		OnSyncSurface: func(_ *browserui.PageSurface) {
			if opts.OnSync != nil {
				opts.OnSync()
			}
		},
	})
	return page
}

func (h *workspaceHost) OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	return h.a.openInternalBrowserURL(anchorBlockID, serverID, rawURL)
}

func (h *workspaceHost) SimDevDetachView(devViewPtr *any) {
	if devViewPtr == nil {
		return
	}
	if dv, _ := (*devViewPtr).(*simdevices.SurfaceViewerState); dv != nil {
		h.a.subsystems.simDevices.DetachSurfaceView(dv)
	}
}
func (h *workspaceHost) SimDevEnsureLoaded(sid string) {
	h.a.subsystems.simDevices.EnsureStateLoaded(sid, false)
}
func (h *workspaceHost) SimDevPauseOtherViews(surfs []*workspace.RightPanelSurface, activeID string) {
	for _, s := range surfs {
		if s == nil || s.ID == activeID || s.Kind != workspace.RPKindDevice {
			continue
		}
		h.SimDevPauseView(s.DevView)
	}
}
func (h *workspaceHost) SimDevPauseView(devViewAny any) {
	dv, _ := devViewAny.(*simdevices.SurfaceViewerState)
	if dv != nil && dv.DeviceView != nil && !dv.DeviceView.IsDestroyed() && !dv.DeviceViewPaused {
		dv.DeviceViewPaused = true
		h.a.subsystems.simDevices.EvalWebView(dv.DeviceView, "window.__kongDevice && window.__kongDevice.pause()")
	}
}
func (h *workspaceHost) SimDevRenderPanelSurface(c *ui.Context, opts workspace.SimDevPanelSurfaceOpts) {
	var dv *simdevices.SurfaceViewerState
	if opts.DevView != nil {
		dv, _ = (*opts.DevView).(*simdevices.SurfaceViewerState)
		if dv == nil {
			dv = &simdevices.SurfaceViewerState{}
			*opts.DevView = dv
		}
	}
	var dm *simdevices.SurfaceToolsDraftState
	if opts.DevMenus != nil {
		dm, _ = (*opts.DevMenus).(*simdevices.SurfaceToolsDraftState)
		if dm == nil {
			dm = &simdevices.SurfaceToolsDraftState{}
			*opts.DevMenus = dm
		}
	}
	h.a.subsystems.simDevices.RenderPanelSurface(c, simdevices.PanelSurfaceCtx{
		Theme:     opts.Theme,
		Palette:   opts.Pal,
		Tones:     simdevices.ChatTones{Secondary: opts.Tones.Secondary, Tertiary: opts.Tones.Tertiary},
		Surfaces:  opts.Surf,
		Tx:        opts.Tx,
		RPID:      opts.RPID,
		SurfaceID: opts.SurfID,
		Title:     opts.Title,
		View:      dv,
		Menus:     dm,
		ThreadID:  opts.ThreadID,
		AnchorID:  opts.AnchorID,
		ServerID:  opts.ServerID,
	})
}
func (h *workspaceHost) SimDevTargetKey(devViewAny any) (string, bool) {
	dv, _ := devViewAny.(*simdevices.SurfaceViewerState)
	if dv == nil || dv.DeviceTarget == nil {
		return "", false
	}
	return dv.DeviceTarget.Key(), true
}
func (h *workspaceHost) SimDevCloneTarget(devViewAny any) any {
	dv, _ := devViewAny.(*simdevices.SurfaceViewerState)
	if dv == nil || dv.DeviceTarget == nil {
		return nil
	}
	cp := *dv.DeviceTarget
	return &cp
}
func (h *workspaceHost) SimDevInitUnassignedView(devViewPtr *any, presentation string) {
	if devViewPtr == nil {
		return
	}
	dv, _ := (*devViewPtr).(*simdevices.SurfaceViewerState)
	if dv == nil {
		dv = &simdevices.SurfaceViewerState{}
		*devViewPtr = dv
	}
	if presentation != "" {
		dv.DevicePresentation = presentation
	}
}
func (h *workspaceHost) SimDevTargetKeyFromRef(targetAny any) string {
	switch t := targetAny.(type) {
	case simdevices.TargetRef:
		return t.Key()
	case *simdevices.TargetRef:
		if t != nil {
			return t.Key()
		}
	}
	return ""
}
func (h *workspaceHost) SimDevTargetName(targetAny any) string {
	switch t := targetAny.(type) {
	case simdevices.TargetRef:
		return strings.TrimSpace(t.Name)
	case *simdevices.TargetRef:
		if t != nil {
			return strings.TrimSpace(t.Name)
		}
	}
	return ""
}
func (h *workspaceHost) SimDevRefreshDetailAsync(targetAny any, force bool) {
	switch t := targetAny.(type) {
	case simdevices.TargetRef:
		h.a.subsystems.simDevices.RefreshDetailAsync(t.ServerID, t.HostID, t.DeviceID, force)
	case *simdevices.TargetRef:
		if t != nil {
			h.a.subsystems.simDevices.RefreshDetailAsync(t.ServerID, t.HostID, t.DeviceID, force)
		}
	}
}
func (h *workspaceHost) SimDevRefreshDetailFromView(devViewAny any, force bool) {
	dv, _ := devViewAny.(*simdevices.SurfaceViewerState)
	if dv != nil && dv.DeviceTarget != nil {
		t := dv.DeviceTarget
		h.a.subsystems.simDevices.RefreshDetailAsync(t.ServerID, t.HostID, t.DeviceID, force)
	}
}
func (h *workspaceHost) SimDevNewTargetView(targetAny any, presentation string) any {
	var cp *simdevices.TargetRef
	switch t := targetAny.(type) {
	case simdevices.TargetRef:
		v := t
		cp = &v
	case *simdevices.TargetRef:
		if t != nil {
			v := *t
			cp = &v
		}
	}
	return &simdevices.SurfaceViewerState{
		DeviceTarget:       cp,
		DevicePresentation: presentation,
	}
}
func (h *workspaceHost) SimDevSetTarget(devViewPtr *any, targetAny any, presentation string) {
	if devViewPtr == nil {
		return
	}
	dv, _ := (*devViewPtr).(*simdevices.SurfaceViewerState)
	if dv == nil {
		dv = &simdevices.SurfaceViewerState{}
		*devViewPtr = dv
	}
	switch t := targetAny.(type) {
	case simdevices.TargetRef:
		v := t
		dv.DeviceTarget = &v
	case *simdevices.TargetRef:
		if t != nil {
			v := *t
			dv.DeviceTarget = &v
		}
	}
	if presentation != "" {
		dv.DevicePresentation = presentation
	}
}

func (h *workspaceHost) RDOpenHostEmbedded(hostID string, ownerChat *kit.UIBlock, anchorBlockID string) string {
	rd := h.a.remoteDesktop()
	if hostID != "" {
		if rec, ok := rd.HostForServer(hostID); ok {
			return rd.OpenHostEmbedded(rec, anchorBlockID)
		}
	} else if ownerChat != nil {
		if rec, ok := rd.SessionHost(ownerChat.ID); ok {
			return rd.OpenHostEmbedded(rec, anchorBlockID)
		}
	}
	if hostID == "" {
		rd.OpenHostPicker(anchorBlockID)
	}
	return ""
}
func (h *workspaceHost) RDCanQuickOpen(chatBlockID string) bool {
	return h.a.remoteDesktop().CanQuickOpen(chatBlockID)
}
func (h *workspaceHost) RDCanOpenHost(hostID string) bool {
	_, ok := h.a.remoteDesktop().HostForServer(hostID)
	return ok
}
func (h *workspaceHost) RDTooltipForBlock(tx locales.Messages, chatBlockID string) string {
	return h.a.remoteDesktop().TooltipForBlock(tx, chatBlockID)
}
func (h *workspaceHost) RDIsActiveForBlock(chatBlockID string) bool {
	return h.a.remoteDesktop().IsActiveForBlock(chatBlockID)
}
func (h *workspaceHost) RDOpenForBlock(chatBlockID string) {
	h.a.remoteDesktop().OpenForBlock(chatBlockID)
}
func (h *workspaceHost) RDRenderEmbeddedSurface(c *ui.Context, opts workspace.RDEmbeddedSurfaceOpts) bool {
	rd := h.a.remoteDesktop()
	return rd.RenderEmbeddedSurface(c, remotedesktop.EmbeddedSurfaceOpts{
		Palette:      opts.Pal,
		Tx:           opts.Tx,
		RightPanelID: opts.RPID,
		SurfaceID:    opts.SurfID,
		ContentPaneW: opts.ContentPaneW,
		SetTitle:     opts.SetTitle,
		OnClose:      opts.OnClose,
		OnPopOut:     func() { rd.PopOutToWindow() },
	})
}
func (h *workspaceHost) RDEmbeddedTitle(rpID, surfID string) (string, bool) {
	return h.a.remoteDesktop().EmbeddedTitle(rpID, surfID)
}
func (h *workspaceHost) RDIsEmbeddedAt(rpID, surfID string) bool {
	return h.a.remoteDesktop().IsEmbeddedAt(rpID, surfID)
}
func (h *workspaceHost) RDPopOutToWindow() { h.a.remoteDesktop().PopOutToWindow() }
func (h *workspaceHost) RDOnTabActivated(rpID, surfID string) {
	h.a.remoteDesktop().OnEmbeddedTabActivated(rpID, surfID)
}
func (h *workspaceHost) RDOnTabDeactivated(rpID, surfID string) {
	h.a.remoteDesktop().OnEmbeddedTabDeactivated(rpID, surfID)
}
func (h *workspaceHost) RDEmbeddedHostArg(rpID, surfID string) string {
	return h.a.remoteDesktop().EmbeddedHostArg(rpID, surfID)
}
func (h *workspaceHost) RDPauseIfEmbedded(rpID, surfID string) {
	h.a.remoteDesktop().PauseIfEmbedded(rpID, surfID)
}
func (h *workspaceHost) RDCloseIfEmbedded(rpID, surfID string, release bool) {
	h.a.remoteDesktop().CloseIfEmbedded(rpID, surfID, release)
}
