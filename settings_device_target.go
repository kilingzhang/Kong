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
	settingsDirty     bool
	settingsQueued    bool
	settingsInFlight  *kongd.ServerSettings
	busy              bool
	signingIn         bool
	signingOut        bool
	pendingAuthURL    string
	browserOpenFailed bool
	tagsInput         string
	tagsInputErr      string
	lastErr           string
	lastErrScope      string
	copiedUntil       time.Time
	advancedOpen      bool
	legacyRelayOpen   bool
	customRelayInput  string
	customRelayFor    string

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

	archiveLoaded  bool
	archiveLoading bool
	archivePolicy  agentsvc.ArchivePolicyConfig

	experimentalLoaded  bool
	experimentalLoading bool
	experimental        agentsvc.ExperimentalState

	prefsLoaded       bool
	prefsLoading      bool
	prefsRevision     uint64
	prefsPushSeq      uint64
	prefsPushInFlight int
	prefs             Preferences
	mirrors           settingsUIMirrors

	claudeForm    claudeSettingsFormState
	agyForm       antigravitySettingsFormState
	historyImport historyImportState
}

func isDeviceScopedSettingsCategory(id string) bool {
	switch id {
	case "devices", "integrations", "archive":
		return true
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
	if a.isDesktopPlatform() && (a.server.connected || a.agent.localSvc != nil) {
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

func (a *app) settingsDeviceTargets(tx locales.Messages) []settingsDeviceTarget {
	targets := make([]settingsDeviceTarget, 0, 6)
	if a.isDesktopPlatform() {
		sub := tx.ServerStopped()
		switch {
		case a.server.connected:
			sub = tx.SettingsTargetOnlineBadge()
		case a.server.connecting:
			sub = tx.ServerStarting()
		}
		localLabel := tx.SettingsTargetThisMac()
		if runtime.GOOS != "darwin" {
			localLabel = tx.ServerThisDeviceHeading()
		}
		targets = append(targets, settingsDeviceTarget{
			ID:            localServerID,
			Label:         localLabel,
			Subtitle:      sub,
			IsLocal:       true,
			Connected:     a.server.connected,
			Connecting:    a.server.connecting,
			TransportKind: "local",
		})
	} else {
		// On mobile, include "This Device" so the user can configure this
		// phone/tablet's own appearance, workspace, terminal, and notifications
		// independently from connected Macs.
		targets = append(targets, settingsDeviceTarget{
			ID:            localServerID,
			Label:         tx.ServerThisDeviceHeading(),
			Subtitle:      tx.SettingsTargetOnlineBadge(),
			IsLocal:       true,
			Connected:     true,
			TransportKind: "local",
		})
	}

	hosts := a.remoteHostsSnapshot()
	for _, h := range hosts {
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
// Returns localServerID or a configured remote host ID.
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
	if raw == localServerID && a.isDesktopPlatform() {
		return localServerID
	}
	if a.isDesktopPlatform() {
		return localServerID
	}
	// Mobile has no local kongd daemon: target the first connected remote device,
	// or the first configured remote device if any, or localServerID when none exist.
	hosts := a.remoteHostsSnapshot()
	for _, h := range hosts {
		if conn, ok := a.remoteConnSnapshot(h.ID); ok && conn.connected {
			return h.ID
		}
	}
	if len(hosts) > 0 {
		return hosts[0].ID
	}
	return localServerID
}

// isCurrentSettingsDevice reports whether rec is the remote device whose
// settings page is open, so the device list can label that row instead of
// presenting the same device as a separately discovered one.
func (a *app) isCurrentSettingsDevice(rec kongd.HostRecord) bool {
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
		if !a.isDesktopPlatform() || runtime.GOOS != "darwin" {
			return tx.ServerThisDeviceHeading()
		}
		return tx.SettingsTargetThisMac()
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
			st.profilesLoaded = false
			st.extLoaded = false
			st.archiveLoaded = false
			st.experimentalLoaded = false
			st.prefsLoaded = false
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
		a.settings.targetMenuOpen = false
		a.settings.headerTargetMenuOpen = false
		return
	}
	a.settings.targetServerID = targetID
	a.settings.targetMenuOpen = false
	a.settings.headerTargetMenuOpen = false
	a.settings.profiles.closePicker()
	a.settings.schedTasks.filterProjectID = ""
	a.settings.schedTasks.closePicker()
	a.settings.schedTasks.editorOpen = false
	a.settings.schedTasks.editorSaving = false
	a.settings.schedTasks.editorSaveSeq++
	a.settings.schedTasks.deliveriesOpen = false
	a.settings.schedTasks.deliveriesLoading = false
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
	if a.themeEditorOpen() && normalizeServerID(a.themes.targetServerID) != normalizeServerID(targetID) {
		a.closeThemeEditor()
	}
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
	a.settings.targetMenuOpen = false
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
		if a.isDesktopPlatform() {
			switch catID {
			case "devices":
				a.discoverRemoteHostsAsync()
				a.ensureRemoteHostStatus(force)
			case "integrations":
				a.refreshIntegrationsRuntimesAsync()
				a.refreshExtensionCatalogAsync()
			case "scheduled_tasks":
				a.refreshScheduledTasksForServerAsync(localServerID)
			case "archive":
				a.refreshAgentArchivePolicyAsync()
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
	case "general":
		a.refreshRemoteDevicePrefsAsync(sid, force)
		a.refreshRemoteDeviceStatusAsync(sid, force)
	case "integrations":
		a.refreshRemoteDeviceIntegrationsAsync(sid, force)
		a.refreshRemoteDevicePrefsAsync(sid, force)
	case "scheduled_tasks":
		a.refreshScheduledTasksForServerAsync(sid)
		a.refreshRemoteDevicePrefsAsync(sid, force)
		a.ensureScheduledTaskModelCatalogsAsync(sid)
	case "archive":
		a.refreshRemoteDeviceArchivePolicyAsync(sid, force)
	case "advanced":
		a.refreshRemoteDeviceExperimentalAsync(sid, force)
		a.refreshRemoteDevicePrefsAsync(sid, force)
	default:
		a.refreshRemoteDevicePrefsAsync(sid, force)
	}
}

// --- Lazy Remote Fetchers (zero idle polling) ---

func (a *app) refreshRemoteDeviceStatusAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.statusLoading || (st.statusLoaded && !force) {
		return
	}
	client := a.serverClientFor(serverID)
	if client == nil {
		return
	}
	gen := a.serverGenFor(serverID)
	st.statusLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		status, err := client.GetStatus(ctx)
		if err != nil {
			// Older kongd servers fall back to read-only server.status
			if pub, pErr := client.ServerStatus(ctx); pErr == nil {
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
	if !st.draftReady || (!st.settingsDirty && !st.settingsQueued && st.settingsInFlight == nil) {
		st.draft = status.Settings
		st.draftReady = true
	}
	if status.Network.SignedIn {
		st.signingIn = false
		st.pendingAuthURL = ""
		st.browserOpenFailed = false
	}
	a.hub.mu.Lock()
	if conn := a.hub.conns[serverID]; conn != nil {
		conn.status = status
	}
	a.hub.mu.Unlock()
}

func (a *app) refreshRemoteDevicePairedClientsAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.pairedLoading || (st.pairedLoaded && !force) {
		return
	}
	client := a.serverClientFor(serverID)
	if client == nil {
		return
	}
	gen := a.serverGenFor(serverID)
	st.pairedLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		list, err := client.ListPairedClients(ctx)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.pairedLoading = false
				return
			}
			st.pairedLoading = false
			if err == nil {
				st.pairedClients = list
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
	client := a.serverClientFor(serverID)
	if client == nil {
		return
	}
	gen := a.serverGenFor(serverID)
	st.remoteHostLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var status kongd.RemoteHostStatus
		_, err := client.Call(ctx, "remotehost.status", map[string]any{}, &status)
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
	client := a.serverClientFor(serverID)
	if client == nil {
		return
	}
	gen := a.serverGenFor(serverID)

	if !st.codexBinaryLoading && (!st.codexBinaryLoaded || force) {
		st.codexBinaryLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var bin agentsvc.CodexBinaryState
			_, err := client.Call(ctx, "codex.binary.status", nil, &bin)
			a.runServerMain(func() {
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
			_, err := client.Call(ctx, "antigravity.binary.status", nil, &bin)
			a.runServerMain(func() {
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
			_, err := client.Call(ctx, "cli.runtime.list", nil, &m)
			a.runServerMain(func() {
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
			_, err := client.Call(ctx, "plugin.catalog", nil, &out)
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

func (a *app) refreshRemoteDeviceArchivePolicyAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.archiveLoading || (st.archiveLoaded && !force) {
		return
	}
	client := a.serverClientFor(serverID)
	if client == nil {
		return
	}
	gen := a.serverGenFor(serverID)
	st.archiveLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var cfg agentsvc.ArchivePolicyConfig
		_, err := client.Call(ctx, "agent.archive_policy.status", nil, &cfg)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.archiveLoading = false
				return
			}
			st.archiveLoading = false
			if err == nil {
				normCfg := agentsvc.NormalizeArchivePolicyConfig(cfg)
				st.archivePolicy = normCfg
				st.archiveLoaded = true
				st.prefs.Archive.AutoArchiveSettledAfter = normCfg.SettledAfter
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) refreshRemoteDeviceExperimentalAsync(serverID string, force bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || st.experimentalLoading || (st.experimentalLoaded && !force) {
		return
	}
	client := a.serverClientFor(serverID)
	if client == nil {
		return
	}
	gen := a.serverGenFor(serverID)
	st.experimentalLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var exp agentsvc.ExperimentalState
		_, err := client.Call(ctx, "agent.experimental.status", nil, &exp)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.experimentalLoading = false
				return
			}
			st.experimentalLoading = false
			if err == nil {
				st.experimental = exp
				st.experimentalLoaded = true
				st.prefs.Developer.PromptSuggestions = exp.Config.PromptSuggestions
			}
			a.invalidateAllWindows()
		})
	}()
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
			st.codexBinary = bin
			st.codexBinaryLoaded = true
			return true
		}
	case "antigravity_binary_changed":
		var bin agentsvc.CodexBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			st.agyBinary = bin
			st.agyBinaryLoaded = true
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
	case "agent_archive_policy_changed":
		var cfg agentsvc.ArchivePolicyConfig
		if json.Unmarshal(ev.Data, &cfg) == nil {
			normCfg := agentsvc.NormalizeArchivePolicyConfig(cfg)
			st.archivePolicy = normCfg
			st.archiveLoaded = true
			st.prefs.Archive.AutoArchiveSettledAfter = normCfg.SettledAfter
			return true
		}
	case "agent_experimental_changed":
		var exp agentsvc.ExperimentalState
		if json.Unmarshal(ev.Data, &exp) == nil {
			st.experimental = exp
			st.experimentalLoaded = true
			st.prefs.Developer.PromptSuggestions = exp.Config.PromptSuggestions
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
	case "device_preferences_changed":
		var doc kongd.DevicePreferencesDocument
		if json.Unmarshal(ev.Data, &doc) == nil && len(doc.Preferences) > 0 {
			if st.prefsPushInFlight > 0 || (doc.Revision > 0 && doc.Revision < st.prefsRevision) {
				return false
			}
			p := defaultPreferences()
			if json.Unmarshal(doc.Preferences, &p) == nil {
				normalizeAllPreferences(&p)
				st.prefs = p
				st.prefsLoaded = true
				st.prefsRevision = doc.Revision
				syncSettingsMirrorsFromPrefs(&st.mirrors, &st.prefs)
				a.invalidateThemeCache()
				return true
			}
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
	client := a.serverClientFor(serverID)
	if client == nil {
		st.lastErr = a.msg().SidebarNotConnected()
		st.lastErrScope = serverErrScopeServer
		a.invalidateAllWindows()
		return
	}
	st.draft = next
	if next.Equal(st.status.Settings) {
		st.settingsDirty = false
		st.settingsQueued = false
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
		updated, err := client.UpdateSettings(ctx, submitted)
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
	client := a.serverClientFor(serverID)
	if st == nil || client == nil || st.busy {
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
		authURL, err := client.Login(ctx)
		var browserErr error
		if err == nil && authURL != "" {
			browserErr = a.openServerExternalURL(authURL)
		}
		latest, stErr := client.GetStatus(ctx)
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
					st.browserOpenFailed = browserErr != nil
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerLogoutTailscale(serverID string, confirmed bool) {
	st := a.remoteDeviceSettings(serverID)
	client := a.serverClientFor(serverID)
	if st == nil || client == nil || st.busy {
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
		err := client.Logout(ctx)
		latest, stErr := client.GetStatus(ctx)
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
	client := a.serverClientFor(serverID)
	if st == nil || client == nil || st.busy {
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
		pair, err := client.CreatePairing(ctx)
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
	client := a.serverClientFor(serverID)
	if st == nil || client == nil || st.busy {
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
		remaining, err := client.RevokePairedClient(ctx, pairedID)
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
				st.pairedClients = remaining
				st.pairedLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerSetDevicePermissions(serverID, clientID string, view, control bool) {
	st := a.remoteDeviceSettings(serverID)
	client := a.serverClientFor(serverID)
	if st == nil || client == nil || st.busy {
		return
	}
	st.busy = true
	st.lastErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := client.Call(ctx, "remotehost.device.set_permissions", map[string]any{
			"client_id":            clientID,
			"host_screen_view":     view,
			"host_desktop_control": control,
		}, nil)
		var remaining []kongd.PairedClientSummary
		var listErr error
		if err == nil {
			remaining, listErr = client.ListPairedClients(ctx)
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
				st.pairedClients = remaining
				st.pairedLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerConfigureUnlock(serverID string, cfg kongd.RemoteHostUnlockConfig) {
	st := a.remoteDeviceSettings(serverID)
	client := a.serverClientFor(serverID)
	if st == nil || client == nil || st.remoteHostBusy {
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
		_, err := client.Call(ctx, "remotehost.unlock.configure", cfg, &status)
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
	client := a.serverClientFor(serverID)
	if st == nil || client == nil {
		return
	}
	st.remoteHostBusy = true
	st.remoteHostErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := client.Call(ctx, "remotehost.stop_all", map[string]any{}, nil)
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
	client := a.serverClientFor(serverID)
	if st == nil || client == nil || st.p2pProbing {
		return
	}
	st.p2pProbing = true
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res p2p.ProbeResult
		_, err := client.Call(ctx, "p2p.probe", kongd.P2PProbeInput{Force: true}, &res)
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

func (a *app) configureArchivePolicyForTargets(after string) {
	a.configureArchivePolicyForTarget(a.effectiveSettingsTarget(), after)
}

func (a *app) configureArchivePolicyForTarget(target, after string) {
	norm := agentsvc.NormalizeAutoArchiveSettledAfter(after)
	cfg := agentsvc.NormalizeArchivePolicyConfig(agentsvc.ArchivePolicyConfig{SettledAfter: norm})
	sid := normalizeServerID(target)
	if sid == localServerID {
		a.prefs.Archive.AutoArchiveSettledAfter = norm
		a.preferencesChanged()
		a.syncAgentArchivePolicySettings()
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		return
	}
	gen := a.serverGenFor(sid)
	var prevPolicy agentsvc.ArchivePolicyConfig
	var hadPrev bool
	if st := a.remoteDeviceSettings(sid); st != nil {
		prevPolicy = st.archivePolicy
		hadPrev = st.archiveLoaded
		st.archivePolicy = cfg
		st.archiveLoaded = true
		st.prefs.Archive.AutoArchiveSettledAfter = cfg.SettledAfter
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out agentsvc.ArchivePolicyConfig
		_, err := client.Call(ctx, "agent.archive_policy.configure", cfg, &out)
		a.runServerMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if st := a.remoteDeviceSettings(sid); st != nil {
				if err == nil {
					normOut := agentsvc.NormalizeArchivePolicyConfig(out)
					st.archivePolicy = normOut
					st.archiveLoaded = true
					st.prefs.Archive.AutoArchiveSettledAfter = normOut.SettledAfter
				} else if hadPrev {
					st.archivePolicy = prevPolicy
					st.prefs.Archive.AutoArchiveSettledAfter = prevPolicy.SettledAfter
					a.setSettingsErrorForServer(sid, err.Error())
				} else {
					st.archiveLoaded = false
					a.setSettingsErrorForServer(sid, err.Error())
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) configureExperimentalPromptSuggestionsForTargets(enabled bool) {
	a.configureExperimentalPromptSuggestionsForTarget(a.effectiveSettingsTarget(), enabled)
}

func (a *app) configureExperimentalPromptSuggestionsForTarget(target string, enabled bool) {
	sid := normalizeServerID(target)
	if sid == localServerID {
		a.prefs.Developer.PromptSuggestions = enabled
		a.preferencesChanged()
		a.syncAgentExperimentalSettings()
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		return
	}
	gen := a.serverGenFor(sid)
	cfg := agentsvc.ExperimentalConfig{PromptSuggestions: enabled}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out agentsvc.ExperimentalState
		_, err := client.Call(ctx, "agent.experimental.configure", cfg, &out)
		a.runServerMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.setSettingsErrorForServer(sid, err.Error())
				a.invalidateAllWindows()
				return
			}
			if st := a.remoteDeviceSettings(sid); st != nil {
				st.experimental = out
				st.experimentalLoaded = true
				st.prefs.Developer.PromptSuggestions = out.Config.PromptSuggestions
			}
			a.invalidateAllWindows()
		})
	}()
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
	// Mark busy on targeted remote devices
	for _, sid := range sids {
		if sid == localServerID {
			continue
		}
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
			a.runServerMain(runLocal)
			return nil
		}
		client := a.serverClientFor(sid)
		if client == nil {
			a.runServerMain(func() {
				clearBusy(sid)
				a.invalidateAllWindows()
			})
			return fmt.Errorf("offline")
		}
		var out agentsvc.CodexBinaryState
		_, err := client.Call(ctx, method, payload, &out)
		a.runServerMain(func() {
			clearBusy(sid)
			if st := a.remoteDeviceSettings(sid); st != nil {
				switch driver {
				case agentsvc.EngineCodex:
					if err == nil && out.Driver != "" {
						st.codexBinary = out
						st.codexBinaryLoaded = true
					}
				case agentsvc.EngineAntigravity:
					if err == nil && out.Driver != "" {
						st.agyBinary = out
						st.agyBinaryLoaded = true
					}
				default:
					if err == nil && out.Driver != "" {
						if st.extCLIs == nil {
							st.extCLIs = make(map[string]agentsvc.CodexBinaryState)
						}
						st.extCLIs[driver] = out
						st.extCLILoaded = true
						a.mirrorRemoteExternalCLIBinary(sid, out)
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
		client := a.serverClientFor(sid)
		if client == nil {
			return fmt.Errorf("offline")
		}
		snap := snaps[sid]
		var cOut agentsvc.CodexBinaryState
		if _, err := client.Call(ctx, "codex.binary.configure", snap.codex, &cOut); err != nil {
			return err
		}
		var aOut agentsvc.CodexBinaryState
		_, _ = client.Call(ctx, "antigravity.binary.configure", snap.agy, &aOut)
		var extMap map[string]agentsvc.CodexBinaryState
		_, _ = client.Call(ctx, "cli.runtime.configure", map[string]any{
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
				r.prefs.Integrations.RuntimeUpdatePolicy = policy
				r.prefs.Integrations.RuntimeCheckIntervalHours = intervalHours
				r.prefs.Integrations.AutoUpdateEngines = autoUpdate
				if r.prefsLoaded {
					a.pushRemoteDevicePrefsAsync(sid, r.prefs, false)
				}
			}
			a.invalidateAllWindows()
		})
		return nil
	})
}

func (a *app) runTargetExtensionRPC(pluginID, action string, timeout time.Duration, fn func(ctx context.Context, cli *kongd.Client) (func(), error)) {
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
			cli := a.serverClientFor(localServerID)
			if cli == nil {
				return fmt.Errorf("offline")
			}
			applyUI, err := fn(ctx, cli)
			var snap kongd.PluginCatalogOutput
			_, _ = cli.Call(ctx, "plugin.catalog", nil, &snap)
			a.runServerMain(func() {
				if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
					a.applyExtensionsSnapshot(snap.Extensions, snap.Catalog)
				}
				if err == nil && applyUI != nil {
					applyUI()
				}
				a.invalidateAllWindows()
			})
			return err
		}
		cli := a.serverClientFor(sid)
		if cli == nil {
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
		applyUI, err := fn(ctx, cli)
		var snap kongd.PluginCatalogOutput
		_, _ = cli.Call(ctx, "plugin.catalog", nil, &snap)
		a.runServerMain(func() {
			if st := a.remoteDeviceSettings(sid); st != nil {
				st.extBusyID = ""
				st.extBusyAction = ""
				if len(snap.Catalog) > 0 || len(snap.Extensions) > 0 {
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

func (a *app) renderSettingsSidebarDeviceSwitcher(c *ui.Context, p uiPalette, tx locales.Messages, keySuffix string, interactive bool) {
	t := c.Theme()
	_, _, cardColor, _, selectedColor, _, segmentColor, popupColor := settingsSurfacesFor(t)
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

	fill := segmentColor
	if t.Dark {
		fill = cardColor.Mix(ui.Hex("#ffffff"), .04)
	}
	ctrlH := a.touchControlSize(c, 32)
	trigger := ui.ButtonBase(c.Key("settings-target-device-trigger"+keySuffix)).
		FillWidth().Height(ctrlH).Padding(0, 6, 0, 8).Radius(8).Gap(6).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Label(tx.SettingsTargetDeviceLabel() + ": " + active.Label).
		Background(fill).Border(1, t.Text.Alpha(.10))
	if interactive {
		if trigger.Pressed() {
			trigger.Background(fill.Mix(t.Text, .07))
		} else if touchHover(c, trigger) {
			trigger.Background(fill.Mix(t.Text, .035))
		}
		applyTouchPressScale(c, trigger, 0.98, a.agentMotionDisabled(c))
	}
	trigger.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
			dotCol := settingsTargetDotColor(p, active)
			ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dotCol).Shrink(0)
			ui.Text(c, active.Label).FontSize(12).FontWeight(600).
				TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		if len(targets) > 1 {
			ui.Box(c).Size(15, 15).Radius(4).Shrink(0).Center().Background(t.Text.Alpha(.06)).Children(func() {
				chevronUpDown.standardView(c, p.Muted)
			})
		}
	})
	if interactive && len(targets) > 1 {
		trigger.OnClick(func() {
			a.touchHapticSelection(c)
			a.settings.targetMenuOpen = !a.settings.targetMenuOpen
			a.invalidateAllWindows()
		})
	}

	if interactive && a.settings.targetMenuOpen && len(targets) > 1 {
		pop := ui.Popover(c, trigger, &a.settings.targetMenuOpen, func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, tgt := range targets {
					item := tgt
					isSel := item.ID == activeID
					row := ui.ButtonBase(c.Key("settings-target-opt-"+item.ID)).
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
						a.selectSettingsTargetDevice(item.ID)
					})
				}
			})
		})
		pop.Label(tx.SettingsTargetDeviceLabel()).Width(236).Padding(6).Radius(10).
			Background(popupColor).Border(1, t.Text.Alpha(.12)).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
			AttachTo(trigger, ui.AnchorTopStart, ui.AnchorBottomStart).AttachEdgeMargin(4)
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
	pill := ui.ButtonBase(c.Key("settings-header-target-pill")).
		Height(26).Padding(0, 8, 0, 9).Radius(7).Gap(6).Shrink(0).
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
		ui.Text(c, active.Label).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().MaxWidth(150).Ellipsis("…")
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
			AttachTo(pill, ui.AnchorTopEnd, ui.AnchorBottomEnd).AttachEdgeMargin(4)
	}
}

func (a *app) renderSettingsTargetBanner(c *ui.Context, p uiPalette, card ui.Color, tx locales.Messages) {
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

func (a *app) remoteDeviceDevicesSettings(c *ui.Context, p uiPalette, card ui.Color, serverID string) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	text := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "server"+key, nil) }
	rhText := func(key string) string { return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil) }

	st := a.remoteDeviceSettings(serverID)
	conn, _ := a.remoteConnSnapshot(serverID)
	if conn.connected {
		a.refreshRemoteDeviceStatusAsync(serverID, false)
		a.refreshRemoteDevicePairedClientsAsync(serverID, false)
		a.refreshRemoteDeviceHostStatusAsync(serverID, false)
	}
	disabled := !conn.connected || st.busy
	devLabel := a.serverLabel(serverID)
	n := st.status.Network

	settingsHeadingRow(c, p, devLabel, func() {
		ui.Box(c).Grow(1)
		if a.isDesktopPlatform() {
			backLabel := tx.SettingsRemoteBackToLocal()
			if runtime.GOOS != "darwin" {
				backLabel = tx.SettingsRemoteBackToLocalDevice()
			}
			settingsButton(c, "remote-dev-back-local", p, backLabel).
				OnClick(func() { a.selectSettingsTargetDevice(localServerID) })
		}
	}, true)

	settingsCard(c, card, func() {
		ui.Row(c).Padding(12, 0).Gap(12).AlignItems(ui.Center).Children(func() {
			settingsCategoryIcon(c, settingsCategories[0], 34)
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, devLabel+" · Kong Server").FontSize(13.5).FontWeight(600).TextColor(p.Text)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					dotColor := p.Muted.Alpha(.6)
					subtitle := tx.RemoteStatusOffline()
					switch {
					case conn.connecting:
						dotColor = p.Warning
						subtitle = tx.SidebarConnecting()
					case conn.connected && !st.status.StartedAt.IsZero():
						dotColor = p.Success
						subtitle = fmt.Sprintf("%s %s", text("RunningFor"), serverUptime(st.status.StartedAt))
					case conn.connected:
						dotColor = p.Success
						subtitle = tx.SettingsTargetOnlineBadge()
					}
					if st.status.Version != "" {
						subtitle += " · v" + st.status.Version
					}
					renderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), conn.connecting, a.agentMotionDisabled(c))
					ui.Text(c, subtitle).FontSize(11.5).TextColor(p.Muted)
				})
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				settingsPrimaryButton(c, "remote-server-pair", p, tx.ServerPairNewDevice()).
					Disabled(disabled).
					OnClick(func() { a.remoteServerCreatePairing(serverID) })
			})
		})
		if st.lastErr != "" && st.lastErrScope == serverErrScopeServer {
			settingsRule(c, p)
			serverErrorRow(c, "remote-server-err", p, tx, st.lastErr, func() {
				st.lastErr = ""
				a.invalidateAllWindows()
			})
		}

		// Local Network (LAN)
		settingsRule(c, p)
		lanVal := st.draft.LANEnabled
		lanDetail := tx.ServerLANDirectDetail()
		if len(n.LANAddresses) > 0 {
			lanDetail = tx.ServerLANListening(strings.Join(n.LANAddresses, ", "))
		}
		settingsRow(c, p, tx.ServerLANDirect(), lanDetail, func() {
			settingsSwitchKeyed(c.Key("remote-lan-enabled-"+serverID), &lanVal).
				Label(tx.ServerLANDirect()).
				Disabled(disabled).
				OnChange(func() {
					next := st.draft
					next.LANEnabled = lanVal
					a.applyRemoteServerSettings(serverID, next, false)
				})
		})

		// Cross-network hybrid P2P (Iroh)
		settingsRule(c, p)
		p2pVal := st.draft.P2PEnabled
		p2pDetail := tx.ServerP2PDetail()
		if p2pVal && conn.connected {
			switch {
			case n.IrohRelayError != "" && !n.IrohRelayConnected:
				p2pDetail = tx.ServerP2PErrorFmt(n.IrohRelayError)
			case n.IrohRelayURL != "":
				p2pDetail = tx.ServerP2PRelayFmt(a.formatIrohRelayDisplay(n.IrohRelayURL))
			case n.IrohEndpointID != "":
				p2pDetail = tx.ServerP2PReady()
			default:
				p2pDetail = tx.ServerP2PStarting()
			}
		}
		settingsRow(c, p, tx.ServerP2PDirect(), p2pDetail, func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if p2pVal && conn.connected {
					probeLbl := tx.ServerP2PRefresh()
					if st.p2pProbing {
						probeLbl = tx.ServerP2PRefreshing()
					}
					settingsButton(c, "remote-p2p-probe-"+serverID, p, probeLbl).
						Disabled(disabled || st.p2pProbing).
						OnClick(func() { a.remoteServerProbeP2P(serverID) })
				}
				settingsSwitchKeyed(c.Key("remote-p2p-enabled-"+serverID), &p2pVal).
					Label(tx.ServerP2PDirect()).
					Disabled(disabled).
					OnChange(func() {
						next := st.draft
						next.P2PEnabled = p2pVal
						a.applyRemoteServerSettings(serverID, next, false)
					})
			})
		})

		// Private Discovery toggle
		settingsRule(c, p)
		privDisc := st.draft.IrohDisablePublicDiscovery
		settingsRow(c, p, tx.ServerIrohPrivateDiscoveryLabel(), tx.ServerIrohPrivateDiscoveryDetail(), func() {
			settingsSwitchKeyed(c.Key("remote-iroh-private-"+serverID), &privDisc).
				Label(tx.ServerIrohPrivateDiscoveryLabel()).
				Disabled(disabled).
				OnChange(func() {
					next := st.draft
					next.IrohDisablePublicDiscovery = privDisc
					a.applyRemoteServerSettings(serverID, next, false)
				})
		})
	})
	settingsFootnote(c, p, tx.SettingsRemoteServerLifecycleHint(devLabel))

	// Tailscale section on the remote device
	settingsHeading(c, p, "Tailscale")
	settingsCard(c, card, func() {
		modeIdx := 1
		if !st.draft.TailscaleEnabled || st.draft.TailscaleMode == "off" {
			modeIdx = 2
		} else if st.draft.TailscaleMode == "auto" {
			modeIdx = 0
		}
		settingsRow(c, p, tx.ServerTailscaleModeLabel(), tx.ServerTailscaleModeDetail(), func() {
			a.keyedSegmented(c, "remote-ts-mode-"+serverID, &modeIdx, tx.ServerTailscaleModeAuto(), tx.ServerTailscaleModeBuiltIn(), tx.ServerTailscaleModeOff()).
				Label(tx.ServerTailscaleModeLabel()).
				MinWidth(228).Shrink(0).
				Disabled(disabled).
				OnChange(func() {
					next := st.draft
					switch modeIdx {
					case 0:
						next.TailscaleEnabled = true
						next.TailscaleMode = "auto"
					case 1:
						next.TailscaleEnabled = true
						next.TailscaleMode = "tsnet"
					default:
						next.TailscaleEnabled = false
						next.TailscaleMode = "off"
					}
					a.applyRemoteServerSettings(serverID, next, false)
				})
		})

		if modeIdx != 2 {
			settingsRule(c, p)
			statusTitle := tx.ServerTailscaleSignInTitle()
			statusDetail := tx.ServerTailscaleSignInSubtitle()
			if n.SignedIn {
				statusTitle = tx.ServerSignedIn()
				id := strings.TrimSpace(n.LoginName)
				if id == "" {
					id = strings.TrimSpace(n.DNSName)
				}
				if id != "" {
					statusDetail = tx.ServerSignedInAs() + " " + id
				} else {
					statusDetail = ""
				}
			}
			serverIdentityRow(c, p, statusTitle, statusDetail, trackColor, func() {
				switch {
				case modeIdx == 0 && n.ActiveTailscaleMode == "tailscaled":
					if len(n.TailscaleAddresses) > 0 {
						ui.Text(c, n.TailscaleAddresses[0]).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…").MaxWidth(220)
					}
				case n.SignedIn:
					settingsButton(c, "remote-ts-signout-"+serverID, p, text("SignOut")).
						Disabled(disabled || st.signingOut).
						OnClick(func() { a.remoteServerLogoutTailscale(serverID, false) })
				default:
					settingsPrimaryButton(c, "remote-ts-signin-"+serverID, p, tx.ServerTailscaleSignInAction()).
						Disabled(disabled || st.signingIn).
						OnClick(func() { a.remoteServerLoginTailscale(serverID) })
				}
			})

			settingsRule(c, p)
			serveVal := n.SignedIn && st.draft.Serve
			settingsRow(c, p, text("Serve"), text("ServeDetail"), func() {
				settingsSwitchKeyed(c.Key("remote-ts-serve-"+serverID), &serveVal).
					Label(text("Serve")).
					Disabled(disabled || !n.SignedIn).
					OnChange(func() {
						next := st.draft
						next.Serve = serveVal
						a.applyRemoteServerSettings(serverID, next, false)
					})
			})

			if modeIdx == 1 {
				settingsRule(c, p)
				settingsRow(c, p, text("Hostname"), text("HostnameDetail"), func() {
					field := settingsTextField(c, "remote-ts-hostname-"+serverID, &st.draft.Hostname, text("Hostname"), "", 220).
						Disabled(disabled).
						OnChange(func() { st.settingsDirty = true }).
						OnSubmit(func() { a.applyRemoteServerSettings(serverID, st.draft, false) })
					if field.FocusLeft() && st.settingsDirty {
						a.applyRemoteServerSettings(serverID, st.draft, false)
					}
				})
			}

			settingsRule(c, p)
			tagged := len(n.Tags) > 0 || (!n.SignedIn && strings.TrimSpace(st.draft.AdvertiseTags) != "")
			restrictVal := !tagged && (st.draft.RestrictAccount || !st.draft.AllowTailnetMembers)
			settingsRow(c, p, text("RestrictAccount"), tx.ServerRestrictAccountDetail(), func() {
				settingsSwitchKeyed(c.Key("remote-ts-restrict-"+serverID), &restrictVal).
					Label(text("RestrictAccount")).
					Disabled(disabled || tagged).
					OnChange(func() {
						next := st.draft
						next.RestrictAccount = restrictVal
						next.AllowTailnetMembers = !restrictVal
						a.applyRemoteServerSettings(serverID, next, false)
					})
			})
		}

		if st.lastErr != "" && st.lastErrScope == serverErrScopeTailscale {
			settingsRule(c, p)
			serverErrorRow(c, "remote-ts-err-"+serverID, p, tx, st.lastErr, func() {
				st.lastErr = ""
				a.invalidateAllWindows()
			})
		}
	})

	// Remote Desktop Host settings on that remote Mac
	settingsHeading(c, p, tx.SettingsRemoteSharingHeading(devLabel))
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

	// Paired Devices on this remote Mac
	if len(st.pairedClients) > 0 {
		settingsHeading(c, p, text("PairedDevices"))
		settingsCard(c, card, func() {
			selfPairedID := ""
			if st.status.You != nil {
				selfPairedID = strings.TrimSpace(st.status.You.PairedClientID)
			}
			for i, dev := range st.pairedClients {
				device := dev
				if i > 0 {
					settingsRule(c, p)
				}
				lbl := device.Label
				if strings.EqualFold(strings.TrimSpace(lbl), "iCloud Mesh") {
					lbl = tx.RemoteHostICloudDevices()
				}
				if strings.TrimSpace(lbl) == "" {
					lbl = device.ID
				}
				if selfPairedID != "" && device.ID == selfPairedID {
					lbl = lbl + " · " + tx.SettingsRemoteThisDeviceBadge()
				}
				sub := ""
				if !device.CreatedAt.IsZero() {
					sub = device.CreatedAt.Local().Format("2006-01-02 15:04")
				}
				settingsRow(c, p, lbl, sub, func() {
					ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
						viewVal := device.HostScreenView
						ctrlVal := device.HostDesktopControl
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, rhText("AllowView")).FontSize(11.5).TextColor(p.Muted)
							settingsSwitchKeyed(c.Key("remote-paired-view-"+serverID+"-"+device.ID), &viewVal).
								Disabled(disabled).
								OnChange(func() {
									nextCtrl := ctrlVal && viewVal
									a.remoteServerSetDevicePermissions(serverID, device.ID, viewVal, nextCtrl)
								})
						})
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, rhText("AllowControl")).FontSize(11.5).TextColor(p.Muted)
							settingsSwitchKeyed(c.Key("remote-paired-ctrl-"+serverID+"-"+device.ID), &ctrlVal).
								Disabled(disabled).
								OnChange(func() {
									nextView := viewVal || ctrlVal
									a.remoteServerSetDevicePermissions(serverID, device.ID, nextView, ctrlVal)
								})
						})
						settingsDangerButton(c, "remote-revoke-paired-"+serverID+"-"+device.ID, p, text("Revoke")).
							Disabled(disabled).
							OnClick(func() {
								a.remoteServerRevokePairedClient(serverID, device.ID, false)
							})
					})
				})
			}
		})
	}

	if !a.isDesktopPlatform() {
		a.withLocalSettingsPrefs(func() {
			a.discoveredHostsSection(c, p, card)
			a.remoteHostsSettings(c, p, card)
			settingsCardGap(c)
			a.mobileAdvancedNetworkSection(c, p, card)
		})
	}
	ui.Box(c).Height(8)
}
