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

func TestBootstrapCatchUpAndStoredPeerIndex(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{})
	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirA,
			SocketPath: filepath.Join(dirA, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dirA, "s.sock"),
		},
		ClientLabel:     "Delta Test UI",
		ClientKind:      "app",
		AgentIndexDelta: true,
	})
	if err != nil {
		t.Fatalf("ConnectControl A: %v", err)
	}
	defer cliA.Close(context.Background())

	proj, _, err := srvA.agent.AddProject("DeltaProj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess1, _, err := srvA.agent.CreateSession(proj.ID, "First", "", "")
	if err != nil {
		t.Fatalf("CreateSession 1: %v", err)
	}
	var baseBoot kongrpc.BootstrapOutput
	if err := cliA.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{OmitArchived: true}, &baseBoot); err != nil {
		t.Fatalf("base bootstrap: %v", err)
	}
	baseRev := baseBoot.AgentIndex.Revision
	if baseRev == 0 {
		t.Fatal("expected non-zero base revision")
	}

	// Mutate 1 session while client is conceptually "offline" (rev bumps by +1).
	if _, _, err := srvA.agent.RenameSession(ctx, sess1.ID, "Renamed While Offline"); err != nil {
		t.Fatalf("RenameSession: %v", err)
	}
	var deltaBoot kongrpc.BootstrapOutput
	if err := cliA.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{
		OmitArchived:       true,
		KnownInstanceID:    baseBoot.ServerStatus.InstanceID,
		KnownIndexRevision: baseRev,
	}, &deltaBoot); err != nil {
		t.Fatalf("delta bootstrap: %v", err)
	}
	if deltaBoot.AgentIndexUnchanged {
		t.Fatal("expected delta catch-up, not unchanged")
	}
	if len(deltaBoot.AgentIndexDeltas) == 0 {
		t.Fatalf("expected non-empty AgentIndexDeltas on 1-rev gap, got full=%+v", deltaBoot.AgentIndex)
	}
	if len(deltaBoot.AgentIndex.Sessions) != 0 || len(deltaBoot.AgentIndex.Projects) != 0 {
		t.Fatalf("expected full AgentIndex omitted when deltas returned, got sessions=%d projects=%d",
			len(deltaBoot.AgentIndex.Sessions), len(deltaBoot.AgentIndex.Projects))
	}
	applied := baseBoot.AgentIndex
	for _, d := range deltaBoot.AgentIndexDeltas {
		var ok bool
		applied, ok = agentproto.ApplyIndexDelta(applied, d)
		if !ok {
			t.Fatalf("ApplyIndexDelta failed on %+v", d)
		}
	}
	if len(applied.Sessions) != 1 || applied.Sessions[0].Title != "Renamed While Offline" {
		t.Fatalf("unexpected applied session state: %+v", applied.Sessions)
	}

	// The copy of a peer's index comes back with what changed in it, so a
	// client that followed it before the restart catches up.
	peer := &peerEntry{
		record: kongproto.HostRecord{ID: "peer-cached-1", HostID: "host-peer-1", Label: "Peer Cached"},
		hostID: "host-peer-1",
		label:  "Peer Cached",
	}
	hub := srvA.transports.peerHub
	hub.takePeerIndex(peer, "peer-inst-9", agentproto.IndexReply{IndexSnapshot: baseBoot.AgentIndex})
	hub.takePeerIndex(peer, "peer-inst-9", agentproto.IndexReply{Delta: &deltaBoot.AgentIndexDeltas[0]})
	hub.closePeer(peer)
	hub.savePeerIndexCache(peer)

	reloaded := &peerEntry{record: kongproto.HostRecord{ID: "peer-cached-1"}}
	hub.loadPeerIndexCache(reloaded)
	if reloaded.idx.lastInstanceID != "peer-inst-9" || reloaded.label != "Peer Cached" || !sameIndexRows(reloaded.idx.log.whole(true), applied) {
		t.Fatalf("stored copy of the peer's index: %+v", reloaded.idx.log)
	}
	var summary kongrpc.MeshNodeSummary
	reloaded.populateSummaryAgentIndexLocked(&summary, map[string]kongproto.PeerIndexCursor{
		"peer-cached-1": {InstanceID: "peer-inst-9", Revision: baseRev},
	}, true)
	if len(summary.AgentIndexDeltas) != 1 || len(summary.AgentIndexDeltas[0].UpsertedSessions) != 1 {
		t.Fatalf("a client that followed the peer before the restart gets %+v", summary)
	}
}

// A restart costs neither the clients it is handed over nor those that come
// back later the whole index again.
func TestChatListCatchesUpAcrossRestarts(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "kong-list-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	cfg := daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	srv1, stop1 := startTestServerAtDir(t, dir, daemonctl.Config{})
	proj, _, err := srv1.agent.AddProject("Listed", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, title := range []string{"one", "two", "three", "four"} {
		sess, _, err := srv1.agent.CreateSession(proj.ID, title, "", "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sess.ID)
	}

	// One client stays connected, and one is away from here on.
	var mu sync.Mutex
	var heard []kongrpc.SequencedEvent
	reconnected := make(chan bool, 4)
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: cfg, AgentIndexDelta: true,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			mu.Lock()
			defer mu.Unlock()
			heard = append(heard, ev)
		},
		OnReconnect: func(reset bool) { reconnected <- reset },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(context.Background())
	var away kongrpc.BootstrapOutput
	if err := cli.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{OmitArchived: true}, &away); err != nil {
		t.Fatal(err)
	}
	if len(away.AgentIndex.Sessions) != 4 {
		t.Fatalf("the first list has %d chats", len(away.AgentIndex.Sessions))
	}
	if _, _, err := srv1.agent.RenameSession(ctx, ids[1], "two, renamed"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	heard = nil
	mu.Unlock()

	if err := cli.Call(ctx, "server.stop", map[string]any{"reason": kongproto.StopReasonRestarting}, nil); err != nil {
		t.Fatal(err)
	}
	stop1()
	srv2, stop2 := startTestServerAtDir(t, dir, daemonctl.Config{})
	select {
	case reset := <-reconnected:
		if reset {
			t.Fatal("the client lost its session across a planned restart")
		}
	case <-ctx.Done():
		t.Fatal("the client did not come back")
	}
	if _, _, err := srv2.agent.RenameSession(ctx, ids[2], "three, renamed"); err != nil {
		t.Fatal(err)
	}
	waitCond(t, 5*time.Second, "the rename after the restart", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range heard {
			var delta agentproto.IndexDelta
			if ev.Type == "agent_index_delta" && json.Unmarshal(ev.Data, &delta) == nil && len(delta.UpsertedSessions) == 1 && delta.UpsertedSessions[0].ID == ids[2] {
				return true
			}
		}
		return false
	})
	mu.Lock()
	for _, ev := range heard {
		var delta agentproto.IndexDelta
		if ev.Type == "agent_index_changed" || (ev.Type == "agent_index_delta" && json.Unmarshal(ev.Data, &delta) == nil && len(delta.UpsertedSessions) > 1) {
			t.Errorf("the restart sent the connected client more than what changed: %s %d bytes", ev.Type, len(ev.Data))
		}
	}
	mu.Unlock()

	catchUp := func(when string, want ...string) {
		t.Helper()
		var out kongrpc.BootstrapOutput
		if err := cli.Call(ctx, "server.bootstrap", kongrpc.BootstrapInput{
			OmitArchived: true, KnownInstanceID: away.ServerStatus.InstanceID, KnownIndexRevision: away.AgentIndex.Revision,
		}, &out); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if len(out.AgentIndexDeltas) != 1 || len(out.AgentIndex.Sessions) != 0 {
			t.Fatalf("%s: the client gets %d deltas and %d chats", when, len(out.AgentIndexDeltas), len(out.AgentIndex.Sessions))
		}
		delta := out.AgentIndexDeltas[0]
		if len(delta.UpsertedSessions) != len(want) || delta.ProjectsReplaced || delta.ProfilesReplaced {
			t.Fatalf("%s: the client gets %d chats, projects %v, profiles %v; want %d chats", when, len(delta.UpsertedSessions), delta.ProjectsReplaced, delta.ProfilesReplaced, len(want))
		}
		got, ok := agentproto.ApplyIndexDelta(away.AgentIndex, delta)
		if !ok {
			t.Fatalf("%s: the delta does not fit", when)
		}
		titles := map[string]string{}
		for _, sess := range got.Sessions {
			titles[sess.ID] = sess.Title
		}
		for i, title := range want {
			if titles[ids[i+1]] != title {
				t.Fatalf("%s: chat %d is %q, want %q", when, i+1, titles[ids[i+1]], title)
			}
		}
	}
	catchUp("after one restart", "two, renamed", "three, renamed")

	// A stop that is no restart hands no client over, but the list keeps.
	if err := cli.Call(ctx, "server.stop", nil, nil); err != nil {
		t.Fatal(err)
	}
	stop2()
	srv3, _ := startTestServerAtDir(t, dir, daemonctl.Config{})
	if reset := <-reconnected; !reset {
		t.Fatal("the client resumed on a server that was not handed its session")
	}
	if _, _, err := srv3.agent.RenameSession(ctx, ids[3], "four, renamed"); err != nil {
		t.Fatal(err)
	}
	catchUp("after two restarts", "two, renamed", "three, renamed", "four, renamed")
}

func TestFastAttachMetadata(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{})
	cliA, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dirA,
			SocketPath: filepath.Join(dirA, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dirA, "s.sock"),
		},
		ClientLabel:     "Fast Attach Test",
		ClientKind:      "app",
		AgentIndexDelta: true,
	})
	if err != nil {
		t.Fatalf("ConnectControl A: %v", err)
	}
	defer cliA.Close(context.Background())

	proj, _, err := srvA.agent.AddProject("FastProj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := srvA.agent.CreateSession(proj.ID, "Fast Session", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := srvA.agent.SetThreadGoal(ctx, agentproto.ThreadGoalSetOptions{
		SessionID: sess.ID,
		Objective: "Ship fast attach",
		Status:    "active",
	}); err != nil {
		t.Fatalf("SetThreadGoal: %v", err)
	}

	// Fast attach (hydrate: false, after_seq: 0) must still return Goal.
	var fastRes agentproto.HydrateResult
	afterZero := uint64(0)
	if err := cliA.Call(ctx, "agent.session.attach", map[string]any{
		"session_id": sess.ID,
		"hydrate":    false,
		"after_seq":  afterZero,
	}, &fastRes); err != nil {
		t.Fatalf("fast attach: %v", err)
	}
	if !fastRes.Replayed || fastRes.Goal == nil || fastRes.Goal.Objective != "Ship fast attach" {
		t.Fatalf("expected fast attach to return Replayed=true and Goal, got %+v", fastRes)
	}

	// OverlayStore.SessionMaxOverlayUpdatedAtMs + refresh must hydrate overlays before known_turns trim.
	ovStore, err := NewOverlayStore(dirA, 100)
	if err != nil {
		t.Fatalf("NewOverlayStore: %v", err)
	}
	defer ovStore.Close()
	if err := ovStore.Put("translation", sess.ID, "item-1", "h1", agentproto.TurnItemOverlay{
		PluginID:    "translation",
		Kind:        "assistant_translation",
		Status:      "ready",
		Translated:  "完成",
		UpdatedAtMs: 777,
	}); err != nil {
		t.Fatalf("OverlayStore.Put: %v", err)
	}
	if got := ovStore.SessionMaxOverlayUpdatedAtMs(sess.ID); got != 777 {
		t.Fatalf("SessionMaxOverlayUpdatedAtMs = %d, want 777", got)
	}
	ovZero := int64(0)
	if !overlayStoreHasNewerThanKnown(ovStore, sess.ID, []agentproto.KnownTurnFingerprint{{TurnID: "t1", Status: "completed", ItemCount: 1, OverlayVersion: &ovZero}}) {
		t.Fatal("expected overlayStoreHasNewerThanKnown=true when client OverlayVersion=0 and server=777")
	}
	ov777 := int64(777)
	if overlayStoreHasNewerThanKnown(ovStore, sess.ID, []agentproto.KnownTurnFingerprint{{TurnID: "t1", Status: "completed", ItemCount: 1, OverlayVersion: &ov777}}) {
		t.Fatal("expected overlayStoreHasNewerThanKnown=false when client matches server=777")
	}
}
