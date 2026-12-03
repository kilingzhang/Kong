package main

import (
	chat "kong/internal/ui/chat"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/chat/wireinspector"
	extensionsui "kong/internal/ui/extensions"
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
	if opts.Sess.IsSubagent() {
		h.a.companion().RenderSubagentHeader(c, hdrArgs)
		return
	}
	h.a.companion().RenderSideChatHeader(c, hdrArgs)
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

func (h *workspaceHost) DestroyPanelSelection(blockID string) { h.a.chatCtrl().DestroyPanelSelection(blockID) }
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

func (h *workspaceHost) ExtDetachSurface(pageAny any) bool {
	page, _ := pageAny.(*extensionsui.PageSurface)
	if page == nil {
		return false
	}
	return h.a.subsystems.extUI.DetachInlineArtideckSurface(page)
}
func (h *workspaceHost) ExtDestroyPageResources(pageAny any) {
	page, _ := pageAny.(*extensionsui.PageSurface)
	if page != nil {
		h.a.subsystems.extUI.DestroyRightPanelPageResources(page)
	}
}
func (h *workspaceHost) ExtNewPageFromPreview(title, rawURL, browserNodeID string, extPreviewAny any) (any, string) {
	preview, _ := extPreviewAny.(*extensionsui.ArtifactPreview)
	page := &extensionsui.PageSurface{
		Title:            title,
		ExtensionPreview: preview,
		BrowserNodeID:    browserNodeID,
		BrowserURL:       rawURL,
		BrowserDraft:     rawURL,
	}
	relPath := ""
	if preview != nil {
		relPath = "ext:" + preview.Card.PluginID
		page.RelPath = relPath
	}
	return page, relPath
}
func (h *workspaceHost) ExtNavigateBrowser(pageAny any, rawURL string) {
	if page, _ := pageAny.(*extensionsui.PageSurface); page != nil {
		h.a.subsystems.extUI.NavigateRightPanelBrowser(page, rawURL)
	}
}
func (h *workspaceHost) ExtReloadBrowser(pageAny any) {
	if page, _ := pageAny.(*extensionsui.PageSurface); page != nil {
		h.a.subsystems.extUI.ReloadRightPanelBrowser(page)
	}
}
func (h *workspaceHost) ExtPageTitle(pageAny any) string {
	if page, _ := pageAny.(*extensionsui.PageSurface); page != nil {
		return strings.TrimSpace(page.Title)
	}
	return ""
}
func (h *workspaceHost) ExtResolvedTabTitle(pageAny any, currentTitle string) string {
	page, _ := pageAny.(*extensionsui.PageSurface)
	if page != nil {
		if page.ExtensionPreview != nil {
			if t := h.a.subsystems.extUI.ResolvedInlineArtideckTitle(page.ExtensionPreview); t != "" {
				return t
			}
		} else if t := strings.TrimSpace(page.Title); t != "" {
			return t
		}
	}
	return currentTitle
}
func (h *workspaceHost) ExtSamePreview(pageAny, extPreviewAny any) bool {
	page, _ := pageAny.(*extensionsui.PageSurface)
	preview, _ := extPreviewAny.(*extensionsui.ArtifactPreview)
	return page != nil && preview != nil && page.ExtensionPreview == preview
}
func (h *workspaceHost) ExtInlineArtideckRightPanelID(pageAny any) string {
	page, _ := pageAny.(*extensionsui.PageSurface)
	if page != nil && page.InlineArtideck != nil {
		return page.InlineArtideck.RightPanelID
	}
	return ""
}
func (h *workspaceHost) ExtUsesEmbeddedPageChrome(pageAny any) bool {
	page, _ := pageAny.(*extensionsui.PageSurface)
	return page != nil && (page.InlineArtideck != nil || page.SidebarAction != nil)
}
func (h *workspaceHost) ExtEnabledSidebarActions(serverID string) []workspace.RightPanelExtensionAction {
	entries := h.a.subsystems.extUI.EnabledSidebarActionsForServer(serverID)
	if len(entries) == 0 {
		return nil
	}
	out := make([]workspace.RightPanelExtensionAction, 0, len(entries))
	for _, entry := range entries {
		out = append(out, workspace.RightPanelExtensionAction{
			PluginID: entry.PluginID,
			ActionID: entry.Action.ID,
			Label:    entry.Action.Label,
			Icon:     extensionsui.SidebarActionIcon(entry.Action.Icon),
		})
	}
	return out
}
func (h *workspaceHost) ExtMatchesSidebarAction(pageAny any, pluginID, actionID string) bool {
	page, _ := pageAny.(*extensionsui.PageSurface)
	return extensionsui.MatchesSidebarAction(page, pluginID, actionID)
}
func (h *workspaceHost) ExtSidebarActionOf(pageAny any) (string, string, bool) {
	page, _ := pageAny.(*extensionsui.PageSurface)
	return extensionsui.SidebarActionOf(page)
}
func (h *workspaceHost) ExtCreateSidebarActionPage(anchorBlockID, pluginID, actionID string) any {
	return h.a.subsystems.extUI.CreateSidebarActionPage(anchorBlockID, pluginID, actionID)
}
func (h *workspaceHost) ExtSurfaceIcon(pageAny any) (kit.IconRef, bool) {
	page, _ := pageAny.(*extensionsui.PageSurface)
	return extensionsui.SurfaceIcon(page)
}
func (h *workspaceHost) ExtBrowserRefreshing(pageAny any) bool {
	page, _ := pageAny.(*extensionsui.PageSurface)
	return page != nil && page.BrowserRefreshing
}
func (h *workspaceHost) ExtSetPreview(pageAny, extPreviewAny any) {
	page, _ := pageAny.(*extensionsui.PageSurface)
	preview, _ := extPreviewAny.(*extensionsui.ArtifactPreview)
	if page != nil {
		page.ExtensionPreview = preview
	}
}
func (h *workspaceHost) ExtExtractBrowserInfo(pageAny any) (string, any) {
	page, _ := pageAny.(*extensionsui.PageSurface)
	if page == nil {
		return "", nil
	}
	var preview any
	if page.ExtensionPreview != nil {
		preview = page.ExtensionPreview
	}
	return page.BrowserURL, preview
}
func (h *workspaceHost) ExtSyncSurfaceTitle(s *workspace.RightPanelSurface) {
	if s == nil {
		return
	}
	page, _ := s.Page.(*extensionsui.PageSurface)
	if page == nil {
		return
	}
	if strings.TrimSpace(page.Title) != "" {
		s.Title = page.Title
	}
	if strings.TrimSpace(page.RelPath) != "" {
		s.RelPath = page.RelPath
	}
}
func (h *workspaceHost) ExtRenderBrowserSurface(c *ui.Context, pageAny any, opts workspace.ExtBrowserRenderOpts) any {
	page, _ := pageAny.(*extensionsui.PageSurface)
	if page == nil {
		page = &extensionsui.PageSurface{}
	}
	h.a.subsystems.extUI.RenderRightPanelBrowserSurface(c, page, extensionsui.RightPanelBrowserRenderOpts{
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
		OnSyncSurface: func(_ *extensionsui.PageSurface) {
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
		for _, rec := range rd.EnabledHosts() {
			if strings.EqualFold(rec.ID, hostID) {
				return rd.OpenHostEmbedded(rec, anchorBlockID)
			}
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
