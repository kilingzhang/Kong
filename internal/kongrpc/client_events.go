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
var appInstanceID = sync.OnceValue(rand.Text)

// eventsOpenTimeout bounds opening the events stream until its welcome.
// Everything else that belongs to the opening takes as long as it takes, as
// long as it keeps arriving.
const eventsOpenTimeout = 10 * time.Second

// linkWaitSafety bounds a wait for a down link to come back.
const linkWaitSafety = 60 * time.Second

// startEvents opens the events stream, waits until it is open, and then keeps
// it open for the client's life.
func (c *Client) startEvents(ctx context.Context) error {
	evCtx, stop := context.WithCancel(context.Background())
	c.mu.Lock()
	c.stopEvents = stop
	c.mu.Unlock()
	// Unbuffered, so the stream goes on only when this call reports it open.
	first := make(chan error)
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
				select {
				case first <- err:
				case <-ctx.Done():
				}
				return
			}
			first = nil
		}
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		closing := c.closing
		c.connected = false
		c.mu.Unlock()
		if closing {
			return
		}
		if !upAt.IsZero() {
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
	if opts.OmitMutationIndex {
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
	if kind == "app" {
		open.Info.AppInstanceID = appInstanceID()
	}
	if opts.Bootstrap != nil {
		request, err := json.Marshal(c.bootstrapInput())
		if err != nil {
			return nil, err
		}
		open.Bootstrap = request
	}
	return json.Marshal(open)
}

// eventsReader reads the frames of one events stream.
type eventsReader struct {
	frames io.Reader
	dec    *json.Decoder
	clock  *requestClock
	close  func()
}

// failure says why reading the stream ended with err.
func (r *eventsReader) failure(err error) error {
	if r.clock.ctx.Err() != nil {
		return contextError(r.clock.ctx)
	}
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("events stream: %w", err)
}

// openEvents sends the open and returns the stream with its welcome.
func (c *Client) openEvents(ctx context.Context) (_ *eventsReader, welcome kongproto.EventsWelcome, err error) {
	body, err := c.eventsOpenBody()
	if err != nil {
		return nil, welcome, err
	}
	r := &eventsReader{clock: c.newClock(ctx, eventsOpenTimeout, "")}
	r.close = r.clock.end
	defer func() {
		if err != nil {
			r.close()
		}
	}()
	c.mu.Lock()
	c.dropStream = r.close
	c.mu.Unlock()
	req, err := http.NewRequestWithContext(meshconn.WithLane(r.clock.ctx, kongproto.LaneNormal), http.MethodPost, "http://"+c.endpointHostHeader()+kongproto.EventsPath, bytes.NewReader(body))
	if err != nil {
		return nil, welcome, err
	}
	for k, v := range c.authHeaders() {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	if c.usesLink() {
		OfferZstd(req.Header)
	}
	resp, err := c.sessionHTTP().Do(req)
	if err != nil {
		if r.clock.ctx.Err() != nil {
			err = contextError(r.clock.ctx)
		}
		return nil, welcome, err
	}
	r.clock.replyStarted()
	r.close = func() {
		r.clock.end()
		_ = resp.Body.Close()
	}
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusNotFound && c.ownServer() && !json.Valid(bytes.TrimSpace(data)) {
			// Every server of this protocol has an events stream; only an
			// older one answers its path with a plain not-found page.
			return nil, welcome, kongproto.ErrOutdatedServer
		}
		return nil, welcome, decodeAPIError(resp.StatusCode, data)
	}
	resp.Body = r.clock.body(resp.Body)
	frames, closeFrames, err := plainReader(resp)
	if err != nil {
		return nil, welcome, err
	}
	r.close = func() {
		r.clock.end()
		closeFrames()
		_ = resp.Body.Close()
	}
	r.frames = bufio.NewReaderSize(frames, 64<<10)
	r.dec = json.NewDecoder(r.frames)
	if err := r.dec.Decode(&welcome); err != nil {
		return nil, welcome, r.failure(err)
	}
	if welcome.Type != kongproto.EventsFrameWelcome || welcome.ClientID != c.id {
		return nil, welcome, errors.New("events stream: invalid welcome")
	}
	return r, welcome, nil
}

// streamEvents opens one events stream and reads it until it ends. upAt is
// when it was open, or zero when it never was.
func (c *Client) streamEvents(ctx context.Context, first chan<- error) (upAt time.Time, err error) {
	started := time.Now()
	r, welcome, err := c.openEvents(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer r.close()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return time.Time{}, net.ErrClosed
	}
	lost := welcome.Epoch != c.epoch || !welcome.Resumed
	c.welcomed = true
	c.features = append(c.features[:0], welcome.Features...)
	c.hello = welcome.Hello
	c.connected = true
	c.connectedAtUnix.Store(time.Now().UnixMilli())
	c.mu.Unlock()

	var boot BootstrapOutput
	bring := lost && c.opts.Bootstrap != nil
	if bring {
		if welcome.Bootstrap {
			spec := methodSpec("server.bootstrap")
			timing := &RequestTiming{ReplyStart: time.Since(started)}
			boot, err = r.readBootstrap()
			timing.ReplyBytes = r.clock.received()
			c.observeRequest("", spec, started, c.budgetOf(spec), timing, err)
			r.clock.mayRest()
		} else {
			r.clock.mayRest()
			boot, err = c.askBootstrap(ctx)
		}
		if err != nil {
			return time.Time{}, err
		}
	} else {
		r.clock.mayRest()
	}

	c.mu.Lock()
	c.epoch, c.cursor, c.resumed = welcome.Epoch, welcome.Seq, welcome.Resumed
	c.mu.Unlock()
	reopened := first == nil
	if !reopened {
		select {
		case first <- nil:
		case <-ctx.Done():
			return time.Time{}, ctx.Err()
		}
	}
	upAt = time.Now()
	if reopened && lost {
		c.afterEventsLost()
	}
	if bring {
		c.takeBootstrap(boot)
	} else if reopened && c.opts.OnReconnect != nil {
		c.opts.OnReconnect(lost)
	}
	return upAt, c.readEvents(ctx, r)
}

// readEvents hands on the stream's events until it ends.
func (c *Client) readEvents(ctx context.Context, r *eventsReader) error {
	for {
		var frame struct {
			Type    string                 `json:"type"`
			Seq     uint64                 `json:"seq"`
			Payload kongproto.ControlEvent `json:"payload"`
		}
		if err := r.dec.Decode(&frame); err != nil {
			return r.failure(err)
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
			if err := c.recoverLostEvents(ctx); err != nil {
				return err
			}
		}
	}
}

// recoverLostEvents makes up for events the server dropped while the stream
// stayed up. If the state cannot be had, the stream is given up and the next
// one starts over.
func (c *Client) recoverLostEvents(ctx context.Context) error {
	c.afterEventsLost()
	if c.opts.Bootstrap == nil {
		if c.opts.OnReconnect != nil {
			c.opts.OnReconnect(true)
		}
		return nil
	}
	boot, err := c.askBootstrap(ctx)
	if err != nil {
		c.mu.Lock()
		c.epoch = ""
		c.mu.Unlock()
		return err
	}
	c.takeBootstrap(boot)
	return nil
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
