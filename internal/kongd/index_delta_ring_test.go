//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

func TestIndexDeltaRingCatchUpAndOverflow(t *testing.T) {
	var ring indexDeltaRing
	ring.reset(10)

	// Record 3 sequential deltas: 10->11, 11->12, 12->13 (with archived change on 12->13).
	ring.record(agentsvc.IndexDelta{
		BaseRevision:     10,
		Revision:         11,
		UpsertedSessions: []agentsvc.Session{{ID: "s1", Title: "One"}},
	})
	ring.record(agentsvc.IndexDelta{
		BaseRevision:     11,
		Revision:         12,
		UpsertedSessions: []agentsvc.Session{{ID: "s2", Title: "Two"}},
	})
	ring.record(agentsvc.IndexDelta{
		BaseRevision:             12,
		Revision:                 13,
		UpsertedArchivedSessions: []agentsvc.Session{{ID: "arch1", Title: "Archived"}},
	})

	// Exact revision hit -> unchanged.
	deltas, unchanged, ok := ring.catchUp(13, 13, true)
	if !ok || !unchanged || len(deltas) != 0 {
		t.Fatalf("expected unchanged hit at rev 13, got ok=%v unchanged=%v deltas=%d", ok, unchanged, len(deltas))
	}

	// 1-to-3 rev behind -> returns compact deltas with archived stripped when omitArchived=true.
	deltas, unchanged, ok = ring.catchUp(10, 13, true)
	if !ok || unchanged || len(deltas) != 3 {
		t.Fatalf("expected 3 deltas from rev 10->13, got ok=%v unchanged=%v deltas=%d", ok, unchanged, len(deltas))
	}
	if len(deltas[2].UpsertedArchivedSessions) != 0 {
		t.Fatalf("expected UpsertedArchivedSessions stripped when omitArchived=true, got %+v", deltas[2].UpsertedArchivedSessions)
	}

	// Trailing no-op revision advance (13->15) still catches up cleanly.
	ring.advanceNoOp(15)
	deltas, unchanged, ok = ring.catchUp(11, 15, true)
	if !ok || unchanged || len(deltas) != 2 || deltas[len(deltas)-1].Revision != 15 {
		t.Fatalf("expected trailing no-op catch-up to rev 15, got ok=%v unchanged=%v deltas=%+v", ok, unchanged, deltas)
	}

	// Overflow past indexDeltaRingCapacity (>128 deltas) falls back to full snapshot.
	for rev := uint64(16); rev <= 16+indexDeltaRingCapacity+5; rev++ {
		ring.record(agentsvc.IndexDelta{
			BaseRevision: rev - 1,
			Revision:     rev,
		})
	}
	if _, _, ok := ring.catchUp(10, 16+indexDeltaRingCapacity+5, true); ok {
		t.Fatal("expected overflowed rev 10 to return ok=false so caller falls back to full snapshot")
	}
}

func TestBootstrapDeltaCatchUpAndPeerHubDiskCache(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srvA, _, dirA := startPhase1TestServer(t, Config{})
	cliA, err := ConnectControl(ctx, ClientOptions{
		Config: Config{
			StateDir:   dirA,
			SocketPath: filepath.Join(dirA, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dirA, "s.sock"),
		},
		ClientLabel:     "Delta Test UI",
		ClientKind:      "app",
		AgentIndexDelta: true,
		Bootstrap:       ClientBootstrapOptions{OmitArchived: true},
	})
	if err != nil {
		t.Fatalf("ConnectControl A: %v", err)
	}
	defer cliA.Close(context.Background())

	// Seed initial project + session so server broadcasts initial wire snapshot.
	proj, _, err := srvA.agent.AddProject("DeltaProj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess1, _, err := srvA.agent.CreateSession(proj.ID, "First", "", "")
	if err != nil {
		t.Fatalf("CreateSession 1: %v", err)
	}
	srvA.mu.Lock()
	srvA.broadcastAgentIndexLocked(agentsvc.ProjectIndexForWire(srvA.agent.Index()))
	srvA.mu.Unlock()

	var baseBoot BootstrapOutput
	if _, err := cliA.Call(ctx, "server.bootstrap", BootstrapInput{OmitArchived: true}, &baseBoot); err != nil {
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
	srvA.mu.Lock()
	srvA.broadcastAgentIndexLocked(agentsvc.ProjectIndexForWire(srvA.agent.Index()))
	srvA.mu.Unlock()

	var deltaBoot BootstrapOutput
	if _, err := cliA.Call(ctx, "server.bootstrap", BootstrapInput{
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
		applied, ok = agentsvc.ApplyIndexDelta(applied, d)
		if !ok {
			t.Fatalf("ApplyIndexDelta failed on %+v", d)
		}
	}
	if len(applied.Sessions) != 1 || applied.Sessions[0].Title != "Renamed While Offline" {
		t.Fatalf("unexpected applied session state: %+v", applied.Sessions)
	}

	// Verify peerHub disk cache round-trip in kong.db survives a fresh peerEntry load.
	peer := &peerEntry{
		record: HostRecord{ID: "peer-cached-1", HostID: "host-peer-1", Label: "Peer Cached"},
		hostID: "host-peer-1",
		label:  "Peer Cached",
		idx: peerIndexSyncState{
			lastInstanceID: "peer-inst-9",
			hasIndex:       true,
			agentIndex:     applied,
		},
	}
	srvA.transports.peerHub.flushPeerIndexCache(peer)

	reloaded := &peerEntry{record: HostRecord{ID: "peer-cached-1"}}
	srvA.transports.peerHub.loadPeerIndexCache(reloaded)
	if !reloaded.idx.hasIndex || reloaded.idx.lastInstanceID != "peer-inst-9" || reloaded.idx.agentIndex.Revision != applied.Revision {
		t.Fatalf("expected peerHub disk cache restored, got hasIndex=%v inst=%q rev=%d (want %d)",
			reloaded.idx.hasIndex, reloaded.idx.lastInstanceID, reloaded.idx.agentIndex.Revision, applied.Revision)
	}
	if raw, _ := json.Marshal(reloaded.idx.agentIndex); len(raw) == 0 {
		t.Fatal("expected marshaled restored peer index")
	}
}
