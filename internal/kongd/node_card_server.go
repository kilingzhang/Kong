//go:build !ios && !android

package kongd

import (
	"os"
	"runtime"
	"strings"
	"time"
)

func (s *Server) nodeCapabilitiesLocked() *NodeCapabilities {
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
	return &NodeCapabilities{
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

func (s *Server) currentNodeCardLocked() NodeCard {
	caps := s.nodeCapabilitiesLocked()
	var capVal NodeCapabilities
	if caps != nil {
		capVal = *caps
	}

	var tsEndpoints []string
	for _, a := range s.network.TailscaleAddresses {
		if clean := strings.TrimSpace(a); clean != "" {
			tsEndpoints = appendUniqueString(tsEndpoints, clean)
		}
	}
	if addr := strings.TrimSpace(s.network.Address); addr != "" && isLikelyTailscaleHost(addr) {
		tsEndpoints = appendUniqueString(tsEndpoints, addr)
	}
	tsEnabled := s.settings.TailscaleEnabled && s.settings.TailscaleMode != "off"

	var lanEndpoints []string
	if s.settings.LANEnabled {
		for _, a := range s.network.LANAddresses {
			if clean := strings.TrimSpace(a); clean != "" {
				lanEndpoints = appendUniqueString(lanEndpoints, clean)
			}
		}
	}

	irohRelay := strings.TrimSpace(s.network.IrohRelayURL)
	if irohRelay == "" {
		irohRelay = EffectiveIrohRelayDialCSV(s.settings.IrohRelays, s.settings.IrohRelayURL)
	}
	p2pEnabled := s.settings.P2PEnabled
	var p2pInfo P2PChannelInfo
	if p2pEnabled {
		p2pInfo = P2PChannelInfo{
			Enabled:     true,
			EndpointID:  strings.ToLower(strings.TrimSpace(s.network.IrohEndpointID)),
			RelayURL:    irohRelay,
			DirectAddrs: FilterPublishableIrohDirectAddrs(s.network.IrohDirectAddrs),
		}
	}

	relayConfigured := strings.TrimSpace(s.settings.RelayURL) != "" && strings.TrimSpace(s.hostID) != ""
	var relayInfo RelayChannelInfo
	if relayConfigured {
		relayInfo = RelayChannelInfo{
			Enabled:  true,
			Endpoint: "relay://" + strings.TrimSpace(s.hostID),
		}
	}

	card := NodeCard{
		Version:      NodeCardVersion,
		HostID:       s.hostID,
		Label:        s.currentHostLabelLocked(),
		Platform:     platformSlugForGOOS(runtime.GOOS),
		TLSFP:        s.network.TLSFingerprint,
		MachineSlot:  s.machineSlot,
		Capabilities: capVal,
		Channels: NodeChannelManifest{
			LAN: LANChannelInfo{
				Enabled:   s.settings.LANEnabled,
				Endpoints: lanEndpoints,
			},
			Tailscale: TailscaleChannelInfo{
				Enabled:   tsEnabled,
				DNSName:   strings.TrimSuffix(strings.TrimSpace(s.network.DNSName), "."),
				Endpoints: tsEndpoints,
			},
			P2P:   p2pInfo,
			Relay: relayInfo,
		},
	}.Normalized()

	nowMs := time.Now().UnixMilli()
	digest := card.contentDigest()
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
