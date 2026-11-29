//go:build !ios && !android

package kongd

import (
	"kong/internal/kongrpc"
	"os"
	"runtime"
	"strings"
	"time"
)

func (s *Server) nodeCapabilitiesLocked() *kongrpc.NodeCapabilities {
	hostname, _ := os.Hostname()
	features := []string{"agent", "terminal", "fs", "p2p"}
	var screenOK, axOK, remoteOK bool
	if s.remoteHost != nil {
		st := s.remoteHost.Status(remoteHostSubject{})
		screenOK = st.ScreenCaptureReady
		axOK = st.AccessibilityReady
		remoteOK = st.Available
		if remoteOK {
			features = append(features, "remote_view")
		}
	}
	isDarwin := runtime.GOOS == "darwin"
	isUnixHost := isDarwin || runtime.GOOS == "linux"
	return &kongrpc.NodeCapabilities{
		OS:                         runtime.GOOS,
		Arch:                       runtime.GOARCH,
		Hostname:                   strings.TrimSpace(hostname),
		SupportsSSHOutbound:        true,
		SupportsTailscale:          tailscaleSupportedOnBuild(),
		SupportsRemoteDesktop:      remoteOK,
		RemoteDesktopEnabled:       remoteOK,
		ScreenCaptureReady:         screenOK,
		AccessibilityReady:         axOK,
		SupportsResourceProtection: s.protection != nil || isUnixHost,
		SupportsKongCLI:            isUnixHost,
		SupportsCreationMode:       isDarwin,
		Features:                   features,
	}
}

func (s *Server) currentNodeCardLocked() kongrpc.NodeCard {
	caps := s.nodeCapabilitiesLocked()
	var capVal kongrpc.NodeCapabilities
	if caps != nil {
		capVal = *caps
	}

	var tsEndpoints []string
	for _, a := range s.network.TailscaleAddresses {
		if clean := strings.TrimSpace(a); clean != "" {
			tsEndpoints = kongrpc.AppendUniqueString(tsEndpoints, clean)
		}
	}
	if addr := strings.TrimSpace(s.network.Address); addr != "" && kongrpc.IsLikelyTailscaleHost(addr) {
		tsEndpoints = kongrpc.AppendUniqueString(tsEndpoints, addr)
	}
	tsEnabled := s.settings.TailscaleEnabled && s.settings.TailscaleMode != "off"

	var lanEndpoints []string
	if s.settings.LANEnabled {
		for _, a := range s.network.LANAddresses {
			if clean := strings.TrimSpace(a); clean != "" {
				lanEndpoints = kongrpc.AppendUniqueString(lanEndpoints, clean)
			}
		}
	}

	irohRelay := strings.TrimSpace(s.network.IrohRelayURL)
	if irohRelay == "" {
		irohRelay = kongrpc.EffectiveIrohRelayDialCSV(s.settings.IrohRelays, s.settings.IrohRelayURL)
	}
	p2pEnabled := s.settings.P2PEnabled
	var p2pInfo kongrpc.P2PChannelInfo
	if p2pEnabled {
		p2pInfo = kongrpc.P2PChannelInfo{
			Enabled:     true,
			EndpointID:  strings.ToLower(strings.TrimSpace(s.network.IrohEndpointID)),
			RelayURL:    irohRelay,
			DirectAddrs: kongrpc.FilterPublishableIrohDirectAddrs(s.network.IrohDirectAddrs),
		}
	}

	relayConfigured := strings.TrimSpace(s.settings.RelayURL) != "" && strings.TrimSpace(s.hostID) != ""
	var relayInfo kongrpc.RelayChannelInfo
	if relayConfigured {
		relayInfo = kongrpc.RelayChannelInfo{
			Enabled:  true,
			Endpoint: "relay://" + strings.TrimSpace(s.hostID),
		}
	}

	var pState kongrpc.NodePresenceState
	var pReason string
	var pChangedMs int64
	if s != nil {
		pState = s.lifecycle.presenceState
		pReason = s.lifecycle.stopReason
		pChangedMs = s.lifecycle.presenceChangedMs
	}
	if pState == "" {
		pState = kongrpc.NodePresenceOnline
	}
	nowMs := time.Now().UnixMilli()
	var heartbeatMs int64
	if pState == kongrpc.NodePresenceOnline {
		const heartbeatStableWindowMs = int64(5 * time.Minute / time.Millisecond)
		if s != nil {
			if s.meshSync.lastNodeCardHeartbeatMs == 0 ||
				nowMs-s.meshSync.lastNodeCardHeartbeatMs >= heartbeatStableWindowMs ||
				s.lifecycle.presenceChangedMs > s.meshSync.lastNodeCardHeartbeatMs {
				s.meshSync.lastNodeCardHeartbeatMs = nowMs
			}
			heartbeatMs = s.meshSync.lastNodeCardHeartbeatMs
		} else {
			heartbeatMs = nowMs
		}
	}
	var instanceID string
	if s != nil {
		instanceID = s.instanceID
	}

	card := kongrpc.NodeCard{
		Version:      kongrpc.NodeCardVersion,
		HostID:       s.hostID,
		Label:        s.currentHostLabelLocked(),
		Platform:     kongrpc.PlatformSlugForGOOS(runtime.GOOS),
		TLSFP:        s.network.TLSFingerprint,
		MachineSlot:  s.machineSlot,
		Capabilities: capVal,
		Channels: kongrpc.NodeChannelManifest{
			LAN: kongrpc.LANChannelInfo{
				Enabled:   s.settings.LANEnabled,
				Endpoints: lanEndpoints,
			},
			Tailscale: kongrpc.TailscaleChannelInfo{
				Enabled:   tsEnabled,
				DNSName:   strings.TrimSuffix(strings.TrimSpace(s.network.DNSName), "."),
				Endpoints: tsEndpoints,
			},
			P2P:   p2pInfo,
			Relay: relayInfo,
		},
		Presence: kongrpc.NodePresence{
			State:          pState,
			Epoch:          instanceID,
			HeartbeatAtMs:  heartbeatMs,
			StateChangedMs: pChangedMs,
			Reason:         pReason,
		},
	}.Normalized()

	digest := card.ContentDigest()
	if digest != s.meshSync.lastNodeCardDigest || s.meshSync.lastNodeCardUpdatedMs == 0 {
		if nowMs <= s.meshSync.lastNodeCardUpdatedMs {
			nowMs = s.meshSync.lastNodeCardUpdatedMs + 1
		}
		s.meshSync.lastNodeCardDigest = digest
		s.meshSync.lastNodeCardUpdatedMs = nowMs
	}
	card.UpdatedAtMs = s.meshSync.lastNodeCardUpdatedMs
	return card
}

func (s *Server) broadcastNodeCardIfChangedLocked() {
	prevDigest := s.meshSync.lastNodeCardDigest
	card := s.currentNodeCardLocked()
	if prevDigest != "" && s.meshSync.lastNodeCardDigest == prevDigest {
		return
	}
	s.broadcastAllLocked("node_card_changed", card)
}
