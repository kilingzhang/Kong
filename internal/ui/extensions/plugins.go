package extensions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
)

type hostNodeCaller struct {
	host Host
	sid  string
}

func (c hostNodeCaller) Call(ctx context.Context, method string, params, out any) (uint64, error) {
	return c.host.CallServerNode(ctx, c.sid, method, params, out)
}

// CatalogSnapshot returns a point-in-time snapshot of local extension catalog and status.
func (c *Controller) CatalogSnapshot() CatalogSnapshot {
	return CatalogSnapshot{
		Loaded:         c.loaded,
		Catalog:        c.catalog,
		Installed:      c.extensions,
		BusyID:         c.busyID,
		BusyAction:     c.busyAction,
		ErrPluginID:    c.errPluginID,
		ErrText:        c.errText,
		DoctorPluginID: c.doctorPluginID,
		DoctorHealthy:  c.doctorHealthy,
		DoctorChecks:   c.doctorChecks,
	}
}

// InstalledExtensions returns the current installed extensions list.
func (c *Controller) InstalledExtensions() []kongrpc.ExtensionStatusInfo {
	return c.extensions
}

// SetDoctorResult stores diagnostic results for pluginID on the local server.
func (c *Controller) SetDoctorResult(pluginID string, healthy bool, checks []kongrpc.PluginDoctorCheck) {
	c.doctorPluginID = pluginID
	c.doctorHealthy = healthy
	c.doctorChecks = checks
}

// ApplySnapshot updates installed extensions and official catalog entries and
// tears down views or reloads WebViews whose plugin version changed.
func (c *Controller) ApplySnapshot(extensions []kongrpc.ExtensionStatusInfo, catalog []kongrpc.OfficialCatalogEntry) {
	var prevVersions map[string][2]string
	if c.loaded {
		prevVersions = make(map[string][2]string, len(c.extensions))
		for _, ext := range c.extensions {
			if ext.Record.Enabled {
				prevVersions[ext.Record.ID] = [2]string{ext.Record.CurrentVersion, ext.RuntimeVersion}
			}
		}
	}
	c.loaded = true
	c.extensions = append([]kongrpc.ExtensionStatusInfo(nil), extensions...)
	c.ReconcileActionWindows()
	if len(catalog) > 0 {
		c.catalog = append([]kongrpc.OfficialCatalogEntry(nil), catalog...)
	} else if len(c.catalog) == 0 {
		c.catalog = kongrpc.BuiltInExtensionCatalog()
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
	if c.doctorPluginID != "" && !installedSet[c.doctorPluginID] {
		c.doctorPluginID = ""
		c.doctorChecks = nil
	}
	for _, cat := range c.catalog {
		if !activeSet[cat.ID] {
			if cat.ID == "artideck" {
				for _, page := range c.InlineArtideck.Previews {
					if page.Key.ServerID == kit.LocalServerID {
						c.RemoveInlineArtideckPreview(page)
					}
				}
			}
			c.host.CloseExtServerPlugin(kit.LocalServerID, cat.ID)
			c.closeMobileExtensionPlugin(kit.LocalServerID, cat.ID)
			c.host.CloseExtensionRightPanelTabs(cat.ID)
		}
	}
	for _, ext := range extensions {
		if !ext.Record.Enabled {
			continue
		}
		if prev, ok := prevVersions[ext.Record.ID]; ok &&
			(prev[0] != ext.Record.CurrentVersion || prev[1] != ext.RuntimeVersion) {
			c.ReloadPreviews(kit.LocalServerID, ext.Record.ID)
		}
	}
}

// ReloadPreviews refreshes active extension pages matching serverID and pluginID.
func (c *Controller) ReloadPreviews(serverID, pluginID string) {
	if c == nil || pluginID == "" {
		return
	}
	serverID = kit.NormalizeServerID(serverID)
	if !c.host.HasControlBackendFor(serverID) {
		return
	}
	seen := make(map[*PageSurface]struct{})
	reload := func(s *PageSurface) {
		if s == nil || s.ExtensionPreview == nil || s.BrowserURL == "" || s.BrowserRefreshing {
			return
		}
		if s.ExtensionPreview.ServerID != serverID || s.ExtensionPreview.Card.PluginID != pluginID {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		c.host.ReloadBrowserPage(s)
	}
	reload(c.MobilePreview)
	for _, s := range c.MobilePreviewBack {
		reload(s)
	}
	for _, s := range c.ActionWindows {
		reload(s)
	}
	for _, page := range c.InlineArtideck.Previews {
		if page != nil {
			reload(page.Surface)
		}
	}
	for _, s := range c.host.RightPanelPages() {
		reload(s)
	}
}

// HandleExtensionsChangedEvent decodes a server extensions_changed event and applies it locally.
func (c *Controller) HandleExtensionsChangedEvent(raw json.RawMessage) {
	var snap kongrpc.PluginCatalogOutput
	if json.Unmarshal(raw, &snap) != nil {
		return
	}
	if len(snap.Plugins) > 0 {
		c.host.SetServerPlugins(snap.Plugins)
	}
	c.ApplySnapshot(snap.Extensions, snap.Catalog)
	c.host.InvalidateAgentSkillsForServer(kit.LocalServerID)
}

// InstalledByID returns the installed extension status for id, if present.
func (c *Controller) InstalledByID(id string) (kongrpc.ExtensionStatusInfo, bool) {
	for _, ext := range c.extensions {
		if ext.Record.ID == id {
			return ext, true
		}
	}
	return kongrpc.ExtensionStatusInfo{}, false
}

// RefreshCatalogAsync fetches the latest local extension catalog asynchronously.
func (c *Controller) RefreshCatalogAsync() {
	if !c.host.HasGateway() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out kongrpc.PluginCatalogOutput
		if _, err := c.host.CallGatewayLocal(ctx, "plugin.catalog", nil, &out); err != nil {
			return
		}
		c.host.PostUIUpdate(func() {
			c.ApplySnapshot(out.Extensions, out.Catalog)
			c.host.InvalidateAllWindows()
		})
	}()
}

// RunRPC executes an extension management RPC on the local server and refreshes catalog state.
func (c *Controller) RunRPC(pluginID, action string, timeout time.Duration, fn func(ctx context.Context, cli NodeCallClient) (func(), error)) {
	if c.busyID != "" {
		return
	}
	if !c.host.HasControlBackendFor(kit.LocalServerID) {
		c.errPluginID = pluginID
		c.errText = c.host.Messages().TrayServerDisconnected()
		c.host.InvalidateAllWindows()
		return
	}
	c.busyID = pluginID
	c.busyAction = action
	c.errText = ""
	c.errPluginID = ""
	c.host.InvalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		caller := hostNodeCaller{host: c.host, sid: kit.LocalServerID}
		applyUI, err := fn(ctx, caller)
		var snap kongrpc.PluginCatalogOutput
		_, _ = caller.Call(ctx, "plugin.catalog", nil, &snap)

		c.host.PostUIUpdate(func() {
			c.busyID = ""
			c.busyAction = ""
			if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
				c.ApplySnapshot(snap.Extensions, snap.Catalog)
			}
			if err == nil && action != "doctor" {
				c.host.InvalidateAgentSkillsForServer(kit.LocalServerID)
			}
			if err == nil && applyUI != nil {
				applyUI()
			}
			if err != nil {
				c.errPluginID = pluginID
				c.errText = err.Error()
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

func (c *Controller) setCachedLocalSetting(pluginID, key, value string) {
	for i := range c.extensions {
		if c.extensions[i].Record.ID != pluginID {
			continue
		}
		if c.extensions[i].Record.Settings == nil {
			c.extensions[i].Record.Settings = make(map[string]string)
		}
		c.extensions[i].Record.Settings[key] = value
	}
}

// ConfigureTargetSetting updates a plugin setting optimistically and persists it across target servers.
func (c *Controller) ConfigureTargetSetting(pluginID, key, value string) {
	sids := c.host.SettingsMutationServerIDs()
	if len(sids) == 0 {
		return
	}
	c.configureSeq++
	seq := c.configureSeq
	for _, sid := range sids {
		if key == "skills_profile" {
			c.host.InvalidateAgentSkillsForServer(sid)
		}
		if sid == kit.LocalServerID {
			c.setCachedLocalSetting(pluginID, key, value)
			c.errText = ""
			c.errPluginID = ""
		} else {
			c.host.SetRemoteExtensionSetting(sid, pluginID, key, value)
			c.host.ClearRemoteExtensionError(sid)
		}
	}
	c.host.InvalidateAllWindows()

	callOne := func(ctx context.Context, sid string) (kongrpc.PluginCatalogOutput, error) {
		var out kongrpc.ExtensionStatusInfo
		_, err := c.host.CallServerNode(ctx, sid, "plugin.configure", kongrpc.PluginConfigureInput{
			ID:       pluginID,
			Settings: map[string]string{key: value},
		}, &out)
		var snap kongrpc.PluginCatalogOutput
		_, _ = c.host.CallServerNode(ctx, sid, "plugin.catalog", nil, &snap)
		return snap, err
	}

	if len(sids) == 1 && sids[0] == kit.LocalServerID {
		if !c.host.HasControlBackendFor(kit.LocalServerID) {
			c.errPluginID = pluginID
			c.errText = c.host.Messages().TrayServerDisconnected()
			c.host.InvalidateAllWindows()
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			snap, err := callOne(ctx, kit.LocalServerID)
			c.host.PostUIUpdate(func() {
				if c.configureSeq == seq && (len(snap.Catalog) > 0 || len(snap.Extensions) > 0) {
					c.ApplySnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil {
					c.host.InvalidateAgentSkillsForServer(kit.LocalServerID)
				} else {
					c.errPluginID = pluginID
					c.errText = err.Error()
				}
				c.host.InvalidateAllWindows()
			})
		}()
		return
	}

	c.host.FanOutDeviceMutationTimeout(sids, 10*time.Second, func(ctx context.Context, sid string) error {
		if !c.host.HasControlBackendFor(sid) {
			c.host.RunServerMain(func() {
				if sid == kit.LocalServerID {
					c.errPluginID = pluginID
					c.errText = c.host.Messages().TrayServerDisconnected()
				} else {
					c.host.SetRemoteExtensionError(sid, pluginID, c.host.Messages().TrayServerDisconnected())
				}
				c.host.InvalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		snap, err := callOne(ctx, sid)
		c.host.RunServerMain(func() {
			if sid == kit.LocalServerID {
				if c.configureSeq == seq && (len(snap.Catalog) > 0 || len(snap.Extensions) > 0) {
					c.ApplySnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil {
					c.host.InvalidateAgentSkillsForServer(kit.LocalServerID)
				} else {
					c.errPluginID = pluginID
					c.errText = err.Error()
				}
			} else {
				if c.configureSeq == seq && (len(snap.Catalog) > 0 || len(snap.Extensions) > 0) {
					c.host.ApplyRemoteExtensionCatalog(sid, snap.Extensions, snap.Catalog)
				}
				if err == nil {
					c.host.InvalidateAgentSkillsForServer(sid)
				} else {
					c.host.SetRemoteExtensionError(sid, pluginID, err.Error())
				}
			}
			c.host.InvalidateAllWindows()
		})
		return err
	})
}

// RefreshPreviewLocales propagates language changes to all open extension WebView surfaces.
func (c *Controller) RefreshPreviewLocales() {
	locale := c.host.CurrentLocale()
	c.host.SetBridgeLocale(locale)
	localeTag, _, _ := nodebridge.BrowserLocale(locale)

	seen := make(map[*PageSurface]struct{})
	refresh := func(s *PageSurface) {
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
		targetURL := s.currentExtensionURL()
		if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
			s.BrowserView.Destroy()
			s.BrowserView = nil
		}
		c.host.NavigateBrowserPage(s, targetURL)
		if s.BrowserWindow != nil {
			c.InvalidateSurface(s)
		}
	}

	refresh(c.MobilePreview)
	for _, s := range c.ActionWindows {
		refresh(s)
	}
	for _, page := range c.InlineArtideck.Previews {
		if page != nil {
			refresh(page.Surface)
		}
	}
	for _, s := range c.host.RightPanelPages() {
		refresh(s)
	}
}

// ReleaseViewOrigin closes an extension loopback bridge origin once no live surface uses it.
func (c *Controller) ReleaseViewOrigin(rawURL string) {
	origin := nodebridge.ViewOrigin(rawURL)
	if origin == "" {
		return
	}
	isUsingOrigin := func(s *PageSurface) bool {
		return s != nil && s.ExtensionPreview != nil && nodebridge.ViewOrigin(s.BrowserURL) == origin
	}
	if isUsingOrigin(c.MobilePreview) {
		return
	}
	for _, s := range c.ActionWindows {
		if isUsingOrigin(s) {
			return
		}
	}
	for _, page := range c.InlineArtideck.Previews {
		if page != nil && isUsingOrigin(page.Surface) {
			return
		}
	}
	for _, s := range c.host.RightPanelPages() {
		if isUsingOrigin(s) {
			return
		}
	}
	c.host.CloseExtOrigin(origin)
}

func artideckLANStatus(installed []kongrpc.ExtensionStatusInfo) *kongrpc.ArtideckLANStatus {
	for _, ext := range installed {
		if ext.Record.ID == agentproto.ArtideckPluginID {
			return ext.ArtideckLAN
		}
	}
	return nil
}

func artideckViewQuery(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	query, view := u.Query(), make(url.Values)
	for _, key := range []string{"page", "view", "focus"} {
		if value := query.Get(key); value != "" {
			view.Set(key, value)
		}
	}
	return view.Encode()
}

// OpenArtifactLink resolves a markdown Artideck artifact link and opens it inline or in preview.
func (c *Controller) OpenArtifactLink(blockID, serverID, dest string) bool {
	kind, slug, ok := kongproto.ParseArtideckArtifactURL(dest)
	if !ok {
		installed, _ := c.host.ExtensionCatalogForServer(serverID)
		lan := artideckLANStatus(installed)
		if lan == nil || !lan.Enabled || lan.State != kongrpc.ArtideckLANReady {
			return false
		}
		kind, slug, ok = kongproto.ParseArtideckLANArtifactURL(dest, lan.URL)
		if !ok {
			return false
		}
	}
	card := agentproto.ArtifactCardMeta{
		PluginID: agentproto.ArtideckPluginID,
		Kind:     kind,
		Slug:     slug,
		Title:    kind + " / " + slug,
	}
	// A link to a specific view gets its own preview so the location applies at load.
	viewQuery := artideckViewQuery(dest)
	if viewQuery == "" && c.OpenInlineArtideckArtifact(blockID, serverID, card) {
		return true
	}
	preview := c.ArtifactPreviewFor(blockID, serverID, card)
	preview.viewQuery = viewQuery
	c.openArtifactPreview(preview)
	return true
}

// ArtifactPreviewFor builds normalized ArtifactPreview metadata anchored to anchorBlockID.
func (c *Controller) ArtifactPreviewFor(anchorBlockID, serverID string, card agentproto.ArtifactCardMeta) *ArtifactPreview {
	exists, blkSessionID, blkServerID := c.host.BlockInfo(anchorBlockID)
	if serverID == "" {
		serverID = kit.LocalServerID
		if exists {
			serverID = blkServerID
		}
		if serverID == kit.LocalServerID {
			if sessionServer, _ := kit.SplitServerEntityID(card.SessionID); sessionServer != kit.LocalServerID {
				serverID = sessionServer
			}
		}
	}
	if card.SessionID == "" && exists {
		card.SessionID = blkSessionID
	}
	_, card.SessionID = kit.SplitServerEntityID(card.SessionID)
	card.ProjectRoot = strings.TrimSpace(card.ProjectRoot)
	if card.ProjectRoot == "" && exists {
		card.ProjectRoot = c.host.BlockEffectiveProjectRoot(anchorBlockID)
	}
	card.PluginID = agentproto.CanonicalArtideckPluginID(strings.TrimSpace(card.PluginID))
	if card.PluginID == "" {
		card.PluginID = agentproto.ArtideckPluginID
	}
	card.Kind = strings.ToLower(strings.TrimSpace(card.Kind))
	card.Slug = strings.TrimSpace(card.Slug)
	return &ArtifactPreview{
		AnchorBlockID: anchorBlockID,
		ServerID:      kit.NormalizeServerID(serverID),
		Card:          card,
	}
}

// OpenArtifactPreview opens an artifact preview in the right panel (desktop) or fullscreen (mobile).
func (c *Controller) OpenArtifactPreview(anchorBlockID, serverID string, card agentproto.ArtifactCardMeta) {
	c.openArtifactPreview(c.ArtifactPreviewFor(anchorBlockID, serverID, card))
}

func (c *Controller) openArtifactPreview(preview *ArtifactPreview) {
	if c.host.IsDesktopPlatform() {
		c.LoadArtifactPreview(preview, nil)
		return
	}
	tab := c.MobilePreview
	if tab == nil || !tab.ExtensionPreview.SameArtifact(preview) || tab.ExtensionPreview.viewQuery != preview.viewQuery {
		c.closeAllMobilePreviews()
		tab = &PageSurface{
			Title:                preview.Card.Title,
			BrowserNodeID:        preview.ServerID,
			BrowserAnchorBlockID: preview.AnchorBlockID,
			ExtensionPreview:     preview,
		}
		c.MobilePreview = tab
	}
	c.LoadArtifactPreview(tab.ExtensionPreview, tab)
}

func (p *ArtifactPreview) browserURL(bridgeURL string) (string, error) {
	if p.viewQuery == "" {
		return bridgeURL, nil
	}
	u, err := url.Parse(bridgeURL)
	if err != nil {
		return "", err
	}
	query := u.Query()
	view, _ := url.ParseQuery(p.viewQuery)
	for key, values := range view {
		query[key] = values
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

// AutoOpenIncomingArtifact opens newly arrived artifact cards automatically when
// the plugin's effective open_mode setting is "right_panel", or opens a remote
// LAN link in the local external browser when open_mode is "external_browser"
// and the remote host has Artideck LAN Access enabled.
func (c *Controller) AutoOpenIncomingArtifact(blockID, serverID string, card agentproto.ArtifactCardMeta, installed []kongrpc.ExtensionStatusInfo) {
	cardPluginID := agentproto.CanonicalArtideckPluginID(card.PluginID)
	for _, ext := range installed {
		if agentproto.CanonicalArtideckPluginID(ext.Record.ID) != cardPluginID {
			continue
		}
		switch ext.Record.EffectiveSetting(card.ProjectID, "open_mode", "timeline_card_only") {
		case "right_panel":
			if !IsInlineArtideckArtifact(&card) {
				c.OpenArtifactPreview(blockID, serverID, card)
				return
			}
			preview := c.ArtifactPreviewFor(blockID, serverID, card)
			page := c.EnsureInlineArtideckPreview(preview, c.InlineArtideckArtifactKey(preview))
			c.PresentInlineArtideckPreview(blockID, page)
			return
		case "external_browser":
			if cardPluginID == agentproto.ArtideckPluginID &&
				kit.NormalizeServerID(serverID) != kit.LocalServerID &&
				ext.ArtideckLAN != nil && ext.ArtideckLAN.Enabled {
				preview := c.ArtifactPreviewFor(blockID, serverID, card)
				c.openArtideckArtifactExternal(preview, "", "", nil, c.host.OpenExternalURL)
			}
			return
		}
	}
}

// LoadArtifactPreview obtains a fresh ticket and loads or reloads the target PageSurface.
// A reload retains the surface and its WebView even when the loopback origin changes.
func (c *Controller) LoadArtifactPreview(preview *ArtifactPreview, tab *PageSurface) {
	card, serverID := preview.Card, preview.ServerID
	if !c.host.HasControlBackendFor(serverID) {
		if tab != nil {
			tab.BrowserErr = c.host.Messages().RpBrowserConnectionUnavailable()
			tab.ExtensionTicketErr = true
		} else {
			c.host.QueueErrorToast(card.Title, c.host.Messages().RpBrowserConnectionUnavailable())
		}
		c.InvalidateSurface(tab)
		return
	}
	resumeLoadedPage := false
	if tab != nil {
		if tab.BrowserRefreshing {
			return
		}
		tab.BrowserRefreshing = true
		resumeLoadedPage = tab.ExtensionTicketErr && tab.BrowserURL != "" &&
			(!c.host.RuntimeReady() || (tab.BrowserView != nil && !tab.BrowserView.IsDestroyed()))
		tab.BrowserErr = ""
		c.InvalidateSurface(tab)
	}
	request := kongrpc.PluginIssueViewTicketInput{
		PluginID: card.PluginID, ProjectRoot: card.ProjectRoot, SessionID: card.SessionID, RouteKind: "hub", Subpath: preview.artifactSubpath(),
	}
	if tab != nil && tab.SidebarAction != nil {
		request = kongrpc.PluginIssueViewTicketInput{PluginID: card.PluginID, SidebarActionID: tab.SidebarAction.ID}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	if tab != nil {
		tab.ExtensionPreviewCancel = cancel
	}
	go func() {
		defer cancel()
		var ticketOut kongrpc.PluginIssueViewTicketOutput
		_, err := c.host.CallServerNode(ctx, serverID, "plugin.view_ticket", request, &ticketOut)
		c.host.PostUIUpdate(func() {
			if tab != nil && tab.ExtensionPreview != preview {
				return
			}
			if tab != nil {
				tab.ExtensionPreviewCancel = nil
				tab.BrowserRefreshing = false
				if page := tab.InlineArtideck; page != nil && !c.InlineArtideckCanFinish(page, preview) {
					return
				}
			}
			var bridgeURL string
			if err == nil {
				c.host.SetBridgeLocale(c.host.CurrentLocale())
				bridgeURL, err = c.host.EnsureExtURL(serverID, request, ticketOut)
				if err == nil {
					bridgeURL, err = preview.browserURL(bridgeURL)
				}
			}
			if tab != nil {
				wantLocale, _, _ := nodebridge.BrowserLocale(c.host.CurrentLocale())
				if err != nil {
					tab.BrowserErr = err.Error()
					tab.ExtensionTicketErr = true
				} else if resumeLoadedPage && tab.BrowserURL == bridgeURL && tab.ExtensionLocale == wantLocale {
					tab.ExtensionTicketErr = false
				} else {
					c.host.NavigateBrowserPage(tab, bridgeURL)
				}
				c.InvalidateSurface(tab)
				return
			}
			if err != nil {
				c.host.QueueErrorToast(card.Title, err.Error())
				c.host.InvalidateAllWindows()
				return
			}
			c.host.OpenRightPanelSurfaceWithPreview(preview.AnchorBlockID, bridgeURL, preview)
		})
	}()
}
