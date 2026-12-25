//go:build !ios && !android

package kongd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestRPCAdmissionEnforcesLaneLimitsWithMargin(t *testing.T) {
	var a rpcAdmission
	spec := kongproto.MethodSpec{Name: "agent.session.mark_read", Lane: kongproto.LaneBackground}
	now := time.Unix(1000, 0)
	// What the caller lets through at once, times the margin.
	var caller kongproto.LaneGate
	limit := 0
	for {
		if _, _, ok := caller.Admit(spec.Lane, now); !ok {
			break
		}
		limit += kongproto.ReceiverLimitScale
	}
	for i := range limit {
		release, err, _ := a.admit("p2p://dev1", "", spec, now)
		if err != nil {
			t.Fatalf("request %d under the scaled limit refused: %v", i, err)
		}
		release()
	}
	_, err, logIt := a.admit("p2p://dev1", "", spec, now)
	if err == nil || err.Code != kongproto.ErrCodeOverloaded || err.RetryAfterMs <= 0 {
		t.Fatalf("request over the limit: %v, want overloaded with retry-after", err)
	}
	if !logIt {
		t.Fatal("the first refusal was not logged")
	}
	if _, _, logIt := a.admit("p2p://dev1", "", spec, now); logIt {
		t.Fatal("a second refusal within a minute was logged again")
	}
	// Another caller, or the same caller to another node, has its own limits.
	if _, err, _ := a.admit("p2p://dev2", "", spec, now); err != nil {
		t.Fatalf("another caller refused: %v", err)
	}
	if _, err, _ := a.admit("p2p://dev1", "node-b", spec, now); err != nil {
		t.Fatalf("the same caller to another node refused: %v", err)
	}
	later := now.Add(time.Duration(err.RetryAfterMs) * time.Millisecond)
	if _, err, _ := a.admit("p2p://dev1", "", spec, later); err != nil {
		t.Fatalf("request at the time it was told refused: %v", err)
	}
}

func TestRPCCallerKey(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if got := rpcCallerKey(kongproto.Principal{Transport: "link", RemoteAddr: "p2p://abc"}, r); got != "p2p://abc" {
		t.Fatalf("link caller key = %q", got)
	}
	r.Header.Set(kongproto.HeaderClient, "client-1")
	if got := rpcCallerKey(kongproto.Principal{Transport: "unix", RemoteAddr: "@"}, r); got != "unix\x00client-1" {
		t.Fatalf("local caller key = %q", got)
	}
}

func writeTo(w http.ResponseWriter) func(int, []byte) {
	return func(status int, body []byte) { kongrpc.WriteReply(w, nil, status, body) }
}

func TestReplyOnceAnswersARetryWithTheFirstResult(t *testing.T) {
	var a rpcAdmission
	var runs atomic.Int32
	reply := func() (int, []byte, bool) {
		n := runs.Add(1)
		return http.StatusOK, []byte(`{"run":` + string(rune('0'+n)) + `}`), true
	}
	first := httptest.NewRecorder()
	a.replyOnce(context.Background(), "dev1\x00key-1", reply, writeTo(first))
	retry := httptest.NewRecorder()
	a.replyOnce(context.Background(), "dev1\x00key-1", reply, writeTo(retry))
	if runs.Load() != 1 {
		t.Fatalf("request ran %d times, want once", runs.Load())
	}
	if retry.Code != http.StatusOK || retry.Body.String() != first.Body.String() {
		t.Fatalf("retry got %d %q, want the first reply %q", retry.Code, retry.Body.String(), first.Body.String())
	}
	// Another key runs again.
	a.replyOnce(context.Background(), "dev1\x00key-2", reply, writeTo(httptest.NewRecorder()))
	if runs.Load() != 2 {
		t.Fatal("a request with another key did not run")
	}
}

func TestReplyOnceRetryWaitsForTheFirst(t *testing.T) {
	var a rpcAdmission
	var runs atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{})
	reply := func() (int, []byte, bool) {
		if runs.Add(1) == 1 {
			close(started)
			<-release
		}
		return http.StatusOK, []byte(`{"ok":true}`), true
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.replyOnce(context.Background(), "k", reply, writeTo(httptest.NewRecorder()))
	}()
	<-started
	retry := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		a.replyOnce(context.Background(), "k", reply, writeTo(retry))
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("the retry answered before the first request finished")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-done
	wg.Wait()
	if runs.Load() != 1 || retry.Body.String() != `{"ok":true}` {
		t.Fatalf("runs=%d retry=%q, want one run and its reply", runs.Load(), retry.Body.String())
	}
}

func TestReplyOnceRerunsWhenTheFirstKeptNothing(t *testing.T) {
	var a rpcAdmission
	var runs atomic.Int32
	reply := func() (int, []byte, bool) {
		if runs.Add(1) == 1 {
			// The first request ended by its own cancel.
			return 499, []byte(`{"code":"cancelled"}`), false
		}
		return http.StatusOK, []byte(`{"ok":true}`), true
	}
	a.replyOnce(context.Background(), "k", reply, writeTo(httptest.NewRecorder()))
	retry := httptest.NewRecorder()
	a.replyOnce(context.Background(), "k", reply, writeTo(retry))
	if runs.Load() != 2 || retry.Code != http.StatusOK {
		t.Fatalf("runs=%d code=%d, want the retry to run the request", runs.Load(), retry.Code)
	}
}

func TestIdempotencyKeysExpireAndStayBounded(t *testing.T) {
	var k idempotencyKeys
	now := time.Unix(1000, 0)
	e, first := k.begin("a", now)
	if !first {
		t.Fatal("first begin is not first")
	}
	k.finish(e, http.StatusOK, []byte("x"))
	if _, first := k.begin("a", now.Add(time.Minute)); first {
		t.Fatal("key forgotten within its TTL")
	}
	if _, first := k.begin("a", now.Add(kongproto.IdempotencyKeyTTL+time.Second)); !first {
		t.Fatal("key kept past its TTL")
	}

	var big idempotencyKeys
	body := make([]byte, idempotencyMaxBytes/4)
	for i := 0; i < 8; i++ {
		e, _ := big.begin(string(rune('a'+i)), now)
		big.finish(e, http.StatusOK, body)
	}
	if big.bytes > idempotencyMaxBytes {
		t.Fatalf("kept %d bytes, over the %d cap", big.bytes, idempotencyMaxBytes)
	}
	if _, first := big.begin("a", now); !first {
		t.Fatal("the oldest reply was not dropped first")
	}
}
