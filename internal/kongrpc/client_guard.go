package kongrpc

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// The client owns every limit on what it puts on the wire: the lane limits
// of each device it reaches, one breaker per device and method, sharing of
// identical in-flight calls, the flood alarm, and the one retry.

const (
	// breakerFailures in a row for one device and method open its breaker.
	breakerFailures = 5
	// An open breaker stays open breakerOpenMin, doubling up to
	// breakerOpenMax while its trial calls keep failing.
	breakerOpenMin = 5 * time.Second
	breakerOpenMax = 5 * time.Minute
	// floodRejects refused calls within floodWindow for one device and
	// method raise flood_detected; the alarm stays up until floodWindow
	// passes without a refusal.
	floodRejects = 100
	floodWindow  = time.Minute
)

// FloodRecord is one flood_detected alarm: a feature put more calls on one
// device and method than the link takes, and more than floodRejects of them
// were refused within floodWindow.
type FloodRecord struct {
	At     time.Time
	Node   string // "" is the server the client connects to
	Method string
	// Feature is the calling feature, from the call's context.
	Feature string
	// Rejected counts the calls refused in the window so far.
	Rejected int
}

// Entry is the link journal entry of the alarm. device names the device the
// calls were for when the record's Node is the client's server.
func (r FloodRecord) Entry(device string) kongproto.LinkJournalEntry {
	return kongproto.LinkJournalEntry{
		AtMs: r.At.UnixMilli(), Device: firstNonEmpty(r.Node, device), Event: "flood_detected", Method: r.Method,
	}
}

// PauseRecord is a breaker opening: calls to one method of one device are
// refused for a while after repeated failures.
type PauseRecord struct {
	At     time.Time
	Node   string // "" is the server the client connects to
	Method string
	// Feature is the calling feature of the call that failed last.
	Feature string
	// For is how long calls are refused.
	For time.Duration
	// Cause is the error code of the failure that opened the breaker.
	Cause string
}

// Entry is the link journal entry of the pause. device names the device the
// calls were for when the record's Node is the client's server.
func (r PauseRecord) Entry(device string) kongproto.LinkJournalEntry {
	return kongproto.LinkJournalEntry{
		AtMs: r.At.UnixMilli(), Device: firstNonEmpty(r.Node, device), Event: "paused",
		Reason: r.Cause, Method: r.Method, PausedMs: r.For.Milliseconds(),
	}
}

type featureKey struct{}

// WithFeature names the feature that makes the calls under ctx; a
// flood_detected alarm reports it.
func WithFeature(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, featureKey{}, name)
}

// FeatureFrom returns the feature WithFeature named, or "".
func FeatureFrom(ctx context.Context) string {
	s, _ := ctx.Value(featureKey{}).(string)
	return s
}

type guardKey struct{ node, method string }

// callGuard is the client's admission state.
type callGuard struct {
	mu       sync.Mutex
	now      func() time.Time
	gates    map[string]*kongproto.LaneGate
	breakers map[guardKey]*breaker
	floods   map[guardKey]*floodWatch
	flights  map[string]*flight
}

func (g *callGuard) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

type breaker struct {
	failures int
	openFor  time.Duration
	until    time.Time
	trial    bool
}

type floodWatch struct {
	start    time.Time
	last     time.Time
	rejected int
	raised   bool
}

// admit checks the breaker of node and method, then takes a slot in the
// method's lane on node, waiting in the lane's short queue when it is full.
// The returned function reports the call's outcome and frees the slot.
func (c *Client) admit(ctx context.Context, node string, spec kongproto.MethodSpec) (done func(error), err error) {
	g := &c.guard
	key := guardKey{node, spec.Name}
	now := g.clock()
	g.mu.Lock()
	if g.breakers == nil {
		g.gates = make(map[string]*kongproto.LaneGate)
		g.breakers = make(map[guardKey]*breaker)
		g.floods = make(map[guardKey]*floodWatch)
	}
	b := g.breakers[key]
	trial := false
	if b != nil && b.openFor > 0 {
		if now.Before(b.until) || b.trial {
			wait := b.until.Sub(now)
			if wait <= 0 {
				wait = breakerOpenMin
			}
			rec := c.noteRejectLocked(ctx, key, now)
			g.mu.Unlock()
			c.raise(rec)
			return nil, kongproto.ErrOverloaded("calls to this device are paused after repeated failures", wait)
		}
		b.trial = true
		trial = true
	}
	gate := g.gates[node]
	if gate == nil {
		gate = &kongproto.LaneGate{}
		g.gates[node] = gate
	}
	g.mu.Unlock()
	release, err := gate.Acquire(ctx, spec.Lane)
	if err != nil {
		g.mu.Lock()
		if trial {
			b.trial = false
		}
		var rec *FloodRecord
		if ctx.Err() == nil {
			rec = c.noteRejectLocked(ctx, key, g.clock())
		}
		g.mu.Unlock()
		c.raise(rec)
		if ctx.Err() != nil {
			return nil, contextError(ctx)
		}
		return nil, err
	}
	return func(callErr error) {
		release()
		c.recordOutcome(ctx, key, callErr)
	}, nil
}

// recordOutcome feeds a call's outcome to its breaker.
func (c *Client) recordOutcome(ctx context.Context, key guardKey, err error) {
	g := &c.guard
	g.mu.Lock()
	b := g.breakers[key]
	if !breakerFailure(err) {
		if b != nil {
			delete(g.breakers, key)
		}
		g.mu.Unlock()
		return
	}
	if b == nil {
		b = &breaker{}
		g.breakers[key] = b
	}
	b.failures++
	var rec *PauseRecord
	if b.trial || b.failures >= breakerFailures {
		switch {
		case b.trial:
			b.openFor = min(b.openFor*2, breakerOpenMax)
		case b.openFor == 0:
			b.openFor = breakerOpenMin
		}
		now := g.clock()
		b.until = now.Add(b.openFor)
		b.trial = false
		rec = &PauseRecord{At: now, Node: key.node, Method: key.method, Feature: FeatureFrom(ctx), For: b.openFor, Cause: errorCode(err)}
	}
	g.mu.Unlock()
	if rec != nil && c.opts.OnPause != nil {
		c.opts.OnPause(*rec)
	}
}

// errorCode is err's code, or "error" for an error without one.
func errorCode(err error) string {
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		return journalErrorCode(apiErr.Code)
	}
	return "error"
}

// breakerFailure reports whether err means the device did not serve the
// call: it did not answer in time, the link broke, it refused for load, or
// it failed internally. The caller's own cancel and the method's own errors
// do not count.
func breakerFailure(err error) bool {
	if err == nil {
		return false
	}
	apiErr, ok := kongproto.AsAPIError(err)
	if !ok {
		return false
	}
	switch apiErr.Code {
	case kongproto.ErrCodeDeadlineExceeded, kongproto.ErrCodeLinkLost, kongproto.ErrCodeOverloaded, kongproto.ErrCodeInternal:
		return true
	}
	return false
}

// noteRejectLocked counts a refused call and returns the alarm to raise, if
// the refusals just crossed floodRejects.
func (c *Client) noteRejectLocked(ctx context.Context, key guardKey, now time.Time) *FloodRecord {
	w := c.floodWatchLocked(key, now)
	w.rejected++
	if w.rejected <= floodRejects || w.raised {
		return nil
	}
	w.raised = true
	return &FloodRecord{At: now, Node: key.node, Method: key.method, Feature: FeatureFrom(ctx), Rejected: w.rejected}
}

func (c *Client) floodWatchLocked(key guardKey, now time.Time) *floodWatch {
	g := &c.guard
	w := g.floods[key]
	if w == nil || now.Sub(w.last) >= floodWindow {
		w = &floodWatch{start: now}
		g.floods[key] = w
	} else if !w.raised && now.Sub(w.start) >= floodWindow {
		w.start, w.rejected = now, 0
	}
	w.last = now
	return w
}

func (c *Client) raise(rec *FloodRecord) {
	if rec != nil && c.opts.OnFlood != nil {
		c.opts.OnFlood(*rec)
	}
}

// flight is one shared call: identical calls in flight to the same device
// wait for its answer instead of sending their own.
type flight struct {
	done chan struct{}
	data json.RawMessage
	err  error
	// timing is the shared call's, from its own start.
	timing  RequestTiming
	waiters int
	cancel  context.CancelFunc
}

// shared runs send once for every identical call in flight under key. The
// shared request ends when it is answered or when every caller gave up.
func (c *Client) shared(ctx context.Context, key string, timing *RequestTiming, send func(context.Context, *RequestTiming) (json.RawMessage, error)) (json.RawMessage, error) {
	g := &c.guard
	g.mu.Lock()
	if g.flights == nil {
		g.flights = make(map[string]*flight)
	}
	f := g.flights[key]
	if f == nil {
		fctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		if dl, ok := ctx.Deadline(); ok {
			var cancelDL context.CancelFunc
			fctx, cancelDL = context.WithDeadline(fctx, dl)
			stop := cancel
			cancel = func() { cancelDL(); stop() }
		}
		f = &flight{done: make(chan struct{}), cancel: cancel}
		g.flights[key] = f
		go func() {
			f.data, f.err = send(fctx, &f.timing)
			g.mu.Lock()
			if g.flights[key] == f {
				delete(g.flights, key)
			}
			g.mu.Unlock()
			cancel()
			close(f.done)
		}()
	}
	f.waiters++
	g.mu.Unlock()
	select {
	case <-f.done:
		*timing = f.timing
		return f.data, f.err
	case <-ctx.Done():
		g.mu.Lock()
		f.waiters--
		last := f.waiters == 0
		if last && g.flights[key] == f {
			// A call that arrives now sends afresh instead of joining a
			// request that is being cancelled.
			delete(g.flights, key)
		}
		g.mu.Unlock()
		if last {
			f.cancel()
		}
		return nil, contextError(ctx)
	}
}
