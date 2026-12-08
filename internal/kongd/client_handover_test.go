//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// A planned restart loses no event of a client's subscriptions: the client
// resumes from its cursor on the next server process and the sessions it
// follows keep reaching it.
func TestPlannedRestartHandsClientsOver(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "kong-handover-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	srv1, stop1 := startTestServerAtDir(t, dir, daemonctl.Config{})
	var mu sync.Mutex
	var events []kongrpc.SequencedEvent
	reconnected := make(chan bool, 4)
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
		OnEvent: func(ev kongrpc.SequencedEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		OnReconnect: func(reset bool) { reconnected <- reset },
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cli.Close(context.Background())
	clientID, _, _, _ := cli.Info()
	srv1.mu.Lock()
	cl1 := srv1.clients[clientID]
	srv1.mu.Unlock()
	if cl1 == nil {
		t.Fatal("server does not know the client")
	}
	epoch := cl1.Epoch
	const sid = "sess-handover"
	srv1.attachAgentSession(cl1, sid)
	srv1.emitAgentSessionEvent(agentproto.SessionEvent{Seq: 1, SessionID: sid, Type: "item_completed"})

	if err := cli.Call(ctx, "server.stop", map[string]any{"reason": kongproto.StopReasonRestarting}, nil); err != nil {
		t.Fatalf("server.stop: %v", err)
	}
	stop1()
	if _, err := os.Stat(filepath.Join(dir, clientHandoverFile)); err != nil {
		t.Fatalf("no handover written: %v", err)
	}

	srv2, _ := startTestServerAtDir(t, dir, daemonctl.Config{})
	if _, err := os.Stat(filepath.Join(dir, clientHandoverFile)); !os.IsNotExist(err) {
		t.Fatalf("handover not consumed: %v", err)
	}
	select {
	case reset := <-reconnected:
		if reset {
			t.Fatal("the client lost its session across a planned restart")
		}
	case <-ctx.Done():
		t.Fatal("the client did not come back after the restart")
	}
	srv2.mu.Lock()
	cl2 := srv2.clients[clientID]
	srv2.mu.Unlock()
	if cl2 == nil || cl2.Epoch != epoch {
		t.Fatalf("restored client = %+v, want epoch %s", cl2, epoch)
	}
	// The session the client followed before the restart reaches it after.
	srv2.emitAgentSessionEvent(agentproto.SessionEvent{Seq: 2, SessionID: sid, Type: "item_completed"})

	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		got := append([]kongrpc.SequencedEvent(nil), events...)
		mu.Unlock()
		var sessionSeqs []uint64
		seen := map[string]bool{}
		for i, ev := range got {
			seen[ev.Type] = true
			if i > 0 && ev.Seq != got[i-1].Seq+1 {
				t.Fatalf("events jump from seq %d to %d: %v", got[i-1].Seq, ev.Seq, eventTypes(got))
			}
			if ev.Type == "agent_session_event" {
				var se agentproto.SessionEvent
				_ = json.Unmarshal(ev.Data, &se)
				sessionSeqs = append(sessionSeqs, se.Seq)
			}
		}
		if len(sessionSeqs) == 2 && sessionSeqs[0] == 1 && sessionSeqs[1] == 2 &&
			seen["server_stopping"] && seen["server_presence_changed"] && seen["terminal_index_changed"] {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("events = %v, session seqs = %v; want both session events, the stop and the return", eventTypes(got), sessionSeqs)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A stop that is no restart hands nothing over.
func TestShutdownHandsNothingOver(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "kong-handover-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, stop := startTestServerAtDir(t, dir, daemonctl.Config{})
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer cli.Close(context.Background())
	if err := cli.Call(ctx, "server.stop", nil, nil); err != nil {
		t.Fatalf("server.stop: %v", err)
	}
	stop()
	if _, err := os.Stat(filepath.Join(dir, clientHandoverFile)); !os.IsNotExist(err) {
		t.Fatalf("a plain stop wrote a handover: %v", err)
	}
}

func eventTypes(evs []kongrpc.SequencedEvent) []string {
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Type
	}
	return out
}
