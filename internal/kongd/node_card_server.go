//go:build !ios && !android

package kongd

import (
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"os"
	"runtime"
	"strings"
	"time"
)

func (s *Server) nodeCapabilitiesLocked() *kongproto.NodeCapabilities {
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
	return &kongproto.NodeCapabilities{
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

func (s *Server) currentNodeCardLocked() kongproto.NodeCard {
	caps := s.nodeCapabilitiesLocked()
	var capVal kongproto.NodeCapabilities
	if caps != nil {
		capVal = *caps
	}

	var tsEndpoints []string
	for _, a := range s.network.TailscaleAddresses {
		if clean := strings.TrimSpace(a); clean != "" {
			tsEndpoints = kongproto.AppendUniqueString(tsEndpoints, clean)
		}
	}
	if addr := strings.TrimSpace(s.network.Address); addr != "" && kongproto.IsLikelyTailscaleHost(addr) {
		tsEndpoints = kongproto.AppendUniqueString(tsEndpoints, addr)
	}
	tsEnabled := s.settings.TailscaleEnabled && s.settings.TailscaleMode != "off"

	var lanEndpoints []string
	if s.settings.LANEnabled {
		for _, a := range s.network.LANAddresses {
			if clean := strings.TrimSpace(a); clean != "" {
				lanEndpoints = kongproto.AppendUniqueString(lanEndpoints, clean)
			}
		}
	}

	irohRelay := strings.TrimSpace(s.network.IrohRelayURL)
	if irohRelay == "" {
		irohRelay = meshconn.EffectiveIrohRelayDialCSV(s.settings.IrohRelays, s.settings.IrohRelayURL)
	}
	p2pEnabled := s.settings.P2PEnabled
	var p2pInfo kongproto.P2PChannelInfo
	if p2pEnabled {
		p2pInfo = kongproto.P2PChannelInfo{
			Enabled:     true,
			EndpointID:  strings.ToLower(strings.TrimSpace(s.network.IrohEndpointID)),
			RelayURL:    irohRelay,
			DirectAddrs: kongproto.FilterPublishableIrohDirectAddrs(s.network.IrohDirectAddrs),
		}
	}

	relayConfigured := strings.TrimSpace(s.settings.RelayURL) != "" && strings.TrimSpace(s.hostID) != ""
	var relayInfo kongproto.RelayChannelInfo
	if relayConfigured {
		relayInfo = kongproto.RelayChannelInfo{
			Enabled:  true,
			Endpoint: "relay://" + strings.TrimSpace(s.hostID),
		}
	}

	var pState kongproto.NodePresenceState
	var pReason string
	var pChangedMs int64
	if s != nil {
		pState = s.lifecycle.presenceState
		pReason = s.lifecycle.stopReason
		pChangedMs = s.lifecycle.presenceChangedMs
	}
	if pState == "" {
		pState = kongproto.NodePresenceOnline
	}
	nowMs := time.Now().UnixMilli()
	var heartbeatMs int64
	if pState == kongproto.NodePresenceOnline {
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

	card := kongproto.NodeCard{
		Version:      kongproto.NodeCardVersion,
		HostID:       s.hostID,
		Label:        s.currentHostLabelLocked(),
		Platform:     kongproto.PlatformSlugForGOOS(runtime.GOOS),
		TLSFP:        s.network.TLSFingerprint,
		MachineSlot:  s.machineSlot,
		Hardware:     s.meshSync.device.hardware,
		Labels:       s.meshSync.device.labels,
		Capabilities: capVal,
		Channels: kongproto.NodeChannelManifest{
			LAN: kongproto.LANChannelInfo{
				Enabled:   s.settings.LANEnabled,
				Endpoints: lanEndpoints,
			},
			Tailscale: kongproto.TailscaleChannelInfo{
				Enabled:   tsEnabled,
				DNSName:   strings.TrimSuffix(strings.TrimSpace(s.network.DNSName), "."),
				Endpoints: tsEndpoints,
			},
			P2P:   p2pInfo,
			Relay: relayInfo,
		},
		Presence: kongproto.NodePresence{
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
