package kongrpc

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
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

// roadLink is the link of a breaker test client: the client still dials
// through CustomDial, while the link says whether it is up and which road it
// travels.
type roadLink struct {
	road atomic.Uint64
	down atomic.Bool
}

func newRoadLink() *roadLink {
	l := &roadLink{}
	l.road.Store(1)
	return l
}

func (l *roadLink) OpenStream(context.Context, kongproto.Lane) (meshconn.Stream, error) {
	return nil, meshconn.ErrLinkDown
}
func (l *roadLink) AcceptStream(context.Context) (meshconn.Stream, error) {
	return nil, meshconn.ErrLinkDown
}
func (l *roadLink) SendDatagram([]byte) error                    { return meshconn.ErrLinkDown }
func (l *roadLink) ReadDatagram(context.Context) ([]byte, error) { return nil, meshconn.ErrLinkDown }
func (l *roadLink) MaxDatagramSize() int                         { return 0 }
func (l *roadLink) Peer() string                                 { return "dev1" }
func (l *roadLink) Kind() string                                 { return "quic" }
func (l *roadLink) Road() uint64                                 { return l.road.Load() }
func (l *roadLink) Done() <-chan struct{}                        { return make(chan struct{}) }
func (l *roadLink) Close() error                                 { return nil }
func (l *roadLink) State() meshconn.LinkState {
	if l.down.Load() {
		return meshconn.LinkDown
	}
	return meshconn.LinkUp
}

// newLinkGuardTestClient returns a client whose requests reach handler and
// which crosses the network on link, so its calls to the device it
// connects to have a breaker.
func newLinkGuardTestClient(t *testing.T, handler http.Handler, link meshconn.Link, opts ClientOptions) *Client {
	t.Helper()
	opts.Link = link
	return newGuardTestClient(t, handler, opts)
}

func isPaused(err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && apiErr.Code == kongproto.ErrCodeOverloaded && apiErr.RetryAfterMs > 0
}

func TestBreakerOpensTrialsAndDoubles(t *testing.T) {
	var requests atomic.Int32
	var healthy atomic.Bool
	var pauses []PauseRecord
	var floods []FloodRecord
	var recMu sync.Mutex
	c := newLinkGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if healthy.Load() {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		writeAPIErr(w, kongproto.NewAPIError(kongproto.ErrCodeInternal, http.StatusInternalServerError, "boom"))
	}), newRoadLink(), ClientOptions{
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
	call := func() error { return c.Call(ctx, guardInteractiveMethod, nil, nil) }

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
		if err := call(); !isPaused(err) {
			t.Fatalf("call to an open breaker: %v, want overloaded", err)
		}
	}
	if requests.Load() != breakerFailures {
		t.Fatal("an open breaker let calls through")
	}
	// One pause, naming the feature, the failure and how long; the 200
	// refusals that followed raise one flood alarm.
	recMu.Lock()
	if len(pauses) != 1 || pauses[0].Feature != "test.breaker" || pauses[0].Node != "" || pauses[0].Method != guardInteractiveMethod ||
		pauses[0].Cause != kongproto.ErrCodeInternal || pauses[0].For != breakerOpenMin {
		t.Fatalf("pauses = %+v, want one for test.breaker after internal errors", pauses)
	}
	if e := pauses[0].Entry("dev1"); e.Event != "paused" || e.Device != "dev1" || e.Reason != kongproto.ErrCodeInternal || e.PausedMs != breakerOpenMin.Milliseconds() {
		t.Fatalf("pause entry %+v", e)
	}
	if len(floods) != 1 || floods[0].Rejected != floodRejects+1 {
		t.Fatalf("floods = %+v, want one after %d refusals", floods, floodRejects+1)
	}
	recMu.Unlock()

	// After each window one trial goes through; while it fails, the
	// breaker opens again for twice as long, up to breakerOpenMax.
	open := breakerOpenMin
	for _, want := range []time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second, 30 * time.Second} {
		clock.Add(open - time.Millisecond)
		if err := call(); !isPaused(err) {
			t.Fatalf("call before the %v window ended: %v, want paused", open, err)
		}
		clock.Add(time.Millisecond)
		sent := requests.Load()
		if err := call(); err == nil || isPaused(err) || requests.Load() != sent+1 {
			t.Fatalf("trial after %v: %v, want a sent call that fails", open, err)
		}
		recMu.Lock()
		got := pauses[len(pauses)-1].For
		recMu.Unlock()
		if got != want {
			t.Fatalf("after a failed trial the breaker opened for %v, want %v", got, want)
		}
		open = want
	}
	clock.Add(open)
	healthy.Store(true)
	if err := call(); err != nil {
		t.Fatalf("trial after the last window: %v", err)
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
	c := newLinkGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if requests.Load()%2 == 0 {
			// The device answered, even if only to say the next hop broke.
			writeAPIErr(w, kongproto.ErrLinkLost("the next hop broke"))
			return
		}
		writeAPIErr(w, kongproto.NewAPIError(kongproto.ErrCodeNotFound, http.StatusNotFound, "no such thing"))
	}), newRoadLink(), ClientOptions{})
	for i := 0; i < 3*breakerFailures; i++ {
		_ = c.Call(context.Background(), guardInteractiveMethod, nil, nil)
	}
	if requests.Load() != 3*breakerFailures {
		t.Fatalf("method errors opened the breaker: %d requests of %d", requests.Load(), 3*breakerFailures)
	}
}

// A device that answers slowly, or whose replies stall, is never paused.
func TestBreakerNeverPausesASlowDevice(t *testing.T) {
	var requests atomic.Int32
	c := newLinkGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"part":`))
		w.(http.Flusher).Flush()
		if n%2 == 0 {
			// The reply stops arriving.
			<-r.Context().Done()
			return
		}
		// The reply takes longer than the budget, but keeps arriving.
		for i := 0; i < 4; i++ {
			time.Sleep(40 * time.Millisecond)
			_, _ = w.Write([]byte(` `))
			w.(http.Flusher).Flush()
		}
		_, _ = w.Write([]byte(`1}`))
	}), newRoadLink(), ClientOptions{})
	c.testBudget = map[string]time.Duration{guardInteractiveMethod: 100 * time.Millisecond}
	c.testStall = 100 * time.Millisecond
	var stalled, answered int
	for i := 0; i < 3*breakerFailures; i++ {
		err := c.Call(context.Background(), guardInteractiveMethod, nil, nil)
		switch apiErr, _ := kongproto.AsAPIError(err); {
		case err == nil:
			answered++
		case apiErr != nil && apiErr.Code == kongproto.ErrCodeStalled:
			stalled++
		default:
			t.Fatalf("call %d: %v, want a whole reply or a stall", i, err)
		}
	}
	if requests.Load() != 3*breakerFailures || stalled == 0 || answered == 0 {
		t.Fatalf("requests %d, stalled %d, answered %d: a slow device was paused", requests.Load(), stalled, answered)
	}
}

// A device that stops answering is paused within five calls, and calls the
// caller gave up on in between say nothing either way.
func TestBreakerPausesADeviceThatDoesNotAnswer(t *testing.T) {
	var requests atomic.Int32
	c := newLinkGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		<-r.Context().Done()
	}), newRoadLink(), ClientOptions{})
	c.testBudget = map[string]time.Duration{guardInteractiveMethod: 50 * time.Millisecond}
	for i := 0; i < breakerFailures; i++ {
		err := c.Call(context.Background(), guardInteractiveMethod, nil, nil)
		if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeDeadlineExceeded {
			t.Fatalf("call %d: %v, want no reply within the budget", i, err)
		}
		if i == 2 {
			ctx, cancel := context.WithCancel(context.Background())
			sent := requests.Load()
			go func() {
				waitUntil(t, func() bool { return requests.Load() > sent })
				cancel()
			}()
			if err := c.Call(ctx, guardInteractiveMethod, nil, nil); err == nil {
				t.Fatal("a cancelled call got an answer")
			}
		}
	}
	sent := requests.Load()
	if err := c.Call(context.Background(), guardInteractiveMethod, nil, nil); !isPaused(err) {
		t.Fatalf("call after %d unanswered: %v, want paused", breakerFailures, err)
	}
	if requests.Load() != sent {
		t.Fatal("a paused call was sent")
	}
}

// A request that never got a stream never reached the device: it is journaled
// with the wait, and pauses nothing.
func TestBreakerIgnoresCallsThatGotNoStream(t *testing.T) {
	var mu sync.Mutex
	var got []RequestRecord
	c := &Client{opts: ClientOptions{
		Link: newRoadLink(),
		CustomDial: func(ctx context.Context) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		OnRequest: func(r RequestRecord) {
			mu.Lock()
			got = append(got, r)
			mu.Unlock()
		},
	}}
	c.testBudget = map[string]time.Duration{guardInteractiveMethod: 30 * time.Millisecond}
	for i := range 2 * breakerFailures {
		err := c.Call(context.Background(), guardInteractiveMethod, nil, nil)
		apiErr, ok := kongproto.AsAPIError(err)
		if !ok || apiErr.Code != kongproto.ErrCodeDeadlineExceeded {
			t.Fatalf("call %d: %v, want the budget to pass", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2*breakerFailures {
		t.Fatalf("%d requests journaled, want %d", len(got), 2*breakerFailures)
	}
	if e := got[0].Entry("dev1"); e.StreamWaitMs < 20 || e.ReplyStartMs != 0 {
		t.Fatalf("journal entry %+v, want the wait for a stream", e)
	}
}

// When the link comes up again or takes another road, its breakers close at
// once; a call that timed out while the link was down never counts.
func TestBreakerClosesWhenTheLinkTakesAnotherRoad(t *testing.T) {
	var requests atomic.Int32
	var healthy atomic.Bool
	link := newRoadLink()
	c := newLinkGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if healthy.Load() {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		writeAPIErr(w, kongproto.ErrOverloaded("busy", time.Second))
	}), link, ClientOptions{})
	call := func() error { return c.Call(context.Background(), guardInteractiveMethod, nil, nil) }
	for i := 0; i < breakerFailures; i++ {
		_ = call()
	}
	if err := call(); !isPaused(err) {
		t.Fatalf("call after %d overloaded replies: %v, want paused", breakerFailures, err)
	}
	link.road.Add(1)
	healthy.Store(true)
	if err := call(); err != nil {
		t.Fatalf("call after the link took another road: %v", err)
	}

	// Unanswered calls while the link is down are the road's failure.
	healthy.Store(false)
	slow := newLinkGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}), link, ClientOptions{})
	slow.testBudget = map[string]time.Duration{guardInteractiveMethod: 30 * time.Millisecond}
	link.down.Store(true)
	for i := 0; i < 2*breakerFailures; i++ {
		if err := slow.Call(context.Background(), guardInteractiveMethod, nil, nil); isPaused(err) {
			t.Fatalf("call %d paused while the link was down", i)
		}
	}
}

// Only the hop that crosses the network has a breaker: a client that reaches
// a device through its own server, or through the device it connects to,
// sends every call.
func TestBreakerOnlyOnTheHopThatCrossesTheNetwork(t *testing.T) {
	var requests atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		writeAPIErr(w, kongproto.NewAPIError(kongproto.ErrCodeInternal, http.StatusInternalServerError, "boom"))
	})
	local := newGuardTestClient(t, handler, ClientOptions{})
	through := newLinkGuardTestClient(t, handler, newRoadLink(), ClientOptions{})
	for _, c := range []*Client{local, through} {
		requests.Store(0)
		for i := 0; i < 3*breakerFailures; i++ {
			if err := c.CallNode(context.Background(), "dev2", guardInteractiveMethod, nil, nil); isPaused(err) {
				t.Fatalf("call %d to dev2 paused", i)
			}
		}
		if requests.Load() != 3*breakerFailures {
			t.Fatalf("requests = %d, want every call sent", requests.Load())
		}
	}
}

// A forwarding server's link counts the error replies it passes through.
func TestBreakerCountsForwardedErrorReplies(t *testing.T) {
	var requests atomic.Int32
	c := newLinkGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		writeAPIErr(w, kongproto.ErrOverloaded("busy", time.Second))
	}), newRoadLink(), ClientOptions{})
	for i := 0; i < breakerFailures; i++ {
		reply, err := c.Forward(context.Background(), guardInteractiveMethod, []byte(`{}`), "", false)
		if err != nil {
			t.Fatalf("forward %d: %v", i, err)
		}
		body, _ := io.ReadAll(reply.Body)
		_ = reply.Body.Close()
		if reply.Status != http.StatusServiceUnavailable || !strings.Contains(string(body), kongproto.ErrCodeOverloaded) {
			t.Fatalf("forward %d passed through %d %q", i, reply.Status, body)
		}
	}
	if _, err := c.Forward(context.Background(), guardInteractiveMethod, []byte(`{}`), "", false); !isPaused(err) {
		t.Fatalf("forward after %d overloaded replies: %v, want paused", breakerFailures, err)
	}
	if requests.Load() != breakerFailures {
		t.Fatalf("requests = %d, want %d", requests.Load(), breakerFailures)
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

// Only the retry of a request whose stream broke says when it was first sent:
// a receiver that answered restarting has not run it.
func TestRetryAfterABrokenStreamSaysWhenItWasFirstSent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		broken bool
	}{{"broken stream", true}, {"restarting", false}} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var ages []string
			c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				ages = append(ages, r.Header.Get(kongproto.HeaderFirstSentMs))
				first := len(ages) == 1
				mu.Unlock()
				switch {
				case first && tc.broken:
					time.Sleep(20 * time.Millisecond)
					if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
						_ = conn.Close()
					}
				case first:
					writeAPIErr(w, kongproto.NewAPIError(kongproto.ErrCodeRestarting, http.StatusServiceUnavailable, "restarting"))
				default:
					_, _ = w.Write([]byte(`{"ok":true}`))
				}
			}), ClientOptions{})
			if err := c.CallNode(context.Background(), "dev1", guardInteractiveMethod, nil, nil); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(ages) != 2 || ages[0] != "" {
				t.Fatalf("ages %q, want none on the first of two requests", ages)
			}
			if ms, _ := strconv.Atoi(ages[1]); tc.broken && ms < 20 || !tc.broken && ages[1] != "" {
				t.Fatalf("the retry said it was first sent %q ms ago", ages[1])
			}
		})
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
// 10,000 background calls per second produces at most 10 streams in 5 seconds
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
	// The flood lasts less than 5 s.
	if len(arrivals) == 0 || len(arrivals) > 10 {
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

// Calls in flight when the breaker opens neither stretch its window nor
// journal it again.
func TestBreakerOpensOnceForCallsInFlight(t *testing.T) {
	var pauses atomic.Int32
	c := newLinkGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}), newRoadLink(), ClientOptions{OnPause: func(PauseRecord) { pauses.Add(1) }})
	c.testBudget = map[string]time.Duration{guardInteractiveMethod: 100 * time.Millisecond}
	var wg sync.WaitGroup
	for i := 0; i < 3*breakerFailures; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.Call(context.Background(), guardInteractiveMethod, nil, nil)
		}()
	}
	wg.Wait()
	if n := pauses.Load(); n != 1 {
		t.Fatalf("%d calls in flight opened the breaker %d times, want once", 3*breakerFailures, n)
	}
}
