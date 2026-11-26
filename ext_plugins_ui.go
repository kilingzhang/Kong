package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
)

const (
	extensionCheckUpdateAction = "check_update"
	extensionForceUpdateAction = "force_update"
)

type extensionUIState struct {
	loaded             bool
	extensions         []kongd.ExtensionStatusInfo
	catalog            []kongd.OfficialCatalogEntry
	busyID             string
	busyAction         string
	configureSeq       uint64
	errText            string
	errPluginID        string
	confirmUninstallID string
	doctorPluginID     string
	doctorHealthy      bool
	doctorChecks       []kongd.PluginDoctorCheck
	bridge             extViewBridge
	mobilePreview      *rightPanelSurface
	inlineRyugi        inlineRyugiState
	actionWindows      map[extensionActionWindowKey]*rightPanelSurface
	selectionActions   chatSelectionActionRegistry
	dispatchMain       func(func())
}

func (a *app) postExtUIUpdate(fn func()) {
	if a == nil || fn == nil {
		return
	}
	if a.extUI.dispatchMain != nil {
		a.extUI.dispatchMain(fn)
		return
	}
	a.postHubUIUpdate(fn)
}

func (a *app) applyExtensionsSnapshot(extensions []kongd.ExtensionStatusInfo, catalog []kongd.OfficialCatalogEntry) {
	var prevVersions map[string][2]string
	if a.extUI.loaded {
		prevVersions = make(map[string][2]string, len(a.extUI.extensions))
		for _, ext := range a.extUI.extensions {
			if ext.Record.Enabled {
				prevVersions[ext.Record.ID] = [2]string{ext.Record.CurrentVersion, ext.RuntimeVersion}
			}
		}
	}
	a.extUI.loaded = true
	a.extUI.extensions = append([]kongd.ExtensionStatusInfo(nil), extensions...)
	a.reconcileExtensionActionWindows()
	if len(catalog) > 0 {
		a.extUI.catalog = append([]kongd.OfficialCatalogEntry(nil), catalog...)
	} else if len(a.extUI.catalog) == 0 {
		a.extUI.catalog = kongd.BuiltInExtensionCatalog()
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
	if a.extUI.doctorPluginID != "" && !installedSet[a.extUI.doctorPluginID] {
		a.extUI.doctorPluginID = ""
		a.extUI.doctorChecks = nil
	}
	for _, cat := range a.extUI.catalog {
		if !activeSet[cat.ID] {
			if cat.ID == "ryugi" {
				for _, page := range a.extUI.inlineRyugi.previews {
					if page.key.serverID == localServerID {
						a.removeInlineRyugiPreview(page)
					}
				}
			}
			a.extUI.bridge.CloseServerPlugin(localServerID, cat.ID)
			if tab := a.extUI.mobilePreview; tab != nil && tab.ExtensionPreview.serverID == localServerID &&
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
	reload(a.extUI.mobilePreview)
	for _, s := range a.extUI.actionWindows {
		reload(s)
	}
	for _, page := range a.extUI.inlineRyugi.previews {
		if page != nil {
			reload(page.surface)
		}
	}
	for _, rp := range a.rightPanels {
		if rp == nil {
			continue
		}
		for _, s := range rp.surfaces {
			reload(s)
		}
	}
}

func (a *app) handleExtensionsChangedEvent(raw json.RawMessage) {
	var snap kongd.PluginCatalogOutput
	if json.Unmarshal(raw, &snap) != nil {
		return
	}
	if len(snap.Plugins) > 0 {
		a.server.plugins = snap.Plugins
	}
	a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
	a.invalidateAgentSkillsForServer(localServerID)
}

func (a *app) installedExtensionByID(id string) (kongd.ExtensionStatusInfo, bool) {
	for _, ext := range a.extUI.extensions {
		if ext.Record.ID == id {
			return ext, true
		}
	}
	return kongd.ExtensionStatusInfo{}, false
}

func (a *app) refreshExtensionCatalogAsync() {
	gw := a.gateway()
	if gw == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out kongd.PluginCatalogOutput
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
	if a.extUI.busyID != "" {
		return
	}
	if !a.hasControlBackendFor(localServerID) {
		a.extUI.errPluginID = pluginID
		a.extUI.errText = a.msg().TrayServerDisconnected()
		a.invalidateAllWindows()
		return
	}
	a.extUI.busyID = pluginID
	a.extUI.busyAction = action
	a.extUI.errText = ""
	a.extUI.errPluginID = ""
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		caller := appNodeCaller{a: a, sid: localServerID}
		applyUI, err := fn(ctx, caller)
		var snap kongd.PluginCatalogOutput
		_, _ = caller.Call(ctx, "plugin.catalog", nil, &snap)

		a.postExtUIUpdate(func() {
			a.extUI.busyID = ""
			a.extUI.busyAction = ""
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
				a.extUI.errPluginID = pluginID
				a.extUI.errText = err.Error()
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) setCachedExtensionSetting(serverID, pluginID, key, value string) {
	apply := func(list []kongd.ExtensionStatusInfo) {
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
		apply(a.extUI.extensions)
		return
	}
	if st := a.remoteDeviceSettings(serverID); st != nil {
		apply(st.extensions)
	}
}

func (a *app) configureTargetExtensionSetting(pluginID, key, value string) {
	sids := a.settingsMutationServerIDs()
	if len(sids) == 0 {
		return
	}
	a.extUI.configureSeq++
	seq := a.extUI.configureSeq
	for _, sid := range sids {
		a.setCachedExtensionSetting(sid, pluginID, key, value)
		if key == "skills_profile" {
			a.invalidateAgentSkillsForServer(sid)
		}
		if sid == localServerID {
			a.extUI.errText = ""
			a.extUI.errPluginID = ""
		} else if st := a.remoteDeviceSettings(sid); st != nil {
			st.extErrID = ""
			st.extErrText = ""
		}
	}
	a.invalidateAllWindows()

	callOne := func(ctx context.Context, sid string) (kongd.PluginCatalogOutput, error) {
		var out kongd.ExtensionStatusInfo
		_, err := a.callServerNode(ctx, sid, "plugin.configure", kongd.PluginConfigureInput{
			ID:       pluginID,
			Settings: map[string]string{key: value},
		}, &out)
		var snap kongd.PluginCatalogOutput
		_, _ = a.callServerNode(ctx, sid, "plugin.catalog", nil, &snap)
		return snap, err
	}

	if len(sids) == 1 && sids[0] == localServerID {
		if !a.hasControlBackendFor(localServerID) {
			a.extUI.errPluginID = pluginID
			a.extUI.errText = a.msg().TrayServerDisconnected()
			a.invalidateAllWindows()
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			snap, err := callOne(ctx, localServerID)
			a.postExtUIUpdate(func() {
				if a.extUI.configureSeq == seq && (len(snap.Catalog) > 0 || len(snap.Extensions) > 0) {
					a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil {
					a.invalidateAgentSkillsForServer(localServerID)
				} else {
					a.extUI.errPluginID = pluginID
					a.extUI.errText = err.Error()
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
					a.extUI.errPluginID = pluginID
					a.extUI.errText = a.msg().TrayServerDisconnected()
				} else if st := a.remoteDeviceSettings(sid); st != nil {
					st.extErrID = pluginID
					st.extErrText = a.msg().TrayServerDisconnected()
				}
				a.invalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		snap, err := callOne(ctx, sid)
		a.runServerMain(func() {
			if sid == localServerID {
				if a.extUI.configureSeq == seq && (len(snap.Catalog) > 0 || len(snap.Extensions) > 0) {
					a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil {
					a.invalidateAgentSkillsForServer(localServerID)
				} else {
					a.extUI.errPluginID = pluginID
					a.extUI.errText = err.Error()
				}
			} else if st := a.remoteDeviceSettings(sid); st != nil {
				if a.extUI.configureSeq == seq && (len(snap.Catalog) > 0 || len(snap.Extensions) > 0) {
					st.extensions = snap.Extensions
					if len(snap.Catalog) > 0 {
						st.extCatalog = snap.Catalog
					}
					st.extLoaded = true
				}
				if err == nil {
					a.invalidateAgentSkillsForServer(sid)
				} else {
					st.extErrID = pluginID
					st.extErrText = err.Error()
				}
			}
			a.invalidateAllWindows()
		})
		return err
	})
}

func (a *app) closeExtensionRightPanelTabs(pluginID string) {
	if a == nil || a.layout == nil || len(a.rightPanels) == 0 {
		return
	}
	for rpID, rp := range a.rightPanels {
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
	card          agentsvc.ArtifactCardMeta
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
	a.extUI.bridge.SetLocale(locale)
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

	refresh(a.extUI.mobilePreview)
	for _, s := range a.extUI.actionWindows {
		refresh(s)
	}
	for _, page := range a.extUI.inlineRyugi.previews {
		if page != nil {
			refresh(page.surface)
		}
	}
	for _, rp := range a.rightPanels {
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
	if isUsingOrigin(a.extUI.mobilePreview) {
		return
	}
	for _, s := range a.extUI.actionWindows {
		if isUsingOrigin(s) {
			return
		}
	}
	for _, page := range a.extUI.inlineRyugi.previews {
		if isUsingOrigin(page.surface) {
			return
		}
	}
	for _, rp := range a.rightPanels {
		for _, s := range rp.surfaces {
			if isUsingOrigin(s) {
				return
			}
		}
	}
	a.extUI.bridge.CloseOrigin(origin)
}

func (a *app) openAgentRyugiArtifactLink(blockID, serverID, dest string) bool {
	kind, slug, ok := kongd.ParseRyugiArtifactURL(dest)
	if !ok {
		return false
	}
	card := agentsvc.ArtifactCardMeta{
		PluginID: "ryugi",
		Kind:     kind,
		Slug:     slug,
		Title:    kind + " / " + slug,
	}
	if !a.openInlineRyugiArtifact(blockID, serverID, card) {
		a.openExtensionArtifactPreview(blockID, serverID, card)
	}
	return true
}

func (a *app) extensionArtifactPreviewFor(anchorBlockID, serverID string, card agentsvc.ArtifactCardMeta) *extensionArtifactPreview {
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
	card.PluginID = strings.TrimSpace(card.PluginID)
	if card.PluginID == "" {
		card.PluginID = "ryugi"
	}
	card.Kind = strings.ToLower(strings.TrimSpace(card.Kind))
	card.Slug = strings.TrimSpace(card.Slug)
	return &extensionArtifactPreview{anchorBlockID, normalizeServerID(serverID), card}
}

func (a *app) openExtensionArtifactPreview(anchorBlockID, serverID string, card agentsvc.ArtifactCardMeta) {
	preview := a.extensionArtifactPreviewFor(anchorBlockID, serverID, card)
	if a.isDesktopPlatform() {
		a.loadExtensionArtifactPreview(preview, nil)
		return
	}
	tab := a.extUI.mobilePreview
	if tab == nil || !tab.ExtensionPreview.sameArtifact(preview) {
		a.closeMobileExtensionPreview()
		tab = &rightPanelSurface{Kind: rpKindBrowser, Title: card.Title, ExtensionPreview: preview}
		a.extUI.mobilePreview = tab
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
			(!a.runtimeReady || (tab.BrowserView != nil && !tab.BrowserView.IsDestroyed()))
		tab.BrowserErr = ""
		a.invalidateExtensionSurface(tab)
	}
	request := kongd.PluginIssueViewTicketInput{
		PluginID: card.PluginID, ProjectRoot: card.ProjectRoot, SessionID: card.SessionID, RouteKind: "hub",
	}
	if tab != nil && tab.SidebarAction != nil {
		request = kongd.PluginIssueViewTicketInput{PluginID: card.PluginID, SidebarActionID: tab.SidebarAction.ID}
	} else if card.Kind != "library" {
		request.Subpath = card.Kind + "/" + card.Slug
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	if tab != nil {
		tab.ExtensionPreviewCancel = cancel
	}
	go func() {
		defer cancel()
		var ticketOut kongd.PluginIssueViewTicketOutput
		_, err := a.callServerNode(ctx, serverID, "plugin.view_ticket", request, &ticketOut)
		a.postExtUIUpdate(func() {
			if tab != nil && tab.ExtensionPreview != preview {
				return
			}
			if tab != nil {
				tab.ExtensionPreviewCancel = nil
				tab.BrowserRefreshing = false
				if page := tab.InlineRyugi; page != nil && !a.inlineRyugiCanFinish(page, preview) {
					return
				}
			}
			var bridgeURL string
			if err == nil {
				a.extUI.bridge.SetLocale(a.extensionEffectiveLocale())
				bridgeURL, err = a.extUI.bridge.EnsureNodeOriginURL(a.activeKongdClient, a.targetNodeID(serverID), request, ticketOut)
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

func (a *app) extensionBundlesCatalogState() (
	previewSID string,
	catalog []kongd.OfficialCatalogEntry,
	installedList []kongd.ExtensionStatusInfo,
	busyID, busyAction, errPluginID, errText, doctorPluginID string,
	doctorChecks []kongd.PluginDoctorCheck,
) {
	previewSID = a.settingsPreviewServerID()
	if previewSID == localServerID {
		catalog = a.extUI.catalog
		installedList = a.extUI.extensions
		busyID = a.extUI.busyID
		busyAction = a.extUI.busyAction
		errPluginID = a.extUI.errPluginID
		errText = a.extUI.errText
		doctorPluginID = a.extUI.doctorPluginID
		doctorChecks = a.extUI.doctorChecks
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		catalog = r.extCatalog
		installedList = r.extensions
		busyID = r.extBusyID
		busyAction = r.extBusyAction
		errPluginID = r.extErrID
		errText = r.extErrText
		doctorPluginID = r.extDoctorPluginID
		doctorChecks = r.extDoctorChecks
	}
	if len(catalog) == 0 {
		catalog = kongd.BuiltInExtensionCatalog()
	}
	return
}

// extensionBundlesSummaryRows renders compact single-row plugin entries inside
// the Plugins & Tools main card, drilling down into dedicated plugin subpages.
func (a *app) extensionBundlesSummaryRows(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	t := c.Theme()
	_, catalog, installedList, busyID, busyAction, errPluginID, errText, _, _ := a.extensionBundlesCatalogState()
	findInstalled := func(id string) (kongd.ExtensionStatusInfo, bool) {
		for _, ext := range installedList {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongd.ExtensionStatusInfo{}, false
	}

	for idx, entry := range catalog {
		if idx > 0 {
			settingsRule(c, p)
		}
		if entry.ID == translationPluginID {
			a.renderTranslationSummaryRow(c, p)
			continue
		}
		installed, isInstalled := findInstalled(entry.ID)
		busy := busyID == entry.ID
		isOfficialRyugi := entry.ID == "ryugi" && installed.Record.Source == "official_catalog"
		forceUpdateAction := busy && busyAction == extensionForceUpdateAction
		manualUpdateCheck := busy && (busyAction == extensionCheckUpdateAction || forceUpdateAction)

		ui.Column(c.Key("ext-bundle-card-"+entry.ID)).FillWidth().MinHeight(uiMetrics(false).SettingsRowHeight).Padding(9, 0).Gap(8).Justify(ui.Center).Children(func() {
			ui.Row(c.Key("ext-bundle-hdr-" + entry.ID)).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, entry.Name).FontSize(13).TextColor(p.Text).SingleLine()
						version := entry.RecommendedVersion
						if isInstalled && installed.Record.CurrentVersion != "" {
							version = installed.Record.CurrentVersion
							if isOfficialRyugi {
								version, _, _ = strings.Cut(version, "+artifacts.")
							}
						}
						if version != "" {
							settingsTagBadge(c, p, "v"+version, a.monoFontFamily())
						}
					})
					ui.Text(c, tx.ExtRyugiSummary()).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})

				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					if busy && !manualUpdateCheck {
						ui.Row(c.Key("ext-busy-" + entry.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							renderPixelOrbitSpinner(c, 14, t.Dark, p, a.motion == int(motionOff) || c.Preferences().ReduceMotion)
							ui.Text(c, tx.ExtPluginWorking()).FontSize(12).TextColor(p.Muted).SingleLine()
						})
					} else if !isInstalled {
						instBtn := settingsPrimaryButton(c, "ext-install-btn-"+entry.ID, p, tx.ExtPluginInstall())
						instBtn.OnClick(func() {
							id := entry.ID
							a.runTargetExtensionRPC(id, "install", 120*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
								var out kongd.PluginInstallOutput
								_, err := cli.Call(ctx, "plugin.install", kongd.PluginInstallInput{
									ID:        id,
									Source:    id,
									AutoGrant: true,
								}, &out)
								return nil, err
							})
						})
					} else {
						enabledVal := installed.Record.Enabled
						sw := settingsSwitchKeyed(c.Key("ext-enable-sw-"+entry.ID), &enabledVal).Label(tx.ExtPluginEnable()).Disabled(manualUpdateCheck)
						sw.OnChange(func() {
							id := entry.ID
							method := "plugin.disable"
							if enabledVal {
								method = "plugin.enable"
							}
							a.runTargetExtensionRPC(id, method, 20*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
								var out kongd.ExtensionStatusInfo
								_, err := cli.Call(ctx, method, map[string]string{"id": id}, &out)
								return nil, err
							})
						})
						manageBtn := settingsButton(c, "ext-manage-btn-"+entry.ID, p, tx.AgentsManageAction())
						manageBtn.OnClick(func() {
							a.settings.navigateSubpage("plugin_" + entry.ID)
						})
					}
				})
			})

			if errPluginID == entry.ID && errText != "" {
				ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				})
			}
		})
	}
}

// ryugiPluginSubpage renders the dedicated Ryugi extension detail subpage
// (status, update channel/controls, workflow & display options, diagnostics, rollback, uninstall).
func (a *app) ryugiPluginSubpage(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	previewSID, catalog, installedList, busyID, busyAction, errPluginID, errText, doctorPluginID, doctorChecks := a.extensionBundlesCatalogState()
	findInstalled := func(id string) (kongd.ExtensionStatusInfo, bool) {
		for _, ext := range installedList {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongd.ExtensionStatusInfo{}, false
	}

	var entry kongd.OfficialCatalogEntry
	found := false
	for _, cat := range catalog {
		if cat.ID == "ryugi" {
			entry = cat
			found = true
			break
		}
	}
	if !found {
		return
	}

	installed, isInstalled := findInstalled(entry.ID)
	busy := busyID == entry.ID
	isOfficialRyugi := installed.Record.Source == "official_catalog"
	forceUpdateAction := busy && busyAction == extensionForceUpdateAction
	manualUpdateCheck := busy && (busyAction == extensionCheckUpdateAction || forceUpdateAction)

	settingsCard(c, card, func() {
		ui.Column(c.Key("ext-bundle-card-"+entry.ID)).FillWidth().Padding(12, 0).Gap(10).Children(func() {
			ui.Row(c.Key("ext-bundle-hdr-" + entry.ID)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, entry.Name).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
						version := entry.RecommendedVersion
						if isInstalled && installed.Record.CurrentVersion != "" {
							version = installed.Record.CurrentVersion
							if isOfficialRyugi {
								version, _, _ = strings.Cut(version, "+artifacts.")
							}
						}
						if version != "" {
							ui.Box(c).Padding(2, 6).Radius(5).Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.10)).Children(func() {
								ui.Text(c, "v"+version).Font(a.monoFontFamily()).FontSize(11).TextColor(p.Muted).SingleLine()
							})
						}
						ui.Text(c, tx.ExtPluginByAuthor(entry.UpstreamAuthor)).FontSize(11.5).TextColor(p.Muted).SingleLine()
					})
					ui.Text(c, tx.ExtRyugiSummary()).FontSize(12).TextColor(p.Muted)
				})

				if busy && !manualUpdateCheck {
					ui.Row(c.Key("ext-busy-" + entry.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						renderPixelOrbitSpinner(c, 14, t.Dark, p, a.motion == int(motionOff) || c.Preferences().ReduceMotion)
						ui.Text(c, tx.ExtPluginWorking()).FontSize(12).TextColor(p.Muted).SingleLine()
					})
				} else if !isInstalled {
					instBtn := settingsPrimaryButton(c, "ext-install-btn-"+entry.ID, p, tx.ExtPluginInstall())
					instBtn.OnClick(func() {
						id := entry.ID
						a.runTargetExtensionRPC(id, "install", 120*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
							var out kongd.PluginInstallOutput
							_, err := cli.Call(ctx, "plugin.install", kongd.PluginInstallInput{
								ID:        id,
								Source:    id,
								AutoGrant: true,
							}, &out)
							return nil, err
						})
					})
				} else {
					enabledVal := installed.Record.Enabled
					sw := settingsSwitchKeyed(c.Key("ext-enable-sw-"+entry.ID), &enabledVal).Label(tx.ExtPluginEnable()).Disabled(manualUpdateCheck)
					sw.OnChange(func() {
						id := entry.ID
						method := "plugin.disable"
						if enabledVal {
							method = "plugin.enable"
						}
						a.runTargetExtensionRPC(id, method, 20*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
							var out kongd.ExtensionStatusInfo
							_, err := cli.Call(ctx, method, map[string]string{"id": id}, &out)
							return nil, err
						})
					})
				}
			})

			if errPluginID == entry.ID && errText != "" {
				ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				})
			}

			if isInstalled {
				ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))
				if isOfficialRyugi {
					a.ryugiUpdateSettingsRow(c, p, installed, busyID != "", manualUpdateCheck, forceUpdateAction)
				}
				ui.Row(c.Key("ext-main-actions-"+entry.ID)).FillWidth().Padding(2, 0, 0, 0).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
					if a.extUI.confirmUninstallID == entry.ID {
						cancelBtn := settingsButton(c, "ext-uninst-cancel-"+entry.ID, p, tx.ServerCancel())
						cancelBtn.OnClick(func() {
							a.extUI.confirmUninstallID = ""
							c.Services().Invalidate()
						})
						confirmBtn := settingsDangerButton(c, "ext-uninst-confirm-"+entry.ID, p, tx.ExtConfirmFullUninstall())
						confirmBtn.OnClick(func() {
							if busyID != "" {
								return
							}
							id := entry.ID
							a.extUI.confirmUninstallID = ""
							a.runTargetExtensionRPC(id, "uninstall", 30*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
								var out kongd.PluginUninstallOutput
								_, err := cli.Call(ctx, "plugin.uninstall", kongd.PluginUninstallInput{
									ID:    id,
									Purge: true,
								}, &out)
								return nil, err
							})
						})
					} else {
						unBtn := settingsDangerButton(c, "ext-uninst-btn-"+entry.ID, p, tx.ExtUninstall())
						unBtn.OnClick(func() {
							a.extUI.confirmUninstallID = entry.ID
							c.Services().Invalidate()
						})
					}
				})
			}
		})
	})

	if !isInstalled {
		return
	}

	settingsHeading(c, p, tx.SettingsAdvancedOptions())
	settingsCard(c, card, func() {
		ui.Column(c.Key("ext-adv-card-"+entry.ID)).FillWidth().Padding(10, 0).Gap(10).Children(func() {
			curProfile := installed.Record.EffectiveSetting("", "skills_profile", "full_workflow")
			ui.Row(c.Key("ext-prof-row-" + entry.ID)).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.ExtWorkflowModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.ExtWorkflowModeDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				profSel := curProfile
				sel := settingsSelect(c.Key("ext-prof-sel-"+entry.ID), &profSel, []selectOption{
					{Value: "full_workflow", Label: tx.ExtWorkflowFull()},
					{Value: "artifacts_only", Label: tx.ExtWorkflowArtifactsOnly()},
				})
				sel.OnChange(func() {
					a.configureTargetExtensionSetting(entry.ID, "skills_profile", profSel)
				})
			})

			curOpenMode := installed.Record.EffectiveSetting("", "open_mode", "timeline_card_only")
			ui.Row(c.Key("ext-open-row-" + entry.ID)).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.ExtOpenModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.ExtOpenModeDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				openSel := curOpenMode
				sel := settingsSelect(c.Key("ext-open-sel-"+entry.ID), &openSel, []selectOption{
					{Value: "timeline_card_only", Label: tx.ExtOpenModeCardOnly()},
					{Value: "right_panel", Label: tx.ExtOpenModeRightPanel()},
					{Value: "external_browser", Label: tx.ExtOpenModeExternalBrowser()},
				})
				sel.OnChange(func() {
					a.configureTargetExtensionSetting(entry.ID, "open_mode", openSel)
				})
			})

			ui.Row(c.Key("ext-actions-"+entry.ID)).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				srcBtn := settingsButton(c, "ext-src-btn-"+entry.ID, p, tx.ExtOpenUpstreamRepo())
				srcBtn.OnClick(func() {
					urlStr := entry.UpstreamRepo
					if a.runtimeReady && urlStr != "" {
						go func() { _ = mygo.Shell.OpenExternal(urlStr) }()
					}
				})

				docBtn := settingsButton(c, "ext-doctor-btn-"+entry.ID, p, tx.ExtRunDiagnostics())
				docBtn.OnClick(func() {
					id := entry.ID
					targetSID := previewSID
					a.runTargetExtensionRPC(id, "doctor", 10*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
						var out kongd.PluginDoctorOutput
						_, err := cli.Call(ctx, "plugin.doctor", kongd.PluginDoctorInput{ID: id}, &out)
						if err != nil {
							return nil, err
						}
						return func() {
							if targetSID == localServerID {
								a.extUI.doctorPluginID = id
								a.extUI.doctorHealthy = out.Healthy
								a.extUI.doctorChecks = out.Checks
							} else if r := a.remoteDeviceSettings(targetSID); r != nil {
								r.extDoctorPluginID = id
								r.extDoctorHealthy = out.Healthy
								r.extDoctorChecks = out.Checks
							}
						}, nil
					})
				})
			})

			if doctorPluginID == entry.ID && len(doctorChecks) > 0 {
				ui.Column(c.Key("ext-doc-results-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
					Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.09)).Gap(4).Children(func() {
					for _, chk := range doctorChecks {
						mark := "✓ "
						col := p.Success
						if !chk.OK {
							mark = "✕ "
							col = p.Danger
						}
						ui.Text(c, fmt.Sprintf("%s%s — %s", mark, chk.Name, chk.Detail)).
							Font(a.monoFontFamily()).FontSize(11).TextColor(col)
					}
				})
			}
		})
	})
}

// extensionBundlesMainSection renders high-frequency plugin installation, activation,
// updates, and connection config inside Settings -> Plugins & Tools.
func (a *app) extensionBundlesMainSection(c *ui.Context, p uiPalette, card ui.Color, first bool) {
	tx := a.tx(c)
	t := c.Theme()
	_, catalog, installedList, busyID, busyAction, errPluginID, errText, _, _ := a.extensionBundlesCatalogState()
	findInstalled := func(id string) (kongd.ExtensionStatusInfo, bool) {
		for _, ext := range installedList {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongd.ExtensionStatusInfo{}, false
	}

	settingsHeading(c, p, tx.ExtPluginsHeading(), first)
	settingsCard(c, card, func() {
		for idx, entry := range catalog {
			if idx > 0 {
				settingsRule(c, p)
			}
			if entry.ID == translationPluginID {
				a.renderTranslationSettingsMainCard(c, p, card)
				continue
			}
			installed, isInstalled := findInstalled(entry.ID)
			busy := busyID == entry.ID
			isOfficialRyugi := entry.ID == "ryugi" && installed.Record.Source == "official_catalog"
			forceUpdateAction := busy && busyAction == extensionForceUpdateAction
			manualUpdateCheck := busy && (busyAction == extensionCheckUpdateAction || forceUpdateAction)

			ui.Column(c.Key("ext-bundle-card-"+entry.ID)).FillWidth().Padding(12, 16).Gap(10).Children(func() {
				ui.Row(c.Key("ext-bundle-hdr-" + entry.ID)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Text(c, entry.Name).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
							version := entry.RecommendedVersion
							if isInstalled && installed.Record.CurrentVersion != "" {
								version = installed.Record.CurrentVersion
								if isOfficialRyugi {
									version, _, _ = strings.Cut(version, "+artifacts.")
								}
							}
							if version != "" {
								ui.Box(c).Padding(2, 6).Radius(5).Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.10)).Children(func() {
									ui.Text(c, "v"+version).Font(a.monoFontFamily()).FontSize(11).TextColor(p.Muted).SingleLine()
								})
							}
							ui.Text(c, tx.ExtPluginByAuthor(entry.UpstreamAuthor)).FontSize(11.5).TextColor(p.Muted).SingleLine()
						})
						ui.Text(c, tx.ExtRyugiSummary()).FontSize(12).TextColor(p.Muted)
					})

					if busy && !manualUpdateCheck {
						ui.Row(c.Key("ext-busy-" + entry.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							renderPixelOrbitSpinner(c, 14, t.Dark, p, a.motion == int(motionOff) || c.Preferences().ReduceMotion)
							ui.Text(c, tx.ExtPluginWorking()).FontSize(12).TextColor(p.Muted).SingleLine()
						})
					} else if !isInstalled {
						instBtn := settingsPrimaryButton(c, "ext-install-btn-"+entry.ID, p, tx.ExtPluginInstall())
						instBtn.OnClick(func() {
							id := entry.ID
							a.runTargetExtensionRPC(id, "install", 120*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
								var out kongd.PluginInstallOutput
								_, err := cli.Call(ctx, "plugin.install", kongd.PluginInstallInput{
									ID:        id,
									Source:    id,
									AutoGrant: true,
								}, &out)
								return nil, err
							})
						})
					} else {
						enabledVal := installed.Record.Enabled
						sw := settingsSwitchKeyed(c.Key("ext-enable-sw-"+entry.ID), &enabledVal).Label(tx.ExtPluginEnable()).Disabled(manualUpdateCheck)
						sw.OnChange(func() {
							id := entry.ID
							method := "plugin.disable"
							if enabledVal {
								method = "plugin.enable"
							}
							a.runTargetExtensionRPC(id, method, 20*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
								var out kongd.ExtensionStatusInfo
								_, err := cli.Call(ctx, method, map[string]string{"id": id}, &out)
								return nil, err
							})
						})
					}
				})

				if errPluginID == entry.ID && errText != "" {
					ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
						Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
					})
				}

				if isInstalled {
					ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))
					if isOfficialRyugi {
						a.ryugiUpdateSettingsRow(c, p, installed, busyID != "", manualUpdateCheck, forceUpdateAction)
					}
					ui.Row(c.Key("ext-main-actions-"+entry.ID)).FillWidth().Padding(2, 0, 0, 0).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
						if a.extUI.confirmUninstallID == entry.ID {
							cancelBtn := settingsButton(c, "ext-uninst-cancel-"+entry.ID, p, tx.ServerCancel())
							cancelBtn.OnClick(func() {
								a.extUI.confirmUninstallID = ""
								c.Services().Invalidate()
							})
							confirmBtn := settingsDangerButton(c, "ext-uninst-confirm-"+entry.ID, p, tx.ExtConfirmFullUninstall())
							confirmBtn.OnClick(func() {
								if busyID != "" {
									return
								}
								id := entry.ID
								a.extUI.confirmUninstallID = ""
								a.runTargetExtensionRPC(id, "uninstall", 30*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
									var out kongd.PluginUninstallOutput
									_, err := cli.Call(ctx, "plugin.uninstall", kongd.PluginUninstallInput{
										ID:    id,
										Purge: true,
									}, &out)
									return nil, err
								})
							})
						} else {
							unBtn := settingsDangerButton(c, "ext-uninst-btn-"+entry.ID, p, tx.ExtUninstall())
							unBtn.OnClick(func() {
								a.extUI.confirmUninstallID = entry.ID
								c.Services().Invalidate()
							})
						}
					})
				}
			})
		}
	})
}

// extensionBundlesAdvancedSection renders low-frequency plugin options inside
// Settings -> Plugins & Tools -> Advanced. Returns true if anything was rendered.
func (a *app) extensionBundlesAdvancedSection(c *ui.Context, p uiPalette, card ui.Color) bool {
	tx := a.tx(c)
	t := c.Theme()
	previewSID, catalog, installedList, _, _, _, _, doctorPluginID, doctorChecks := a.extensionBundlesCatalogState()
	findInstalled := func(id string) (kongd.ExtensionStatusInfo, bool) {
		for _, ext := range installedList {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongd.ExtensionStatusInfo{}, false
	}
	prefs := &a.prefs
	hasAny := prefs.Translation.Enabled
	for _, entry := range catalog {
		if entry.ID != translationPluginID {
			if _, ok := findInstalled(entry.ID); ok {
				hasAny = true
				break
			}
		}
	}
	if !hasAny {
		return false
	}

	settingsHeading(c, p, tx.ToolsPluginsAdvancedHeading(), true)
	settingsCard(c, card, func() {
		rendered := 0
		for _, entry := range catalog {
			if entry.ID == translationPluginID {
				if !prefs.Translation.Enabled {
					continue
				}
				if rendered > 0 {
					settingsRule(c, p)
				}
				rendered++
				a.renderTranslationSettingsAdvancedCard(c, p, card)
				continue
			}
			installed, isInstalled := findInstalled(entry.ID)
			if !isInstalled {
				continue
			}
			if rendered > 0 {
				settingsRule(c, p)
			}
			rendered++

			ui.Column(c.Key("ext-adv-card-"+entry.ID)).FillWidth().Padding(10, 0).Gap(10).Children(func() {
				ui.Text(c, entry.Name).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()

				curProfile := installed.Record.EffectiveSetting("", "skills_profile", "full_workflow")
				ui.Row(c.Key("ext-prof-row-" + entry.ID)).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.ExtWorkflowModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
						ui.Text(c, tx.ExtWorkflowModeDesc()).FontSize(11.5).TextColor(p.Muted)
					})
					profSel := curProfile
					sel := settingsSelect(c.Key("ext-prof-sel-"+entry.ID), &profSel, []selectOption{
						{Value: "full_workflow", Label: tx.ExtWorkflowFull()},
						{Value: "artifacts_only", Label: tx.ExtWorkflowArtifactsOnly()},
					})
					sel.OnChange(func() {
						a.configureTargetExtensionSetting(entry.ID, "skills_profile", profSel)
					})
				})

				curOpenMode := installed.Record.EffectiveSetting("", "open_mode", "timeline_card_only")
				ui.Row(c.Key("ext-open-row-" + entry.ID)).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.ExtOpenModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
						ui.Text(c, tx.ExtOpenModeDesc()).FontSize(11.5).TextColor(p.Muted)
					})
					openSel := curOpenMode
					sel := settingsSelect(c.Key("ext-open-sel-"+entry.ID), &openSel, []selectOption{
						{Value: "timeline_card_only", Label: tx.ExtOpenModeCardOnly()},
						{Value: "right_panel", Label: tx.ExtOpenModeRightPanel()},
						{Value: "external_browser", Label: tx.ExtOpenModeExternalBrowser()},
					})
					sel.OnChange(func() {
						a.configureTargetExtensionSetting(entry.ID, "open_mode", openSel)
					})
				})

				ui.Row(c.Key("ext-actions-"+entry.ID)).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					srcBtn := settingsButton(c, "ext-src-btn-"+entry.ID, p, tx.ExtOpenUpstreamRepo())
					srcBtn.OnClick(func() {
						urlStr := entry.UpstreamRepo
						if a.runtimeReady && urlStr != "" {
							go func() { _ = mygo.Shell.OpenExternal(urlStr) }()
						}
					})

					docBtn := settingsButton(c, "ext-doctor-btn-"+entry.ID, p, tx.ExtRunDiagnostics())
					docBtn.OnClick(func() {
						id := entry.ID
						targetSID := previewSID
						a.runTargetExtensionRPC(id, "doctor", 10*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
							var out kongd.PluginDoctorOutput
							_, err := cli.Call(ctx, "plugin.doctor", kongd.PluginDoctorInput{ID: id}, &out)
							if err != nil {
								return nil, err
							}
							return func() {
								if targetSID == localServerID {
									a.extUI.doctorPluginID = id
									a.extUI.doctorHealthy = out.Healthy
									a.extUI.doctorChecks = out.Checks
								} else if r := a.remoteDeviceSettings(targetSID); r != nil {
									r.extDoctorPluginID = id
									r.extDoctorHealthy = out.Healthy
									r.extDoctorChecks = out.Checks
								}
							}, nil
						})
					})
				})

				if doctorPluginID == entry.ID && len(doctorChecks) > 0 {
					ui.Column(c.Key("ext-doc-results-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
						Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.09)).Gap(4).Children(func() {
						for _, chk := range doctorChecks {
							mark := "✓ "
							col := p.Success
							if !chk.OK {
								mark = "✕ "
								col = p.Danger
							}
							ui.Text(c, fmt.Sprintf("%s%s — %s", mark, chk.Name, chk.Detail)).
								Font(a.monoFontFamily()).FontSize(11).TextColor(col)
						}
					})
				}
			})
		}
	})
	return true
}

func (a *app) ryugiUpdateSettingsRow(c *ui.Context, p uiPalette, installed kongd.ExtensionStatusInfo, busy, manualCheck, forceUpdating bool) {
	tx := a.tx(c)
	state := installed.UpdateState
	if forceUpdating && state != "applying" {
		state = "applying"
	} else if manualCheck && state != "applying" {
		state = "checking"
	}
	if !installed.Record.Enabled {
		state = ""
	}
	status := tx.ExtRyugiUpdateIdle()
	if !installed.Record.Enabled {
		status = tx.ExtRyugiUpdateDisabled()
	}
	statusColor := p.Muted
	switch state {
	case "checking":
		status = tx.UpdatesStatusChecking()
	case "applying":
		status = tx.ExtRyugiUpdateApplying()
	case "current":
		status = tx.UpdatesStatusUpToDate()
	case "waiting_for_idle":
		status = tx.ExtRyugiUpdateWaiting()
	case "updated":
		status = tx.ExtRyugiUpdateInstalled()
	case "failed":
		status = tx.ExtRyugiUpdateFailed()
		statusColor = p.Danger
	}
	triggerUpdate := func(action string, force bool) {
		a.runTargetExtensionRPC(installed.Record.ID, action, 120*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
			var out kongd.ExtensionStatusInfo
			_, err := cli.Call(ctx, "plugin.check_update", kongd.PluginCheckUpdateInput{
				ID:    installed.Record.ID,
				Force: force,
			}, &out)
			return nil, err
		})
	}
	inFlight := state == "checking" || state == "applying"
	disabled := !installed.Record.Enabled || busy || inFlight
	row := ui.Row(c.Key("ext-ryugi-updates")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center)
	labelMinW := float32(0)
	if isPhoneWorkspace(c) || state == "failed" {
		row.Wrap().GapX(12).GapY(8)
		labelMinW = 176
	}
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(labelMinW).Gap(2).Children(func() {
			if installed.RuntimeVersion != "" {
				ui.Text(c, tx.ExtRyugiRuntimeVersion(installed.RuntimeVersion)).FontSize(12.5).FontWeight(500).TextColor(p.Text)
			}
			ui.Text(c, status).FontSize(11.5).TextColor(statusColor)
			if state == "failed" && installed.UpdateError != "" {
				ui.Text(c, installed.UpdateError).FontSize(11.5).TextColor(statusColor).Selectable()
			}
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			switch state {
			case "checking", "applying":
				renderPixelOrbitSpinner(c, 13, c.Theme().Dark, p, a.agentMotionDisabled(c))
				settingsButton(c, "ext-check-update-btn-ryugi", p, tx.UpdatesActionCheck()).Disabled(true)
			case "waiting_for_idle":
				settingsPrimaryButton(c, "ext-force-update-btn-ryugi", p, tx.ExtRyugiForceRestartUpdate()).
					Tooltip(tx.ExtRyugiForceRestartUpdateTooltip()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionForceUpdateAction, true) })
			case "failed":
				settingsButton(c, "ext-check-update-btn-ryugi", p, tx.UpdatesActionCheck()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionCheckUpdateAction, false) })
				settingsButton(c, "ext-force-update-btn-ryugi", p, tx.ExtRyugiForceRestartUpdate()).
					Tooltip(tx.ExtRyugiForceRestartUpdateTooltip()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionForceUpdateAction, true) })
			default:
				settingsButton(c, "ext-check-update-btn-ryugi", p, tx.UpdatesActionCheck()).
					Disabled(disabled).
					OnClick(func() { triggerUpdate(extensionCheckUpdateAction, false) })
			}
		})
	})
}

// renderAgentExtensionArtifactCard renders a review inline when supported by
// its extension and otherwise offers the existing larger preview.
func (a *app) renderAgentExtensionArtifactCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blockID string, item *agentRenderItem, autoOpen bool, statusLabel string,
) {
	if item == nil || item.ArtifactCard == nil {
		return
	}
	if isInlineRyugiArtifact(item.ArtifactCard) {
		a.renderInlineRyugiArtifact(c, t, p, tones, tx, blockID, item, autoOpen, statusLabel)
		return
	}
	card := *item.ArtifactCard
	kindBadge := strings.ToUpper(strings.TrimSpace(card.Kind))
	if kindBadge == "" {
		kindBadge = "ARTIFACT"
	}
	pluginLabel := strings.TrimSpace(card.PluginName)
	if pluginLabel == "" {
		pluginLabel = "Ryugi"
	}
	title := strings.TrimSpace(card.Title)
	if title == "" {
		title = card.Slug
	}

	box := ui.ButtonBase(c.Key("ext-art-card-"+agentItemKey(item))).
		FillWidth().Padding(10, 13).Radius(13).
		Background(p.SurfaceSubtle).Border(0.75, tones.CardBorder).
		Label(title)
	if touchHover(c, box) {
		box.Background(p.Hover).Border(0.75, p.Accent.Alpha(.38))
	}
	box.OnClick(func() {
		a.openExtensionArtifactPreview(blockID, "", card)
	})

	box.Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Padding(2, 7).Radius(6).Background(p.AccentContainer).Shrink(0).Children(func() {
				ui.Text(c, pluginLabel+" · "+kindBadge).FontSize(10.5).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				if strings.TrimSpace(card.Summary) != "" {
					ui.Text(c, card.Summary).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				}
			})
			ui.Box(c).Height(24).Padding(0, 10).Radius(6).Center().Shrink(0).
				Background(p.Canvas).Border(0.5, tones.CardBorder).Children(func() {
				ui.Text(c, tx.ExtArtifactOpenPreview()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
		})
	})
}

// renderAgentExtensionEventCard renders a structured automated review-submission notice card
// preserving chronological order, type badge, artifact jump link, and original line breaks.
func (a *app) renderAgentExtensionEventCard(
	c *ui.Context, _ *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blockID string, item *agentRenderItem,
) {
	if item == nil || item.ExtensionEvent == nil {
		return
	}
	ev := item.ExtensionEvent
	pluginLabel := strings.TrimSpace(ev.PluginName)
	if pluginLabel == "" {
		pluginLabel = "Ryugi"
	}

	ui.Column(c.Key("ext-evt-card-"+agentItemKey(item))).
		FillWidth().Padding(10, 13).Radius(13).Gap(6).
		Background(p.SurfaceSubtle).Border(0.75, tones.CardBorder).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Padding(2, 6).Radius(5).Background(p.Accent.Alpha(.14)).Shrink(0).Children(func() {
				ui.Text(c, pluginLabel).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
			ui.Text(c, ev.Title).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if ev.Artifact != nil {
				artCopy := *ev.Artifact
				jumpBtn := ui.ButtonBase(c.Key("ext-evt-jump-"+agentItemKey(item))).
					Height(22).Padding(0, 8).Radius(6).Center().Shrink(0).
					Background(p.Canvas).Border(0.5, tones.CardBorder).Label(tx.ExtArtifactOpenPreview())
				if touchHover(c, jumpBtn) {
					jumpBtn.Background(p.Hover)
				}
				jumpBtn.OnClick(func() {
					if !a.openInlineRyugiArtifact(blockID, "", artCopy) {
						a.openExtensionArtifactPreview(blockID, "", artCopy)
					}
				})
				jumpBtn.Children(func() {
					ui.Text(c, tx.ExtArtifactOpenPreview()).FontSize(11).TextColor(tones.Secondary).SingleLine()
				})
			}
		})
		body := strings.TrimSpace(ev.DisplaySummary)
		if body == "" {
			body = sanitizeExtensionEventBody(ev.EventType, ev.Body)
		}
		if body != "" {
			ui.Text(c, body).FontSize(12).TextColor(tones.Secondary)
		}
	})
}
