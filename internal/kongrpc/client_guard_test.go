package kongrpc

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// Methods with the specs these tests need.
const (
	guardSharedMethod      = "agent.index.list"        // normal, idempotent, shared
	guardBackgroundMethod  = "agent.session.mark_read" // background, idempotent
	guardInteractiveMethod = "agent.request.respond"   // interactive, not idempotent
)

func TestGuardTestMethodSpecs(t *testing.T) {
	if s := methodSpec(guardSharedMethod); !s.Shared || !s.Idempotent {
		t.Fatalf("%s: %+v, want shared and idempotent", guardSharedMethod, s)
	}
	if s := methodSpec(guardBackgroundMethod); s.Lane != kongproto.LaneBackground || s.Shared || !s.Idempotent {
		t.Fatalf("%s: %+v, want background, idempotent, not shared", guardBackgroundMethod, s)
	}
	if s := methodSpec(guardInteractiveMethod); s.Lane != kongproto.LaneInteractive || s.Idempotent || s.Shared {
		t.Fatalf("%s: %+v, want interactive and not idempotent", guardInteractiveMethod, s)
	}
}

// newGuardTestClient returns a client whose requests reach handler.
func newGuardTestClient(t *testing.T, handler http.Handler, opts ClientOptions) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	opts.CustomDial = func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	return &Client{opts: opts}
}

func rpcMethod(r *http.Request) string {
	return strings.TrimPrefix(r.URL.Path, kongproto.RPCPathPrefix)
}

func writeAPIErr(w http.ResponseWriter, e *kongproto.APIError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(e)
}

func TestSharedCallsSendOneRequest(t *testing.T) {
	var requests atomic.Int32
	release := make(chan struct{})
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		<-release
		_, _ = w.Write([]byte(`{"n":7}`))
	}), ClientOptions{})

	const callers = 50
	var wg sync.WaitGroup
	results := make(chan int, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out struct{ N int }
			if err := c.Call(context.Background(), guardSharedMethod, map[string]any{"q": 1}, &out); err != nil {
				t.Errorf("shared call: %v", err)
			}
			results <- out.N
		}()
	}
	waitUntil(t, func() bool {
		c.guard.mu.Lock()
		defer c.guard.mu.Unlock()
		for _, f := range c.guard.flights {
			return f.waiters == callers
		}
		return false
	})
	close(release)
	wg.Wait()
	close(results)
	for n := range results {
		if n != 7 {
			t.Fatalf("a caller got %d, want the shared answer 7", n)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("%d identical calls sent %d requests, want 1", callers, got)
	}
	// Different arguments are a different call.
	requests.Store(0)
	if err := c.Call(context.Background(), guardSharedMethod, map[string]any{"q": 2}, nil); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 {
		t.Fatal("a call with other arguments did not send its own request")
	}
}

func TestSharedCallCancelledWhenEveryCallerLeaves(t *testing.T) {
	var requests atomic.Int32
	cancelled := make(chan struct{}, 4)
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			<-r.Context().Done()
			cancelled <- struct{}{}
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}), ClientOptions{})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Call(ctx, guardSharedMethod, nil, nil) }()
	waitUntil(t, func() bool { return requests.Load() == 1 })
	cancel()
	if err := <-done; err == nil {
		t.Fatal("a cancelled caller got an answer")
	}
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the shared request kept running after its only caller left")
	}
	// A call right after sends afresh instead of joining the cancelled one.
	if err := c.Call(context.Background(), guardSharedMethod, nil, nil); err != nil {
		t.Fatalf("call after the last caller left: %v", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want a fresh second request", requests.Load())
	}
}

// fakeClock is a settable clock for the breaker.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Add(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func TestBreakerOpensTrialsAndDoubles(t *testing.T) {
	var requests atomic.Int32
	var healthy atomic.Bool
	var pauses []PauseRecord
	var floods []FloodRecord
	var recMu sync.Mutex
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if healthy.Load() {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		writeAPIErr(w, kongproto.NewAPIError(kongproto.ErrCodeInternal, http.StatusInternalServerError, "boom"))
	}), ClientOptions{
		OnPause: func(rec PauseRecord) {
			recMu.Lock()
			pauses = append(pauses, rec)
			recMu.Unlock()
		},
		OnFlood: func(rec FloodRecord) {
			recMu.Lock()
			floods = append(floods, rec)
			recMu.Unlock()
		},
	})
	clock := &fakeClock{now: time.Unix(1000, 0)}
	c.guard.now = clock.Now
	ctx := WithFeature(context.Background(), "test.breaker")
	call := func() error { return c.CallNode(ctx, "dev1", guardInteractiveMethod, nil, nil) }

	for i := 0; i < breakerFailures; i++ {
		if err := call(); err == nil {
			t.Fatalf("failing call %d succeeded", i)
		}
	}
	if requests.Load() != breakerFailures {
		t.Fatalf("requests = %d, want %d", requests.Load(), breakerFailures)
	}
	// Open: refused locally with overloaded and a retry-after.
	for i := 0; i < 200; i++ {
		err := call()
		apiErr, ok := kongproto.AsAPIError(err)
		if !ok || apiErr.Code != kongproto.ErrCodeOverloaded || apiErr.RetryAfterMs <= 0 {
			t.Fatalf("call to an open breaker: %v, want overloaded", err)
		}
	}
	if requests.Load() != breakerFailures {
		t.Fatal("an open breaker let calls through")
	}
	// One pause, naming the feature, the failure and how long; the 200
	// refusals that followed raise one flood alarm.
	recMu.Lock()
	if len(pauses) != 1 || pauses[0].Feature != "test.breaker" || pauses[0].Node != "dev1" || pauses[0].Method != guardInteractiveMethod ||
		pauses[0].Cause != kongproto.ErrCodeInternal || pauses[0].For != breakerOpenMin {
		t.Fatalf("pauses = %+v, want one for test.breaker after internal errors", pauses)
	}
	if e := pauses[0].Entry("ignored"); e.Event != "paused" || e.Device != "dev1" || e.Reason != kongproto.ErrCodeInternal || e.PausedMs != breakerOpenMin.Milliseconds() {
		t.Fatalf("pause entry %+v", e)
	}
	if len(floods) != 1 || floods[0].Rejected != floodRejects+1 {
		t.Fatalf("floods = %+v, want one after %d refusals", floods, floodRejects+1)
	}
	recMu.Unlock()

	// After the window one trial goes through; it fails, so the breaker
	// opens again for twice as long.
	clock.Add(breakerOpenMin)
	if err := call(); err == nil {
		t.Fatal("failing trial succeeded")
	}
	recMu.Lock()
	if len(pauses) != 2 || pauses[1].For != 2*breakerOpenMin {
		t.Fatalf("pauses = %+v, want a second one for %v", pauses, 2*breakerOpenMin)
	}
	recMu.Unlock()
	if requests.Load() != breakerFailures+1 {
		t.Fatal("the trial call was not sent")
	}
	clock.Add(breakerOpenMin)
	if err := call(); err == nil || requests.Load() != breakerFailures+1 {
		t.Fatal("breaker did not double its open time after a failed trial")
	}
	clock.Add(breakerOpenMin)
	healthy.Store(true)
	if err := call(); err != nil {
		t.Fatalf("trial after the doubled window: %v", err)
	}
	// A successful trial closes it.
	for i := 0; i < 3; i++ {
		if err := call(); err != nil {
			t.Fatalf("call after the breaker closed: %v", err)
		}
	}
}

func TestBreakerIgnoresMethodErrors(t *testing.T) {
	var requests atomic.Int32
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		writeAPIErr(w, kongproto.NewAPIError(kongproto.ErrCodeNotFound, http.StatusNotFound, "no such thing"))
	}), ClientOptions{})
	for i := 0; i < 3*breakerFailures; i++ {
		_ = c.CallNode(context.Background(), "dev1", guardInteractiveMethod, nil, nil)
	}
	if requests.Load() != 3*breakerFailures {
		t.Fatalf("method errors opened the breaker: %d requests of %d", requests.Load(), 3*breakerFailures)
	}
}

func TestRetryOnceAfterLinkLossWithTheSameKey(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get(kongproto.HeaderIdempotencyKey))
		first := len(keys) == 1
		mu.Unlock()
		if first {
			// The stream breaks before any reply.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}), ClientOptions{})

	if err := c.CallNode(context.Background(), "dev1", guardInteractiveMethod, nil, nil); err != nil {
		t.Fatalf("call after one link loss: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 2 {
		t.Fatalf("requests = %d, want the first and one retry", len(keys))
	}
	if keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("idempotency keys %q, want one non-empty key on both", keys)
	}
}

func TestNoRetryAfterAnErrorReplyOrTwice(t *testing.T) {
	var requests atomic.Int32
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if rpcMethod(r) == guardBackgroundMethod {
			// The receiver answered: a reply, not a broken stream.
			writeAPIErr(w, kongproto.ErrLinkLost("the next hop broke"))
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}), ClientOptions{})

	if err := c.CallNode(context.Background(), "dev1", guardBackgroundMethod, nil, nil); err == nil {
		t.Fatal("an error reply succeeded")
	}
	if requests.Load() != 1 {
		t.Fatalf("an error reply was retried: %d requests", requests.Load())
	}
	requests.Store(0)
	err := c.CallNode(context.Background(), "dev1", guardInteractiveMethod, nil, nil)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeLinkLost {
		t.Fatalf("call over a link that keeps breaking: %v, want link_lost", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want exactly one retry", requests.Load())
	}
}

// TestBackgroundFloodInvariant is Group 4's invariant: a caller that issues
// 10,000 background calls per second produces at most 2 streams per second
// per device and one flood_detected record, while interactive latency stays
// within its target.
func TestBackgroundFloodInvariant(t *testing.T) {
	if testing.Short() {
		t.Skip("takes a few seconds")
	}
	var mu sync.Mutex
	var arrivals []time.Time
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rpcMethod(r) == guardBackgroundMethod {
			mu.Lock()
			arrivals = append(arrivals, time.Now())
			mu.Unlock()
		}
		_, _ = w.Write([]byte(`{}`))
	}), ClientOptions{})
	var floods atomic.Int32
	var floodRec atomic.Value
	c.opts.OnFlood = func(rec FloodRecord) {
		floods.Add(1)
		floodRec.Store(rec)
	}
	c.testBudget = map[string]time.Duration{guardBackgroundMethod: 1500 * time.Millisecond}

	const calls = 10000
	ctx := WithFeature(context.Background(), "test.flood")
	var wg sync.WaitGroup
	var refused atomic.Int32
	start := time.Now()
	for batch := 0; batch < 10; batch++ {
		for i := 0; i < calls/10; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := c.CallNode(ctx, "dev1", guardBackgroundMethod, nil, nil)
				if apiErr, ok := kongproto.AsAPIError(err); ok && apiErr.Code == kongproto.ErrCodeOverloaded {
					refused.Add(1)
				}
			}()
		}
		// Interactive calls stay fast in the middle of the flood.
		iStart := time.Now()
		if err := c.CallNode(context.Background(), "dev1", guardInteractiveMethod, nil, nil); err != nil {
			t.Fatalf("interactive call during the flood: %v", err)
		}
		if el := time.Since(iStart); el > 250*time.Millisecond {
			t.Fatalf("interactive call took %v during the flood", el)
		}
		time.Sleep(time.Until(start.Add(time.Duration(batch+1) * 100 * time.Millisecond)))
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	sort.Slice(arrivals, func(i, j int) bool { return arrivals[i].Before(arrivals[j]) })
	t.Logf("%d calls in %v: %d streams reached the device, %d refused, %d flood records",
		calls, time.Since(start).Round(time.Millisecond), len(arrivals), refused.Load(), floods.Load())
	// No more than 2 streams in any second: each arrival is at least a
	// second after the one two before it (less a little network jitter).
	for i := 2; i < len(arrivals); i++ {
		if gap := arrivals[i].Sub(arrivals[i-2]); gap < 950*time.Millisecond {
			t.Fatalf("3 background streams within %v", gap)
		}
	}
	if len(arrivals) == 0 || len(arrivals) > 6 {
		t.Fatalf("%d background streams reached the device in about 2.5s", len(arrivals))
	}
	if floods.Load() != 1 {
		t.Fatalf("flood records = %d, want 1", floods.Load())
	}
	rec := floodRec.Load().(FloodRecord)
	if rec.Feature != "test.flood" || rec.Node != "dev1" {
		t.Fatalf("flood record %+v", rec)
	}
	if refused.Load() < calls-100 {
		t.Fatalf("only %d of %d calls were refused", refused.Load(), calls)
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
