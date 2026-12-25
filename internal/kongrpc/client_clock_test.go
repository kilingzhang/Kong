package kongrpc

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// A caller's deadline does not shorten a method's budget: the call waits
// for the reply the method's budget allows.
func TestCallerDeadlineDoesNotShortenTheBudget(t *testing.T) {
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ms, err := strconv.Atoi(r.Header.Get(kongproto.HeaderBudgetMs)); err != nil || ms < 9_000 {
			t.Errorf("budget header %q, want the method's whole budget", r.Header.Get(kongproto.HeaderBudgetMs))
		}
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{}`))
	}), ClientOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.CallNode(ctx, "dev1", guardSharedMethod, nil, nil); err != nil {
		t.Fatalf("call with a short caller deadline: %v", err)
	}
	// Its cancel still ends the call at once.
	cctx, ccancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, ccancel)
	began := time.Now()
	err := c.CallNode(cctx, "dev1", guardInteractiveMethod, nil, nil)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeCancelled || time.Since(began) > 250*time.Millisecond {
		t.Fatalf("cancelled call: %v after %v", err, time.Since(began))
	}
}

// The budget runs until the reply starts: no reply in time fails with
// deadline_exceeded.
func TestBudgetEndsWhenNoReplyStarts(t *testing.T) {
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}), ClientOptions{})
	c.testBudget = map[string]time.Duration{guardSharedMethod: 200 * time.Millisecond}
	began := time.Now()
	err := c.CallNode(context.Background(), "dev1", guardSharedMethod, nil, nil)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeDeadlineExceeded {
		t.Fatalf("got %v, want deadline_exceeded", err)
	}
	if el := time.Since(began); el < 150*time.Millisecond || el > time.Second {
		t.Fatalf("failed after %v, want about the 200 ms budget", el)
	}
}

// slowBody writes a reply in pieces, gap apart, flushing each.
func slowBody(pieces int, gap time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, `{"s":"`)
		for i := 0; i < pieces; i++ {
			time.Sleep(gap)
			_, _ = io.WriteString(w, strings.Repeat("x", 1024))
			w.(http.Flusher).Flush()
		}
		_, _ = io.WriteString(w, `"}`)
	})
}

// A reply that has started is never cut off for taking long: one arriving
// over five times its budget, a piece at a time, arrives whole.
func TestStartedReplyIsNotCutAtTheBudget(t *testing.T) {
	c := newGuardTestClient(t, slowBody(10, 100*time.Millisecond), ClientOptions{})
	c.testBudget = map[string]time.Duration{guardSharedMethod: 200 * time.Millisecond}
	c.testStall = 400 * time.Millisecond
	var out struct{ S string }
	if err := c.CallNode(context.Background(), "dev1", guardSharedMethod, nil, &out); err != nil {
		t.Fatalf("slow reply: %v", err)
	}
	if len(out.S) != 10*1024 {
		t.Fatalf("reply has %d bytes of 10240", len(out.S))
	}
}

// dripBody writes a reply as one chunk whose bytes arrive a few at a time, the
// way a slow road delivers a reply its sender wrote in one go.
func dripBody(t *testing.T, size, piece int, gap time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n", size)
		body := `"` + strings.Repeat("x", size-2) + `"`
		for len(body) > 0 {
			n := min(piece, len(body))
			if _, err := io.WriteString(conn, body[:n]); err != nil {
				return
			}
			body = body[n:]
			time.Sleep(gap)
		}
		_, _ = io.WriteString(conn, "\r\n0\r\n\r\n")
	})
}

// A slow reply whose bytes keep arriving is alive, however large the buffer
// its reader fills: Go's reader of a chunked reply returns only once that
// buffer is full, so a large one hid the bytes from the clock and a slow road
// lost its downloads. A forwarded reply passes on what arrived, or the next
// hop would take it for dead.
func TestSlowReplyThatKeepsArrivingIsNotStalled(t *testing.T) {
	const size = 64 << 10
	c := newGuardTestClient(t, dripBody(t, size, 1<<10, 20*time.Millisecond), ClientOptions{})
	c.testStall = 250 * time.Millisecond
	t.Run("call", func(t *testing.T) {
		t.Parallel()
		var out string
		if err := c.CallNode(context.Background(), "dev1", guardSharedMethod, nil, &out); err != nil {
			t.Fatalf("slow reply: %v", err)
		}
		if len(out) != size-2 {
			t.Fatalf("reply has %d bytes of %d", len(out), size-2)
		}
	})
	t.Run("forward", func(t *testing.T) {
		t.Parallel()
		reply, err := c.Forward(context.Background(), guardSharedMethod, nil, "", false)
		if err != nil {
			t.Fatalf("forward: %v", err)
		}
		defer reply.Body.Close()
		buf := make([]byte, 32<<10)
		total, last := 0, time.Now()
		for {
			n, err := reply.Body.Read(buf)
			total += n
			if gap := time.Since(last); gap > c.testStall {
				t.Fatalf("nothing passed on for %v after %d bytes", gap, total)
			}
			last = time.Now()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("after %d bytes: %v", total, err)
			}
		}
		if total != size {
			t.Fatalf("forwarded %d bytes of %d", total, size)
		}
	})
}

// A started reply that stops arriving fails with stalled, at the stall time
// after its last byte; a forwarded one too.
func TestStoppedReplyFailsAsStalled(t *testing.T) {
	c := newGuardTestClient(t, slowBody(2, time.Second), ClientOptions{})
	c.testStall = 300 * time.Millisecond
	began := time.Now()
	err := c.CallNode(context.Background(), "dev1", guardSharedMethod, nil, nil)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeStalled {
		t.Fatalf("got %v, want stalled", err)
	}
	if el := time.Since(began); el < 250*time.Millisecond || el > 900*time.Millisecond {
		t.Fatalf("stalled after %v, want about 300 ms", el)
	}

	var got []RequestRecord
	c.opts.OnRequest = func(r RequestRecord) { got = append(got, r) }
	reply, err := c.Forward(context.Background(), guardSharedMethod, nil, "", false)
	if err != nil {
		t.Fatalf("forward: %v", err)
	}
	_, err = io.ReadAll(reply.Body)
	_ = reply.Body.Close()
	if err == nil {
		t.Fatal("a stalled forwarded reply read to the end")
	}
	if len(got) != 1 || got[0].Outcome != kongproto.ErrCodeStalled {
		t.Fatalf("forwarded stall journaled as %+v", got)
	}
}

// A forwarded request keeps the budget it arrived with: no reply in time
// fails with deadline_exceeded, but a reply that started is passed on until
// it ends, past that budget.
func TestForwardKeepsTheArrivingBudget(t *testing.T) {
	c := newGuardTestClient(t, slowBody(5, 100*time.Millisecond), ClientOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	reply, err := c.Forward(ctx, guardSharedMethod, nil, "", false)
	if err != nil {
		t.Fatalf("forward: %v", err)
	}
	data, err := io.ReadAll(reply.Body)
	_ = reply.Body.Close()
	if err != nil || len(data) != 5*1024+8 {
		t.Fatalf("forwarded reply: %d bytes, %v", len(data), err)
	}

	quiet := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}), ClientOptions{})
	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	_, err = quiet.Forward(ctx2, guardSharedMethod, nil, "", false)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeDeadlineExceeded {
		t.Fatalf("got %v, want deadline_exceeded", err)
	}
}

// A reply is allowed to go silent for longer on a slower road: the stall
// time a client asks for follows the round trip of the road to the node.
func TestStallTimeFollowsTheRoad(t *testing.T) {
	c := newGuardTestClient(t, slowBody(1, 0), ClientOptions{})
	if got := c.stallFor("dev1"); got != kongproto.ReplyStallTimeout {
		t.Fatalf("stall without a measured road = %v, want %v", got, kongproto.ReplyStallTimeout)
	}
	c.testStall = 123 * time.Millisecond
	if got := c.stallFor("dev1"); got != 123*time.Millisecond {
		t.Fatalf("test stall = %v, want 123ms", got)
	}
}
