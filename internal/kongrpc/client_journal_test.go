package kongrpc

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/testrpc"
)

// TestOnRequestRecordsStallsOnly checks which requests reach the request
// journal: one the device never answered in time and one that took more
// than half its deadline, but not a quick answer, even a quick error.
func TestOnRequestRecordsStallsOnly(t *testing.T) {
	fake := &testrpc.Server{Handle: func(req testrpc.Request) (any, *kongproto.APIError) {
		switch req.NodeID {
		case "missing":
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "no such thing")
		case "slow":
			time.Sleep(600 * time.Millisecond)
		case "stalled":
			time.Sleep(800 * time.Millisecond)
		}
		return map[string]any{}, nil
	}}
	var mu sync.Mutex
	var got []RequestRecord
	c := newGuardTestClient(t, fake, ClientOptions{OnRequest: func(r RequestRecord) {
		mu.Lock()
		got = append(got, r)
		mu.Unlock()
	}})
	call := func(node string, budget time.Duration) error {
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		return c.CallNode(ctx, node, guardSharedMethod, nil, nil)
	}
	if err := call("fast", 5*time.Second); err != nil {
		t.Fatalf("fast: %v", err)
	}
	if err := call("missing", 5*time.Second); err == nil {
		t.Fatal("missing: no error")
	}
	if err := call("slow", time.Second); err != nil {
		t.Fatalf("slow: %v", err)
	}
	if err := call("stalled", 300*time.Millisecond); err == nil {
		t.Fatal("stalled: no error")
	}
	// A bulk transfer takes as long as it needs.
	bulkCtx, bulkCancel := context.WithTimeout(context.Background(), time.Second)
	defer bulkCancel()
	if err := c.CallNode(bulkCtx, "slow", "agent.session.wire_trace", nil, nil); err != nil {
		t.Fatalf("bulk: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("recorded %d requests, want the slow and the stalled one: %+v", len(got), got)
	}
	slow, stalled := got[0], got[1]
	if slow.Node != "slow" || slow.Outcome != "ok" || slow.Method != guardSharedMethod || slow.Lane != kongproto.LaneNormal ||
		slow.Took < 500*time.Millisecond || slow.Deadline <= 0 || slow.Deadline > time.Second {
		t.Fatalf("slow request recorded as %+v", slow)
	}
	if stalled.Node != "stalled" || stalled.Outcome != kongproto.ErrCodeDeadlineExceeded || stalled.Took < 250*time.Millisecond {
		t.Fatalf("stalled request recorded as %+v", stalled)
	}
	// Where the time went: the slow reply started late and carried "{}";
	// the stalled one never started.
	if tm := slow.Timing; tm.ReplyStart < 500*time.Millisecond || tm.ReplyBytes != 2 || tm.Queued > 100*time.Millisecond {
		t.Fatalf("slow request timing %+v", tm)
	}
	if tm := stalled.Timing; tm.ReplyStart != 0 || tm.ReplyBytes != 0 {
		t.Fatalf("stalled request timing %+v", tm)
	}
	e := stalled.Entry("device-key")
	if e.Device != "stalled" || e.Lane != "normal" || e.Outcome != kongproto.ErrCodeDeadlineExceeded || e.DeadlineMs <= 0 || e.DeadlineMs > 300 {
		t.Fatalf("journal entry %+v", e)
	}
	if e := slow.Entry("device-key"); e.Device != "slow" {
		t.Fatalf("a node's request names the node: %+v", e)
	}
	if e := (RequestRecord{Method: "m"}).Entry("device-key"); e.Device != "device-key" {
		t.Fatalf("a request to the server names the device: %+v", e)
	}
}

// TestForwardRecordsSlowReplyBody checks that a forwarded request is timed
// until its reply has been read: a reply whose headers come at once but whose
// body takes most of the deadline is journaled as slow.
func TestForwardRecordsSlowReplyBody(t *testing.T) {
	var mu sync.Mutex
	var got []RequestRecord
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(kongproto.HeaderHandlerMs, "42")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(600 * time.Millisecond)
		_, _ = w.Write([]byte(`{}`))
	}), ClientOptions{OnRequest: func(r RequestRecord) {
		mu.Lock()
		got = append(got, r)
		mu.Unlock()
	}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	reply, err := c.Forward(ctx, guardSharedMethod, []byte(`{}`), false, "")
	if err != nil {
		t.Fatalf("forward: %v", err)
	}
	mu.Lock()
	early := len(got)
	mu.Unlock()
	if early != 0 {
		t.Fatal("recorded before the reply was read")
	}
	if _, err := io.ReadAll(reply.Body); err != nil {
		t.Fatalf("read reply: %v", err)
	}
	_ = reply.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].Outcome != "ok" || got[0].Took < 500*time.Millisecond {
		t.Fatalf("slow reply recorded as %+v", got)
	}
	// The reply started at once; the handler's own time and the bytes read
	// are noted, and the handler time is passed on to the forwarder.
	if tm := got[0].Timing; tm.ReplyStart <= 0 || tm.ReplyStart > 400*time.Millisecond || tm.Handler != 42*time.Millisecond || tm.ReplyBytes != 2 {
		t.Fatalf("forwarded reply timing %+v", tm)
	}
	if reply.Header.Get(kongproto.HeaderHandlerMs) != "42" {
		t.Fatalf("forwarded reply headers %v lack the handler time", reply.Header)
	}
}
