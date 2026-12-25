//go:build !ios && !android

package acp_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/acp"
)

// The commands an agent announces reach the apps, live and when they ask.
func TestAnnouncedCommandsReachTheApps(t *testing.T) {
	m := &memoryGrok{threads: map[string][]string{}, commands: []map[string]any{
		{"name": "review", "description": "Review changes", "input": map[string]any{"hint": "branch"}},
		{"name": "compact", "description": "Shorten the chat"},
	}}
	pushed := make(chan agentproto.ProviderStatusSnapshot, 8)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:                t.TempDir(),
		OnProviderStatusChanged: func(snap agentproto.ProviderStatusSnapshot) { pushed <- snap },
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := acp.NewDriver(acp.Options{Service: svc, TransportFactory: m.factory})
	svc.RegisterDriver(drv)
	t.Cleanup(func() {
		_ = drv.Close()
		_ = svc.Close()
	})
	proj, _, err := svc.AddProject("proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineGrok})
	if err != nil {
		t.Fatal(err)
	}
	say := func() {
		t.Helper()
		if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "hello", agentproto.TurnOptions{Engine: agentproto.EngineGrok}); err != nil {
			t.Fatal(err)
		}
		waitForSessionIdle(t, svc, sess.ID)
	}
	say()

	// Kong cannot compact Grok, so its compact command is not passed on.
	want := []agentproto.ProviderSlashCommand{{Name: "/review", Description: "Review changes", ArgumentHint: "branch"}}
	select {
	case snap := <-pushed:
		if snap.Driver != agentproto.EngineGrok || !slices.Equal(snap.SlashCommands, want) {
			t.Fatalf("pushed %q with %+v, want grok with %+v", snap.Driver, snap.SlashCommands, want)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the announced commands were not sent to the apps")
	}
	snap, err := svc.ProviderStatus(context.Background(), agentproto.EngineGrok, agentproto.ProviderStatusOptions{})
	if err != nil || !slices.Equal(snap.SlashCommands, want) {
		t.Fatalf("status has %+v (err %v), want %+v", snap.SlashCommands, err, want)
	}

	// The same list again is no news.
	say()
	select {
	case snap := <-pushed:
		t.Fatalf("an unchanged list was sent again: %+v", snap.SlashCommands)
	case <-time.After(300 * time.Millisecond):
	}
}
