package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/termsvc"
	"kong/internal/usagesvc"
)

const localServerID = "local"

func normalizeServerID(id string) string {
	s := strings.TrimSpace(id)
	if s == "" || strings.EqualFold(s, localServerID) {
		return localServerID
	}
	return s
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// qualifyServerEntityID namespaces remote project/session/terminal IDs as `@<serverID>/<rawID>`
// while keeping `"local"` (ingress) IDs unprefixed.
func qualifyServerEntityID(serverID, rawID string) string {
	sid := normalizeServerID(serverID)
	rid := strings.TrimSpace(rawID)
	if rid == "" || sid == localServerID {
		return rid
	}
	prefix := "@" + sid + "/"
	if strings.HasPrefix(rid, prefix) {
		return rid
	}
	if existingSID, inner := splitServerEntityID(rid); existingSID != localServerID && inner != "" {
		return "@" + sid + "/" + inner
	}
	return prefix + rid
}

// splitServerEntityID splits `@<serverID>/<rawID>` into `(serverID, rawID)`.
func splitServerEntityID(qualified string) (serverID, rawID string) {
	s := strings.TrimSpace(qualified)
	if !strings.HasPrefix(s, "@") {
		return localServerID, s
	}
	slash := strings.IndexByte(s, '/')
	if slash <= 1 || slash >= len(s)-1 {
		return localServerID, s
	}
	return normalizeServerID(s[1:slash]), s[slash+1:]
}

func serverIDForBlock(blk *UIBlock) string {
	if blk == nil {
		return localServerID
	}
	if sid := normalizeServerID(blk.ServerID); sid != localServerID {
		return sid
	}
	for _, candidate := range []string{blk.SessionID, blk.AgentSessionID, blk.ProjectID, blk.TerminalID} {
		if sid, _ := splitServerEntityID(candidate); sid != localServerID {
			return sid
		}
	}
	return localServerID
}

func endpointHostname(ep string) string {
	u, err := url.Parse(strings.TrimSpace(ep))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
}

func tailnetDomainSuffix(dnsName string) string {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(dnsName)), ".")
	dot := strings.IndexByte(d, '.')
	if dot <= 0 || dot >= len(d)-1 {
		return ""
	}
	suffix := d[dot+1:]
	if !strings.Contains(suffix, ".") {
		return ""
	}
	return suffix
}

func isTailscalePrincipal(you *kongd.Principal) bool {
	if you == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(you.Transport)) {
	case "tsnet", "tailnet", "tailnet-serve":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(you.Path)) {
	case "tailscale", "tailnet", "tailnet-serve":
		return true
	}
	if strings.EqualFold(strings.TrimSpace(you.Admission), kongd.AdmissionTailscale) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(you.Kind)) {
	case "tailscale_owner", "tailscale_identified":
		return true
	}
	return false
}

func classifyEndpointTransport(ep string) string {
	return kongd.TransportForEndpoint(ep)
}

func classifyEndpointTransportWithNetwork(ep string, localNet kongd.NetworkStatus) string {
	base := classifyEndpointTransport(ep)
	if base != "https" {
		return base
	}
	host := endpointHostname(ep)
	if host == "" {
		return base
	}
	if suffix := tailnetDomainSuffix(localNet.DNSName); suffix != "" && strings.HasSuffix(host, "."+suffix) && len(host) > len(suffix)+1 {
		return "tailscale"
	}
	if addrHost := endpointHostname(localNet.Address); addrHost != "" {
		if suffix := tailnetDomainSuffix(addrHost); suffix != "" && strings.HasSuffix(host, "."+suffix) && len(host) > len(suffix)+1 {
			return "tailscale"
		}
	}
	return base
}

func classifyConnectedTransport(ep string, status kongd.ServerStatus) string {
	if status.You != nil {
		switch status.You.Transport {
		case "relay":
			return "relay"
		case "p2p":
			return "p2p"
		}
	}
	base := classifyEndpointTransport(ep)
	if base != "https" {
		return base
	}
	if isTailscalePrincipal(status.You) {
		return "tailscale"
	}
	epHost := endpointHostname(ep)
	if epHost != "" {
		if remoteDNS := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(status.Network.DNSName)), "."); remoteDNS != "" && epHost == remoteDNS {
			return "tailscale"
		}
		if addrHost := endpointHostname(status.Network.Address); addrHost != "" && epHost == addrHost {
			return "tailscale"
		}
	}
	return base
}

func (a *app) hostTransportKind(rec kongd.HostRecord, conn serverConnState) string {
	if conn.connected {
		if conn.transportKind == "relay" || conn.transportKind == "p2p" || conn.transportKind == "ssh" || conn.transportKind == "tailscale" || conn.transportKind == "lan" {
			return conn.transportKind
		}
		ep := conn.activeEndpoint
		if ep == "" && len(rec.Endpoints) > 0 {
			ep = rec.Endpoints[0]
		}
		if ep != "" {
			return classifyConnectedTransport(ep, conn.status)
		}
	}
	tk := conn.transportKind
	if tk == "" && len(rec.Endpoints) > 0 {
		return classifyEndpointTransportWithNetwork(rec.Endpoints[0], a.server.status.Network)
	}
	if tk == "https" && len(rec.Endpoints) > 0 {
		if upgraded := classifyEndpointTransportWithNetwork(rec.Endpoints[0], a.server.status.Network); upgraded == "tailscale" {
			return upgraded
		}
	}
	return tk
}

func isInsecureRemoteEndpoint(ep string) bool {
	e := strings.TrimSpace(ep)
	switch {
	case strings.HasPrefix(e, "unix://"), strings.HasPrefix(e, "ssh://"), strings.HasPrefix(e, "https://"), strings.HasPrefix(e, "wss://"), strings.HasPrefix(e, "p2p://"), strings.HasPrefix(e, "relay://"):
		return false
	case strings.HasPrefix(e, "tcp://"):
		hostPort := strings.TrimPrefix(e, "tcp://")
		host, _, err := net.SplitHostPort(hostPort)
		if err != nil {
			host = hostPort
		}
		return !isLoopbackHost(host)
	case strings.HasPrefix(e, "http://"), strings.HasPrefix(e, "ws://"):
		u, err := url.Parse(e)
		if err != nil {
			return true
		}
		return !isLoopbackHost(u.Hostname())
	default:
		return false
	}
}

func isLoopbackHost(host string) bool {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func truncateDiagError(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "…"
}

func dialableEndpoints(endpoints []string) []string {
	out := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		trimmed := strings.TrimSpace(ep)
		if trimmed == "" {
			continue
		}
		if !platformDesktop && strings.HasPrefix(trimmed, "ssh://") {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func dialableEndpointsForHost(rec kongd.HostRecord) []string {
	return dialableEndpoints(rec.Endpoints)
}

func buildInitialRouteStates(endpoints []string, localNet kongd.NetworkStatus) []endpointRouteState {
	routes := make([]endpointRouteState, 0, len(endpoints))
	for _, ep := range endpoints {
		trimmed := strings.TrimSpace(ep)
		if trimmed == "" {
			continue
		}
		routes = append(routes, endpointRouteState{
			Endpoint:  trimmed,
			Transport: classifyEndpointTransportWithNetwork(trimmed, localNet),
		})
	}
	return routes
}

type endpointRouteState struct {
	Endpoint      string
	Transport     string
	IrohPathKind  string
	Active        bool
	Probing       bool
	RTTMs         int64
	LastErr       string
	SkippedReason string
	CheckedAt     time.Time
}

// serverConnState is the client's read-only view of one peer mesh node reported
// by the single active ingress Kong Server's PeerHub. The client never opens
// direct 1-to-N connections to peer nodes.
type serverConnState struct {
	record                   kongd.HostRecord
	client                   *kongd.Client // unused in single-gateway mode (retained nil except in unit tests)
	connecting               bool
	connected                bool
	installing               bool
	authFailed               bool
	authErr                  string
	channelStatuses          []kongd.ChannelStatus
	activeEndpoint           string
	routes                   []endpointRouteState
	transportKind            string
	irohPathKind             string
	rttMs                    int64
	pinging                  bool
	pingErr                  string
	status                   kongd.ServerStatus
	agentIndex               agentsvc.IndexSnapshot
	daemonStatus             agentsvc.DaemonStatus
	daemonLoaded             bool
	daemonLoading            bool
	daemonUpdatedAt          time.Time
	antigravityStatus        agentsvc.AntigravityStatus
	antigravityLoaded        bool
	antigravityLoading       bool
	antigravityUpdatedAt     time.Time
	antigravityAutoRefreshed bool
	claudeStatus             agentsvc.ClaudeStatus
	claudeLoaded             bool
	claudeUpdatedAt          time.Time
	terminals                []termsvc.SessionInfo
	lastErr                  string
	disconnectCount          int
	lastDisconnectReason     string
	gen                      uint64
}

type remoteHostStore interface {
	PutHost(context.Context, kongd.HostRecord) (kongd.HostsPutOutput, error)
	ListHosts(context.Context) (kongd.HostsListOutput, error)
	RemoveHost(context.Context, string, string) (kongd.HostsRemoveOutput, error)
	PairHost(context.Context, kongd.HostsPairInput) (kongd.HostsPutOutput, error)
	DiscoverHosts(context.Context) (kongd.HostsDiscoverOutput, error)
}

func (a *app) remoteHostsSnapshot() []kongd.HostRecord {
	ingressHostID := strings.TrimSpace(a.server.status.HostID)
	if gw := a.gateway(); gw != nil && ingressHostID == "" {
		ingressHostID = strings.TrimSpace(gw.HostID())
	}
	isSelfHost := func(id, hostID string) bool {
		if ingressHostID == "" {
			return false
		}
		return strings.EqualFold(strings.TrimSpace(id), ingressHostID) ||
			(hostID != "" && strings.EqualFold(strings.TrimSpace(hostID), ingressHostID))
	}

	a.gw.mu.RLock()
	out := make([]kongd.HostRecord, 0, len(a.gw.hosts)+len(a.gw.nodes))
	seen := make(map[string]bool, len(a.gw.hosts)+len(a.gw.nodes))
	for _, h := range a.gw.hosts {
		if isSelfHost(h.ID, h.HostID) {
			continue
		}
		out = append(out, h)
		seen[h.ID] = true
		if h.HostID != "" {
			seen[h.HostID] = true
		}
	}
	// Include multi-hop mesh nodes (e.g. SSH-only Linux nodes behind ingress)
	// advertised by PeerHub so every client sees the full mesh uniformly.
	for id, st := range a.gw.nodes {
		if st == nil || !st.inMesh || st.Summary.IsIngress || isSelfHost(id, st.Summary.HostID) || seen[id] || (st.Summary.HostID != "" && seen[st.Summary.HostID]) {
			continue
		}
		seen[id] = true
		out = append(out, kongd.HostRecord{
			ID:     id,
			HostID: st.Summary.HostID,
			Label:  st.Summary.Label,
		})
	}
	a.gw.mu.RUnlock()
	return out
}

func (a *app) hasRemoteHosts() bool {
	return len(a.remoteHostsSnapshot()) > 0
}

func (a *app) remoteConnSnapshot(serverID string) (serverConnState, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return serverConnState{
			record: kongd.HostRecord{
				ID:    localServerID,
				Label: "Local",
			},
			client:         a.activeKongdClient(),
			connecting:     a.server.connecting,
			connected:      a.hasControlBackendFor(localServerID),
			activeEndpoint: a.server.status.Endpoint,
			transportKind:  "local",
			status:         a.server.status,
			lastErr:        a.server.lastErr,
		}, true
	}
	a.gw.mu.RLock()
	st, ok := a.gw.nodes[sid]
	var cp serverConnState
	if ok && st != nil {
		cp = st.serverConnState
		cp.routes = slices.Clone(st.routes)
		cp.channelStatuses = slices.Clone(st.channelStatuses)
		if st.inMesh {
			if cp.record.ID == "" {
				cp.record.ID = st.Summary.ID
			}
			if cp.record.HostID == "" {
				cp.record.HostID = st.Summary.HostID
			}
			if cp.record.Label == "" {
				cp.record.Label = st.Summary.Label
			}
		}
	}
	a.gw.mu.RUnlock()
	if ok && st != nil {
		return cp, true
	}
	return serverConnState{}, false
}

func displayHostLabel(label string) string {
	label = strings.TrimSpace(label)
	const prefix = "kong-"
	if len(label) > len(prefix) && strings.EqualFold(label[:len(prefix)], prefix) {
		if trimmed := strings.TrimSpace(label[len(prefix):]); trimmed != "" {
			return trimmed
		}
	}
	return label
}

func (a *app) serverLabel(serverID string) string {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		if !a.isDesktopPlatform() {
			if lbl := a.ingressGatewayDisplayLabel(); lbl != "" {
				return lbl
			}
		}
		return a.localDeviceName()
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if node := a.gw.nodes[sid]; node != nil {
		if strings.TrimSpace(node.Summary.Label) != "" {
			return displayHostLabel(node.Summary.Label)
		}
		if strings.TrimSpace(node.record.Label) != "" {
			return displayHostLabel(node.record.Label)
		}
	}
	for _, h := range a.gw.hosts {
		if h.ID == sid && strings.TrimSpace(h.Label) != "" {
			return displayHostLabel(h.Label)
		}
	}
	return sid
}

// serverClientFor returns the active ingress *kongd.Client when targeting the
// ingress node (or any test-injected peer client in legacy fixtures). Cross-node
// RPCs should prefer `a.callServerNode(ctx, sid, method, params, out)`.
func (a *app) serverClientFor(serverID string) *kongd.Client {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		if cli := a.activeKongdClient(); cli != nil && (a.server.connected || cli.Connected()) {
			return cli
		}
		return nil
	}
	a.gw.mu.RLock()
	st := a.gw.nodes[sid]
	var cli *kongd.Client
	if st != nil && st.connected && st.client != nil {
		cli = st.client
	}
	a.gw.mu.RUnlock()
	return cli
}

func (a *app) isSameLocalHost(serverID string) bool {
	if !platformDesktop {
		return false
	}
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.gw.mu.RLock()
		route := strings.ToLower(strings.TrimSpace(a.gw.activeGatewayRoute))
		gwID := strings.TrimSpace(a.gw.activeGatewayID)
		a.gw.mu.RUnlock()
		if route != "" && route != "local" && route != "unix" && route != "loopback" {
			return false
		}
		if gwID != "" && !strings.EqualFold(gwID, localServerID) && !strings.EqualFold(gwID, "self") && route != "local" && route != "unix" {
			return false
		}
		return true
	}
	localHID := strings.TrimSpace(a.server.status.HostID)
	if localHID == "" {
		return false
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if node := a.gw.nodes[sid]; node != nil {
		if strings.EqualFold(strings.TrimSpace(node.Summary.HostID), localHID) ||
			strings.EqualFold(strings.TrimSpace(node.record.HostID), localHID) ||
			strings.EqualFold(strings.TrimSpace(node.status.HostID), localHID) {
			return true
		}
	}
	return false
}

func (a *app) targetNodeCapabilities(serverID string) kongd.NodeCapabilities {
	if a == nil {
		return kongd.NodeCapabilities{}
	}
	sid := normalizeServerID(serverID)
	a.gw.mu.RLock()
	if sid == localServerID {
		for _, st := range a.gw.nodes {
			if st != nil && st.Summary.IsIngress && st.Summary.Capabilities != nil {
				caps := *st.Summary.Capabilities
				a.gw.mu.RUnlock()
				return caps
			}
		}
	} else if st := a.gw.nodes[sid]; st != nil && st.Summary.Capabilities != nil {
		caps := *st.Summary.Capabilities
		a.gw.mu.RUnlock()
		return caps
	}
	a.gw.mu.RUnlock()

	if sid == localServerID {
		if a.server.status.Capabilities != nil {
			return *a.server.status.Capabilities
		}
		if a.isDesktopPlatform() {
			return kongd.NodeCapabilities{
				OS:                         runtime.GOOS,
				Arch:                       runtime.GOARCH,
				SupportsSSHOutbound:        true,
				SupportsTailscale:          true,
				SupportsRemoteDesktop:      runtime.GOOS == "darwin",
				SupportsResourceProtection: true,
				SupportsKongCLI:            true,
				SupportsCreationMode:       true,
			}
		}
		return kongd.NodeCapabilities{}
	}

	if conn, ok := a.remoteConnSnapshot(sid); ok && conn.status.Capabilities != nil {
		return *conn.status.Capabilities
	}
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.ID == sid && rec.Card != nil {
			return rec.Card.Capabilities
		}
	}
	return kongd.NodeCapabilities{}
}

func (a *app) targetSupportsSSHOutbound(serverID string) bool {
	return a.targetNodeCapabilities(serverID).SupportsSSHOutbound
}

func (a *app) targetSupportsTailscale(serverID string) bool {
	return a.targetNodeCapabilities(serverID).SupportsTailscale
}

func (a *app) targetSupportsRemoteDesktop(serverID string) bool {
	caps := a.targetNodeCapabilities(serverID)
	return caps.SupportsRemoteDesktop || caps.RemoteDesktopEnabled
}

func (a *app) targetSupportsResourceProtection(serverID string) bool {
	return a.targetNodeCapabilities(serverID).SupportsResourceProtection
}

func (a *app) targetSupportsKongCLI(serverID string) bool {
	return a.targetNodeCapabilities(serverID).SupportsKongCLI
}

func (a *app) targetSupportsCreationMode(serverID string) bool {
	return a.targetNodeCapabilities(serverID).SupportsCreationMode
}

// canOpenInLocalHostShell reports whether serverID resides on this desktop OS
// so host-only shell actions (Reveal in Finder, Open in External App, local shell binary lookup)
// are offered only when the path belongs to the machine running this UI process.
func (a *app) canOpenInLocalHostShell(serverID string) bool {
	return a != nil && a.isDesktopPlatform() && a.isSameLocalHost(serverID)
}

// usesGatewayFS reports whether file/git/media operations for serverID route
// through GatewayClient (`fs.*` / `/api/fs/*`). In live runtime (desktop and mobile)
// and any connected test gateway, this is ALWAYS true so desktop and mobile share one
// identical GatewayClient data path; it falls back to false only in pure-UI widget
// tests constructed with no gateway at all.
func (a *app) usesGatewayFS(serverID string) bool {
	if a == nil {
		return false
	}
	if a.hasControlBackendFor(serverID) {
		return true
	}
	return !a.canOpenInLocalHostShell(serverID)
}

func isGenericClientLabel(label string) bool {
	l := strings.ToLower(strings.TrimSpace(label))
	return l == "" || l == "kong" || l == "localhost"
}

func (a *app) localDeviceName() string {
	if a != nil {
		if hl := displayHostLabel(a.server.status.HostLabel); !isGenericClientLabel(hl) {
			return hl
		}
		if hn := displayHostLabel(a.server.status.Settings.Hostname); !isGenericClientLabel(hn) {
			return hn
		}
		if pref := displayHostLabel(a.prefs.Server.ClientLabel); !isGenericClientLabel(pref) {
			return pref
		}
	}
	if hn, err := os.Hostname(); err == nil {
		hn = strings.TrimSuffix(strings.TrimSpace(hn), ".local")
		if hn != "" && !isGenericClientLabel(hn) {
			return hn
		}
	}
	if runtime.GOOS == "darwin" {
		return "Mac"
	}
	return "Local"
}

func (a *app) remoteClientLabel() string {
	if a != nil {
		if pref := strings.TrimSpace(a.prefs.Server.ClientLabel); !isGenericClientLabel(pref) {
			return pref
		}
	}
	return a.localDeviceName()
}

func (a *app) runHubUIUpdate(fn func()) {
	if a == nil || fn == nil {
		return
	}
	if a.runtimeReady {
		if a.uiDispatch.runOnMain != nil {
			a.uiDispatch.runOnMain(fn)
			return
		}
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

func (a *app) syncRemoteHostsFromLocalServer() {
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongd.HostsListOutput
		if _, err := a.callServerNode(ctx, localServerID, "hosts.list", nil, &out); err == nil {
			a.postHubUIUpdate(func() {
				a.applyHostsListOutput(out)
			})
		}
		var meshOut kongd.MeshNodesListOutput
		if _, err := a.callServerNode(ctx, localServerID, "mesh.nodes.list", nil, &meshOut); err == nil && len(meshOut.Nodes) > 0 {
			a.postHubUIUpdate(func() {
				a.applyMeshNodesSnapshot(meshOut.Nodes)
				a.invalidateAllWindows()
			})
		}
	}()
}

func (a *app) applyHostsListOutput(out kongd.HostsListOutput) {
	a.gw.mu.Lock()
	// Preserve cached secrets (Token, RelayURL) when an incoming hosts_changed
	// broadcast redacts them so direct Remote Desktop dials keep working.
	prevByID := make(map[string]kongd.HostRecord, len(a.gw.hosts))
	prevByHostID := make(map[string]kongd.HostRecord, len(a.gw.hosts))
	for _, prev := range a.gw.hosts {
		if id := strings.ToLower(strings.TrimSpace(prev.ID)); id != "" {
			prevByID[id] = prev
		}
		if hid := strings.ToLower(strings.TrimSpace(prev.HostID)); hid != "" {
			prevByHostID[hid] = prev
		}
	}
	merged := slices.Clone(out.Hosts)
	for i := range merged {
		h := &merged[i]
		prev, ok := prevByID[strings.ToLower(strings.TrimSpace(h.ID))]
		if !ok && strings.TrimSpace(h.HostID) != "" {
			prev, ok = prevByHostID[strings.ToLower(strings.TrimSpace(h.HostID))]
		}
		if ok {
			if strings.TrimSpace(h.Token) == "" && strings.TrimSpace(prev.Token) != "" {
				h.Token = prev.Token
			}
			if strings.TrimSpace(h.RelayURL) == "" && strings.TrimSpace(prev.RelayURL) != "" {
				h.RelayURL = prev.RelayURL
			}
		}
	}
	a.gw.hosts = merged
	a.gw.hostsHash = out.Hash
	a.gw.hostsDiags = slices.Clone(out.Diagnostics)
	if a.gw.nodes == nil {
		a.gw.nodes = make(map[string]*meshNodeState, len(merged))
	}
	keep := make(map[string]bool, len(merged))
	for _, h := range merged {
		keep[h.ID] = true
		st := a.ensureGatewayNodeLocked(h.ID)
		st.record = h
		st.routes = buildInitialRouteStates(h.Endpoints, a.server.status.Network)
		if h.Disabled {
			st.connected = false
			st.connecting = false
		}
	}
	for id, st := range a.gw.nodes {
		if !keep[id] && (st == nil || !st.inMesh) {
			delete(a.gw.nodes, id)
		}
	}
	a.gw.mu.Unlock()

	if a.agent.machineFilterID != "" && !a.hasRemoteHosts() {
		a.agent.machineFilterID = ""
		a.agent.machineFilterPicking = false
	}

	a.rebuildMergedAgentIndex()
	a.invalidateAllWindows()
}

// Refresh and reconcile mesh peer connections through the single active ingress server.
func (a *app) retryRemoteHostAsync(_ string) {
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongd.MeshNodesListOutput
		if _, err := a.callServerNode(ctx, localServerID, "mesh.peers.reconcile", nil, &out); err == nil && len(out.Nodes) > 0 {
			a.postHubUIUpdate(func() {
				a.applyMeshNodesSnapshot(out.Nodes)
				a.invalidateAllWindows()
			})
			return
		}
		a.postHubUIUpdate(func() {
			a.syncRemoteHostsFromLocalServer()
		})
	}()
}

func (a *app) connectRemoteHostAsync(serverID string) {
	a.retryRemoteHostAsync(serverID)
}

func (a *app) wakeIdleRemoteHostConnect(serverID string) {
	a.retryRemoteHostAsync(serverID)
}

func (a *app) shutdownRemoteHub() {
	a.gw.mu.Lock()
	for _, st := range a.gw.nodes {
		if st != nil && !st.Summary.IsIngress {
			st.connected = false
			st.connecting = false
		}
	}
	a.gw.mu.Unlock()
}

func (a *app) notifyNetworkPathChanged() {
	if a == nil || a.allowQuit {
		return
	}
	a.gw.mu.RLock()
	mc := a.gw.mobileConnector
	a.gw.mu.RUnlock()
	if notifier, ok := mc.(interface{ NotifyNetworkChanged() }); ok && notifier != nil {
		notifier.NotifyNetworkChanged()
	}
	a.syncRemoteHostsFromLocalServer()
}

func (a *app) pingRemoteHost(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID || !a.hasControlBackendFor(sid) {
		return
	}
	a.gw.mu.Lock()
	if st := a.gw.nodes[sid]; st != nil {
		st.pinging = true
		st.pingErr = ""
	}
	a.gw.mu.Unlock()
	a.invalidateAllWindows()

	go func() {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var stResp kongd.ServerStatus
		_, err := a.callServerNode(ctx, sid, "server.status", nil, &stResp)
		rtt := time.Since(start).Milliseconds()
		a.postHubUIUpdate(func() {
			a.gw.mu.Lock()
			if st := a.gw.nodes[sid]; st != nil {
				st.pinging = false
				if err != nil {
					st.pingErr = err.Error()
				} else {
					st.pingErr = ""
					st.rttMs = rtt
					st.status = stResp
					st.connected = true
				}
			}
			a.gw.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) pingAllEndpointsAsync(serverID string) {
	a.pingRemoteHost(serverID)
}

func (a *app) pingSingleEndpointAsync(serverID string, _ int) {
	a.pingRemoteHost(serverID)
}

// handleMeshNodeEvent applies a peer-attributed event forwarded by the single
// ingress Kong Server's PeerHub (`ev.NodeID == serverID`).
func (a *app) handleMeshNodeEvent(serverID string, ev kongd.SequencedEvent) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	needRedraw := true
	switch ev.Type {
	case "agent_index_changed":
		var snap agentsvc.IndexSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			a.recordServerAgentIndex(sid, snap)
			if st := a.settings.remoteDevices[sid]; st != nil && len(snap.Profiles) > 0 {
				st.profiles = snap.Profiles
				st.profilesLoaded = true
			}
			a.syncAgentAttachments()
		}
	case "agent_index_delta":
		var delta agentsvc.IndexDelta
		if json.Unmarshal(ev.Data, &delta) == nil {
			qDelta := qualifyAgentIndexDelta(sid, delta)
			var applied, stale bool
			a.gw.mu.Lock()
			st := a.gw.nodes[sid]
			if st == nil {
				st = &meshNodeState{serverConnState: serverConnState{gen: 1, connected: true}}
				a.gw.nodes[sid] = st
			}
			if qDelta.Revision > 0 && qDelta.Revision <= st.agentIndex.Revision {
				stale = true
			} else if next, ok := agentsvc.ApplyIndexDelta(st.agentIndex, qDelta); ok {
				st.agentIndex = next
				applied = true
			}
			a.gw.mu.Unlock()
			switch {
			case stale:
				needRedraw = false
			case applied:
				a.rebuildMergedAgentIndex()
				a.syncAgentAttachments()
			default:
				needRedraw = false
				a.resyncAgentIndexAsync(sid)
			}
		}
	case "agent_title_event":
		var tev agentsvc.TitleEvent
		if json.Unmarshal(ev.Data, &tev) == nil {
			a.handleAgentTitleEvent(tev)
		}
	case "agent_scheduled_tasks_changed":
		needRedraw = a.handleScheduledTasksServerEvent(sid, ev.Data)
	case "device_state_changed":
		a.handleDeviceStateChangedEvent(sid, ev.Data)
	case "agent_session_event":
		var sev agentsvc.SessionEvent
		if json.Unmarshal(ev.Data, &sev) == nil {
			q := qualifyAgentSessionEvent(sid, sev)
			a.applyAgentSessionEvent(q)
			needRedraw = a.agentSessionEventRequiresRedraw(q)
		}
	case "agent_session_events_batch":
		var batch []agentsvc.SessionEvent
		if json.Unmarshal(ev.Data, &batch) == nil {
			needRedraw = false
			for _, sev := range batch {
				q := qualifyAgentSessionEvent(sid, sev)
				a.applyAgentSessionEvent(q)
				if a.agentSessionEventRequiresRedraw(q) {
					needRedraw = true
				}
			}
		}
	case "agent/swarmBoardDelta":
		var notif AgentSwarmBoardDeltaNotification
		if json.Unmarshal(ev.Data, &notif) == nil && notif.SessionID != "" {
			q := qualifyAgentSwarmDeltaNotification(sid, notif)
			a.applyAgentSwarmBoardDelta(q.SessionID, q.Delta)
		}
	case "worktree_setup_changed":
		var wEv struct {
			SessionID string                          `json:"session_id"`
			Snapshot  *agentsvc.WorktreeSetupSnapshot `json:"snapshot"`
		}
		if json.Unmarshal(ev.Data, &wEv) == nil && strings.TrimSpace(wEv.SessionID) != "" {
			a.setAgentWorktreeSetupSnapshot(qualifyServerEntityID(sid, wEv.SessionID), wEv.Snapshot)
		}
	case "terminal_index_changed":
		var payload struct {
			Terminals []termsvc.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(ev.Data, &payload) == nil {
			a.applyRemoteTerminalSessionIndex(sid, payload.Terminals)
		}
	case "terminal_event":
		var tev termsvc.Event
		if json.Unmarshal(ev.Data, &tev) == nil {
			tev.TerminalID = qualifyServerEntityID(sid, tev.TerminalID)
			a.handleTerminalEvent(tev)
		}
	case "usage_settings_changed":
		var st usagesvc.UsageSettings
		if json.Unmarshal(ev.Data, &st) == nil {
			a.applyUsageSettingsEvent(sid, st)
		}
	case "account_rate_limits_updated":
		var lim usagesvc.ProviderAccountLimits
		if json.Unmarshal(ev.Data, &lim) == nil {
			a.applyUsageRateLimitsEvent(sid, lim)
		}
	case "provider_status_changed":
		var snap agentsvc.ProviderStatusSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			a.applyProviderStatusSnapshot(sid, snap)
		}
	case "provider_binary_changed":
		var bin agentsvc.CodexBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			if bin.Driver != agentsvc.EngineCodex && bin.Driver != agentsvc.EngineAntigravity {
				a.mirrorRemoteExternalCLIBinary(sid, bin)
			}
		}
		needRedraw = a.handleRemoteDeviceSettingsEvent(sid, ev) || bin.Driver != ""
	case "extensions_changed":
		a.invalidateAgentSkillsForServer(sid)
		needRedraw = a.handleRemoteDeviceSettingsEvent(sid, ev)
	case "draft_changed":
		a.handleServerDraftChangedEvent(sid, ev.Data)
	case "session_overlay_updated":
		a.handleServerOverlayUpdatedEvent(sid, ev.Data)
	case "node_config_changed":
		var nc kongd.NodeConfig
		if json.Unmarshal(ev.Data, &nc) == nil {
			a.storeNodeConfig(sid, nc)
		}
	default:
		needRedraw = a.handleRemoteDeviceSettingsEvent(sid, ev)
	}
	if needRedraw {
		a.invalidateAllWindows()
	}
}

func qualifyAgentIndex(serverID string, snap agentsvc.IndexSnapshot) agentsvc.IndexSnapshot {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return snap
	}
	out := snap
	if len(snap.Projects) > 0 {
		out.Projects = make([]agentsvc.Project, len(snap.Projects))
		for i, p := range snap.Projects {
			p.ID = qualifyServerEntityID(sid, p.ID)
			out.Projects[i] = p
		}
	}
	if len(snap.Sessions) > 0 {
		out.Sessions = make([]agentsvc.Session, len(snap.Sessions))
		for i, s := range snap.Sessions {
			out.Sessions[i] = qualifyAgentSessionStruct(sid, s)
		}
	}
	if len(snap.ArchivedSessions) > 0 {
		out.ArchivedSessions = make([]agentsvc.Session, len(snap.ArchivedSessions))
		for i, s := range snap.ArchivedSessions {
			out.ArchivedSessions[i] = qualifyAgentSessionStruct(sid, s)
		}
	}
	return out
}

func qualifyAgentIndexDelta(serverID string, delta agentsvc.IndexDelta) agentsvc.IndexDelta {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return delta
	}
	out := delta
	if len(delta.Projects) > 0 {
		out.Projects = make([]agentsvc.Project, len(delta.Projects))
		for i, p := range delta.Projects {
			p.ID = qualifyServerEntityID(sid, p.ID)
			out.Projects[i] = p
		}
	}
	if len(delta.UpsertedSessions) > 0 {
		out.UpsertedSessions = make([]agentsvc.Session, len(delta.UpsertedSessions))
		for i, s := range delta.UpsertedSessions {
			out.UpsertedSessions[i] = qualifyAgentSessionStruct(sid, s)
		}
	}
	if len(delta.RemovedSessionIDs) > 0 {
		out.RemovedSessionIDs = make([]string, len(delta.RemovedSessionIDs))
		for i, id := range delta.RemovedSessionIDs {
			out.RemovedSessionIDs[i] = qualifyServerEntityID(sid, id)
		}
	}
	if len(delta.UpsertedArchivedSessions) > 0 {
		out.UpsertedArchivedSessions = make([]agentsvc.Session, len(delta.UpsertedArchivedSessions))
		for i, s := range delta.UpsertedArchivedSessions {
			out.UpsertedArchivedSessions[i] = qualifyAgentSessionStruct(sid, s)
		}
	}
	if len(delta.RemovedArchivedSessionIDs) > 0 {
		out.RemovedArchivedSessionIDs = make([]string, len(delta.RemovedArchivedSessionIDs))
		for i, id := range delta.RemovedArchivedSessionIDs {
			out.RemovedArchivedSessionIDs[i] = qualifyServerEntityID(sid, id)
		}
	}
	return out
}

func (a *app) resyncAgentIndexAsync(serverID string) {
	sid := normalizeServerID(serverID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var snap agentsvc.IndexSnapshot
		if _, err := a.callAgentRPC(ctx, sid, "agent.index.list", nil, &snap); err != nil {
			return
		}
		a.postHubUIUpdate(func() {
			if sid == localServerID {
				a.recordLocalAgentIndex(snap)
				a.pruneStaleBlockSessions()
				a.syncAgentAttachments()
			} else {
				a.recordServerAgentIndex(sid, snap)
			}
			a.invalidateAllWindows()
		})
	}()
}

func qualifyAgentSessionStruct(sid string, s agentsvc.Session) agentsvc.Session {
	if sid == localServerID {
		return s
	}
	s.ID = qualifyServerEntityID(sid, s.ID)
	s.ProjectID = qualifyServerEntityID(sid, s.ProjectID)
	if s.Lineage.ForkedFromID != "" {
		s.Lineage.ForkedFromID = qualifyServerEntityID(sid, s.Lineage.ForkedFromID)
	}
	if s.Lineage.ParentSessionID != "" {
		s.Lineage.ParentSessionID = qualifyServerEntityID(sid, s.Lineage.ParentSessionID)
	}
	if s.SideChat != nil && s.SideChat.MergeBackSourceSessionID != "" {
		sc := s.SideChat.Clone()
		sc.MergeBackSourceSessionID = qualifyServerEntityID(sid, sc.MergeBackSourceSessionID)
		s.SideChat = sc
	}
	return s
}

func qualifyAgentSessionEvent(serverID string, ev agentsvc.SessionEvent) agentsvc.SessionEvent {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return ev
	}
	ev.SessionID = qualifyServerEntityID(sid, ev.SessionID)
	if ev.Request != nil {
		reqCopy := *ev.Request
		if reqCopy.SessionID != "" {
			reqCopy.SessionID = qualifyServerEntityID(sid, reqCopy.SessionID)
		}
		if reqCopy.SubagentSessionID != "" {
			reqCopy.SubagentSessionID = qualifyServerEntityID(sid, reqCopy.SubagentSessionID)
		}
		ev.Request = &reqCopy
	}
	if ev.Item != nil && len(ev.Item.Subagents) > 0 {
		itemCopy := *ev.Item
		itemCopy.Subagents = slices.Clone(itemCopy.Subagents)
		for i := range itemCopy.Subagents {
			if itemCopy.Subagents[i].SessionID != "" {
				itemCopy.Subagents[i].SessionID = qualifyServerEntityID(sid, itemCopy.Subagents[i].SessionID)
			}
		}
		ev.Item = &itemCopy
	}
	if len(ev.TurnItems) > 0 {
		itemsCopy := slices.Clone(ev.TurnItems)
		for i := range itemsCopy {
			if len(itemsCopy[i].Subagents) > 0 {
				subs := slices.Clone(itemsCopy[i].Subagents)
				for j := range subs {
					if subs[j].SessionID != "" {
						subs[j].SessionID = qualifyServerEntityID(sid, subs[j].SessionID)
					}
				}
				itemsCopy[i].Subagents = subs
			}
		}
		ev.TurnItems = itemsCopy
	}
	return ev
}

func qualifyTerminalInfos(serverID string, list []termsvc.SessionInfo) []termsvc.SessionInfo {
	sid := normalizeServerID(serverID)
	if sid == localServerID || len(list) == 0 {
		return slices.Clone(list)
	}
	out := make([]termsvc.SessionInfo, len(list))
	for i, info := range list {
		info.ID = qualifyServerEntityID(sid, info.ID)
		info.ProjectID = qualifyServerEntityID(sid, info.ProjectID)
		info.AgentSessionID = qualifyServerEntityID(sid, info.AgentSessionID)
		out[i] = info
	}
	return out
}

func qualifySingleTerminalInfo(serverID string, info termsvc.SessionInfo) termsvc.SessionInfo {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return info
	}
	info.ID = qualifyServerEntityID(sid, info.ID)
	if info.ProjectID != "" {
		info.ProjectID = qualifyServerEntityID(sid, info.ProjectID)
	}
	if info.AgentSessionID != "" {
		info.AgentSessionID = qualifyServerEntityID(sid, info.AgentSessionID)
	}
	return info
}

func (a *app) routeAgentRPC(defaultServerID string, params any) (serverID string, wireParams any) {
	serverID = normalizeServerID(defaultServerID)
	if params == nil {
		return serverID, nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return serverID, params
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return serverID, params
	}
	if explicitSID, ok := m["server_id"].(string); ok && strings.TrimSpace(explicitSID) != "" {
		serverID = normalizeServerID(explicitSID)
		delete(m, "server_id")
	}
	idFields := []string{
		"session_id", "sessionId",
		"project_id", "projectId",
		"parent_session_id", "parentSessionId",
		"origin_session_id", "originSessionId",
		"target_session_id", "targetSessionId",
	}
	mutated := false
	for _, field := range idFields {
		val, ok := m[field].(string)
		if !ok || val == "" {
			continue
		}
		if sid, rawID := splitServerEntityID(val); sid != localServerID {
			serverID = sid
			m[field] = rawID
			mutated = true
		}
	}
	if !mutated && serverID == localServerID {
		return localServerID, params
	}
	rewritten, err := json.Marshal(m)
	if err != nil {
		return serverID, params
	}
	return serverID, json.RawMessage(rewritten)
}

type hostNotConnectedError struct {
	serverID string
}

func (e hostNotConnectedError) Error() string {
	if normalizeServerID(e.serverID) == localServerID {
		return "not connected to local Kong server"
	}
	return "not connected to host " + e.serverID
}

func (a *app) formatAppError(err error) string {
	if err == nil {
		return ""
	}
	var hErr hostNotConnectedError
	if errors.As(err, &hErr) {
		sid := normalizeServerID(hErr.serverID)
		if sid == localServerID {
			return a.msg().AgentStatusOffline()
		}
		return a.msg().RemoteHostNotConnected(a.serverLabel(sid))
	}
	return strings.TrimSpace(err.Error())
}

// callAgentRPC routes an agent RPC to the owning mesh node strictly over Kong's
// single active GatewayClient.
func (a *app) callAgentRPC(ctx context.Context, defaultServerID, method string, params any, target any) (string, error) {
	sid, _, err := a.callAgentRPCWithGeneration(ctx, defaultServerID, method, params, target)
	return sid, err
}

func (a *app) callAgentRPCWithGeneration(ctx context.Context, defaultServerID, method string, params any, target any) (string, uint64, error) {
	sid, wireParams := a.routeAgentRPC(defaultServerID, params)
	gen := a.serverGenFor(sid)

	gw := a.gateway()
	if gw == nil && sid == localServerID && a.runtimeReady {
		if waited, err := a.awaitLocalConnectClient(ctx); err == nil && waited != nil {
			gw = wrapKongdClient(waited)
		}
	}
	if gw == nil || !gw.Connected() {
		if cli := a.serverClientFor(sid); cli != nil {
			var decode func(json.RawMessage) error
			if target != nil {
				decode = func(raw json.RawMessage) error {
					if sid != localServerID {
						raw = qualifyAgentRawPayload(sid, raw)
					}
					return json.Unmarshal(raw, target)
				}
			}
			_, err := cli.CallWithDecoder(ctx, method, wireParams, decode)
			return sid, gen, err
		}
		return sid, gen, hostNotConnectedError{serverID: sid}
	}

	if sid == localServerID {
		_, err := gw.CallNode(ctx, "", method, wireParams, target)
		return sid, gen, err
	}
	if target == nil {
		_, err := gw.CallNode(ctx, a.targetNodeID(sid), method, wireParams, nil)
		return sid, gen, err
	}
	raw, _, err := gw.CallNodeRaw(ctx, a.targetNodeID(sid), method, wireParams)
	if err != nil {
		return sid, gen, err
	}
	if len(raw) > 0 && string(raw) != "null" {
		if uErr := json.Unmarshal(qualifyAgentRawPayload(sid, raw), target); uErr != nil {
			return sid, gen, uErr
		}
	}
	return sid, gen, nil
}

func (a *app) canApplyAgentRPCResult(sid, sessionID string, sv *agentSessionView, gen uint64, err error) bool {
	if a.agent.sessions[sessionID] != sv {
		return false
	}
	if err == nil {
		return true
	}
	if sid == localServerID {
		return a.serverGenFor(sid) == gen
	}
	return true
}

func (a *app) canApplyAgentCreateResult(sid string, gen uint64, err error) bool {
	if sid == localServerID {
		return a.serverGenFor(sid) == gen
	}
	return true
}

func (a *app) remoteAttachmentStageTimeout(serverID string, atts []string, media []agentsvc.MediaInput) time.Duration {
	if a.isLocalMachineNode(serverID) || (len(atts) == 0 && len(media) == 0) {
		return 35 * time.Second
	}
	seen := make(map[string]struct{}, len(atts)+len(media))
	var totalBytes int64
	addPath := func(raw string) {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			return
		}
		if _, dup := seen[clean]; dup {
			return
		}
		seen[clean] = struct{}{}
		if st, err := os.Stat(clean); err == nil && !st.IsDir() {
			totalBytes += st.Size()
		}
	}
	for _, m := range media {
		localPath := strings.TrimSpace(m.Path)
		if localPath == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "file://") {
			if u, uErr := url.Parse(strings.TrimSpace(m.URL)); uErr == nil && u.Path != "" {
				localPath = u.Path
			}
		}
		if localPath != "" {
			addPath(localPath)
		}
	}
	for _, p := range atts {
		addPath(p)
	}
	const (
		minStageTimeout  = 60 * time.Second
		maxStageTimeout  = 5 * time.Minute
		floorBytesPerSec = 256 << 10
	)
	extra := time.Duration((totalBytes+floorBytesPerSec-1)/floorBytesPerSec) * time.Second
	timeout := 30*time.Second + extra
	if timeout < minStageTimeout {
		return minStageTimeout
	}
	if timeout > maxStageTimeout {
		return maxStageTimeout
	}
	return timeout
}

// stageRemoteTurnAttachments uploads client-picked local files to the target
// mesh node before starting or steering a remote turn.
func (a *app) stageRemoteTurnAttachments(ctx context.Context, serverID string, atts []string, media []agentsvc.MediaInput) ([]string, []agentsvc.MediaInput, error) {
	if a.isLocalMachineNode(serverID) || (len(atts) == 0 && len(media) == 0) {
		return atts, media, nil
	}
	client := a.activeKongdClient()
	targetNode := a.targetNodeID(serverID)
	if client == nil {
		client = a.serverClientFor(serverID)
		targetNode = ""
	}
	if client == nil {
		return atts, media, nil
	}
	uploaded := make(map[string]string, len(atts)+len(media))
	uploadOnce := func(localPath, name, mimeType string) (string, bool, error) {
		clean := strings.TrimSpace(localPath)
		if clean == "" {
			return localPath, false, nil
		}
		if remotePath, ok := uploaded[clean]; ok {
			return remotePath, true, nil
		}
		st, err := os.Stat(clean)
		if err != nil || st.IsDir() {
			return localPath, false, nil
		}
		if strings.TrimSpace(name) == "" {
			name = filepath.Base(clean)
		}
		remotePath, uErr := client.UploadNodeAttachmentFile(ctx, targetNode, clean, name, mimeType)
		if uErr != nil {
			return "", false, uErr
		}
		uploaded[clean] = remotePath
		return remotePath, true, nil
	}

	var outMedia []agentsvc.MediaInput
	if len(media) > 0 {
		outMedia = make([]agentsvc.MediaInput, len(media))
		for i, m := range media {
			localPath := strings.TrimSpace(m.Path)
			fromFileURL := false
			if localPath == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "file://") {
				if u, uErr := url.Parse(strings.TrimSpace(m.URL)); uErr == nil && u.Path != "" {
					localPath = u.Path
					fromFileURL = true
				}
			}
			if localPath != "" && (m.URL == "" || fromFileURL) {
				remotePath, ok, uErr := uploadOnce(localPath, m.Name, m.MimeType)
				if uErr != nil {
					return nil, nil, uErr
				}
				if ok {
					m.Path = remotePath
					if fromFileURL {
						m.URL = ""
					}
				}
			}
			outMedia[i] = m
		}
	}

	var outAtts []string
	if len(atts) > 0 {
		outAtts = make([]string, len(atts))
		for i, p := range atts {
			remotePath, ok, uErr := uploadOnce(p, filepath.Base(p), "")
			if uErr != nil {
				return nil, nil, uErr
			}
			if ok {
				outAtts[i] = remotePath
			} else {
				outAtts[i] = p
			}
		}
	}
	return outAtts, outMedia, nil
}

func (a *app) onRemoteProjectAddedRaw(serverID string, qualifiedRaw json.RawMessage) {
	a.onRemoteProjectAddedForBlock(serverID, qualifiedRaw, "")
}

func (a *app) onRemoteProjectAddedForBlock(serverID string, qualifiedRaw json.RawMessage, bindBlockID string) {
	var out struct {
		Project agentsvc.Project       `json:"project"`
		Index   agentsvc.IndexSnapshot `json:"index"`
	}
	if json.Unmarshal(qualifiedRaw, &out) != nil || out.Project.ID == "" {
		return
	}
	sid := normalizeServerID(serverID)
	a.gw.mu.Lock()
	if sid != localServerID {
		st := a.gw.nodes[sid]
		if st == nil {
			st = &meshNodeState{serverConnState: serverConnState{gen: 1, connected: true}}
			a.gw.nodes[sid] = st
		}
		st.agentIndex = qualifyAgentIndex(sid, out.Index)
	} else {
		a.gw.localAgentIndex = out.Index
	}
	a.gw.mu.Unlock()

	delete(a.agent.collapsedProjects, out.Project.ID)
	a.agent.selectedProjectID = out.Project.ID
	a.agent.selectedProjectAuto = false
	a.rebuildMergedAgentIndex()
	if bindBlockID != "" {
		a.agentSelectProjectForPane(bindBlockID, out.Project.ID)
	} else if _, blk := a.ensureChatTargetInActiveWindow(); blk != nil {
		a.agentSelectProjectForPane(blk.ID, out.Project.ID)
		a.switchChatBlockToDraft(blk, out.Project.ID)
	}
	a.invalidateAllWindows()
}

func qualifyAgentRawPayload(serverID string, raw json.RawMessage) json.RawMessage {
	sid := normalizeServerID(serverID)
	if sid == localServerID || len(raw) == 0 {
		return raw
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return raw
	}
	qualifyMapEntityIDs(sid, obj, "")
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

func qualifyMapEntityIDs(sid string, m map[string]any, parentKey string) {
	for k, v := range m {
		switch tv := v.(type) {
		case string:
			switch k {
			case "session_id", "sessionId", "subagent_session_id", "subagentSessionId", "sender_session_id", "project_id", "projectId", "forked_from_id", "forkedFromId", "parent_session_id", "parentSessionId", "origin_session_id", "originSessionId", "target_session_id", "targetSessionId", "merge_back_source_session_id":
				if tv != "" {
					m[k] = qualifyServerEntityID(sid, tv)
				}
			case "id":
				if parentKey == "project" || parentKey == "projects" || parentKey == "session" || parentKey == "sessions" || parentKey == "archived_sessions" || parentKey == "forked_session" {
					if tv != "" {
						m[k] = qualifyServerEntityID(sid, tv)
					}
				}
			}
		case map[string]any:
			qualifyMapEntityIDs(sid, tv, k)
		case []any:
			for _, elem := range tv {
				if sub, ok := elem.(map[string]any); ok {
					qualifyMapEntityIDs(sid, sub, k)
				}
			}
		}
	}
}

func (a *app) recordLocalAgentIndex(snap agentsvc.IndexSnapshot) {
	a.recordServerAgentIndex(localServerID, snap)
}

func (a *app) recordServerAgentIndex(serverID string, snap agentsvc.IndexSnapshot) {
	sid := normalizeServerID(serverID)
	a.gw.mu.Lock()
	hasRemote := len(a.gw.hosts) > 0
	if !hasRemote {
		for _, st := range a.gw.nodes {
			if st != nil && !st.Summary.IsIngress {
				hasRemote = true
				break
			}
		}
	}
	if sid == localServerID {
		a.gw.localAgentIndex = snap
	} else {
		st := a.gw.nodes[sid]
		if st == nil {
			st = &meshNodeState{serverConnState: serverConnState{gen: 1, connected: true}}
			a.gw.nodes[sid] = st
		}
		st.agentIndex = qualifyAgentIndex(sid, snap)
	}
	a.gw.mu.Unlock()
	if sid == localServerID {
		a.agent.indexLoaded = true
	}

	if sid == localServerID && !hasRemote {
		a.applyAgentIndex(snap)
		return
	}
	a.rebuildMergedAgentIndex()
}

func (a *app) rebuildMergedAgentIndex() {
	a.gw.mu.RLock()
	merged := a.gw.localAgentIndex
	merged.Projects = slices.Clone(merged.Projects)
	merged.Sessions = slices.Clone(merged.Sessions)
	merged.ArchivedSessions = slices.Clone(merged.ArchivedSessions)
	seenHost := make(map[string]bool, len(a.gw.hosts)+len(a.gw.nodes))
	for _, h := range a.gw.hosts {
		if h.Disabled {
			continue
		}
		st := a.gw.nodes[h.ID]
		if st == nil || st.Summary.IsIngress {
			continue
		}
		seenHost[h.ID] = true
		merged.Projects = append(merged.Projects, st.agentIndex.Projects...)
		merged.Sessions = append(merged.Sessions, st.agentIndex.Sessions...)
		merged.ArchivedSessions = append(merged.ArchivedSessions, st.agentIndex.ArchivedSessions...)
	}
	for id, st := range a.gw.nodes {
		if st == nil || st.Summary.IsIngress || seenHost[id] || st.record.Disabled {
			continue
		}
		seenHost[id] = true
		idx := st.agentIndex
		if len(idx.Projects) == 0 && len(idx.Sessions) == 0 && len(idx.ArchivedSessions) == 0 && st.inMesh {
			idx = qualifyAgentIndex(id, st.Summary.AgentIndex)
		}
		merged.Projects = append(merged.Projects, idx.Projects...)
		merged.Sessions = append(merged.Sessions, idx.Sessions...)
		merged.ArchivedSessions = append(merged.ArchivedSessions, idx.ArchivedSessions...)
	}
	a.gw.mu.RUnlock()

	a.applyAgentIndex(merged)
}

func (a *app) onRemoteHostAgentDisconnected(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	a.gw.mu.Lock()
	if cur := a.gw.nodes[sid]; cur != nil {
		cur.daemonLoading = false
		cur.antigravityLoading = false
		cur.antigravityAutoRefreshed = false
	}
	a.gw.mu.Unlock()
	if a.agent.extBinariesServerLoading != nil {
		delete(a.agent.extBinariesServerLoading, sid)
	}
	if a.agent.extBinariesServerLoaded != nil {
		delete(a.agent.extBinariesServerLoaded, sid)
	}
	if a.agent.extBinariesServerFailedAt != nil {
		delete(a.agent.extBinariesServerFailedAt, sid)
	}
	if a.settings.remoteDevices != nil {
		if r := a.settings.remoteDevices[sid]; r != nil {
			r.claudeForm.statusQuery = nil
		}
	}
	if a.agent.prefetchActive != nil {
		delete(a.agent.prefetchActive, sid)
	}
	for id := range a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			delete(a.agent.attached, id)
		}
	}
	for pid := range a.agent.skillsLoading {
		if ownerSID, _ := splitServerEntityID(pid); ownerSID == sid {
			delete(a.agent.skillsLoading, pid)
		}
	}
	for id, sv := range a.agent.sessions {
		if sv == nil {
			continue
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			sv.stopDetachTimer()
			sv.attachOp++
			sv.attachInFlight = false
			sv.hydrating = false
			if sv.hydrated {
				sv.needsHydrate = true
			}
		}
	}
}

func (a *app) reattachDisconnectedSessionsForServer(serverID string, sameEpoch bool) {
	sid := normalizeServerID(serverID)
	a.invalidateImageThumbFreshnessForServer(sid)
	if a.agent.prefetchActive != nil {
		delete(a.agent.prefetchActive, sid)
	}
	for id := range a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == sid {
			delete(a.agent.attached, id)
		}
	}
	for id, view := range a.agent.sessions {
		if view == nil {
			continue
		}
		ownerSID, _ := splitServerEntityID(id)
		if ownerSID == sid {
			view.stopDetachTimer()
			view.attachOp++
			view.attachInFlight = false
			view.hydrating = false
			if sameEpoch && view.hydrated {
				view.needsHydrate = false
			} else {
				view.lastSeq = 0
				if view.hydrated {
					view.needsHydrate = true
				}
			}
		}
	}
	a.syncAgentAttachments()
}

func (a *app) serverGenFor(serverID string) uint64 {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.server.gen
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if st := a.gw.nodes[sid]; st != nil && st.gen > 0 {
		return st.gen
	}
	return a.server.gen
}

func (a *app) applyRemoteTerminalSessionIndex(serverID string, list []termsvc.SessionInfo) []termsvc.SessionInfo {
	sid := normalizeServerID(serverID)
	qualified := qualifyTerminalInfos(sid, list)
	a.gw.mu.Lock()
	if st := a.gw.nodes[sid]; st != nil {
		st.terminals = qualified
	}
	a.gw.mu.Unlock()

	var liveCwds []struct {
		blockID string
		cwd     string
	}
	a.term.mu.Lock()
	if a.term.sessions == nil {
		a.term.sessions = make(map[string]termsvc.SessionInfo)
	}
	prefix := "@" + sid + "/"
	for k := range a.term.sessions {
		if strings.HasPrefix(k, prefix) {
			delete(a.term.sessions, k)
		}
	}
	for _, info := range qualified {
		a.term.sessions[info.ID] = info
	}
	for blockID, v := range a.term.views {
		if v == nil || !strings.HasPrefix(v.terminalID, prefix) {
			continue
		}
		if info, ok := a.term.sessions[v.terminalID]; ok {
			v.info = info
			v.hasInfo = true
			if strings.TrimSpace(info.Cwd) != "" {
				liveCwds = append(liveCwds, struct {
					blockID string
					cwd     string
				}{blockID: blockID, cwd: info.Cwd})
			}
		}
	}
	a.term.mu.Unlock()

	for _, item := range liveCwds {
		if blk, _, _ := a.findTerminalBlock(item.blockID); blk != nil {
			a.setTerminalBlockCwd(blk, item.cwd)
		}
	}
	return qualified
}

func (a *app) onRemoteTerminalServerConnected(serverID string, list []termsvc.SessionInfo) {
	sid := normalizeServerID(serverID)
	qualified := a.applyRemoteTerminalSessionIndex(sid, list)

	var toReattach []struct {
		id string
		v  *terminalBlockView
	}
	a.term.mu.Lock()
	for id, v := range a.term.views {
		if v == nil || a.layout == nil {
			continue
		}
		blk := a.layout.Blocks[id]
		if blk == nil || serverIDForBlock(blk) != sid {
			continue
		}
		if v.term == nil && !v.attaching {
			toReattach = append(toReattach, struct {
				id string
				v  *terminalBlockView
			}{id: id, v: v})
		}
	}
	a.term.mu.Unlock()

	for _, item := range toReattach {
		a.reattachTerminalView(item.id, item.v)
	}
	a.reconcileServerSessionTerminals(qualified)
}
