package kongproto

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// Admission: the caller checks a link's lane limits before it opens a
// stream. A request over its lane's limit waits in a short queue, within its
// own deadline; when that queue is full it is answered overloaded at once.
// The receiver enforces the same limits, with a margin for the time between
// a caller admitting a request and it arriving, as a second defence.

// HeaderIdempotencyKey carries the key of a request that is not idempotent
// by itself. The receiver runs the first request with a key and answers a
// retry carrying the same key with that first result, for IdempotencyKeyTTL.
const HeaderIdempotencyKey = "Kong-Idempotency-Key"

// HeaderFirstSentMs says, on a retry after a broken stream, how many
// milliseconds ago the request was first sent. The receiver keeps the keys it
// has seen in memory, so one that started after that cannot tell whether the
// request already ran: it refuses a RefuseRetry method instead of running it again.
const HeaderFirstSentMs = "Kong-First-Sent-Ms"

// IdempotencyKeyTTL is how long a receiver remembers an idempotency key.
const IdempotencyKeyTTL = 10 * time.Minute

const (
	// LaneQueueDepth is how many requests may wait for one lane of one link;
	// beyond it a request is refused at once.
	LaneQueueDepth = 16
	// ReceiverLimitScale is the margin a receiver allows over the lane
	// limits.
	ReceiverLimitScale = 2
	// concurrencyRetryAfter is what an overloaded caller is told to wait
	// when a lane is full: a request in flight usually ends sooner.
	concurrencyRetryAfter = 250 * time.Millisecond
	// rateWindow is the time a lane's start rate counts over. A device that
	// comes back asks for a dozen small things at once, which go out
	// together; only a caller that keeps asking is slowed to the rate.
	rateWindow = 5 * time.Second
)

// ErrOverloaded is the APIError of a request refused by a lane limit or an
// open breaker. retryAfter is when the caller may try again.
func ErrOverloaded(msg string, retryAfter time.Duration) *APIError {
	return &APIError{
		Code: ErrCodeOverloaded, Status: http.StatusServiceUnavailable, Message: msg,
		RetryAfterMs: max(1, retryAfter.Milliseconds()),
	}
}

// LaneGate enforces the lane limits of one link: the requests in flight in
// each lane and, for a lane that has one, the rate at which they start.
// The zero value is ready to use.
type LaneGate struct {
	// Scale multiplies every limit; zero is 1.
	Scale int

	mu    sync.Mutex
	lanes map[Lane]*laneCount
}

type laneCount struct {
	inFlight int
	waiting  int
	// freed is closed, and replaced, whenever a request ends.
	freed chan struct{}
	// starts holds the start times of the latest requests, as many as may
	// start within rateWindow, the oldest at next.
	starts []time.Time
	next   int
	last   time.Time
}

func (g *LaneGate) laneLocked(lane Lane) (*laneCount, int) {
	scale := max(g.Scale, 1)
	p := lane.Policy()
	if g.lanes == nil {
		g.lanes = make(map[Lane]*laneCount)
	}
	c := g.lanes[lane]
	if c == nil {
		c = &laneCount{freed: make(chan struct{})}
		if p.NewPerSecond > 0 {
			c.starts = make([]time.Time, p.NewPerSecond*scale*int(rateWindow/time.Second))
		}
		g.lanes[lane] = c
	}
	return c, p.Concurrent * scale
}

// tryLocked takes a slot when the lane has one, or reports how long until
// one may free up.
func (g *LaneGate) tryLocked(c *laneCount, concurrent int, now time.Time) (release func(), retryAfter time.Duration) {
	if concurrent > 0 && c.inFlight >= concurrent {
		return nil, concurrencyRetryAfter
	}
	if len(c.starts) > 0 {
		if oldest := c.starts[c.next]; !oldest.IsZero() && now.Sub(oldest) < rateWindow {
			return nil, oldest.Add(rateWindow).Sub(now)
		}
		c.starts[c.next] = now
		c.next = (c.next + 1) % len(c.starts)
	}
	c.inFlight++
	c.last = now
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			c.inFlight--
			close(c.freed)
			c.freed = make(chan struct{})
			g.mu.Unlock()
		})
	}, 0
}

// Admit takes a slot in lane at now without waiting. When the lane is full
// it reports how long until a slot may free up instead.
func (g *LaneGate) Admit(lane Lane, now time.Time) (release func(), retryAfter time.Duration, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, concurrent := g.laneLocked(lane)
	release, retryAfter = g.tryLocked(c, concurrent, now)
	return release, retryAfter, release != nil
}

// Acquire takes a slot in lane, waiting for one within ctx when the lane is
// full and fewer than LaneQueueDepth requests already wait. A request that
// cannot wait is refused at once with overloaded.
func (g *LaneGate) Acquire(ctx context.Context, lane Lane) (release func(), err error) {
	g.mu.Lock()
	c, concurrent := g.laneLocked(lane)
	queued := false
	defer func() {
		if queued {
			c.waiting--
		}
		g.mu.Unlock()
	}()
	for {
		release, wait := g.tryLocked(c, concurrent, time.Now())
		if release != nil {
			return release, nil
		}
		if !queued {
			if c.waiting >= LaneQueueDepth {
				return nil, ErrOverloaded(lane.String()+" lane is full", wait)
			}
			c.waiting++
			queued = true
		}
		freed := c.freed
		g.mu.Unlock()
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			g.mu.Lock()
			return nil, ctx.Err()
		case <-freed:
		case <-t.C:
		}
		t.Stop()
		g.mu.Lock()
	}
}

// Idle reports whether nothing is in flight or waiting, and nothing started
// within the last rateWindow, so the gate holds no state worth keeping.
func (g *LaneGate) Idle(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.lanes {
		if c.inFlight > 0 || c.waiting > 0 || now.Sub(c.last) < rateWindow {
			return false
		}
	}
	return true
}
