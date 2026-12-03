package settings

import (
	"context"
	"reflect"
	"runtime"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	"kong/locales"
)

type SettingsDeviceTarget struct {
	ID            string
	Label         string
	Subtitle      string
	IsLocal       bool
	Connected     bool
	Connecting    bool
	TransportKind string
}

type RemoteDeviceSettingsState struct {
	ServerID        string
	SrvConn         RemoteDevServerConnState
	Status          kongproto.ServerStatus
	FormState       RemoteDevFormState
	LastErr         string
	RemoteHost      kongproto.RemoteHostStatus
	ExtCatalogState RemoteDevExtensionsState
	P2PProbing      bool
	P2PProbe        p2p.ProbeResult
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
	PairedLoaded      bool
	PairedLoading     bool
	PairedFetchSeq    uint64
	PairedClients     []kongproto.PairedClientSummary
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

type RemoteDevExtensionsState struct {
	RemoteHostBusy    bool
	ProfilesLoaded    bool
	ProfilesLoading   bool
	ExtLoaded         bool
	ExtLoading        bool
	ExtBusyID         string
	ExtBusyAction     string
	ExtErrText        string
	ExtErrID          string
	Extensions        []kongrpc.ExtensionStatusInfo
	ExtCatalog        []kongrpc.OfficialCatalogEntry
	ExtDoctorPluginID string
	ExtDoctorHealthy  bool
	ExtDoctorChecks   []kongrpc.PluginDoctorCheck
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
		r.ExtCatalogState.ProfilesLoaded = true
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
			name = strings.TrimSpace(gw.LocalDeviceName())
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

func (s *Controller) SettingsDeviceTargets(tx locales.Messages) []SettingsDeviceTarget {
	gw := s.host.GWMgr()
	srvConnected, srvConnecting := s.host.LocalServerConnStatus()
	if gw == nil {
		return []SettingsDeviceTarget{{
			ID:            kit.LocalServerID,
			Label:         s.LocalSettingsTargetLabel(tx),
			Subtitle:      tx.SettingsTargetOnlineBadge(),
			IsLocal:       s.host.PlatformDesktop(),
			Connected:     srvConnected,
			Connecting:    srvConnecting,
			TransportKind: "local",
		}}
	}
	_, _, ingressRoute, _, _ := gw.ActiveGatewaySummary()

	// Primary path: directly render the server-authoritative MeshNodes list.
	if nodes := gw.MeshNodesSnapshot(); len(nodes) > 0 {
		targets := make([]SettingsDeviceTarget, 0, len(nodes))
		for _, n := range nodes {
			if n.IsIngress {
				isLocal := n.IsLocalMachine && s.host.PlatformDesktop()
				sub := tx.SettingsTargetOfflineBadge()
				if isLocal {
					sub = tx.ServerStopped()
				}
				switch {
				case srvConnected:
					if !isLocal && ingressRoute != "" && ingressRoute != "local" {
						sub = kit.TransportBadgeText(tx, ingressRoute)
					} else {
						sub = tx.SettingsTargetOnlineBadge()
					}
				case srvConnecting:
					if isLocal {
						sub = tx.ServerStarting()
					} else {
						sub = tx.SidebarConnecting()
					}
				}
				if isLocal {
					sub = tx.SettingsRemoteThisDeviceBadge() + " · " + sub
				}
				lbl := kit.DisplayHostLabel(n.Label)
				if isLocal {
					lbl = s.LocalSettingsTargetLabelFor(tx, n.Label)
				} else if lbl == "" {
					lbl = tx.GatewayIngressTitle()
				}
				tk := ingressRoute
				if isLocal {
					tk = "local"
				}
				targets = append(targets, SettingsDeviceTarget{
					ID:            kit.LocalServerID,
					Label:         lbl,
					Subtitle:      sub,
					IsLocal:       isLocal,
					Connected:     srvConnected,
					Connecting:    srvConnecting,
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
			targets = append(targets, SettingsDeviceTarget{
				ID:            n.ID,
				Label:         kit.DisplayHostLabel(n.Label),
				Subtitle:      sub,
				Connected:     n.Online,
				Connecting:    n.Connecting,
				TransportKind: n.ActiveRoute,
			})
		}
		return targets
	}

	// Disconnected / cold-start fallback before server.bootstrap delivers MeshNodes.
	targets := make([]SettingsDeviceTarget, 0, 4)
	if s.host.PlatformDesktop() {
		sub := tx.ServerStopped()
		switch {
		case srvConnected:
			sub = tx.SettingsTargetOnlineBadge()
		case srvConnecting:
			sub = tx.ServerStarting()
		}
		targets = append(targets, SettingsDeviceTarget{
			ID:            kit.LocalServerID,
			Label:         s.LocalSettingsTargetLabel(tx),
			Subtitle:      tx.SettingsRemoteThisDeviceBadge() + " · " + sub,
			IsLocal:       true,
			Connected:     srvConnected,
			Connecting:    srvConnecting,
			TransportKind: "local",
		})
	} else if gw.HasIngressGatewayTarget() {
		sub := tx.SettingsTargetOfflineBadge()
		switch {
		case srvConnected:
			if ingressRoute != "" && ingressRoute != "local" {
				sub = kit.TransportBadgeText(tx, ingressRoute)
			} else {
				sub = tx.SettingsTargetOnlineBadge()
			}
		case srvConnecting:
			sub = tx.SidebarConnecting()
		}
		lbl := gw.IngressGatewayDisplayLabel()
		if lbl == "" {
			lbl = tx.GatewayIngressTitle()
		}
		targets = append(targets, SettingsDeviceTarget{
			ID:            kit.LocalServerID,
			Label:         lbl,
			Subtitle:      sub,
			IsLocal:       false,
			Connected:     srvConnected,
			Connecting:    srvConnecting,
			TransportKind: ingressRoute,
		})
	}

	for _, h := range gw.RemoteHostsSnapshot() {
		conn, _ := gw.RemoteConnSnapshot(h.ID)
		sub := tx.SettingsTargetOfflineBadge()
		switch {
		case h.Disabled:
			sub = tx.RemoteStatusDisabled()
		case conn.Connecting:
			sub = tx.SidebarConnecting()
		case conn.Connected:
			tk := gw.HostTransportKind(h, conn)
			if tk != "" {
				sub = kit.TransportBadgeText(tx, tk)
			} else {
				sub = tx.SettingsTargetOnlineBadge()
			}
		}
		targets = append(targets, SettingsDeviceTarget{
			ID:            h.ID,
			Label:         kit.DisplayHostLabel(h.Label),
			Subtitle:      sub,
			Connected:     conn.Connected,
			Connecting:    conn.Connecting,
			TransportKind: gw.HostTransportKind(h, conn),
		})
	}
	return targets
}

// EffectiveSettingsTarget resolves the active target device ID.
// Returns kit.LocalServerID (local daemon on desktop, or active ingress server on mobile)
// or a configured remote host ID.
func (s *Controller) EffectiveSettingsTarget() string {
	raw := strings.TrimSpace(s.Scope.TargetServerID)
	gw := s.host.GWMgr()
	if gw == nil {
		if raw != "" {
			return raw
		}
		return kit.LocalServerID
	}
	if raw != "" && raw != kit.LocalServerID {
		for _, h := range gw.RemoteHostsSnapshot() {
			if h.ID == raw {
				return raw
			}
		}
		for _, n := range gw.MeshNodesSnapshot() {
			if !n.IsIngress && n.ID == raw {
				return raw
			}
		}
		raw = ""
	}
	if raw == kit.LocalServerID && (s.host.PlatformDesktop() || gw.HasIngressGatewayTarget()) {
		return kit.LocalServerID
	}
	if s.host.PlatformDesktop() {
		return kit.LocalServerID
	}
	// On mobile, prefer the active connected ingress server (LocalServerID),
	// then the first connected remote peer, then the first configured peer,
	// or LocalServerID (unpaired setup view) when none exist.
	srvConnected, _ := s.host.LocalServerConnStatus()
	if srvConnected {
		return kit.LocalServerID
	}
	hosts := gw.RemoteHostsSnapshot()
	for _, h := range hosts {
		if conn, ok := gw.RemoteConnSnapshot(h.ID); ok && conn.Connected {
			return h.ID
		}
	}
	if gw.HasIngressGatewayTarget() {
		return kit.LocalServerID
	}
	if len(hosts) > 0 {
		return hosts[0].ID
	}
	return kit.LocalServerID
}

// IsCurrentSettingsDevice reports whether rec is the remote device whose
// settings page is open, so the device list can label that row instead of
// presenting the same device as a separately discovered one.
func (s *Controller) IsCurrentSettingsDevice(rec kongproto.HostRecord) bool {
	if s == nil {
		return false
	}
	target := strings.TrimSpace(s.EffectiveSettingsTarget())
	if target == "" || target == kit.LocalServerID {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(rec.ID), target) {
		return true
	}
	hostID := strings.TrimSpace(rec.HostID)
	if hostID != "" && strings.EqualFold(hostID, target) {
		return true
	}
	gw := s.host.GWMgr()
	if gw == nil {
		return false
	}
	// Rows fed from mesh-node summaries may only carry the peer host ID while
	// the settings target is keyed by the host record ID, so resolve the target
	// record and compare both identities.
	for _, targetRec := range gw.RemoteHostsSnapshot() {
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

// SettingsPreviewServerID returns the concrete server ID whose live state
// populates labels, model catalogs, and control values.
func (s *Controller) SettingsPreviewServerID() string {
	return s.EffectiveSettingsTarget()
}

// SettingsMutationServerIDs returns the target server ID a device-scoped
// settings edit applies to.
func (s *Controller) SettingsMutationServerIDs() []string {
	return []string{s.EffectiveSettingsTarget()}
}

func (s *Controller) SettingsTargetLabel(tx locales.Messages, targetID string) string {
	gw := s.host.GWMgr()
	switch targetID {
	case "", kit.LocalServerID:
		if s.host.PlatformDesktop() {
			return s.LocalSettingsTargetLabel(tx)
		}
		if gw != nil {
			if lbl := gw.IngressGatewayDisplayLabel(); lbl != "" {
				return lbl
			}
		}
		return tx.GatewayIngressTitle()
	default:
		if gw != nil {
			return gw.ServerLabel(targetID)
		}
		return s.host.ServerLabel(targetID)
	}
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

func (s *Controller) SelectSettingsTargetDevice(targetID string) {
	if targetID == "" {
		targetID = kit.LocalServerID
	}
	if s.Scope.TargetServerID == targetID {
		s.Scope.HeaderTargetMenuOpen = false
		return
	}
	s.setSettingsTarget(targetID)
	s.Scope.HeaderTargetMenuOpen = false
	s.ClearTransientDialogs()
	s.host.CancelShortcutRecording()
	if targetID != kit.LocalServerID && s.Nav.Subpage == "creative_workshop" {
		s.Nav.Subpage = ""
	}
	s.RefreshActiveSettingsTargetData(false)
	s.host.InvalidateAllWindows()
}

func (s *Controller) setSettingsTarget(serverID string) {
	if s.Scope.TargetServerID != serverID {
		s.Scope.TargetServerID = serverID
		s.Scope.TargetRevision++
		s.artideckLANPicker = artideckLANPickerState{}
		s.artideckLANQR = artideckLANQRState{}
	}
}

func (s *Controller) OpenDeviceSettingsForHost(serverID string, categoryID string) {
	if serverID != "" {
		s.setSettingsTarget(serverID)
	}
	if categoryID != "" {
		s.Navigate(CategoryIndex(categoryID))
		s.Nav.ShowCategories = false
	}
	s.Scope.HeaderTargetMenuOpen = false
	s.RefreshActiveSettingsTargetData(true)
	s.host.InvalidateAllWindows()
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
	if sid == kit.LocalServerID {
		if s.host.PlatformDesktop() || gw.HasControlBackendFor(kit.LocalServerID) {
			switch catID {
			case "devices":
				s.host.DiscoverRemoteHostsAsync()
				gw.RefreshIngressPairedClientsAsync()
				if gw.TargetSupportsRemoteDesktop(kit.LocalServerID) {
					s.host.EnsureRemoteHostStatus(force)
				}
			case "agents":
				s.RefreshIntegrationsRuntimesAsync()
			case "tools":
				if gw.TargetSupportsKongCLI(kit.LocalServerID) {
					gw.RefreshKongCLIStatusAsync()
				}
				s.host.RefreshLocalExtensionCatalogAsync()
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
	case "devices":
		s.RefreshRemoteDeviceStatusAsync(sid, force)
		s.RefreshRemoteDevicePairedClientsAsync(sid, force)
		s.RefreshRemoteDeviceHostStatusAsync(sid, force)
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
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var status kongproto.ServerStatus
		_, err := gw.CallServerNode(ctx, serverID, "management.status", nil, &status)
		if err != nil {
			var pub kongproto.ServerStatus
			if _, pErr := gw.CallServerNode(ctx, serverID, "server.status", nil, &pub); pErr == nil {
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

func (s *Controller) RefreshRemoteDevicePairedClientsAsync(serverID string, force bool) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || !gw.HasControlBackendFor(serverID) {
		return
	}
	if !force && (st.SrvConn.PairedLoading || st.SrvConn.PairedLoaded) {
		return
	}
	gen := gw.ServerGenFor(serverID)
	st.SrvConn.PairedLoading = true
	st.SrvConn.PairedFetchSeq++
	seq := st.SrvConn.PairedFetchSeq
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Clients []kongproto.PairedClientSummary `json:"clients"`
		}
		_, err := gw.CallServerNode(ctx, serverID, "management.pairing.list", nil, &out)
		gw.RunServerMain(func() {
			if st.SrvConn.PairedFetchSeq != seq {
				return
			}
			st.SrvConn.PairedLoading = false
			if err != nil || gw.ServerGenFor(serverID) != gen {
				return
			}
			st.SrvConn.PairedLoaded = true
			if !reflect.DeepEqual(st.SrvConn.PairedClients, out.Clients) {
				st.SrvConn.PairedClients = out.Clients
				s.host.InvalidateAllWindows()
			}
		})
	}()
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
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var status kongproto.RemoteHostStatus
		_, err := gw.CallServerNode(ctx, serverID, "remotehost.status", map[string]any{}, &status)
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
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var bin agentproto.ProviderBinaryState
			_, err := gw.CallServerNode(ctx, serverID, "provider.binary.status", map[string]any{"driver": agentproto.EngineCodex}, &bin)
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
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var bin agentproto.ProviderBinaryState
			_, err := gw.CallServerNode(ctx, serverID, "provider.binary.status", map[string]any{"driver": agentproto.EngineAntigravity}, &bin)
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
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			var m map[string]agentproto.ProviderBinaryState
			_, err := gw.CallServerNode(ctx, serverID, "provider.binary.list", nil, &m)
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

	if !st.ExtCatalogState.ProfilesLoading && (!st.ExtCatalogState.ProfilesLoaded || force) {
		st.ExtCatalogState.ProfilesLoading = true
		s.host.ListProfilesAsync(serverID, func(list []agentproto.ExecutionProfile, err error) {
			st.ExtCatalogState.ProfilesLoading = false
			if err == nil {
				st.Profiles = list
				st.ExtCatalogState.ProfilesLoaded = true
			}
			s.host.InvalidateAllWindows()
		})
	}

	if !st.ExtCatalogState.ExtLoading && (!st.ExtCatalogState.ExtLoaded || force) {
		st.ExtCatalogState.ExtLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			var out kongrpc.PluginCatalogOutput
			_, err := gw.CallServerNode(ctx, serverID, "plugin.catalog", nil, &out)
			gw.RunServerMain(func() {
				if gw.ServerGenFor(serverID) != gen {
					st.ExtCatalogState.ExtLoading = false
					return
				}
				st.ExtCatalogState.ExtLoading = false
				if err == nil {
					st.ExtCatalogState.Extensions = out.Extensions
					if len(out.Catalog) > 0 {
						st.ExtCatalogState.ExtCatalog = out.Catalog
					} else {
						st.ExtCatalogState.ExtCatalog = kongrpc.BuiltInExtensionCatalog()
					}
					st.ExtCatalogState.ExtLoaded = true
				}
				s.host.InvalidateAllWindows()
			})
		}()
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
	lastReportedCrashKey := prefDoc.Developer.LastReportedCrashKey
	integrationsChanged := prefDoc.Integrations != prefs.DefaultIntegrationPreferences()

	*prefDoc = prefs.Default()
	prefDoc.Server = serverPrefs
	prefDoc.Network.RelaySource = prefs.RelaySourceOff
	prefDoc.Network.RelayURL = ""
	prefDoc.Network.IrohRelaysUpdatedAtUnix = now.Unix()
	prefDoc.Themes.Custom = customThemes
	prefDoc.Themes.DeletedIDs = deletedThemes
	prefDoc.Interface.OnboardingCompleted = onboarded
	prefDoc.Updates.SkippedVersion = skippedVersion
	prefDoc.Updates.LastCheckedAt = lastCheckedAt
	prefDoc.Composer.LastProjectID = lastProjectID
	prefDoc.Composer.Projects = projectSelections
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
				Mode:               agentproto.BinaryModeAuto,
				Channel:            agentproto.BinaryChannelStable,
				UpdatePolicy:       agentproto.BinaryUpdatePolicyCheck,
				CheckIntervalHours: agentproto.DefaultBinaryCheckIntervalHours,
			})
			s.ConfigureAntigravityBinaryConfig(agentproto.ProviderBinaryConfig{
				Mode:               agentproto.BinaryModeAuto,
				Channel:            agentproto.BinaryChannelStable,
				UpdatePolicy:       agentproto.BinaryUpdatePolicyCheck,
				CheckIntervalHours: agentproto.DefaultBinaryCheckIntervalHours,
			})
			gw.ConfigureExternalCLISharedPolicy(agentproto.BinaryUpdatePolicyCheck, agentproto.DefaultBinaryCheckIntervalHours)
		}
	}
	s.host.SyncAgentExperimentalSettings()
	s.host.SyncAgentArchivePolicySettings()
	s.host.SyncRelaySelectionIfNeeded()
	s.ResetConfirm.DoneTarget = kit.LocalServerID
	s.ResetConfirm.DoneUntil = now.Add(2400 * time.Millisecond)
	s.host.InvalidateAllWindows()
}
