package main

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
	"runtime"
	"strings"
	"time"
)

type settingsDeviceTarget struct {
	ID            string
	Label         string
	Subtitle      string
	IsLocal       bool
	Connected     bool
	Connecting    bool
	TransportKind string
}

type remoteDeviceSettingsState struct {
	serverID        string
	srvConn         remoteDevServerConnState
	status          kongproto.ServerStatus
	formState       remoteDevFormState
	lastErr         string
	remoteHost      kongproto.RemoteHostStatus
	extCatalogState remoteDevExtensionsState
	p2pProbing      bool
	p2pProbe        p2p.ProbeResult
	codexAgyBins    remoteDevCodexAgyBinsState
	extKongBins     remoteDevExtKongBinsState
	profiles        []agentproto.ExecutionProfile
	claudeForm      claudeSettingsFormState
	agyForm         antigravitySettingsFormState
}

type remoteDevFormState struct {
	draft            kongproto.ServerSettings
	draftReady       bool
	settingsDirty    bool
	settingsInFlight *kongproto.ServerSettings
	busy             bool
	signingIn        bool
	signingOut       bool
	pendingAuthURL   string
	lastErrScope     string
}

type remoteDevServerConnState struct {
	statusLoaded      bool
	statusLoading     bool
	pairedLoaded      bool
	pairedLoading     bool
	pairedClients     []kongproto.PairedClientSummary
	remoteHostLoaded  bool
	remoteHostLoading bool
	remoteHostErr     string
}

type remoteDevCodexAgyBinsState struct {
	codexBinaryLoaded  bool
	codexBinaryLoading bool
	codexBinaryBusy    bool
	codexBinary        agentproto.ProviderBinaryState
	agyBinaryLoaded    bool
	agyBinaryLoading   bool
	agyBinaryBusy      bool
	agyBinary          agentproto.ProviderBinaryState
}

type remoteDevExtKongBinsState struct {
	extCLILoaded       bool
	extCLILoading      bool
	extCLIBusy         map[string]bool
	extCLIs            map[string]agentproto.ProviderBinaryState
	kongCLILoaded      bool
	kongCLILoading     bool
	kongCLIReqBusy     bool
	kongCLI            agentproto.KongCLICommandState
	kongCLIErrFallback string
}

type remoteDevExtensionsState struct {
	remoteHostBusy    bool
	profilesLoaded    bool
	profilesLoading   bool
	extLoaded         bool
	extLoading        bool
	extBusyID         string
	extBusyAction     string
	extErrText        string
	extErrID          string
	extensions        []kongrpc.ExtensionStatusInfo
	extCatalog        []kongrpc.OfficialCatalogEntry
	extDoctorPluginID string
	extDoctorHealthy  bool
	extDoctorChecks   []kongrpc.PluginDoctorCheck
}

func (a *app) remoteDeviceSettings(serverID string) *remoteDeviceSettingsState {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return nil
	}
	if a.settingsDeferred.remoteDevices == nil {
		a.settingsDeferred.remoteDevices = make(map[string]*remoteDeviceSettingsState)
	}
	st, ok := a.settingsDeferred.remoteDevices[sid]
	if !ok || st == nil {
		st = &remoteDeviceSettingsState{
			serverID: sid,
			extKongBins: remoteDevExtKongBinsState{
				extCLIBusy: make(map[string]bool),
				extCLIs:    make(map[string]agentproto.ProviderBinaryState),
			},
		}
		a.settingsDeferred.remoteDevices[sid] = st
	}
	if st.extKongBins.extCLIBusy == nil {
		st.extKongBins.extCLIBusy = make(map[string]bool)
	}
	if st.extKongBins.extCLIs == nil {
		st.extKongBins.extCLIs = make(map[string]agentproto.ProviderBinaryState)
	}
	return st
}

func (a *app) localSettingsTargetLabelFor(tx locales.Messages, rawName string) string {
	name := strings.TrimSpace(displayHostLabel(rawName))
	if isGenericClientLabel(name) {
		name = strings.TrimSpace(a.localDeviceName())
	}
	if name == "" || strings.EqualFold(name, "local") {
		if !a.isDesktopPlatform() || runtime.GOOS != "darwin" {
			return tx.ServerThisDeviceHeading()
		}
		return tx.SettingsTargetThisMac()
	}
	return name
}

func (a *app) localSettingsTargetLabel(tx locales.Messages) string {
	return a.localSettingsTargetLabelFor(tx, a.localDeviceName())
}

func (a *app) settingsDeviceTargets(tx locales.Messages) []settingsDeviceTarget {
	_, _, ingressRoute, _, _ := a.activeGatewaySummary()

	// Primary path: directly render the server-authoritative MeshNodes list.
	if nodes := a.meshNodesSnapshot(); len(nodes) > 0 {
		targets := make([]settingsDeviceTarget, 0, len(nodes))
		for _, n := range nodes {
			if n.IsIngress {
				isLocal := n.IsLocalMachine && a.isDesktopPlatform()
				sub := tx.SettingsTargetOfflineBadge()
				if isLocal {
					sub = tx.ServerStopped()
				}
				switch {
				case a.server.connected:
					if !isLocal && ingressRoute != "" && ingressRoute != "local" {
						sub = kit.TransportBadgeText(tx, ingressRoute)
					} else {
						sub = tx.SettingsTargetOnlineBadge()
					}
				case a.server.connecting:
					if isLocal {
						sub = tx.ServerStarting()
					} else {
						sub = tx.SidebarConnecting()
					}
				}
				if isLocal {
					sub = tx.SettingsRemoteThisDeviceBadge() + " · " + sub
				}
				lbl := displayHostLabel(n.Label)
				if isLocal {
					lbl = a.localSettingsTargetLabelFor(tx, n.Label)
				} else if lbl == "" {
					lbl = tx.GatewayIngressTitle()
				}
				tk := ingressRoute
				if isLocal {
					tk = "local"
				}
				targets = append(targets, settingsDeviceTarget{
					ID:            localServerID,
					Label:         lbl,
					Subtitle:      sub,
					IsLocal:       isLocal,
					Connected:     a.server.connected,
					Connecting:    a.server.connecting,
					TransportKind: tk,
				})
				continue
			}

			sub := tx.SettingsTargetOfflineBadge()
			switch {
			case n.Connecting:
				sub = tx.SidebarConnecting()
			case n.Online:
				if n.ActiveRoute != "" {
					sub = kit.TransportBadgeText(tx, n.ActiveRoute)
				}
				if sub == "" {
					sub = tx.SettingsTargetOnlineBadge()
				}
			}
			targets = append(targets, settingsDeviceTarget{
				ID:            n.ID,
				Label:         displayHostLabel(n.Label),
				Subtitle:      sub,
				Connected:     n.Online,
				Connecting:    n.Connecting,
				TransportKind: n.ActiveRoute,
			})
		}
		return targets
	}

	// Disconnected / cold-start fallback before server.bootstrap delivers MeshNodes.
	targets := make([]settingsDeviceTarget, 0, 4)
	if a.isDesktopPlatform() {
		sub := tx.ServerStopped()
		switch {
		case a.server.connected:
			sub = tx.SettingsTargetOnlineBadge()
		case a.server.connecting:
			sub = tx.ServerStarting()
		}
		targets = append(targets, settingsDeviceTarget{
			ID:            localServerID,
			Label:         a.localSettingsTargetLabel(tx),
			Subtitle:      tx.SettingsRemoteThisDeviceBadge() + " · " + sub,
			IsLocal:       true,
			Connected:     a.server.connected,
			Connecting:    a.server.connecting,
			TransportKind: "local",
		})
	} else if a.hasIngressGatewayTarget() {
		sub := tx.SettingsTargetOfflineBadge()
		switch {
		case a.server.connected:
			if ingressRoute != "" && ingressRoute != "local" {
				sub = kit.TransportBadgeText(tx, ingressRoute)
			} else {
				sub = tx.SettingsTargetOnlineBadge()
			}
		case a.server.connecting:
			sub = tx.SidebarConnecting()
		}
		lbl := a.ingressGatewayDisplayLabel()
		if lbl == "" {
			lbl = tx.GatewayIngressTitle()
		}
		targets = append(targets, settingsDeviceTarget{
			ID:            localServerID,
			Label:         lbl,
			Subtitle:      sub,
			IsLocal:       false,
			Connected:     a.server.connected,
			Connecting:    a.server.connecting,
			TransportKind: ingressRoute,
		})
	}

	for _, h := range a.remoteHostsSnapshot() {
		conn, _ := a.remoteConnSnapshot(h.ID)
		sub := tx.SettingsTargetOfflineBadge()
		switch {
		case h.Disabled:
			sub = tx.RemoteStatusDisabled()
		case conn.connecting:
			sub = tx.SidebarConnecting()
		case conn.connected:
			tk := a.hostTransportKind(h, conn)
			if tk != "" {
				sub = kit.TransportBadgeText(tx, tk)
			} else {
				sub = tx.SettingsTargetOnlineBadge()
			}
		}
		targets = append(targets, settingsDeviceTarget{
			ID:            h.ID,
			Label:         displayHostLabel(h.Label),
			Subtitle:      sub,
			Connected:     conn.connected,
			Connecting:    conn.connecting,
			TransportKind: a.hostTransportKind(h, conn),
		})
	}
	return targets
}

// effectiveSettingsTarget resolves the active target device ID.
// Returns localServerID (local daemon on desktop, or active ingress server on mobile)
// or a configured remote host ID.
func (a *app) effectiveSettingsTarget() string {
	raw := strings.TrimSpace(a.settings.Scope.TargetServerID)
	if raw != "" && raw != localServerID {
		for _, h := range a.remoteHostsSnapshot() {
			if h.ID == raw {
				return raw
			}
		}
		for _, n := range a.meshNodesSnapshot() {
			if !n.IsIngress && n.ID == raw {
				return raw
			}
		}
		raw = ""
	}
	if raw == localServerID && (a.isDesktopPlatform() || a.hasIngressGatewayTarget()) {
		return localServerID
	}
	if a.isDesktopPlatform() {
		return localServerID
	}
	// On mobile, prefer the active connected ingress server (localServerID),
	// then the first connected remote peer, then the first configured peer,
	// or localServerID (unpaired setup view) when none exist.
	if a.server.connected {
		return localServerID
	}
	hosts := a.remoteHostsSnapshot()
	for _, h := range hosts {
		if conn, ok := a.remoteConnSnapshot(h.ID); ok && conn.connected {
			return h.ID
		}
	}
	if a.hasIngressGatewayTarget() {
		return localServerID
	}
	if len(hosts) > 0 {
		return hosts[0].ID
	}
	return localServerID
}

// isCurrentSettingsDevice reports whether rec is the remote device whose
// settings page is open, so the device list can label that row instead of
// presenting the same device as a separately discovered one.
func (a *app) isCurrentSettingsDevice(rec kongproto.HostRecord) bool {
	if a == nil {
		return false
	}
	target := strings.TrimSpace(a.effectiveSettingsTarget())
	if target == "" || target == localServerID {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(rec.ID), target) {
		return true
	}
	hostID := strings.TrimSpace(rec.HostID)
	if hostID != "" && strings.EqualFold(hostID, target) {
		return true
	}
	// Rows fed from mesh-node summaries may only carry the peer host ID while
	// the settings target is keyed by the host record ID, so resolve the target
	// record and compare both identities.
	for _, targetRec := range a.remoteHostsSnapshot() {
		if !strings.EqualFold(strings.TrimSpace(targetRec.ID), target) &&
			(targetRec.HostID == "" || !strings.EqualFold(strings.TrimSpace(targetRec.HostID), target)) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(targetRec.ID), strings.TrimSpace(rec.ID)) {
			return true
		}
		return targetRec.HostID != "" && hostID != "" && strings.EqualFold(strings.TrimSpace(targetRec.HostID), hostID)
	}
	return false
}

// settingsPreviewServerID returns the concrete server ID whose live state
// populates labels, model catalogs, and control values.
func (a *app) settingsPreviewServerID() string {
	return a.effectiveSettingsTarget()
}

// settingsMutationServerIDs returns the target server ID a device-scoped
// settings edit applies to.
func (a *app) settingsMutationServerIDs() []string {
	return []string{a.effectiveSettingsTarget()}
}

func (a *app) settingsTargetLabel(tx locales.Messages, targetID string) string {
	switch targetID {
	case "", localServerID:
		if a.isDesktopPlatform() {
			return a.localSettingsTargetLabel(tx)
		}
		if lbl := a.ingressGatewayDisplayLabel(); lbl != "" {
			return lbl
		}
		return tx.ServerThisDeviceHeading()
	default:
		return a.serverLabel(targetID)
	}
}

func (a *app) mirrorRemoteExternalCLIBinary(serverID string, bin agentproto.ProviderBinaryState) {
	sid := normalizeServerID(serverID)
	if sid == localServerID || bin.Driver == "" {
		return
	}
	a.ensureExtCLIMaps()
	if a.agent.binExtB.extBinariesByServer[sid] == nil {
		a.agent.binExtB.extBinariesByServer[sid] = make(map[string]agentproto.ProviderBinaryState)
	}
	a.agent.binExtB.extBinariesByServer[sid][bin.Driver] = bin
	a.agent.binExtB.extBinariesServerLoaded[sid] = true
}

func (a *app) selectSettingsTargetDevice(targetID string) {
	if targetID == "" {
		targetID = localServerID
	}
	if a.settings.Scope.TargetServerID == targetID {
		a.settings.Scope.HeaderTargetMenuOpen = false
		return
	}
	a.settings.Scope.TargetServerID = targetID
	a.settings.Scope.HeaderTargetMenuOpen = false
	a.settings.ClearTransientDialogs()
	a.shortcuts().CancelRecording()
	if targetID != localServerID && a.settings.Nav.Subpage == "creative_workshop" {
		a.settings.Nav.Subpage = ""
	}
	a.refreshActiveSettingsTargetData(false)
	a.invalidateAllWindows()
}

func (a *app) openDeviceSettingsForHost(serverID string, categoryID string) {
	if serverID != "" {
		a.settings.Scope.TargetServerID = serverID
	}
	if categoryID != "" {
		a.settings.Navigate(settingsui.CategoryIndex(categoryID))
		a.settings.Nav.ShowCategories = false
	}
	a.settings.Scope.HeaderTargetMenuOpen = false
	a.refreshActiveSettingsTargetData(true)
	a.invalidateAllWindows()
}

func (a *app) refreshActiveSettingsTargetData(force bool) {
	catID := ""
	if a.settings.Nav.Selected >= 0 && a.settings.Nav.Selected < len(settingsui.Categories) {
		catID = settingsui.Categories[a.settings.Nav.Selected].ID
	}
	sid := a.effectiveSettingsTarget()
	if sid == localServerID {
		if a.isDesktopPlatform() || a.hasControlBackendFor(localServerID) {
			switch catID {
			case "devices":
				a.subsystems.devices.DiscoverRemoteHostsAsync()
				a.refreshIngressPairedClientsAsync()
				if a.targetSupportsRemoteDesktop(localServerID) {
					a.subsystems.devices.EnsureRemoteHostStatus(force)
				}
			case "agents":
				a.refreshIntegrationsRuntimesAsync()
			case "tools":
				if a.targetSupportsKongCLI(localServerID) {
					a.refreshKongCLIStatusAsync()
				}
				a.subsystems.extUI.RefreshCatalogAsync()
			case "scheduled_tasks":
				a.scheduledTasks().RefreshForServerAsync(localServerID)
			case "sessions":
				a.refreshAgentArchivePolicyAsync()
				a.refreshAgentExperimentalStatusAsync()
			case "advanced":
				a.refreshAgentExperimentalStatusAsync()
			}
		}
		return
	}
	switch catID {
	case "devices":
		a.refreshRemoteDeviceStatusAsync(sid, force)
		a.refreshRemoteDevicePairedClientsAsync(sid, force)
		a.refreshRemoteDeviceHostStatusAsync(sid, force)
	case "agents":
		a.refreshRemoteDeviceIntegrationsAsync(sid, force)
		a.profileSync().EnsureNodeConfigLoadedAsync(sid, force)
	case "tools":
		a.refreshRemoteDeviceIntegrationsAsync(sid, force)
		if a.targetSupportsKongCLI(sid) {
			a.refreshKongCLIStatusForServerAsync(sid, force)
		}
		a.profileSync().EnsureNodeConfigLoadedAsync(sid, force)
	case "scheduled_tasks":
		a.scheduledTasks().RefreshForServerAsync(sid)
		a.scheduledTasks().EnsureModelCatalogsAsync(sid)
	}
}

// --- Lazy Remote Fetchers (zero idle polling) ---

func (a *app) refreshRemoteDeviceStatusAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.srvConn.statusLoading || (st.srvConn.statusLoaded && !force) {
		return
	}
	if !a.hasControlBackendFor(serverID) {
		return
	}
	gen := a.serverGenFor(serverID)
	st.srvConn.statusLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var status kongproto.ServerStatus
		_, err := a.callServerNode(ctx, serverID, "management.status", nil, &status)
		if err != nil {
			var pub kongproto.ServerStatus
			if _, pErr := a.callServerNode(ctx, serverID, "server.status", nil, &pub); pErr == nil {
				status = pub
				err = nil
			}
		}
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.srvConn.statusLoading = false
				return
			}
			st.srvConn.statusLoading = false
			if err != nil {
				st.lastErr = err.Error()
				st.formState.lastErrScope = serverErrScopeServer
			} else {
				a.acceptRemoteDeviceStatus(serverID, status)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) acceptRemoteDeviceStatus(serverID string, status kongproto.ServerStatus) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	st.status = status
	st.srvConn.statusLoaded = true
	if !st.formState.draftReady || (!st.formState.settingsDirty && st.formState.settingsInFlight == nil) {
		st.formState.draft = status.Settings
		st.formState.draftReady = true
	}
	if status.Network.SignedIn {
		st.formState.signingIn = false
		st.formState.pendingAuthURL = ""
	}
	a.gw.mu.Lock()
	if conn := a.gw.nodes[serverID]; conn != nil {
		conn.status = status
	}
	a.gw.mu.Unlock()
}

func (a *app) refreshRemoteDevicePairedClientsAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.srvConn.pairedLoading || (st.srvConn.pairedLoaded && !force) {
		return
	}
	if !a.hasControlBackendFor(serverID) {
		return
	}
	gen := a.serverGenFor(serverID)
	st.srvConn.pairedLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Clients []kongproto.PairedClientSummary `json:"clients"`
		}
		_, err := a.callServerNode(ctx, serverID, "management.pairing.list", nil, &out)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.srvConn.pairedLoading = false
				return
			}
			st.srvConn.pairedLoading = false
			if err == nil {
				st.srvConn.pairedClients = out.Clients
				st.srvConn.pairedLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) refreshRemoteDeviceHostStatusAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.srvConn.remoteHostLoading || (st.srvConn.remoteHostLoaded && !force) {
		return
	}
	if !a.hasControlBackendFor(serverID) {
		return
	}
	gen := a.serverGenFor(serverID)
	st.srvConn.remoteHostLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var status kongproto.RemoteHostStatus
		_, err := a.callServerNode(ctx, serverID, "remotehost.status", map[string]any{}, &status)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.srvConn.remoteHostLoading = false
				return
			}
			st.srvConn.remoteHostLoading = false
			if err != nil {
				st.srvConn.remoteHostErr = err.Error()
			} else {
				st.srvConn.remoteHostErr = ""
				st.remoteHost = status
				st.srvConn.remoteHostLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) refreshRemoteDeviceIntegrationsAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	if !a.hasControlBackendFor(serverID) {
		return
	}
	gen := a.serverGenFor(serverID)

	if !st.codexAgyBins.codexBinaryLoading && (!st.codexAgyBins.codexBinaryLoaded || force) {
		st.codexAgyBins.codexBinaryLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var bin agentproto.ProviderBinaryState
			_, err := a.callServerNode(ctx, serverID, "provider.binary.status", map[string]any{"driver": agentproto.EngineCodex}, &bin)
			a.runOnCodexBinaryMain(func() {
				if a.serverGenFor(serverID) != gen {
					st.codexAgyBins.codexBinaryLoading = false
					return
				}
				st.codexAgyBins.codexBinaryLoading = false
				if err == nil {
					st.codexAgyBins.codexBinary = bin
					st.codexAgyBins.codexBinaryLoaded = true
				}
				a.invalidateAllWindows()
			})
		}()
	}

	if !st.codexAgyBins.agyBinaryLoading && (!st.codexAgyBins.agyBinaryLoaded || force) {
		st.codexAgyBins.agyBinaryLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var bin agentproto.ProviderBinaryState
			_, err := a.callServerNode(ctx, serverID, "provider.binary.status", map[string]any{"driver": agentproto.EngineAntigravity}, &bin)
			a.runOnCodexBinaryMain(func() {
				if a.serverGenFor(serverID) != gen {
					st.codexAgyBins.agyBinaryLoading = false
					return
				}
				st.codexAgyBins.agyBinaryLoading = false
				if err == nil {
					st.codexAgyBins.agyBinary = bin
					st.codexAgyBins.agyBinaryLoaded = true
				}
				a.invalidateAllWindows()
			})
		}()
	}

	if !st.extKongBins.extCLILoading && (!st.extKongBins.extCLILoaded || force) {
		st.extKongBins.extCLILoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			var m map[string]agentproto.ProviderBinaryState
			_, err := a.callServerNode(ctx, serverID, "provider.binary.list", nil, &m)
			a.runOnCodexBinaryMain(func() {
				if a.serverGenFor(serverID) != gen {
					st.extKongBins.extCLILoading = false
					return
				}
				st.extKongBins.extCLILoading = false
				if err == nil {
					if m == nil {
						m = make(map[string]agentproto.ProviderBinaryState)
					}
					st.extKongBins.extCLIs = m
					st.extKongBins.extCLILoaded = true
					a.ensureExtCLIMaps()
					a.agent.binExtB.extBinariesByServer[serverID] = m
					a.agent.binExtB.extBinariesServerLoaded[serverID] = true
				}
				a.invalidateAllWindows()
			})
		}()
	}

	if !st.extCatalogState.profilesLoading && (!st.extCatalogState.profilesLoaded || force) {
		st.extCatalogState.profilesLoading = true
		a.agentListProfiles(serverID, func(list []agentproto.ExecutionProfile, err error) {
			st.extCatalogState.profilesLoading = false
			if err == nil {
				st.profiles = list
				st.extCatalogState.profilesLoaded = true
			}
			a.invalidateAllWindows()
		})
	}

	if !st.extCatalogState.extLoading && (!st.extCatalogState.extLoaded || force) {
		st.extCatalogState.extLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			var out kongrpc.PluginCatalogOutput
			_, err := a.callServerNode(ctx, serverID, "plugin.catalog", nil, &out)
			a.runServerMain(func() {
				if a.serverGenFor(serverID) != gen {
					st.extCatalogState.extLoading = false
					return
				}
				st.extCatalogState.extLoading = false
				if err == nil {
					st.extCatalogState.extensions = out.Extensions
					if len(out.Catalog) > 0 {
						st.extCatalogState.extCatalog = out.Catalog
					} else {
						st.extCatalogState.extCatalog = kongrpc.BuiltInExtensionCatalog()
					}
					st.extCatalogState.extLoaded = true
				}
				a.invalidateAllWindows()
			})
		}()
	}

	// Ensure Codex, Claude & Antigravity account/model statuses are fetched for this remote host.
	if cxSt, loaded := a.codexStatusForServer(serverID); force || !loaded || len(cxSt.Models) == 0 {
		a.refreshCodexStatusForServerAsync(serverID)
	}
	if _, loaded := a.claudeStatusForServer(serverID); force || (!loaded && !st.claudeForm.statusQuery.matches(gen, false)) {
		a.refreshClaudeStatusForServerAsync(serverID, force)
	}
	a.refreshAntigravityStatusForServerAsync(serverID)
}

func (a *app) resetAllSettingsForTarget(target string, now time.Time) {
	target = normalizeServerID(target)
	customThemes := a.prefs.Themes.Custom
	onboarded := a.prefs.Interface.OnboardingCompleted
	skippedVersion := a.prefs.Updates.SkippedVersion
	lastCheckedAt := a.prefs.Updates.LastCheckedAt
	lastProjectID := a.prefs.Composer.LastProjectID
	projectSelections := a.prefs.Composer.Projects
	lastReportedCrashKey := a.prefs.Developer.LastReportedCrashKey
	integrationsChanged := a.prefs.Integrations != prefs.DefaultIntegrationPreferences()

	a.prefs = prefs.Default()
	a.prefs.Network.RelaySource = prefs.RelaySourceOff
	a.prefs.Network.RelayURL = ""
	a.prefs.Themes.Custom = customThemes
	a.prefs.Interface.OnboardingCompleted = onboarded
	a.prefs.Updates.SkippedVersion = skippedVersion
	a.prefs.Updates.LastCheckedAt = lastCheckedAt
	a.prefs.Composer.LastProjectID = lastProjectID
	a.prefs.Composer.Projects = projectSelections
	a.prefs.Developer.LastReportedCrashKey = lastReportedCrashKey

	a.material = a.prefs.Interface.Material
	a.density = a.prefs.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = a.prefs.Interface.Motion
	a.sidebarWidth = a.prefs.Interface.SidebarWidth

	a.setLanguage(a.prefs.Interface.Language)
	a.shortcuts().CancelRecording()
	a.shell().UpdateAppIcon()
	a.shortcuts().SyncMenu()
	if target != localServerID {
		a.resetRemoteRuntimePolicies(target)
		a.settings.ResetConfirm.DoneTarget = target
		a.settings.ResetConfirm.DoneUntil = now.Add(2400 * time.Millisecond)
		a.invalidateAllWindows()
		return
	}
	if nc, hasNC := a.nodeConfigFor(localServerID); hasNC && len(nc.Integrations.FavoriteModels) > 0 {
		nc.Integrations.FavoriteModels = nil
		a.storeNodeConfig(localServerID, nc)
		if a.persistSettings && a.gateway() != nil {
			a.profileSync().PushNodeConfigAsync(localServerID, nc, nil, false, nil)
		}
	}
	if integrationsChanged && a.hasControlBackendFor(localServerID) {
		a.configureCodexBinaryConfig(agentproto.ProviderBinaryConfig{
			Mode:               agentproto.BinaryModeAuto,
			Channel:            agentproto.BinaryChannelStable,
			UpdatePolicy:       agentproto.BinaryUpdatePolicyCheck,
			CheckIntervalHours: agentproto.DefaultBinaryCheckIntervalHours,
		})
		a.configureAntigravityBinaryConfig(agentproto.ProviderBinaryConfig{
			Mode:               agentproto.BinaryModeAuto,
			Channel:            agentproto.BinaryChannelStable,
			UpdatePolicy:       agentproto.BinaryUpdatePolicyCheck,
			CheckIntervalHours: agentproto.DefaultBinaryCheckIntervalHours,
		})
		a.configureExternalCLISharedPolicy(agentproto.BinaryUpdatePolicyCheck, agentproto.DefaultBinaryCheckIntervalHours)
	}
	a.syncAgentExperimentalSettings()
	a.syncAgentArchivePolicySettings()
	a.cloudMesh().SyncRelaySelectionIfNeeded()
	a.settings.ResetConfirm.DoneTarget = localServerID
	a.settings.ResetConfirm.DoneUntil = now.Add(2400 * time.Millisecond)
	a.invalidateAllWindows()
}
