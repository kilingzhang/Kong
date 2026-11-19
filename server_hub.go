package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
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
	e := strings.ToLower(strings.TrimSpace(ep))
	switch {
	case strings.HasPrefix(e, "unix://"):
		return "local"
	case strings.HasPrefix(e, "ssh://"):
		return "ssh"
	case strings.HasPrefix(e, "quic://"), strings.HasPrefix(e, "p2p://"):
		return "p2p"
	case strings.HasPrefix(e, "tailnet://"), strings.HasPrefix(e, "tailnet-serve://"):
		return "tailscale"
	case strings.HasPrefix(e, "https://"), strings.HasPrefix(e, "wss://"):
		host := endpointHostname(e)
		if host == "ts.net" || strings.HasSuffix(host, ".ts.net") {
			return "tailscale"
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
			if isTailscaleIPAddr(ip) {
				return "tailscale"
			}
			if isLANIPAddr(ip) {
				return "lan"
			}
		}
		if strings.HasSuffix(host, ".local") {
			return "lan"
		}
		return "https"
	default:
		if strings.Contains(e, ".ts.net") {
			return "tailscale"
		}
		return "tcp"
	}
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
	case strings.HasPrefix(e, "unix://"), strings.HasPrefix(e, "ssh://"), strings.HasPrefix(e, "https://"), strings.HasPrefix(e, "wss://"), strings.HasPrefix(e, "quic://"), strings.HasPrefix(e, "p2p://"):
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
	Endpoint  string
	Transport string
	Active    bool
	Probing   bool
	RTTMs     int64
	LastErr   string
	CheckedAt time.Time
}

type serverConnState struct {
	record            kongd.HostRecord
	client            *kongd.Client
	connecting        bool
	connected         bool
	installing        bool
	needsInstall      bool
	activeEndpoint    string
	activeRouteIdx    int
	routes            []endpointRouteState
	transportKind     string
	rttMs             int64
	pinging           bool
	pingErr           string
	status            kongd.ServerStatus
	agentIndex        agentsvc.IndexSnapshot
	antigravityStatus agentsvc.AntigravityStatus
	antigravityLoaded bool
	terminals         []termsvc.SessionInfo
	lastErr           string
	gen               uint64
	retryAttempt      int
	retriesExhausted  bool
	stopRequested     bool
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

func (a *app) serverLabel(serverID string) string {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.msg().HostLocalLabel()
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	if st, ok := a.hub.conns[sid]; ok && st != nil && strings.TrimSpace(st.record.Label) != "" {
		return st.record.Label
	}
	for _, h := range a.hub.hosts {
		if h.ID == sid && strings.TrimSpace(h.Label) != "" {
			return h.Label
		}
	}
	return sid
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
				st.agentIndex = qualifyAgentIndex(sid, snap.AgentIndex)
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
			AgentIndex:    st.agentIndex,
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
	for id, st := range a.hub.conns {
		rec, exists := wanted[id]
		if !exists || rec.Disabled {
			st.gen++
			st.stopRequested = true
			st.connecting = false
			st.connected = false
			if st.client != nil {
				toClose = append(toClose, st.client)
				st.client = nil
			}
			if !exists {
				delete(a.hub.conns, id)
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
				routes:         buildInitialRouteStates(rec.Endpoints, localNet),
			}
			if len(rec.Endpoints) > 0 {
				st.transportKind = classifyEndpointTransportWithNetwork(rec.Endpoints[0], localNet)
			}
			a.hub.conns[rec.ID] = st
			if !rec.Disabled {
				toConnect = append(toConnect, rec.ID)
			}
			continue
		}
		rawEndpointsChanged := !slices.Equal(st.record.Endpoints, rec.Endpoints)
		endpointsChanged := rawEndpointsChanged ||
			st.record.Token != rec.Token ||
			st.record.TLSFingerprint != rec.TLSFingerprint ||
			st.record.SSHAgent != rec.SSHAgent
		wasDisabled := st.record.Disabled
		st.record = rec
		if rawEndpointsChanged {
			st.routes = buildInitialRouteStates(rec.Endpoints, localNet)
			st.activeRouteIdx = -1
			if len(rec.Endpoints) > 0 {
				st.transportKind = classifyEndpointTransportWithNetwork(rec.Endpoints[0], localNet)
			} else {
				st.transportKind = ""
			}
		}
		if wasDisabled {
			st.retryAttempt = 0
			st.retriesExhausted = false
		}
		if !rec.Disabled && !st.retriesExhausted && (endpointsChanged || wasDisabled || (!st.connected && !st.connecting)) {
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
	for _, sid := range toConnect {
		a.connectRemoteHostAsync(sid)
	}
	a.rebuildMergedAgentIndex()
	a.invalidateAllWindows()
}

func (a *app) remoteClientLabel() string {
	if label := strings.TrimSpace(a.prefs.Server.ClientLabel); label != "" {
		return label
	}
	if platformDesktop {
		return "Kong Desktop"
	}
	return "Kong Mobile"
}

const (
	happyEyeballsStagger     = 250 * time.Millisecond
	directDialTimeout        = 4 * time.Second
	p2pDialTimeout           = 12 * time.Second
	sshDialTimeout           = 45 * time.Second
	failbackDebounce         = 800 * time.Millisecond
	maxRemoteHostAutoRetries = 3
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

func dialTimeoutForEndpoint(ep string) time.Duration {
	lower := strings.ToLower(strings.TrimSpace(ep))
	switch {
	case strings.HasPrefix(lower, "ssh://"):
		return sshDialTimeout
	case strings.HasPrefix(lower, "p2p://"):
		return p2pDialTimeout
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

func (a *app) connectSingleEndpoint(ctx context.Context, sid string, connTag *atomic.Uint64, rec kongd.HostRecord, ep string) (*kongd.Client, kongd.BootstrapOutput, int64, error) {
	stateDir := a.server.cfg.StateDir
	clientLabel := a.remoteClientLabel()
	var p2pDial func(context.Context) (kongd.P2PDialResult, error)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ep)), "p2p://") {
		p2pDial = func(dCtx context.Context) (kongd.P2PDialResult, error) {
			return a.dialP2PHost(dCtx, rec, ep)
		}
	}
	start := time.Now()
	c, b, err := kongd.Connect(ctx, kongd.ClientOptions{
		Config:          kongd.Config{StateDir: stateDir},
		Endpoint:        ep,
		HostLabel:       rec.Label,
		TLSFingerprint:  rec.TLSFingerprint,
		SSHAgent:        rec.SSHAgent,
		AskpassHandler:  a.sshPrompts.HandlerForHost(sid, rec.Label),
		BearerToken:     rec.Token,
		P2PDial:         p2pDial,
		WantDataTickets: true,
		ClientLabel:     clientLabel,
		ClientKind:      "app",
		AutoStart:       false,
		OnFailure: func(f kongd.ClientFailure) {
			a.recordControlFailure(sid, f)
		},
		OnEvent: func(ev kongd.SequencedEvent) {
			tag := connTag.Load()
			if tag == 0 {
				return
			}
			a.runHubUIUpdate(func() {
				a.handleRemoteHostEvent(sid, tag, ev)
			})
		},
		OnDisconnect: func(dErr error) {
			tag := connTag.Load()
			if tag == 0 {
				return
			}
			a.runHubUIUpdate(func() {
				a.handleRemoteHostDisconnect(sid, tag, dErr)
			})
		},
	})
	rtt := max(time.Since(start).Milliseconds(), 1)
	return c, b, rtt, err
}

// retryRemoteHostAsync resets bounded auto-retry exhaustion on explicit user action
// (e.g. clicking Retry in Settings) and immediately dials the host again.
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
		st.retriesExhausted = false
		st.lastErr = ""
		if st.record.Source == "icloud" && strings.TrimSpace(st.record.Token) == "" {
			triggerCloud = true
		}
	}
	a.hub.mu.Unlock()
	if triggerCloud {
		a.triggerCloudMeshSync()
	}
	a.connectRemoteHostAsync(sid)
}

// connectRemoteHostAsync runs a 250ms staggered Happy Eyeballs race across `record.Endpoints`.
func (a *app) connectRemoteHostAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		if platformDesktop {
			a.connectServerAsync()
		}
		return
	}

	localNet := a.server.status.Network
	a.hub.mu.Lock()
	st := a.hub.conns[sid]
	if st == nil || st.record.Disabled || len(st.record.Endpoints) == 0 {
		a.hub.mu.Unlock()
		return
	}
	st.gen++
	gen := st.gen
	st.stopRequested = false
	st.connecting = true
	st.needsInstall = false
	st.lastErr = ""
	st.pinging = false
	st.pingErr = ""
	st.activeRouteIdx = -1
	st.routes = buildInitialRouteStates(st.record.Endpoints, localNet)
	if len(st.routes) > 0 {
		st.routes[0].Probing = true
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
	a.invalidateAllWindows()

	if len(routesSnapshot) == 0 {
		return
	}

	var connTag atomic.Uint64
	connTag.Store(gen)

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
		}

		resCh := make(chan attemptResult, len(routesSnapshot))
		earlyNext := make(chan struct{}, len(routesSnapshot))
		var wg sync.WaitGroup

		for i, r := range routesSnapshot {
			if i > 0 {
				timer := time.NewTimer(happyEyeballsStagger)
				select {
				case <-raceCtx.Done():
					timer.Stop()
					goto collect
				case <-earlyNext:
					timer.Stop()
				case <-timer.C:
				}
			}
			a.hub.mu.RLock()
			cur := a.hub.conns[sid]
			canceled := cur == nil || cur.gen != gen || cur.stopRequested || a.allowQuit
			a.hub.mu.RUnlock()
			if canceled || raceCtx.Err() != nil {
				cancelRace()
				return
			}

			wg.Add(1)
			go func(idx int, ep string) {
				defer wg.Done()
				dialCtx, dialCancel := context.WithTimeout(raceCtx, dialTimeoutForEndpoint(ep))
				defer dialCancel()
				c, b, rtt, err := a.connectSingleEndpoint(dialCtx, sid, &connTag, rec, ep)
				resCh <- attemptResult{
					idx:     idx,
					ep:      ep,
					client:  c,
					boot:    b,
					rttMs:   rtt,
					err:     err,
					missing: remoteServerMissing(err),
				}
				if err != nil {
					select {
					case earlyNext <- struct{}{}:
					default:
					}
				}
			}(i, r.Endpoint)
		}

	collect:
		go func() {
			wg.Wait()
			close(resCh)
		}()

		var winner *attemptResult
		var missingRemoteBinary bool
		now := time.Now()
		for res := range resCh {
			routesSnapshot[res.idx].Probing = false
			routesSnapshot[res.idx].CheckedAt = now
			if res.err == nil {
				routesSnapshot[res.idx].RTTMs = res.rttMs
				routesSnapshot[res.idx].LastErr = ""
				if winner == nil {
					cp := res
					winner = &cp
					cancelRace()
				} else if res.client != nil {
					go res.client.Close(context.Background())
				}
				continue
			}
			if !errors.Is(res.err, context.Canceled) {
				routesSnapshot[res.idx].LastErr = res.err.Error()
			}
			if res.missing {
				missingRemoteBinary = true
			}
		}
		for i := range routesSnapshot {
			routesSnapshot[i].Probing = false
			routesSnapshot[i].Active = winner != nil && i == winner.idx
		}

		a.runHubUIUpdate(func() {
			a.hub.mu.Lock()
			cur := a.hub.conns[sid]
			if cur == nil || cur.gen != gen || cur.stopRequested || a.allowQuit {
				a.hub.mu.Unlock()
				if winner != nil && winner.client != nil {
					go winner.client.Close(context.Background())
				}
				return
			}
			cur.connecting = false
			cur.routes = routesSnapshot
			if winner == nil {
				cur.connected = false
				cur.activeRouteIdx = -1
				cur.needsInstall = missingRemoteBinary
				cur.lastErr = summarizeRouteErrors(routesSnapshot)
				cur.retryAttempt++
				attempt := cur.retryAttempt
				exhausted := missingRemoteBinary || attempt > maxRemoteHostAutoRetries
				cur.retriesExhausted = exhausted
				a.hub.mu.Unlock()
				a.recordDiag("server", "connect_failed", map[string]any{
					"server_id": sid, "attempt": attempt, "needs_install": missingRemoteBinary, "exhausted": exhausted,
				})
				if !exhausted {
					a.scheduleRemoteHostRetry(sid, gen, attempt)
				}
				a.invalidateAllWindows()
				return
			}

			sameEpoch := sameKongdProcessEpoch(cur.status, winner.boot.ServerStatus)
			cur.client = winner.client
			cur.connected = true
			cur.retryAttempt = 0
			cur.retriesExhausted = false
			cur.needsInstall = false
			cur.lastErr = ""
			cur.activeRouteIdx = winner.idx
			cur.activeEndpoint = winner.ep
			resolvedTK := classifyConnectedTransport(winner.ep, winner.boot.ServerStatus)
			if rt := winner.client.ResolvedTransport(); rt == "relay" || rt == "p2p" {
				resolvedTK = rt
			}
			cur.transportKind = resolvedTK
			if winner.idx >= 0 && winner.idx < len(routesSnapshot) {
				routesSnapshot[winner.idx].Transport = resolvedTK
			}
			cur.rttMs = winner.rttMs
			cur.status = winner.boot.ServerStatus
			cur.agentIndex = qualifyAgentIndex(sid, winner.boot.AgentIndex)
			cur.terminals = qualifyTerminalInfos(sid, winner.boot.Terminals)
			a.hub.mu.Unlock()
			a.recordDiag("server", "connected", map[string]any{
				"server_id": sid, "client_id": winner.boot.ClientID, "instance_id": winner.boot.ServerStatus.InstanceID,
				"api_revision": winner.boot.ServerStatus.APIRevision, "rtt_ms": winner.rttMs, "route_idx": winner.idx,
			})

			// Persist newly learned HostID / TLSFingerprint (and new LAN routes on paired hosts) when changed.
			a.enrichConnectedHostMetadata(rec, winner.boot.ServerStatus)

			a.syncAgentSettingsToClient(winner.client)
			a.refreshAntigravityStatusForServerAsync(sid)
			a.rebuildMergedAgentIndex()
			a.onRemoteTerminalServerConnected(sid, winner.boot.Terminals)
			a.reattachDisconnectedSessionsForServer(sid, sameEpoch)
			a.saveRemoteHostsCacheAsync()
			a.invalidateAllWindows()
		})
	}()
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
	store := a.remoteHostStore()
	if store == nil {
		return
	}
	updated := rec
	changed := false
	if st.HostID != "" && strings.TrimSpace(updated.HostID) == "" {
		updated.HostID = st.HostID
		changed = true
	}
	if fp, ok := kongd.NormalizeTLSFingerprint(st.Network.TLSFingerprint); ok && strings.TrimSpace(updated.TLSFingerprint) == "" {
		updated.TLSFingerprint = fp
		changed = true
	}
	// Only merge advertised LAN/Tailscale endpoints automatically when the host holds a bearer token,
	// avoiding unsolicited 401 probes on anonymous hosts or overriding un-tokenized Tailscale records.
	if strings.TrimSpace(updated.Token) != "" && updated.HostID != "" {
		var additions []string
		for _, aEP := range st.Network.LANAddresses {
			if aEP = strings.TrimSpace(aEP); aEP != "" && !slices.Contains(updated.Endpoints, aEP) {
				additions = append(additions, aEP)
			}
		}
		var tailAdditions []string
		for _, aEP := range st.Network.PublicAddresses {
			if aEP = strings.TrimSpace(aEP); aEP != "" && !slices.Contains(updated.Endpoints, aEP) && !slices.Contains(additions, aEP) {
				tailAdditions = append(tailAdditions, aEP)
			}
		}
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
	if !changed {
		return
	}
	go func() {
		pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer pCancel()
		_, _ = store.PutHost(pCtx, updated)
	}()
}

// notifyNetworkPathChanged debounces OS/local network transitions and triggers LAN failback probes.
func (a *app) notifyNetworkPathChanged() {
	if a == nil {
		return
	}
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

// probePreferredRoutes checks higher-priority routes only for connected hosts running on a fallback route.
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
	a.hub.mu.RLock()
	for sid, st := range a.hub.conns {
		if st == nil || !st.connected || st.stopRequested || st.record.Disabled || st.activeRouteIdx <= 0 {
			continue
		}
		targets = append(targets, target{
			sid:    sid,
			gen:    st.gen,
			rec:    st.record,
			maxIdx: min(st.activeRouteIdx, len(st.record.Endpoints)),
		})
	}
	a.hub.mu.RUnlock()

	for _, tgt := range targets {
		go a.probeHigherRoutesForHost(tgt.sid, tgt.gen, tgt.rec, tgt.maxIdx)
	}
}

func (a *app) probeHigherRoutesForHost(sid string, startGen uint64, rec kongd.HostRecord, maxIdx int) {
	if maxIdx <= 0 || len(rec.Endpoints) == 0 {
		return
	}
	probeCtx, cancelProbe := context.WithTimeout(context.Background(), directDialTimeout)
	defer cancelProbe()

	type candidateResult struct {
		idx    int
		ep     string
		client *kongd.Client
		boot   kongd.BootstrapOutput
		rttMs  int64
		tag    *atomic.Uint64
		err    error
	}
	resCh := make(chan candidateResult, maxIdx)
	var wg sync.WaitGroup
	for i := 0; i < maxIdx && i < len(rec.Endpoints); i++ {
		ep := strings.TrimSpace(rec.Endpoints[i])
		lowerEP := strings.ToLower(ep)
		if ep == "" || strings.HasPrefix(lowerEP, "ssh://") || strings.HasPrefix(lowerEP, "p2p://") {
			continue
		}
		wg.Add(1)
		go func(idx int, endpoint string) {
			defer wg.Done()
			var tag atomic.Uint64
			c, b, rtt, err := a.connectSingleEndpoint(probeCtx, sid, &tag, rec, endpoint)
			resCh <- candidateResult{idx: idx, ep: endpoint, client: c, boot: b, rttMs: rtt, tag: &tag, err: err}
		}(i, ep)
	}
	go func() {
		wg.Wait()
		close(resCh)
	}()

	var best *candidateResult
	for res := range resCh {
		if res.err != nil {
			continue
		}
		if best == nil || res.idx < best.idx {
			if best != nil && best.client != nil {
				go best.client.Close(context.Background())
			}
			cp := res
			best = &cp
			if best.idx == 0 {
				cancelProbe()
			}
		} else if res.client != nil {
			go res.client.Close(context.Background())
		}
	}
	if best == nil || best.client == nil {
		return
	}

	a.runHubUIUpdate(func() {
		a.hub.mu.Lock()
		cur := a.hub.conns[sid]
		if cur == nil || !cur.connected || cur.gen != startGen || cur.stopRequested || cur.activeRouteIdx <= best.idx || a.allowQuit {
			a.hub.mu.Unlock()
			go best.client.Close(context.Background())
			return
		}
		oldClient := cur.client
		cur.gen++
		newGen := cur.gen
		best.tag.Store(newGen)
		cur.client = best.client
		cur.activeRouteIdx = best.idx
		cur.activeEndpoint = best.ep
		cur.transportKind = classifyConnectedTransport(best.ep, best.boot.ServerStatus)
		cur.rttMs = best.rttMs
		cur.status = best.boot.ServerStatus
		now := time.Now()
		for i := range cur.routes {
			cur.routes[i].Active = i == best.idx
			if i == best.idx {
				cur.routes[i].RTTMs = best.rttMs
				cur.routes[i].LastErr = ""
				cur.routes[i].CheckedAt = now
			}
		}
		a.hub.mu.Unlock()

		if oldClient != nil {
			go oldClient.Close(context.Background())
		}
		a.recordDiag("server", "route_failback", map[string]any{
			"server_id": sid, "route_idx": best.idx, "rtt_ms": best.rttMs,
		})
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
		start := time.Now()
		var probeErr error
		lowerEP := strings.ToLower(ep)
		if strings.HasPrefix(lowerEP, "ssh://") || strings.HasPrefix(lowerEP, "quic://") || strings.HasPrefix(lowerEP, "p2p://") {
			var tag atomic.Uint64
			c, _, _, err := a.connectSingleEndpoint(ctx, sid, &tag, rec, ep)
			probeErr = err
			if c != nil {
				go c.Close(context.Background())
			}
		} else {
			hc, baseURL, err := kongd.HTTPClientForOptions(kongd.ClientOptions{
				Config:         kongd.Config{StateDir: a.server.cfg.StateDir},
				Endpoint:       ep,
				HostLabel:      rec.Label,
				TLSFingerprint: rec.TLSFingerprint,
				BearerToken:    rec.Token,
			}, timeout)
			if err != nil {
				probeErr = err
			} else {
				if tr, ok := hc.Transport.(*http.Transport); ok && tr != nil {
					defer tr.CloseIdleConnections()
				}
				req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/status", nil)
				if reqErr != nil {
					probeErr = reqErr
				} else {
					if rec.Token != "" {
						req.Header.Set("Authorization", "Bearer "+rec.Token)
					}
					resp, doErr := hc.Do(req)
					if doErr != nil {
						probeErr = doErr
					} else {
						_ = resp.Body.Close()
						if resp.StatusCode >= 400 {
							probeErr = fmt.Errorf("HTTP %d", resp.StatusCode)
						}
					}
				}
			}
		}
		rttMs := max(time.Since(start).Milliseconds(), 1)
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
		apply := func() {
			a.applyRemoteHostPing(sid, gen, max(rttMs, 1), err)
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
func (a *app) applyRemoteHostPing(serverID string, gen uint64, rttMs int64, pingErr error) {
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
	}
	a.hub.mu.Unlock()
	a.invalidateAllWindows()
}

func (a *app) connectedRemoteClients() []*kongd.Client {
	if a == nil {
		return nil
	}
	a.hub.mu.RLock()
	defer a.hub.mu.RUnlock()
	var out []*kongd.Client
	for _, st := range a.hub.conns {
		if st != nil && st.connected && st.client != nil {
			out = append(out, st.client)
		}
	}
	return out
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
	st.connecting = false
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
		st.connecting = false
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
}

func (a *app) handleRemoteHostEvent(serverID string, gen uint64, ev kongd.SequencedEvent) {
	a.hub.mu.RLock()
	st := a.hub.conns[serverID]
	valid := st != nil && st.gen == gen && !st.stopRequested
	a.hub.mu.RUnlock()
	if !valid {
		return
	}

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
			a.rebuildMergedAgentIndex()
			a.saveRemoteHostsCacheAsync()
		}

	case "agent_title_event":
		var tev agentsvc.TitleEvent
		if json.Unmarshal(ev.Data, &tev) == nil {
			a.handleAgentTitleEvent(tev)
		}

	case "agent_session_event":
		var sev agentsvc.SessionEvent
		if json.Unmarshal(ev.Data, &sev) == nil {
			a.applyAgentSessionEvent(qualifyAgentSessionEvent(serverID, sev))
		}

	case "agent_session_events_batch":
		var batch []agentsvc.SessionEvent
		if json.Unmarshal(ev.Data, &batch) == nil {
			for _, sev := range batch {
				a.applyAgentSessionEvent(qualifyAgentSessionEvent(serverID, sev))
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
	case "antigravity_status_changed":
		var st agentsvc.AntigravityStatus
		if json.Unmarshal(ev.Data, &st) == nil {
			a.applyAntigravityStatus(serverID, st)
		}
	}
	a.invalidateAllWindows()
}

func (a *app) handleRemoteHostDisconnect(serverID string, gen uint64, dErr error) {
	a.hub.mu.Lock()
	st := a.hub.conns[serverID]
	if st == nil || st.gen != gen {
		a.hub.mu.Unlock()
		return
	}
	st.connected = false
	st.connecting = false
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
	exhausted := attempt > maxRemoteHostAutoRetries
	st.retriesExhausted = exhausted
	shouldRetry := !st.stopRequested && !st.record.Disabled && !a.allowQuit && !exhausted
	a.hub.mu.Unlock()

	if shouldRetry || exhausted {
		a.recordDiag("server", "disconnected", map[string]any{"server_id": serverID, "attempt": attempt, "exhausted": exhausted})
	}
	a.onRemoteHostAgentDisconnected(serverID)
	a.onRemoteHostTerminalsDisconnected(serverID)
	if shouldRetry {
		a.scheduleRemoteHostRetry(serverID, gen, attempt)
	}
	a.invalidateAllWindows()
}

func (a *app) scheduleRemoteHostRetry(serverID string, gen uint64, attempt int) {
	if attempt <= 0 || attempt > maxRemoteHostAutoRetries {
		return
	}
	delay := 1500 * time.Millisecond
	for i := 1; i < attempt && delay < 15*time.Second; i++ {
		delay *= 2
		if delay > 15*time.Second {
			delay = 15 * time.Second
		}
	}
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			a.hub.mu.RLock()
			st := a.hub.conns[serverID]
			ok := st != nil && st.gen == gen && !st.stopRequested && !st.record.Disabled && !st.retriesExhausted && !st.connected && !st.connecting && !a.allowQuit
			a.hub.mu.RUnlock()
			if ok {
				a.connectRemoteHostAsync(serverID)
			}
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
		s.SideChat.MergeBackSourceSessionID = qualifyServerEntityID(sid, s.SideChat.MergeBackSourceSessionID)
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

// callCodexRPC routes a Codex control-plane RPC to its owning ServerHub connection,
// unwrapping qualified entity IDs on request and re-qualifying entity IDs on response.
func (a *app) callAgentRPC(ctx context.Context, defaultServerID, method string, params any, target any) (string, error) {
	sid, client, wireParams := a.routeAgentRPC(defaultServerID, params)
	if client == nil && sid == localServerID {
		waited, wErr := a.awaitLocalConnectClient(ctx)
		if wErr != nil {
			a.recordControlFailure(sid, kongd.ClientFailure{Method: method, Stage: "wait_for_server", Err: wErr})
			return sid, wErr
		}
		client = waited
	}
	if client == nil {
		err := hostNotConnectedError{serverID: sid}
		a.recordControlFailure(sid, kongd.ClientFailure{Method: method, Stage: "route", Err: err})
		return sid, err
	}
	if sid == localServerID || target == nil {
		_, err := client.Call(ctx, method, wireParams, target)
		return sid, err
	}
	_, err := client.CallWithDecoder(ctx, method, wireParams, func(raw json.RawMessage) error {
		return json.Unmarshal(qualifyAgentRawPayload(sid, raw), target)
	})
	return sid, err
}

// stageRemoteTurnAttachments uploads local file paths and file-backed media items
// to `<StateDir>/uploads/` on the remote server before starting or steering a remote turn.
func (a *app) stageRemoteTurnAttachments(ctx context.Context, serverID string, atts []string, media []agentsvc.MediaInput) ([]string, []agentsvc.MediaInput, error) {
	if !a.shouldUseRemoteFS(serverID) || (len(atts) == 0 && len(media) == 0) {
		return atts, media, nil
	}
	client := a.serverClientFor(serverID)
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
		data, rErr := os.ReadFile(clean)
		if rErr != nil {
			return "", false, rErr
		}
		if strings.TrimSpace(name) == "" {
			name = filepath.Base(clean)
		}
		remotePath, uErr := client.UploadAttachmentBytes(ctx, name, mimeType, data)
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
			blk.TerminalCwd = item.cwd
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
