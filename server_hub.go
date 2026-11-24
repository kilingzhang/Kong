package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentsvc"
	"kong/internal/irohp2p"
	"kong/internal/kongd"
	"kong/internal/kongnet/session"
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

// qualifyServerEntityID namespaces remote project/session/terminal IDs as `@<serverID>/<rawID>`
// while keeping `"local"` IDs untouched for 100% backward compatibility with existing preferences and layouts.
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
// Unprefixed IDs belong to `"local"`.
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
	// Require at least two labels (e.g. "tail123.ts.net" or "ts.example.net")
	// to avoid overly broad matches on single-label suffixes.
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
	switch strings.ToLower(strings.TrimSpace(you.Kind)) {
	case "tailscale_owner", "tailscale_identified":
		return true
	}
	return false
}

func isTailscaleIPAddr(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
	}
	return len(ip) == net.IPv6len && ip[0] == 0xfd && ip[1] == 0x7a && ip[2] == 0x11 && ip[3] == 0x5c && ip[4] == 0xa1 && ip[5] == 0xe0
}

func isLANIPAddr(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if isTailscaleIPAddr(ip) {
		return false
	}
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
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
		if conn.transportKind == "relay" || conn.transportKind == "p2p" {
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

// isInsecureRemoteEndpoint reports whether an endpoint sends traffic in cleartext over a non-loopback network.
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

type endpointRouteState struct {
	Endpoint     string
	Transport    string
	IrohPathKind string // "direct", "relay", "mixed" when connected over Iroh P2P
	Active       bool
	Probing      bool
	RTTMs        int64
	LastErr      string
	CheckedAt    time.Time
}

type serverConnState struct {
	record            kongd.HostRecord
	client            *kongd.Client
	clientID          string
	connecting        bool
	connectDone       chan struct{}
	connected         bool
	installing        bool
	needsInstall      bool
	activeEndpoint    string
	activeRouteIdx    int
	lastRouteIdx      int
	routes            []endpointRouteState
	transportKind     string
	irohPathKind      string
	rttMs             int64
	pinging           bool
	pingErr           string
	status             kongd.ServerStatus
	agentIndex         agentsvc.IndexSnapshot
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
	terminals         []termsvc.SessionInfo
	lastErr              string
	disconnectCount      int
	lastDisconnectReason string
	lastDisconnectAt     time.Time
	gen                  uint64
	retryAttempt      int
	cloudRefreshTried bool
	stopRequested     bool
}

func (st *serverConnState) finishConnect() {
	st.connecting = false
	if st.connectDone != nil {
		close(st.connectDone)
		st.connectDone = nil
	}
}

type cachedHostSnapshot struct {
	HostID        string                 `json:"host_id,omitempty"`
	TransportKind string                 `json:"transport_kind,omitempty"`
	AgentIndex    agentsvc.IndexSnapshot `json:"agent_index"`
	UpdatedAt     string                 `json:"updated_at,omitempty"`
}

type remoteHostsCacheFile struct {
	Version   int                           `json:"version"`
	Snapshots map[string]cachedHostSnapshot `json:"snapshots"`
}

type remoteHostStore interface {
	PutHost(context.Context, kongd.HostRecord) (kongd.HostsPutOutput, error)
	ApplyRegistryHost(context.Context, kongd.HostRecord, bool) (kongd.HostsPutOutput, error)
	ListHosts(context.Context) (kongd.HostsListOutput, error)
	RemoveHost(context.Context, string, string) (kongd.HostsRemoveOutput, error)
	PairHost(context.Context, kongd.HostsPairInput) (kongd.HostsPutOutput, error)
	DiscoverHosts(context.Context) (kongd.HostsDiscoverOutput, error)
}

// serverHub manages the 1-to-N connection pool (`local` + N remote `HostRecord`s),
// Happy Eyeballs multi-endpoint dialing, route health tracking, and index merging.
type serverHub struct {
	mu              sync.RWMutex
	hosts           []kongd.HostRecord
	hostsHash       string
	hostsDiags      []string
	conns           map[string]*serverConnState
	localAgentIndex agentsvc.IndexSnapshot
	activeServerID  string // currently targeted server for New Project / New Terminal when no session is focused
	pairedClients   []kongd.PairedClientSummary
	clientHosts     remoteHostStore
	failbackTimer   *time.Timer
	failbackGen     uint64
}

func newServerHub() serverHub {
	return serverHub{
		conns:          make(map[string]*serverConnState),
		activeServerID: localServerID,
	}
}

func (a *app) remoteHostsSnapshot() []kongd.HostRecord {
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	return slices.Clone(a.hub.hosts)
}

func (a *app) hasRemoteHosts() bool {
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	return len(a.hub.hosts) > 0
}

func (a *app) remoteConnSnapshot(serverID string) (serverConnState, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return serverConnState{
			record: kongd.HostRecord{
				ID:    localServerID,
				Label: "Local",
			},
			client:         a.server.client,
			connecting:     a.server.connecting,
			connected:      a.server.connected,
			activeEndpoint: a.server.status.Endpoint,
			transportKind:  "local",
			status:         a.server.status,
			lastErr:        a.server.lastErr,
		}, true
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	st, ok := a.hub.conns[sid]
	if !ok || st == nil {
		return serverConnState{}, false
	}
	cp := *st
	cp.routes = slices.Clone(st.routes)
	return cp, true
}

// displayHostLabel formats a host label for UI display by stripping any
// redundant "kong-" prefix when a non-empty suffix remains.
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
		return a.msg().HostLocalLabel()
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	if st, ok := a.hub.conns[sid]; ok && st != nil && strings.TrimSpace(st.record.Label) != "" {
		return displayHostLabel(st.record.Label)
	}
	for _, h := range a.hub.hosts {
		if h.ID == sid && strings.TrimSpace(h.Label) != "" {
			return displayHostLabel(h.Label)
		}
	}
	return displayHostLabel(sid)
}

func (a *app) serverClientFor(serverID string) *kongd.Client {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		if a.server.connected {
			return a.server.client
		}
		return nil
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	if st := a.hub.conns[sid]; st != nil && st.connected {
		return st.client
	}
	return nil
}

// isSameLocalHost checks persistent `host_id` equivalence so local filesystem fast-paths
// are ONLY used when the target server actually shares this Mac's `kongd` host identity.
func (a *app) isSameLocalHost(serverID string) bool {
	if !platformDesktop {
		return false
	}
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return true
	}
	localHID := strings.TrimSpace(a.server.status.HostID)
	if localHID == "" {
		return false
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	st := a.hub.conns[sid]
	if st == nil {
		return false
	}
	remoteHID := strings.TrimSpace(st.status.HostID)
	if remoteHID == "" {
		remoteHID = strings.TrimSpace(st.record.HostID)
	}
	return remoteHID != "" && remoteHID == localHID
}

func (a *app) shouldUseRemoteFS(serverID string) bool {
	return !a.isSameLocalHost(serverID)
}

func (a *app) loadRemoteHostsCache() {
	cachePath := remoteHostsCachePath()
	if cachePath == "" {
		return
	}
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		return
	}
	var file remoteHostsCacheFile
	if json.Unmarshal(raw, &file) != nil || len(file.Snapshots) == 0 {
		return
	}
	a.hub.mu.Lock()
	for sid, snap := range file.Snapshots {
		if st := a.hub.conns[sid]; st != nil && !st.connected {
			if st.status.HostID == "" {
				st.status.HostID = snap.HostID
			}
			if snap.TransportKind != "" && (st.transportKind == "" || (snap.TransportKind == "tailscale" && st.transportKind == "https")) {
				st.transportKind = snap.TransportKind
			}
			if len(st.agentIndex.Projects) == 0 && len(st.agentIndex.Sessions) == 0 {
				st.agentIndex = qualifyAgentIndex(sid, agentsvc.ProjectIndexForWire(snap.AgentIndex))
			}
		}
	}
	a.hub.mu.Unlock()
}

func (a *app) saveRemoteHostsCacheAsync() {
	cachePath := remoteHostsCachePath()
	if cachePath == "" {
		return
	}
	a.hub.mu.RLock()
	out := remoteHostsCacheFile{
		Version:   1,
		Snapshots: make(map[string]cachedHostSnapshot, len(a.hub.conns)),
	}
	for sid, st := range a.hub.conns {
		if st == nil {
			continue
		}
		out.Snapshots[sid] = cachedHostSnapshot{
			HostID:        firstNonEmptyString(st.status.HostID, st.record.HostID),
			TransportKind: st.transportKind,
			AgentIndex:    agentsvc.ProjectIndexForWire(st.agentIndex),
			UpdatedAt:     time.Now().UTC().Format(time.RFC3339),
		}
	}
	a.hub.mu.RUnlock()

	if !a.runtimeReady && !a.persistSettings {
		return
	}
	writeCache := func() {
		data, err := json.Marshal(out)
		if err != nil {
			return
		}
		dir := filepath.Dir(cachePath)
		if os.MkdirAll(dir, 0700) != nil {
			return
		}
		f, err := os.CreateTemp(dir, ".remote_hosts_cache-*.tmp")
		if err != nil {
			return
		}
		tmpName := f.Name()
		_, wErr := f.Write(data)
		_ = f.Chmod(0600)
		cErr := f.Close()
		if wErr != nil || cErr != nil {
			_ = os.Remove(tmpName)
			return
		}
		if os.Rename(tmpName, cachePath) != nil {
			_ = os.Remove(tmpName)
		}
	}
	if a.runtimeReady {
		go writeCache()
	} else {
		writeCache()
	}
}

func remoteHostsCachePath() string {
	p := strings.TrimSpace(preferencesPath())
	if p == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(p), "remote_hosts_cache.json")
}

// syncRemoteHostsFromLocalServer loads the merged `hosts.list` from the local `kongd`
// and reconciles background remote connections.
func (a *app) syncRemoteHostsFromLocalServer() {
	client := a.server.client
	if !a.server.connected || client == nil {
		return
	}
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := client.ListHosts(ctx)
		if err != nil {
			return
		}
		paired, _ := client.ListPairedClients(ctx)
		mygo.RunOnMain(func() {
			if a.server.gen != gen {
				return
			}
			a.hub.mu.Lock()
			a.hub.pairedClients = paired
			a.hub.mu.Unlock()
			a.applyHostsListOutput(out)
		})
	}()
}

func waitingForICloudCredential(rec kongd.HostRecord) bool {
	return rec.RegistryManaged &&
		strings.EqualFold(strings.TrimSpace(rec.Source), "icloud") &&
		strings.TrimSpace(rec.Token) == ""
}

// isTokenFreeTailscaleServeEndpoint reports whether ep is a Tailscale Serve
// domain endpoint on :443 where Tailscale identity admission works without a
// paired bearer token (unlike raw Tailscale IP:directPort, LAN, P2P, or Relay).
func isTokenFreeTailscaleServeEndpoint(ep string) bool {
	if kongd.TransportForEndpoint(ep) != "tailscale" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(ep))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
	default:
		return false
	}
	host := strings.Trim(strings.TrimSpace(u.Hostname()), "[]")
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	port := strings.TrimSpace(u.Port())
	return port == "" || port == "443"
}

func dialableEndpointsForHost(rec kongd.HostRecord) []string {
	if !waitingForICloudCredential(rec) {
		return rec.Endpoints
	}
	var out []string
	for _, ep := range rec.Endpoints {
		if isTokenFreeTailscaleServeEndpoint(ep) {
			out = append(out, ep)
		}
	}
	return out
}

func (a *app) applyHostsListOutput(out kongd.HostsListOutput) {
	localNet := a.server.status.Network
	a.hub.mu.Lock()
	a.hub.hosts = out.Hosts
	a.hub.hostsHash = out.Hash
	a.hub.hostsDiags = out.Diagnostics

	wanted := make(map[string]kongd.HostRecord, len(out.Hosts))
	for _, h := range out.Hosts {
		wanted[h.ID] = h
	}

	var toClose []*kongd.Client
	toDisconnectRemote := make(map[string]bool)
	for id, st := range a.hub.conns {
		rec, exists := wanted[id]
		if !exists || rec.Disabled {
			if st.connected {
				toDisconnectRemote[id] = true
			}
			st.gen++
			st.stopRequested = true
			st.finishConnect()
			st.connected = false
			if st.client != nil {
				toClose = append(toClose, st.client)
				st.client = nil
			}
			if !exists {
				delete(a.hub.conns, id)
				if a.settings.remoteDevices != nil {
					delete(a.settings.remoteDevices, id)
				}
			} else {
				st.record = rec
			}
		}
	}

	var toConnect []string
	for _, rec := range out.Hosts {
		st := a.hub.conns[rec.ID]
		if st == nil {
			st = &serverConnState{
				record:         rec,
				activeRouteIdx: -1,
				lastRouteIdx:   -1,
				routes:         buildInitialRouteStates(rec.Endpoints, localNet),
			}
			if len(rec.Endpoints) > 0 {
				st.transportKind = classifyEndpointTransportWithNetwork(rec.Endpoints[0], localNet)
			}
			a.hub.conns[rec.ID] = st
			if !rec.Disabled && len(dialableEndpointsForHost(rec)) > 0 {
				toConnect = append(toConnect, rec.ID)
			}
			continue
		}
		rawEndpointsChanged := !slices.Equal(st.record.Endpoints, rec.Endpoints)
		irohDirectChanged := !slices.Equal(st.record.IrohDirectAddrs, rec.IrohDirectAddrs)
		credentialChanged := st.record.Token != rec.Token ||
			st.record.RelayURL != rec.RelayURL ||
			st.record.TLSFingerprint != rec.TLSFingerprint ||
			st.record.SSHAgent != rec.SSHAgent ||
			st.record.RegistryAccount != rec.RegistryAccount ||
			st.record.RegistryCredentialVersion != rec.RegistryCredentialVersion
		endpointsChanged := rawEndpointsChanged || credentialChanged
		wasDisabled := st.record.Disabled
		st.record = rec
		if irohDirectChanged && len(rec.IrohDirectAddrs) > 0 {
			for _, ep := range rec.Endpoints {
				if irohID, _, ok := kongd.ParseP2PTarget(ep); ok && irohID != "" {
					kongd.AddSharedIrohPeerAddr(irohp2p.PeerAddr{
						EndpointID:  irohID,
						RelayURL:    strings.TrimSpace(rec.IrohRelayURL),
						DirectAddrs: slices.Clone(rec.IrohDirectAddrs),
					})
					break
				}
			}
		}
		// Keep a healthy active connection alive when endpoints only grew or reordered
		// (e.g. LAN address discovered while connected over P2P/Relay): refresh routes
		// and let background probing fail back smoothly instead of interrupting streams.
		keepLiveConn := st.connected && !credentialChanged && st.activeEndpoint != "" && slices.Contains(rec.Endpoints, st.activeEndpoint)
		if (rawEndpointsChanged || credentialChanged) && !keepLiveConn {
			if st.connected {
				toDisconnectRemote[rec.ID] = true
			}
			st.gen++
			st.finishConnect()
			st.connected = false
			st.activeEndpoint = ""
			st.rttMs = 0
			st.pinging = false
			st.pingErr = ""
			if st.client != nil {
				toClose = append(toClose, st.client)
				st.client = nil
			}
			if rawEndpointsChanged {
				st.routes = buildInitialRouteStates(rec.Endpoints, localNet)
				st.activeRouteIdx = -1
				if len(rec.Endpoints) > 0 {
					st.transportKind = classifyEndpointTransportWithNetwork(rec.Endpoints[0], localNet)
				} else {
					st.transportKind = ""
				}
			}
		} else if keepLiveConn && rawEndpointsChanged {
			st.routes = buildInitialRouteStates(rec.Endpoints, localNet)
			st.activeRouteIdx = slices.Index(rec.Endpoints, st.activeEndpoint)
			if st.activeRouteIdx >= 0 && st.activeRouteIdx < len(st.routes) {
				st.routes[st.activeRouteIdx].Active = true
				st.routes[st.activeRouteIdx].RTTMs = st.rttMs
				st.routes[st.activeRouteIdx].IrohPathKind = st.irohPathKind
			}
			endpointsChanged = false
		}
		if wasDisabled {
			st.retryAttempt = 0
			st.cloudRefreshTried = false
		}
		if len(dialableEndpointsForHost(rec)) > 0 && !rec.Disabled &&
			(endpointsChanged || wasDisabled || (!st.connected && !st.connecting)) {
			toConnect = append(toConnect, rec.ID)
		}
	}
	a.hub.mu.Unlock()

	if sid := a.agent.machineFilterID; sid != "" {
		if _, exists := wanted[sid]; len(out.Hosts) == 0 || (sid != localServerID && !exists) {
			a.agentSelectMachineFilter("")
		}
	}
	a.loadRemoteHostsCache()
	for _, cli := range toClose {
		go cli.Close(context.Background())
	}
	for sid := range toDisconnectRemote {
		a.onRemoteHostAgentDisconnected(sid)
		a.onRemoteHostTerminalsDisconnected(sid)
	}
	for _, sid := range toConnect {
		a.connectRemoteHostAsync(sid)
	}
	a.reconcilePendingCloudCredentialRetry()
	a.syncDiscoveredHostsWithCloudRegistry()
	a.rebuildMergedAgentIndex()
	a.syncMobileKeepAlive()
	a.syncLiveActivityTokensToAllServers()
	a.invalidateAllWindows()
}

func isGenericClientLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "", "kong", "kong.app", "kong desktop", "kong mobile", "icloud mesh":
		return true
	default:
		return false
	}
}

func (a *app) localDeviceName() string {
	a.cloudMesh.mu.Lock()
	cached := strings.TrimSpace(a.cloudMesh.localDeviceName)
	a.cloudMesh.mu.Unlock()
	if !isGenericClientLabel(cached) {
		return cached
	}
	if a.isDesktopPlatform() {
		if lbl := strings.TrimSpace(a.server.status.HostLabel); !isGenericClientLabel(lbl) {
			return lbl
		}
		if host, err := os.Hostname(); err == nil {
			host = strings.TrimSpace(strings.TrimSuffix(host, ".local"))
			if !isGenericClientLabel(host) {
				return host
			}
		}
	}
	return ""
}

func (a *app) remoteClientLabel() string {
	if label := strings.TrimSpace(a.prefs.Server.ClientLabel); !isGenericClientLabel(label) {
		return label
	}
	if name := a.localDeviceName(); name != "" {
		return name
	}
	if a.isDesktopPlatform() {
		return "Kong Desktop"
	}
	return "Kong Mobile"
}

const (
	directDialTimeout        = 4 * time.Second
	remoteHTTPSDialTimeout   = 12 * time.Second
	p2pDialTimeout           = kongd.IrohP2PDialTimeout
	relayDialTimeout         = 12 * time.Second
	sshDialTimeout           = 45 * time.Second
	tier1DialStagger         = 250 * time.Millisecond
	tier2DialStagger         = 1500 * time.Millisecond
	fastLANShortCircuitRTTMs = 20
	failbackDebounce         = 800 * time.Millisecond
	remoteHostRetryBaseDelay     = 1500 * time.Millisecond
	remoteHostRetryMaxDelay      = 60 * time.Second
	remoteHostIdleRetryMaxDelay  = 5 * time.Minute
	remoteHostIdleRetryThreshold = 6
)

func buildInitialRouteStates(endpoints []string, localNet kongd.NetworkStatus) []endpointRouteState {
	routes := make([]endpointRouteState, 0, len(endpoints))
	for _, raw := range endpoints {
		ep := strings.TrimSpace(raw)
		if ep == "" {
			continue
		}
		routes = append(routes, endpointRouteState{
			Endpoint:  ep,
			Transport: classifyEndpointTransportWithNetwork(ep, localNet),
		})
	}
	return routes
}

func fastResumeTimeoutForEndpoint(ep string) time.Duration {
	switch kongd.TransportForEndpoint(ep) {
	case "p2p":
		return 18 * time.Second
	case "ssh":
		return 20 * time.Second
	case "relay", "tailscale", "https":
		return 12 * time.Second
	default:
		return 5 * time.Second
	}
}

func dialTimeoutForEndpoint(ep string) time.Duration {
	switch kongd.TransportForEndpoint(ep) {
	case "ssh":
		return sshDialTimeout
	case "p2p":
		return p2pDialTimeout
	case "relay":
		return relayDialTimeout
	case "tailscale", "https":
		return remoteHTTPSDialTimeout
	default:
		return directDialTimeout
	}
}

func (a *app) runHubUIUpdate(fn func()) {
	if a.runtimeReady {
		mygo.RunOnMain(fn)
	} else {
		fn()
	}
}

func (a *app) remoteClientOptions(sid string, connTag *atomic.Uint64, rec kongd.HostRecord, ep string) (kongd.ClientOptions, error) {
	stateDir := a.server.cfg.StateDir
	clientLabel := a.remoteClientLabel()
	if (rec.RegistryManaged || strings.EqualFold(strings.TrimSpace(rec.Source), "icloud")) &&
		(strings.TrimSpace(rec.Token) != "" || strings.TrimSpace(rec.RelayURL) != "") {
		// Iroh p2p://<64-hex> authenticates the remote peer directly via its Ed25519 public key.
		if irohID, _, isP2P := kongd.ParseP2PTarget(ep); !isP2P || irohID == "" {
			if fp, ok := kongd.NormalizeTLSFingerprint(rec.TLSFingerprint); !ok || fp == "" {
				return kongd.ClientOptions{}, fmt.Errorf("iCloud credential requires a pinned TLS fingerprint")
			}
		}
	}
	opts := kongd.ClientOptions{
		Config:          kongd.Config{StateDir: stateDir},
		Endpoint:        ep,
		HostLabel:       rec.Label,
		TLSFingerprint:  rec.TLSFingerprint,
		SSHAgent:        rec.SSHAgent,
		AskpassHandler:  a.sshPrompts.HandlerForHost(sid, rec.Label),
		BearerToken:     rec.Token,
		P2PDial:         a.hostTransportDialer(rec, ep),
		WantDataTickets: true,
		LiteBootstrap:   true,
		AgentIndexDelta: true,
		ClientLabel:     clientLabel,
		ClientKind:      "app",
		AutoStart:       false,
	}
	if connTag != nil {
		opts.OnFailure = func(f kongd.ClientFailure) {
			if connTag.Load() != 0 {
				a.recordControlFailure(sid, f)
			}
		}
		opts.OnEvent = func(ev kongd.SequencedEvent) {
			tag := connTag.Load()
			if tag == 0 {
				return
			}
			a.postHubUIUpdate(func() {
				a.handleRemoteHostEvent(sid, tag, ev)
			})
		}
		opts.OnDisconnect = func(dErr error) {
			tag := connTag.Load()
			if tag == 0 {
				return
			}
			a.postHubUIUpdate(func() {
				a.handleRemoteHostDisconnect(sid, tag, dErr)
			})
		}
	}
	return opts, nil
}

// probeSingleEndpoint opens a control WebSocket without running server.bootstrap,
// verifies host identity via a lightweight server.status round trip, and returns
// the live control client together with its measured RTT in milliseconds.
func (a *app) probeSingleEndpoint(ctx context.Context, sid string, connTag *atomic.Uint64, rec kongd.HostRecord, ep string) (*kongd.Client, kongd.ServerStatus, int64, error) {
	opts, err := a.remoteClientOptions(sid, connTag, rec, ep)
	if err != nil {
		return nil, kongd.ServerStatus{}, 0, err
	}
	c, err := kongd.ConnectControl(ctx, opts)
	if err != nil {
		return nil, kongd.ServerStatus{}, 0, err
	}
	start := time.Now()
	st, err := c.ServerStatus(ctx)
	rtt := max(time.Since(start).Milliseconds(), 1)
	if err != nil {
		c.Close(context.Background())
		return nil, kongd.ServerStatus{}, 0, err
	}
	if strings.TrimSpace(rec.HostID) != "" && strings.TrimSpace(st.HostID) != strings.TrimSpace(rec.HostID) {
		c.Close(context.Background())
		return nil, kongd.ServerStatus{}, 0, fmt.Errorf("host identity mismatch: wanted %s, connected to %s", rec.HostID, st.HostID)
	}
	return c, st, rtt, nil
}

func (a *app) connectSingleEndpoint(ctx context.Context, sid string, connTag *atomic.Uint64, rec kongd.HostRecord, ep string) (*kongd.Client, kongd.BootstrapOutput, int64, error) {
	opts, err := a.remoteClientOptions(sid, connTag, rec, ep)
	if err != nil {
		return nil, kongd.BootstrapOutput{}, 0, err
	}
	connectStarted := time.Now()
	c, b, err := kongd.Connect(ctx, opts)
	if err != nil {
		return c, b, 0, err
	}
	if strings.TrimSpace(rec.HostID) != "" && strings.TrimSpace(b.ServerStatus.HostID) != strings.TrimSpace(rec.HostID) {
		c.Close(context.Background())
		return nil, kongd.BootstrapOutput{}, 0, fmt.Errorf("host identity mismatch: wanted %s, connected to %s", rec.HostID, b.ServerStatus.HostID)
	}
	if len(rec.Endpoints) <= 1 {
		// Single-endpoint host: kongd.Connect already completed hello +
		// server.bootstrap, so skip an extra server.status round trip.
		return c, b, max(time.Since(connectStarted).Milliseconds(), 1), nil
	}
	rtt, pingErr := measureRemotePing(ctx, c)
	if pingErr != nil {
		c.Close(context.Background())
		return nil, kongd.BootstrapOutput{}, 0, pingErr
	}
	return c, b, max(rtt, 1), nil
}

// retryRemoteHostAsync resets retry backoff on explicit user action and
// immediately dials the host again.
func (a *app) retryRemoteHostAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		if platformDesktop {
			a.connectServerAsync()
		}
		return
	}
	var triggerCloud bool
	a.hub.mu.Lock()
	if st := a.hub.conns[sid]; st != nil {
		st.retryAttempt = 0
		st.cloudRefreshTried = false
		st.lastErr = ""
		if st.record.RegistryManaged {
			triggerCloud = true
		}
	}
	a.hub.mu.Unlock()
	if triggerCloud {
		a.triggerCloudMeshSync()
	}
	a.connectRemoteHostAsync(sid)
}

// connectRemoteHostAsync starts every selected route in parallel, activates the
// first usable connection, then keeps probing in the background so a later route
// can replace it when its Kong service RTT is lower.
func (a *app) connectRemoteHostAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		if platformDesktop {
			a.connectServerAsync()
		}
		return
	}
	a.startRemoteHostConnect(sid, nil)
}

func (a *app) startRemoteHostConnect(sid string, shouldConnect func(*serverConnState) bool) {
	localNet := a.server.status.Network
	a.hub.mu.Lock()
	st := a.hub.conns[sid]
	if st == nil || st.record.Disabled || len(dialableEndpointsForHost(st.record)) == 0 ||
		a.allowQuit || (shouldConnect != nil && !shouldConnect(st)) {
		a.hub.mu.Unlock()
		return
	}
	st.finishConnect()
	st.gen++
	gen := st.gen
	st.stopRequested = false
	st.connecting = true
	st.connectDone = make(chan struct{})
	st.needsInstall = false
	st.lastErr = ""
	st.pinging = false
	st.pingErr = ""
	st.activeRouteIdx = -1
	st.routes = buildInitialRouteStates(st.record.Endpoints, localNet)
	waitingKey := waitingForICloudCredential(st.record)
	for i := range st.routes {
		if !waitingKey || isTokenFreeTailscaleServeEndpoint(st.routes[i].Endpoint) {
			st.routes[i].Probing = true
			break
		}
	}
	rec := st.record
	routesSnapshot := slices.Clone(st.routes)
	oldClient := st.client
	st.client = nil
	st.connected = false
	a.hub.mu.Unlock()

	if oldClient != nil {
		go oldClient.Close(context.Background())
	}
	a.syncMobileKeepAlive()
	a.invalidateAllWindows()

	if len(routesSnapshot) == 0 {
		a.hub.mu.Lock()
		if cur := a.hub.conns[sid]; cur == st && cur.gen == gen {
			cur.finishConnect()
		}
		a.hub.mu.Unlock()
		return
	}

	go func() {
		raceCtx, cancelRace := context.WithCancel(context.Background())
		defer cancelRace()

		type attemptResult struct {
			idx     int
			ep      string
			client  *kongd.Client
			boot    kongd.BootstrapOutput
			rttMs   int64
			err     error
			missing bool
			tag     *atomic.Uint64
		}

		resCh := make(chan attemptResult, len(routesSnapshot))
		var wg sync.WaitGroup

		// Group route indices into staggered tiers (Tier 0: LAN, Tier 1: P2P/Tailscale/HTTPS, Tier 2: Relay/SSH).
		// While an iCloud-imported host is still waiting for its bearer token, only dial
		// token-free Tailscale Serve endpoints; token-required routes activate once the grant arrives.
		var tierIndices [3][]int
		for i, r := range routesSnapshot {
			if waitingKey && !isTokenFreeTailscaleServeEndpoint(r.Endpoint) {
				continue
			}
			tier := kongd.TransportTier(r.Transport)
			if tier < 0 {
				tier = 0
			} else if tier > 2 {
				tier = 2
			}
			tierIndices[tier] = append(tierIndices[tier], i)
		}

		var tierDone [3]chan struct{}
		for t := range tierDone {
			tierDone[t] = make(chan struct{})
		}
		var tierRemaining [3]atomic.Int32
		for t := range tierIndices {
			tierRemaining[t].Store(int32(len(tierIndices[t])))
			if len(tierIndices[t]) == 0 {
				close(tierDone[t])
			}
		}

		launchTier := func(tier int) {
			for _, idx := range tierIndices[tier] {
				r := routesSnapshot[idx]
				a.hub.mu.RLock()
				cur := a.hub.conns[sid]
				canceled := cur == nil || cur.gen != gen || cur.stopRequested || a.allowQuit
				a.hub.mu.RUnlock()
				if canceled || raceCtx.Err() != nil {
					if tierRemaining[tier].Add(-1) == 0 {
						close(tierDone[tier])
					}
					continue
				}
				wg.Add(1)
				go func(routeIdx int, ep string, tierIdx int) {
					defer wg.Done()
					defer func() {
						if tierRemaining[tierIdx].Add(-1) == 0 {
							close(tierDone[tierIdx])
						}
					}()
					var tag atomic.Uint64
					dialCtx, dialCancel := context.WithTimeout(raceCtx, dialTimeoutForEndpoint(ep))
					defer dialCancel()
					c, b, rtt, err := a.connectSingleEndpoint(dialCtx, sid, &tag, rec, ep)
					resCh <- attemptResult{
						idx:     routeIdx,
						ep:      ep,
						client:  c,
						boot:    b,
						rttMs:   rtt,
						err:     err,
						missing: remoteServerMissing(err),
						tag:     &tag,
					}
				}(idx, r.Endpoint, tier)
			}
		}

		// Launch staggered tiers in a coordinator goroutine so the collector loop
		// immediately activates the first winner and cancels slower tiers.
		wg.Add(1)
		go func() {
			defer wg.Done()
			if len(tierIndices[0]) > 0 {
				launchTier(0)
			}
			if len(tierIndices[1]) > 0 {
				if len(tierIndices[0]) > 0 {
					timer := time.NewTimer(tier1DialStagger)
					select {
					case <-raceCtx.Done():
						timer.Stop()
						return
					case <-tierDone[0]:
						timer.Stop()
					case <-timer.C:
					}
				}
				if raceCtx.Err() != nil {
					return
				}
				launchTier(1)
			}
			if len(tierIndices[2]) > 0 {
				if len(tierIndices[0]) > 0 || len(tierIndices[1]) > 0 {
					wait := tier2DialStagger
					if len(tierIndices[0]) > 0 && len(tierIndices[1]) > 0 {
						wait = tier2DialStagger - tier1DialStagger
					}
					timer := time.NewTimer(wait)
					waitPrev := tierDone[1]
					if len(tierIndices[1]) == 0 {
						waitPrev = tierDone[0]
					}
					select {
					case <-raceCtx.Done():
						timer.Stop()
						return
					case <-waitPrev:
						timer.Stop()
					case <-timer.C:
					}
				}
				if raceCtx.Err() != nil {
					return
				}
				launchTier(2)
			}
		}()

		go func() {
			wg.Wait()
			close(resCh)
		}()

		var missingRemoteBinary bool
		for resCh != nil {
			res, ok := <-resCh
			if !ok {
				resCh = nil
				continue
			}
			now := time.Now()
			routesSnapshot[res.idx].Probing = false
			routesSnapshot[res.idx].CheckedAt = now
			if res.err != nil {
				if !errors.Is(res.err, context.Canceled) {
					routesSnapshot[res.idx].LastErr = res.err.Error()
				}
				if res.missing {
					missingRemoteBinary = true
				}
				continue
			}

			routesSnapshot[res.idx].RTTMs = res.rttMs
			routesSnapshot[res.idx].LastErr = ""
			cancelRace()
			for i := range routesSnapshot {
				routesSnapshot[i].Probing = false
				routesSnapshot[i].Active = i == res.idx
			}
			irohPath := ""
			if pi, ok := res.client.IrohPathInfo(); ok {
				irohPath = pi.PathKind
				routesSnapshot[res.idx].IrohPathKind = irohPath
			}
			res.tag.Store(gen)
			activated := make(chan bool, 1)
			var winningTransport string
			a.runHubUIUpdate(func() {
				a.hub.mu.Lock()
				cur := a.hub.conns[sid]
				if cur == nil || cur.gen != gen || cur.stopRequested || a.allowQuit {
					a.hub.mu.Unlock()
					res.tag.Store(0)
					activated <- false
					return
				}
				sameEpoch := sameKongdProcessEpoch(cur.status, res.boot.ServerStatus)
				cur.finishConnect()
				cur.client = res.client
				cur.clientID = strings.TrimSpace(res.boot.ClientID)
				cur.connected = true
				cur.retryAttempt = 0
				cur.cloudRefreshTried = false
				cur.needsInstall = false
				cur.lastErr = ""
				cur.activeRouteIdx = res.idx
				cur.lastRouteIdx = res.idx
				cur.activeEndpoint = res.ep
				resolvedTK := classifyConnectedTransport(res.ep, res.boot.ServerStatus)
				if rt := res.client.ResolvedTransport(); rt == "relay" || rt == "p2p" {
					resolvedTK = rt
				}
				winningTransport = resolvedTK
				cur.transportKind = resolvedTK
				cur.irohPathKind = irohPath
				routesSnapshot[res.idx].Transport = resolvedTK
				cur.routes = routesSnapshot
				cur.rttMs = res.rttMs
				cur.status = res.boot.ServerStatus
				cur.agentIndex = qualifyAgentIndex(sid, res.boot.AgentIndex)
				cur.terminals = qualifyTerminalInfos(sid, res.boot.Terminals)
				connectedRec := cur.record
				a.hub.mu.Unlock()

				a.recordDiag("server", "connected", map[string]any{
					"server_id": sid, "client_id": res.boot.ClientID, "instance_id": res.boot.ServerStatus.InstanceID,
					"api_revision": res.boot.ServerStatus.APIRevision, "rtt_ms": res.rttMs, "route_idx": res.idx,
					"transport": resolvedTK, "iroh_path": irohPath,
				})
				a.enrichConnectedHostMetadata(connectedRec, res.boot.ServerStatus)
				a.invalidateRemoteDeviceSettingsCache(sid)
				a.refreshCodexStatusForServerAsync(sid)
				a.refreshAntigravityStatusForServerAsync(sid)
				a.refreshClaudeStatusForServerAsync(sid, false)
				a.refreshExternalCLIBinariesForServerAsync(sid)
				if a.effectiveSettingsTarget() == sid {
					a.refreshActiveSettingsTargetData(true)
				}
				a.rebuildMergedAgentIndex()
				a.onRemoteTerminalServerConnected(sid, res.boot.Terminals)
				a.reattachDisconnectedSessionsForServer(sid, sameEpoch)
				a.scheduleRemoteSessionPrefetch(sid)
				if !sameEpoch {
					a.agentAutoContinueRestartedSessions(sid)
				}
				a.saveRemoteHostsCacheAsync()
				a.syncMobileKeepAlive()
				a.drainMobileOutboxForServer(sid)
				a.syncLiveActivityTokensToAllServers()
				a.invalidateAllWindows()
				activated <- true
			})
			if <-activated {
				go func() {
					for late := range resCh {
						if late.client != nil {
							late.client.Close(context.Background())
						}
					}
				}()
				if winningTransport == "p2p" && irohPath != "direct" {
					a.scheduleIrohPathRefresh(sid, gen, res.client)
				}
				// Short-circuit: a fast Tier-0 LAN win does not waste connections probing P2P/Relay/SSH.
				if len(rec.Endpoints) > 1 && !(kongd.TransportTier(winningTransport) == 0 && res.rttMs <= fastLANShortCircuitRTTMs) {
					go a.probeHigherRoutesForHost(sid, gen, rec, len(rec.Endpoints))
				}
				return
			}
			if res.client != nil {
				go res.client.Close(context.Background())
			}
		}
		for i := range routesSnapshot {
			routesSnapshot[i].Probing = false
			routesSnapshot[i].Active = false
		}

		a.runHubUIUpdate(func() {
			errSummary := summarizeRouteErrors(routesSnapshot)
			a.hub.mu.Lock()
			cur := a.hub.conns[sid]
			if cur == nil || cur.gen != gen || cur.stopRequested || a.allowQuit {
				a.hub.mu.Unlock()
				return
			}
			prevConnected := cur.connected
			prevLastErr := cur.lastErr
			prevNeedsInstall := cur.needsInstall
			cur.finishConnect()
			cur.routes = routesSnapshot
			cur.connected = false
			cur.activeRouteIdx = -1
			cur.needsInstall = missingRemoteBinary
			stillWaitingKey := waitingForICloudCredential(cur.record)
			if stillWaitingKey {
				// Keep the calm "Waiting for iCloud key" status instead of flashing a
				// red error banner if token-free Tailscale Serve is unavailable while
				// the encrypted KVS grant is still in flight.
				cur.lastErr = ""
			} else {
				cur.lastErr = errSummary
			}
			visualChanged := prevConnected || cur.lastErr != prevLastErr || cur.needsInstall != prevNeedsInstall
			cur.retryAttempt++
			attempt := cur.retryAttempt
			shouldRetry := !stillWaitingKey || attempt <= 2
			triggerCloud := false
			if cur.record.RegistryManaged && !cur.cloudRefreshTried {
				cur.cloudRefreshTried = true
				triggerCloud = true
			}
			a.hub.mu.Unlock()
			a.recordDiag("server", "connect_failed", map[string]any{
				"server_id": sid, "attempt": attempt, "needs_install": missingRemoteBinary,
				"routes": len(routesSnapshot), "error": truncateDiagError(errSummary, 240),
			})
			if shouldRetry {
				a.scheduleRemoteHostRetry(sid, gen, attempt)
			}
			if triggerCloud {
				a.triggerCloudMeshSync()
			}
			a.syncMobileKeepAlive()
			if visualChanged {
				a.invalidateAllWindows()
			}
		})
	}()
}

func truncateDiagError(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func summarizeRouteErrors(routes []endpointRouteState) string {
	var parts []string
	for _, r := range routes {
		if strings.TrimSpace(r.LastErr) == "" {
			continue
		}
		if len(routes) == 1 {
			return r.LastErr
		}
		parts = append(parts, fmt.Sprintf("%s: %s", r.Endpoint, r.LastErr))
	}
	if len(parts) == 0 {
		return "connection failed"
	}
	return strings.Join(parts, "; ")
}

func (a *app) enrichConnectedHostMetadata(rec kongd.HostRecord, st kongd.ServerStatus) {
	if rec.Source == "declarative" {
		return
	}
	// Always hot-inject fresh IrohDirectAddrs into live MemoryLookup even for
	// RegistryManaged hosts so direct UDP upgrades don't wait for CloudKit sync.
	if len(st.Network.IrohDirectAddrs) > 0 && kongd.IsIrohEndpointID(st.Network.IrohEndpointID) {
		kongd.AddSharedIrohPeerAddr(irohp2p.PeerAddr{
			EndpointID:  st.Network.IrohEndpointID,
			RelayURL:    strings.TrimSpace(st.Network.IrohRelayURL),
			DirectAddrs: slices.Clone(st.Network.IrohDirectAddrs),
		})
	}
	if rec.RegistryManaged {
		return
	}
	store := a.remoteHostStore()
	if store == nil {
		return
	}
	updated, changed := mergeConnectedHostMetadata(rec, st)
	if !changed {
		return
	}
	go func() {
		pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer pCancel()
		_, _ = store.PutHost(pCtx, updated)
	}()
}

// mergeConnectedHostMetadata derives the record update learned from a completed
// dial. The result never carries a label or source: both belong to the user (or
// to the record's original discovery path), and hosts.put fills them from the
// stored record, so a stale snapshot can never rename or re-source a host.
func mergeConnectedHostMetadata(rec kongd.HostRecord, st kongd.ServerStatus) (kongd.HostRecord, bool) {
	updated := rec
	updated.Label = ""
	updated.Source = ""
	changed := false
	if st.HostID != "" && strings.TrimSpace(updated.HostID) == "" {
		updated.HostID = st.HostID
		changed = true
	}
	if fp, ok := kongd.NormalizeTLSFingerprint(st.Network.TLSFingerprint); ok && strings.TrimSpace(updated.TLSFingerprint) == "" {
		updated.TLSFingerprint = fp
		changed = true
	}
	// Only merge advertised LAN/Tailscale/P2P endpoints automatically when the host holds a bearer token,
	// avoiding unsolicited 401 probes on anonymous hosts or overriding un-tokenized Tailscale records.
	if strings.TrimSpace(updated.Token) != "" && updated.HostID != "" {
		if relayHint := strings.TrimSpace(st.Network.IrohRelayURL); relayHint != "" && updated.IrohRelayURL != relayHint {
			updated.IrohRelayURL = relayHint
			changed = true
		}
		if len(st.Network.IrohDirectAddrs) > 0 && strings.Join(updated.IrohDirectAddrs, ",") != strings.Join(st.Network.IrohDirectAddrs, ",") {
			updated.IrohDirectAddrs = append([]string(nil), st.Network.IrohDirectAddrs...)
			changed = true
		}
		var additions []string
		for _, aEP := range st.Network.LANAddresses {
			if aEP = strings.TrimSpace(aEP); aEP != "" && !slices.Contains(updated.Endpoints, aEP) {
				additions = append(additions, aEP)
			}
		}
		var tailAdditions []string
		for _, aEP := range st.Network.P2PAddresses {
			if aEP = strings.TrimSpace(aEP); aEP != "" && !slices.Contains(updated.Endpoints, aEP) && !slices.Contains(additions, aEP) && !slices.Contains(tailAdditions, aEP) {
				tailAdditions = append(tailAdditions, aEP)
			}
		}
		if len(additions)+len(tailAdditions) > 0 && len(updated.Endpoints)+len(additions)+len(tailAdditions) <= 16 {
			merged := append(additions, updated.Endpoints...)
			merged = append(merged, tailAdditions...)
			updated.Endpoints = merged
			changed = true
		}
	}
	return updated, changed
}

// notifyNetworkPathChanged debounces OS/local network transitions and triggers LAN failback probes.
func (a *app) notifyNetworkPathChanged() {
	if a == nil {
		return
	}
	kongd.NotifyIrohClientNetworkChanged()
	a.hub.mu.Lock()
	if a.hub.failbackTimer != nil {
		a.hub.failbackTimer.Stop()
	}
	a.hub.failbackGen++
	gen := a.hub.failbackGen
	a.hub.failbackTimer = time.AfterFunc(failbackDebounce, func() {
		a.hub.mu.RLock()
		curGen := a.hub.failbackGen
		a.hub.mu.RUnlock()
		if curGen != gen || a.allowQuit {
			return
		}
		a.probePreferredRoutes()
	})
	a.hub.mu.Unlock()
}

// probePreferredRoutes compares direct transports on connected hosts (switching
// to the lowest measured Kong service RTT) and immediately wakes disconnected
// enabled hosts out of retry backoff after a network transition or app resume.
func (a *app) probePreferredRoutes() {
	if a == nil || a.allowQuit {
		return
	}
	type target struct {
		sid    string
		gen    uint64
		rec    kongd.HostRecord
		maxIdx int
	}
	var targets []target
	var toReconnect []string
	a.hub.mu.Lock()
	for sid, st := range a.hub.conns {
		if st == nil || st.stopRequested || st.record.Disabled {
			continue
		}
		if st.connected {
			if len(st.record.Endpoints) >= 2 {
				targets = append(targets, target{
					sid:    sid,
					gen:    st.gen,
					rec:    st.record,
					maxIdx: len(st.record.Endpoints),
				})
			}
			continue
		}
		if !st.connecting && len(dialableEndpointsForHost(st.record)) > 0 {
			st.retryAttempt = 0
			toReconnect = append(toReconnect, sid)
		}
	}
	a.hub.mu.Unlock()

	for _, sid := range toReconnect {
		a.connectRemoteHostAsync(sid)
	}
	for _, tgt := range targets {
		go a.probeHigherRoutesForHost(tgt.sid, tgt.gen, tgt.rec, tgt.maxIdx)
	}
}

// scheduleIrohPathRefresh performs a bounded 3-point observation (1.5s, 4s, 8s)
// of live Iroh path metadata after initial connect so automatic relay->direct
// UDP hole punch upgrades are reflected in the UI promptly. Stops immediately
// once direct UDP is achieved or the connection changes, with zero background loops.
func (a *app) scheduleIrohPathRefresh(sid string, gen uint64, cli *kongd.Client) {
	if a == nil || cli == nil {
		return
	}
	delays := []time.Duration{
		1500 * time.Millisecond,
		2500 * time.Millisecond,
		4000 * time.Millisecond,
	}
	var observe func(step int)
	observe = func(step int) {
		if step >= len(delays) || a.allowQuit {
			return
		}
		time.AfterFunc(delays[step], func() {
			if a.allowQuit {
				return
			}
			a.hub.mu.RLock()
			cur := a.hub.conns[sid]
			alive := cur != nil && cur.connected && cur.gen == gen && cur.client == cli
			alreadyDirect := alive && cur.irohPathKind == "direct"
			a.hub.mu.RUnlock()
			if !alive || alreadyDirect {
				return
			}

			info, ok := cli.IrohPathInfo()
			if !ok || info.PathKind == "" {
				observe(step + 1)
				return
			}
			upgradedToDirect := false
			a.runHubUIUpdate(func() {
				a.hub.mu.Lock()
				cur := a.hub.conns[sid]
				if cur == nil || !cur.connected || cur.gen != gen || cur.client != cli {
					a.hub.mu.Unlock()
					return
				}
				changed := cur.irohPathKind != info.PathKind
				if cur.irohPathKind != "direct" && info.PathKind == "direct" {
					upgradedToDirect = true
				}
				cur.irohPathKind = info.PathKind
				if info.RTTMs > 0 && info.PathKind == "direct" && (cur.rttMs <= 0 || info.RTTMs < cur.rttMs) {
					cur.rttMs = info.RTTMs
					changed = true
				}
				if cur.activeRouteIdx >= 0 && cur.activeRouteIdx < len(cur.routes) {
					if cur.routes[cur.activeRouteIdx].IrohPathKind != info.PathKind {
						cur.routes[cur.activeRouteIdx].IrohPathKind = info.PathKind
						changed = true
					}
					if info.RTTMs > 0 && info.PathKind == "direct" && (cur.routes[cur.activeRouteIdx].RTTMs <= 0 || info.RTTMs < cur.routes[cur.activeRouteIdx].RTTMs) {
						cur.routes[cur.activeRouteIdx].RTTMs = info.RTTMs
						changed = true
					}
				}
				a.hub.mu.Unlock()
				if upgradedToDirect {
					a.recordDiag("server", "iroh_path_upgraded", map[string]any{
						"server_id": sid,
						"path_kind": info.PathKind,
						"rtt_ms":    info.RTTMs,
					})
				}
				if changed {
					a.invalidateAllWindows()
				}
			})
			if info.PathKind != "direct" {
				observe(step + 1)
			}
		})
	}
	observe(0)
}

func (a *app) probeHigherRoutesForHost(sid string, startGen uint64, rec kongd.HostRecord, maxIdx int) {
	if maxIdx <= 0 || len(rec.Endpoints) == 0 {
		return
	}

	a.hub.mu.RLock()
	cur := a.hub.conns[sid]
	if cur == nil || !cur.connected || cur.gen != startGen || cur.stopRequested || a.allowQuit {
		a.hub.mu.RUnlock()
		return
	}
	activeIdx := cur.activeRouteIdx
	activeClient := cur.client
	activeTransport := cur.transportKind
	activeTier := kongd.TransportTier(activeTransport)
	a.hub.mu.RUnlock()

	// Measure the existing active connection directly (zero duplicate dial!)
	var activeRTT int64
	activeRTTOK := false
	if activeClient != nil {
		pCtx, pCancel := context.WithTimeout(context.Background(), 2*time.Second)
		if rtt, pErr := measureRemotePing(pCtx, activeClient); pErr == nil && rtt > 0 {
			activeRTT = max(rtt, 1)
			activeRTTOK = true
		}
		pCancel()
	}

	type candidateResult struct {
		idx      int
		ep       string
		client   *kongd.Client
		boot     kongd.BootstrapOutput
		rttMs    int64
		irohPath string
		tag      *atomic.Uint64
		err      error
	}
	resCh := make(chan candidateResult, maxIdx)
	var wg sync.WaitGroup
	waitingKey := waitingForICloudCredential(rec)
	for i := 0; i < maxIdx && i < len(rec.Endpoints); i++ {
		if i == activeIdx {
			continue
		}
		ep := strings.TrimSpace(rec.Endpoints[i])
		if ep == "" {
			continue
		}
		if waitingKey && !isTokenFreeTailscaleServeEndpoint(ep) {
			continue
		}
		candTier := kongd.TransportTier(kongd.TransportForEndpoint(ep))
		// Never waste dials on strictly lower-priority tiers (e.g. Relay/SSH) when
		// already connected on a healthy Tier-0/Tier-1 route.
		if activeRTTOK && candTier > activeTier && activeRTT <= 150 {
			continue
		}
		wg.Add(1)
		go func(idx int, endpoint string) {
			defer wg.Done()
			// Lightweight HTTP /api/ping pre-check for direct/HTTPS/Tailscale routes
			// avoids a heavyweight WebSocket + server.bootstrap handshake on slower or
			// unreachable candidate routes.
			epTransport := kongd.TransportForEndpoint(endpoint)
			if epTransport == "lan" || epTransport == "tailscale" || epTransport == "https" {
				pingCtx, cancelPing := context.WithTimeout(context.Background(), 2*time.Second)
				pingRTT, pingErr := kongd.ProbeEndpointPing(pingCtx, kongd.ClientOptions{
					Endpoint:       endpoint,
					TLSFingerprint: rec.TLSFingerprint,
					BearerToken:    rec.Token,
				})
				cancelPing()
				if pingErr != nil {
					resCh <- candidateResult{idx: idx, ep: endpoint, err: pingErr}
					return
				}
				if activeRTTOK && pingRTT >= activeRTT {
					resCh <- candidateResult{idx: idx, ep: endpoint, rttMs: pingRTT}
					return
				}
			}
			var tag atomic.Uint64
			probeCtx, cancelProbe := context.WithTimeout(context.Background(), dialTimeoutForEndpoint(endpoint))
			defer cancelProbe()
			c, _, rtt, err := a.probeSingleEndpoint(probeCtx, sid, &tag, rec, endpoint)
			irohPath := ""
			if err == nil && c != nil {
				if pi, ok := c.IrohPathInfo(); ok {
					irohPath = pi.PathKind
				}
			}
			resCh <- candidateResult{idx: idx, ep: endpoint, client: c, rttMs: rtt, irohPath: irohPath, tag: &tag, err: err}
		}(i, ep)
	}
	go func() {
		wg.Wait()
		close(resCh)
	}()

	var best *candidateResult
	results := make(map[int]candidateResult, maxIdx)
	for res := range resCh {
		results[res.idx] = res
		if res.err != nil || res.client == nil {
			continue
		}
		if best == nil || res.rttMs < best.rttMs {
			if best != nil && best.client != nil {
				go best.client.Close(context.Background())
			}
			cp := res
			best = &cp
		} else {
			go res.client.Close(context.Background())
		}
	}
	if best != nil && best.client != nil && best.idx != activeIdx && (!activeRTTOK || best.rttMs < activeRTT) {
		bootCtx, cancelBoot := context.WithTimeout(context.Background(), dialTimeoutForEndpoint(best.ep))
		boot, _, bootErr := best.client.Bootstrap(bootCtx)
		cancelBoot()
		if bootErr != nil {
			go best.client.Close(context.Background())
			res := results[best.idx]
			res.err = bootErr
			res.client = nil
			results[best.idx] = res
			best = nil
		} else {
			best.boot = boot
		}
	}
	now := time.Now()

	a.runHubUIUpdate(func() {
		a.hub.mu.Lock()
		cur := a.hub.conns[sid]
		if cur == nil || !cur.connected || cur.gen != startGen || cur.stopRequested || a.allowQuit {
			a.hub.mu.Unlock()
			if best != nil && best.client != nil {
				go best.client.Close(context.Background())
			}
			return
		}
		if activeRTTOK {
			cur.rttMs = activeRTT
			if cur.activeRouteIdx >= 0 && cur.activeRouteIdx < len(cur.routes) {
				cur.routes[cur.activeRouteIdx].RTTMs = activeRTT
				cur.routes[cur.activeRouteIdx].CheckedAt = now
			}
		}
		for idx, result := range results {
			if idx < 0 || idx >= len(cur.routes) {
				continue
			}
			cur.routes[idx].Probing = false
			cur.routes[idx].CheckedAt = now
			if result.err != nil {
				cur.routes[idx].LastErr = result.err.Error()
				continue
			}
			cur.routes[idx].RTTMs = result.rttMs
			cur.routes[idx].IrohPathKind = result.irohPath
			cur.routes[idx].LastErr = ""
		}
		if best == nil || best.client == nil {
			a.hub.mu.Unlock()
			a.invalidateAllWindows()
			return
		}
		if cur.activeRouteIdx == best.idx {
			cur.rttMs = best.rttMs
			a.hub.mu.Unlock()
			go best.client.Close(context.Background())
			a.invalidateAllWindows()
			return
		}
		if activeRTTOK && best.rttMs >= activeRTT {
			a.hub.mu.Unlock()
			go best.client.Close(context.Background())
			a.invalidateAllWindows()
			return
		}
		oldClient := cur.client
		sameEpoch := sameKongdProcessEpoch(cur.status, best.boot.ServerStatus)
		cur.gen++
		newGen := cur.gen
		best.tag.Store(newGen)
		cur.client = best.client
		if cid := strings.TrimSpace(best.boot.ClientID); cid != "" {
			cur.clientID = cid
		}
		cur.activeRouteIdx = best.idx
		cur.lastRouteIdx = best.idx
		cur.activeEndpoint = best.ep
		resolvedTK := classifyConnectedTransport(best.ep, best.boot.ServerStatus)
		if rt := best.client.ResolvedTransport(); rt == "relay" || rt == "p2p" {
			resolvedTK = rt
		}
		cur.transportKind = resolvedTK
		cur.irohPathKind = best.irohPath
		cur.rttMs = best.rttMs
		cur.status = best.boot.ServerStatus
		cur.agentIndex = qualifyAgentIndex(sid, best.boot.AgentIndex)
		cur.terminals = qualifyTerminalInfos(sid, best.boot.Terminals)
		for i := range cur.routes {
			cur.routes[i].Active = i == best.idx
			if i == best.idx {
				cur.routes[i].RTTMs = best.rttMs
				cur.routes[i].IrohPathKind = best.irohPath
				cur.routes[i].LastErr = ""
				cur.routes[i].CheckedAt = now
				cur.routes[i].Transport = resolvedTK
			}
		}
		a.hub.mu.Unlock()

		if oldClient != nil {
			go oldClient.Close(context.Background())
		}
		if resolvedTK == "p2p" && best.irohPath != "direct" {
			a.scheduleIrohPathRefresh(sid, newGen, best.client)
		}
		a.recordDiag("server", "route_failback", map[string]any{
			"server_id": sid, "route_idx": best.idx, "rtt_ms": best.rttMs,
		})
		a.rebuildMergedAgentIndex()
		a.onRemoteTerminalServerConnected(sid, best.boot.Terminals)
		a.reattachDisconnectedSessionsForServer(sid, sameEpoch)
		if !sameEpoch {
			a.invalidateRemoteDeviceSettingsCache(sid)
			a.agentAutoContinueRestartedSessions(sid)
			if a.effectiveSettingsTarget() == sid {
				a.refreshActiveSettingsTargetData(true)
			}
		}
		a.saveRemoteHostsCacheAsync()
		a.invalidateAllWindows()
	})
}

func (a *app) pingSingleEndpointAsync(serverID string, routeIdx int) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	a.hub.mu.Lock()
	st := a.hub.conns[sid]
	if st == nil || routeIdx < 0 || routeIdx >= len(st.routes) || st.routes[routeIdx].Probing {
		a.hub.mu.Unlock()
		return
	}
	st.routes[routeIdx].Probing = true
	gen := st.gen
	ep := st.routes[routeIdx].Endpoint
	rec := st.record
	a.hub.mu.Unlock()
	a.invalidateAllWindows()

	go func() {
		timeout := dialTimeoutForEndpoint(ep)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		c, _, rttMs, probeErr := a.probeSingleEndpoint(ctx, sid, nil, rec, ep)
		if c != nil {
			c.Close(context.Background())
		}
		a.runHubUIUpdate(func() {
			a.hub.mu.Lock()
			cur := a.hub.conns[sid]
			if cur != nil && cur.gen == gen && routeIdx < len(cur.routes) {
				cur.routes[routeIdx].Probing = false
				cur.routes[routeIdx].CheckedAt = time.Now()
				if probeErr != nil {
					cur.routes[routeIdx].LastErr = probeErr.Error()
				} else {
					cur.routes[routeIdx].LastErr = ""
					cur.routes[routeIdx].RTTMs = rttMs
				}
			}
			a.hub.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

// pingRemoteHost measures one round trip over the host's live control connection
// and refreshes the latency shown in Remote Hosts settings.
func (a *app) pingRemoteHost(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	a.hub.mu.Lock()
	st := a.hub.conns[sid]
	if st == nil || !st.connected || st.client == nil || st.pinging {
		a.hub.mu.Unlock()
		return
	}
	st.pinging = true
	gen := st.gen
	client := st.client
	a.hub.mu.Unlock()
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rttMs, err := measureRemotePing(ctx, client)
		irohPathKind := ""
		if err == nil {
			if pi, ok := client.IrohPathInfo(); ok && pi.PathKind != "" {
				irohPathKind = pi.PathKind
			}
		}
		apply := func() {
			a.applyRemoteHostPing(sid, gen, max(rttMs, 1), irohPathKind, err)
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// measureRemotePing times one status round trip over an established connection.
func measureRemotePing(ctx context.Context, client *kongd.Client) (int64, error) {
	start := time.Now()
	_, err := client.ServerStatus(ctx)
	return time.Since(start).Milliseconds(), err
}

// applyRemoteHostPing records a latency probe result for the host connection,
// ignoring results that belong to a superseded connection generation.
func (a *app) applyRemoteHostPing(serverID string, gen uint64, rttMs int64, irohPathKind string, pingErr error) {
	a.hub.mu.Lock()
	cur := a.hub.conns[serverID]
	if cur == nil || cur.gen != gen {
		a.hub.mu.Unlock()
		return
	}
	cur.pinging = false
	if pingErr != nil {
		cur.pingErr = pingErr.Error()
	} else {
		cur.pingErr = ""
		cur.rttMs = rttMs
		if irohPathKind != "" {
			cur.irohPathKind = irohPathKind
		}
		if cur.activeRouteIdx >= 0 && cur.activeRouteIdx < len(cur.routes) {
			cur.routes[cur.activeRouteIdx].RTTMs = rttMs
			cur.routes[cur.activeRouteIdx].CheckedAt = time.Now()
			if irohPathKind != "" {
				cur.routes[cur.activeRouteIdx].IrohPathKind = irohPathKind
			}
		}
	}
	a.hub.mu.Unlock()
	a.invalidateAllWindows()
}

func (a *app) disconnectRemoteHost(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	a.hub.mu.Lock()
	st := a.hub.conns[sid]
	if st == nil {
		a.hub.mu.Unlock()
		return
	}
	st.gen++
	st.stopRequested = true
	st.finishConnect()
	st.connected = false
	st.activeRouteIdx = -1
	for i := range st.routes {
		st.routes[i].Active = false
		st.routes[i].Probing = false
	}
	cli := st.client
	st.client = nil
	a.hub.mu.Unlock()
	a.onRemoteHostAgentDisconnected(sid)
	a.onRemoteHostTerminalsDisconnected(sid)
	if cli != nil {
		go cli.Close(context.Background())
	}
	a.syncMobileKeepAlive()
	a.invalidateAllWindows()
}

func (a *app) shutdownRemoteHub() {
	a.hub.mu.Lock()
	if a.hub.failbackTimer != nil {
		a.hub.failbackTimer.Stop()
		a.hub.failbackTimer = nil
	}
	a.hub.failbackGen++
	var clients []*kongd.Client
	for _, st := range a.hub.conns {
		if st == nil {
			continue
		}
		st.gen++
		st.stopRequested = true
		st.finishConnect()
		st.connected = false
		if st.client != nil {
			clients = append(clients, st.client)
			st.client = nil
		}
	}
	a.hub.mu.Unlock()
	for _, cli := range clients {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		cli.Close(ctx)
		cancel()
	}
	a.syncMobileKeepAlive()
	kongd.CloseSharedIrohClientEndpoint()
}

func (a *app) handleRemoteHostEvent(serverID string, gen uint64, ev kongd.SequencedEvent) {
	a.hub.mu.RLock()
	st := a.hub.conns[serverID]
	valid := st != nil && st.gen == gen && !st.stopRequested
	a.hub.mu.RUnlock()
	if !valid {
		return
	}

	needRedraw := true
	switch ev.Type {
	case "server_stopping":
		a.handleRemoteHostDisconnect(serverID, gen, errors.New("remote server stopping"))
		return

	case "agent_index_changed":
		var snap agentsvc.IndexSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			a.hub.mu.Lock()
			if cur := a.hub.conns[serverID]; cur != nil && cur.gen == gen {
				cur.agentIndex = qualifyAgentIndex(serverID, snap)
			}
			a.hub.mu.Unlock()
			if st := a.settings.remoteDevices[serverID]; st != nil && len(snap.Profiles) > 0 {
				st.profiles = snap.Profiles
				st.profilesLoaded = true
			}
			a.rebuildMergedAgentIndex()
			a.saveRemoteHostsCacheAsync()
			a.scheduleRemoteSessionPrefetch(serverID)
		}

	case "agent_index_delta":
		var delta agentsvc.IndexDelta
		if json.Unmarshal(ev.Data, &delta) == nil {
			qDelta := qualifyAgentIndexDelta(serverID, delta)
			var applied, stale bool
			a.hub.mu.Lock()
			if cur := a.hub.conns[serverID]; cur != nil && cur.gen == gen {
				if qDelta.Revision > 0 && qDelta.Revision <= cur.agentIndex.Revision {
					stale = true
				} else if next, ok := agentsvc.ApplyIndexDelta(cur.agentIndex, qDelta); ok {
					cur.agentIndex = next
					applied = true
				}
			}
			a.hub.mu.Unlock()
			switch {
			case stale:
				needRedraw = false
			case applied:
				a.rebuildMergedAgentIndex()
				a.saveRemoteHostsCacheAsync()
				a.scheduleRemoteSessionPrefetch(serverID)
			default:
				needRedraw = false
				a.resyncAgentIndexAsync(serverID)
			}
		}

	case "agent_title_event":
		var tev agentsvc.TitleEvent
		if json.Unmarshal(ev.Data, &tev) == nil {
			a.handleAgentTitleEvent(tev)
		}

	case "agent_scheduled_tasks_changed":
		needRedraw = a.handleScheduledTasksServerEvent(serverID, ev.Data)

	case "agent_session_event":
		var sev agentsvc.SessionEvent
		if json.Unmarshal(ev.Data, &sev) == nil {
			q := qualifyAgentSessionEvent(serverID, sev)
			a.applyAgentSessionEvent(q)
			needRedraw = a.agentSessionEventRequiresRedraw(q)
		}

	case "agent_session_events_batch":
		var batch []agentsvc.SessionEvent
		if json.Unmarshal(ev.Data, &batch) == nil {
			needRedraw = false
			for _, sev := range batch {
				q := qualifyAgentSessionEvent(serverID, sev)
				a.applyAgentSessionEvent(q)
				if a.agentSessionEventRequiresRedraw(q) {
					needRedraw = true
				}
			}
		}

	case "agent/swarmBoardDelta":
		var notif AgentSwarmBoardDeltaNotification
		if json.Unmarshal(ev.Data, &notif) == nil && notif.SessionID != "" {
			q := qualifyAgentSwarmDeltaNotification(serverID, notif)
			a.applyAgentSwarmBoardDelta(q.SessionID, q.Delta)
		}

	case "terminal_index_changed":
		var payload struct {
			Terminals []termsvc.SessionInfo `json:"terminals"`
		}
		if json.Unmarshal(ev.Data, &payload) == nil {
			a.applyRemoteTerminalSessionIndex(serverID, payload.Terminals)
		}

	case "terminal_event":
		var tev termsvc.Event
		if json.Unmarshal(ev.Data, &tev) == nil {
			tev.TerminalID = qualifyServerEntityID(serverID, tev.TerminalID)
			a.handleTerminalEvent(tev)
		}
	case "usage_settings_changed":
		var st usagesvc.UsageSettings
		if json.Unmarshal(ev.Data, &st) == nil {
			a.applyUsageSettingsEvent(serverID, st)
		}
	case "account_rate_limits_updated":
		var lim usagesvc.ProviderAccountLimits
		if json.Unmarshal(ev.Data, &lim) == nil {
			a.applyUsageRateLimitsEvent(serverID, lim)
		}
	case "codex_status_changed":
		var st agentsvc.DaemonStatus
		if json.Unmarshal(ev.Data, &st) == nil {
			a.applyCodexStatus(serverID, st)
		}
	case "antigravity_status_changed":
		var st agentsvc.AntigravityStatus
		if json.Unmarshal(ev.Data, &st) == nil {
			a.applyAntigravityStatus(serverID, st)
		}
	case "claude_status_changed":
		var st agentsvc.ClaudeStatus
		if json.Unmarshal(ev.Data, &st) == nil {
			a.applyClaudeStatus(serverID, st)
		}
	case "external_cli_changed":
		var bin agentsvc.CodexBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			a.mirrorRemoteExternalCLIBinary(serverID, bin)
		}
		needRedraw = a.handleRemoteDeviceSettingsEvent(serverID, ev) || bin.Driver != ""
	case "extensions_changed":
		if serverID == localServerID {
			a.handleExtensionsChangedEvent(ev.Data)
		}
		needRedraw = a.handleRemoteDeviceSettingsEvent(serverID, ev) || serverID == localServerID
	default:
		needRedraw = a.handleRemoteDeviceSettingsEvent(serverID, ev)
	}
	if needRedraw {
		a.invalidateAllWindows()
	}
}

func (a *app) handleRemoteHostDisconnect(serverID string, gen uint64, dErr error) {
	a.hub.mu.Lock()
	st := a.hub.conns[serverID]
	if st == nil || st.gen != gen {
		a.hub.mu.Unlock()
		return
	}
	if st.activeRouteIdx >= 0 {
		st.lastRouteIdx = st.activeRouteIdx
	}
	st.connected = false
	st.finishConnect()
	st.daemonLoaded = false
	st.daemonLoading = false
	st.daemonUpdatedAt = time.Time{}
	st.antigravityLoaded = false
	st.antigravityLoading = false
	st.antigravityUpdatedAt = time.Time{}
	st.antigravityAutoRefreshed = false
	st.claudeLoaded = false
	st.claudeUpdatedAt = time.Time{}
	st.pinging = false
	st.pingErr = ""
	st.activeRouteIdx = -1
	for i := range st.routes {
		st.routes[i].Active = false
		st.routes[i].Probing = false
	}
	if dErr != nil && !st.stopRequested {
		st.lastErr = dErr.Error()
	}
	st.retryAttempt++
	attempt := st.retryAttempt
	resumeClient := st.client
	shouldRetry := !st.stopRequested && !st.record.Disabled && !a.allowQuit
	if shouldRetry {
		st.disconnectCount++
		st.lastDisconnectAt = time.Now()
		if dErr != nil {
			st.lastDisconnectReason = strings.TrimSpace(dErr.Error())
		} else {
			st.lastDisconnectReason = "connection closed"
		}
	}
	a.hub.mu.Unlock()

	a.invalidateRemoteDeviceSettingsCache(serverID)
	a.clearExternalEngineModelsCacheForServer(serverID)

	if shouldRetry {
		a.recordDiag("server", "disconnected", map[string]any{"server_id": serverID, "attempt": attempt})
	}
	a.onRemoteHostAgentDisconnected(serverID)
	a.onRemoteHostTerminalsDisconnected(serverID)
	if shouldRetry {
		serverStopping := dErr != nil && dErr.Error() == "remote server stopping"
		if attempt == 1 && resumeClient != nil && !serverStopping {
			delay := a.mobileKeepAlive.fastResumeDelay
			if delay <= 0 {
				delay = remoteHostFastResumeDelay
			}
			a.tryFastResumeRemoteHost(serverID, gen, resumeClient, delay)
		} else {
			a.scheduleRemoteHostRetry(serverID, gen, attempt)
		}
	}
	a.syncMobileKeepAlive()
	a.invalidateAllWindows()
}

// recoverStaleRemoteHost handles a zombie control socket detected by an active
// Ping probe after OS background suspension or network transition. It drops the
// stale connection state and immediately attempts fast reconnect_token resume
// before falling back to a full multi-route race.
func (a *app) recoverStaleRemoteHost(serverID string, gen uint64, staleClient *kongd.Client, probeErr error) {
	a.hub.mu.Lock()
	st := a.hub.conns[serverID]
	if st == nil || st.gen != gen || st.client != staleClient || !st.connected || st.stopRequested || st.record.Disabled || a.allowQuit {
		a.hub.mu.Unlock()
		return
	}
	if st.activeRouteIdx >= 0 {
		st.lastRouteIdx = st.activeRouteIdx
	}
	st.connected = false
	st.finishConnect()
	st.daemonLoaded = false
	st.daemonLoading = false
	st.daemonUpdatedAt = time.Time{}
	st.antigravityLoaded = false
	st.antigravityLoading = false
	st.antigravityUpdatedAt = time.Time{}
	st.antigravityAutoRefreshed = false
	st.claudeLoaded = false
	st.claudeUpdatedAt = time.Time{}
	st.pinging = false
	st.pingErr = ""
	st.activeRouteIdx = -1
	for i := range st.routes {
		st.routes[i].Active = false
		st.routes[i].Probing = false
	}
	if probeErr != nil {
		st.lastErr = probeErr.Error()
	}
	st.retryAttempt = 1
	a.hub.mu.Unlock()

	a.onRemoteHostAgentDisconnected(serverID)
	a.onRemoteHostTerminalsDisconnected(serverID)
	a.tryFastResumeRemoteHost(serverID, gen, staleClient, 0)
	a.syncMobileKeepAlive()
	a.invalidateAllWindows()
}

// tryFastResumeRemoteHost attempts an in-place kongd.Client.Reconnect using the
// rotated reconnect_token on the previously active route so brief network drops
// or background pauses resume automatically without losing client identity. If fast
// resume fails (for example after switching from LAN Wi-Fi to cellular), it falls
// back immediately to a full multi-route Happy Eyeballs dial.
func (a *app) tryFastResumeRemoteHost(serverID string, gen uint64, client *kongd.Client, delay time.Duration) {
	if client == nil {
		return
	}
	go func() {
		if delay > 0 {
			time.Sleep(delay)
		}
		var (
			rec      kongd.HostRecord
			ep       string
			routeIdx int
		)
		a.hub.mu.Lock()
		cur := a.hub.conns[serverID]
		if cur == nil || cur.gen != gen || cur.client != client || cur.stopRequested || cur.record.Disabled || cur.connected || cur.connecting || a.allowQuit {
			a.hub.mu.Unlock()
			return
		}
		cur.connecting = true
		cur.connectDone = make(chan struct{})
		rec = cur.record
		ep = cur.activeEndpoint
		routeIdx = cur.lastRouteIdx
		if routeIdx >= 0 && routeIdx < len(cur.routes) {
			cur.routes[routeIdx].Probing = true
		}
		a.hub.mu.Unlock()
		a.runHubUIUpdate(func() { a.invalidateAllWindows() })

		timeout := fastResumeTimeoutForEndpoint(ep)
		started := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		boot, err := client.Reconnect(ctx)
		cancel()
		if err == nil && strings.TrimSpace(rec.HostID) != "" && strings.TrimSpace(boot.ServerStatus.HostID) != strings.TrimSpace(rec.HostID) {
			err = fmt.Errorf("host identity mismatch: wanted %s, connected to %s", rec.HostID, boot.ServerStatus.HostID)
		}
		rttMs := max(time.Since(started).Milliseconds(), 1)
		irohPath := ""
		if err == nil {
			if pi, ok := client.IrohPathInfo(); ok {
				irohPath = pi.PathKind
			}
		}

		a.runHubUIUpdate(func() {
			a.hub.mu.Lock()
			cur := a.hub.conns[serverID]
			if cur == nil || cur.gen != gen || cur.client != client || cur.stopRequested || cur.record.Disabled || a.allowQuit {
				a.hub.mu.Unlock()
				return
			}
			if err != nil {
				cur.finishConnect()
				cur.lastErr = err.Error()
				if routeIdx >= 0 && routeIdx < len(cur.routes) {
					cur.routes[routeIdx].Probing = false
					cur.routes[routeIdx].LastErr = err.Error()
					cur.routes[routeIdx].CheckedAt = time.Now()
				}
				a.hub.mu.Unlock()
				a.startRemoteHostConnect(serverID, func(st *serverConnState) bool {
					return st.gen == gen && !st.stopRequested && !st.connected && !st.connecting
				})
				return
			}
			sameEpoch := sameKongdProcessEpoch(cur.status, boot.ServerStatus)
			_, _, resumed, _ := client.Info()
			cur.finishConnect()
			cur.connected = true
			cur.retryAttempt = 0
			cur.cloudRefreshTried = false
			cur.needsInstall = false
			cur.lastErr = ""
			cur.rttMs = rttMs
			resolvedTK := classifyConnectedTransport(ep, boot.ServerStatus)
			if rt := client.ResolvedTransport(); rt == "relay" || rt == "p2p" {
				resolvedTK = rt
			}
			cur.transportKind = resolvedTK
			cur.irohPathKind = irohPath
			if routeIdx >= 0 && routeIdx < len(cur.routes) {
				cur.activeRouteIdx = routeIdx
				cur.routes[routeIdx].Active = true
				cur.routes[routeIdx].Probing = false
				cur.routes[routeIdx].RTTMs = rttMs
				cur.routes[routeIdx].IrohPathKind = irohPath
				cur.routes[routeIdx].Transport = resolvedTK
				cur.routes[routeIdx].LastErr = ""
				cur.routes[routeIdx].CheckedAt = time.Now()
			}
			cur.status = boot.ServerStatus
			cur.agentIndex = qualifyAgentIndex(serverID, boot.AgentIndex)
			cur.terminals = qualifyTerminalInfos(serverID, boot.Terminals)
			a.hub.mu.Unlock()

			a.recordDiag("server", "reconnected", map[string]any{
				"server_id":   serverID,
				"client_id":   boot.ClientID,
				"instance_id": boot.ServerStatus.InstanceID,
				"resumed":     resumed,
				"fast_resume": true,
				"transport":   resolvedTK,
				"rtt_ms":      rttMs,
			})
			a.refreshCodexStatusForServerAsync(serverID)
			a.refreshAntigravityStatusForServerAsync(serverID)
			a.refreshClaudeStatusForServerAsync(serverID, false)
			a.refreshExternalCLIBinariesForServerAsync(serverID)
			a.rebuildMergedAgentIndex()
			a.onRemoteTerminalServerConnected(serverID, boot.Terminals)
			a.reattachDisconnectedSessionsForServer(serverID, sameEpoch)
			a.scheduleRemoteSessionPrefetch(serverID)
			if !sameEpoch {
				a.agentAutoContinueRestartedSessions(serverID)
			}
			a.saveRemoteHostsCacheAsync()
			a.syncMobileKeepAlive()
			a.drainMobileOutboxForServer(serverID)
			a.syncLiveActivityTokensToAllServers()
			a.invalidateAllWindows()
		})
	}()
}

func remoteHostRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := remoteHostRetryBaseDelay
	for i := 1; i < attempt && delay < remoteHostRetryMaxDelay; i++ {
		delay *= 2
	}
	return min(delay, remoteHostRetryMaxDelay)
}

func (a *app) remoteHostHasActiveInterest(serverID string) bool {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return true
	}
	for _, pv := range a.agent.panes {
		if pv != nil && pv.lastSessionID != "" {
			if ownerSID, _ := splitServerEntityID(pv.lastSessionID); ownerSID == sid {
				return true
			}
		}
	}
	return false
}

// wakeIdleRemoteHostConnect nudges a disconnected host that entered extended
// idle backoff back into an immediate connection attempt when the user opens
// one of its sessions.
func (a *app) wakeIdleRemoteHostConnect(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	a.hub.mu.Lock()
	st := a.hub.conns[sid]
	shouldWake := st != nil && !st.connected && !st.connecting && !st.stopRequested && !st.record.Disabled && st.retryAttempt > remoteHostIdleRetryThreshold
	gen := uint64(0)
	if shouldWake {
		st.retryAttempt = 0
		gen = st.gen
	}
	a.hub.mu.Unlock()
	if shouldWake {
		a.startRemoteHostConnect(sid, func(cur *serverConnState) bool {
			return cur.gen == gen && !cur.stopRequested && !cur.connected && !cur.connecting
		})
	}
}

func (a *app) scheduleRemoteHostRetry(serverID string, gen uint64, attempt int) {
	if attempt <= 0 {
		return
	}
	maxDelay := remoteHostRetryMaxDelay
	if attempt > remoteHostIdleRetryThreshold && !a.remoteHostHasActiveInterest(serverID) {
		maxDelay = remoteHostIdleRetryMaxDelay
	}
	delay := session.JitterBackoff(remoteHostRetryBaseDelay, maxDelay, attempt)
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			a.startRemoteHostConnect(serverID, func(st *serverConnState) bool {
				return st.gen == gen && !st.stopRequested && !st.connected && !st.connecting
			})
		})
	})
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
				a.saveRemoteHostsCacheAsync()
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

// routeCodexRPC inspects outgoing Codex RPC params, unwraps any `@<serverID>/<rawID>` fields
// for wire transmission to the owning server, and returns the target `serverID` and `*kongd.Client`.
func (a *app) routeAgentRPC(defaultServerID string, params any) (serverID string, client *kongd.Client, wireParams any) {
	serverID = normalizeServerID(defaultServerID)
	if params == nil {
		return serverID, a.serverClientFor(serverID), nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return serverID, a.serverClientFor(serverID), params
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return serverID, a.serverClientFor(serverID), params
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
		return localServerID, a.serverClientFor(localServerID), params
	}
	rewritten, err := json.Marshal(m)
	if err != nil {
		return serverID, a.serverClientFor(serverID), params
	}
	return serverID, a.serverClientFor(serverID), json.RawMessage(rewritten)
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

type remoteAgentConnection struct {
	state  *serverConnState
	client *kongd.Client
	gen    uint64
}

func (a *app) awaitRemoteAgentConnection(ctx context.Context, sid string) (remoteAgentConnection, error) {
	for ctx.Err() == nil {
		a.hub.mu.RLock()
		st := a.hub.conns[sid]
		if st == nil || st.stopRequested || st.record.Disabled {
			a.hub.mu.RUnlock()
			return remoteAgentConnection{}, nil
		}
		done := st.connectDone
		conn := remoteAgentConnection{state: st, gen: st.gen}
		if st.connected {
			conn.client = st.client
		}
		a.hub.mu.RUnlock()
		if done == nil {
			return conn, nil
		}
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	return remoteAgentConnection{}, ctx.Err()
}

func (a *app) reconnectRemoteAgentConnection(sid string, previous remoteAgentConnection) <-chan struct{} {
	scheduled := make(chan struct{})
	a.runHubUIUpdate(func() {
		defer close(scheduled)
		a.startRemoteHostConnect(sid, func(st *serverConnState) bool {
			return st == previous.state && st.gen == previous.gen && !st.stopRequested &&
				!st.connecting && (st.client == previous.client || !st.connected)
		})
	})
	return scheduled
}

func remoteAgentRPCNeedsHealthCheck(method string) bool {
	switch method {
	case "agent.session.create", "agent.turn.start", "agent.turn.enqueue", "agent.turn.steer", "agent.turn.queue.steer":
		return true
	}
	return false
}

func remoteAgentRPCIsIdempotentRead(method string) bool {
	switch method {
	case "agent.session.attach", "agent.session.refresh":
		return true
	}
	return false
}

// A healthy route can legitimately be slow on Tailscale (the current two-host
// setup has measured up to about 1.8s), so this probe only needs to be short
// enough to beat the server's 40s keepalive close window.
var (
	remoteAgentHealthTimeout       = 4 * time.Second
	remoteAgentAttachWatchdogDelay = 2500 * time.Millisecond
)

func (a *app) remoteAgentRPCConnection(ctx context.Context, sid string, healthCheck bool) (remoteAgentConnection, error) {
	recovered := false
	for {
		conn, err := a.awaitRemoteAgentConnection(ctx, sid)
		if err != nil {
			return conn, err
		}
		if conn.client != nil && !healthCheck {
			return conn, nil
		}
		if conn.client != nil {
			probeCtx, cancel := context.WithTimeout(ctx, remoteAgentHealthTimeout)
			_, err = conn.client.ServerStatus(probeCtx)
			cancel()
			if ctx.Err() != nil {
				return conn, ctx.Err()
			}
			a.hub.mu.RLock()
			current := a.hub.conns[sid]
			same := current == conn.state && current.gen == conn.gen && current.connected && current.client == conn.client
			a.hub.mu.RUnlock()
			if err == nil {
				if !same {
					continue
				}
				return conn, nil
			}
		}
		if !healthCheck || conn.state == nil || recovered {
			return conn, hostNotConnectedError{serverID: sid}
		}
		select {
		case <-a.reconnectRemoteAgentConnection(sid, conn):
		case <-ctx.Done():
			return conn, ctx.Err()
		}
		recovered = true
	}
}

// callAgentRPC routes a control-plane RPC to the host that owns its entity IDs.
func (a *app) callAgentRPC(ctx context.Context, defaultServerID, method string, params any, target any) (string, error) {
	sid, _, err := a.callAgentRPCWithGeneration(ctx, defaultServerID, method, params, target)
	return sid, err
}

func (a *app) callAgentRPCWithGeneration(ctx context.Context, defaultServerID, method string, params any, target any) (string, uint64, error) {
	sid, client, wireParams := a.routeAgentRPC(defaultServerID, params)
	if sid == localServerID {
		if client == nil {
			waited, err := a.awaitLocalConnectClient(ctx)
			if err != nil {
				a.recordControlFailure(sid, kongd.ClientFailure{Method: method, Stage: "wait_for_server", Err: err})
				return sid, 0, err
			}
			client = waited
		}
		if client == nil {
			err := hostNotConnectedError{serverID: sid}
			a.recordControlFailure(sid, kongd.ClientFailure{Method: method, Stage: "route", Err: err})
			return sid, 0, err
		}
		_, err := client.Call(ctx, method, wireParams, target)
		return sid, 0, err
	}

	if remoteAgentRPCIsIdempotentRead(method) {
		return a.callRemoteIdempotentAgentRPC(ctx, sid, method, wireParams, target)
	}

	conn, err := a.remoteAgentRPCConnection(ctx, sid, remoteAgentRPCNeedsHealthCheck(method))
	if err != nil {
		a.recordControlFailure(sid, kongd.ClientFailure{Method: method, Stage: "wait_for_server", Err: err})
		return sid, conn.gen, err
	}
	var decode func(json.RawMessage) error
	if target != nil {
		decode = func(raw json.RawMessage) error {
			return json.Unmarshal(qualifyAgentRawPayload(sid, raw), target)
		}
	}
	_, err = conn.client.CallWithDecoder(ctx, method, wireParams, decode)
	if errors.Is(err, kongd.ErrNotConnected) || errors.Is(err, kongd.ErrControlClosed) {
		a.reconnectRemoteAgentConnection(sid, conn)
		err = hostNotConnectedError{serverID: sid}
	}
	return sid, conn.gen, err
}

// callRemoteIdempotentAgentRPC sends idempotent session read/attach RPCs directly
// without paying an extra blocking server.status round-trip on every switch.
// If the socket turns out to be silently dead (no inbound frames and Ping fails
// after remoteAgentHealthTimeout) or drops mid-call, it reconnects and retries
// once on the replacement connection.
func (a *app) callRemoteIdempotentAgentRPC(ctx context.Context, sid, method string, wireParams any, target any) (string, uint64, error) {
	var decode func(json.RawMessage) error
	if target != nil {
		decode = func(raw json.RawMessage) error {
			return json.Unmarshal(qualifyAgentRawPayload(sid, raw), target)
		}
	}
	recovered := false
	for {
		conn, err := a.awaitRemoteAgentConnection(ctx, sid)
		if err != nil {
			a.recordControlFailure(sid, kongd.ClientFailure{Method: method, Stage: "wait_for_server", Err: err})
			return sid, conn.gen, err
		}
		if conn.client == nil {
			if conn.state == nil || recovered {
				offErr := hostNotConnectedError{serverID: sid}
				a.recordControlFailure(sid, kongd.ClientFailure{Method: method, Stage: "wait_for_server", Err: offErr})
				return sid, conn.gen, offErr
			}
			select {
			case <-a.reconnectRemoteAgentConnection(sid, conn):
			case <-ctx.Done():
				a.recordControlFailure(sid, kongd.ClientFailure{Method: method, Stage: "wait_for_server", Err: ctx.Err()})
				return sid, conn.gen, ctx.Err()
			}
			recovered = true
			continue
		}

		callCtx, cancelCall := context.WithCancel(ctx)
		callDone := make(chan struct{})
		var staleTriggered atomic.Bool
		startedAt := time.Now()

		// Only probe liveness if the call stays silent past remoteAgentAttachWatchdogDelay
		// with zero inbound frames; an actively streaming connection is never killed.
		go func(cl *kongd.Client) {
			watchDelay := remoteAgentAttachWatchdogDelay
			if watchDelay <= 0 {
				watchDelay = 2500 * time.Millisecond
			}
			timer := time.NewTimer(watchDelay)
			defer timer.Stop()
			for {
				select {
				case <-callDone:
					return
				case <-ctx.Done():
					return
				case <-timer.C:
				}
				lastAct := cl.LastActivityAt()
				if lastAct.After(startedAt) && time.Since(lastAct) < watchDelay {
					timer.Reset(watchDelay - time.Since(lastAct))
					continue
				}
				probeAt := time.Now()
				pingCtx, pingCancel := context.WithTimeout(callCtx, remoteAgentHealthTimeout)
				pingErr := cl.Ping(pingCtx)
				pingCancel()
				if callCtx.Err() != nil {
					return
				}
				if pingErr == nil {
					// Transport is alive; the remote server is just busy hydrating.
					return
				}
				if cl.LastActivityAt().After(probeAt) {
					// Inbound frames arrived while Pong was queued behind a large message.
					timer.Reset(watchDelay)
					continue
				}
				staleTriggered.Store(true)
				cancelCall()
				return
			}
		}(conn.client)

		_, err = conn.client.CallWithDecoder(callCtx, method, wireParams, decode)
		close(callDone)
		cancelCall()

		if err == nil {
			return sid, conn.gen, nil
		}
		if staleTriggered.Load() && ctx.Err() == nil {
			if !recovered && conn.state != nil {
				select {
				case <-a.reconnectRemoteAgentConnection(sid, conn):
				case <-ctx.Done():
					return sid, conn.gen, ctx.Err()
				}
				recovered = true
				continue
			}
			a.reconnectRemoteAgentConnection(sid, conn)
			return sid, conn.gen, hostNotConnectedError{serverID: sid}
		}
		if errors.Is(err, kongd.ErrNotConnected) || errors.Is(err, kongd.ErrControlClosed) {
			if !recovered && conn.state != nil && ctx.Err() == nil {
				select {
				case <-a.reconnectRemoteAgentConnection(sid, conn):
				case <-ctx.Done():
					return sid, conn.gen, ctx.Err()
				}
				recovered = true
				continue
			}
			a.reconnectRemoteAgentConnection(sid, conn)
			return sid, conn.gen, hostNotConnectedError{serverID: sid}
		}
		return sid, conn.gen, err
	}
}

func (a *app) canApplyAgentRPCResult(sid, sessionID string, sv *agentSessionView, gen uint64, err error) bool {
	if a.agent.sessions[sessionID] != sv {
		return false
	}
	// A successful mutation remains authoritative even if a route changes while
	// its response is in flight. Its turn ID must still reach the optimistic item
	// so a successful send is not rendered as an unresolved failure.
	if err == nil {
		return true
	}
	if sid == localServerID {
		return a.serverGenFor(sid) == gen
	}
	// Preserve a remote send failure long enough to restore the draft and show
	// the localized reconnect message, even if the failed generation already
	// advanced to a replacement connection.
	return true
}

func (a *app) canApplyAgentCreateResult(sid string, gen uint64, err error) bool {
	if sid == localServerID {
		return a.serverGenFor(sid) == gen
	}
	// On remote hosts (including mobile), a reconnect during session creation
	// advances conn.gen. Dropping the response would orphan a newly created
	// session without starting its first turn or restoring the draft on error.
	return true
}

// remoteAttachmentStageTimeout returns a generous timeout for streaming local
// attachments (including large mobile videos) to a remote host so uploads do
// not share or exhaust the turn-start RPC timeout.
func (a *app) remoteAttachmentStageTimeout(serverID string, atts []string, media []agentsvc.MediaInput) time.Duration {
	if !a.shouldUseRemoteFS(serverID) || (len(atts) == 0 && len(media) == 0) {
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
	// Base 60s plus ~4s per MiB (256 KiB/s floor for cellular/relay), capped at 5 minutes.
	const (
		minStageTimeout = 60 * time.Second
		maxStageTimeout = 5 * time.Minute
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

// stageRemoteTurnAttachments uploads local file paths and file-backed media items
// to `<StateDir>/uploads/` on the remote server before starting or steering a remote turn.
func (a *app) stageRemoteTurnAttachments(ctx context.Context, serverID string, atts []string, media []agentsvc.MediaInput) ([]string, []agentsvc.MediaInput, error) {
	if !a.shouldUseRemoteFS(serverID) || (len(atts) == 0 && len(media) == 0) {
		return atts, media, nil
	}
	client := a.serverClientFor(serverID)
	if client == nil && normalizeServerID(serverID) != localServerID {
		conn, err := a.remoteAgentRPCConnection(ctx, serverID, true)
		if err != nil {
			return nil, nil, err
		}
		client = conn.client
	}
	if client == nil {
		return nil, nil, hostNotConnectedError{serverID: serverID}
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
		remotePath, uErr := client.UploadAttachmentFile(ctx, clean, name, mimeType)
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

// onRemoteProjectAddedRaw handles the qualified JSON payload returned by `codex.project.add`
// when opening a folder on a remote host via `RemoteFolderPicker`.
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
	a.hub.mu.Lock()
	a.hub.activeServerID = sid
	if sid != localServerID {
		if st := a.hub.conns[sid]; st != nil {
			st.agentIndex = qualifyAgentIndex(sid, out.Index)
		}
	} else {
		a.hub.localAgentIndex = out.Index
	}
	a.hub.mu.Unlock()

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
	a.saveRemoteHostsCacheAsync()
	a.invalidateAllWindows()
}

// qualifyCodexRawPayload re-namespaces `id` / `project_id` / `session_id` fields in a remote server's RPC JSON response.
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
	a.hub.mu.Lock()
	hasRemote := len(a.hub.hosts) > 0
	if sid == localServerID {
		a.hub.localAgentIndex = snap
	} else if st := a.hub.conns[sid]; st != nil {
		st.agentIndex = qualifyAgentIndex(sid, snap)
	}
	a.hub.mu.Unlock()
	if sid == localServerID {
		a.agent.indexLoaded = true
	}

	if sid == localServerID && !hasRemote {
		a.applyAgentIndex(snap)
		return
	}
	a.rebuildMergedAgentIndex()
	if sid != localServerID {
		a.saveRemoteHostsCacheAsync()
	}
}

func (a *app) rebuildMergedAgentIndex() {
	a.hub.mu.RLock()
	merged := a.hub.localAgentIndex
	merged.Projects = slices.Clone(merged.Projects)
	merged.Sessions = slices.Clone(merged.Sessions)
	merged.ArchivedSessions = slices.Clone(merged.ArchivedSessions)
	for _, h := range a.hub.hosts {
		if h.Disabled {
			continue
		}
		st := a.hub.conns[h.ID]
		if st == nil {
			continue
		}
		merged.Projects = append(merged.Projects, st.agentIndex.Projects...)
		merged.Sessions = append(merged.Sessions, st.agentIndex.Sessions...)
		merged.ArchivedSessions = append(merged.ArchivedSessions, st.agentIndex.ArchivedSessions...)
	}
	a.hub.mu.RUnlock()

	a.applyAgentIndex(merged)
}

func (a *app) onRemoteHostAgentDisconnected(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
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
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	if st := a.hub.conns[sid]; st != nil {
		return st.gen
	}
	return 0
}

func (a *app) hasControlBackendFor(serverID string) bool {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return (a.server.client != nil && a.server.connected) || a.agent.localSvc != nil
	}
	return a.serverClientFor(sid) != nil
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

func (a *app) applyRemoteTerminalSessionIndex(serverID string, list []termsvc.SessionInfo) []termsvc.SessionInfo {
	sid := normalizeServerID(serverID)
	qualified := qualifyTerminalInfos(sid, list)
	a.hub.mu.Lock()
	if st := a.hub.conns[sid]; st != nil {
		st.terminals = qualified
	}
	a.hub.mu.Unlock()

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

func (a *app) onRemoteHostTerminalsDisconnected(serverID string) {
	sid := normalizeServerID(serverID)
	if a.layout == nil {
		return
	}
	for blockID, blk := range a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindTerminal || serverIDForBlock(blk) != sid {
			continue
		}
		a.detachTerminalBlockView(blockID)
	}
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
