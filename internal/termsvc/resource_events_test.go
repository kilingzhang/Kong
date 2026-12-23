//go:build (darwin || linux) && !ios && !android

package termsvc

import (
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/resourcediag"
)

func TestResourceTerminalProcessOwnership(t *testing.T) {
	events := make(chan resourcediag.Event, 4)
	svc := NewServiceWithResourceEvents(nil, nil, func(ev resourcediag.Event) { events <- ev })
	t.Cleanup(func() { _ = svc.Close() })
	const owner = "session-owner"
	if _, err := svc.Create(kongproto.CreateParams{
		Cwd: t.TempDir(), Command: []string{"/bin/sh", "-c", "exit 0"}, AgentSessionID: owner,
	}); err != nil {
		t.Fatal(err)
	}
	next := func() resourcediag.Event {
		t.Helper()
		select {
		case ev := <-events:
			return ev
		case <-time.After(2 * time.Second):
			t.Fatal("missing PTY lifecycle event")
			return resourcediag.Event{}
		}
	}
	start := next()
	if start.Kind != "root_start" || start.Group != "terminal" || start.SessionID != owner || start.PID <= 0 {
		t.Fatalf("unexpected start: %+v", start)
	}
	want := start
	want.Kind = "root_exit"
	if got := next(); got != want {
		t.Fatalf("exit = %+v, want %+v", got, want)
	}
}

func TestResourceTerminalProcessTracksRebinding(t *testing.T) {
	events := make(chan resourcediag.Event, 4)
	svc := NewServiceWithResourceEvents(nil, nil, func(ev resourcediag.Event) { events <- ev })
	t.Cleanup(func() { _ = svc.Close() })
	info, err := svc.Create(kongproto.CreateParams{
		Cwd: t.TempDir(), Command: []string{"/bin/sh", "-c", "read answer"},
	})
	if err != nil {
		t.Fatal(err)
	}
	next := func() resourcediag.Event {
		t.Helper()
		select {
		case event := <-events:
			return event
		case <-time.After(2 * time.Second):
			t.Fatal("missing PTY ownership event")
			return resourcediag.Event{}
		}
	}
	start := next()
	if start.Kind != "root_start" || start.SessionID != "" || start.PID <= 0 {
		t.Fatalf("independent terminal: %+v", start)
	}
	for _, owner := range []string{"session-a", "session-b", ""} {
		if _, err := svc.BindAgentSession(kongproto.BindSessionParams{TerminalID: info.ID, AgentSessionID: owner}); err != nil {
			t.Fatal(err)
		}
		bound := next()
		start.SessionID = owner
		if bound != start {
			t.Fatalf("resource ownership for %q = %+v, want %+v", owner, bound, start)
		}
	}
}
