package kongrpc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// An app can open several clients to the same host. This value lets the
// host show the running app once in its device list.
var pairedAppInstanceID = sync.OnceValue(rand.Text)

// eventsOpenTimeout bounds opening the events stream until its welcome.
const eventsOpenTimeout = 10 * time.Second

// linkWaitSafety bounds a wait for a down link to come back.
const linkWaitSafety = 60 * time.Second

// startEvents opens the events stream, waits for its welcome, and then keeps
// it open for the client's life.
func (c *Client) startEvents(ctx context.Context) error {
	evCtx, stop := context.WithCancel(context.Background())
	c.mu.Lock()
	c.stopEvents = stop
	c.mu.Unlock()
	first := make(chan error, 1)
	go c.runEvents(evCtx, first)
	select {
	case err := <-first:
		return err
	case <-ctx.Done():
		stop()
		return ctx.Err()
	}
}

// runEvents keeps the events stream open: whenever it ends it is reopened
// from the cursor, at once and then on the reconnect schedule, and on a link
// as soon as the link is up again.
func (c *Client) runEvents(ctx context.Context, first chan<- error) {
	attempt := 0
	for ctx.Err() == nil {
		upAt, err := c.streamEvents(ctx, first)
		if first != nil {
			if upAt.IsZero() {
				first <- err
				return
			}
			first = nil
		}
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		wasUp := c.connected
		closing := c.closing
		c.connected = false
		c.mu.Unlock()
		if closing {
			return
		}
		if wasUp {
			c.observeFailure(ClientFailure{Stage: "events", ClientID: c.id, Err: err})
			if c.opts.OnDisconnect != nil {
				c.opts.OnDisconnect(err)
			}
		} else if err != nil {
			c.observeFailure(ClientFailure{Stage: "events_open", ClientID: c.id, Err: err})
			if c.opts.OnReopenError != nil {
				c.opts.OnReopenError(err)
			}
		}
		if !upAt.IsZero() && time.Since(upAt) > 30*time.Second {
			attempt = 0
		}
		if !c.waitToReopen(ctx, attempt) {
			return
		}
		attempt++
	}
}

// ownServer reports a client of this machine's own server, over its socket.
func (c *Client) ownServer() bool {
	return strings.HasPrefix(c.endpoint, "unix://") && c.opts.CustomDial == nil
}

// reopenDelay is the wait before the attempt-th reopen of the events
// stream: the link schedule for another device, a quicker one for this
// machine's own server.
func (c *Client) reopenDelay(attempt int) time.Duration {
	local := strings.HasPrefix(c.endpoint, "unix://") || c.opts.CustomDial != nil
	schedule := []time.Duration{0, time.Second, 2 * time.Second, 5 * time.Second, 15 * time.Second}
	tail := 60 * time.Second
	if local {
		schedule = []time.Duration{0, 250 * time.Millisecond, 500 * time.Millisecond, time.Second}
		tail = 2 * time.Second
	}
	if attempt < len(schedule) {
		return schedule[attempt]
	}
	if local {
		return tail
	}
	// 60 s +/- 20%.
	return tail + time.Duration((mrand.Float64()*0.4-0.2)*float64(tail))
}

// waitToReopen waits for the next reopen. On a link that is not up it waits
// for the link instead of a timer.
func (c *Client) waitToReopen(ctx context.Context, attempt int) bool {
	if c.usesLink() {
		// A link that is not up comes back through its owner; reopen the
		// moment it does rather than on the schedule. The safety timer
		// covers a link that is replaced instead of brought back.
		if l := c.currentLink(); l != nil && meshconn.LinkReportsState(l) && l.State() != meshconn.LinkUp {
			safety := time.NewTimer(linkWaitSafety)
			defer safety.Stop()
			for {
				changed := meshconn.LinkStateChanged(l)
				if l.State() == meshconn.LinkUp {
					return ctx.Err() == nil
				}
				select {
				case <-ctx.Done():
					return false
				case <-safety.C:
					return true
				case <-changed:
				}
			}
		}
	}
	d := c.reopenDelay(attempt)
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (c *Client) eventsOpenBody() ([]byte, error) {
	c.mu.Lock()
	opts := c.opts
	cursor, epoch := c.cursor, c.epoch
	c.mu.Unlock()
	kind := opts.ClientKind
	if kind == "" {
		kind = "app"
	}
	var features []string
	if opts.AgentIndexDelta {
		features = append(features, kongproto.FeatureAgentIndexDelta)
	}
	if opts.Bootstrap.OmitMutationIndex {
		features = append(features, kongproto.FeatureOmitMutationIndex)
	}
	open := kongproto.EventsOpen{
		ClientID: c.id,
		Cursor:   cursor,
		Epoch:    epoch,
		Features: features,
		Info: &kongproto.ClientSelfInfo{
			RemoteControl: opts.RemoteControl,
			Kind:          kind,
			Platform:      mapGOOS(runtime.GOOS),
			Name:          "Kong",
			Version:       kongproto.Version,
			Label:         opts.ClientLabel,
			Actions:       opts.Actions,
		},
	}
	if kind == "app" && opts.BearerToken != "" {
		open.Info.AppInstanceID = pairedAppInstanceID()
		open.PairingDevice = opts.PairingDevice
	}
	return json.Marshal(open)
}

// streamEvents opens one events stream and reads it until it ends. upAt is
// when the welcome arrived, or zero when the stream never came up.
func (c *Client) streamEvents(ctx context.Context, first chan<- error) (upAt time.Time, err error) {
	body, err := c.eventsOpenBody()
	if err != nil {
		return time.Time{}, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.mu.Lock()
	c.dropStream = cancel
	c.mu.Unlock()
	req, err := http.NewRequestWithContext(meshconn.WithLane(streamCtx, kongproto.LaneNormal), http.MethodPost, "http://"+c.endpointHostHeader()+kongproto.EventsPath, bytes.NewReader(body))
	if err != nil {
		return time.Time{}, err
	}
	for k, v := range c.authHeaders() {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	if c.usesLink() {
		offerZstd(req.Header)
	}

	// The welcome must arrive in time; after it the stream lives as long as
	// the link carries it.
	openTimer := time.AfterFunc(eventsOpenTimeout, cancel)
	resp, err := c.sessionHTTP().Do(req)
	if err != nil {
		openTimer.Stop()
		if streamCtx.Err() != nil && ctx.Err() == nil {
			return time.Time{}, errors.New("events stream: no welcome in time")
		}
		return time.Time{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		openTimer.Stop()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusNotFound && c.ownServer() && !json.Valid(bytes.TrimSpace(data)) {
			// Every server of this protocol has an events stream; only an
			// older one answers its path with a plain not-found page.
			return time.Time{}, kongproto.ErrOutdatedServer
		}
		return time.Time{}, decodeAPIError(resp.StatusCode, data)
	}

	frames, closeFrames, err := frameReader(resp)
	if err != nil {
		openTimer.Stop()
		return time.Time{}, err
	}
	defer closeFrames()
	dec := json.NewDecoder(bufio.NewReaderSize(frames, 64<<10))
	var welcome kongproto.EventsWelcome
	if err := dec.Decode(&welcome); err != nil || welcome.Type != kongproto.EventsFrameWelcome || welcome.ClientID != c.id {
		openTimer.Stop()
		if err == nil {
			err = errors.New("events stream: invalid welcome")
		}
		return time.Time{}, err
	}
	openTimer.Stop()
	upAt = time.Now()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return upAt, net.ErrClosed
	}
	reset := c.welcomed && (welcome.Epoch != c.epoch || !welcome.Resumed)
	wasWelcomed := c.welcomed
	c.welcomed = true
	c.epoch = welcome.Epoch
	c.cursor = welcome.Seq
	c.resumed = welcome.Resumed
	c.features = append(c.features[:0], welcome.Features...)
	c.hello = welcome.Hello
	c.connected = true
	c.connectedAtUnix.Store(upAt.UnixMilli())
	c.mu.Unlock()

	if first != nil {
		first <- nil
	} else if wasWelcomed {
		if reset {
			c.afterEventsLost()
		}
		if c.opts.OnReconnect != nil {
			c.opts.OnReconnect(reset)
		}
	}

	for {
		var frame struct {
			Type    string                 `json:"type"`
			Seq     uint64                 `json:"seq"`
			Payload kongproto.ControlEvent `json:"payload"`
		}
		if err := dec.Decode(&frame); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return upAt, fmt.Errorf("events stream: %w", err)
		}
		switch frame.Type {
		case kongproto.EventsFrameEvent:
			c.mu.Lock()
			if frame.Seq <= c.cursor {
				c.mu.Unlock()
				continue
			}
			c.cursor = frame.Seq
			c.mu.Unlock()
			c.handleIncomingEvent(SequencedEvent{
				Seq:    frame.Seq,
				Type:   frame.Payload.Type,
				NodeID: frame.Payload.NodeID,
				Data:   frame.Payload.Payload,
			})
		case kongproto.EventsFrameReset:
			c.afterEventsLost()
			if c.opts.OnReconnect != nil {
				c.opts.OnReconnect(true)
			}
		}
	}
}

// DropEventsStream breaks the current events stream the way a lost link
// would; the client reopens it from its cursor.
func (c *Client) DropEventsStream() {
	c.mu.Lock()
	drop := c.dropStream
	c.mu.Unlock()
	if drop != nil {
		drop()
	}
}

func (c *Client) handleIncomingEvent(ev SequencedEvent) {
	onEv := c.opts.OnEvent
	onPerf := c.opts.OnPerform
	if ev.Type == kongproto.EventMeshLinkChanged && c.Node() != "" {
		c.noteMeshLink(ev.Data)
	}

	if ev.Type == "client_perform_requested" {
		var req kongproto.ClientPerformEvent
		if json.Unmarshal(ev.Data, &req) == nil && req.RequestID != "" {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				defer cancel()
				if onPerf == nil {
					_, _ = c.call(ctx, callOptions{local: true}, "client.reply", kongproto.ClientReplyInput{
						RequestID: req.RequestID,
						Error:     "client does not support action " + req.Action,
					}, nil)
					return
				}
				res, err := onPerf(ctx, req.Action, req.Args)
				reply := kongproto.ClientReplyInput{RequestID: req.RequestID}
				if err != nil {
					reply.Error = err.Error()
				} else if res != nil {
					b, _ := json.Marshal(res)
					reply.Result = b
				}
				_, _ = c.call(ctx, callOptions{local: true}, "client.reply", reply, nil)
			}()
		}
	}

	if ev.Type == "state_changed" {
		var snap kongproto.StateSnapshot
		if json.Unmarshal(ev.Data, &snap) == nil {
			c.mu.Lock()
			if snap.Revision >= c.state.Revision {
				c.state = snap
			}
			c.mu.Unlock()
		}
	}

	if onEv != nil {
		onEv(ev)
	}
}
