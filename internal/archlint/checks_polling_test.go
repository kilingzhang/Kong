package archlint

import (
	"sort"
	"strings"
	"testing"
)

func TestPrivatePollingIsFlagged(t *testing.T) {
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"internal/kongrpc/client.go": `package kongrpc

type Client struct{}

func (c *Client) call(string) error       { return nil }
func (c *Client) GetStatus() error        { return c.call("server.status") }
func (c *Client) Close() error            { return c.call("session.close") }
func (c *Client) Subscribe(f func()) error { return nil }
`,
		"internal/ui/feature/poll.go": `package feature

import "time"

type client interface {
	Call(string) error
	GetStatus() error
	Close() error
}

type F struct{ c client }

// A loop that sleeps and calls: flagged.
func (f *F) pollSleep() {
	for {
		time.Sleep(time.Second)
		_ = f.c.Call("x.list")
	}
}

// A ticker loop through a sending kongrpc method: flagged.
func (f *F) pollTicker(t *time.Ticker) {
	for range t.C {
		_ = f.c.GetStatus()
	}
}

// A loop through a same-receiver helper that calls: flagged.
func (f *F) refresh() { _ = f.c.Call("x.list") }

func (f *F) pollHelper() {
	for i := 0; i < 5; i++ {
		f.refresh()
		<-time.After(time.Second)
	}
}

// A retry that reschedules itself through time.AfterFunc: flagged.
func (f *F) connect() {
	if f.c.Call("x.connect") != nil {
		time.AfterFunc(time.Second, func() { f.connect() })
	}
}

// A lifecycle call in a loop with a wait: not an RPC call, not flagged.
func (f *F) closeAll(cs []client) {
	for _, c := range cs {
		_ = c.Close()
		time.Sleep(time.Millisecond)
	}
}

// A loop that calls without waiting: not polling, not flagged.
func (f *F) fanOut(ids []string) {
	for _, id := range ids {
		_ = f.c.Call(id)
	}
}

// A one-shot debounce whose callback calls once: not flagged.
func (f *F) debounce() {
	time.AfterFunc(time.Second, func() { f.refresh() })
}

// A handler registered here may call back into this function, but
// registering it does not call it: not flagged.
func (f *F) onViewport(register func(func())) {
	time.AfterFunc(time.Second, func() { f.bind(register) })
}

func (f *F) bind(register func(func())) {
	register(func() { f.onViewport(register) })
	f.refresh()
}
`,
		"internal/kongd/server_loop.go": `package kongd

import "time"

// Outside feature code: not flagged.
func serve(c interface{ Call(string) error }) {
	for {
		time.Sleep(time.Second)
		_ = c.Call("x")
	}
}
`,
	})
	pkgs, err := loadRepoPackages(tmp)
	if err != nil {
		t.Fatal(err)
	}
	var vs []Violation
	checkPrivatePolling(pkgs, nil, &vs)
	var got []string
	for _, v := range vs {
		if v.Code != CodePoll {
			t.Fatalf("unexpected code %s", v.Code)
		}
		got = append(got, v.File+":"+v.Summary)
	}
	sort.Strings(got)
	joined := strings.Join(got, "\n")
	want := []string{"经由 Call", "经由 GetStatus", "经由 refresh", "time.AfterFunc 回调"}
	if len(vs) != len(want) {
		t.Fatalf("want %d violations, got %d:\n%s", len(want), len(vs), joined)
	}
	for _, w := range want {
		if !strings.Contains(joined, w) {
			t.Fatalf("missing violation %q in:\n%s", w, joined)
		}
	}
	if strings.Contains(joined, "internal/kongd/") {
		t.Fatalf("flagged code outside feature packages:\n%s", joined)
	}
}
