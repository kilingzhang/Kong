package meshconn

import (
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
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
		var move *kongproto.PathMove
		switch {
		case prev.PathKind == "":
			l.reportedRTT, l.reportedLoss = info.RTTMs, loss
		case prev.PathKind != info.PathKind || prev.SelectedAddr != info.SelectedAddr:
			event = "path_changed"
			reason, move = pathMove(prev, info)
			l.road = nextRoad()
		case measurementMoved(l.reportedRTT, info.RTTMs, l.reportedLoss, loss):
			event = "measured"
		}
		if event != "" {
			l.reportedRTT, l.reportedLoss = info.RTTMs, loss
		}
		l.mu.Unlock()
		if event != "" {
			l.m.emit(LinkEvent{Peer: l.key, Event: event, State: LinkUp, Reason: reason, Path: PathClass(info.PathKind, info.SelectedAddr), Addr: info.SelectedAddr, RTTMs: info.RTTMs, LossPermille: loss, Move: move})
		}
	}
}

// pathMove says why the link moved from prev's path to info's, and what both
// roads measured, from the selector's record of its last move. A move the
// record does not explain, such as a second one between two looks, reports
// both roads as they stand, with no reason.
func pathMove(prev, info irohp2p.ConnInfo) (string, *kongproto.PathMove) {
	if info.MoveReason != "" && info.MoveToAddr == info.SelectedAddr && time.Duration(info.MoveAgoMs)*time.Millisecond <= 2*linkPathPoll {
		m := &kongproto.PathMove{
			To:     kongproto.PathRoad{Path: PathClass(info.MoveToKind, info.MoveToAddr), Addr: info.MoveToAddr, RTTMs: info.MoveToRTTMs, LossPermille: info.MoveToLossPermille},
			HoldMs: info.MoveHoldMs,
		}
		if info.MoveFromKind != "" {
			m.From = kongproto.PathRoad{Path: PathClass(info.MoveFromKind, info.MoveFromAddr), Addr: info.MoveFromAddr, RTTMs: info.MoveFromRTTMs, LossPermille: info.MoveFromLossPermille}
		}
		return info.MoveReason, m
	}
	return "", &kongproto.PathMove{
		From: kongproto.PathRoad{Path: PathClass(prev.PathKind, prev.SelectedAddr), Addr: prev.SelectedAddr, RTTMs: prev.RTTMs, LossPermille: selectedLoss(prev)},
		To:   kongproto.PathRoad{Path: PathClass(info.PathKind, info.SelectedAddr), Addr: info.SelectedAddr, RTTMs: info.RTTMs, LossPermille: selectedLoss(info)},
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
