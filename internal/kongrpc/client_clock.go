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
// for kongproto.ReplyStallTimeout.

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

	// stall is how long a started reply may go without a byte.
	stall time.Duration

	mu    sync.Mutex
	timer *time.Timer
	// replying is set while a reply is arriving: the timer then counts the
	// time since its last byte.
	replying bool
}

// newClock starts the clock of a request with budget (zero for none), for a
// caller whose context is parent.
func (c *Client) newClock(parent context.Context, budget time.Duration) *requestClock {
	stall := kongproto.ReplyStallTimeout
	if c.testStall > 0 {
		stall = c.testStall
	}
	return newRequestClock(parent, budget, stall, c.life)
}

func newRequestClock(parent context.Context, budget, stall time.Duration, life context.Context) *requestClock {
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
	k.replying = true
	k.timer = time.AfterFunc(k.stall, func() { k.cancel(errReplyStalled) })
}

// progress notes a byte of the reply.
func (k *requestClock) progress() {
	k.mu.Lock()
	if k.replying {
		k.timer.Reset(k.stall)
	}
	k.mu.Unlock()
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

func (b *clockedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.k.progress()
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
