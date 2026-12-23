package kongrpc

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"strings"
)

// The client owns every limit on what it puts on the wire: the lane limits
// of each device it reaches, one breaker per method of the device across its
// link, sharing of identical in-flight calls, the flood alarm, and the one
// retry.

const (
	// breakerFailures calls in a row that one device did not answer, for one
	// method, open its breaker.
	breakerFailures = 5
	// An open breaker stays open breakerOpenMin, doubling up to
	// breakerOpenMax while its trial calls keep going unanswered.
	breakerOpenMin = 5 * time.Second
	breakerOpenMax = 30 * time.Second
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
// refused for a while after the device left several unanswered.
type PauseRecord struct {
	At     time.Time
	Node   string // "" is the server the client connects to
	Method string
	// Feature is the calling feature of the last unanswered call.
	Feature string
	// For is how long calls are refused.
	For time.Duration
	// Cause is the error code of the call that opened the breaker.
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
	// failures counts the calls in a row the device did not answer.
	failures int
	openFor  time.Duration
	until    time.Time
	trial    bool
	// road is the road of the link these calls went on (meshconn.Link.Road):
	// a breaker belongs to one road and closes when the link takes another.
	road uint64
}

// outcome is what one call says about the device behind its breaker.
type outcome uint8

const (
	// outcomeUnknown says nothing about the device: the caller cancelled,
	// the link lost its road or was down, or the device is restarting.
	outcomeUnknown outcome = iota
	// outcomeAnswered: the device answered, however slowly, even with an
	// error of its method or a reply that later stalled.
	outcomeAnswered
	// outcomeUnanswered: no reply started within the budget, or the device
	// replied that it is overloaded or failed internally.
	outcomeUnanswered
)

// judge reads a call's result for the breaker. replied is set when err is
// the device's own error reply rather than a failure of this hop.
func judge(err error, replied bool) outcome {
	if err == nil {
		return outcomeAnswered
	}
	apiErr, ok := kongproto.AsAPIError(err)
	if !ok || errors.As(err, new(noStreamError)) {
		return outcomeUnknown
	}
	if replied {
		switch apiErr.Code {
		case kongproto.ErrCodeOverloaded, kongproto.ErrCodeInternal:
			return outcomeUnanswered
		case kongproto.ErrCodeRestarting:
			return outcomeUnknown
		}
		return outcomeAnswered
	}
	switch apiErr.Code {
	case kongproto.ErrCodeDeadlineExceeded:
		return outcomeUnanswered
	case kongproto.ErrCodeStalled:
		return outcomeAnswered
	}
	return outcomeUnknown
}

// breakerRoad reports whether calls to node have a breaker on this client,
// and the road its link travels now. A breaker sits only on the hop that
// crosses the network: this client's own link to the device it connects
// to. Calls it sends through that device to another one have their breaker
// there, so one device's silence never pauses them twice.
func (c *Client) breakerRoad(node string) (bool, uint64) {
	if node != "" || !c.usesLink() {
		return false, 0
	}
	if l := c.currentLink(); l != nil {
		return true, l.Road()
	}
	return true, 0
}

// linkUp reports whether the client's link is up.
func (c *Client) linkUp() bool {
	l := c.currentLink()
	return l != nil && l.State() == meshconn.LinkUp
}

type floodWatch struct {
	start    time.Time
	last     time.Time
	rejected int
	raised   bool
}

// admit checks the breaker of node and method, then takes a slot in the
// method's lane on node, waiting in the lane's short queue when it is full.
// The returned function frees the slot and reports the call's result: its
// error, and whether that error is the device's own reply.
func (c *Client) admit(ctx context.Context, node string, spec kongproto.MethodSpec) (done func(err error, replied bool), err error) {
	g := &c.guard
	key := guardKey{node, spec.Name}
	guarded, road := c.breakerRoad(node)
	now := g.clock()
	g.mu.Lock()
	if g.breakers == nil {
		g.gates = make(map[string]*kongproto.LaneGate)
		g.breakers = make(map[guardKey]*breaker)
		g.floods = make(map[guardKey]*floodWatch)
	}
	b := g.breakers[key]
	if b != nil && b.road != road {
		// The link came up again or took another road: what went
		// unanswered before says nothing about the road it travels now.
		delete(g.breakers, key)
		b = nil
	}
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
			paused := kongproto.ErrOverloaded("calls to this device are paused: it left several unanswered", wait)
			paused.Paused = true
			return nil, paused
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
	return func(callErr error, replied bool) {
		release()
		if !guarded {
			return
		}
		o := judge(callErr, replied)
		if o == outcomeUnanswered {
			if _, now := c.breakerRoad(node); now != road || !c.linkUp() {
				// The link was down or moved while the call waited: the
				// road failed, not the device.
				o = outcomeUnknown
			}
		}
		c.recordOutcome(ctx, key, road, trial, o, callErr)
	}, nil
}

// recordOutcome feeds the outcome of a call on road to its breaker; trial is
// set for the one call an open breaker let through after its window.
func (c *Client) recordOutcome(ctx context.Context, key guardKey, road uint64, trial bool, o outcome, err error) {
	g := &c.guard
	g.mu.Lock()
	b := g.breakers[key]
	if b != nil && b.road != road {
		// A call that set out before the link took another road.
		g.mu.Unlock()
		return
	}
	switch o {
	case outcomeAnswered:
		if b != nil {
			delete(g.breakers, key)
		}
		g.mu.Unlock()
		return
	case outcomeUnknown:
		if trial && b != nil {
			// The trial told nothing; the next call is the trial.
			b.trial = false
		}
		g.mu.Unlock()
		return
	}
	if b == nil {
		b = &breaker{road: road}
		g.breakers[key] = b
	}
	if b.openFor > 0 && !trial {
		// A call that set out before the breaker opened: once open, only
		// its trial decides.
		g.mu.Unlock()
		return
	}
	b.failures++
	var rec *PauseRecord
	if trial || b.failures >= breakerFailures {
		if trial {
			b.openFor = min(b.openFor*2, breakerOpenMax)
		} else {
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
		// The call runs on its own clock and ends early only when every
		// caller waiting for it has left.
		fctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
