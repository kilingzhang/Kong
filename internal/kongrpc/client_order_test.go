package kongrpc

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// Requests that change the same thing arrive in the order they were sent. One
// that takes long holds up those, and no others: a draft on its way to a slow
// computer once kept clicks, saves and drafts for every other one waiting.
func TestARequestWaitsOnlyForThoseThatChangeTheSame(t *testing.T) {
	release := make(chan struct{})
	arrived := make(chan string, 8)
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		what := r.Header.Get(kongproto.HeaderNode) + " " + rpcMethod(r)
		arrived <- what
		if what == "slow draft.put" {
			<-release
		}
		_, _ = w.Write([]byte(`{}`))
	}), ClientOptions{})
	next := func() string {
		select {
		case what := <-arrived:
			return what
		case <-time.After(5 * time.Second):
			t.Fatal("a request waits for one that has nothing to do with it")
			return ""
		}
	}
	done := make(chan error, 2)
	go func() { done <- c.CallNode(t.Context(), "slow", "draft.put", nil, nil) }()
	if got := next(); got != "slow draft.put" {
		t.Fatalf("first came %s", got)
	}
	go func() { done <- c.CallNode(t.Context(), "slow", "draft.delete", nil, nil) }()

	for _, other := range [][2]string{{"near", "draft.put"}, {"slow", "fs.mkdir"}, {"slow", "remotehost.window.focus"}, {"slow", "fs.git_action"}} {
		if err := c.CallNode(t.Context(), other[0], other[1], nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := next(); got != other[0]+" "+other[1] {
			t.Fatalf("%v: %s came first", other, got)
		}
	}
	close(release)
	if got := next(); got != "slow draft.delete" {
		t.Fatalf("after the draft came %s", got)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

// Waiting for its turn costs a request nothing of its own time, and one whose
// caller goes away leaves the line.
func TestTheBudgetOfARequestStartsWithItsTurn(t *testing.T) {
	first := make(chan struct{})
	release := make(chan struct{})
	budgets := make(chan int, 4)
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ms, _ := strconv.Atoi(r.Header.Get(kongproto.HeaderBudgetMs))
		budgets <- ms
		if rpcMethod(r) == "fs.write" {
			close(first)
			<-release
		}
		_, _ = w.Write([]byte(`{}`))
	}), ClientOptions{})
	c.testBudget = map[string]time.Duration{"fs.mkdir": 300 * time.Millisecond}
	done := make(chan error, 2)
	go func() { done <- c.CallNode(t.Context(), "dev1", "fs.write", nil, nil) }()
	<-first
	<-budgets
	go func() { done <- c.CallNode(t.Context(), "dev1", "fs.mkdir", nil, nil) }()

	ctx, leave := context.WithTimeout(t.Context(), time.Hour)
	time.AfterFunc(50*time.Millisecond, leave)
	err := c.CallNode(ctx, "dev1", "fs.rename", nil, nil)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeCancelled {
		t.Fatalf("a request whose caller left: %v", err)
	}

	time.Sleep(400 * time.Millisecond) // longer than fs.mkdir has
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if ms := <-budgets; ms < 200 || ms > 300 {
		t.Fatalf("the budget it arrived with is %d ms", ms)
	}
}
