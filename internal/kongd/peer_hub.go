//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"slices"
	"strings"
	"sync"
	"time"
)

type peerRemoteAttachKey struct {
	nodeID    string
	sessionID string
}

type peerConnectedSession struct {
	cli        *kongrpc.Client
	boot       kongrpc.BootstrapOutput
	probeRTTMs int
}

type peerEntry struct {
	record               kongproto.HostRecord
	mu                   sync.RWMutex
	connector            *meshconn.HostConnector[*peerConnectedSession]
	client               *kongrpc.Client
	online               bool
	connecting           bool
	activeRoute          string
	activeEndpoint       string
	irohPathKind         string
	tailscaleRelay       string
	tailscaleDirectAddr  string
	rttMs                int
	connectedAt          time.Time
	disconnectCount      int
	lastDisconnectReason string
	authFailed           bool
	authError            string
	lastError            string
	lastDialedToken      string
	lastDialedFP         string
	channelStatuses      []meshconn.ChannelStatus
	hostID               string
	label                string
	caps                 peerCapabilityFlags
	idx                  peerIndexSyncState
	presence             peerPresenceState
	terminals            []kongproto.SessionInfo
	drafts               map[string]agentproto.ComposerDraft
	nodeConfig           *kongproto.NodeConfig
	extensions           []kongrpc.ExtensionStatusInfo
	accountLimits        []kongproto.ProviderAccountLimits
	proxyTransport       kongrpc.ClientTransportCache
	tsBootstrapping      bool
	closed               bool
}

type peerPresenceState struct {
	state      kongproto.NodePresenceState
	reason     string
	lastSeenMs int64
	dormant    bool
}

type peerCapabilityFlags struct {
	capabilities   *kongproto.NodeCapabilities
	card           *kongproto.NodeCard
	translateReady bool
	allowBorrow    bool
	selfLoop       bool
}

// peerHub manages server-to-server mesh connections via HostConnector, aggregates
// the mesh-wide project/session index across online and offline-cached direct peers,
// replicates MeshProfile updates, and routes single-hop cross-node RPCs and streams.
type peerHub struct {
	server *Server

	mu               sync.RWMutex
	started          bool
	ctx              context.Context
	cancel           context.CancelFunc
	localNetFn       func(ctx context.Context) meshconn.LocalNetSnapshot
	peers            map[string]*peerEntry // recordID -> peerEntry
	remoteSubs       map[peerRemoteAttachKey]map[*controlConn]struct{}
	connRemoteSub    map[*controlConn]map[peerRemoteAttachKey]struct{}
	remoteSubLastSeq map[peerRemoteAttachKey]uint64
	nextObserverID   uint64
	sessionObs       map[string]map[uint64]func(agentproto.SessionEvent)
	broadcast        meshBroadcastState
}

func newPeerHub(s *Server) *peerHub {
	return &peerHub{
		server:           s,
		peers:            make(map[string]*peerEntry),
		remoteSubs:       make(map[peerRemoteAttachKey]map[*controlConn]struct{}),
		connRemoteSub:    make(map[*controlConn]map[peerRemoteAttachKey]struct{}),
		remoteSubLastSeq: make(map[peerRemoteAttachKey]uint64),
		sessionObs:       make(map[string]map[uint64]func(agentproto.SessionEvent)),
	}
}

func (h *peerHub) Start(parent context.Context) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.started {
		h.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	h.ctx = ctx
	h.cancel = cancel
	h.started = true
	h.broadcast.reset()
	h.mu.Unlock()

	h.Reconcile()
}

func (h *peerHub) Stop() {
	if h == nil {
		return
	}
	h.mu.Lock()
	cancel := h.cancel
	h.started = false
	peers := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.peers = make(map[string]*peerEntry)
	h.remoteSubs = make(map[peerRemoteAttachKey]map[*controlConn]struct{})
	h.connRemoteSub = make(map[*controlConn]map[peerRemoteAttachKey]struct{})
	h.remoteSubLastSeq = make(map[peerRemoteAttachKey]uint64)
	h.mu.Unlock()
	h.broadcast.stop()

	if cancel != nil {
		cancel()
	}
	for _, p := range peers {
		h.closePeer(p)
	}
}

func (h *peerHub) closePeer(p *peerEntry) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	if p.idx.cacheSaveTimer != nil {
		p.idx.cacheSaveTimer.Stop()
		p.idx.cacheSaveTimer = nil
	}
	conn := p.connector
	cli := p.client
	p.connector = nil
	p.client = nil
	p.online = false
	p.connecting = false
	p.mu.Unlock()

	if conn != nil {
		conn.Stop()
	}
	if cli != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		cli.Close(closeCtx)
		closeCancel()
	}
	p.proxyTransport.Close()
}

// NotifyNetworkChanged wakes eligible peer connectors when the host OS network path changes.
func (h *peerHub) NotifyNetworkChanged() {
	if h == nil {
		return
	}
	h.mu.RLock()
	peers := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.mu.RUnlock()
	for _, p := range peers {
		p.mu.RLock()
		conn := p.connector
		p.mu.RUnlock()
		if conn != nil {
			conn.NotifyNetworkChanged()
		}
	}
}

// SetLocalSleeping pauses or unpauses all peer connectors when the local host
// enters or exits system sleep.
func (h *peerHub) SetLocalSleeping(sleeping bool) {
	if h == nil {
		return
	}
	h.mu.RLock()
	peers := make([]*peerEntry, 0, len(h.peers))
	for _, p := range h.peers {
		peers = append(peers, p)
	}
	h.mu.RUnlock()
	for _, p := range peers {
		p.mu.RLock()
		conn := p.connector
		p.mu.RUnlock()
		if conn != nil {
			conn.SetPaused(sleeping)
		}
	}
}

func dialInputFromHostRecord(rec kongproto.HostRecord) meshconn.HostDialInput {
	card := kongproto.NodeCardFromHostRecord(rec)
	return meshconn.HostDialInput{
		Card:         card,
		RawEndpoints: slices.Clone(rec.Endpoints),
		SSHEndpoint:  sshEndpointFromRecord(rec),
		RelaySecret:  strings.TrimSpace(rec.RelayURL),
		AllowSSH:     true,
		RoutePolicy:  rec.RoutePolicy,
		P2PPolicy:    rec.P2PPolicy,
	}
}

// Reconcile aligns active peer connections with the server's HostStore.
// When zero remote hosts are configured, zero goroutines are spawned.
func (h *peerHub) Reconcile() {
	if h == nil || h.server == nil || h.server.transports.hosts == nil {
		return
	}
	out, err := h.server.transports.hosts.list(true)
	if err != nil {
		return
	}

	h.mu.Lock()
	if !h.started || h.ctx == nil {
		h.mu.Unlock()
		return
	}
	parentCtx := h.ctx

	desired := make(map[string]kongproto.HostRecord, len(out.Hosts))
	var staleSelfIDs []string
	for _, rec := range out.Hosts {
		if rec.HostID != "" && strings.EqualFold(strings.TrimSpace(rec.HostID), strings.TrimSpace(h.server.hostID)) {
			staleSelfIDs = append(staleSelfIDs, rec.ID)
			continue
		}
		if rec.Disabled || len(rec.Endpoints) == 0 {
			continue
		}
		desired[rec.ID] = rec
	}
	if len(staleSelfIDs) > 0 {
		go h.pruneSelfHostRecords(staleSelfIDs)
	}

	var toClose []*peerEntry
	var toUpdate []*peerEntry
	for id, p := range h.peers {
		rec, keep := desired[id]
		if !keep {
			delete(h.peers, id)
			toClose = append(toClose, p)
			continue
		}
		p.mu.Lock()
		cardChanged := !nodeCardEqualIgnoringHeartbeat(p.record.Card, rec.Card)
		hbAdvanced := !p.online && cardHeartbeatAtMs(rec.Card) > cardHeartbeatAtMs(p.record.Card)
		credOrCardChanged := !slices.Equal(p.record.Endpoints, rec.Endpoints) ||
			p.record.Token != rec.Token ||
			p.record.RelayURL != rec.RelayURL ||
			p.record.TLSFingerprint != rec.TLSFingerprint ||
			p.record.IrohRelayURL != rec.IrohRelayURL ||
			!slices.Equal(p.record.IrohDirectAddrs, rec.IrohDirectAddrs) ||
			p.record.SSHAgent != rec.SSHAgent ||
			p.record.AuthFailed != rec.AuthFailed ||
			p.record.Label != rec.Label ||
			p.record.RoutePolicy != rec.RoutePolicy ||
			p.record.P2PPolicy != rec.P2PPolicy ||
			cardChanged ||
			hbAdvanced
		if credOrCardChanged {
			p.record = rec
			p.authFailed = rec.AuthFailed
			p.authError = rec.AuthError
			nc := kongproto.NodeCardFromHostRecord(rec)
			p.caps.card = &nc
			toUpdate = append(toUpdate, p)
		} else if cardHeartbeatAtMs(rec.Card) > cardHeartbeatAtMs(p.record.Card) {
			p.record = rec
			nc := kongproto.NodeCardFromHostRecord(rec)
			p.caps.card = &nc
		}
		p.mu.Unlock()
	}

	var toStart []*peerEntry
	now := time.Now()
	for id, rec := range desired {
		if _, exists := h.peers[id]; exists {
			continue
		}
		nc := kongproto.NodeCardFromHostRecord(rec)
		effState, lastSeenMs, reason := nc.EffectivePresence(now)
		p := &peerEntry{
			record:     rec,
			hostID:     rec.HostID,
			label:      rec.Label,
			authFailed: rec.AuthFailed,
			authError:  rec.AuthError,
			caps: peerCapabilityFlags{
				card: &nc,
			},
			presence: peerPresenceState{
				state:      effState,
				reason:     reason,
				lastSeenMs: lastSeenMs,
				dormant:    kongproto.IsDormantPresenceState(effState),
			},
		}
		h.peers[id] = p
		toStart = append(toStart, p)
	}
	h.mu.Unlock()

	for _, p := range toClose {
		p.mu.RLock()
		recID := p.record.ID
		p.mu.RUnlock()
		h.closePeer(p)
		h.deletePeerIndexCache(recID)
	}
	for _, p := range toUpdate {
		p.mu.RLock()
		conn := p.connector
		rec := p.record
		p.mu.RUnlock()
		if conn != nil {
			conn.UpdateInput(dialInputFromHostRecord(rec), !rec.AuthFailed)
		}
	}
	for _, p := range toStart {
		h.loadPeerIndexCache(p)
		h.startPeerConnector(parentCtx, p)
	}
	if len(toClose) > 0 || len(toStart) > 0 || len(toUpdate) > 0 {
		h.scheduleMeshNodesChanged()
	}
}

func (h *peerHub) startPeerConnector(parent context.Context, p *peerEntry) {
	p.mu.RLock()
	rec := p.record
	initiallyAuthFailed := p.authFailed
	initialAuthErr := p.authError
	p.mu.RUnlock()

	source := peerSourceForHostRecord(rec)
	var connector *meshconn.HostConnector[*peerConnectedSession]
	connector = meshconn.NewHostConnector(meshconn.HostConnectorConfig[*peerConnectedSession]{
		InitialInput: dialInputFromHostRecord(rec),
		Source:       source,
		LocalNet: func(ctx context.Context) meshconn.LocalNetSnapshot {
			h.mu.RLock()
			fn := h.localNetFn
			h.mu.RUnlock()
			if fn != nil {
				return fn(ctx)
			}
			snap := meshconn.DetectLocalNetSnapshot()
			if h.server != nil && h.server.tailnetReady() {
				snap.TailscaleReady = true
				snap.HasAnyNetwork = true
			}
			return snap
		},
		DialEndpoint: func(ctx context.Context, channel, endpoint string) (*peerConnectedSession, error) {
			return h.dialPeerSession(ctx, p, channel, endpoint)
		},
		MeasureRTT: func(sess *peerConnectedSession) (int, bool) {
			if sess == nil || sess.cli == nil {
				return 0, false
			}
			if sess.probeRTTMs > 0 {
				return sess.probeRTTMs, true
			}
			return sess.cli.LatestRTTMs(), true
		},
		IsRelayedConn: func(sess *peerConnectedSession) bool {
			if sess == nil || sess.cli == nil {
				return false
			}
			pi, ok := sess.cli.IrohPathInfo()
			return ok && strings.EqualFold(strings.TrimSpace(pi.PathKind), "relay")
		},
		CloseConn: func(sess *peerConnectedSession) {
			if sess != nil && sess.cli != nil {
				sess.cli.Close(context.Background())
			}
		},
		OnConnected: func(out meshconn.HostDialOutcome[*peerConnectedSession], upgraded bool) {
			h.handlePeerConnectedOutcome(parent, p, connector, out, upgraded)
		},
		OnDisconnected: func(dErr error, statuses []meshconn.ChannelStatus) {
			h.handlePeerDisconnectedOutcome(p, dErr, statuses)
		},
		OnStateChanged: func(state meshconn.HostState, statuses []meshconn.ChannelStatus, lastErr string) {
			h.handlePeerStateChanged(p, state, statuses, lastErr)
		},
		OnRefreshAuth: func(ctx context.Context) (meshconn.HostDialInput, bool) {
			return h.refreshPeerAuth(ctx, p)
		},
		OnAuthFailed: func(authErr string) {
			h.handlePeerAuthFailed(p, authErr)
		},
	})

	if initiallyAuthFailed {
		connector.SetInitialAuthFailure(initialAuthErr)
	} else if !strings.EqualFold(source, "icloud") {
		if pState, _, _, pDormant := connector.PresenceSnapshot(); pDormant &&
			pState != kongproto.NodePresenceStopped && pState != kongproto.NodePresenceSleeping {
			connector.ProbeOnceIfOffline()
		}
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.connector = connector
	p.mu.Unlock()

	connector.Start(parent)
}

func (h *peerHub) handlePeerConnectedOutcome(parent context.Context, p *peerEntry, connector *meshconn.HostConnector[*peerConnectedSession], out meshconn.HostDialOutcome[*peerConnectedSession], upgraded bool) {
	sess := out.Conn
	if sess == nil || sess.cli == nil {
		return
	}
	boot := sess.boot

	// Refuse accidental self-loop back to this same kongd host and prune the stale record.
	if boot.ServerStatus.HostID != "" && strings.EqualFold(strings.TrimSpace(boot.ServerStatus.HostID), strings.TrimSpace(h.server.hostID)) {
		sess.cli.Close(context.Background())
		p.mu.Lock()
		p.caps.selfLoop = true
		p.online = false
		p.connecting = false
		recID := p.record.ID
		p.mu.Unlock()
		h.mu.Lock()
		if h.peers[recID] == p {
			delete(h.peers, recID)
		}
		h.mu.Unlock()
		go func() {
			connector.Stop()
			h.pruneSelfHostRecords([]string{recID})
			h.broadcastMeshNodesChanged()
		}()
		return
	}

	route := out.Channel
	if route == "" {
		route = kongproto.TransportForEndpoint(out.Endpoint)
	}
	var tsInfo tailnetPeerLinkInfo
	if route == meshconn.ChannelTailscale && h.server != nil && h.server.transports.tailnet != nil {
		tsInfo = h.server.transports.tailnet.PeerLinkInfo([]string{out.Endpoint})
	}

	var prevCli *kongrpc.Client
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		sess.cli.Close(context.Background())
		return
	}
	prevCli = p.client
	p.client = sess.cli
	p.online = true
	p.connecting = false
	p.connectedAt = time.Now()
	p.activeRoute = route
	p.activeEndpoint = out.Endpoint
	p.irohPathKind = ""
	if sess.cli != nil {
		if pi, ok := sess.cli.IrohPathInfo(); ok {
			p.irohPathKind = strings.TrimSpace(pi.PathKind)
		}
	}
	p.tailscaleRelay = ""
	p.tailscaleDirectAddr = ""
	if p.activeRoute == meshconn.ChannelTailscale && tsInfo.Found {
		p.tailscaleRelay = tsInfo.Relay
		p.tailscaleDirectAddr = tsInfo.DirectAddr
	}
	p.rttMs = out.RTTMs
	p.authFailed = false
	p.authError = ""
	p.lastError = ""
	p.presence = peerPresenceState{
		state:      kongproto.NodePresenceOnline,
		lastSeenMs: time.Now().UnixMilli(),
		dormant:    false,
	}
	p.channelStatuses = slices.Clone(out.Statuses)
	if boot.ServerStatus.HostID != "" {
		p.hostID = boot.ServerStatus.HostID
	}
	if boot.ServerStatus.HostLabel != "" {
		p.label = boot.ServerStatus.HostLabel
	}
	var bootCard *kongproto.NodeCard
	if boot.ServerStatus.NodeCard != nil {
		nc := boot.ServerStatus.NodeCard.Normalized()
		p.caps.card = &nc
		bootCard = &nc
	}
	p.caps.capabilities = boot.ServerStatus.Capabilities
	prevInstanceID := p.idx.lastInstanceID
	needsResync := p.applyBootstrapIndexLocked(boot)
	nextInstanceID := strings.TrimSpace(boot.ServerStatus.InstanceID)
	if len(boot.AccountLimits) > 0 {
		p.accountLimits = kongproto.CloneProviderAccountLimits(boot.AccountLimits)
	} else if prevInstanceID != "" && nextInstanceID != "" && prevInstanceID != nextInstanceID {
		p.accountLimits = nil
	}
	p.terminals = slices.Clone(boot.Terminals)
	p.drafts = boot.Drafts
	if p.drafts == nil && boot.NodeConfig != nil {
		p.drafts = make(map[string]agentproto.ComposerDraft)
	}
	p.nodeConfig = boot.NodeConfig
	p.extensions = slices.Clone(boot.Extensions)
	if boot.NodeConfig != nil {
		res := kongproto.ResolveTranslationBackend(*boot.NodeConfig)
		p.caps.translateReady = res.Enabled
		p.caps.allowBorrow = res.AllowMeshBorrow
	}
	recID := p.record.ID
	peerSyncID := strings.TrimSpace(p.hostID)
	if peerSyncID == "" {
		peerSyncID = recID
	}
	wasAuthFailed := p.record.AuthFailed
	p.record.AuthFailed = false
	p.record.AuthError = ""
	needTSBootstrap := h.server != nil && h.server.transports.hosts != nil &&
		strings.EqualFold(strings.TrimSpace(p.record.Source), "tailscale") &&
		route == meshconn.ChannelTailscale &&
		(strings.TrimSpace(p.record.Token) == "" || wasAuthFailed) &&
		!p.tsBootstrapping
	if needTSBootstrap {
		p.tsBootstrapping = true
	}
	p.mu.Unlock()

	if prevCli != nil && prevCli != sess.cli {
		go prevCli.Close(context.Background())
	}
	if wasAuthFailed && h.server.transports.hosts != nil {
		if listOut, changed, err := h.server.transports.hosts.setAuthFailure(recID, false, ""); err == nil && changed {
			h.server.broadcastHostsChanged(listOut)
		}
	}
	go h.syncMeshProfileWithPeer(parent, peerSyncID, sess.cli)
	if needTSBootstrap {
		go h.bootstrapTailscalePeerChannels(parent, p, sess.cli)
	}
	if bootCard != nil && h.server != nil && h.server.transports.hosts != nil {
		cardCopy := *bootCard
		go func() {
			if changed, listOut := h.server.transports.hosts.applyNodeCard(cardCopy); changed {
				h.server.broadcastHostsChanged(listOut)
			}
		}()
	}
	h.reattachPeerSubscriptions(parent, p, sess.cli, upgraded)
	h.broadcastPeerDraftsSnapshot(recID, boot.Drafts)
	if needsResync {
		h.broadcastPeerAccountLimits(recID, boot.AccountLimits)
		go h.resyncPeerAgentIndex(p, sess.cli)
	} else {
		h.schedulePeerIndexCacheSave(p)
		h.broadcastPeerConnectedSnapshot(recID, boot)
	}
	h.broadcastMeshNodesChanged()
}

func (h *peerHub) bootstrapTailscalePeerChannels(parent context.Context, p *peerEntry, cli *kongrpc.Client) {
	if h == nil || h.server == nil || p == nil || cli == nil {
		return
	}
	defer func() {
		p.mu.Lock()
		p.tsBootstrapping = false
		p.mu.Unlock()
	}()
	if strings.TrimSpace(h.server.hostID) == "" || h.server.transports.hosts == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	var out kongrpc.MeshTailscaleBootstrapOutput
	_, err := cli.Call(ctx, "mesh.tailscale.bootstrap", kongrpc.MeshTailscaleBootstrapInput{
		PeerHostID: h.server.hostID,
		PeerLabel:  h.server.currentHostLabelSafe(),
	}, &out)
	if err != nil || strings.TrimSpace(out.Token) == "" {
		return
	}
	p.mu.RLock()
	targetHostID := strings.TrimSpace(p.hostID)
	if targetHostID == "" {
		targetHostID = strings.TrimSpace(p.record.HostID)
	}
	p.mu.RUnlock()
	if targetHostID == "" {
		targetHostID = strings.TrimSpace(out.Card.HostID)
	}
	if targetHostID == "" {
		return
	}
	if changed, listOut := h.server.transports.hosts.applyTailscaleBootstrap(targetHostID, out.Token, out.Card); changed {
		h.server.broadcastHostsChanged(listOut)
	}
}

func (h *peerHub) handlePeerDisconnectedOutcome(p *peerEntry, dErr error, statuses []meshconn.ChannelStatus) {
	var staleCli *kongrpc.Client
	p.mu.RLock()
	conn := p.connector
	p.mu.RUnlock()
	var pState kongproto.NodePresenceState
	var pReason string
	var pSeenMs int64
	var pDormant bool
	if conn != nil {
		pState, pReason, pSeenMs, pDormant = conn.PresenceSnapshot()
	}

	p.mu.Lock()
	staleCli = p.client
	p.client = nil
	p.online = false
	p.connecting = false
	p.irohPathKind = ""
	p.tailscaleRelay = ""
	p.tailscaleDirectAddr = ""
	p.connectedAt = time.Time{}
	p.disconnectCount++
	if conn != nil {
		p.presence = peerPresenceState{
			state:      pState,
			reason:     pReason,
			lastSeenMs: pSeenMs,
			dormant:    pDormant,
		}
	}
	if pState == kongproto.NodePresenceStopped || pState == kongproto.NodePresenceSleeping {
		p.lastError = ""
		p.lastDisconnectReason = pReason
	} else if dErr != nil {
		p.lastError = dErr.Error()
		p.lastDisconnectReason = dErr.Error()
	}
	if len(statuses) > 0 {
		p.channelStatuses = slices.Clone(statuses)
	}
	p.mu.Unlock()
	if staleCli != nil {
		go staleCli.Close(context.Background())
	}
	p.proxyTransport.Close()
	h.broadcastMeshNodesChanged()
}

func (h *peerHub) handlePeerStateChanged(p *peerEntry, state meshconn.HostState, statuses []meshconn.ChannelStatus, lastErr string) {
	p.mu.RLock()
	conn := p.connector
	p.mu.RUnlock()
	var pState kongproto.NodePresenceState
	var pReason string
	var pSeenMs int64
	var pDormant bool
	if conn != nil {
		pState, pReason, pSeenMs, pDormant = conn.PresenceSnapshot()
	}

	p.mu.Lock()
	p.connecting = state == meshconn.HostStateDialing
	if state != meshconn.HostStateConnected {
		p.online = false
		p.irohPathKind = ""
		p.tailscaleRelay = ""
		p.tailscaleDirectAddr = ""
		p.connectedAt = time.Time{}
	}
	if conn != nil {
		p.presence = peerPresenceState{
			state:      pState,
			reason:     pReason,
			lastSeenMs: pSeenMs,
			dormant:    pDormant,
		}
	}
	if state == meshconn.HostStateOffline && (pState == kongproto.NodePresenceStopped || pState == kongproto.NodePresenceSleeping) {
		p.lastError = ""
	} else if lastErr != "" {
		p.lastError = lastErr
	}
	if len(statuses) > 0 {
		if state == meshconn.HostStateConnected {
			for _, st := range statuses {
				if st.Active && st.RTTMs > 0 {
					p.rttMs = st.RTTMs
					break
				}
			}
		}
		p.channelStatuses = slices.Clone(statuses)
	}
	p.mu.Unlock()
	h.scheduleMeshNodesChanged()
}

const maxMeshProfileSyncHops = 6

func (h *peerHub) syncMeshProfileWithPeer(ctx context.Context, peerID string, cli *kongrpc.Client) {
	if h == nil || h.server == nil || cli == nil {
		return
	}
	syncCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	localProf := h.server.MeshProfileSnapshot()
	var out kongrpc.MeshProfileSyncOutput
	if _, err := cli.Call(syncCtx, "mesh.profile.sync", kongrpc.MeshProfileSyncInput{
		Profile:      localProf,
		Forwarded:    true,
		SenderHostID: h.server.hostID,
		Hops:         1,
	}, &out); err != nil {
		return
	}
	merged, changed, err := h.server.MergeIncomingMeshProfile(out.Profile)
	if err == nil && changed {
		h.BroadcastMeshProfileExcept(merged, peerID, 1)
	}
}

// BroadcastMeshProfile asynchronously pushes a locally updated MeshProfile to
// all online direct peers.
func (h *peerHub) BroadcastMeshProfile(profile kongproto.MeshProfile) {
	h.BroadcastMeshProfileExcept(profile, "", 0)
}

// BroadcastMeshProfileExcept pushes a MeshProfile update to all online direct
// peers except excludeHostID while bounding propagation hops and continuing
// propagation only when a peer reply merges new changes locally.
func (h *peerHub) BroadcastMeshProfileExcept(profile kongproto.MeshProfile, excludeHostID string, hops int) {
	if h == nil || h.server == nil || hops >= maxMeshProfileSyncHops {
		return
	}
	excl := strings.TrimSpace(excludeHostID)
	type syncTarget struct {
		peerID string
		cli    *kongrpc.Client
	}
	h.mu.RLock()
	var targets []syncTarget
	for _, p := range h.peers {
		p.mu.RLock()
		online := p.online && p.client != nil
		recID := p.record.ID
		recHostID := p.record.HostID
		liveHostID := p.hostID
		cli := p.client
		p.mu.RUnlock()
		if !online {
			continue
		}
		if excl != "" && (strings.EqualFold(excl, recID) || strings.EqualFold(excl, recHostID) || strings.EqualFold(excl, liveHostID)) {
			continue
		}
		peerID := strings.TrimSpace(liveHostID)
		if peerID == "" {
			peerID = strings.TrimSpace(recHostID)
		}
		if peerID == "" {
			peerID = recID
		}
		targets = append(targets, syncTarget{peerID: peerID, cli: cli})
	}
	h.mu.RUnlock()

	for _, tgt := range targets {
		go func(target syncTarget) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var out kongrpc.MeshProfileSyncOutput
			if _, err := target.cli.Call(ctx, "mesh.profile.sync", kongrpc.MeshProfileSyncInput{
				Profile:      profile,
				Forwarded:    true,
				SenderHostID: h.server.hostID,
				Hops:         hops + 1,
			}, &out); err == nil {
				merged, changed, mErr := h.server.MergeIncomingMeshProfile(out.Profile)
				if mErr == nil && changed && hops+1 < maxMeshProfileSyncHops {
					h.BroadcastMeshProfileExcept(merged, target.peerID, hops+1)
				}
			}
		}(tgt)
	}
}
