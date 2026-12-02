//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	wolUDPPort        = 9
	wolMagicPacketLen = 102
)

type wolSendPacketFunc func(ctx context.Context, addr string, packet []byte) error
type wolLocalTargetsFunc func() []kongproto.WOLTarget

type wolModule struct {
	mu           sync.Mutex
	sendPacket   wolSendPacketFunc
	localTargets wolLocalTargetsFunc
}

func newWOLModule() *wolModule {
	return &wolModule{
		sendPacket:   sendWOLMagicPacketUDP,
		localTargets: collectLocalWOLTargets,
	}
}

func (m *wolModule) Name() string          { return "wol" }
func (m *wolModule) Register(*Server) error { return nil }
func (m *wolModule) Close() error          { return nil }

func (m *wolModule) senders() (wolSendPacketFunc, wolLocalTargetsFunc) {
	m.mu.Lock()
	sendFn := m.sendPacket
	localFn := m.localTargets
	m.mu.Unlock()
	if sendFn == nil {
		sendFn = sendWOLMagicPacketUDP
	}
	if localFn == nil {
		localFn = collectLocalWOLTargets
	}
	return sendFn, localFn
}

func (s *Server) wolState() *wolModule {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, mod := range s.modules {
		if wm, ok := mod.(*wolModule); ok {
			return wm
		}
	}
	wm := newWOLModule()
	s.modules = append(s.modules, wm)
	return wm
}

type meshWOLWakeInput struct {
	NodeID     string                `json:"node_id,omitempty"`
	Target     string                `json:"target,omitempty"`
	Label      string                `json:"label,omitempty"`
	WOLTargets []kongproto.WOLTarget `json:"wol_targets,omitempty"`
	Relay      bool                  `json:"relay,omitempty"`
}

type meshWOLWakeResult struct {
	OK           bool     `json:"ok"`
	TargetNodeID string   `json:"target_node_id,omitempty"`
	TargetLabel  string   `json:"target_label,omitempty"`
	RelayedVia   string   `json:"relayed_via,omitempty"`
	PacketsSent  int      `json:"packets_sent"`
	MACs         []string `json:"macs,omitempty"`
	Broadcasts   []string `json:"broadcasts,omitempty"`
}

type resolvedWOLNode struct {
	ID         string
	HostID     string
	Label      string
	WOLTargets []kongproto.WOLTarget
}

func (s *Server) meshWOLWake(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !canManageDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Wake-on-LAN requires an authenticated owner or paired device.")
	}
	var in meshWOLWakeInput
	if len(payload) > 0 && strings.TrimSpace(string(payload)) != "null" {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	query := firstNonEmptyTrimmed(in.NodeID, in.Target, in.Label)
	if query == "" && len(in.WOLTargets) == 0 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "node_id or label is required")
	}

	resolved, found := s.resolveWOLNode(query)
	if !found && len(in.WOLTargets) == 0 {
		if s.IsLocalNodeID(query) {
			return meshWOLWakeResult{
				OK:           true,
				TargetNodeID: s.hostID,
				TargetLabel:  s.currentHostLabelSafe(),
				PacketsSent:  0,
			}, nil
		}
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, fmt.Sprintf("mesh node %q not found", query))
	}

	targets := mergeWOLTargets(resolved.WOLTargets, in.WOLTargets)
	targetLabel := firstNonEmptyTrimmed(resolved.Label, query, resolved.ID)
	targetID := firstNonEmptyTrimmed(resolved.ID, resolved.HostID, query)
	if len(targets) == 0 {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, fmt.Sprintf("mesh node %q has no wake-on-lan targets", targetLabel))
	}

	wm := s.wolState()
	sendFn, localFn := wm.senders()
	localTargets := localFn()

	matched := matchingSameSubnetWOLTargets(localTargets, targets)
	if len(matched) > 0 {
		res, apiErr := broadcastWOLTargets(ctx, sendFn, targetID, targetLabel, matched)
		if apiErr != nil {
			return nil, apiErr
		}
		return res, nil
	}

	if in.Relay {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("no local subnet interface matches wake targets for %q", targetLabel))
	}

	relayed, apiErr := s.relayWOLWakeViaPeerHub(ctx, resolved, targetID, targetLabel, targets)
	if apiErr != nil {
		return nil, apiErr
	}
	return relayed, nil
}

func (s *Server) currentHostLabelSafe() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.currentHostLabelLocked()
}

func (s *Server) resolveWOLNode(query string) (resolvedWOLNode, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return resolvedWOLNode{}, false
	}

	type candidate struct {
		node  resolvedWOLNode
		score int
	}
	var best candidate
	consider := func(id, hostID, label, hostname string, targets []kongproto.WOLTarget) {
		score := matchWOLQueryScore(q, id, hostID, label, hostname)
		if score <= 0 {
			return
		}
		if score > best.score || (score == best.score && len(targets) > len(best.node.WOLTargets)) {
			best = candidate{
				score: score,
				node: resolvedWOLNode{
					ID:         id,
					HostID:     hostID,
					Label:      label,
					WOLTargets: append([]kongproto.WOLTarget(nil), targets...),
				},
			}
		}
	}

	if s.transports.peerHub != nil {
		s.transports.peerHub.mu.RLock()
		peers := make([]*peerEntry, 0, len(s.transports.peerHub.peers))
		for _, peer := range s.transports.peerHub.peers {
			peers = append(peers, peer)
		}
		s.transports.peerHub.mu.RUnlock()

		for _, peer := range peers {
			peer.mu.RLock()
			if !peer.caps.selfLoop {
				var targets []kongproto.WOLTarget
				var hostname string
				label := strings.TrimSpace(peer.label)
				if label == "" {
					label = strings.TrimSpace(peer.record.Label)
				}
				if peer.caps.card != nil {
					targets = peer.caps.card.WOLTargets
					hostname = peer.caps.card.Capabilities.Hostname
					if label == "" {
						label = strings.TrimSpace(peer.caps.card.Label)
					}
				} else if peer.record.Card != nil {
					targets = peer.record.Card.WOLTargets
					hostname = peer.record.Card.Capabilities.Hostname
				}
				consider(peer.record.ID, peer.hostID, label, hostname, targets)
			}
			peer.mu.RUnlock()
		}
	}

	if s.transports.hosts != nil {
		if out, err := s.transports.hosts.list(false); err == nil {
			for _, rec := range out.Hosts {
				var targets []kongproto.WOLTarget
				var hostname string
				if rec.Card != nil {
					targets = rec.Card.WOLTargets
					hostname = rec.Card.Capabilities.Hostname
				}
				consider(rec.ID, rec.HostID, rec.Label, hostname, targets)
			}
		}
	}

	return best.node, best.score > 0
}

func matchWOLQueryScore(q, id, hostID, label, hostname string) int {
	trimmedID := strings.TrimSpace(id)
	trimmedHostID := strings.TrimSpace(hostID)
	trimmedLabel := strings.TrimSpace(label)
	trimmedHost := strings.TrimSpace(hostname)
	switch {
	case trimmedID != "" && trimmedID == q:
		return 100
	case trimmedHostID != "" && strings.EqualFold(trimmedHostID, q):
		return 95
	case trimmedID != "" && (strings.EqualFold(trimmedID, q) || strings.EqualFold(trimmedID, "host:"+q)):
		return 90
	case trimmedLabel != "" && trimmedLabel == q:
		return 80
	case trimmedLabel != "" && strings.EqualFold(trimmedLabel, q):
		return 75
	case trimmedHost != "" && strings.EqualFold(trimmedHost, q):
		return 65
	default:
		return 0
	}
}

func mergeWOLTargets(primary, secondary []kongproto.WOLTarget) []kongproto.WOLTarget {
	out := make([]kongproto.WOLTarget, 0, len(primary)+len(secondary))
	seen := make(map[string]struct{}, len(primary)+len(secondary))
	appendList := func(list []kongproto.WOLTarget) {
		for _, t := range list {
			mac := strings.ToLower(strings.TrimSpace(t.MAC))
			bcast := strings.TrimSpace(t.Broadcast)
			if mac == "" || bcast == "" {
				continue
			}
			key := mac + "|" + bcast
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, kongproto.WOLTarget{
				MAC:       mac,
				Broadcast: bcast,
				Interface: strings.TrimSpace(t.Interface),
			})
		}
	}
	appendList(primary)
	appendList(secondary)
	return out
}

func directedBroadcastSet(targets []kongproto.WOLTarget) map[string]struct{} {
	set := make(map[string]struct{})
	for _, t := range targets {
		bcast := normalizeDirectedBroadcastIPv4(t.Broadcast)
		if bcast != "" {
			set[bcast] = struct{}{}
		}
	}
	return set
}

func normalizeDirectedBroadcastIPv4(raw string) string {
	ip := net.ParseIP(strings.TrimSpace(raw)).To4()
	if ip == nil || ip.Equal(net.IPv4bcast) || ip.IsUnspecified() || ip.IsLoopback() {
		return ""
	}
	return ip.String()
}

func matchingSameSubnetWOLTargets(localTargets, targetTargets []kongproto.WOLTarget) []kongproto.WOLTarget {
	localBcasts := directedBroadcastSet(localTargets)
	if len(localBcasts) == 0 {
		return nil
	}
	var matched []kongproto.WOLTarget
	for _, t := range targetTargets {
		bcast := normalizeDirectedBroadcastIPv4(t.Broadcast)
		if bcast == "" {
			continue
		}
		if _, ok := localBcasts[bcast]; ok {
			matched = append(matched, kongproto.WOLTarget{
				MAC:       strings.ToLower(strings.TrimSpace(t.MAC)),
				Broadcast: bcast,
				Interface: strings.TrimSpace(t.Interface),
			})
		}
	}
	return matched
}

func broadcastWOLTargets(
	ctx context.Context,
	sendFn wolSendPacketFunc,
	targetID, targetLabel string,
	matched []kongproto.WOLTarget,
) (meshWOLWakeResult, *kongproto.APIError) {
	type sendAttempt struct {
		mac  string
		addr string
		pkt  []byte
	}
	var attempts []sendAttempt
	seenAttempt := make(map[string]struct{})
	macSeen := make(map[string]struct{})
	bcastSeen := make(map[string]struct{})
	var macs []string
	var broadcasts []string

	for _, t := range matched {
		macBytes, err := parseWOLMAC(t.MAC)
		if err != nil {
			continue
		}
		macStr := macBytes.String()
		pkt := buildMagicPacket(macBytes)
		dests := []string{
			net.JoinHostPort(net.IPv4bcast.String(), fmt.Sprint(wolUDPPort)),
			net.JoinHostPort(t.Broadcast, fmt.Sprint(wolUDPPort)),
		}
		for _, dst := range dests {
			key := macStr + "|" + dst
			if _, ok := seenAttempt[key]; ok {
				continue
			}
			seenAttempt[key] = struct{}{}
			attempts = append(attempts, sendAttempt{mac: macStr, addr: dst, pkt: pkt})
		}
		if _, ok := macSeen[macStr]; !ok {
			macSeen[macStr] = struct{}{}
			macs = append(macs, macStr)
		}
	}

	if len(attempts) == 0 {
		return meshWOLWakeResult{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, fmt.Sprintf("mesh node %q has no valid wake-on-lan MAC targets", targetLabel))
	}

	sent := 0
	var firstErr error
	for _, a := range attempts {
		if err := sendFn(ctx, a.addr, a.pkt); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		sent++
		if _, ok := bcastSeen[a.addr]; !ok {
			bcastSeen[a.addr] = struct{}{}
			broadcasts = append(broadcasts, a.addr)
		}
	}
	if sent == 0 {
		return meshWOLWakeResult{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, fmt.Sprintf("wake-on-lan broadcast failed: %v", firstErr))
	}
	sort.Strings(macs)
	sort.Strings(broadcasts)
	return meshWOLWakeResult{
		OK:           true,
		TargetNodeID: targetID,
		TargetLabel:  targetLabel,
		PacketsSent:  sent,
		MACs:         macs,
		Broadcasts:   broadcasts,
	}, nil
}

func (s *Server) relayWOLWakeViaPeerHub(
	ctx context.Context,
	resolved resolvedWOLNode,
	targetID, targetLabel string,
	targets []kongproto.WOLTarget,
) (meshWOLWakeResult, *kongproto.APIError) {
	if s.transports.peerHub == nil {
		return meshWOLWakeResult{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("no online mesh peer shares an IPv4 subnet with %q", targetLabel))
	}
	targetBcasts := directedBroadcastSet(targets)
	if len(targetBcasts) == 0 {
		return meshWOLWakeResult{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, fmt.Sprintf("mesh node %q has no subnet broadcast wake targets", targetLabel))
	}

	type helperPeer struct {
		id     string
		label  string
		client *kongrpc.Client
	}
	var helpers []helperPeer

	s.transports.peerHub.mu.RLock()
	for _, peer := range s.transports.peerHub.peers {
		peer.mu.RLock()
		online := peer.online && peer.client != nil && !peer.caps.selfLoop
		cli := peer.client
		recID := peer.record.ID
		hostID := peer.hostID
		label := peer.label
		var peerTargets []kongproto.WOLTarget
		if peer.caps.card != nil {
			peerTargets = peer.caps.card.WOLTargets
		} else if peer.record.Card != nil {
			peerTargets = peer.record.Card.WOLTargets
		}
		peer.mu.RUnlock()

		if !online || cli == nil {
			continue
		}
		if isSameWOLTargetNode(resolved, recID, hostID) {
			continue
		}
		if len(matchingSameSubnetWOLTargets(peerTargets, targets)) == 0 {
			continue
		}
		helpers = append(helpers, helperPeer{
			id:     recID,
			label:  firstNonEmptyTrimmed(label, recID),
			client: cli,
		})
	}
	s.transports.peerHub.mu.RUnlock()

	if len(helpers) == 0 {
		return meshWOLWakeResult{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("no online mesh peer shares an IPv4 subnet with %q", targetLabel))
	}
	sort.Slice(helpers, func(i, j int) bool { return helpers[i].id < helpers[j].id })

	relayReq := meshWOLWakeInput{
		NodeID:     targetID,
		Label:      targetLabel,
		WOLTargets: targets,
		Relay:      true,
	}
	var lastErr error
	for _, helper := range helpers {
		relayCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		var out meshWOLWakeResult
		_, err := helper.client.Call(relayCtx, "mesh.wol.wake", relayReq, &out)
		cancel()
		if err == nil {
			out.RelayedVia = helper.id
			return out, nil
		}
		lastErr = err
	}
	var apiErr *kongproto.APIError
	if errors.As(lastErr, &apiErr) {
		return meshWOLWakeResult{}, apiErr
	}
	return meshWOLWakeResult{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, fmt.Sprintf("relayed wake-on-lan failed: %v", lastErr))
}

func isSameWOLTargetNode(resolved resolvedWOLNode, recID, hostID string) bool {
	if resolved.ID != "" && recID != "" && strings.EqualFold(resolved.ID, recID) {
		return true
	}
	if resolved.HostID != "" && hostID != "" && strings.EqualFold(resolved.HostID, hostID) {
		return true
	}
	return false
}

func parseWOLMAC(raw string) (net.HardwareAddr, error) {
	mac, err := net.ParseMAC(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if len(mac) != 6 {
		return nil, fmt.Errorf("expected 6-byte MAC address, got %d bytes", len(mac))
	}
	allZero := true
	for _, b := range mac {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return nil, errors.New("all-zero MAC address")
	}
	return mac, nil
}

func buildMagicPacket(mac net.HardwareAddr) []byte {
	pkt := make([]byte, wolMagicPacketLen)
	for i := 0; i < 6; i++ {
		pkt[i] = 0xff
	}
	for i := 0; i < 16; i++ {
		copy(pkt[6+i*6:12+i*6], mac)
	}
	return pkt
}

func sendWOLMagicPacketUDP(ctx context.Context, addr string, packet []byte) error {
	raddr, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return err
	}
	conn, err := net.DialUDP("udp4", nil, raddr)
	if err != nil {
		return err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(dl)
	} else {
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	}
	n, err := conn.Write(packet)
	if err != nil {
		return err
	}
	if n != len(packet) {
		return fmt.Errorf("short WOL UDP write: %d/%d", n, len(packet))
	}
	return nil
}

func firstNonEmptyTrimmed(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
