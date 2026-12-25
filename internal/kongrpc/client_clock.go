package kongrpc

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// The request clock. A request's budget is the time until its reply starts,
// set by its method's entry in the table and by nothing else: the client
// honours the cancel of the caller's context and ignores its deadline, so no
// caller can quietly shorten a method's limit. A reply that has started is
// never cut off for taking long; it fails only when no byte of it arrives
// for kongproto.ReplyStallAfter its road's round trip.

var (
	errBudgetPassed = errors.New("no reply within the budget")
	errReplyStalled = errors.New("the reply stopped arriving")
)

// requestClock runs one request's clock. Its context ends when the caller
// cancels, when the budget passes before a reply starts, when a started
// reply stalls, or when the client closes.
type requestClock struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	stop   []func() bool
	// budget is the request's budget; until is when it ends (zero for none).
	budget time.Duration
	until  time.Time

	// stall is how long a started reply may go without a byte, asked again
	// at most once a second so it follows the road's round trip. Nil lets a
	// reply be silent for as long as its road lives.
	stall func() time.Duration

	mu    sync.Mutex
	timer *time.Timer
	// replying is set while a reply is arriving: the timer then counts the
	// time since its last byte.
	replying bool
	// stallNow is the stall time last asked for, and askedAt when.
	stallNow time.Duration
	askedAt  time.Time
	// opening is when the exchange under way asked for its stream, and
	// streamWait how long it took to get it; opening is zero once it has it.
	opening    time.Time
	streamWait time.Duration
	// arrived counts the bytes of the reply.
	arrived int64
}

type clockKey struct{}

// openingStream notes that an exchange asks for its stream now, and returns
// the context to ask with: the dial finds the clock in it.
func (k *requestClock) openingStream(ctx context.Context) context.Context {
	k.mu.Lock()
	k.opening, k.streamWait = time.Now(), 0
	k.mu.Unlock()
	return context.WithValue(ctx, clockKey{}, k)
}

// streamOpened notes that the exchange dialing under ctx has its stream.
func streamOpened(ctx context.Context) {
	k, _ := ctx.Value(clockKey{}).(*requestClock)
	if k == nil {
		return
	}
	k.mu.Lock()
	if !k.opening.IsZero() {
		k.streamWait, k.opening = time.Since(k.opening), time.Time{}
	}
	k.mu.Unlock()
}

// waitedForStream is how long the exchange waited for its stream, and
// whether it got one.
func (k *requestClock) waitedForStream() (time.Duration, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.opening.IsZero() {
		return time.Since(k.opening), false
	}
	return k.streamWait, true
}

// noStreamError is the failure of a request whose budget passed before it had
// a stream. The other device never saw it, so it says nothing about that
// device.
type noStreamError struct{ *kongproto.APIError }

func (e noStreamError) Unwrap() error { return e.APIError }

// exchangeError maps a failed exchange on k to a transport error and notes in
// timing how long it waited for its stream.
func (k *requestClock) exchangeError(err error, timing *RequestTiming) error {
	wait, opened := k.waitedForStream()
	timing.StreamWait = wait
	err = transportError(k.ctx, err)
	if apiErr, ok := kongproto.AsAPIError(err); ok && !opened && apiErr.Code == kongproto.ErrCodeDeadlineExceeded {
		return noStreamError{kongproto.ErrDeadlineExceeded("no stream was free on the link within the budget")}
	}
	return err
}

// newClock starts the clock of a request with budget (zero for none), for a
// caller whose context is parent.
func (c *Client) newClock(parent context.Context, budget time.Duration, node string) *requestClock {
	return newRequestClock(parent, budget, func() time.Duration { return c.stallFor(node) }, c.life)
}

// methodClock is newClock for a request for spec.
func (c *Client) methodClock(parent context.Context, spec kongproto.MethodSpec, budget time.Duration, node string) *requestClock {
	k := c.newClock(parent, budget, node)
	if spec.Quiet {
		k.stall = nil
	}
	return k
}

// stallFor is how long a started reply from node may go without a byte: the
// time its road's round trip allows.
func (c *Client) stallFor(node string) time.Duration {
	if c.testStall > 0 {
		return c.testStall
	}
	_, rttMs := c.requestRoad(node)
	return kongproto.ReplyStallAfter(time.Duration(rttMs) * time.Millisecond)
}

func newRequestClock(parent context.Context, budget time.Duration, stall func() time.Duration, life context.Context) *requestClock {
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(parent))
	k := &requestClock{ctx: ctx, cancel: cancel, budget: budget, stall: stall}
	k.stop = append(k.stop, context.AfterFunc(parent, func() {
		if !errors.Is(parent.Err(), context.DeadlineExceeded) {
			cancel(context.Canceled)
		}
	}))
	if life != nil {
		k.stop = append(k.stop, context.AfterFunc(life, func() { cancel(errClientClosed()) }))
	}
	if budget > 0 {
		k.until = time.Now().Add(budget)
		k.timer = time.AfterFunc(budget, func() { cancel(errBudgetPassed) })
	}
	return k
}

// remaining is the budget left until a reply must start; zero without one.
func (k *requestClock) remaining() time.Duration {
	if k.until.IsZero() {
		return 0
	}
	return max(time.Until(k.until), time.Millisecond)
}

// replyStarted stops the budget: from now on the request fails only when
// the reply goes its stall time without a byte.
func (k *requestClock) replyStarted() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.timer != nil {
		k.timer.Stop()
	}
	if k.stall == nil {
		return
	}
	k.replying = true
	k.timer = time.AfterFunc(k.stallTime(), func() { k.cancel(errReplyStalled) })
}

// stallTime is how long the reply may go without a byte now. The caller
// holds k.mu.
func (k *requestClock) stallTime() time.Duration {
	if now := time.Now(); k.askedAt.IsZero() || now.Sub(k.askedAt) >= time.Second {
		k.stallNow, k.askedAt = k.stall(), now
	}
	return k.stallNow
}

// progress notes n more bytes of the reply.
func (k *requestClock) progress(n int) {
	k.mu.Lock()
	k.arrived += int64(n)
	if k.replying {
		k.timer.Reset(k.stallTime())
	}
	k.mu.Unlock()
}

// mayRest ends the watch over a reply that goes on for as long as its road
// lives: from here on it may be silent.
func (k *requestClock) mayRest() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.timer != nil {
		k.timer.Stop()
	}
	k.replying = false
}

// received is how many bytes of the reply have arrived.
func (k *requestClock) received() int64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.arrived
}

// again prepares the clock for the request's one retry and reports whether
// any budget is left for it.
func (k *requestClock) again() bool {
	if k.ctx.Err() != nil {
		return false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.replying {
		k.timer.Stop()
		k.replying = false
		if k.until.IsZero() {
			k.timer = nil
			return true
		}
		left := time.Until(k.until)
		if left <= 0 {
			return false
		}
		k.timer = time.AfterFunc(left, func() { k.cancel(errBudgetPassed) })
	}
	return true
}

// end stops the clock and releases its context.
func (k *requestClock) end() {
	k.mu.Lock()
	if k.timer != nil {
		k.timer.Stop()
	}
	k.mu.Unlock()
	for _, stop := range k.stop {
		stop()
	}
	k.cancel(context.Canceled)
}

// body wraps a reply body so each byte read restarts the stall timer.
func (k *requestClock) body(rc io.ReadCloser) io.ReadCloser {
	return &clockedBody{ReadCloser: rc, k: k}
}

type clockedBody struct {
	io.ReadCloser
	k *requestClock
}

// replyReadBytes is the most one read of a reply asks for. Go's reader of a
// chunked reply returns only once the buffer it was given is full, so on a
// slow road a large one hides the bytes that arrive meanwhile from the clock
// and from the next hop. A road that carries a reply at 300 bytes a second
// fills this one within ReplyStallTimeout.
const replyReadBytes = 4 << 10

func (b *clockedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p[:min(len(p), replyReadBytes)])
	if n > 0 {
		b.k.progress(n)
	}
	return n, err
}

// cancelOnly returns a context that ends with parent's cancel but not with
// its deadline.
func cancelOnly(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	stop := context.AfterFunc(parent, func() {
		if !errors.Is(parent.Err(), context.DeadlineExceeded) {
			cancel()
		}
	})
	return ctx, func() { stop(); cancel() }
}
