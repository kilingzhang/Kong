package gateway

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"net"
	"net/url"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

// qualifyServerEntityID namespaces remote project/session/terminal IDs as `@<serverID>/<rawID>`
// while keeping `"local"` (ingress) IDs unprefixed.
// splitServerEntityID splits `@<serverID>/<rawID>` into `(serverID, rawID)`.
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

func ClassifyEndpointTransport(ep string) string {
	return kongproto.TransportForEndpoint(ep)
}

// EndpointUsesTailnetSubnet reports whether a private endpoint is reached
// through a tailnet subnet router rather than the local LAN.
func EndpointUsesTailnetSubnet(ep string, localNet kongproto.NetworkStatus) bool {
	if len(localNet.SubnetRoutes) == 0 || ClassifyEndpointTransport(ep) != "lan" {
		return false
	}
	return kongproto.HostInSubnetRoutes(endpointHostname(ep), localNet.SubnetRoutes)
}

func ClassifyEndpointTransportWithNetwork(ep string, localNet kongproto.NetworkStatus) string {
	base := ClassifyEndpointTransport(ep)
	if base != "https" && base != "lan" {
		return base
	}
	host := endpointHostname(ep)
	if host == "" {
		return base
	}
	if base == "lan" {
		if EndpointUsesTailnetSubnet(ep, localNet) {
			return "tailscale"
		}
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

func ClassifyConnectedTransport(ep string, status kongproto.ServerStatus) string {
	if status.You != nil {
		switch status.You.Transport {
		case "relay":
			return "relay"
		case "p2p":
			return "p2p"
		}
	}
	base := ClassifyEndpointTransport(ep)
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

func (g *Manager) HostTransportKind(rec kongproto.HostRecord, conn ServerConnState) string {
	if conn.Connected {
		if conn.TransportKind == "relay" || conn.TransportKind == "p2p" || conn.TransportKind == "ssh" || conn.TransportKind == "tailscale" {
			return conn.TransportKind
		}
		ep := conn.ActiveEndpoint
		if ep == "" && len(rec.Endpoints) > 0 {
			ep = rec.Endpoints[0]
		}
		if ep != "" {
			kind := ClassifyConnectedTransport(ep, conn.Status)
			if kind == "lan" && EndpointUsesTailnetSubnet(ep, g.srv.Status.Network) {
				return "tailscale"
			}
			return kind
		}
		if conn.TransportKind == "lan" {
			return conn.TransportKind
		}
	}
	tk := conn.TransportKind
	if tk == "" && len(rec.Endpoints) > 0 {
		return ClassifyEndpointTransportWithNetwork(rec.Endpoints[0], g.srv.Status.Network)
	}
	if (tk == "https" || tk == "lan") && len(rec.Endpoints) > 0 {
		if upgraded := ClassifyEndpointTransportWithNetwork(rec.Endpoints[0], g.srv.Status.Network); upgraded == "tailscale" {
			return upgraded
		}
	}
	return tk
}

func IsInsecureRemoteEndpoint(ep string) bool {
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

func dialableEndpoints(endpoints []string) []string {
	out := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		trimmed := strings.TrimSpace(ep)
		if trimmed == "" {
			continue
		}
		if !isDesktopOS() && strings.HasPrefix(trimmed, "ssh://") {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func dialableEndpointsForHost(rec kongproto.HostRecord) []string {
	return dialableEndpoints(rec.Endpoints)
}

func BuildInitialRouteStates(endpoints []string, localNet kongproto.NetworkStatus) []EndpointRouteState {
	routes := make([]EndpointRouteState, 0, len(endpoints))
	for _, ep := range endpoints {
		trimmed := strings.TrimSpace(ep)
		if trimmed == "" {
			continue
		}
		routes = append(routes, EndpointRouteState{
			Endpoint:     trimmed,
			Transport:    ClassifyEndpointTransportWithNetwork(trimmed, localNet),
			SubnetRouted: EndpointUsesTailnetSubnet(trimmed, localNet),
		})
	}
	return routes
}

type EndpointRouteState struct {
	Endpoint      string
	Transport     string
	SubnetRouted  bool
	IrohPathKind  string
	Active        bool
	Probing       bool
	RTTMs         int64
	LastErr       string
	SkippedReason string
	CheckedAt     time.Time
}

// HostTailnetSubnetRouted reports whether the active endpoint for a remote
// host is reached through a tailnet subnet router.
func (g *Manager) HostTailnetSubnetRouted(rec kongproto.HostRecord, conn ServerConnState) bool {
	activeEP := strings.TrimSpace(conn.ActiveEndpoint)
	fallbackEP := activeEP
	if fallbackEP == "" && len(rec.Endpoints) > 0 {
		fallbackEP = strings.TrimSpace(rec.Endpoints[0])
	}
	if conn.Connected {
		switch conn.TransportKind {
		case "relay", "p2p", "ssh":
			return false
		case "tailscale":
			return EndpointUsesTailnetSubnet(activeEP, g.srv.Status.Network)
		}
		if fallbackEP == "" || ClassifyConnectedTransport(fallbackEP, conn.Status) != "lan" {
			return false
		}
		return EndpointUsesTailnetSubnet(fallbackEP, g.srv.Status.Network)
	}
	switch conn.TransportKind {
	case "", "lan", "https":
		return EndpointUsesTailnetSubnet(fallbackEP, g.srv.Status.Network)
	case "tailscale":
		return EndpointUsesTailnetSubnet(activeEP, g.srv.Status.Network)
	default:
		return false
	}
}

type HostPresenceView struct {
	State      kongproto.NodePresenceState
	Reason     string
	LastSeenMs int64
	Dormant    bool
}

// ServerConnState is the client's read-only view of one peer mesh node reported
// by the single active ingress Kong Server's PeerHub. The client never opens
// direct 1-to-N connections to peer nodes.
type ServerConnState struct {
	Record               kongproto.HostRecord
	Client               *kongrpc.Client // unused in single-gateway mode (retained nil except in unit tests)
	Connecting           bool
	Connected            bool
	Installing           bool
	AuthFailed           bool
	AuthErr              string
	ChannelStatuses      []meshconn.ChannelStatus
	ActiveEndpoint       string
	Routes               []EndpointRouteState
	TransportKind        string
	IrohPathKind         string
	TailscaleRelay       string
	TailscaleDirectAddr  string
	RttMs                int64
	Pinging              bool
	PingErr              string
	Status               kongproto.ServerStatus
	AgentIndex           agentproto.IndexSnapshot
	Providers            MeshNodeProviderSnapshots
	Terminals            []kongproto.SessionInfo
	Presence             HostPresenceView
	LastIdleProbeAt      time.Time
	LastErr              string
	DisconnectCount      int
	LastDisconnectReason string
	Gen                  uint64
}

type MeshNodeProviderSnapshots struct {
	DaemonStatus             agentproto.DaemonStatus
	DaemonLoaded             bool
	DaemonLoading            bool
	DaemonUpdatedAt          time.Time
	AntigravityStatus        agentproto.AntigravityStatus
	AntigravityLoaded        bool
	AntigravityLoading       bool
	AntigravityUpdatedAt     time.Time
	AntigravityAutoRefreshed bool
	ClaudeStatus             agentproto.ClaudeStatus
	ClaudeLoaded             bool
	ClaudeUpdatedAt          time.Time
}

type RemoteHostStore interface {
	PutHost(context.Context, kongproto.HostRecord) (kongproto.HostsPutOutput, error)
	ListHosts(context.Context) (kongproto.HostsListOutput, error)
	RemoveHost(context.Context, string, string) (kongproto.HostsRemoveOutput, error)
	PairHost(context.Context, kongproto.HostsPairInput) (kongproto.HostsPutOutput, error)
	DiscoverHosts(context.Context) (kongproto.HostsDiscoverOutput, error)
}

func (g *Manager) RemoteHostsSnapshot() []kongproto.HostRecord {
	ingressHostID := strings.TrimSpace(g.srv.Status.HostID)
	if gw := g.Gateway(); gw != nil && ingressHostID == "" {
		ingressHostID = strings.TrimSpace(gw.HostID())
	}
	isSelfHost := func(id, hostID string) bool {
		if ingressHostID == "" {
			return false
		}
		return strings.EqualFold(strings.TrimSpace(id), ingressHostID) ||
			(hostID != "" && strings.EqualFold(strings.TrimSpace(hostID), ingressHostID))
	}

	g.rt.Mu.RLock()
	out := make([]kongproto.HostRecord, 0, len(g.rt.Hosts)+len(g.rt.Nodes))
	seen := make(map[string]bool, len(g.rt.Hosts)+len(g.rt.Nodes))
	for _, h := range g.rt.Hosts {
		if isSelfHost(h.ID, h.HostID) {
			continue
		}
		h.Label = hostRecordDisplayLabel(h)
		out = append(out, h)
		if id := strings.ToLower(strings.TrimSpace(h.ID)); id != "" {
			seen[id] = true
		}
		if hostID := strings.ToLower(strings.TrimSpace(h.HostID)); hostID != "" {
			seen[hostID] = true
		}
	}
	// Include multi-hop mesh nodes (e.g. SSH-only Linux nodes behind ingress)
	// advertised by PeerHub so every client sees the full mesh uniformly.
	for id, st := range g.rt.Nodes {
		if st == nil {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(id))
		hostID := strings.ToLower(strings.TrimSpace(st.Summary.HostID))
		if !st.InMesh || st.Summary.IsIngress || isSelfHost(id, st.Summary.HostID) || seen[key] || (hostID != "" && seen[hostID]) {
			continue
		}
		seen[key] = true
		record := kongproto.HostRecord{
			ID:     id,
			HostID: st.Summary.HostID,
			Label:  meshNodeDisplayLabel(st),
		}
		out = append(out, record)
	}
	g.rt.Mu.RUnlock()
	sort.SliceStable(out, func(i, j int) bool {
		iKey := strings.ToLower(strings.TrimSpace(pathfmt.FirstNonEmptyString(out[i].HostID, out[i].ID)))
		jKey := strings.ToLower(strings.TrimSpace(pathfmt.FirstNonEmptyString(out[j].HostID, out[j].ID)))
		if iKey != jKey {
			return iKey < jKey
		}
		return strings.ToLower(strings.TrimSpace(out[i].ID)) < strings.ToLower(strings.TrimSpace(out[j].ID))
	})
	return out
}

func (g *Manager) HasRemoteHosts() bool {
	if g == nil {
		return false
	}
	ingressHostID := strings.TrimSpace(g.srv.Status.HostID)
	if gw := g.Gateway(); gw != nil && ingressHostID == "" {
		ingressHostID = strings.TrimSpace(gw.HostID())
	}
	isSelfHost := func(id, hostID string) bool {
		if ingressHostID == "" {
			return false
		}
		return strings.EqualFold(strings.TrimSpace(id), ingressHostID) ||
			(hostID != "" && strings.EqualFold(strings.TrimSpace(hostID), ingressHostID))
	}
	g.rt.Mu.RLock()
	defer g.rt.Mu.RUnlock()
	for _, h := range g.rt.Hosts {
		if !isSelfHost(h.ID, h.HostID) {
			return true
		}
	}
	for id, st := range g.rt.Nodes {
		if st != nil && st.InMesh && !st.Summary.IsIngress && !isSelfHost(id, st.Summary.HostID) {
			return true
		}
	}
	return false
}

func (g *Manager) RemoteConnSnapshot(serverID string) (ServerConnState, bool) {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		rec := kongproto.HostRecord{
			ID:    LocalServerID,
			Label: "Local",
		}
		transport := "local"
		if !g.host.IsDesktopPlatform() {
			gwID, gwLabel, gwRoute, _, _ := g.ActiveGatewaySummary()
			rec.Label = strings.TrimSpace(gwLabel)
			if rec.Label == "" {
				rec.Label = g.IngressGatewayDisplayLabel()
			}
			transport = strings.TrimSpace(gwRoute)
			if gw, ok := g.selectedBootstrapGateway(); ok {
				if strings.TrimSpace(gw.HostID) != "" {
					rec.HostID = strings.TrimSpace(gw.HostID)
				} else if gwID != "" {
					rec.HostID = strings.TrimSpace(gwID)
				}
				rec.Endpoints = slices.Clone(gw.Endpoints)
				rec.TLSFingerprint = gw.TLSFingerprint
				rec.IrohRelayURL = gw.IrohRelayURL
				rec.IrohDirectAddrs = slices.Clone(gw.IrohDirectAddrs)
				rec.Source = gw.Source
				rec.Card = gw.Card
				rec.RoutePolicy = gw.RoutePolicy
				rec.P2PPolicy = gw.P2PPolicy
			} else if gwID != "" {
				rec.HostID = strings.TrimSpace(gwID)
			}
			if g.srv.Status.NodeCard != nil {
				rec.Card = g.srv.Status.NodeCard
			}
			if transport == "" && len(rec.Endpoints) > 0 {
				transport = ClassifyEndpointTransportWithNetwork(rec.Endpoints[0], g.srv.Status.Network)
			}
		}
		return ServerConnState{
			Record:         rec,
			Client:         g.ActiveKongdClient(),
			Connecting:     g.srv.Connecting,
			Connected:      g.HasControlBackendFor(LocalServerID),
			ActiveEndpoint: g.srv.Status.Endpoint,
			TransportKind:  transport,
			Status:         g.srv.Status,
			LastErr:        g.srv.LastErr,
		}, true
	}
	g.rt.Mu.RLock()
	st, ok := g.rt.Nodes[sid]
	var cp ServerConnState
	if ok && st != nil {
		cp = st.ServerConnState
		cp.Routes = slices.Clone(st.Routes)
		cp.ChannelStatuses = slices.Clone(st.ChannelStatuses)
		if st.InMesh {
			if cp.Record.ID == "" {
				cp.Record.ID = st.Summary.ID
			}
			if cp.Record.HostID == "" {
				cp.Record.HostID = st.Summary.HostID
			}
			if cp.Record.Label == "" {
				cp.Record.Label = st.Summary.Label
			}
		}
	}
	g.rt.Mu.RUnlock()
	if ok && st != nil {
		return cp, true
	}
	return ServerConnState{}, false
}

// serverClientFor returns the active ingress *kongd.Client when targeting the
// ingress node (or any test-injected peer client in legacy fixtures). Cross-node
// RPCs should prefer `g.CallServerNode(ctx, sid, method, params, out)`.
func (g *Manager) ServerClientFor(serverID string) *kongrpc.Client {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		if cli := g.ActiveKongdClient(); cli != nil && (g.srv.Connected || cli.Connected()) {
			return cli
		}
		return nil
	}
	g.rt.Mu.RLock()
	st := g.rt.Nodes[sid]
	var cli *kongrpc.Client
	if st != nil && st.Connected && st.Client != nil {
		cli = st.Client
	}
	g.rt.Mu.RUnlock()
	return cli
}

func (g *Manager) IsSameLocalHost(serverID string) bool {
	if !g.host.IsDesktopPlatform() {
		return false
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		g.rt.Mu.RLock()
		route := strings.ToLower(strings.TrimSpace(g.rt.ActiveGatewayRoute))
		gwID := strings.TrimSpace(g.rt.ActiveGatewayID)
		g.rt.Mu.RUnlock()
		if route != "" && route != "local" && route != "unix" && route != "loopback" {
			return false
		}
		if gwID != "" && !strings.EqualFold(gwID, LocalServerID) && !strings.EqualFold(gwID, "self") && route != "local" && route != "unix" {
			return false
		}
		return true
	}
	localHID := strings.TrimSpace(g.srv.Status.HostID)
	if localHID == "" {
		return false
	}
	g.rt.Mu.RLock()
	defer g.rt.Mu.RUnlock()
	if node := g.rt.Nodes[sid]; node != nil {
		if strings.EqualFold(strings.TrimSpace(node.Summary.HostID), localHID) ||
			strings.EqualFold(strings.TrimSpace(node.Record.HostID), localHID) ||
			strings.EqualFold(strings.TrimSpace(node.Status.HostID), localHID) {
			return true
		}
	}
	return false
}

func (g *Manager) TargetNodeCapabilities(serverID string) kongproto.NodeCapabilities {
	if g == nil {
		return kongproto.NodeCapabilities{}
	}
	sid := pathfmt.NormalizeServerID(serverID)
	g.rt.Mu.RLock()
	if sid == LocalServerID {
		for _, st := range g.rt.Nodes {
			if st != nil && st.Summary.IsIngress && st.Summary.Capabilities != nil {
				caps := *st.Summary.Capabilities
				g.rt.Mu.RUnlock()
				return caps
			}
		}
	} else if st := g.rt.Nodes[sid]; st != nil && st.Summary.Capabilities != nil {
		caps := *st.Summary.Capabilities
		g.rt.Mu.RUnlock()
		return caps
	}
	g.rt.Mu.RUnlock()

	if sid == LocalServerID {
		if g.srv.Status.Capabilities != nil {
			return *g.srv.Status.Capabilities
		}
		if g.host.IsDesktopPlatform() {
			return kongproto.NodeCapabilities{
				OS:                         runtime.GOOS,
				Arch:                       runtime.GOARCH,
				SupportsSSHOutbound:        true,
				SupportsTailscale:          true,
				SupportsRemoteDesktop:      runtime.GOOS == "darwin" || runtime.GOOS == "windows",
				SupportsResourceProtection: true,
				SupportsKongCLI:            true,
				SupportsCreationMode:       true,
			}
		}
		return kongproto.NodeCapabilities{}
	}

	if conn, ok := g.RemoteConnSnapshot(sid); ok && conn.Status.Capabilities != nil {
		return *conn.Status.Capabilities
	}
	for _, rec := range g.RemoteHostsSnapshot() {
		if rec.ID == sid && rec.Card != nil {
			return rec.Card.Capabilities
		}
	}
	return kongproto.NodeCapabilities{}
}

func (g *Manager) TargetSupportsSSHOutbound(serverID string) bool {
	return g.TargetNodeCapabilities(serverID).SupportsSSHOutbound
}

func (g *Manager) TargetSupportsTailscale(serverID string) bool {
	return g.TargetNodeCapabilities(serverID).SupportsTailscale
}

func (g *Manager) TargetSupportsRemoteDesktop(serverID string) bool {
	caps := g.TargetNodeCapabilities(serverID)
	return caps.SupportsRemoteDesktop || caps.RemoteDesktopEnabled
}

func (g *Manager) TargetSupportsResourceProtection(serverID string) bool {
	return g.TargetNodeCapabilities(serverID).SupportsResourceProtection
}

func (g *Manager) TargetSupportsKongCLI(serverID string) bool {
	return g.TargetNodeCapabilities(serverID).SupportsKongCLI
}

func (g *Manager) TargetSupportsCreationMode(serverID string) bool {
	return g.TargetNodeCapabilities(serverID).SupportsCreationMode
}

// canOpenInLocalHostShell reports whether serverID resides on this desktop OS
// so host-only shell actions (Reveal in Finder, Open in External App, local shell binary lookup)
// are offered only when the path belongs to the machine running this UI process.
func (g *Manager) CanOpenInLocalHostShell(serverID string) bool {
	return g != nil && g.host.IsDesktopPlatform() && g.IsSameLocalHost(serverID)
}

// usesGatewayFS reports whether file/git/media operations for serverID route
// through GatewayClient (`fs.*` / `/api/fs/*`). In live runtime (desktop and mobile)
// and any connected test gateway, this is ALWAYS true so desktop and mobile share one
// identical GatewayClient data path; it falls back to false only in pure-UI widget
// tests constructed with no gateway at all.
func (g *Manager) UsesGatewayFS(serverID string) bool {
	if g == nil {
		return false
	}
	if g.HasControlBackendFor(serverID) {
		return true
	}
	return !g.CanOpenInLocalHostShell(serverID)
}

func (g *Manager) LocalDeviceName() string {
	if g != nil {
		if system := pathfmt.DisplayHostLabel(g.localSystemDeviceName()); !IsGenericClientLabel(system) {
			return system
		}
		if hl := pathfmt.DisplayHostLabel(g.srv.Status.HostLabel); !IsGenericClientLabel(hl) {
			return hl
		}
		if hn := pathfmt.DisplayHostLabel(g.srv.Status.Settings.Hostname); !IsGenericClientLabel(hn) {
			return hn
		}
		if pref := pathfmt.DisplayHostLabel(g.prefs.Server.ClientLabel); !IsGenericClientLabel(pref) {
			return pref
		}
	}
	if hn, err := os.Hostname(); err == nil {
		hn = strings.TrimSuffix(strings.TrimSpace(hn), ".local")
		hn = pathfmt.DisplayHostLabel(hn)
		if hn != "" && !IsGenericClientLabel(hn) {
			return hn
		}
	}
	if runtime.GOOS == "darwin" {
		return "Mac"
	}
	if runtime.GOOS == "windows" {
		return "Windows"
	}
	return "Local"
}

// RemoteClientLabelLookup captures UI state for a background pairing or connection.
func (g *Manager) RemoteClientLabelLookup() func(context.Context) string {
	if label := strings.TrimSpace(pathfmt.DisplayHostLabel(g.prefs.Server.ClientLabel)); !kongproto.IsGenericPairedClientLabel(label) {
		return func(context.Context) string { return label }
	}
	lookup := g.host.SystemDeviceNameLookup()
	desktop := g.host.IsDesktopPlatform()
	return func(ctx context.Context) string {
		if lookup != nil {
			nameCtx, cancel := context.WithTimeout(ctx, time.Second)
			name := strings.TrimSpace(pathfmt.DisplayHostLabel(lookup(nameCtx)))
			cancel()
			if !kongproto.IsGenericPairedClientLabel(name) {
				return name
			}
		}
		if !desktop {
			return ""
		}
		hostname, _ := os.Hostname()
		label := strings.TrimSuffix(strings.TrimSpace(hostname), ".local")
		label = pathfmt.DisplayHostLabel(label)
		if kongproto.IsGenericPairedClientLabel(label) {
			return ""
		}
		return label
	}
}

func (g *Manager) RunHubUIUpdate(fn func()) {
	g.host.PostHubUIUpdate(fn)
}

func (g *Manager) ApplyHostsListOutput(out kongproto.HostsListOutput) {
	g.rt.Mu.Lock()
	// Preserve cached secrets (Token, RelayURL) when an incoming hosts_changed
	// broadcast redacts them so direct Remote Desktop dials keep working.
	prevByID := make(map[string]kongproto.HostRecord, len(g.rt.Hosts))
	prevByHostID := make(map[string]kongproto.HostRecord, len(g.rt.Hosts))
	for _, prev := range g.rt.Hosts {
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
	policyChanges := collectHostPolicyChanges(prevByID, prevByHostID, merged)
	g.rt.Hosts = merged
	g.rt.HostsHash = out.Hash
	g.rt.HostsDiags = slices.Clone(out.Diagnostics)
	if g.rt.Nodes == nil {
		g.rt.Nodes = make(map[string]*MeshNodeState, len(merged))
	}
	keep := make(map[string]bool, len(merged))
	for _, h := range merged {
		keep[h.ID] = true
		st := g.EnsureGatewayNodeLocked(h.ID)
		st.Record = h
		st.Routes = BuildInitialRouteStates(h.Endpoints, g.srv.Status.Network)
		if h.Disabled {
			st.Connected = false
			st.Connecting = false
		}
	}
	for id, st := range g.rt.Nodes {
		if !keep[id] && (st == nil || !st.InMesh) {
			delete(g.rt.Nodes, id)
		}
	}
	g.rt.Mu.Unlock()
	g.BumpStateRev()

	g.host.ClearMachineFilter(keep, g.HasRemoteHosts())

	g.RebuildMergedAgentIndex()
	g.host.InvalidateAllWindows()
	for _, ch := range policyChanges {
		g.host.NotifyRemoteDesktopRoutePolicyChanged(ch.recordID, ch.hostID, ch.prevRoute, ch.nextRoute, ch.prevP2P, ch.nextP2P)
	}
}

// Refresh and reconcile mesh peer connections through the single active ingress server.
func (g *Manager) RetryRemoteHostAsync(serverID string) {
	if !g.HasControlBackendFor(LocalServerID) {
		return
	}
	target := strings.TrimSpace(serverID)
	if target == LocalServerID {
		target = ""
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.MeshNodesListOutput
		in := kongrpc.MeshPeersReconcileInput{HostID: target, Retry: true}
		if _, err := g.CallServerNode(ctx, LocalServerID, "mesh.peers.reconcile", in, &out); err == nil && len(out.Nodes) > 0 {
			g.host.PostHubUIUpdate(func() {
				g.ApplyMeshNodesSnapshot(out.Nodes)
				g.host.InvalidateAllWindows()
			})
			return
		}
		g.host.PostHubUIUpdate(func() {
			g.SyncRemoteHostsFromLocalServer()
		})
	}()
}

func (g *Manager) ConnectRemoteHostAsync(serverID string) {
	g.RetryRemoteHostAsync(serverID)
}

func (g *Manager) WakeIdleRemoteHostConnect(serverID string) {
	if !g.HasControlBackendFor(LocalServerID) {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == "" || sid == LocalServerID {
		return
	}
	now := time.Now()
	const minIdleProbeInterval = 10 * time.Second
	g.rt.Mu.Lock()
	st := g.rt.Nodes[sid]
	if st == nil || st.Record.Disabled || st.Connected || st.Connecting || st.AuthFailed {
		g.rt.Mu.Unlock()
		return
	}
	if st.Presence.State == kongproto.NodePresenceStopped || st.Presence.State == kongproto.NodePresenceSleeping {
		g.rt.Mu.Unlock()
		return
	}
	if !st.LastIdleProbeAt.IsZero() && now.Sub(st.LastIdleProbeAt) < minIdleProbeInterval {
		g.rt.Mu.Unlock()
		return
	}
	st.LastIdleProbeAt = now
	g.rt.Mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.MeshNodesListOutput
		in := kongrpc.MeshPeersReconcileInput{HostID: sid, ProbeOnce: true}
		if _, err := g.CallServerNode(ctx, LocalServerID, "mesh.peers.reconcile", in, &out); err == nil && len(out.Nodes) > 0 {
			g.host.PostHubUIUpdate(func() {
				g.ApplyMeshNodesSnapshot(out.Nodes)
				g.host.InvalidateAllWindows()
			})
		}
	}()
}

func (g *Manager) ShutdownRemoteHub() {
	g.rt.Mu.Lock()
	for _, st := range g.rt.Nodes {
		if st != nil && !st.Summary.IsIngress {
			st.Connected = false
			st.Connecting = false
		}
	}
	g.rt.Mu.Unlock()
	g.BumpStateRev()
}

func (g *Manager) NotifyNetworkPathChanged() {
	if g == nil || g.host.IsAllowQuit() {
		return
	}
	g.rt.Mu.RLock()
	mc := g.rt.MobileConnector
	g.rt.Mu.RUnlock()
	if notifier, ok := mc.(interface{ NotifyNetworkChanged() }); ok && notifier != nil {
		notifier.NotifyNetworkChanged()
	}
	g.SyncRemoteHostsFromLocalServer()
	g.host.NotifyRemoteDesktopNetworkOrHostReady("")
}

func (g *Manager) PingRemoteHost(serverID string) {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID || !g.HasControlBackendFor(sid) {
		return
	}
	g.rt.Mu.Lock()
	if st := g.rt.Nodes[sid]; st != nil {
		st.Pinging = true
		st.PingErr = ""
	}
	g.rt.Mu.Unlock()
	g.BumpStateRev()
	g.host.InvalidateAllWindows()

	go func() {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var stResp kongproto.ServerStatus
		_, err := g.CallServerNode(ctx, sid, "server.status", nil, &stResp)
		rtt := time.Since(start).Milliseconds()
		g.host.PostHubUIUpdate(func() {
			g.rt.Mu.Lock()
			if st := g.rt.Nodes[sid]; st != nil {
				st.Pinging = false
				if err != nil {
					st.PingErr = err.Error()
				} else {
					st.PingErr = ""
					st.RttMs = rtt
					st.Status = stResp
					st.Connected = true
				}
			}
			g.rt.Mu.Unlock()
			g.BumpStateRev()
			g.host.InvalidateAllWindows()
			if err == nil {
				g.host.NotifyRemoteDesktopNetworkOrHostReady(sid)
			}
		})
	}()
}

func (g *Manager) PingAllEndpointsAsync(serverID string) {
	g.PingRemoteHost(serverID)
}

func (g *Manager) PingSingleEndpointAsync(serverID string, _ int) {
	g.PingRemoteHost(serverID)
}

// ActiveIngressLinkStats snapshots live link path, RTT, and cumulative bytes
// for the client's direct connection to its active ingress gateway.
func (g *Manager) ActiveIngressLinkStats() (kongrpc.LinkDirectionStats, bool) {
	if g == nil {
		return kongrpc.LinkDirectionStats{}, false
	}
	cli := g.ActiveKongdClient()
	if cli == nil || !cli.Connected() {
		return kongrpc.LinkDirectionStats{}, false
	}
	ls := cli.LinkStats()
	_, _, gwRoute, gwRTT, _ := g.ActiveGatewaySummary()
	tr := strings.ToLower(strings.TrimSpace(ls.Transport))
	if tr == "" || tr == "tcp" || tr == "https" {
		if r := strings.ToLower(strings.TrimSpace(gwRoute)); r != "" {
			tr = r
		}
	}
	if tr == "tsnet" || tr == "tailnet" || tr == "tailnet-serve" {
		tr = "tailscale"
	}
	pathKind := strings.ToLower(strings.TrimSpace(ls.PathKind))
	if pathKind == "" {
		switch tr {
		case "relay":
			pathKind = "relay"
		default:
			pathKind = "direct"
		}
	}
	rtt := ls.RTTMs
	if rtt <= 0 && gwRTT > 0 {
		rtt = int(gwRTT)
	}
	return kongrpc.LinkDirectionStats{
		Connected:       true,
		Transport:       tr,
		PathKind:        pathKind,
		RTTMs:           rtt,
		TxBytes:         ls.TxBytes,
		RxBytes:         ls.RxBytes,
		ConnectedAtMs:   ls.ConnectedAtMs,
		CurrentMTU:      ls.CurrentMTU,
		SentPackets:     ls.SentPackets,
		LostPackets:     ls.LostPackets,
		BandwidthEstBps: ls.BandwidthEstBps,
	}, true
}
