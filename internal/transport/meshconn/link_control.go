package meshconn

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"kong/internal/kongproto"
)

// The control stream is the first stream of every link connection, opened
// by the side that dialed. It carries a hello each way before the link is
// up, then the frames that steer the connection's life: going_away, sent
// before a planned stop.

const (
	// linkHelloTimeout bounds the hello exchange of a new connection.
	linkHelloTimeout = 5 * time.Second
	// maxControlFrame bounds one control frame; a hello lists every method
	// the device serves.
	maxControlFrame = 1 << 20
	// linkRestartRedial is how often a link redials a device that announced
	// a restart, until it said it would be back.
	linkRestartRedial = 250 * time.Millisecond
	// linkRestartDefault is how long a restart is waited for when the device
	// did not say.
	linkRestartDefault = 15 * time.Second
)

// Reasons a device states in going_away.
const (
	GoingAwayRestart  = "restart"
	GoingAwayShutdown = "shutdown"
	GoingAwaySuspend  = "suspend"
)

type controlFrame struct {
	Type  string           `json:"type"` // "hello", "going_away"
	Hello *kongproto.Hello `json:"hello,omitempty"`
	// Reason and BackInMs belong to going_away: why the device stops and
	// when it expects to be back (0: not known).
	Reason   string `json:"reason,omitempty"`
	BackInMs int64  `json:"back_in_ms,omitempty"`
}

// errNoHello means the other side answered the hello with something else: a
// build from before the hello, which needs an update to link.
var errNoHello = errors.New("the other device sent no hello")

// updateRequiredError is why a link cannot come up until one side updates.
func updateRequiredError(reason string) *kongproto.APIError {
	return &kongproto.APIError{Code: kongproto.ErrCodeUpdateRequired, Status: http.StatusUpgradeRequired, Message: reason}
}

func (m *Manager) localHello() kongproto.Hello {
	if m.cfg.Hello != nil {
		return m.cfg.Hello()
	}
	return kongproto.Hello{Protocol: kongproto.MeshProtocol}
}

// handshake exchanges hellos on a new connection and keeps its control
// stream. It returns the other device's hello. A peer that speaks another
// protocol, or sends no hello, fails with an update_required error.
func (m *Manager) handshake(ctx context.Context, qc *quicConn) (kongproto.Hello, error) {
	ctx, cancel := context.WithTimeout(ctx, linkHelloTimeout)
	defer cancel()
	initiator := qc.initiator == m.cfg.LocalKey
	var s Stream
	var err error
	if initiator {
		s, err = qc.openStream(ctx, kongproto.LaneInteractive)
	} else {
		s, err = qc.acceptStream(ctx)
	}
	if err != nil {
		return kongproto.Hello{}, err
	}
	dl, _ := ctx.Deadline()
	_ = s.SetDeadline(dl)
	r := bufio.NewReaderSize(s, 4096)
	own := m.localHello()
	var peer kongproto.Hello
	if initiator {
		if err = writeControl(s, controlFrame{Type: "hello", Hello: &own}); err == nil {
			peer, err = readHello(r)
		}
	} else if peer, err = readHello(r); err == nil {
		err = writeControl(s, controlFrame{Type: "hello", Hello: &own})
	}
	if err != nil {
		_ = s.Reset()
		if errors.Is(err, errNoHello) {
			return kongproto.Hello{}, updateRequiredError("the other device runs a Kong from before this one; update it")
		}
		return kongproto.Hello{}, err
	}
	if peer.Protocol != own.Protocol {
		// Let the other side read this hello before the connection goes, so
		// it too knows an update is needed: finish sending and wait briefly
		// for it to finish.
		_ = s.CloseWrite()
		_ = s.SetReadDeadline(time.Now().Add(time.Second))
		_, _ = io.Copy(io.Discard, r)
		_ = s.Close()
		return peer, updateRequiredError(fmt.Sprintf("the other device (Kong %s) speaks protocol %d, this one %d; update the older one", peer.Build, peer.Protocol, own.Protocol))
	}
	_ = s.SetDeadline(time.Time{})
	qc.control, qc.controlR, qc.peer = s, r, peer
	return peer, nil
}

func writeControl(s Stream, f controlFrame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = s.Write(append(b, '\n'))
	return err
}

func readControl(r *bufio.Reader) (controlFrame, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if err == nil {
			break
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return controlFrame{}, err
		}
		if len(line) > maxControlFrame {
			return controlFrame{}, errNoHello
		}
	}
	var f controlFrame
	if json.Unmarshal(bytes.TrimSpace(line), &f) != nil || f.Type == "" {
		return controlFrame{}, errNoHello
	}
	return f, nil
}

func readHello(r *bufio.Reader) (kongproto.Hello, error) {
	f, err := readControl(r)
	if err != nil {
		return kongproto.Hello{}, err
	}
	if f.Type != "hello" || f.Hello == nil {
		return kongproto.Hello{}, errNoHello
	}
	return *f.Hello, nil
}

// controlLoop reads the control stream of a connection for as long as it
// lives.
func (l *peerLink) controlLoop(qc *quicConn) {
	for {
		f, err := readControl(qc.controlR)
		if err != nil {
			return
		}
		if f.Type == "going_away" {
			l.peerGoingAway(qc, f.Reason, time.Duration(f.BackInMs)*time.Millisecond)
		}
	}
}

// helloReporter is a link that knows the other device's hello.
type helloReporter interface {
	peerHello() (kongproto.Hello, bool)
}

// HelloOf returns the hello of the device at the other end of l while its
// link is up: what it is and the methods it serves.
func HelloOf(l Link) (kongproto.Hello, bool) {
	if h, ok := l.(helloReporter); ok {
		return h.peerHello()
	}
	return kongproto.Hello{}, false
}

// restartOver ends a restart window the device did not come back in: the
// link is down and redials on the normal schedule.
func (l *peerLink) restartOver() {
	l.mu.Lock()
	if l.state != LinkRestarting || l.conn != nil {
		l.mu.Unlock()
		return
	}
	l.restartUntil = time.Time{}
	l.attempts = 0
	l.setStateLocked(LinkDown)
	l.mu.Unlock()
	l.m.emit(LinkEvent{Peer: l.key, Event: "down", State: LinkDown, Reason: "did not come back from its restart in time"})
}

// handshakeFailed handles a new connection whose hello failed. A peer that
// needs an update leaves the link at update_required until something
// changes; any other failure counts as a failed dial.
func (l *peerLink) handshakeFailed(qc *quicConn, err error) {
	qc.close()
	apiErr, update := kongproto.AsAPIError(err)
	update = update && apiErr.Code == kongproto.ErrCodeUpdateRequired
	l.mu.Lock()
	live := l.conn != nil && !l.conn.closed()
	if update {
		// Kept as the reason a stream on this link then fails with.
		l.lastErr = "hello: " + apiErr.Message
	} else {
		l.lastErr = "hello: " + err.Error()
	}
	var ev *LinkEvent
	switch {
	case live:
	case update:
		if l.state != LinkUpdateRequired {
			l.setStateLocked(LinkUpdateRequired)
			ev = &LinkEvent{Peer: l.key, Event: "update_required", State: LinkUpdateRequired, Reason: apiErr.Message}
		}
	case l.state != LinkRestarting:
		l.attempts++
		l.setStateLocked(LinkDown)
		ev = &LinkEvent{Peer: l.key, Event: "down", State: LinkDown, Reason: l.lastErr}
	default:
		l.attempts++
	}
	registered := l.registered
	l.mu.Unlock()
	if ev != nil {
		l.m.emit(*ev)
	}
	if !registered && !live {
		l.m.forget(l)
	}
}

// peerGoingAway takes the other device's going_away. A restart leaves the
// link Restarting, so new requests wait for the device to come back instead
// of failing; a shutdown or suspend takes it down at once. Requests in
// flight finish on the connection, which the device closes once they did.
func (l *peerLink) peerGoingAway(qc *quicConn, reason string, backIn time.Duration) {
	l.mu.Lock()
	if l.conn != qc {
		l.mu.Unlock()
		return
	}
	var ev LinkEvent
	if reason == GoingAwayRestart {
		if backIn <= 0 {
			backIn = linkRestartDefault
		}
		l.restartUntil = time.Now().Add(backIn)
		l.attempts = 0
		l.setStateLocked(LinkRestarting)
		ev = LinkEvent{Peer: l.key, Event: "restarting", State: LinkRestarting, Reason: "restart, back in " + backIn.Round(time.Second).String()}
	} else {
		// The device is not back soon, and it dials when it is: redial on
		// the slow end of the schedule.
		l.attempts = len(reconnectSchedule) - 1
		l.setStateLocked(LinkDown)
		ev = LinkEvent{Peer: l.key, Event: "down", State: LinkDown, Reason: "going away: " + reason}
	}
	l.mu.Unlock()
	l.m.emit(ev)
}

// peerHello is the other device's hello while the link is up.
func (l *peerLink) peerHello() (kongproto.Hello, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn == nil || l.state != LinkUp || l.conn.controlR == nil {
		return kongproto.Hello{}, false
	}
	return l.conn.peer, true
}
