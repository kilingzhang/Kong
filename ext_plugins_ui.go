package main

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"strings"
	"time"
)

const (
	extensionCheckUpdateAction = "check_update"
	extensionForceUpdateAction = "force_update"
)

type extensionUIState struct {
	loaded             bool
	extensions         []kongrpc.ExtensionStatusInfo
	catalog            []kongrpc.OfficialCatalogEntry
	busyID             string
	busyAction         string
	configureSeq       uint64
	errText            string
	errPluginID        string
	confirmUninstallID string
	doctorPluginID     string
	doctorHealthy      bool
	doctorChecks       []kongrpc.PluginDoctorCheck
	bridge             extViewBridge
	mobilePreview      *rightPanelSurface
	inlineArtideck     inlineArtideckState
	actionWindows      map[extensionActionWindowKey]*rightPanelSurface
	selectionActions   chatSelectionActionRegistry
	dispatchMain       func(func())
}

func (a *app) postExtUIUpdate(fn func()) {
	if a == nil || fn == nil {
		return
	}
	if a.subsystems.extUI.dispatchMain != nil {
		a.subsystems.extUI.dispatchMain(fn)
		return
	}
	a.postHubUIUpdate(fn)
}

func (a *app) applyExtensionsSnapshot(extensions []kongrpc.ExtensionStatusInfo, catalog []kongrpc.OfficialCatalogEntry) {
	var prevVersions map[string][2]string
	if a.subsystems.extUI.loaded {
		prevVersions = make(map[string][2]string, len(a.subsystems.extUI.extensions))
		for _, ext := range a.subsystems.extUI.extensions {
			if ext.Record.Enabled {
				prevVersions[ext.Record.ID] = [2]string{ext.Record.CurrentVersion, ext.RuntimeVersion}
			}
		}
	}
	a.subsystems.extUI.loaded = true
	a.subsystems.extUI.extensions = append([]kongrpc.ExtensionStatusInfo(nil), extensions...)
	a.reconcileExtensionActionWindows()
	if len(catalog) > 0 {
		a.subsystems.extUI.catalog = append([]kongrpc.OfficialCatalogEntry(nil), catalog...)
	} else if len(a.subsystems.extUI.catalog) == 0 {
		a.subsystems.extUI.catalog = kongrpc.BuiltInExtensionCatalog()
	}

	// If an extension was disabled or uninstalled, tear down its local loopback view origins & open WebView tabs.
	activeSet := make(map[string]bool, len(extensions))
	installedSet := make(map[string]bool, len(extensions))
	for _, ext := range extensions {
		installedSet[ext.Record.ID] = true
		if ext.Record.Enabled {
			activeSet[ext.Record.ID] = true
		}
	}
	if a.subsystems.extUI.doctorPluginID != "" && !installedSet[a.subsystems.extUI.doctorPluginID] {
		a.subsystems.extUI.doctorPluginID = ""
		a.subsystems.extUI.doctorChecks = nil
	}
	for _, cat := range a.subsystems.extUI.catalog {
		if !activeSet[cat.ID] {
			if cat.ID == "artideck" {
				for _, page := range a.subsystems.extUI.inlineArtideck.previews {
					if page.key.serverID == localServerID {
						a.removeInlineArtideckPreview(page)
					}
				}
			}
			a.subsystems.extUI.bridge.CloseServerPlugin(localServerID, cat.ID)
			if tab := a.subsystems.extUI.mobilePreview; tab != nil && tab.ExtensionPreview.serverID == localServerID &&
				tab.ExtensionPreview.card.PluginID == cat.ID {
				a.closeMobileExtensionPreview()
			}
			a.closeExtensionRightPanelTabs(cat.ID)
		}
	}
	for _, ext := range extensions {
		if !ext.Record.Enabled {
			continue
		}
		if prev, ok := prevVersions[ext.Record.ID]; ok &&
			(prev[0] != ext.Record.CurrentVersion || prev[1] != ext.RuntimeVersion) {
			a.reloadExtensionPreviews(localServerID, ext.Record.ID)
		}
	}
}

func (a *app) reloadExtensionPreviews(serverID, pluginID string) {
	if a == nil || pluginID == "" {
		return
	}
	serverID = normalizeServerID(serverID)
	if !a.hasControlBackendFor(serverID) {
		return
	}
	seen := make(map[*rightPanelSurface]struct{})
	reload := func(s *rightPanelSurface) {
		if s == nil || s.ExtensionPreview == nil || s.BrowserURL == "" || s.BrowserRefreshing {
			return
		}
		if s.ExtensionPreview.serverID != serverID || s.ExtensionPreview.card.PluginID != pluginID {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		a.reloadRightPanelBrowser(s)
	}
	reload(a.subsystems.extUI.mobilePreview)
	for _, s := range a.subsystems.extUI.actionWindows {
		reload(s)
	}
	for _, page := range a.subsystems.extUI.inlineArtideck.previews {
		if page != nil {
			reload(page.surface)
		}
	}
	for _, rp := range a.paneMaps.rightPanels {
		if rp == nil {
			continue
		}
		for _, s := range rp.surfaces {
			reload(s)
		}
	}
}

func (a *app) handleExtensionsChangedEvent(raw json.RawMessage) {
	var snap kongrpc.PluginCatalogOutput
	if json.Unmarshal(raw, &snap) != nil {
		return
	}
	if len(snap.Plugins) > 0 {
		a.server.plugins = snap.Plugins
	}
	a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
	a.invalidateAgentSkillsForServer(localServerID)
}

func (a *app) installedExtensionByID(id string) (kongrpc.ExtensionStatusInfo, bool) {
	for _, ext := range a.subsystems.extUI.extensions {
		if ext.Record.ID == id {
			return ext, true
		}
	}
	return kongrpc.ExtensionStatusInfo{}, false
}

func (a *app) refreshExtensionCatalogAsync() {
	gw := a.gateway()
	if gw == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out kongrpc.PluginCatalogOutput
		if _, err := gw.CallNode(ctx, "", "plugin.catalog", nil, &out); err != nil {
			return
		}
		a.postExtUIUpdate(func() {
			a.applyExtensionsSnapshot(out.Extensions, out.Catalog)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) runExtensionRPC(pluginID, action string, timeout time.Duration, fn func(ctx context.Context, cli nodeCallClient) (func(), error)) {
	if a.subsystems.extUI.busyID != "" {
		return
	}
	if !a.hasControlBackendFor(localServerID) {
		a.subsystems.extUI.errPluginID = pluginID
		a.subsystems.extUI.errText = a.msg().TrayServerDisconnected()
		a.invalidateAllWindows()
		return
	}
	a.subsystems.extUI.busyID = pluginID
	a.subsystems.extUI.busyAction = action
	a.subsystems.extUI.errText = ""
	a.subsystems.extUI.errPluginID = ""
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		caller := appNodeCaller{a: a, sid: localServerID}
		applyUI, err := fn(ctx, caller)
		var snap kongrpc.PluginCatalogOutput
		_, _ = caller.Call(ctx, "plugin.catalog", nil, &snap)

		a.postExtUIUpdate(func() {
			a.subsystems.extUI.busyID = ""
			a.subsystems.extUI.busyAction = ""
			if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
				a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
			}
			if err == nil && action != "doctor" {
				a.invalidateAgentSkillsForServer(localServerID)
			}
			if err == nil && applyUI != nil {
				applyUI()
			}
			if err != nil {
				a.subsystems.extUI.errPluginID = pluginID
				a.subsystems.extUI.errText = err.Error()
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) setCachedExtensionSetting(serverID, pluginID, key, value string) {
	apply := func(list []kongrpc.ExtensionStatusInfo) {
		for i := range list {
			if list[i].Record.ID != pluginID {
				continue
			}
			if list[i].Record.Settings == nil {
				list[i].Record.Settings = make(map[string]string)
			}
			list[i].Record.Settings[key] = value
		}
	}
	if serverID == localServerID {
		apply(a.subsystems.extUI.extensions)
		return
	}
	if st := a.remoteDeviceSettings(serverID); st != nil {
		apply(st.extCatalogState.extensions)
	}
}

func (a *app) configureTargetExtensionSetting(pluginID, key, value string) {
	sids := a.settingsMutationServerIDs()
	if len(sids) == 0 {
		return
	}
	a.subsystems.extUI.configureSeq++
	seq := a.subsystems.extUI.configureSeq
	for _, sid := range sids {
		a.setCachedExtensionSetting(sid, pluginID, key, value)
		if key == "skills_profile" {
			a.invalidateAgentSkillsForServer(sid)
		}
		if sid == localServerID {
			a.subsystems.extUI.errText = ""
			a.subsystems.extUI.errPluginID = ""
		} else if st := a.remoteDeviceSettings(sid); st != nil {
			st.extCatalogState.extErrID = ""
			st.extCatalogState.extErrText = ""
		}
	}
	a.invalidateAllWindows()

	callOne := func(ctx context.Context, sid string) (kongrpc.PluginCatalogOutput, error) {
		var out kongrpc.ExtensionStatusInfo
		_, err := a.callServerNode(ctx, sid, "plugin.configure", kongrpc.PluginConfigureInput{
			ID:       pluginID,
			Settings: map[string]string{key: value},
		}, &out)
		var snap kongrpc.PluginCatalogOutput
		_, _ = a.callServerNode(ctx, sid, "plugin.catalog", nil, &snap)
		return snap, err
	}

	if len(sids) == 1 && sids[0] == localServerID {
		if !a.hasControlBackendFor(localServerID) {
			a.subsystems.extUI.errPluginID = pluginID
			a.subsystems.extUI.errText = a.msg().TrayServerDisconnected()
			a.invalidateAllWindows()
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			snap, err := callOne(ctx, localServerID)
			a.postExtUIUpdate(func() {
				if a.subsystems.extUI.configureSeq == seq && (len(snap.Catalog) > 0 || len(snap.Extensions) > 0) {
					a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil {
					a.invalidateAgentSkillsForServer(localServerID)
				} else {
					a.subsystems.extUI.errPluginID = pluginID
					a.subsystems.extUI.errText = err.Error()
				}
				a.invalidateAllWindows()
			})
		}()
		return
	}

	a.fanOutDeviceMutationTimeout(sids, 10*time.Second, func(ctx context.Context, sid string) error {
		if !a.hasControlBackendFor(sid) {
			a.runServerMain(func() {
				if sid == localServerID {
					a.subsystems.extUI.errPluginID = pluginID
					a.subsystems.extUI.errText = a.msg().TrayServerDisconnected()
				} else if st := a.remoteDeviceSettings(sid); st != nil {
					st.extCatalogState.extErrID = pluginID
					st.extCatalogState.extErrText = a.msg().TrayServerDisconnected()
				}
				a.invalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		snap, err := callOne(ctx, sid)
		a.runServerMain(func() {
			if sid == localServerID {
				if a.subsystems.extUI.configureSeq == seq && (len(snap.Catalog) > 0 || len(snap.Extensions) > 0) {
					a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil {
					a.invalidateAgentSkillsForServer(localServerID)
				} else {
					a.subsystems.extUI.errPluginID = pluginID
					a.subsystems.extUI.errText = err.Error()
				}
			} else if st := a.remoteDeviceSettings(sid); st != nil {
				if a.subsystems.extUI.configureSeq == seq && (len(snap.Catalog) > 0 || len(snap.Extensions) > 0) {
					st.extCatalogState.extensions = snap.Extensions
					if len(snap.Catalog) > 0 {
						st.extCatalogState.extCatalog = snap.Catalog
					}
					st.extCatalogState.extLoaded = true
				}
				if err == nil {
					a.invalidateAgentSkillsForServer(sid)
				} else {
					st.extCatalogState.extErrID = pluginID
					st.extCatalogState.extErrText = err.Error()
				}
			}
			a.invalidateAllWindows()
		})
		return err
	})
}

func (a *app) closeExtensionRightPanelTabs(pluginID string) {
	if a == nil || a.layout == nil || len(a.paneMaps.rightPanels) == 0 {
		return
	}
	for rpID, rp := range a.paneMaps.rightPanels {
		if rp == nil {
			continue
		}
		var closing []string
		for _, s := range rp.surfaces {
			if s.Kind == rpKindBrowser && s.RelPath == "ext:"+pluginID &&
				(s.ExtensionPreview == nil || s.ExtensionPreview.serverID == localServerID) {
				closing = append(closing, s.ID)
			}
		}
		for _, sid := range closing {
			a.closeRightPanelSurface(rpID, rp, sid)
		}
	}
}

type extensionArtifactPreview struct {
	anchorBlockID string
	serverID      string
	card          agentproto.ArtifactCardMeta
}

func (p *extensionArtifactPreview) sameArtifact(other *extensionArtifactPreview) bool {
	return p != nil && other != nil && p.serverID == other.serverID && p.card.PluginID == other.card.PluginID &&
		p.card.SessionID == other.card.SessionID && p.card.ProjectRoot == other.card.ProjectRoot &&
		p.card.Kind == other.card.Kind && p.card.Slug == other.card.Slug
}

func (a *app) extensionEffectiveLocale() string {
	return a.currentLocale()
}

func (a *app) refreshExtensionPreviewLocales() {
	locale := a.extensionEffectiveLocale()
	a.subsystems.extUI.bridge.SetLocale(locale)
	localeTag, _, _ := extensionBrowserLocale(locale)

	seen := make(map[*rightPanelSurface]struct{})
	refresh := func(s *rightPanelSurface) {
		if s == nil || s.ExtensionPreview == nil {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		if s.BrowserURL == "" || s.ExtensionLocale == localeTag {
			return
		}
		targetURL := s.BrowserURL
		if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
			if pageURL := strings.TrimSpace(s.BrowserView.Page().URL()); pageURL != "" &&
				extensionViewOrigin(pageURL) == extensionViewOrigin(s.BrowserURL) {
				targetURL = pageURL
			}
			s.BrowserView.Destroy()
			s.BrowserView = nil
		}
		a.navigateRightPanelBrowser(s, targetURL)
		if s.BrowserWindow != nil {
			a.invalidateExtensionSurface(s)
		}
	}

	refresh(a.subsystems.extUI.mobilePreview)
	for _, s := range a.subsystems.extUI.actionWindows {
		refresh(s)
	}
	for _, page := range a.subsystems.extUI.inlineArtideck.previews {
		if page != nil {
			refresh(page.surface)
		}
	}
	for _, rp := range a.paneMaps.rightPanels {
		if rp == nil {
			continue
		}
		for _, s := range rp.surfaces {
			refresh(s)
		}
	}
}

func (a *app) releaseExtensionViewOrigin(rawURL string) {
	origin := extensionViewOrigin(rawURL)
	if origin == "" {
		return
	}
	isUsingOrigin := func(s *rightPanelSurface) bool {
		return s != nil && s.ExtensionPreview != nil && extensionViewOrigin(s.BrowserURL) == origin
	}
	if isUsingOrigin(a.subsystems.extUI.mobilePreview) {
		return
	}
	for _, s := range a.subsystems.extUI.actionWindows {
		if isUsingOrigin(s) {
			return
		}
	}
	for _, page := range a.subsystems.extUI.inlineArtideck.previews {
		if isUsingOrigin(page.surface) {
			return
		}
	}
	for _, rp := range a.paneMaps.rightPanels {
		for _, s := range rp.surfaces {
			if isUsingOrigin(s) {
				return
			}
		}
	}
	a.subsystems.extUI.bridge.CloseOrigin(origin)
}

func (a *app) openAgentArtideckArtifactLink(blockID, serverID, dest string) bool {
	kind, slug, ok := kongproto.ParseArtideckArtifactURL(dest)
	if !ok {
		return false
	}
	card := agentproto.ArtifactCardMeta{
		PluginID: agentproto.ArtideckPluginID,
		Kind:     kind,
		Slug:     slug,
		Title:    kind + " / " + slug,
	}
	if !a.openInlineArtideckArtifact(blockID, serverID, card) {
		a.openExtensionArtifactPreview(blockID, serverID, card)
	}
	return true
}

func (a *app) extensionArtifactPreviewFor(anchorBlockID, serverID string, card agentproto.ArtifactCardMeta) *extensionArtifactPreview {
	block := a.ensureLayout().Blocks[anchorBlockID]
	if serverID == "" {
		serverID = a.blockWorkspaceServerID(block)
		if serverID == localServerID {
			if sessionServer, _ := splitServerEntityID(card.SessionID); sessionServer != localServerID {
				serverID = sessionServer
			}
		}
	}
	if card.SessionID == "" && block != nil {
		card.SessionID = block.SessionID
	}
	_, card.SessionID = splitServerEntityID(card.SessionID)
	card.ProjectRoot = strings.TrimSpace(card.ProjectRoot)
	if card.ProjectRoot == "" && block != nil {
		_, card.ProjectRoot, _, _ = a.agentBlockEffectiveServerAndRoot(block)
	}
	card.PluginID = agentproto.CanonicalArtideckPluginID(strings.TrimSpace(card.PluginID))
	if card.PluginID == "" {
		card.PluginID = agentproto.ArtideckPluginID
	}
	card.Kind = strings.ToLower(strings.TrimSpace(card.Kind))
	card.Slug = strings.TrimSpace(card.Slug)
	return &extensionArtifactPreview{anchorBlockID, normalizeServerID(serverID), card}
}

func (a *app) openExtensionArtifactPreview(anchorBlockID, serverID string, card agentproto.ArtifactCardMeta) {
	preview := a.extensionArtifactPreviewFor(anchorBlockID, serverID, card)
	if a.isDesktopPlatform() {
		a.loadExtensionArtifactPreview(preview, nil)
		return
	}
	tab := a.subsystems.extUI.mobilePreview
	if tab == nil || !tab.ExtensionPreview.sameArtifact(preview) {
		a.closeMobileExtensionPreview()
		tab = &rightPanelSurface{Kind: rpKindBrowser, Title: card.Title, ExtensionPreview: preview}
		a.subsystems.extUI.mobilePreview = tab
	}
	a.loadExtensionArtifactPreview(tab.ExtensionPreview, tab)
}

// loadExtensionArtifactPreview obtains a fresh ticket and revives the Hub when necessary.
// A reload retains the tab and its WebView even when the loopback origin changes.
func (a *app) loadExtensionArtifactPreview(preview *extensionArtifactPreview, tab *rightPanelSurface) {
	card, serverID := preview.card, preview.serverID
	if !a.hasControlBackendFor(serverID) {
		if tab != nil {
			tab.BrowserErr = a.msg().RpBrowserConnectionUnavailable()
			tab.ExtensionTicketErr = true
		} else {
			a.queueToast("error", card.Title, a.msg().RpBrowserConnectionUnavailable())
		}
		a.invalidateExtensionSurface(tab)
		return
	}
	resumeLoadedPage := false
	if tab != nil {
		if tab.BrowserRefreshing {
			return
		}
		tab.BrowserRefreshing = true
		resumeLoadedPage = tab.ExtensionTicketErr && tab.BrowserURL != "" &&
			(!a.winLifecycle.runtimeReady || (tab.BrowserView != nil && !tab.BrowserView.IsDestroyed()))
		tab.BrowserErr = ""
		a.invalidateExtensionSurface(tab)
	}
	request := kongrpc.PluginIssueViewTicketInput{
		PluginID: card.PluginID, ProjectRoot: card.ProjectRoot, SessionID: card.SessionID, RouteKind: "hub",
	}
	if tab != nil && tab.SidebarAction != nil {
		request = kongrpc.PluginIssueViewTicketInput{PluginID: card.PluginID, SidebarActionID: tab.SidebarAction.ID}
	} else if card.Kind != "library" {
		request.Subpath = card.Kind + "/" + card.Slug
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	if tab != nil {
		tab.ExtensionPreviewCancel = cancel
	}
	go func() {
		defer cancel()
		var ticketOut kongrpc.PluginIssueViewTicketOutput
		_, err := a.callServerNode(ctx, serverID, "plugin.view_ticket", request, &ticketOut)
		a.postExtUIUpdate(func() {
			if tab != nil && tab.ExtensionPreview != preview {
				return
			}
			if tab != nil {
				tab.ExtensionPreviewCancel = nil
				tab.BrowserRefreshing = false
				if page := tab.InlineArtideck; page != nil && !a.inlineArtideckCanFinish(page, preview) {
					return
				}
			}
			var bridgeURL string
			if err == nil {
				a.subsystems.extUI.bridge.SetLocale(a.extensionEffectiveLocale())
				bridgeURL, err = a.subsystems.extUI.bridge.EnsureNodeOriginURL(a.activeKongdClient, a.targetNodeID(serverID), request, ticketOut)
			}
			if tab != nil {
				wantLocale, _, _ := extensionBrowserLocale(a.extensionEffectiveLocale())
				if err != nil {
					tab.BrowserErr = err.Error()
					tab.ExtensionTicketErr = true
				} else if resumeLoadedPage && tab.BrowserURL == bridgeURL && tab.ExtensionLocale == wantLocale {
					tab.ExtensionTicketErr = false
				} else {
					a.navigateRightPanelBrowser(tab, bridgeURL)
				}
				a.invalidateExtensionSurface(tab)
				return
			}
			if err != nil {
				a.queueToast("error", card.Title, err.Error())
				a.invalidateAllWindows()
				return
			}
			a.openRightPanelSurfaceWithPreview(preview.anchorBlockID, rpKindBrowser, bridgeURL, preview)
		})
	}()
}
