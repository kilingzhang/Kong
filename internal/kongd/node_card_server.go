//go:build !ios && !android

package kongd

import (
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/wsfsmount"
	"net"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"
)

// nodeCapabilities asks the screen sharing subsystem what this machine can do.
// It reads nothing guarded by s.mu.
func (s *Server) nodeCapabilities() *kongproto.NodeCapabilities {
	hostname, _ := os.Hostname()
	features := []string{"agent", "terminal", "fs", "p2p", kongproto.FeatureChatHome}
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
	attachOK, attachStatus := wsfsmount.NewMounter(s.cfg.StateDir).CheckAvailable()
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
		SupportsAttachedWorkspace:  attachOK,
		AttachedWorkspaceStatus:    attachStatus,
		Features:                   features,
	}
}

func (s *Server) currentNodeCardLocked() kongproto.NodeCard {
	return s.nodeCardLocked(*s.nodeCapabilities())
}

func (s *Server) nodeCardLocked(capVal kongproto.NodeCapabilities) kongproto.NodeCard {

	// The relays the endpoint holds, its home relay first; before it has reported
	// them, the owner's relays it is configured to hold.
	relays := kongproto.IrohRelayURLs(s.network.IrohRelays)
	if len(relays) == 0 {
		relays = meshconn.OwnerRelayURLs(s.settings.IrohRelays, s.settings.IrohRelayURL)
	}
	var p2pInfo kongproto.P2PChannelInfo
	if key := strings.ToLower(strings.TrimSpace(s.network.IrohEndpointID)); key != "" {
		p2pInfo = kongproto.P2PChannelInfo{
			EndpointID:  key,
			RelayURLs:   relays,
			DirectAddrs: kongproto.FilterPublishableIrohDirectAddrs(s.network.IrohDirectAddrs),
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
		MachineSlot:  s.machineSlot,
		Hardware:     s.meshSync.device.hardware,
		Labels:       s.meshSync.device.labels,
		Capabilities: capVal,
		Channels: kongproto.NodeChannelManifest{
			Tailscale: kongproto.TailscaleChannelInfo{
				DNSName: strings.TrimSuffix(strings.TrimSpace(s.network.DNSName), "."),
				Addrs:   append([]string(nil), s.network.TailscaleAddresses...),
			},
			P2P: p2pInfo,
		},
		WOLTargets: collectLocalWOLTargets(),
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

// broadcastNodeCardIfChangedLocked sends the card when it differs from the
// one last sent. Building the status also builds the card, so the last sent
// card is tracked on its own.
func (s *Server) broadcastNodeCardIfChangedLocked() {
	card := s.currentNodeCardLocked()
	if s.meshSync.lastNodeCardDigest == s.meshSync.lastSentNodeCardDigest {
		return
	}
	s.meshSync.lastSentNodeCardDigest = s.meshSync.lastNodeCardDigest
	s.broadcastAllLocked("node_card_changed", card)
}

type wolInterfaceInfo struct {
	Name         string
	Flags        net.Flags
	HardwareAddr net.HardwareAddr
	Addrs        []net.Addr
}

func collectLocalWOLTargets() []kongproto.WOLTarget {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	samples := make([]wolInterfaceInfo, 0, len(ifaces))
	for _, ifc := range ifaces {
		addrs, addrErr := ifc.Addrs()
		if addrErr != nil {
			continue
		}
		samples = append(samples, wolInterfaceInfo{
			Name:         ifc.Name,
			Flags:        ifc.Flags,
			HardwareAddr: ifc.HardwareAddr,
			Addrs:        addrs,
		})
	}
	return wolTargetsFromInterfaces(samples)
}

func wolTargetsFromInterfaces(ifaces []wolInterfaceInfo) []kongproto.WOLTarget {
	var out []kongproto.WOLTarget
	seen := make(map[string]struct{})
	appendTarget := func(mac, bcast, ifcName string) {
		key := mac + "|" + bcast + "|" + ifcName
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, kongproto.WOLTarget{
			MAC:       mac,
			Broadcast: bcast,
			Interface: ifcName,
		})
	}

	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		name := strings.TrimSpace(ifc.Name)
		if kongproto.IsVirtualOrNonLANInterface(name) {
			continue
		}
		mac, err := parseWOLMAC(ifc.HardwareAddr.String())
		if err != nil {
			continue
		}
		macStr := mac.String()
		for _, raw := range ifc.Addrs {
			ipnet, ok := raw.(*net.IPNet)
			if !ok || ipnet == nil {
				continue
			}
			ip4 := ipnet.IP.To4()
			mask := net.IP(ipnet.Mask).To4()
			if ip4 == nil || len(mask) != 4 {
				continue
			}
			if ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsMulticast() || ip4.IsUnspecified() ||
				isTailscaleIP(ip4) || isVirtualBridgeIPv4(ip4) {
				continue
			}
			ones, bits := ipnet.Mask.Size()
			if bits != 32 || ones <= 0 || ones >= 31 {
				continue
			}
			bcast := make(net.IP, 4)
			for i := 0; i < 4; i++ {
				bcast[i] = ip4[i] | ^mask[i]
			}
			appendTarget(macStr, bcast.String(), name)
			appendTarget(macStr, net.IPv4bcast.String(), name)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Interface != out[j].Interface {
			return out[i].Interface < out[j].Interface
		}
		if out[i].MAC != out[j].MAC {
			return out[i].MAC < out[j].MAC
		}
		return out[i].Broadcast < out[j].Broadcast
	})
	if len(out) == 0 {
		return nil
	}
	return out
}
