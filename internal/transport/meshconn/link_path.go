package meshconn

import (
	"fmt"
	"time"

	"kong/internal/irohp2p"
)

// The path a link's connection travels, and its measurements.

// watchPath journals every change of the path in use.
func (l *peerLink) watchPath(qc *quicConn) {
	t := time.NewTicker(linkPathPoll)
	defer t.Stop()
	for {
		select {
		case <-qc.done:
			return
		case <-t.C:
		}
		info, err := qc.conn.Info()
		if err != nil {
			continue
		}
		l.mu.Lock()
		if l.conn != qc {
			// A connection that lost a simultaneous dial, closing.
			l.mu.Unlock()
			return
		}
		prev := l.path
		l.path = info
		loss := selectedLoss(info)
		var event, reason string
		switch {
		case prev.PathKind == "":
			l.reportedRTT, l.reportedLoss = info.RTTMs, loss
		case prev.PathKind != info.PathKind || prev.SelectedAddr != info.SelectedAddr:
			event, reason = "path_changed", fmt.Sprintf("from %s %s", prev.PathKind, prev.SelectedAddr)
		case measurementMoved(l.reportedRTT, info.RTTMs, l.reportedLoss, loss):
			event = "measured"
		}
		if event != "" {
			l.reportedRTT, l.reportedLoss = info.RTTMs, loss
		}
		l.mu.Unlock()
		if event != "" {
			l.m.emit(LinkEvent{Peer: l.key, Event: event, State: LinkUp, Reason: reason, Path: PathClass(info.PathKind, info.SelectedAddr), Addr: info.SelectedAddr, RTTMs: info.RTTMs, LossPermille: loss})
		}
	}
}

func selectedLoss(info irohp2p.ConnInfo) int64 {
	for _, p := range info.Paths {
		if p.Selected {
			return p.LossPermille
		}
	}
	return 0
}

// measurementMoved reports a change in delay or loss worth telling the
// device's apps: a quarter of the delay and at least 10 ms, or 2% loss. A
// steady link reports nothing.
func measurementMoved(lastRTT, rtt, lastLoss, loss int64) bool {
	d := rtt - lastRTT
	if d < 0 {
		d = -d
	}
	if d >= 10 && d*4 >= lastRTT {
		return true
	}
	dl := loss - lastLoss
	if dl < 0 {
		dl = -dl
	}
	return dl >= 20
}
