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
// by the side that dialed. It carries a hello each way, then the frames that
// steer the connection's life: going_away, sent before a planned stop.
//
// The side that dialed does not wait for the other's hello: its requests
// follow its own at once, a round trip earlier. The other device takes them
// once it read the hello. If the two turn out not to understand each other,
// the connection ends and those requests with it.

const (
	// linkHelloTimeout is how long the other device's hello may take: a relay
	// under load holds packets back for seconds.
	linkHelloTimeout = 15 * time.Second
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

// greet opens the control stream of a connection and sends this device's
// hello on it, on the side that dialed, or takes the stream and answers.
func (m *Manager) greet(ctx context.Context, qc *quicConn) error {
	ctx, cancel := context.WithTimeout(ctx, linkHelloTimeout)
	defer cancel()
	if qc.initiator != m.cfg.LocalKey {
		s, err := qc.acceptStream(ctx)
		if err != nil {
			return err
		}
		qc.control, qc.controlR = s, bufio.NewReaderSize(s, 4096)
		return m.meet(ctx, qc)
	}
	s, err := qc.openStream(ctx, kongproto.LaneInteractive)
	if err != nil {
		return err
	}
	qc.control, qc.controlR = s, bufio.NewReaderSize(s, 4096)
	own := m.localHello()
	return qc.sendControl(controlFrame{Type: "hello", Hello: &own})
}

// meet reads the other device's hello, which the side that did not dial
// then answers. A peer that speaks another protocol, or sends no hello,
// fails with an update_required error.
func (m *Manager) meet(ctx context.Context, qc *quicConn) error {
	ctx, cancel := context.WithTimeout(ctx, linkHelloTimeout)
	defer cancel()
	s := qc.control
	dl, _ := ctx.Deadline()
	_ = s.SetReadDeadline(dl)
	own := m.localHello()
	peer, err := readHello(qc.controlR)
	if err == nil && qc.initiator != m.cfg.LocalKey {
		err = qc.sendControl(controlFrame{Type: "hello", Hello: &own})
	}
	if err != nil {
		_ = s.Reset()
		if errors.Is(err, errNoHello) {
			return updateRequiredError("the other device runs a Kong from before this one; update it")
		}
		return err
	}
	if peer.Protocol != own.Protocol {
		return updateRequiredError(fmt.Sprintf("the other device (Kong %s) speaks protocol %d, this one %d; update the older one", peer.Build, peer.Protocol, own.Protocol))
	}
	_ = s.SetReadDeadline(time.Time{})
	qc.peer.Store(&peer)
	return nil
}

// part closes a connection to a device that speaks another protocol, once
// that device read this one's hello and so knows it too: it finishes sending
// and waits briefly for the other to finish.
func (c *quicConn) part() {
	_ = c.control.CloseWrite()
	_ = c.control.SetReadDeadline(time.Now().Add(time.Second))
	_, _ = io.Copy(io.Discard, c.controlR)
	c.close()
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
// lives, beginning with the other device's hello where this side did not
// wait for it.
func (l *peerLink) controlLoop(qc *quicConn) {
	if qc.peer.Load() == nil {
		if err := l.m.meet(l.m.ctx, qc); err != nil {
			l.strangerEnded(qc, err)
			return
		}
		l.met(qc)
	}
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

// strangerEnded ends a connection in use whose hello did not come, or shows
// that the two devices do not understand each other.
func (l *peerLink) strangerEnded(qc *quicConn, err error) {
	l.mu.Lock()
	current := l.conn == qc
	if current {
		l.conn = nil
	}
	l.mu.Unlock()
	if !current && !needsUpdate(err) {
		// Its end was noticed already, or another connection is in use.
		qc.close()
		return
	}
	l.handshakeFailed(qc, err)
}

func needsUpdate(err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && apiErr.Code == kongproto.ErrCodeUpdateRequired
}

// handshakeFailed handles a new connection whose hello failed. A peer that
// needs an update leaves the link at update_required until something
// changes; any other failure counts as a failed dial.
func (l *peerLink) handshakeFailed(qc *quicConn, err error) {
	update, reason := needsUpdate(err), err.Error()
	if apiErr, ok := kongproto.AsAPIError(err); ok && update {
		// Kept as the reason a stream on this link then fails with.
		reason = apiErr.Message
		go qc.part()
	} else {
		qc.close()
	}
	l.mu.Lock()
	live := l.conn != nil && !l.conn.closed()
	l.lastErr = "hello: " + reason
	var ev *LinkEvent
	switch {
	case live:
	case update:
		if l.state != LinkUpdateRequired {
			l.setStateLocked(LinkUpdateRequired)
			ev = &LinkEvent{Peer: l.key, Event: "update_required", State: LinkUpdateRequired, Reason: reason}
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
	if l.conn == nil || l.state != LinkUp {
		return kongproto.Hello{}, false
	}
	h := l.conn.peer.Load()
	if h == nil {
		return kongproto.Hello{}, false
	}
	return *h, true
}
