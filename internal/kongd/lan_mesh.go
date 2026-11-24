//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/ed25519"
	"net"
	"strconv"
	"strings"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongnet/mesh"
)

func (s *Server) startLANDiscovery(ctx context.Context) {
	if s == nil || isTestBinary() {
		return
	}
	secretHex, err := loadOrCreateIrohSecretKey(s.cfg.ServerDir())
	if err != nil {
		return
	}
	priv, pub, err := mesh.Ed25519KeyFromSeedHex(secretHex)
	if err != nil {
		return
	}
	selfIrohID := strings.ToLower(strings.TrimSpace(hexEncode(pub)))

	disc := mesh.NewLANDiscovery(mesh.LANDiscoveryOptions{
		SelfHostID: s.hostID,
		SelfIrohID: selfIrohID,
		Interval:   15 * time.Second,
		BuildBeacon: func() (ed25519.PrivateKey, mesh.LANBeacon, bool) {
			s.mu.Lock()
			lanEnabled := s.settings.LANEnabled
			p2pEnabled := s.settings.P2PEnabled
			lbl := s.currentHostLabelLocked()
			fp := strings.TrimSpace(s.network.TLSFingerprint)
			directAddrs := append([]string(nil), s.network.IrohDirectAddrs...)
			lanAddrs := append([]string(nil), s.network.LANAddresses...)
			var netID string
			if s.meshRegistrar != nil && strings.TrimSpace(s.meshRegistrar.accountScope) != "" {
				netID = mesh.NetworkIDFromAccountScope(s.meshRegistrar.accountScope)
			}
			s.mu.Unlock()
			if !lanEnabled && !p2pEnabled {
				return nil, mesh.LANBeacon{}, false
			}
			return priv, mesh.LANBeacon{
				NetworkID:   netID,
				HostID:      s.hostID,
				Label:       lbl,
				DirectPort:  firstPortFromEndpoints(lanAddrs),
				IrohUDPPort: firstUDPPortFromAddrs(directAddrs),
				TLSFP:       fp,
			}, true
		},
		OnPeer: s.onLANDiscoveredPeer,
	})
	if err := disc.Start(ctx); err != nil {
		if s.logger != nil {
			s.logger.Printf("lan multicast discovery unavailable: %v", err)
		}
		return
	}
	s.mu.Lock()
	s.lanDiscovery = disc
	s.mu.Unlock()
}

func (s *Server) stopLANDiscovery() {
	if s == nil {
		return
	}
	s.mu.Lock()
	disc := s.lanDiscovery
	s.lanDiscovery = nil
	s.mu.Unlock()
	if disc != nil {
		disc.Stop()
	}
}

func (s *Server) triggerLANDiscoveryBurst() {
	if s == nil {
		return
	}
	s.mu.Lock()
	disc := s.lanDiscovery
	s.mu.Unlock()
	if disc != nil {
		disc.TriggerBurst()
	}
}

func (s *Server) onLANDiscoveredPeer(peer mesh.LANDiscoveredPeer) {
	if !IsIrohEndpointID(peer.IrohEndpointID) {
		return
	}
	if directAddr := peer.IrohDirectAddr(); directAddr != "" {
		pa := irohp2p.PeerAddr{
			EndpointID:  peer.IrohEndpointID,
			DirectAddrs: []string{directAddr},
		}
		if s.p2p != nil {
			s.p2p.AddPeerAddr(pa)
		}
		AddSharedIrohPeerAddr(pa)
	}
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0x0f]
	}
	return string(out)
}

func firstPortFromEndpoints(eps []string) int {
	for _, ep := range eps {
		ep = strings.TrimSpace(ep)
		idx := strings.LastIndex(ep, ":")
		if idx < 0 || idx+1 >= len(ep) {
			continue
		}
		if p, err := strconv.Atoi(strings.TrimRight(ep[idx+1:], "/")); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return 0
}

func firstUDPPortFromAddrs(addrs []string) int {
	for _, raw := range addrs {
		_, portStr, err := net.SplitHostPort(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		if p, err := strconv.Atoi(portStr); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return 0
}
