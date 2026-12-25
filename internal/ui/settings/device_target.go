package settings

import (
	"context"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type RemoteDeviceSettingsState struct {
	ServerID        string
	SrvConn         RemoteDevServerConnState
	Status          kongproto.ServerStatus
	FormState       RemoteDevFormState
	LastErr         string
	RemoteHost      kongproto.RemoteHostStatus
	RemoteHostBusy  bool
	ProfilesLoaded  bool
	ProfilesLoading bool
	CodexAgyBins    RemoteDevCodexAgyBinsState
	ExtKongBins     RemoteDevExtKongBinsState
	Profiles        []agentproto.ExecutionProfile
	ClaudeForm      agentchat.ClaudeSettingsFormState
	AgyForm         agentchat.AntigravitySettingsFormState
}

type RemoteDevFormState struct {
	Draft            kongproto.ServerSettings
	DraftReady       bool
	SettingsDirty    bool
	SettingsInFlight *kongproto.ServerSettings
	Busy             bool
	SigningIn        bool
	SigningOut       bool
	PendingAuthURL   string
	LastErrScope     string
}

type RemoteDevServerConnState struct {
	StatusLoaded      bool
	StatusLoading     bool
	RemoteHostLoaded  bool
	RemoteHostLoading bool
	RemoteHostErr     string
}

type RemoteDevCodexAgyBinsState struct {
	CodexBinaryLoaded  bool
	CodexBinaryLoading bool
	CodexBinaryBusy    bool
	CodexBinary        agentproto.ProviderBinaryState
	AgyBinaryLoaded    bool
	AgyBinaryLoading   bool
	AgyBinaryBusy      bool
	AgyBinary          agentproto.ProviderBinaryState
}

type RemoteDevExtKongBinsState struct {
	ExtCLILoaded       bool
	ExtCLILoading      bool
	ExtCLIBusy         map[string]bool
	ExtCLIs            map[string]agentproto.ProviderBinaryState
	KongCLILoaded      bool
	KongCLILoading     bool
	KongCLIReqBusy     bool
	KongCLI            agentproto.KongCLICommandState
	KongCLIErrFallback string
}

func (s *Controller) RemoteDeviceSettings(serverID string) *RemoteDeviceSettingsState {
	sid := kit.NormalizeServerID(serverID)
	if sid == kit.LocalServerID {
		return nil
	}
	if s.RemoteDevices == nil {
		s.RemoteDevices = make(map[string]*RemoteDeviceSettingsState)
	}
	st, ok := s.RemoteDevices[sid]
	if !ok || st == nil {
		st = &RemoteDeviceSettingsState{
			ServerID: sid,
			ExtKongBins: RemoteDevExtKongBinsState{
				ExtCLIBusy: make(map[string]bool),
				ExtCLIs:    make(map[string]agentproto.ProviderBinaryState),
			},
		}
		s.RemoteDevices[sid] = st
	}
	if st.ExtKongBins.ExtCLIBusy == nil {
		st.ExtKongBins.ExtCLIBusy = make(map[string]bool)
	}
	if st.ExtKongBins.ExtCLIs == nil {
		st.ExtKongBins.ExtCLIs = make(map[string]agentproto.ProviderBinaryState)
	}
	return st
}

func (s *Controller) StoreRemoteProfiles(serverID string, list []agentproto.ExecutionProfile) {
	if r := s.RemoteDeviceSettings(kit.NormalizeServerID(serverID)); r != nil {
		r.Profiles = list
		r.ProfilesLoaded = true
	}
}

func (s *Controller) LocalSettingsTargetLabelFor(tx locales.Messages, rawName string) string {
	name := strings.TrimSpace(kit.DisplayHostLabel(rawName))
	gw := s.host.GWMgr()
	if gw != nil && (name == "" || strings.EqualFold(name, "local") || gateway.IsGenericClientLabel(name)) {
		if !s.host.PlatformDesktop() {
			if lbl := strings.TrimSpace(kit.DisplayHostLabel(gw.IngressGatewayDisplayLabel())); lbl != "" && !gateway.IsGenericClientLabel(lbl) {
				name = lbl
			} else if _, ingressLabel, _, _, _ := gw.ActiveGatewaySummary(); strings.TrimSpace(ingressLabel) != "" && !gateway.IsGenericClientLabel(ingressLabel) {
				name = strings.TrimSpace(kit.DisplayHostLabel(ingressLabel))
			}
		} else {
			name = strings.TrimSpace(kit.DisplayHostLabel(gw.LocalDeviceName()))
		}
	}
	if name == "" || strings.EqualFold(name, "local") || gateway.IsGenericClientLabel(name) {
		if !s.host.PlatformDesktop() {
			return tx.GatewayIngressTitle()
		}
		if runtime.GOOS != "darwin" {
			return tx.ServerThisDeviceHeading()
		}
		return tx.SettingsTargetThisMac()
	}
	return name
}

func (s *Controller) LocalSettingsTargetLabel(tx locales.Messages) string {
	rawName := ""
	if gw := s.host.GWMgr(); gw != nil {
		if !s.host.PlatformDesktop() {
			rawName = gw.IngressGatewayDisplayLabel()
		} else {
			rawName = gw.LocalDeviceName()
		}
	}
	return s.LocalSettingsTargetLabelFor(tx, rawName)
}

func (s *Controller) MirrorRemoteExternalCLIBinary(serverID string, bin agentproto.ProviderBinaryState) {
	sid := kit.NormalizeServerID(serverID)
	if sid == kit.LocalServerID || bin.Driver == "" {
		return
	}
	gw := s.host.GWMgr()
	rt := s.host.ProviderRuntime()
	if gw != nil {
		gw.EnsureExtCLIMaps()
	}
	if rt.ExtBin == nil {
		return
	}
	if rt.ExtBin.ExtBinariesByServer[sid] == nil {
		rt.ExtBin.ExtBinariesByServer[sid] = make(map[string]agentproto.ProviderBinaryState)
	}
	rt.ExtBin.ExtBinariesByServer[sid][bin.Driver] = bin
	rt.ExtBin.ExtBinariesServerLoaded[sid] = true
}

// setSettingsTarget scopes the page to a device. The scope is empty for
// this device's own settings, and kit.LocalServerID for this device picked
// on a device path, which keeps the path.
func (s *Controller) setSettingsTarget(target string) {
	if s.Scope.TargetServerID == target {
		return
	}
	s.Scope.TargetServerID = target
	s.ClearTransientDialogs()
	s.host.CancelShortcutRecording()
}

// pathDevice is the device the current page's path goes through: the one
// whose page opened it, or the one picked on the path since.
func (s *Controller) pathDevice() (string, bool) {
	if s.Scope.TargetServerID == "" || oneComputersPage(s.Nav.Subpage) {
		return "", false
	}
	target := s.EffectiveSettingsTarget()
	// A device that is gone resolves to this device and leaves no path.
	return target, target != kit.LocalServerID || s.Scope.TargetServerID == kit.LocalServerID
}

// switchPathDevice shows the same page for another device of the path.
func (s *Controller) switchPathDevice(serverID string) {
	s.navigateTo(s.Nav.Selected, s.Nav.Subpage, kit.NormalizeServerID(serverID))
}

// shownDevice is the device the page names as the one whose settings it
// shows: the path's, or on a phone the computer the phone goes through,
// whose agents and tools these are.
func (s *Controller) shownDevice() (string, bool) {
	if target, ok := s.pathDevice(); ok {
		return target, true
	}
	if s.host.PlatformDesktop() || oneComputersPage(s.Nav.Subpage) ||
		!s.isNodeScopedPage(Categories[s.Nav.Selected].ID, s.Nav.Subpage) {
		return "", false
	}
	target := s.EffectiveSettingsTarget()
	if target == kit.LocalServerID && !s.host.HasIngressGatewayTarget() {
		return "", false
	}
	return target, true
}

// highlightedCategory is the sidebar's selected row: Devices for a page on
// a device path, since that is where the path starts.
func (s *Controller) highlightedCategory() int {
	if _, ok := s.pathDevice(); ok {
		return CategoryIndex("devices")
	}
	return s.Nav.Selected
}

// deviceName is a device's name as its page shows it.
func (s *Controller) deviceName(tx locales.Messages, serverID string) string {
	if name := s.host.DevicesPageTitle(tx, devicePagePrefix+kit.NormalizeServerID(serverID)); name != "" && name != tx.DevicesUnnamed() {
		return name
	}
	return s.SettingsTargetLabel(tx, serverID)
}

// deviceDotColor is a device's status dot: green online, amber connecting,
// grey otherwise.
func (s *Controller) deviceDotColor(p kit.Palette, serverID string) ui.Color {
	var connected, connecting bool
	if kit.NormalizeServerID(serverID) == kit.LocalServerID {
		connected, connecting = s.host.LocalServerConnStatus()
	} else {
		_, connected, connecting = s.host.RemoteConnStatus(serverID)
	}
	switch {
	case connected:
		return p.Success
	case connecting:
		return p.Warning
	}
	return p.Muted.Alpha(.45)
}

// openDevicePage goes to a device's page under this device's Devices.
func (s *Controller) openDevicePage(serverID string) {
	s.navigateTo(CategoryIndex("devices"), devicePagePrefix+kit.NormalizeServerID(serverID), "")
	s.Nav.ShowCategories = false
	s.RefreshActiveSettingsTargetData(false)
}

// OpenDeviceSettingsForHost opens Settings on a category of a device: this
// device's for an empty or local serverID, otherwise that device's, with
// the path Devices › {device} › {category} in the header.
func (s *Controller) OpenDeviceSettingsForHost(serverID, categoryID string) {
	s.OpenDeviceSettingsSubpage(serverID, categoryID, "")
}

// OpenDeviceSettingsSubpage is OpenDeviceSettingsForHost for a page of the
// category.
func (s *Controller) OpenDeviceSettingsSubpage(serverID, categoryID, subpage string) {
	s.host.OpenSettings()
	// A link to this device's own settings has no path. The computer a phone
	// goes through is not this device.
	if s.host.PlatformDesktop() && strings.EqualFold(strings.TrimSpace(serverID), kit.LocalServerID) {
		serverID = ""
	}
	if categoryID != "" {
		s.navigateTo(CategoryIndex(categoryID), subpage, serverID)
		s.Nav.ShowCategories = false
	}
	s.RefreshActiveSettingsTargetData(true)
	s.host.InvalidateAllWindows()
}

// LeaveDevicePath is Settings being opened again: a page on a device path
// gives way to that device's page, so Settings opened from the sidebar or
// the menu are this device's.
func (s *Controller) LeaveDevicePath() {
	if target, ok := s.pathDevice(); ok {
		s.openDevicePage(target)
	}
}

func (s *Controller) RefreshActiveSettingsTargetData(force bool) {
	gw := s.host.GWMgr()
	if gw == nil {
		return
	}
	catID := ""
	if s.Nav.Selected >= 0 && s.Nav.Selected < len(Categories) {
		catID = Categories[s.Nav.Selected].ID
	}
	sid := s.EffectiveSettingsTarget()
	if catID == "devices" {
		// Devices always opens on this device's list; a device's page
		// refreshes what it shows itself.
		sid = kit.LocalServerID
	}
	if sid == kit.LocalServerID {
		if s.host.PlatformDesktop() || gw.HasControlBackendFor(kit.LocalServerID) {
			switch catID {
			case "devices":
				s.host.DiscoverRemoteHostsAsync()
				gw.RefreshDevicesAsync()
				if gw.TargetSupportsRemoteDesktop(kit.LocalServerID) {
					s.host.EnsureRemoteHostStatus(force)
				}
			case "agents":
				s.RefreshIntegrationsRuntimesAsync()
				s.host.EnsureNodeConfigLoadedAsync(kit.LocalServerID, force)
			case "tools":
				if gw.TargetSupportsKongCLI(kit.LocalServerID) {
					gw.RefreshKongCLIStatusAsync()
				}
			case "scheduled_tasks":
				s.host.RefreshScheduledTasksAsync(kit.LocalServerID)
			case "sessions":
				s.host.RefreshAgentArchivePolicyAsync()
				s.host.RefreshAgentExperimentalStatusAsync()
			case "advanced":
				s.host.RefreshAgentExperimentalStatusAsync()
			}
		}
		return
	}
	switch catID {
	case "agents":
		s.RefreshRemoteDeviceIntegrationsAsync(sid, force)
		s.host.EnsureNodeConfigLoadedAsync(sid, force)
	case "tools":
		s.RefreshRemoteDeviceIntegrationsAsync(sid, force)
		if gw.TargetSupportsKongCLI(sid) {
			gw.RefreshKongCLIStatusForServerAsync(sid, force)
		}
		s.host.EnsureNodeConfigLoadedAsync(sid, force)
	case "scheduled_tasks":
		s.host.RefreshScheduledTasksAsync(sid)
		s.host.EnsureScheduledTaskModelCatalogsAsync(sid)
	}
}

// --- Lazy Remote Fetchers (zero idle polling) ---

func (s *Controller) RefreshRemoteDeviceStatusAsync(serverID string, force bool) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || st.SrvConn.StatusLoading || (st.SrvConn.StatusLoaded && !force) {
		return
	}
	if !gw.HasControlBackendFor(serverID) {
		return
	}
	gen := gw.ServerGenFor(serverID)
	st.SrvConn.StatusLoading = true
	go func() {
		ctx := context.Background()
		var status kongproto.ServerStatus
		err := gw.CallServerNode(ctx, serverID, "management.status", nil, &status)
		if err != nil {
			var pub kongproto.ServerStatus
			if pErr := gw.CallServerNode(ctx, serverID, "server.status", nil, &pub); pErr == nil {
				status = pub
				err = nil
			}
		}
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.SrvConn.StatusLoading = false
				return
			}
			st.SrvConn.StatusLoading = false
			if err != nil {
				st.LastErr = err.Error()
				st.FormState.LastErrScope = kit.ServerErrScopeServer
			} else {
				s.AcceptRemoteDeviceStatus(serverID, status)
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) AcceptRemoteDeviceStatus(serverID string, status kongproto.ServerStatus) {
	st := s.RemoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	st.Status = status
	st.SrvConn.StatusLoaded = true
	if !st.FormState.DraftReady || (!st.FormState.SettingsDirty && st.FormState.SettingsInFlight == nil) {
		st.FormState.Draft = status.Settings
		st.FormState.DraftReady = true
	}
	if status.Network.SignedIn {
		st.FormState.SigningIn = false
		st.FormState.PendingAuthURL = ""
	}
	if rt := s.host.ProviderRuntime(); rt.GW != nil {
		rt.GW.Mu.Lock()
		if conn := rt.GW.Nodes[serverID]; conn != nil {
			conn.Status = status
		}
		rt.GW.Mu.Unlock()
	}
}

func (s *Controller) RefreshRemoteDeviceHostStatusAsync(serverID string, force bool) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || st.SrvConn.RemoteHostLoading || (st.SrvConn.RemoteHostLoaded && !force) {
		return
	}
	if !gw.HasControlBackendFor(serverID) {
		return
	}
	gen := gw.ServerGenFor(serverID)
	st.SrvConn.RemoteHostLoading = true
	go func() {
		ctx := context.Background()
		var status kongproto.RemoteHostStatus
		err := gw.CallServerNode(ctx, serverID, "remotehost.status", map[string]any{}, &status)
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.SrvConn.RemoteHostLoading = false
				return
			}
			st.SrvConn.RemoteHostLoading = false
			if err != nil {
				st.SrvConn.RemoteHostErr = err.Error()
			} else {
				st.SrvConn.RemoteHostErr = ""
				st.RemoteHost = status
				st.SrvConn.RemoteHostLoaded = true
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RefreshRemoteDeviceIntegrationsAsync(serverID string, force bool) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil {
		return
	}
	if !gw.HasControlBackendFor(serverID) {
		return
	}
	gen := gw.ServerGenFor(serverID)
	rt := s.host.ProviderRuntime()

	if !st.CodexAgyBins.CodexBinaryLoading && (!st.CodexAgyBins.CodexBinaryLoaded || force) {
		st.CodexAgyBins.CodexBinaryLoading = true
		go func() {
			ctx := context.Background()
			var bin agentproto.ProviderBinaryState
			err := gw.CallServerNode(ctx, serverID, "provider.binary.status", map[string]any{"driver": agentproto.EngineCodex}, &bin)
			s.RunOnCodexBinaryMain(func() {
				if gw.ServerGenFor(serverID) != gen {
					st.CodexAgyBins.CodexBinaryLoading = false
					return
				}
				st.CodexAgyBins.CodexBinaryLoading = false
				if err == nil {
					st.CodexAgyBins.CodexBinary = bin
					st.CodexAgyBins.CodexBinaryLoaded = true
				}
				s.host.InvalidateAllWindows()
			})
		}()
	}

	if !st.CodexAgyBins.AgyBinaryLoading && (!st.CodexAgyBins.AgyBinaryLoaded || force) {
		st.CodexAgyBins.AgyBinaryLoading = true
		go func() {
			ctx := context.Background()
			var bin agentproto.ProviderBinaryState
			err := gw.CallServerNode(ctx, serverID, "provider.binary.status", map[string]any{"driver": agentproto.EngineAntigravity}, &bin)
			s.RunOnCodexBinaryMain(func() {
				if gw.ServerGenFor(serverID) != gen {
					st.CodexAgyBins.AgyBinaryLoading = false
					return
				}
				st.CodexAgyBins.AgyBinaryLoading = false
				if err == nil {
					st.CodexAgyBins.AgyBinary = bin
					st.CodexAgyBins.AgyBinaryLoaded = true
				}
				s.host.InvalidateAllWindows()
			})
		}()
	}

	if !st.ExtKongBins.ExtCLILoading && (!st.ExtKongBins.ExtCLILoaded || force) {
		st.ExtKongBins.ExtCLILoading = true
		go func() {
			ctx := context.Background()
			var m map[string]agentproto.ProviderBinaryState
			err := gw.CallServerNode(ctx, serverID, "provider.binary.list", nil, &m)
			s.RunOnCodexBinaryMain(func() {
				if gw.ServerGenFor(serverID) != gen {
					st.ExtKongBins.ExtCLILoading = false
					return
				}
				st.ExtKongBins.ExtCLILoading = false
				if err == nil {
					if m == nil {
						m = make(map[string]agentproto.ProviderBinaryState)
					}
					st.ExtKongBins.ExtCLIs = m
					st.ExtKongBins.ExtCLILoaded = true
					gw.EnsureExtCLIMaps()
					if rt.ExtBin != nil {
						rt.ExtBin.ExtBinariesByServer[serverID] = m
						rt.ExtBin.ExtBinariesServerLoaded[serverID] = true
					}
				}
				s.host.InvalidateAllWindows()
			})
		}()
	}

	if !st.ProfilesLoading && (!st.ProfilesLoaded || force) {
		st.ProfilesLoading = true
		s.host.ListProfilesAsync(serverID, func(list []agentproto.ExecutionProfile, err error) {
			st.ProfilesLoading = false
			if err == nil {
				st.Profiles = list
				st.ProfilesLoaded = true
			}
			s.host.InvalidateAllWindows()
		})
	}

	// Ensure Codex, Claude & Antigravity account/model statuses are fetched for this remote host.
	if cxSt, loaded := s.host.CodexStatusForServer(serverID); force || !loaded || len(cxSt.Models) == 0 {
		s.host.RefreshCodexStatusForServerAsync(serverID)
	}
	if _, loaded := s.ClaudeStatusForServer(serverID); force || (!loaded && !st.ClaudeForm.StatusQuery.Matches(gen, false)) {
		s.RefreshClaudeStatusForServerAsync(serverID, force)
	}
	s.host.RefreshAntigravityStatusForServerAsync(serverID)
}

func (s *Controller) ResetAllSettingsForTarget(target string, now time.Time) {
	target = kit.NormalizeServerID(target)
	if target != kit.LocalServerID {
		s.ResetRemoteRuntimePolicies(target)
		s.ResetConfirm.DoneTarget = target
		s.ResetConfirm.DoneUntil = now.Add(2400 * time.Millisecond)
		s.host.InvalidateAllWindows()
		return
	}
	prefDoc := s.host.Prefs()
	serverPrefs := prefDoc.Server
	customThemes := prefDoc.Themes.Custom
	deletedThemes := prefDoc.Themes.DeletedIDs
	onboarded := prefDoc.Interface.OnboardingCompleted
	skippedVersion := prefDoc.Updates.SkippedVersion
	lastCheckedAt := prefDoc.Updates.LastCheckedAt
	lastProjectID := prefDoc.Composer.LastProjectID
	projectSelections := prefDoc.Composer.Projects
	projectUsedAt := prefDoc.Composer.ProjectUsedAt
	lastReportedCrashKey := prefDoc.Developer.LastReportedCrashKey
	integrationsChanged := prefDoc.Integrations != prefs.DefaultIntegrationPreferences()

	*prefDoc = prefs.Default()
	prefDoc.Server = serverPrefs
	prefDoc.Network.IrohRelaysUpdatedAtUnix = now.Unix()
	prefDoc.Themes.Custom = customThemes
	prefDoc.Themes.DeletedIDs = deletedThemes
	prefDoc.Interface.OnboardingCompleted = onboarded
	prefDoc.Updates.SkippedVersion = skippedVersion
	prefDoc.Updates.LastCheckedAt = lastCheckedAt
	prefDoc.Composer.LastProjectID = lastProjectID
	prefDoc.Composer.Projects = projectSelections
	prefDoc.Composer.ProjectUsedAt = projectUsedAt
	prefDoc.Developer.LastReportedCrashKey = lastReportedCrashKey

	mat, dens, pane, mot, motSeg := s.host.AppearanceMirrors()
	if mat != nil {
		*mat = prefDoc.Interface.EffectiveMaterial(s.host.PlatformDesktop())
	}
	if dens != nil {
		*dens = prefDoc.Interface.Density
	}
	if pane != nil {
		*pane = 1 - prefDoc.Interface.Density
	}
	if mot != nil {
		*mot = prefDoc.Interface.Motion
	}
	if motSeg != nil {
		*motSeg = kit.MotionToSegmentIndex(kit.MotionMode(prefDoc.Interface.Motion))
	}
	rt := s.host.ProviderRuntime()
	if rt.SidebarWidth != nil {
		*rt.SidebarWidth = prefDoc.Interface.SidebarWidth
	}

	s.host.SetLanguage(prefDoc.Interface.Language)
	s.host.CancelShortcutRecording()
	s.host.UpdateAppIcon()
	s.host.SyncShortcutsMenu()
	gw := s.host.GWMgr()
	if gw != nil {
		if nc, hasNC := gw.NodeConfigFor(kit.LocalServerID); hasNC && (nc.CreationModeEnabled || len(nc.Integrations.FavoriteModels) > 0) {
			if rt.PersistSettings && gw.Gateway() != nil {
				s.host.MutateNodeConfigAsync(kit.LocalServerID, func(cur *kongproto.NodeConfig) {
					cur.CreationModeEnabled = false
					cur.Integrations.FavoriteModels = nil
				})
			} else {
				nc.CreationModeEnabled = false
				nc.Integrations.FavoriteModels = nil
				gw.StoreNodeConfig(kit.LocalServerID, nc)
			}
		}
		if integrationsChanged && gw.HasControlBackendFor(kit.LocalServerID) {
			s.ConfigureCodexBinaryConfig(agentproto.ProviderBinaryConfig{
				Mode:    agentproto.BinaryModeAuto,
				Channel: agentproto.BinaryChannelStable,
			})
			s.ConfigureAntigravityBinaryConfig(agentproto.ProviderBinaryConfig{
				Mode:    agentproto.BinaryModeAuto,
				Channel: agentproto.BinaryChannelStable,
			})
		}
	}
	s.host.SyncAgentExperimentalSettings()
	s.host.SyncAgentArchivePolicySettings()
	s.ResetConfirm.DoneTarget = kit.LocalServerID
	s.ResetConfirm.DoneUntil = now.Add(2400 * time.Millisecond)
	s.host.InvalidateAllWindows()
}
