//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

type peerRemoteAttachKey struct {
	nodeID    string
	sessionID string
}

type peerConnectedSession struct {
	cli *kongrpc.Client
	// ended receives why the session cannot go on: the peer refused a
	// reopen, or the hub is done with the peer.
	ended chan error
}

// errPeerSessionOver ends a session the hub did not take over: the record
// points at this server itself, or the peer was closed.
var errPeerSessionOver = errors.New("peer session over")

func (s *peerConnectedSession) end(err error) {
	select {
	case s.ended <- err:
	default:
	}
}

type peerEntry struct {
	record kongproto.HostRecord
	mu     sync.RWMutex
	// link carries the session: the device link, or an SSH link the entry
	// owns for a server reached only by SSH.
	link    meshconn.Link
	linkKey string
	sshLink bool
	// wake nudges the session loop: a record change, a retry, a sign of life.
	wake                 chan struct{}
	stopSession          context.CancelFunc
	client               *kongrpc.Client
	online               bool
	connecting           bool
	connectedAt          time.Time
	disconnectCount      int
	lastDisconnectReason string
	refused              bool // the peer refused this device: not one of its devices
	lastError            string
	hostID               string
	label                string
	caps                 peerCapabilityFlags
	idx                  peerIndexSyncState
	presence             peerPresenceState
	notice               peerPresenceState // last sleep or stop notice the peer sent
	terminals            []kongproto.SessionInfo
	drafts               map[string]agentproto.ComposerDraft
	nodeConfig           *kongproto.NodeConfig
	accountLimits        []kongproto.ProviderAccountLimits
	proxyTransport       kongrpc.ClientTransportCache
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

// recordID names the peer. It stays the same for as long as the entry lives,
// while the record around it changes.
func (p *peerEntry) recordID() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.record.ID
}

// wakeSession nudges the session loop without blocking.
func (p *peerEntry) wakeSession() {
	p.mu.RLock()
	ch := p.wake
	p.mu.RUnlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// linkSnapshot reports the state and path of the peer's link, for the mesh
// node summary.
func (p *peerEntry) linkSnapshotLocked() (state, path string, rttMs int, lossPermille int64) {
	if p.link == nil {
		return meshconn.LinkDown.String(), "", 0, 0
	}
	state = p.link.State().String()
	if p.sshLink {
		return state, "ssh", 0, 0
	}
	if info, ok := meshconn.LinkPath(p.link); ok {
		path = info.PathKind
		rttMs = int(info.RTTMs)
		for _, pi := range info.Paths {
			if pi.Selected {
				lossPermille = pi.LossPermille
			}
		}
	}
	return state, path, rttMs, lossPermille
}

// offlinePresenceLocked is what the peer last said about itself while there
// is no session: its card, or a newer sleep or stop notice it sent before
// going.
func (p *peerEntry) offlinePresenceLocked() peerPresenceState {
	card := peerPresenceState{state: kongproto.NodePresenceOffline}
	if p.caps.card != nil {
		state, seenMs, reason := p.caps.card.EffectivePresence(time.Now())
		card = peerPresenceState{state: state, reason: reason, lastSeenMs: seenMs, dormant: kongproto.IsDormantPresenceState(state)}
	}
	if p.notice.state != "" && p.notice.lastSeenMs >= card.lastSeenMs {
		return p.notice
	}
	return card
}

// setOfflinePresenceLocked applies offlinePresenceLocked. A peer that said
// it stopped or went to sleep left on purpose, so there is no error to show.
func (p *peerEntry) setOfflinePresenceLocked() {
	p.presence = p.offlinePresenceLocked()
	if p.presence.state == kongproto.NodePresenceStopped || p.presence.state == kongproto.NodePresenceSleeping {
		p.lastError = ""
	}
}

// peerHub keeps one control session to every other computer in the registry,
// each on that computer's link; aggregates the mesh-wide project and session
// index across online and offline-cached peers; replicates MeshProfile
// updates; and routes single-hop cross-node RPCs and streams.
type peerHub struct {
	server *Server

	mu               sync.RWMutex
	started          bool
	ctx              context.Context
	cancel           context.CancelFunc
	peers            map[string]*peerEntry // recordID -> peerEntry
	remoteSubs       map[peerRemoteAttachKey]map[*clientState]struct{}
	clientRemoteSub  map[*clientState]map[peerRemoteAttachKey]struct{}
	remoteSubLastSeq map[peerRemoteAttachKey]uint64
	broadcast        meshBroadcastState
	deviceSends      deviceListSends
}

func newPeerHub(s *Server) *peerHub {
	return &peerHub{
		server:           s,
		peers:            make(map[string]*peerEntry),
		remoteSubs:       make(map[peerRemoteAttachKey]map[*clientState]struct{}),
		clientRemoteSub:  make(map[*clientState]map[peerRemoteAttachKey]struct{}),
		remoteSubLastSeq: make(map[peerRemoteAttachKey]uint64),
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
	h.remoteSubs = make(map[peerRemoteAttachKey]map[*clientState]struct{})
	h.clientRemoteSub = make(map[*clientState]map[peerRemoteAttachKey]struct{})
	h.remoteSubLastSeq = make(map[peerRemoteAttachKey]uint64)
	h.mu.Unlock()
	h.broadcast.stop()

	if cancel != nil {
		cancel()
	}
	for _, p := range peers {
		h.closePeer(p)
		h.savePeerIndexCache(p)
	}
	h.server.transports.links.SetDevices(nil)
}

func (h *peerHub) closePeer(p *peerEntry) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	if p.idx.saveTimer != nil {
		p.idx.saveTimer.Stop()
		p.idx.saveTimer = nil
	}
	stop := p.stopSession
	cli := p.client
	link, ownsLink := p.link, p.sshLink
	p.stopSession = nil
	p.client = nil
	p.online = false
	p.connecting = false
	p.mu.Unlock()

	if stop != nil {
		stop()
	}
	if cli != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		cli.Close(closeCtx)
		closeCancel()
	}
	if ownsLink && link != nil {
		_ = link.Close()
	}
	p.proxyTransport.Close()
}

// Reconcile aligns the registry and the peer sessions with the server's
// HostStore: every enabled record is kept linked and in session. With no
// remote hosts, nothing runs.
func (h *peerHub) Reconcile() {
	if h == nil || h.server == nil || h.server.transports.hosts == nil {
		return
	}
	out, err := h.server.transports.hosts.list()
	if err != nil {
		return
	}
	h.server.mu.Lock()
	selfKey := strings.ToLower(strings.TrimSpace(h.server.network.IrohEndpointID))
	h.server.mu.Unlock()

	h.mu.Lock()
	if !h.started || h.ctx == nil {
		h.mu.Unlock()
		return
	}
	parentCtx := h.ctx

	desired := make(map[string]kongproto.HostRecord, len(out.Hosts))
	var staleSelfIDs []string
	for _, rec := range out.Hosts {
		// A record naming this server's host ID or device key is this server.
		if (rec.HostID != "" && strings.EqualFold(strings.TrimSpace(rec.HostID), strings.TrimSpace(h.server.hostID))) ||
			(selfKey != "" && recordDeviceKey(rec) == selfKey) {
			staleSelfIDs = append(staleSelfIDs, rec.ID)
			continue
		}
		if rec.Disabled || (recordDeviceKey(rec) == "" && recordSSHEndpoint(rec) == "") {
			continue
		}
		// Sessions run only to the user's devices; a record of another
		// device only shows it under Nearby. A computer reached by SSH is
		// let in by the SSH login.
		if key := recordDeviceKey(rec); key != "" && recordSSHEndpoint(rec) == "" && !h.server.devicesList().listed(key) {
			continue
		}
		desired[rec.ID] = rec
	}
	if len(staleSelfIDs) > 0 {
		go h.pruneSelfHostRecords(staleSelfIDs)
	}

	var toClose, toWake []*peerEntry
	for id, p := range h.peers {
		rec, keep := desired[id]
		p.mu.Lock()
		if keep && (recordDeviceKey(rec) != p.linkKey || (p.sshLink && p.record.SSHAgent != rec.SSHAgent)) {
			// The record now reaches another device, or another SSH login;
			// start over.
			keep = false
		}
		if !keep {
			p.mu.Unlock()
			delete(h.peers, id)
			toClose = append(toClose, p)
			continue
		}
		cardChanged := !nodeCardEqualIgnoringHeartbeat(p.record.Card, rec.Card)
		if cardChanged || p.record.Label != rec.Label || p.record.SSHAgent != rec.SSHAgent ||
			!slices.Equal(p.record.Endpoints, rec.Endpoints) ||
			!slices.Equal(p.record.IrohRelayURLs, rec.IrohRelayURLs) ||
			!slices.Equal(p.record.IrohDirectAddrs, rec.IrohDirectAddrs) ||
			cardHeartbeatAtMs(rec.Card) > cardHeartbeatAtMs(p.record.Card) {
			p.record = rec
			nc := kongproto.NodeCardFromHostRecord(rec)
			p.caps.card = &nc
			if !p.online {
				p.setOfflinePresenceLocked()
			}
		}
		// The list changed or a record did: a peer that refused this
		// device may let it in now.
		refused := p.refused
		p.mu.Unlock()
		if refused {
			toWake = append(toWake, p)
		}
	}

	var toStart []*peerEntry
	for id, rec := range desired {
		if _, exists := h.peers[id]; exists {
			continue
		}
		nc := kongproto.NodeCardFromHostRecord(rec)
		p := &peerEntry{
			record:  rec,
			hostID:  rec.HostID,
			label:   rec.Label,
			linkKey: recordDeviceKey(rec),
			wake:    make(chan struct{}, 1),
			caps:    peerCapabilityFlags{card: &nc},
		}
		p.presence = p.offlinePresenceLocked()
		h.peers[id] = p
		toStart = append(toStart, p)
	}
	devices := make([]meshconn.Device, 0, len(h.peers))
	for _, p := range h.peers {
		p.mu.RLock()
		if d, ok := recordLinkDevice(p.record); ok {
			devices = append(devices, d)
		}
		p.mu.RUnlock()
	}
	h.mu.Unlock()

	// The registry goes first, so new sessions find their links.
	h.server.transports.links.SetDevices(devices)
	for _, p := range toClose {
		h.closePeer(p)
		h.deletePeerIndexCache(p.recordID())
	}
	for _, p := range toWake {
		p.wakeSession()
	}
	for _, p := range toStart {
		h.loadPeerIndexCache(p)
		h.startPeerSession(parentCtx, p)
	}
	if len(toClose) > 0 || len(toStart) > 0 || len(toWake) > 0 {
		h.scheduleMeshNodesChanged()
	}
}

func (h *peerHub) startPeerSession(parent context.Context, p *peerEntry) {
	ctx, cancel := context.WithCancel(parent)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		cancel()
		return
	}
	if p.linkKey != "" {
		p.link = h.server.transports.links.Link(p.linkKey)
	} else {
		p.link = h.server.sshPeerLink(p.record)
		p.sshLink = p.link != nil
	}
	p.stopSession = cancel
	p.mu.Unlock()
	go h.runPeerSession(ctx, p)
}

// runPeerSession keeps the control session to one peer: it connects
// whenever the link is up, and otherwise waits for the link, a record
// change or a retry. A peer that refuses this device is tried again on the
// usual schedule and whenever the list of the user's devices changes.
func (h *peerHub) runPeerSession(ctx context.Context, p *peerEntry) {
	attempt := 0
	for ctx.Err() == nil {
		p.mu.Lock()
		if p.linkKey != "" {
			// The link owner may have restarted; always use its current link.
			p.link = h.server.transports.links.Link(p.linkKey)
		}
		link, wake := p.link, p.wake
		p.mu.Unlock()

		if link == nil {
			h.setPeerIdle(p, nil)
			select {
			case <-ctx.Done():
				return
			case <-wake:
				attempt = 0
			}
			continue
		}
		if !p.usesSSHLink() {
			if st := link.State(); st != meshconn.LinkUp {
				h.setPeerIdle(p, link)
				select {
				case <-ctx.Done():
					return
				case <-wake:
				case <-meshconn.LinkStateChanged(link):
				}
				continue
			}
		}

		h.setPeerConnecting(p)
		sess, err := h.dialPeerSession(ctx, p, link)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			h.setPeerDialFailed(p, err)
			t := time.NewTimer(meshconn.SessionRetryDelay(attempt))
			attempt++
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-wake:
				t.Stop()
				attempt = 0
			case <-t.C:
			}
			continue
		}
		attempt = 0
		endErr := h.waitPeerSessionEnd(ctx, p, sess, link)
		if errors.Is(endErr, errPeerSessionOver) {
			return
		}
		h.handlePeerDisconnected(p, sess.cli, endErr)
	}
}

func (p *peerEntry) usesSSHLink() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.sshLink
}

// errLinkReplaced ends a session whose link the link owner replaced.
var errLinkReplaced = errors.New("link replaced")

// waitPeerSessionEnd waits until the session cannot go on, the hub stops,
// or the link owner replaced its link. A dropped events stream does not end
// the session; it reopens by itself.
func (h *peerHub) waitPeerSessionEnd(ctx context.Context, p *peerEntry, sess *peerConnectedSession, link meshconn.Link) error {
	for {
		var linkChanged <-chan struct{}
		if !p.usesSSHLink() {
			linkChanged = meshconn.LinkStateChanged(link)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-sess.ended:
			sess.cli.Close(context.Background())
			return err
		case <-linkChanged:
			p.mu.RLock()
			key := p.linkKey
			p.mu.RUnlock()
			if key != "" && h.server.transports.links.Link(key) != link {
				sess.cli.Close(context.Background())
				return errLinkReplaced
			}
			h.followPeerLink(p, sess.cli)
		}
	}
}

// setPeerIdle records that the peer has no session because its link is not
// up (or there is no usable link).
func (h *peerHub) setPeerIdle(p *peerEntry, link meshconn.Link) {
	p.mu.Lock()
	connecting := link != nil && link.State() == meshconn.LinkConnecting
	changed := p.online || p.connecting != connecting
	p.online = false
	p.connecting = connecting
	p.setOfflinePresenceLocked()
	p.mu.Unlock()
	if changed {
		h.scheduleMeshNodesChanged()
	}
}

// linkReturningLocked reports whether a session whose events stream dropped
// is on its way back: its link is being dialed, is up while the stream
// reopens, or the device announced a restart. Liveness belongs to the link,
// so a down link means offline until it is dialed again, not connecting. An
// SSH link opens on demand when the stream reopens, so it counts as on its
// way back.
func (p *peerEntry) linkReturningLocked() bool {
	if p.sshLink || p.link == nil {
		return true
	}
	switch p.link.State() {
	case meshconn.LinkConnecting, meshconn.LinkUp, meshconn.LinkRestarting:
		return true
	}
	return false
}

// followPeerLink keeps a session whose events stream is down shown as
// connecting only while its link is on its way back.
func (h *peerHub) followPeerLink(p *peerEntry, cli *kongrpc.Client) {
	p.mu.Lock()
	if p.client != cli || p.online {
		p.mu.Unlock()
		return
	}
	connecting := p.linkReturningLocked()
	changed := p.connecting != connecting
	p.connecting = connecting
	p.mu.Unlock()
	if changed {
		h.scheduleMeshNodesChanged()
	}
}

func (h *peerHub) setPeerConnecting(p *peerEntry) {
	p.mu.Lock()
	changed := !p.connecting
	p.connecting = true
	p.mu.Unlock()
	if changed {
		h.scheduleMeshNodesChanged()
	}
}

// setPeerDialFailed records a failed dial; a refusal means the peer does
// not count this device among the user's devices.
func (h *peerHub) setPeerDialFailed(p *peerEntry, err error) {
	p.mu.Lock()
	p.connecting = false
	p.online = false
	p.refused = kongrpc.IsAuthRejection(err)
	p.lastError = err.Error()
	p.setOfflinePresenceLocked()
	p.mu.Unlock()
	h.scheduleMeshNodesChanged()
	if h.server != nil {
		h.server.learnRemoval(err)
	}
}

// handlePeerConnected takes over a session with the peer's state: a new one,
// or one whose events stream came back without the events it missed. It
// returns false, with the session closed, when the peer is closed or its
// record points at this server itself; such a record is removed. The peer's
// events wait until it returns.
func (h *peerHub) handlePeerConnected(parent context.Context, p *peerEntry, cli *kongrpc.Client, boot kongrpc.BootstrapOutput) bool {
	if boot.ServerStatus.HostID != "" && strings.EqualFold(strings.TrimSpace(boot.ServerStatus.HostID), strings.TrimSpace(h.server.hostID)) {
		cli.Close(context.Background())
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
			h.closePeer(p)
			h.pruneSelfHostRecords([]string{recID})
			h.broadcastMeshNodesChanged()
		}()
		return false
	}

	var prevCli *kongrpc.Client
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		cli.Close(context.Background())
		return false
	}
	prevCli = p.client
	p.client = cli
	p.online = true
	p.connecting = false
	p.connectedAt = time.Now()
	p.refused = false
	p.lastError = ""
	p.notice = peerPresenceState{}
	p.presence = peerPresenceState{
		state:      kongproto.NodePresenceOnline,
		lastSeenMs: time.Now().UnixMilli(),
	}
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
	nextInstanceID := strings.TrimSpace(boot.ServerStatus.InstanceID)
	sameInstance := prevInstanceID != "" && prevInstanceID == nextInstanceID
	if nextInstanceID != "" {
		p.idx.lastInstanceID = nextInstanceID
	}
	if len(boot.AccountLimits) > 0 {
		p.accountLimits = kongproto.CloneProviderAccountLimits(boot.AccountLimits)
	} else if prevInstanceID != "" && nextInstanceID != "" && !sameInstance {
		p.accountLimits = nil
	}
	p.terminals = slices.Clone(boot.Terminals)
	p.drafts = boot.Drafts
	if p.drafts == nil && boot.NodeConfig != nil {
		p.drafts = make(map[string]agentproto.ComposerDraft)
	}
	p.nodeConfig = boot.NodeConfig
	if boot.NodeConfig != nil {
		res := kongproto.ResolveTranslationBackend(*boot.NodeConfig)
		p.caps.translateReady = res.Enabled
		p.caps.allowBorrow = res.AllowMeshBorrow
	}
	recID := p.record.ID
	// A computer reached over SSH joins the user's devices when it first
	// connects (devices.md 2.3).
	sshCard := bootCard != nil && recordSSHEndpoint(p.record) != ""
	peerSyncID := strings.TrimSpace(p.hostID)
	if peerSyncID == "" {
		peerSyncID = recID
	}
	p.mu.Unlock()
	for _, reply := range bootstrapIndexReplies(boot) {
		h.takePeerIndex(p, nextInstanceID, reply)
	}

	if prevCli != nil && prevCli != cli {
		go prevCli.Close(context.Background())
	}
	if h.server.agent != nil {
		h.server.agent.PeerConnected(peerSyncID)
	}
	if sched := h.server.sched; sched != nil && sched.Workflow != nil {
		go sched.Workflow.ComputerBack(parent) // runs may wait for it
	}
	go h.syncMeshProfileWithPeer(parent, peerSyncID, cli)
	go func() {
		if sshCard {
			h.server.joinOverSSH(parent, cli, *bootCard, boot.ServerStatus.HostLabel)
		}
		h.syncDevicesWith(parent, cli)
	}()
	if bootCard != nil && h.server.transports.hosts != nil {
		cardCopy := *bootCard
		go func() {
			if changed, listOut := h.server.transports.hosts.applyNodeCard(cardCopy); changed {
				h.server.broadcastHostsChanged(listOut)
			}
		}()
	}
	h.broadcastPeerDraftsSnapshot(recID, boot.Drafts)
	if len(boot.Terminals) > 0 {
		h.sendNodeEvent(recID, "terminal_index_changed", map[string]any{"terminals": boot.Terminals})
	}
	h.broadcastPeerAccountLimits(recID, boot.AccountLimits)
	go func() {
		// Within one server instance, re-attach resumes after the last event
		// seen, so nothing emitted while the session was down is lost.
		h.reattachPeerSubscriptions(parent, p, cli, sameInstance)
		h.broadcastMeshNodesChanged()
	}()
	return true
}

func (h *peerHub) handlePeerDisconnected(p *peerEntry, cli *kongrpc.Client, endErr error) {
	p.mu.Lock()
	if p.client == cli {
		p.client = nil
	}
	p.online = false
	p.connecting = false
	p.connectedAt = time.Time{}
	p.disconnectCount++
	if endErr != nil {
		p.refused = kongrpc.IsAuthRejection(endErr)
		p.lastError = endErr.Error()
		p.lastDisconnectReason = endErr.Error()
	}
	p.setOfflinePresenceLocked()
	if p.presence.state == kongproto.NodePresenceStopped || p.presence.state == kongproto.NodePresenceSleeping {
		p.lastDisconnectReason = p.presence.reason
	}
	p.mu.Unlock()
	if cli != nil {
		go cli.Close(context.Background())
	}
	p.proxyTransport.Close()
	h.broadcastMeshNodesChanged()
}

const maxMeshProfileSyncHops = 6

func (h *peerHub) syncMeshProfileWithPeer(ctx context.Context, peerID string, cli *kongrpc.Client) {
	if h == nil || h.server == nil || cli == nil {
		return
	}
	localProf := h.server.MeshProfileSnapshot()
	var out kongrpc.MeshProfileSyncOutput
	if err := cli.Call(ctx, "mesh.profile.sync", kongrpc.MeshProfileSyncInput{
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

type meshProfileSyncTarget struct {
	peerID string
	cli    *kongrpc.Client
}

func (h *peerHub) meshProfileSyncTargets(excludeHostID string) []meshProfileSyncTarget {
	if h == nil || h.server == nil {
		return nil
	}
	excl := strings.TrimSpace(excludeHostID)
	h.mu.RLock()
	defer h.mu.RUnlock()
	var targets []meshProfileSyncTarget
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
		targets = append(targets, meshProfileSyncTarget{peerID: peerID, cli: cli})
	}
	return targets
}

// BroadcastMeshProfileExcept pushes a MeshProfile update to all online direct
// peers except excludeHostID while bounding propagation hops and continuing
// propagation only when a peer reply merges new changes locally.
func (h *peerHub) BroadcastMeshProfileExcept(profile kongproto.MeshProfile, excludeHostID string, hops int) {
	h.broadcastMeshProfile(profile, excludeHostID, hops, 0)
}

// BroadcastMeshProfileBeforeNetworkChange sends the profile to online peers
// and waits up to wait for them to receive it, so a following local transport
// reset cannot drop the update before it leaves this device.
func (h *peerHub) BroadcastMeshProfileBeforeNetworkChange(profile kongproto.MeshProfile, wait time.Duration) {
	h.broadcastMeshProfile(profile, "", 0, wait)
}
func (h *peerHub) broadcastMeshProfile(profile kongproto.MeshProfile, excludeHostID string, hops int, wait time.Duration) {
	if h == nil || h.server == nil || hops >= maxMeshProfileSyncHops {
		return
	}
	if wait > 0 {
		h.broadcastMeshProfileBeforeNetworkChange(profile, wait)
		return
	}
	targets := h.meshProfileSyncTargets(excludeHostID)
	for _, tgt := range targets {
		go h.sendMeshProfile(context.Background(), tgt, profile, hops, 5*time.Second, 2)
	}
}

// broadcastMeshProfileBeforeNetworkChange keeps trying until the profile has
// reached every online peer or the wait expires. The peer session can be
// replaced while the local transport is being reconfigured, so a target's
// client may already be gone; each round re-reads the current sessions.
// The wait bounds the whole call: sends still running at the deadline are
// cancelled explicitly, because the RPC client ignores caller deadlines and
// only a cancel interrupts an in-flight request.
func (h *peerHub) broadcastMeshProfileBeforeNetworkChange(profile kongproto.MeshProfile, wait time.Duration) {
	deadline := time.Now().Add(wait)
	for {
		targets := h.meshProfileSyncTargets("")
		if len(targets) > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return
			}
			ctx, cancel := context.WithCancel(context.Background())
			errCh := make(chan error, len(targets))
			for _, tgt := range targets {
				go func(target meshProfileSyncTarget) {
					errCh <- h.sendMeshProfile(ctx, target, profile, 0, remaining, 0)
				}(tgt)
			}
			failed := false
			pending := len(targets)
			timer := time.NewTimer(remaining)
		collect:
			for pending > 0 {
				select {
				case err := <-errCh:
					pending--
					if err != nil {
						failed = true
					}
				case <-timer.C:
					break collect
				}
			}
			timer.Stop()
			cancel()
			if !failed && pending == 0 {
				return
			}
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (h *peerHub) sendMeshProfile(ctx context.Context, target meshProfileSyncTarget, profile kongproto.MeshProfile, hops int, timeout time.Duration, retries int) error {
	for attempt := 0; ; attempt++ {
		callCtx, cancel := context.WithCancel(ctx)
		var timer *time.Timer
		if timeout > 0 {
			timer = time.AfterFunc(timeout, cancel)
		}
		var out kongrpc.MeshProfileSyncOutput
		err := target.cli.Call(callCtx, "mesh.profile.sync", kongrpc.MeshProfileSyncInput{
			Profile:      profile,
			Forwarded:    true,
			SenderHostID: h.server.hostID,
			Hops:         hops + 1,
		}, &out)
		if timer != nil {
			timer.Stop()
		}
		cancel()
		if err == nil {
			merged, changed, mErr := h.server.MergeIncomingMeshProfile(out.Profile)
			if mErr == nil && changed && hops+1 < maxMeshProfileSyncHops {
				h.BroadcastMeshProfileExcept(merged, target.peerID, hops+1)
			}
			return nil
		}
		// A profile update is pushed only once, so retry a transient link
		// failure instead of silently dropping the update.
		if attempt >= retries || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt+1) * 150 * time.Millisecond):
		}
	}
}
