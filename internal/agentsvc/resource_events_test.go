//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/resourcediag"
)

func TestResourceEventsFollowCodexWire(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	tr := &mockTransport{}
	m2BaseTransportHandlers(repoDir, tr, nil)
	client := protocol.NewClient(tr, protocol.WithHandlerErrorCallback(func(method string, err error) {
		t.Errorf("Codex notification %s: %v", method, err)
	}))
	var got []resourcediag.Event
	svc, err := New(Options{
		StateDir: t.TempDir(),
		ProcessFactory: func(context.Context) (*appserver.Process, string, error) {
			return appserver.NewProcessFromClient(client), "", nil
		},
		ResourceEvent: func(ev resourcediag.Event) { got = append(got, ev) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Resource test", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Resource test", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	_, turnID, err := svc.StartTurn(ctx, sess.ID, "fixture turn", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const itemID = "command-1"
	turn := func(status string) map[string]any {
		return map[string]any{
			"threadId": "thr-m2",
			"turn":     map[string]any{"id": turnID, "status": status, "items": []any{}},
		}
	}
	item := func(status string) map[string]any {
		return map[string]any{
			"threadId": "thr-m2", "turnId": turnID,
			"item": map[string]any{
				"type": "commandExecution", "id": itemID, "status": status,
				"cwd": repoDir, "command": "private fixture command", "commandActions": []any{},
				"processId": "12345",
			},
		}
	}
	tr.emitNotify(ctx, "turn/started", turn("inProgress"))
	started := item("inProgress")
	started["startedAtMs"] = int64(1000)
	tr.emitNotify(ctx, "item/started", started)
	completed := item("completed")
	completed["completedAtMs"] = int64(1100)
	tr.emitNotify(ctx, "item/completed", completed)
	tr.emitNotify(ctx, "turn/completed", turn("completed"))

	want := []resourcediag.Event{
		{Kind: "turn_start", Group: EngineCodex, SessionID: sess.ID, TurnID: turnID},
		{Kind: "tool_start", Group: EngineCodex, SessionID: sess.ID, TurnID: turnID, Tool: "command", ToolID: itemID},
		{Kind: "tool_end", Group: EngineCodex, SessionID: sess.ID, TurnID: turnID, Tool: "command", ToolID: itemID},
		{Kind: "turn_end", Group: EngineCodex, SessionID: sess.ID, TurnID: turnID},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("resource events = %+v, want %+v", got, want)
	}
}

func TestResourceProcessWaitEmitsOnce(t *testing.T) {
	events := make(chan resourcediag.Event, 3)
	exited := make(chan struct{})
	wantErr := errors.New("fixture exit")
	wait := TrackResourceProcess(func(ev resourcediag.Event) { events <- ev }, EngineClaude, "session", 12345, func() error {
		<-exited
		return wantErr
	})
	root := resourcediag.Event{Kind: "root_start", Group: EngineClaude, SessionID: "session", PID: 12345}
	if got := <-events; got != root {
		t.Fatalf("start = %+v, want %+v", got, root)
	}
	results := make(chan error, 2)
	go func() { results <- wait() }()
	go func() { results <- wait() }()
	close(exited)
	for range 2 {
		select {
		case err := <-results:
			if err != wantErr {
				t.Fatalf("wait error = %v, want %v", err, wantErr)
			}
		case <-time.After(time.Second):
			t.Fatal("process wait did not return")
		}
	}
	root.Kind = "root_exit"
	if got := <-events; got != root {
		t.Fatalf("exit = %+v, want %+v", got, root)
	}
	if len(events) != 0 {
		t.Fatal("exit event was repeated")
	}
}
