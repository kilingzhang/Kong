package meshconn

import (
	"errors"
	"time"

	"kong/internal/irohp2p"
)

// A link's connections: which one it keeps when there are two, and what
// happens when one ends.

const (
	// linkRetireIdle and linkRetireLimit bound how long the connection that
	// lost a simultaneous dial stays open: the other device may have sent
	// requests on it before it learned which one stays. It closes once it
	// has carried no request for linkRetireIdle, and at linkRetireLimit
	// whatever is still open on it ends (subscriptions resume).
	linkRetireIdle  = 2 * time.Second
	linkRetireLimit = 10 * time.Second
)

// keepNew decides between the connection a link has and a new one: within
// the glare window the one dialed by the lower device key stays; otherwise
// the newer replaces the older, which is most likely half-open.
func keepNew(existing, fresh *quicConn, localKey, remoteKey string) bool {
	if existing.initiator == fresh.initiator {
		return true
	}
	if fresh.createdAt.Sub(existing.createdAt) > linkGlareWindow {
		return true
	}
	lower := min(localKey, remoteKey)
	return fresh.initiator == lower
}

func (l *peerLink) adopt(qc *quicConn) {
	l.mu.Lock()
	old := l.conn
	if old != nil && !old.closed() && !keepNew(old, qc, l.m.cfg.LocalKey, l.key) {
		l.mu.Unlock()
		go l.acceptLoop(qc)
		go l.retire(qc)
		return
	}
	l.conn = qc
	l.path = irohp2p.ConnInfo{}
	l.road = nextRoad()
	l.setStateLocked(LinkUp)
	l.mu.Unlock()
	switch {
	case old == nil:
	case old.initiator != qc.initiator && qc.createdAt.Sub(old.createdAt) <= linkGlareWindow:
		go l.retire(old)
	default:
		// Most likely half-open: requests on it would only wait out their
		// deadlines.
		old.replace()
	}
	if qc.peer.Load() != nil {
		l.met(qc)
	}
	go l.acceptLoop(qc)
	go l.controlLoop(qc)
}

// met notes that the other device said hello on the connection in use.
func (l *peerLink) met(qc *quicConn) {
	l.mu.Lock()
	current := l.conn == qc
	if current {
		l.attempts = 0
		l.lastErr = ""
		l.restartUntil = time.Time{}
	}
	l.mu.Unlock()
	if !current {
		return
	}
	info, _ := qc.conn.Info()
	peer := qc.peer.Load()
	l.m.emit(LinkEvent{
		Peer: l.key, Event: "up", State: LinkUp, Reason: "dialed by " + shortKey(qc.initiator),
		Path: PathClass(info.PathKind, info.SelectedAddr), Addr: info.SelectedAddr, RTTMs: info.RTTMs,
		PeerBuild: peer.Build, PeerKind: peer.Kind,
	})
	go l.watchPath(qc)
}

// retire closes a connection that lost a simultaneous dial once the
// requests already on it are done, so none of them is cut off.
func (l *peerLink) retire(qc *quicConn) {
	limit := time.NewTimer(linkRetireLimit)
	defer limit.Stop()
	tick := time.NewTicker(linkRetireIdle / 4)
	defer tick.Stop()
	for {
		select {
		case <-qc.done:
			return
		case <-l.m.ctx.Done():
			qc.close()
			return
		case <-limit.C:
			qc.replace()
			return
		case now := <-tick.C:
			if qc.idleFor(now) >= linkRetireIdle {
				qc.replace()
				return
			}
		}
	}
}

func shortKey(k string) string {
	if len(k) > 8 {
		return k[:8]
	}
	return k
}

func (l *peerLink) acceptLoop(qc *quicConn) {
	for {
		s, err := qc.acceptStream(l.m.ctx)
		if err != nil {
			l.connEnded(qc, err)
			return
		}
		s = qc.track(s)
		tracked, ok := l.m.admitStream(s)
		if !ok {
			// This device is stopping: the caller's link layer retries the
			// request once the device is back.
			_ = s.Reset()
			continue
		}
		s = tracked
		if h := l.m.cfg.OnStream; h != nil {
			go h(l, s)
			continue
		}
		select {
		case l.accepted <- s:
		case <-qc.done:
			_ = s.Reset()
			return
		}
	}
}

func (l *peerLink) connEnded(qc *quicConn, err error) {
	l.mu.Lock()
	current := l.conn == qc
	quiet := false
	if current {
		l.conn = nil
		if qc.peer.Load() == nil {
			l.attempts++
		}
		switch {
		case l.state == LinkRestarting && time.Now().Before(l.restartUntil):
			// The device restarts as it said: wait for it.
			l.setStateLocked(LinkRestarting)
			quiet = true
		case l.state == LinkDown:
			// Already down: it said it was going away.
			l.setStateLocked(LinkDown)
			quiet = true
		case errors.Is(err, irohp2p.ErrReplaced):
			// Both devices dialed at once and the other keeps the other
			// connection, which is on its way: no outage to report, and
			// a second's wait before dialing again, which it ends.
			l.setStateLocked(LinkConnecting)
			l.attempts = 1
			quiet = true
		default:
			l.setStateLocked(LinkDown)
		}
	}
	registered := l.registered
	l.mu.Unlock()
	qc.close()
	if !current || quiet {
		if current && !registered {
			l.m.forget(l)
		}
		return
	}
	reason := "closed"
	if err != nil && l.m.ctx.Err() == nil {
		reason = err.Error()
	}
	l.m.emit(LinkEvent{Peer: l.key, Event: "down", State: LinkDown, Reason: reason})
	if !registered {
		l.m.forget(l)
	}
}
