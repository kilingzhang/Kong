package main

import (
	"context"
	"kong/internal/agentproto"
	"net"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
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

func isTailscalePrincipal(you *kongproto.Principal) bool {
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
	if strings.EqualFold(strings.TrimSpace(you.Admission), kongproto.AdmissionTailscale) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(you.Kind)) {
	case "tailscale_owner", "tailscale_identified":
		return true
	}
	return false
}

func classifyEndpointTransport(ep string) string {
	return kongproto.TransportForEndpoint(ep)
}

func classifyEndpointTransportWithNetwork(ep string, localNet kongproto.NetworkStatus) string {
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

func classifyConnectedTransport(ep string, status kongproto.ServerStatus) string {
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

func (a *app) hostTransportKind(rec kongproto.HostRecord, conn serverConnState) string {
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
		if !kit.PlatformDesktop && strings.HasPrefix(trimmed, "ssh://") {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func dialableEndpointsForHost(rec kongproto.HostRecord) []string {
	return dialableEndpoints(rec.Endpoints)
}

func buildInitialRouteStates(endpoints []string, localNet kongproto.NetworkStatus) []endpointRouteState {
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

type hostPresenceView struct {
	state      kongproto.NodePresenceState
	reason     string
	lastSeenMs int64
	dormant    bool
}

// serverConnState is the client's read-only view of one peer mesh node reported
// by the single active ingress Kong Server's PeerHub. The client never opens
// direct 1-to-N connections to peer nodes.
type serverConnState struct {
	record               kongproto.HostRecord
	client               *kongrpc.Client // unused in single-gateway mode (retained nil except in unit tests)
	connecting           bool
	connected            bool
	installing           bool
	authFailed           bool
	authErr              string
	channelStatuses      []meshconn.ChannelStatus
	activeEndpoint       string
	routes               []endpointRouteState
	transportKind        string
	irohPathKind         string
	rttMs                int64
	pinging              bool
	pingErr              string
	status               kongproto.ServerStatus
	agentIndex           agentproto.IndexSnapshot
	providers            meshNodeProviderSnapshots
	terminals            []kongproto.SessionInfo
	presence             hostPresenceView
	lastIdleProbeAt      time.Time
	lastErr              string
	disconnectCount      int
	lastDisconnectReason string
	gen                  uint64
}

type meshNodeProviderSnapshots struct {
	daemonStatus             agentproto.DaemonStatus
	daemonLoaded             bool
	daemonLoading            bool
	daemonUpdatedAt          time.Time
	antigravityStatus        agentproto.AntigravityStatus
	antigravityLoaded        bool
	antigravityLoading       bool
	antigravityUpdatedAt     time.Time
	antigravityAutoRefreshed bool
	claudeStatus             agentproto.ClaudeStatus
	claudeLoaded             bool
	claudeUpdatedAt          time.Time
}

type remoteHostStore interface {
	PutHost(context.Context, kongproto.HostRecord) (kongproto.HostsPutOutput, error)
	ListHosts(context.Context) (kongproto.HostsListOutput, error)
	RemoveHost(context.Context, string, string) (kongproto.HostsRemoveOutput, error)
	PairHost(context.Context, kongproto.HostsPairInput) (kongproto.HostsPutOutput, error)
	DiscoverHosts(context.Context) (kongproto.HostsDiscoverOutput, error)
}

func (a *app) remoteHostsSnapshot() []kongproto.HostRecord {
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
	out := make([]kongproto.HostRecord, 0, len(a.gw.hosts)+len(a.gw.nodes))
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
		out = append(out, kongproto.HostRecord{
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
			record: kongproto.HostRecord{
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
func (a *app) serverClientFor(serverID string) *kongrpc.Client {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		if cli := a.activeKongdClient(); cli != nil && (a.server.connected || cli.Connected()) {
			return cli
		}
		return nil
	}
	a.gw.mu.RLock()
	st := a.gw.nodes[sid]
	var cli *kongrpc.Client
	if st != nil && st.connected && st.client != nil {
		cli = st.client
	}
	a.gw.mu.RUnlock()
	return cli
}

func (a *app) isSameLocalHost(serverID string) bool {
	if !kit.PlatformDesktop {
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

func (a *app) targetNodeCapabilities(serverID string) kongproto.NodeCapabilities {
	if a == nil {
		return kongproto.NodeCapabilities{}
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
			return kongproto.NodeCapabilities{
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
		return kongproto.NodeCapabilities{}
	}

	if conn, ok := a.remoteConnSnapshot(sid); ok && conn.status.Capabilities != nil {
		return *conn.status.Capabilities
	}
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.ID == sid && rec.Card != nil {
			return rec.Card.Capabilities
		}
	}
	return kongproto.NodeCapabilities{}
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
	a.postHubUIUpdate(fn)
}

func (a *app) applyHostsListOutput(out kongproto.HostsListOutput) {
	a.gw.mu.Lock()
	// Preserve cached secrets (Token, RelayURL) when an incoming hosts_changed
	// broadcast redacts them so direct Remote Desktop dials keep working.
	prevByID := make(map[string]kongproto.HostRecord, len(a.gw.hosts))
	prevByHostID := make(map[string]kongproto.HostRecord, len(a.gw.hosts))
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

	if !a.hasRemoteHosts() {
		clear(a.agent.sidebarSearch.machineFilterIDs)
		a.agent.sidebarSearch.machineFilterPicking = false
	} else {
		for sid := range a.agent.sidebarSearch.machineFilterIDs {
			if sid != localServerID && !keep[sid] {
				delete(a.agent.sidebarSearch.machineFilterIDs, sid)
			}
		}
	}

	a.rebuildMergedAgentIndex()
	a.invalidateAllWindows()
}

// Refresh and reconcile mesh peer connections through the single active ingress server.
func (a *app) retryRemoteHostAsync(serverID string) {
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	target := strings.TrimSpace(serverID)
	if target == localServerID {
		target = ""
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.MeshNodesListOutput
		in := kongrpc.MeshPeersReconcileInput{HostID: target, Retry: true}
		if _, err := a.callServerNode(ctx, localServerID, "mesh.peers.reconcile", in, &out); err == nil && len(out.Nodes) > 0 {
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
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	sid := normalizeServerID(serverID)
	if sid == "" || sid == localServerID {
		return
	}
	now := time.Now()
	const minIdleProbeInterval = 10 * time.Second
	a.gw.mu.Lock()
	st := a.gw.nodes[sid]
	if st == nil || st.record.Disabled || st.connected || st.connecting || st.authFailed {
		a.gw.mu.Unlock()
		return
	}
	if st.presence.state == kongproto.NodePresenceStopped || st.presence.state == kongproto.NodePresenceSleeping {
		a.gw.mu.Unlock()
		return
	}
	if !st.lastIdleProbeAt.IsZero() && now.Sub(st.lastIdleProbeAt) < minIdleProbeInterval {
		a.gw.mu.Unlock()
		return
	}
	st.lastIdleProbeAt = now
	a.gw.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.MeshNodesListOutput
		in := kongrpc.MeshPeersReconcileInput{HostID: sid, ProbeOnce: true}
		if _, err := a.callServerNode(ctx, localServerID, "mesh.peers.reconcile", in, &out); err == nil && len(out.Nodes) > 0 {
			a.postHubUIUpdate(func() {
				a.applyMeshNodesSnapshot(out.Nodes)
				a.invalidateAllWindows()
			})
		}
	}()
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
		var stResp kongproto.ServerStatus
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
