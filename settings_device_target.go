package main

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/kongd/p2p"
	"kong/locales"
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
	serverID string

	statusLoaded      bool
	statusLoading     bool
	status            kongd.ServerStatus
	draft             kongd.ServerSettings
	draftReady        bool
	settingsDirty    bool
	settingsInFlight *kongd.ServerSettings
	busy             bool
	signingIn        bool
	signingOut       bool
	pendingAuthURL   string
	lastErr          string
	lastErrScope     string

	pairedLoaded  bool
	pairedLoading bool
	pairedClients []kongd.PairedClientSummary

	remoteHostLoaded  bool
	remoteHostLoading bool
	remoteHost        kongd.RemoteHostStatus
	remoteHostBusy    bool
	remoteHostErr     string

	p2pProbing bool
	p2pProbe   p2p.ProbeResult

	codexBinaryLoaded  bool
	codexBinaryLoading bool
	codexBinaryBusy    bool
	codexBinary        agentsvc.CodexBinaryState

	agyBinaryLoaded  bool
	agyBinaryLoading bool
	agyBinaryBusy    bool
	agyBinary        agentsvc.CodexBinaryState

	extCLILoaded  bool
	extCLILoading bool
	extCLIBusy    map[string]bool
	extCLIs       map[string]agentsvc.CodexBinaryState

	kongCLILoaded      bool
	kongCLILoading     bool
	kongCLIReqBusy     bool
	kongCLI            agentsvc.KongCLICommandState
	kongCLIErrFallback string

	profilesLoaded  bool
	profilesLoading bool
	profiles        []agentsvc.ExecutionProfile

	extLoaded         bool
	extLoading        bool
	extBusyID         string
	extBusyAction     string
	extErrText        string
	extErrID          string
	extensions        []kongd.ExtensionStatusInfo
	extCatalog        []kongd.OfficialCatalogEntry
	extDoctorPluginID string
	extDoctorHealthy  bool
	extDoctorChecks   []kongd.PluginDoctorCheck

	claudeForm    claudeSettingsFormState
	agyForm       antigravitySettingsFormState
	historyImport historyImportState
}

// isNodeScopedSettingsPage reports whether the active settings page configures
// node-local environment/runtime state (NodeConfig / per-node services) rather
// than personal preferences synced across the entire mesh (MeshProfile).
func isNodeScopedSettingsPage(catID, subpage string) bool {
	switch catID {
	case "devices", "agents", "integrations", "scheduled_tasks", "tools", "advanced":
		return true
	case "sessions":
		return subpage == resourceProtectionSettingsPage || subpage == "import_history" || subpage == "worktrees" || subpage == "archive"
	default:
		return false
	}
}

func (a *app) remoteDeviceSettings(serverID string) *remoteDeviceSettingsState {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return nil
	}
	if a.settings.remoteDevices == nil {
		a.settings.remoteDevices = make(map[string]*remoteDeviceSettingsState)
	}
	st, ok := a.settings.remoteDevices[sid]
	if !ok || st == nil {
		st = &remoteDeviceSettingsState{
			serverID:   sid,
			extCLIBusy: make(map[string]bool),
			extCLIs:    make(map[string]agentsvc.CodexBinaryState),
		}
		a.settings.remoteDevices[sid] = st
	}
	if st.extCLIBusy == nil {
		st.extCLIBusy = make(map[string]bool)
	}
	if st.extCLIs == nil {
		st.extCLIs = make(map[string]agentsvc.CodexBinaryState)
	}
	return st
}

func (a *app) settingsConnectedServerIDs() []string {
	out := make([]string, 0, 4)
	if a.hasControlBackendFor(localServerID) {
		out = append(out, localServerID)
	}
	for _, h := range a.remoteHostsSnapshot() {
		if h.Disabled {
			continue
		}
		if conn, ok := a.remoteConnSnapshot(h.ID); ok && conn.connected {
			out = append(out, h.ID)
		}
	}
	return out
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
						sub = transportBadgeText(tx, ingressRoute)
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
					sub = transportBadgeText(tx, n.ActiveRoute)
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
				sub = transportBadgeText(tx, ingressRoute)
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
				sub = transportBadgeText(tx, tk)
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
	raw := strings.TrimSpace(a.settings.targetServerID)
	if raw != "" && raw != localServerID {
		for _, h := range a.remoteHostsSnapshot() {
			if h.ID == raw {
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

func (a *app) invalidateRemoteDeviceSettingsCache(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	if a.agent.extBinariesServerLoaded != nil {
		a.agent.extBinariesServerLoaded[sid] = false
	}
	if a.settings.remoteDevices != nil {
		if st := a.settings.remoteDevices[sid]; st != nil {
			st.statusLoaded = false
			st.pairedLoaded = false
			st.remoteHostLoaded = false
			st.codexBinaryLoaded = false
			st.agyBinaryLoaded = false
			st.extCLILoaded = false
			st.kongCLILoaded = false
			st.profilesLoaded = false
			st.extLoaded = false
		}
	}
	a.invalidateThemeCache()
}

func (a *app) mirrorRemoteExternalCLIBinary(serverID string, bin agentsvc.CodexBinaryState) {
	sid := normalizeServerID(serverID)
	if sid == localServerID || bin.Driver == "" {
		return
	}
	a.ensureExtCLIMaps()
	if a.agent.extBinariesByServer[sid] == nil {
		a.agent.extBinariesByServer[sid] = make(map[string]agentsvc.CodexBinaryState)
	}
	a.agent.extBinariesByServer[sid][bin.Driver] = bin
	a.agent.extBinariesServerLoaded[sid] = true
}

func (a *app) selectSettingsTargetDevice(targetID string) {
	if targetID == "" {
		targetID = localServerID
	}
	if a.settings.targetServerID == targetID {
		a.settings.headerTargetMenuOpen = false
		return
	}
	a.settings.targetServerID = targetID
	a.settings.headerTargetMenuOpen = false
	a.settings.profiles.closePicker()
	a.settings.schedTasks.filterProjectID = ""
	a.settings.schedTasks.closePicker()
	a.settings.schedTasks.editorOpen = false
	a.settings.schedTasks.editorSaving = false
	a.settings.schedTasks.editorSaveSeq++
	a.settings.schedTasks.deliveriesOpen = false
	a.settings.schedTasks.deliveriesLoading = false
	a.settings.schedTasks.deliveriesDeleting = false
	a.settings.schedTasks.deliveriesConfirmClear = false
	a.settings.schedTasks.deliveriesConfirmDeleteID = ""
	a.settings.schedTasks.deliveriesActionErr = ""
	a.settings.schedTasks.deliveriesReqSeq++
	a.settings.schedTasks.deleteOpen = false
	a.settings.schedTasks.rotateOpen = false
	a.settings.archiveQuery = ""
	a.settings.archiveSelected = map[string]bool{}
	a.settings.archiveDeleteOpen = false
	a.settings.archiveDeleteIDs = nil
	a.settings.archiveCache.valid = false
	a.settings.resetConfirmOpen = false
	a.settings.resetConfirmTarget = ""
	a.agent.binaryConfirmOpen = false
	a.agent.agyConfirmOpen = false
	a.agent.extConfirmOpen = false
	a.agent.extConfirmDriver = ""
	a.extUI.confirmUninstallID = ""
	a.cancelShortcutRecording()
	if targetID != localServerID && a.settings.subpage == "creative_workshop" {
		a.settings.subpage = ""
	}
	a.refreshActiveSettingsTargetData(false)
	a.invalidateAllWindows()
}

func (a *app) openDeviceSettingsForHost(serverID string, categoryID string) {
	if serverID != "" {
		a.settings.targetServerID = serverID
	}
	if categoryID != "" {
		a.settings.navigate(settingsCategoryIndex(categoryID))
		a.settings.showCategories = false
	}
	a.settings.headerTargetMenuOpen = false
	a.refreshActiveSettingsTargetData(true)
	a.invalidateAllWindows()
}

func (a *app) refreshActiveSettingsTargetData(force bool) {
	catID := ""
	if a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) {
		catID = settingsCategories[a.settings.selected].id
	}
	sid := a.effectiveSettingsTarget()
	if sid == localServerID {
		if a.isDesktopPlatform() || a.hasControlBackendFor(localServerID) {
			switch catID {
			case "devices":
				a.discoverRemoteHostsAsync()
				a.refreshIngressPairedClientsAsync()
				if a.targetSupportsRemoteDesktop(localServerID) {
					a.ensureRemoteHostStatus(force)
				}
			case "agents":
				a.refreshIntegrationsRuntimesAsync()
			case "tools":
				if a.targetSupportsKongCLI(localServerID) {
					a.refreshKongCLIStatusAsync()
				}
				a.refreshExtensionCatalogAsync()
			case "scheduled_tasks":
				a.refreshScheduledTasksForServerAsync(localServerID)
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
		a.ensureNodeConfigLoadedAsync(sid, force)
	case "tools":
		a.refreshRemoteDeviceIntegrationsAsync(sid, force)
		if a.targetSupportsKongCLI(sid) {
			a.refreshKongCLIStatusForServerAsync(sid, force)
		}
		a.ensureNodeConfigLoadedAsync(sid, force)
	case "scheduled_tasks":
		a.refreshScheduledTasksForServerAsync(sid)
		a.ensureScheduledTaskModelCatalogsAsync(sid)
	}
}

// --- Lazy Remote Fetchers (zero idle polling) ---

func (a *app) refreshRemoteDeviceStatusAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.statusLoading || (st.statusLoaded && !force) {
		return
	}
	if !a.hasControlBackendFor(serverID) {
		return
	}
	gen := a.serverGenFor(serverID)
	st.statusLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var status kongd.ServerStatus
		_, err := a.callServerNode(ctx, serverID, "management.status", nil, &status)
		if err != nil {
			var pub kongd.ServerStatus
			if _, pErr := a.callServerNode(ctx, serverID, "server.status", nil, &pub); pErr == nil {
				status = pub
				err = nil
			}
		}
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.statusLoading = false
				return
			}
			st.statusLoading = false
			if err != nil {
				st.lastErr = err.Error()
				st.lastErrScope = serverErrScopeServer
			} else {
				a.acceptRemoteDeviceStatus(serverID, status)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) acceptRemoteDeviceStatus(serverID string, status kongd.ServerStatus) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	st.status = status
	st.statusLoaded = true
	if !st.draftReady || (!st.settingsDirty && st.settingsInFlight == nil) {
		st.draft = status.Settings
		st.draftReady = true
	}
	if status.Network.SignedIn {
		st.signingIn = false
		st.pendingAuthURL = ""
	}
	a.gw.mu.Lock()
	if conn := a.gw.nodes[serverID]; conn != nil {
		conn.status = status
	}
	a.gw.mu.Unlock()
}

func (a *app) refreshRemoteDevicePairedClientsAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.pairedLoading || (st.pairedLoaded && !force) {
		return
	}
	if !a.hasControlBackendFor(serverID) {
		return
	}
	gen := a.serverGenFor(serverID)
	st.pairedLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Clients []kongd.PairedClientSummary `json:"clients"`
		}
		_, err := a.callServerNode(ctx, serverID, "management.pairing.list", nil, &out)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.pairedLoading = false
				return
			}
			st.pairedLoading = false
			if err == nil {
				st.pairedClients = out.Clients
				st.pairedLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) refreshRemoteDeviceHostStatusAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.remoteHostLoading || (st.remoteHostLoaded && !force) {
		return
	}
	if !a.hasControlBackendFor(serverID) {
		return
	}
	gen := a.serverGenFor(serverID)
	st.remoteHostLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var status kongd.RemoteHostStatus
		_, err := a.callServerNode(ctx, serverID, "remotehost.status", map[string]any{}, &status)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.remoteHostLoading = false
				return
			}
			st.remoteHostLoading = false
			if err != nil {
				st.remoteHostErr = err.Error()
			} else {
				st.remoteHostErr = ""
				st.remoteHost = status
				st.remoteHostLoaded = true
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

	if !st.codexBinaryLoading && (!st.codexBinaryLoaded || force) {
		st.codexBinaryLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var bin agentsvc.CodexBinaryState
			_, err := a.callServerNode(ctx, serverID, "codex.binary.status", nil, &bin)
			a.runOnCodexBinaryMain(func() {
				if a.serverGenFor(serverID) != gen {
					st.codexBinaryLoading = false
					return
				}
				st.codexBinaryLoading = false
				if err == nil {
					st.codexBinary = bin
					st.codexBinaryLoaded = true
				}
				a.invalidateAllWindows()
			})
		}()
	}

	if !st.agyBinaryLoading && (!st.agyBinaryLoaded || force) {
		st.agyBinaryLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var bin agentsvc.CodexBinaryState
			_, err := a.callServerNode(ctx, serverID, "antigravity.binary.status", nil, &bin)
			a.runOnCodexBinaryMain(func() {
				if a.serverGenFor(serverID) != gen {
					st.agyBinaryLoading = false
					return
				}
				st.agyBinaryLoading = false
				if err == nil {
					st.agyBinary = bin
					st.agyBinaryLoaded = true
				}
				a.invalidateAllWindows()
			})
		}()
	}

	if !st.extCLILoading && (!st.extCLILoaded || force) {
		st.extCLILoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			var m map[string]agentsvc.CodexBinaryState
			_, err := a.callServerNode(ctx, serverID, "cli.runtime.list", nil, &m)
			a.runOnCodexBinaryMain(func() {
				if a.serverGenFor(serverID) != gen {
					st.extCLILoading = false
					return
				}
				st.extCLILoading = false
				if err == nil {
					if m == nil {
						m = make(map[string]agentsvc.CodexBinaryState)
					}
					st.extCLIs = m
					st.extCLILoaded = true
					a.ensureExtCLIMaps()
					a.agent.extBinariesByServer[serverID] = m
					a.agent.extBinariesServerLoaded[serverID] = true
				}
				a.invalidateAllWindows()
			})
		}()
	}

	if !st.profilesLoading && (!st.profilesLoaded || force) {
		st.profilesLoading = true
		a.agentListProfiles(serverID, func(list []agentsvc.ExecutionProfile, err error) {
			st.profilesLoading = false
			if err == nil {
				st.profiles = list
				st.profilesLoaded = true
			}
			a.invalidateAllWindows()
		})
	}

	if !st.extLoading && (!st.extLoaded || force) {
		st.extLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			var out kongd.PluginCatalogOutput
			_, err := a.callServerNode(ctx, serverID, "plugin.catalog", nil, &out)
			a.runServerMain(func() {
				if a.serverGenFor(serverID) != gen {
					st.extLoading = false
					return
				}
				st.extLoading = false
				if err == nil {
					st.extensions = out.Extensions
					if len(out.Catalog) > 0 {
						st.extCatalog = out.Catalog
					} else {
						st.extCatalog = kongd.BuiltInExtensionCatalog()
					}
					st.extLoaded = true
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

// handleRemoteDeviceSettingsEvent keeps cached remote device settings fresh on
// live server push events without polling.
func (a *app) handleRemoteDeviceSettingsEvent(serverID string, ev kongd.SequencedEvent) bool {
	if a.settings.remoteDevices == nil {
		return false
	}
	st := a.settings.remoteDevices[serverID]
	if st == nil {
		return false
	}
	switch ev.Type {
	case "server_settings_changed", "network_changed":
		if st.statusLoaded {
			a.refreshRemoteDeviceStatusAsync(serverID, true)
		}
		return true
	case "pairing_changed", "paired_client_changed":
		var pEv struct {
			PairedClient kongd.PairedClientSummary `json:"paired_client"`
		}
		if json.Unmarshal(ev.Data, &pEv) == nil && pEv.PairedClient.ID != "" &&
			a.server.pairOpen && a.server.pairTargetServerID == serverID &&
			strings.TrimSpace(pEv.PairedClient.ICloudPeerID) == "" &&
			!strings.EqualFold(strings.TrimSpace(pEv.PairedClient.Label), "iCloud Mesh") {
			lbl := strings.TrimSpace(pEv.PairedClient.Label)
			if lbl == "" {
				lbl = pEv.PairedClient.ID
			}
			a.server.pairedConfirmClient = lbl
		}
		if st.pairedLoaded {
			a.refreshRemoteDevicePairedClientsAsync(serverID, true)
		}
		return true
	case "codex_binary_changed":
		var bin agentsvc.CodexBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			a.applyRemoteCodexBinaryState(serverID, st, bin)
			return true
		}
	case "antigravity_binary_changed":
		var bin agentsvc.CodexBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			a.applyRemoteAntigravityBinaryState(serverID, st, bin)
			return true
		}
	case "external_cli_changed":
		var bin agentsvc.CodexBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			if st.extCLIs == nil {
				st.extCLIs = make(map[string]agentsvc.CodexBinaryState)
			}
			st.extCLIs[bin.Driver] = bin
			st.extCLILoaded = true
			a.mirrorRemoteExternalCLIBinary(serverID, bin)
			return true
		}
	case "extensions_changed":
		var snap kongd.PluginCatalogOutput
		if json.Unmarshal(ev.Data, &snap) == nil {
			st.extensions = snap.Extensions
			if len(snap.Catalog) > 0 {
				st.extCatalog = snap.Catalog
			}
			st.extLoaded = true
			if st.extDoctorPluginID != "" {
				stillInstalled := false
				for _, ext := range st.extensions {
					if ext.Record.ID == st.extDoctorPluginID {
						stillInstalled = true
						break
					}
				}
				if !stillInstalled {
					st.extDoctorPluginID = ""
					st.extDoctorHealthy = false
					st.extDoctorChecks = nil
				}
			}
			return true
		}
	case "node_config_changed":
		var nc kongd.NodeConfig
		if json.Unmarshal(ev.Data, &nc) == nil {
			a.storeNodeConfig(serverID, nc)
			return true
		}
	case "mesh_profile_changed":
		var mp kongd.MeshProfile
		if json.Unmarshal(ev.Data, &mp) == nil {
			a.applyServerMeshProfileLive(mp)
			return true
		}
	}
	return false
}

// --- Disconnect-Risk Safety Guard for Remote Server Mutations ---

func (a *app) remoteActiveTransportForGuard(serverID string) string {
	conn, ok := a.remoteConnSnapshot(serverID)
	if !ok || !conn.connected {
		return ""
	}
	return a.hostTransportKind(conn.record, conn)
}

func (a *app) remoteSettingDisconnectRisk(serverID string, cur, next kongd.ServerSettings) (risky bool, transport string) {
	tk := a.remoteActiveTransportForGuard(serverID)
	switch tk {
	case "lan", "tcp", "https":
		if cur.LANEnabled && !next.LANEnabled {
			return true, tk
		}
	case "p2p":
		if cur.P2PEnabled && !next.P2PEnabled {
			return true, tk
		}
	case "tailscale":
		curTS := cur.TailscaleEnabled && cur.TailscaleMode != "off"
		nextTS := next.TailscaleEnabled && next.TailscaleMode != "off"
		if (curTS && !nextTS) || (cur.Serve && !next.Serve) {
			return true, tk
		}
	case "relay":
		if strings.TrimSpace(cur.RelayURL) != "" && strings.TrimSpace(next.RelayURL) == "" {
			return true, tk
		}
	}
	return false, ""
}

func (a *app) confirmRemoteDisconnectAction(serverID, transport string, customDetail string, apply func()) {
	tx := a.msg()
	devLabel := a.serverLabel(serverID)
	detail := customDetail
	if detail == "" {
		detail = tx.SettingsRemoteDisconnectGuardDetail(devLabel, transportBadgeText(tx, transport))
	}
	a.server.confirmTitle = tx.SettingsRemoteDisconnectGuardTitle(devLabel)
	a.server.confirmDetail = detail
	a.server.confirmLabel = tx.SettingsRemoteDisconnectGuardConfirm()
	a.server.confirmAction = apply
	a.server.confirmOpen = true
	a.invalidateAllWindows()
}

func (a *app) applyRemoteServerSettings(serverID string, next kongd.ServerSettings, confirmed bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	if !confirmed {
		if risky, tk := a.remoteSettingDisconnectRisk(serverID, st.status.Settings, next); risky {
			// Revert draft visually until confirmed; confirm callback re-applies.
			st.draft = st.status.Settings
			a.confirmRemoteDisconnectAction(serverID, tk, "", func() {
				st.draft = next
				a.applyRemoteServerSettings(serverID, next, true)
			})
			return
		}
	}
	if !a.hasControlBackendFor(serverID) {
		st.lastErr = a.msg().SidebarNotConnected()
		st.lastErrScope = serverErrScopeServer
		a.invalidateAllWindows()
		return
	}
	st.draft = next
	if next.Equal(st.status.Settings) {
		st.settingsDirty = false
		return
	}
	submitted := next
	submitted.IrohRelays = append([]kongd.CustomIrohRelay(nil), next.IrohRelays...)
	st.busy = true
	st.lastErr = ""
	st.settingsInFlight = &submitted
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var updated kongd.ServerStatus
		_, err := a.callServerNode(ctx, serverID, "management.settings.update", submitted, &updated)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.busy = false
				st.settingsInFlight = nil
				return
			}
			st.busy = false
			st.settingsInFlight = nil
			if err != nil {
				st.lastErr = err.Error()
				st.lastErrScope = serverErrScopeTailscale
				st.draft = st.status.Settings
			} else {
				a.acceptRemoteDeviceStatus(serverID, updated)
				st.settingsDirty = false
				st.draft = updated.Settings
				st.draftReady = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerLoginTailscale(serverID string) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.busy {
		return
	}
	st.busy = true
	st.signingIn = true
	st.lastErr = ""
	st.lastErrScope = serverErrScopeTailscale
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		var loginOut struct {
			URL string `json:"url"`
		}
		_, err := a.callServerNode(ctx, serverID, "management.network.login", nil, &loginOut)
		authURL := loginOut.URL
		if err == nil && authURL != "" {
			_ = a.openServerExternalURL(authURL)
		}
		var latest kongd.ServerStatus
		_, stErr := a.callServerNode(ctx, serverID, "management.status", nil, &latest)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				return
			}
			st.busy = false
			if err != nil {
				st.signingIn = false
				st.lastErr = err.Error()
				st.lastErrScope = serverErrScopeTailscale
			} else {
				if stErr == nil {
					a.acceptRemoteDeviceStatus(serverID, latest)
				}
				if authURL != "" && !st.status.Network.SignedIn {
					st.pendingAuthURL = authURL
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerLogoutTailscale(serverID string, confirmed bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.busy {
		return
	}
	if !confirmed {
		if tk := a.remoteActiveTransportForGuard(serverID); tk == "tailscale" {
			a.confirmRemoteDisconnectAction(serverID, tk, "", func() {
				a.remoteServerLogoutTailscale(serverID, true)
			})
			return
		}
	}
	st.busy = true
	st.signingOut = true
	st.lastErr = ""
	st.lastErrScope = serverErrScopeTailscale
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, serverID, "management.network.logout", nil, nil)
		var latest kongd.ServerStatus
		_, stErr := a.callServerNode(ctx, serverID, "management.status", nil, &latest)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				return
			}
			st.busy = false
			st.signingOut = false
			if err != nil {
				st.lastErr = err.Error()
				st.lastErrScope = serverErrScopeTailscale
			} else if stErr == nil {
				a.acceptRemoteDeviceStatus(serverID, latest)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerCreatePairing(serverID string) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.busy {
		return
	}
	st.busy = true
	st.lastErr = ""
	st.lastErrScope = serverErrScopeServer
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var pair kongd.PairingInfo
		_, err := a.callServerNode(ctx, serverID, "management.pairing.create", nil, &pair)
		var bitmap *ui.Bitmap
		if err == nil {
			if code, qErr := qrcode.New(pair.Code, qrcode.Medium); qErr == nil {
				bitmap = ui.NewBitmap(code.Image(448))
			} else {
				err = qErr
			}
		}
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.busy = false
				return
			}
			st.busy = false
			if err != nil {
				st.lastErr = err.Error()
				st.lastErrScope = serverErrScopeServer
				a.invalidateAllWindows()
				return
			}
			a.stopPairCountdownLocked()
			a.server.pairTargetServerID = serverID
			a.server.pairing = pair
			a.server.qr = bitmap
			a.server.pairedConfirmClient = ""
			a.server.pairOpen = true
			a.startPairCountdownLocked(pair.ExpiresAt)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerRevokePairedClient(serverID, pairedID string, confirmed bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.busy {
		return
	}
	isSelf := st.status.You != nil && strings.TrimSpace(st.status.You.PairedClientID) == strings.TrimSpace(pairedID)
	if isSelf && !confirmed {
		tx := a.msg()
		a.confirmRemoteDisconnectAction(serverID, "", tx.SettingsRemoteRevokeSelfDetail(a.serverLabel(serverID)), func() {
			a.remoteServerRevokePairedClient(serverID, pairedID, true)
		})
		return
	}
	st.busy = true
	st.lastErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out struct {
			Revoked bool                        `json:"revoked"`
			Clients []kongd.PairedClientSummary `json:"clients"`
		}
		_, err := a.callServerNode(ctx, serverID, "management.pairing.revoke", map[string]string{"id": pairedID}, &out)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.busy = false
				return
			}
			st.busy = false
			if err != nil {
				st.lastErr = err.Error()
				st.lastErrScope = serverErrScopeServer
			} else {
				st.pairedClients = out.Clients
				st.pairedLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerSetDevicePermissions(serverID, clientID string, view, control bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.busy {
		return
	}
	st.busy = true
	st.lastErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, serverID, "remotehost.device.set_permissions", map[string]any{
			"client_id":            clientID,
			"host_screen_view":     view,
			"host_desktop_control": control,
		}, nil)
		var listOut struct {
			Clients []kongd.PairedClientSummary `json:"clients"`
		}
		var listErr error
		if err == nil {
			_, listErr = a.callServerNode(ctx, serverID, "management.pairing.list", nil, &listOut)
		}
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.busy = false
				return
			}
			st.busy = false
			if err != nil {
				st.lastErr = err.Error()
				st.lastErrScope = serverErrScopeServer
			} else if listErr == nil {
				st.pairedClients = listOut.Clients
				st.pairedLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerConfigureUnlock(serverID string, cfg kongd.RemoteHostUnlockConfig) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.remoteHostBusy {
		return
	}
	st.remoteHostBusy = true
	st.remoteHostErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var status kongd.RemoteHostStatus
		_, err := a.callServerNode(ctx, serverID, "remotehost.unlock.configure", cfg, &status)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.remoteHostBusy = false
				return
			}
			st.remoteHostBusy = false
			if err != nil {
				st.remoteHostErr = err.Error()
			} else {
				st.remoteHost = status
				st.remoteHostLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerStopAllSharing(serverID string) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) {
		return
	}
	st.remoteHostBusy = true
	st.remoteHostErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, serverID, "remotehost.stop_all", map[string]any{}, nil)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.remoteHostBusy = false
				return
			}
			st.remoteHostBusy = false
			if err != nil {
				st.remoteHostErr = err.Error()
			}
			a.refreshRemoteDeviceHostStatusAsync(serverID, true)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerProbeP2P(serverID string) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.p2pProbing {
		return
	}
	st.p2pProbing = true
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res p2p.ProbeResult
		_, err := a.callServerNode(ctx, serverID, "p2p.probe", kongd.P2PProbeInput{Force: true}, &res)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.p2pProbing = false
				return
			}
			st.p2pProbing = false
			if err == nil {
				st.p2pProbe = res
			}
			a.invalidateAllWindows()
		})
	}()
}

// --- Remote Device Mutation Runner ---

func (a *app) fanOutDeviceMutation(serverIDs []string, work func(ctx context.Context, serverID string) error) {
	a.fanOutDeviceMutationTimeout(serverIDs, 20*time.Second, work)
}

func (a *app) fanOutDeviceMutationTimeout(serverIDs []string, timeout time.Duration, work func(ctx context.Context, serverID string) error) {
	if len(serverIDs) == 0 {
		return
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ids := append([]string(nil), serverIDs...)
	go func() {
		var wg sync.WaitGroup
		for _, sid := range ids {
			sid := sid
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				_ = work(ctx, sid)
			}()
		}
		wg.Wait()
	}()
}

func (a *app) applyRemoteCodexBinaryState(serverID string, st *remoteDeviceSettingsState, bin agentsvc.CodexBinaryState) {
	if st == nil || bin.Driver == "" {
		return
	}
	prev := st.codexBinary
	wasLoaded := st.codexBinaryLoaded
	st.codexBinary = bin
	st.codexBinaryLoaded = true
	if wasLoaded && ((bin.Phase == agentsvc.BinaryPhaseSucceeded && prev.Phase != agentsvc.BinaryPhaseSucceeded) ||
		(prev.RestartRequired && !bin.RestartRequired) ||
		bin.ExecutablePath != prev.ExecutablePath ||
		bin.InstalledVersion != prev.InstalledVersion) {
		a.refreshCodexStatusForServerAsync(serverID)
	}
}

func (a *app) applyRemoteAntigravityBinaryState(serverID string, st *remoteDeviceSettingsState, bin agentsvc.CodexBinaryState) {
	if st == nil || bin.Driver == "" {
		return
	}
	prev := st.agyBinary
	wasLoaded := st.agyBinaryLoaded
	st.agyBinary = bin
	st.agyBinaryLoaded = true
	if wasLoaded && ((bin.Phase == agentsvc.BinaryPhaseSucceeded && prev.Phase != agentsvc.BinaryPhaseSucceeded) ||
		bin.ExecutablePath != prev.ExecutablePath ||
		bin.InstalledVersion != prev.InstalledVersion) {
		a.refreshAntigravityStatusForServerAsync(serverID)
	}
}

func (a *app) runTargetBinaryRPC(driver, method string, payload any, timeout time.Duration) {
	runLocal := func() {
		if strings.HasPrefix(method, "cli.runtime.") {
			a.runExternalCLIBinaryRPC(driver, method, payload, timeout)
			return
		}
		switch driver {
		case agentsvc.EngineCodex:
			a.runCodexBinaryRPC(method, payload, timeout)
		case agentsvc.EngineAntigravity:
			a.runAntigravityBinaryRPC(method, payload, timeout)
		default:
			a.runExternalCLIBinaryRPC(driver, method, payload, timeout)
		}
	}
	sids := a.settingsMutationServerIDs()
	if len(sids) == 1 && sids[0] == localServerID {
		runLocal()
		return
	}
	clearBusy := func(sid string) {
		if st := a.remoteDeviceSettings(sid); st != nil {
			switch driver {
			case agentsvc.EngineCodex:
				st.codexBinaryBusy = false
			case agentsvc.EngineAntigravity:
				st.agyBinaryBusy = false
			default:
				if st.extCLIBusy != nil {
					st.extCLIBusy[driver] = false
				}
			}
		}
	}
	gens := make(map[string]uint64, len(sids))
	// Mark busy on targeted remote devices
	for _, sid := range sids {
		if sid == localServerID {
			continue
		}
		gens[sid] = a.serverGenFor(sid)
		if st := a.remoteDeviceSettings(sid); st != nil {
			switch driver {
			case agentsvc.EngineCodex:
				st.codexBinaryBusy = true
			case agentsvc.EngineAntigravity:
				st.agyBinaryBusy = true
			default:
				if st.extCLIBusy == nil {
					st.extCLIBusy = make(map[string]bool)
				}
				st.extCLIBusy[driver] = true
			}
		}
	}
	a.invalidateAllWindows()

	a.fanOutDeviceMutationTimeout(sids, timeout, func(ctx context.Context, sid string) error {
		if sid == localServerID {
			a.runOnCodexBinaryMain(runLocal)
			return nil
		}
		gen := gens[sid]
		if !a.hasControlBackendFor(sid) {
			a.runOnCodexBinaryMain(func() {
				clearBusy(sid)
				a.invalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		var out agentsvc.CodexBinaryState
		_, err := a.callServerNode(ctx, sid, method, payload, &out)
		var refreshed agentsvc.CodexBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			switch driver {
			case agentsvc.EngineCodex:
				if _, rErr := a.callServerNode(refCtx, sid, "codex.binary.status", nil, &refreshed); rErr == nil && refreshed.Driver != "" {
					refreshedOK = true
				}
			case agentsvc.EngineAntigravity:
				if _, rErr := a.callServerNode(refCtx, sid, "antigravity.binary.status", nil, &refreshed); rErr == nil && refreshed.Driver != "" {
					refreshedOK = true
				}
			default:
				var m map[string]agentsvc.CodexBinaryState
				if _, rErr := a.callServerNode(refCtx, sid, "cli.runtime.list", nil, &m); rErr == nil {
					if cur, ok := m[driver]; ok && cur.Driver != "" {
						refreshed = cur
						refreshedOK = true
					}
				}
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			clearBusy(sid)
			if a.serverGenFor(sid) != gen {
				a.invalidateAllWindows()
				return
			}
			if st := a.remoteDeviceSettings(sid); st != nil {
				switch driver {
				case agentsvc.EngineCodex:
					if err == nil {
						if shouldApplyBinaryRPCState(st.codexBinary, out) {
							a.applyRemoteCodexBinaryState(sid, st, out)
						}
					} else {
						next := st.codexBinary
						if refreshedOK && shouldApplyBinaryRPCState(next, refreshed) {
							next = refreshed
						}
						if next.Driver == "" {
							next.Driver = agentsvc.EngineCodex
						}
						if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
							next.ErrorKind = "rpc_failed"
							next.ErrorDetail = err.Error()
						}
						a.applyRemoteCodexBinaryState(sid, st, next)
					}
				case agentsvc.EngineAntigravity:
					if err == nil {
						if shouldApplyBinaryRPCState(st.agyBinary, out) {
							a.applyRemoteAntigravityBinaryState(sid, st, out)
						}
					} else {
						next := st.agyBinary
						if refreshedOK && shouldApplyBinaryRPCState(next, refreshed) {
							next = refreshed
						}
						if next.Driver == "" {
							next.Driver = agentsvc.EngineAntigravity
						}
						if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
							next.ErrorKind = "rpc_failed"
							next.ErrorDetail = err.Error()
						}
						a.applyRemoteAntigravityBinaryState(sid, st, next)
					}
				default:
					if st.extCLIs == nil {
						st.extCLIs = make(map[string]agentsvc.CodexBinaryState)
					}
					cur := st.extCLIs[driver]
					if err == nil {
						if shouldApplyBinaryRPCState(cur, out) {
							st.extCLIs[driver] = out
							st.extCLILoaded = true
							a.mirrorRemoteExternalCLIBinary(sid, out)
						}
					} else {
						next := cur
						if refreshedOK && shouldApplyBinaryRPCState(next, refreshed) {
							next = refreshed
						}
						if next.Driver == "" {
							next.Driver = driver
						}
						if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
							next.ErrorKind = "rpc_failed"
							next.ErrorDetail = err.Error()
						}
						st.extCLIs[driver] = next
						st.extCLILoaded = true
						a.mirrorRemoteExternalCLIBinary(sid, next)
					}
				}
			}
			a.invalidateAllWindows()
		})
		return err
	})
}

func (a *app) configureRuntimeUpdatePolicyForTargets(policy string, intervalHours float64) {
	autoUpdate := policy == agentsvc.BinaryUpdatePolicyAuto
	sids := a.settingsMutationServerIDs()
	if slices.Contains(sids, localServerID) {
		a.prefs.Integrations.RuntimeUpdatePolicy = policy
		a.prefs.Integrations.RuntimeCheckIntervalHours = intervalHours
		a.prefs.Integrations.AutoUpdateEngines = autoUpdate
		a.cliRuntimeUpdatePreferencesChanged()
	}
	remoteIDs := make([]string, 0, len(sids))
	for _, sid := range sids {
		if sid != localServerID {
			remoteIDs = append(remoteIDs, sid)
		}
	}
	if len(remoteIDs) == 0 {
		return
	}
	a.configureRemoteRuntimePolicies(remoteIDs, policy, intervalHours, false)
}

func (a *app) resetRemoteRuntimePolicies(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	a.configureRemoteRuntimePolicies([]string{sid}, agentsvc.BinaryUpdatePolicyCheck, agentsvc.DefaultBinaryCheckIntervalHours, true)
}

func (a *app) configureRemoteRuntimePolicies(remoteIDs []string, policy string, intervalHours float64, resetBinaryMode bool) {
	autoUpdate := policy == agentsvc.BinaryUpdatePolicyAuto
	type binCfgSnapshot struct {
		codex agentsvc.CodexBinaryConfig
		agy   agentsvc.CodexBinaryConfig
	}
	snaps := make(map[string]binCfgSnapshot, len(remoteIDs))
	for _, sid := range remoteIDs {
		codexCfg := agentsvc.CodexBinaryConfig{
			Mode:               agentsvc.BinaryModeAuto,
			Channel:            agentsvc.BinaryChannelStable,
			AutoUpdateEngines:  autoUpdate,
			UpdatePolicy:       policy,
			CheckIntervalHours: intervalHours,
		}
		agyCfg := codexCfg
		if !resetBinaryMode {
			if st := a.remoteDeviceSettings(sid); st != nil {
				if st.codexBinary.Config.Mode != "" {
					codexCfg.Mode = st.codexBinary.Config.Mode
					codexCfg.CustomBinaryPath = st.codexBinary.Config.CustomBinaryPath
					if st.codexBinary.Config.Channel != "" {
						codexCfg.Channel = st.codexBinary.Config.Channel
					}
				}
				if st.agyBinary.Config.Mode != "" {
					agyCfg.Mode = st.agyBinary.Config.Mode
					agyCfg.CustomBinaryPath = st.agyBinary.Config.CustomBinaryPath
					if st.agyBinary.Config.Channel != "" {
						agyCfg.Channel = st.agyBinary.Config.Channel
					}
				}
			}
		}
		snaps[sid] = binCfgSnapshot{codex: codexCfg, agy: agyCfg}
	}

	a.fanOutDeviceMutationTimeout(remoteIDs, 20*time.Second, func(ctx context.Context, sid string) error {
		if !a.hasControlBackendFor(sid) {
			return fmt.Errorf("offline")
		}
		snap := snaps[sid]
		var cOut agentsvc.CodexBinaryState
		if _, err := a.callServerNode(ctx, sid, "codex.binary.configure", snap.codex, &cOut); err != nil {
			return err
		}
		var aOut agentsvc.CodexBinaryState
		_, _ = a.callServerNode(ctx, sid, "antigravity.binary.configure", snap.agy, &aOut)
		var extMap map[string]agentsvc.CodexBinaryState
		_, _ = a.callServerNode(ctx, sid, "cli.runtime.configure", map[string]any{
			"driver":               "*",
			"update_policy":        policy,
			"check_interval_hours": intervalHours,
		}, &extMap)
		a.runServerMain(func() {
			if r := a.remoteDeviceSettings(sid); r != nil {
				if cOut.Driver != "" {
					r.codexBinary = cOut
					r.codexBinaryLoaded = true
				}
				if aOut.Driver != "" {
					r.agyBinary = aOut
					r.agyBinaryLoaded = true
				}
				if len(extMap) > 0 {
					r.extCLIs = extMap
					r.extCLILoaded = true
					for _, b := range extMap {
						a.mirrorRemoteExternalCLIBinary(sid, b)
					}
				}
				if nc, ok := a.nodeConfigFor(sid); ok {
					nc.Integrations.RuntimeUpdatePolicy = policy
					nc.Integrations.RuntimeCheckIntervalHours = intervalHours
					nc.Integrations.AutoUpdateEngines = autoUpdate
					a.pushNodeConfigToGatewayAsync(sid, nc, nil, false, nil)
				}
			}
			a.invalidateAllWindows()
		})
		return nil
	})
}

type nodeCallClient interface {
	Call(ctx context.Context, method string, params, out any) (uint64, error)
}

type appNodeCaller struct {
	a   *app
	sid string
}

func (c appNodeCaller) Call(ctx context.Context, method string, params, out any) (uint64, error) {
	return c.a.callServerNode(ctx, c.sid, method, params, out)
}

func (a *app) runTargetExtensionRPC(pluginID, action string, timeout time.Duration, fn func(ctx context.Context, cli nodeCallClient) (func(), error)) {
	sids := a.settingsMutationServerIDs()
	if len(sids) == 1 && sids[0] == localServerID {
		a.runExtensionRPC(pluginID, action, timeout, fn)
		return
	}
	activeIDs := make([]string, 0, len(sids))
	for _, sid := range sids {
		if sid == localServerID {
			activeIDs = append(activeIDs, sid)
			continue
		}
		if st := a.remoteDeviceSettings(sid); st != nil {
			if st.extBusyID != "" {
				continue
			}
			st.extBusyID = pluginID
			st.extBusyAction = action
			st.extErrID = ""
			st.extErrText = ""
			activeIDs = append(activeIDs, sid)
		}
	}
	if len(activeIDs) == 0 {
		return
	}
	a.invalidateAllWindows()

	a.fanOutDeviceMutationTimeout(activeIDs, timeout, func(ctx context.Context, sid string) error {
		if sid == localServerID {
			if !a.hasControlBackendFor(localServerID) {
				return fmt.Errorf("offline")
			}
			caller := appNodeCaller{a: a, sid: localServerID}
			applyUI, err := fn(ctx, caller)
			var snap kongd.PluginCatalogOutput
			_, _ = caller.Call(ctx, "plugin.catalog", nil, &snap)
			a.runServerMain(func() {
				if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
					a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil && action != "doctor" {
					a.invalidateAgentSkillsForServer(localServerID)
				}
				if err == nil && applyUI != nil {
					applyUI()
				}
				a.invalidateAllWindows()
			})
			return err
		}
		if !a.hasControlBackendFor(sid) {
			a.runServerMain(func() {
				if st := a.remoteDeviceSettings(sid); st != nil {
					st.extBusyID = ""
					st.extBusyAction = ""
					st.extErrID = pluginID
					st.extErrText = a.msg().TrayServerDisconnected()
				}
				a.invalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		caller := appNodeCaller{a: a, sid: sid}
		applyUI, err := fn(ctx, caller)
		var snap kongd.PluginCatalogOutput
		_, _ = caller.Call(ctx, "plugin.catalog", nil, &snap)
		a.runServerMain(func() {
			if st := a.remoteDeviceSettings(sid); st != nil {
				st.extBusyID = ""
				st.extBusyAction = ""
				if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
					var prevVersions map[string][2]string
					if st.extLoaded {
						prevVersions = make(map[string][2]string, len(st.extensions))
						for _, ext := range st.extensions {
							if ext.Record.Enabled {
								prevVersions[ext.Record.ID] = [2]string{ext.Record.CurrentVersion, ext.RuntimeVersion}
							}
						}
					}
					st.extensions = snap.Extensions
					if len(snap.Catalog) > 0 {
						st.extCatalog = snap.Catalog
					}
					st.extLoaded = true
					for _, ext := range st.extensions {
						if !ext.Record.Enabled {
							continue
						}
						if prev, ok := prevVersions[ext.Record.ID]; ok &&
							(prev[0] != ext.Record.CurrentVersion || prev[1] != ext.RuntimeVersion) {
							a.reloadExtensionPreviews(sid, ext.Record.ID)
						}
					}
					if st.extDoctorPluginID != "" {
						stillInstalled := false
						for _, ext := range st.extensions {
							if ext.Record.ID == st.extDoctorPluginID {
								stillInstalled = true
								break
							}
						}
						if !stillInstalled {
							st.extDoctorPluginID = ""
							st.extDoctorHealthy = false
							st.extDoctorChecks = nil
						}
					}
				}
				if err == nil && action != "doctor" {
					a.invalidateAgentSkillsForServer(sid)
				}
				if err == nil && applyUI != nil {
					applyUI()
				}
				if err != nil {
					st.extErrID = pluginID
					st.extErrText = err.Error()
				}
			}
			a.invalidateAllWindows()
		})
		return err
	})
}

// --- Target Switcher UI Components ---

func settingsTargetDotColor(p uiPalette, target settingsDeviceTarget) ui.Color {
	switch {
	case target.Connected:
		return p.Success
	case target.Connecting:
		return p.Warning
	default:
		return p.Muted.Alpha(.48)
	}
}

func (a *app) renderSettingsTargetHeaderPill(c *ui.Context, p uiPalette, tx locales.Messages) {
	t := c.Theme()
	_, _, cardColor, _, selectedColor, _, _, popupColor := settingsSurfacesFor(t)
	targets := a.settingsDeviceTargets(tx)
	if len(targets) == 0 {
		return
	}
	activeID := a.effectiveSettingsTarget()
	active := targets[0]
	for _, tgt := range targets {
		if tgt.ID == activeID {
			active = tgt
			break
		}
	}

	pillBg := cardColor
	pillBorder := t.Text.Alpha(.10)
	pillH := float32(26)
	pillRadius := float32(7)
	pillMaxTextW := float32(150)
	if a.useTouchUI(c) {
		pillH = 32
		pillRadius = 16
		pillMaxTextW = 104
	}
	pill := ui.ButtonBase(c.Key("settings-header-target-pill")).
		Height(pillH).Padding(0, 8, 0, 9).Radius(pillRadius).Gap(6).Shrink(0).
		AlignItems(ui.Center).Background(pillBg).Border(1, pillBorder).
		Label(tx.SettingsTargetDeviceLabel() + ": " + active.Label)
	if len(targets) > 1 {
		if pill.Pressed() {
			pill.Background(p.Pressed)
		} else if touchHover(c, pill) {
			pill.Background(p.Hover)
		}
		pill.OnClick(func() {
			a.touchHapticSelection(c)
			a.settings.headerTargetMenuOpen = !a.settings.headerTargetMenuOpen
			a.invalidateAllWindows()
		})
	}
	pill.Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(settingsTargetDotColor(p, active)).Shrink(0)
		ui.Text(c, active.Label).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().MaxWidth(pillMaxTextW).Ellipsis("…")
		if len(targets) > 1 {
			chevronUpDown.standardView(c, p.Muted).Shrink(0)
		}
	})

	if a.settings.headerTargetMenuOpen && len(targets) > 1 {
		pop := ui.Popover(c, pill, &a.settings.headerTargetMenuOpen, func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, tgt := range targets {
					item := tgt
					isSel := item.ID == activeID
					row := ui.ButtonBase(c.Key("settings-hdr-target-opt-"+item.ID)).
						FillWidth().MinHeight(a.touchControlSize(c, 34)).Padding(6, 8).Radius(7).Gap(8).
						AlignItems(ui.Center).Justify(ui.Start).Label(item.Label).AccessSelected(isSel)
					if isSel {
						row.Background(selectedColor)
					} else if row.Pressed() {
						row.Background(p.Pressed)
					} else if touchHover(c, row) {
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Box(c).Size(7, 7).Radius(3.5).Background(settingsTargetDotColor(p, item)).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							lbl := ui.Text(c, item.Label).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…")
							if isSel {
								lbl.FontWeight(600)
							}
							if item.Subtitle != "" {
								ui.Text(c, item.Subtitle).FontSize(10.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
							}
						})
						if isSel {
							copiedIcon.standardView(c, p.Accent).Shrink(0)
						}
					})
					row.OnClick(func() {
						a.touchHapticSelection(c)
						a.settings.headerTargetMenuOpen = false
						a.selectSettingsTargetDevice(item.ID)
					})
				}
			})
		})
		pop.Label(tx.SettingsTargetDeviceLabel()).Width(240).Padding(6).Radius(10).
			Background(popupColor).Border(1, t.Text.Alpha(.12)).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
			AttachTo(pill, ui.AnchorBottomEnd, ui.AnchorTopEnd).AttachEdgeMargin(6)
	}
}

func (a *app) renderSettingsTargetBanner(c *ui.Context, p uiPalette, card ui.Color, tx locales.Messages) {
	catID := ""
	if a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) {
		catID = settingsCategories[a.settings.selected].id
	}
	nodeScoped := isNodeScopedSettingsPage(catID, a.settings.subpage)
	if !nodeScoped {
		return
	}
	target := a.effectiveSettingsTarget()
	if target != localServerID {
		conn, ok := a.remoteConnSnapshot(target)
		if !ok || !conn.connected {
			devName := a.serverLabel(target)
			ui.Row(c.Key("settings-remote-offline-banner")).FillWidth().Padding(10, 14).Margin(0, 0, 14, 0).
				Radius(10).Background(p.Warning.Alpha(.08)).Border(1, p.Warning.Alpha(.28)).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(7, 7).Radius(3.5).Background(p.Warning).Shrink(0)
				ui.Text(c, tx.SettingsTargetOfflineBanner(devName)).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0)
				settingsButton(c, "settings-remote-banner-retry", p, tx.RemoteRetry()).
					OnClick(func() { a.retryRemoteHostAsync(target) })
			})
		}
	}
}

// --- Remote Device View for Devices & Network ---

// renderRemoteNodeSharedDesktopSubpage renders remote host screen-sharing permissions
// and unlock controls for a non-ingress peer node.
func (a *app) renderRemoteNodeSharedDesktopSubpage(c *ui.Context, p uiPalette, card ui.Color, serverID string) {
	tx := a.tx(c)
	rhText := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil) }

	st := a.remoteDeviceSettings(serverID)
	conn, _ := a.remoteConnSnapshot(serverID)
	if conn.connected {
		a.refreshRemoteDeviceHostStatusAsync(serverID, false)
	}
	disabled := !conn.connected || st.busy
	devLabel := a.serverLabel(serverID)

	settingsHeading(c, p, tx.SettingsRemoteSharingHeading(devLabel), true)
	settingsCard(c, card, func() {
		permRow := func(perm string, state kongd.RemoteHostPermissionState) {
			title := rhText("ScreenRecording")
			if perm == string(kongd.RemoteHostPermissionAccessibility) {
				title = rhText("Accessibility")
			}
			detail := rhText("NotGranted")
			switch state {
			case kongd.RemoteHostPermissionGranted:
				detail = rhText("Granted")
			case kongd.RemoteHostPermissionDenied:
				detail = rhText("Denied")
			case kongd.RemoteHostPermissionUnsupported:
				detail = rhText("Unsupported")
			}
			settingsRow(c, p, title, detail, func() {
				if state != kongd.RemoteHostPermissionGranted {
					ui.Text(c, tx.SettingsTargetLocalMacOnly(devLabel)).FontSize(11.5).TextColor(p.Muted)
				}
			})
		}
		permRow(string(kongd.RemoteHostPermissionScreenRecording), st.remoteHost.ScreenRecording)
		settingsRule(c, p)
		permRow(string(kongd.RemoteHostPermissionAccessibility), st.remoteHost.Accessibility)
		settingsRule(c, p)
		shareDetail := rhText("NotSharing")
		if st.remoteHost.ActiveSessions > 0 {
			shareDetail = rhText("Sharing")
		}
		settingsRow(c, p, rhText("Sharing"), shareDetail, func() {
			settingsDangerButton(c, "remote-rh-stop-all-"+serverID, p, rhText("StopSharing")).
				Disabled(disabled || st.remoteHostBusy || st.remoteHost.ActiveSessions == 0).
				OnClick(func() { a.remoteServerStopAllSharing(serverID) })
		})
		settingsRule(c, p)
		keepAwake := st.remoteHost.KeepAwake
		settingsRow(c, p, rhText("KeepAwake"), rhText("KeepAwakeDetail"), func() {
			settingsSwitchKeyed(c.Key("remote-rh-keep-awake-"+serverID), &keepAwake).
				Label(rhText("KeepAwake")).
				Disabled(disabled || st.remoteHostBusy).
				OnChange(func() {
					v := keepAwake
					a.remoteServerConfigureUnlock(serverID, kongd.RemoteHostUnlockConfig{KeepAwake: &v})
				})
		})
		settingsRule(c, p)
		autoUnlock := st.remoteHost.AutoUnlockEnabled
		autoUnlockDetail := rhText("AutoUnlockDetail")
		if st.remoteHost.AutoUnlockPasswordSet {
			if st.remoteHost.AutoUnlockEnabled {
				autoUnlockDetail = rhText("AutoUnlockReady")
			}
		} else {
			autoUnlockDetail = tx.SettingsTargetLocalMacOnly(devLabel)
		}
		settingsRow(c, p, rhText("AutoUnlock"), autoUnlockDetail, func() {
			settingsSwitchKeyed(c.Key("remote-rh-auto-unlock-"+serverID), &autoUnlock).
				Label(rhText("AutoUnlock")).
				Disabled(disabled || st.remoteHostBusy || !st.remoteHost.AutoUnlockPasswordSet).
				OnChange(func() {
					v := autoUnlock
					a.remoteServerConfigureUnlock(serverID, kongd.RemoteHostUnlockConfig{AutoUnlockEnabled: &v})
				})
		})
		settingsRule(c, p)
		autoLock := st.remoteHost.AutoLockOnDisconnect
		settingsRow(c, p, rhText("AutoLockOnDisconnect"), rhText("AutoLockOnDisconnectDetail"), func() {
			settingsSwitchKeyed(c.Key("remote-rh-auto-lock-"+serverID), &autoLock).
				Label(rhText("AutoLockOnDisconnect")).
				Disabled(disabled || st.remoteHostBusy).
				OnChange(func() {
					v := autoLock
					a.remoteServerConfigureUnlock(serverID, kongd.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v})
				})
		})
		if st.remoteHostErr != "" {
			settingsRule(c, p)
			serverErrorRow(c, "remote-rh-err-"+serverID, p, tx, st.remoteHostErr, func() {
				st.remoteHostErr = ""
				a.invalidateAllWindows()
			})
		}
	})
	settingsFootnote(c, p, tx.SettingsTargetLocalMacOnlyHint())
}
