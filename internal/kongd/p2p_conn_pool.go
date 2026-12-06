//go:build !ios && !android

package kongd

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/p2p"
)

const (
	// irohGlareWindow bounds the simultaneous-dial window in which two peers
	// dialing each other concurrently break ties deterministically by EndpointID.
	// Beyond this window, a freshly authenticated connection from the opposite
	// direction replaces a likely half-open older connection immediately.
	irohGlareWindow = 15 * time.Second

	// irohPoolIdleGrace keeps a promoted bidirectional QUIC connection warm
	// briefly after all outbound clients and inbound streams close so rapid
	// reconnects reuse it with zero handshake overhead, then releases it cleanly.
	irohPoolIdleGrace = 5 * time.Second
)

type inflightPeerDial struct {
	done chan struct{}
	err  error
}

type pooledIrohConn struct {
	pool      *irohConnPool
	raw       irohp2p.Conn
	hub       *meshconn.IrohDatagramHub
	localID   string
	remoteID  string
	initiator bool
	createdAt time.Time

	// Fields below are protected by pool.mu.
	promoted       bool
	outboundRefs   int
	inboundStreams int
	idleTimer      *time.Timer
	dead           bool
	superseded     bool
}

// irohConnPool owns all live Iroh QUIC connections attached to a single
// p2pListenerService endpoint and coalesces mutual mesh peers onto one
// full-duplex QUIC connection per remote EndpointID.
type irohConnPool struct {
	localID     string
	glareWindow time.Duration
	idleGrace   time.Duration

	mu      sync.Mutex
	closed  bool
	byPeer  map[string]*pooledIrohConn
	all     map[*pooledIrohConn]struct{}
	dialing map[string]*inflightPeerDial
}

func newIrohConnPool(localID string) *irohConnPool {
	return &irohConnPool{
		localID:     strings.ToLower(strings.TrimSpace(localID)),
		glareWindow: irohGlareWindow,
		idleGrace:   irohPoolIdleGrace,
		byPeer:      make(map[string]*pooledIrohConn),
		all:         make(map[*pooledIrohConn]struct{}),
		dialing:     make(map[string]*inflightPeerDial),
	}
}

func (p *irohConnPool) TrackInbound(raw irohp2p.Conn, remoteID string) *pooledIrohConn {
	if p == nil || raw == nil {
		return nil
	}
	normRemote := strings.ToLower(strings.TrimSpace(remoteID))
	entry := &pooledIrohConn{
		pool:      p,
		raw:       raw,
		hub:       meshconn.NewIrohDatagramHub(raw),
		localID:   p.localID,
		remoteID:  normRemote,
		initiator: false,
		createdAt: time.Now(),
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		entry.hub.Close()
		_ = raw.Close()
		return nil
	}
	p.all[entry] = struct{}{}
	p.mu.Unlock()
	return entry
}

func (p *irohConnPool) serveEntry(ctx context.Context, entry *pooledIrohConn, streamLn *streamListener, onDone func()) {
	defer func() {
		p.markDeadAndClose(entry)
		if onDone != nil {
			onDone()
		}
	}()
	for {
		st, err := entry.raw.AcceptStream(ctx)
		if err != nil {
			return
		}
		p.incInboundStream(entry)
		sc := &meshconn.IrohStreamConn{
			Conn:   irohp2p.NewStreamConn(st, entry.localID, entry.remoteID),
			Hub:    entry.hub,
			Pooled: entry,
			OnClose: func() {
				p.decInboundStream(entry)
			},
		}
		if !streamLn.Push(sc) {
			_ = sc.Close()
			return
		}
	}
}

func (p *irohConnPool) incInboundStream(entry *pooledIrohConn) {
	p.mu.Lock()
	entry.inboundStreams++
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
		entry.idleTimer = nil
	}
	p.mu.Unlock()
}

func (p *irohConnPool) decInboundStream(entry *pooledIrohConn) {
	p.mu.Lock()
	if entry.inboundStreams > 0 {
		entry.inboundStreams--
	}
	p.maybeScheduleIdleCloseLocked(entry)
	p.mu.Unlock()
}

func (p *irohConnPool) incOutboundRefLocked(entry *pooledIrohConn) {
	entry.outboundRefs++
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
		entry.idleTimer = nil
	}
}

func (p *irohConnPool) releaseOutboundRef(entry *pooledIrohConn) {
	p.mu.Lock()
	if entry.outboundRefs > 0 {
		entry.outboundRefs--
	}
	p.maybeScheduleIdleCloseLocked(entry)
	p.mu.Unlock()
}

func (p *irohConnPool) maybeScheduleIdleCloseLocked(entry *pooledIrohConn) {
	if p.closed || entry.dead || !entry.promoted || entry.outboundRefs > 0 || entry.inboundStreams > 0 {
		return
	}
	if entry.idleTimer != nil {
		return
	}
	grace := p.idleGrace
	if grace <= 0 {
		grace = irohPoolIdleGrace
	}
	entry.idleTimer = time.AfterFunc(grace, func() {
		p.closeIfStillIdle(entry)
	})
}

func (p *irohConnPool) closeIfStillIdle(entry *pooledIrohConn) {
	p.mu.Lock()
	if entry.dead || entry.outboundRefs > 0 || entry.inboundStreams > 0 {
		entry.idleTimer = nil
		p.mu.Unlock()
		return
	}
	entry.idleTimer = nil
	p.detachEntryLocked(entry)
	p.mu.Unlock()
	closePooledRaw(entry)
}

func (p *irohConnPool) markDeadAndClose(entry *pooledIrohConn) {
	if entry == nil {
		return
	}
	p.mu.Lock()
	alreadyDead := entry.dead
	p.detachEntryLocked(entry)
	p.mu.Unlock()
	if !alreadyDead {
		closePooledRaw(entry)
	}
}

func (p *irohConnPool) detachEntryLocked(entry *pooledIrohConn) {
	entry.dead = true
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
		entry.idleTimer = nil
	}
	delete(p.all, entry)
	if entry.remoteID != "" && p.byPeer[entry.remoteID] == entry {
		delete(p.byPeer, entry.remoteID)
	}
}

func closePooledRaw(entry *pooledIrohConn) {
	if entry == nil {
		return
	}
	if entry.hub != nil {
		entry.hub.Close()
	}
	if entry.raw != nil {
		_ = entry.raw.Close()
	}
}

// preferOutboundOverInbound returns true when this node's outbound connection
// should win simultaneous mutual-dial glare against an inbound connection from
// remoteID. Both peers evaluate the same EndpointID ordering and agree without
// an extra round-trip.
func (p *irohConnPool) preferOutboundOverInbound(remoteID string) bool {
	return p.localID < remoteID
}

// PromoteInbound registers an authenticated inbound mesh_peer connection in
// byPeer so outbound dials to the same remote EndpointID reuse it directly.
// Returns promoted=true when entry is now the active pooled connection for its
// remote peer.
func (p *irohConnPool) PromoteInbound(entry *pooledIrohConn) (promoted bool) {
	if p == nil || entry == nil || !kongproto.IsIrohEndpointID(entry.remoteID) {
		return false
	}
	if p.localID != "" && entry.remoteID == p.localID {
		return false
	}

	var toClose *pooledIrohConn
	p.mu.Lock()
	if p.closed || entry.dead {
		p.mu.Unlock()
		return false
	}
	existing := p.byPeer[entry.remoteID]
	switch {
	case existing == entry:
		entry.promoted = true
		promoted = true
	case existing == nil || existing.dead:
		p.byPeer[entry.remoteID] = entry
		entry.promoted = true
		promoted = true
	case existing.initiator == entry.initiator:
		// Same direction (both inbound): the newer authenticated connection
		// supersedes an older half-open connection from the same peer.
		p.byPeer[entry.remoteID] = entry
		entry.promoted = true
		existing.superseded = true
		p.detachEntryLocked(existing)
		toClose = existing
		promoted = true
	default:
		// Opposite directions (existing is outbound, entry is inbound).
		glareWin := p.glareWindow
		if glareWin <= 0 {
			glareWin = irohGlareWindow
		}
		staleExisting := time.Since(existing.createdAt) > glareWin
		if staleExisting || !p.preferOutboundOverInbound(entry.remoteID) {
			p.byPeer[entry.remoteID] = entry
			entry.promoted = true
			existing.superseded = true
			p.detachEntryLocked(existing)
			toClose = existing
			promoted = true
		} else {
			// Existing outbound wins simultaneous glare; close losing inbound.
			entry.superseded = true
			p.detachEntryLocked(entry)
			toClose = entry
			promoted = false
		}
	}
	p.mu.Unlock()

	if toClose != nil {
		closePooledRaw(toClose)
	}
	return promoted
}

// DialOrReuse returns a shared handle to an existing live bidirectional Iroh
// connection for opts.EndpointID, or dials one on ep and starts accepting
// reverse streams on it so both peers share one QUIC connection.
func (p *irohConnPool) DialOrReuse(
	ctx context.Context,
	ep irohp2p.Endpoint,
	acceptCtx context.Context,
	streamLn *streamListener,
	opts meshconn.IrohDialOptions,
) (meshconn.P2PDialResult, error) {
	targetID := strings.ToLower(strings.TrimSpace(opts.EndpointID))
	if !kongproto.IsIrohEndpointID(targetID) {
		return meshconn.P2PDialResult{}, fmt.Errorf("invalid iroh endpoint id %q", opts.EndpointID)
	}
	if p == nil || ep == nil || streamLn == nil {
		return meshconn.P2PDialResult{}, net.ErrClosed
	}

	peerAddr := irohp2p.PeerAddr{
		EndpointID:  targetID,
		RelayURL:    strings.TrimSpace(opts.RelayURL),
		DirectAddrs: opts.DirectAddrs,
	}
	if peerAddr.RelayURL != "" || len(peerAddr.DirectAddrs) > 0 {
		_ = ep.AddPeerAddr(peerAddr)
	}

	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return meshconn.P2PDialResult{}, net.ErrClosed
		}
		if existing := p.byPeer[targetID]; existing != nil && !existing.dead {
			p.incOutboundRefLocked(existing)
			p.mu.Unlock()
			return meshconn.P2PDialResult{
				IrohConn:      newPooledIrohConnHandle(existing),
				IrohLocalID:   p.localID,
				IrohRemoteID:  targetID,
				Bidirectional: true,
				PathKind:      "p2p",
			}, nil
		}
		if flight, busy := p.dialing[targetID]; busy {
			p.mu.Unlock()
			select {
			case <-flight.done:
				if flight.err != nil {
					// If an inbound connection arrived while the leader failed,
					// loop once to pick it up; otherwise surface the dial error.
					p.mu.Lock()
					hasPeer := p.byPeer[targetID] != nil && !p.byPeer[targetID].dead
					p.mu.Unlock()
					if !hasPeer {
						return meshconn.P2PDialResult{}, flight.err
					}
				}
				continue
			case <-ctx.Done():
				return meshconn.P2PDialResult{}, ctx.Err()
			}
		}
		flight := &inflightPeerDial{done: make(chan struct{})}
		p.dialing[targetID] = flight
		p.mu.Unlock()

		rawConn, err := ep.Connect(ctx, peerAddr, p2p.ALPN)
		if err != nil {
			err = fmt.Errorf("iroh P2P connect: %w", err)
			p.mu.Lock()
			if p.dialing[targetID] == flight {
				delete(p.dialing, targetID)
			}
			flight.err = err
			close(flight.done)
			p.mu.Unlock()
			return meshconn.P2PDialResult{}, err
		}

		newEntry := &pooledIrohConn{
			pool:         p,
			raw:          rawConn,
			hub:          meshconn.NewIrohDatagramHub(rawConn),
			localID:      p.localID,
			remoteID:     targetID,
			initiator:    true,
			createdAt:    time.Now(),
			promoted:     true,
			outboundRefs: 1,
		}

		var (
			winner      *pooledIrohConn
			toClose     *pooledIrohConn
			startServer bool
			poolClosed  bool
		)
		p.mu.Lock()
		if p.dialing[targetID] == flight {
			delete(p.dialing, targetID)
		}
		if p.closed {
			poolClosed = true
		} else {
			existing := p.byPeer[targetID]
			switch {
			case existing == nil || existing.dead:
				p.byPeer[targetID] = newEntry
				p.all[newEntry] = struct{}{}
				winner = newEntry
				startServer = true
			case !existing.initiator && !p.preferOutboundOverInbound(targetID):
				// A winning inbound connection was promoted while we were dialing.
				p.incOutboundRefLocked(existing)
				winner = existing
				toClose = newEntry
			default:
				// Outbound wins glare (or replaces an older outbound entry).
				p.byPeer[targetID] = newEntry
				p.all[newEntry] = struct{}{}
				existing.superseded = true
				p.detachEntryLocked(existing)
				winner = newEntry
				toClose = existing
				startServer = true
			}
		}
		close(flight.done)
		p.mu.Unlock()

		if poolClosed {
			closePooledRaw(newEntry)
			return meshconn.P2PDialResult{}, net.ErrClosed
		}
		if startServer {
			go p.serveEntry(acceptCtx, newEntry, streamLn, nil)
		}
		if toClose != nil {
			closePooledRaw(toClose)
		}
		return meshconn.P2PDialResult{
			IrohConn:      newPooledIrohConnHandle(winner),
			IrohLocalID:   p.localID,
			IrohRemoteID:  targetID,
			Bidirectional: true,
			PathKind:      "p2p",
		}, nil
	}
}

// PeerLinkSnapshot returns live Iroh QUIC statistics, whether outbound and
// inbound traffic currently share the pooled connection, and its creation time.
func (p *irohConnPool) PeerLinkSnapshot(remoteID string) (stats irohp2p.ConnStats, sharedBidi bool, createdAt time.Time, ok bool) {
	if p == nil {
		return irohp2p.ConnStats{}, false, time.Time{}, false
	}
	normID := strings.ToLower(strings.TrimSpace(remoteID))
	if normID == "" {
		return irohp2p.ConnStats{}, false, time.Time{}, false
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return irohp2p.ConnStats{}, false, time.Time{}, false
	}
	entry := p.byPeer[normID]
	if entry == nil || entry.dead || entry.raw == nil {
		p.mu.Unlock()
		return irohp2p.ConnStats{}, false, time.Time{}, false
	}
	raw := entry.raw
	sharedBidi = entry.promoted && entry.outboundRefs > 0 && entry.inboundStreams > 0
	createdAt = entry.createdAt
	p.mu.Unlock()

	st, err := raw.Stats()
	if err != nil {
		if info, iErr := raw.Info(); iErr == nil {
			return irohp2p.ConnStats{
				PathKind:     info.PathKind,
				RTTMs:        info.RTTMs,
				SelectedAddr: info.SelectedAddr,
				RelayURL:     info.RelayURL,
			}, sharedBidi, createdAt, true
		}
		return irohp2p.ConnStats{}, sharedBidi, createdAt, true
	}
	return st, sharedBidi, createdAt, true
}

// CloseAll shuts down every live connection tracked by this pool.
func (p *irohConnPool) CloseAll() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	entries := make([]*pooledIrohConn, 0, len(p.all))
	for e := range p.all {
		e.dead = true
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		entries = append(entries, e)
	}
	clear(p.all)
	clear(p.byPeer)
	p.mu.Unlock()

	for _, e := range entries {
		closePooledRaw(e)
	}
}

// pooledIrohConnHandle gives an outbound Client an irohp2p.Conn facade over a
// shared pooledIrohConn. Closing the handle releases only its outbound refcount
// without tearing down reverse streams still served for the remote peer.
type pooledIrohConnHandle struct {
	entry    *pooledIrohConn
	released atomic.Bool
}

func newPooledIrohConnHandle(entry *pooledIrohConn) *pooledIrohConnHandle {
	return &pooledIrohConnHandle{entry: entry}
}

func (h *pooledIrohConnHandle) Info() (irohp2p.ConnInfo, error) {
	return h.entry.raw.Info()
}

func (h *pooledIrohConnHandle) Stats() (irohp2p.ConnStats, error) {
	return h.entry.raw.Stats()
}

func (h *pooledIrohConnHandle) OpenStream(ctx context.Context) (irohp2p.BiStream, error) {
	if h.released.Load() {
		return nil, net.ErrClosed
	}
	st, err := h.entry.raw.OpenStream(ctx)
	if err != nil && ctx.Err() == nil {
		h.entry.pool.markDeadAndClose(h.entry)
	}
	return st, err
}

func (h *pooledIrohConnHandle) AcceptStream(ctx context.Context) (irohp2p.BiStream, error) {
	return h.entry.raw.AcceptStream(ctx)
}

func (h *pooledIrohConnHandle) SendDatagram(data []byte) error {
	return h.entry.raw.SendDatagram(data)
}

func (h *pooledIrohConnHandle) ReadDatagram(ctx context.Context) ([]byte, error) {
	return h.entry.raw.ReadDatagram(ctx)
}

func (h *pooledIrohConnHandle) MaxDatagramSize() (int, error) {
	return h.entry.raw.MaxDatagramSize()
}

func (h *pooledIrohConnHandle) Close() error {
	if !h.released.CompareAndSwap(false, true) {
		return nil
	}
	h.entry.pool.releaseOutboundRef(h.entry)
	return nil
}

var _ irohp2p.Conn = (*pooledIrohConnHandle)(nil)
