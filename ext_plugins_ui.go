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

const extensionCheckUpdateAction = "check_update"

type extensionUIState struct {
	loaded             bool
	extensions         []kongd.ExtensionStatusInfo
	catalog            []kongd.OfficialCatalogEntry
	busyID             string
	busyAction         string
	errText            string
	errPluginID        string
	confirmUninstallID string
	doctorPluginID     string
	doctorHealthy      bool
	doctorChecks       []kongd.PluginDoctorCheck
	bridge             extViewBridge
	mobilePreview      *rightPanelSurface
	inlineRyugi        inlineRyugiState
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
	a.extUI.loaded = true
	a.extUI.extensions = append([]kongd.ExtensionStatusInfo(nil), extensions...)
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
	cli := a.server.client
	if cli == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out kongd.PluginCatalogOutput
		if _, err := cli.Call(ctx, "plugin.catalog", nil, &out); err != nil {
			return
		}
		a.postExtUIUpdate(func() {
			a.applyExtensionsSnapshot(out.Extensions, out.Catalog)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) runExtensionRPC(pluginID, action string, timeout time.Duration, fn func(ctx context.Context, cli *kongd.Client) (func(), error)) {
	if a.extUI.busyID != "" {
		return
	}
	cli := a.server.client
	if cli == nil {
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
		applyUI, err := fn(ctx, cli)
		var snap kongd.PluginCatalogOutput
		_, _ = cli.Call(ctx, "plugin.catalog", nil, &snap)

		a.postExtUIUpdate(func() {
			a.extUI.busyID = ""
			a.extUI.busyAction = ""
			if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
				a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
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
	if a.settings.editingRemotePrefsID != "" && a.settings.localLocaleOverride != "" {
		return a.settings.localLocaleOverride
	}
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
	}

	refresh(a.extUI.mobilePreview)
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
	cli := a.serverClientFor(serverID)
	if cli == nil && serverID == localServerID {
		cli = a.server.client
	}
	if cli == nil {
		if tab != nil {
			tab.BrowserErr = a.msg().RpBrowserConnectionUnavailable()
			tab.ExtensionTicketErr = true
		} else {
			a.queueToast("error", card.Title, a.msg().RpBrowserConnectionUnavailable())
		}
		a.invalidateAllWindows()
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
		a.invalidateAllWindows()
	}
	const routeKind = "hub"
	subpath := card.Kind + "/" + card.Slug
	if card.Kind == "library" {
		subpath = ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	if tab != nil {
		tab.ExtensionPreviewCancel = cancel
	}
	go func() {
		defer cancel()
		var ticketOut kongd.PluginIssueViewTicketOutput
		request := kongd.PluginIssueViewTicketInput{
			PluginID:    card.PluginID,
			ProjectRoot: card.ProjectRoot,
			SessionID:   card.SessionID,
			RouteKind:   routeKind,
			Subpath:     subpath,
		}
		_, err := cli.Call(ctx, "plugin.view_ticket", request, &ticketOut)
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
				bridgeURL, err = a.extUI.bridge.ensureOriginURL(a.serverClientFor, serverID, request, ticketOut)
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
				a.invalidateAllWindows()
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

// extensionBundlesSettingsSection renders the Extension Plugins management section in Settings -> Integrations.
func (a *app) extensionBundlesSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	previewSID := a.settingsPreviewServerID()

	var catalog []kongd.OfficialCatalogEntry
	var installedList []kongd.ExtensionStatusInfo
	var busyID, busyAction, errPluginID, errText string
	var doctorPluginID string
	var doctorChecks []kongd.PluginDoctorCheck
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
	findInstalled := func(id string) (kongd.ExtensionStatusInfo, bool) {
		for _, ext := range installedList {
			if ext.Record.ID == id {
				return ext, true
			}
		}
		return kongd.ExtensionStatusInfo{}, false
	}

	settingsHeading(c, p, tx.ExtPluginsHeading())
	settingsCard(c, card, func() {
		for idx, entry := range catalog {
			if idx > 0 {
				settingsRule(c, p)
			}
			if entry.ID == translationPluginID {
				a.renderTranslationSettingsCard(c, p, card)
				continue
			}
			installed, isInstalled := findInstalled(entry.ID)
			busy := busyID == entry.ID
			isOfficialRyugi := entry.ID == "ryugi" && installed.Record.Source == "official_catalog"
			manualUpdateCheck := busy && busyAction == extensionCheckUpdateAction

			ui.Column(c.Key("ext-bundle-card-"+entry.ID)).FillWidth().Padding(12, 16).Gap(10).Children(func() {
				// Top header row: Title + Author attribution + Version badge + Install / Switch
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
							a.runTargetExtensionRPC(id, "install", 120*time.Second, func(ctx context.Context, cli *kongd.Client) (func(), error) {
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
							a.runTargetExtensionRPC(id, method, 20*time.Second, func(ctx context.Context, cli *kongd.Client) (func(), error) {
								var out kongd.ExtensionStatusInfo
								_, err := cli.Call(ctx, method, map[string]string{"id": id}, &out)
								return nil, err
							})
						})
					}
				})

				// Inline error display right beside the control (DESIGN.md §6)
				if errPluginID == entry.ID && errText != "" {
					ui.Row(c.Key("ext-err-"+entry.ID)).FillWidth().Padding(8, 10).Radius(8).
						Background(p.Danger.Alpha(.10)).Border(0.5, p.Danger.Alpha(.30)).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
					})
				}

				if isInstalled {
					ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))

					if isOfficialRyugi {
						a.ryugiUpdateSettingsRow(c, p, installed, busyID != "", manualUpdateCheck)
					}

					// Workflow Mode selector (full_workflow vs artifacts_only)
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
							id := entry.ID
							chosen := profSel
							a.runTargetExtensionRPC(id, "configure", 10*time.Second, func(ctx context.Context, cli *kongd.Client) (func(), error) {
								var out kongd.ExtensionStatusInfo
								_, err := cli.Call(ctx, "plugin.configure", kongd.PluginConfigureInput{
									ID:       id,
									Settings: map[string]string{"skills_profile": chosen},
								}, &out)
								return nil, err
							})
						})
					})

					// Artifact Display selector (timeline_card_only vs right_panel vs external_browser)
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
							id := entry.ID
							chosen := openSel
							a.runTargetExtensionRPC(id, "configure", 10*time.Second, func(ctx context.Context, cli *kongd.Client) (func(), error) {
								var out kongd.ExtensionStatusInfo
								_, err := cli.Call(ctx, "plugin.configure", kongd.PluginConfigureInput{
									ID:       id,
									Settings: map[string]string{"open_mode": chosen},
								}, &out)
								return nil, err
							})
						})
					})

					// Footer actions: Upstream Source · Diagnostics · Rollback · Full Uninstall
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
							a.runTargetExtensionRPC(id, "doctor", 10*time.Second, func(ctx context.Context, cli *kongd.Client) (func(), error) {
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

						if installed.CanRollback {
							previousVersion := installed.PreviousVer
							if isOfficialRyugi {
								previousVersion, _, _ = strings.Cut(previousVersion, "+artifacts.")
							}
							restorePair := isOfficialRyugi && installed.PreviousRuntimeVersion != ""
							label := tx.ExtRollbackPrev(previousVersion)
							if restorePair {
								label = tx.ExtRyugiRestorePair()
							}
							rbBtn := settingsButton(c, "ext-rb-btn-"+entry.ID, p, label)
							if restorePair {
								rbBtn.Tooltip(tx.ExtRyugiRestorePairVersions(previousVersion, installed.PreviousRuntimeVersion))
							}
							if isOfficialRyugi {
								rbBtn.Disabled(busyID != "" || installed.UpdateState == "checking" || installed.UpdateState == "applying")
							}
							rbBtn.OnClick(func() {
								id := entry.ID
								a.runTargetExtensionRPC(id, "rollback", 20*time.Second, func(ctx context.Context, cli *kongd.Client) (func(), error) {
									var out kongd.ExtensionStatusInfo
									_, err := cli.Call(ctx, "plugin.rollback", kongd.PluginRollbackInput{ID: id}, &out)
									return nil, err
								})
							})
						}

						ui.Box(c).Grow(1)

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
								a.runTargetExtensionRPC(id, "uninstall", 30*time.Second, func(ctx context.Context, cli *kongd.Client) (func(), error) {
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
				}
			})
		}
	})
}

func (a *app) ryugiUpdateSettingsRow(c *ui.Context, p uiPalette, installed kongd.ExtensionStatusInfo, busy, manualCheck bool) {
	tx := a.tx(c)
	state := installed.UpdateState
	if manualCheck && state != "applying" {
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
	ui.Row(c.Key("ext-ryugi-updates")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			if installed.RuntimeVersion != "" {
				ui.Text(c, tx.ExtRyugiRuntimeVersion(installed.RuntimeVersion)).FontSize(12.5).FontWeight(500).TextColor(p.Text)
			}
			ui.Text(c, status).FontSize(11.5).TextColor(statusColor)
			if state == "failed" && installed.UpdateError != "" {
				ui.Text(c, installed.UpdateError).FontSize(11.5).TextColor(statusColor).Selectable()
			}
		})
		settingsButton(c, "ext-check-update-btn-ryugi", p, tx.UpdatesActionCheck()).
			Disabled(!installed.Record.Enabled || busy || state == "checking" || state == "applying").OnClick(func() {
			a.runTargetExtensionRPC(installed.Record.ID, extensionCheckUpdateAction, 120*time.Second, func(ctx context.Context, cli *kongd.Client) (func(), error) {
				var out kongd.ExtensionStatusInfo
				_, err := cli.Call(ctx, "plugin.check_update", map[string]string{"id": installed.Record.ID}, &out)
				return nil, err
			})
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
		if body := sanitizeExtensionEventBody(ev.EventType, ev.Body); body != "" {
			ui.Text(c, body).FontSize(12).TextColor(tones.Secondary)
		}
	})
}
