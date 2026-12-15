//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func TestAgentSessionIndexBroadcast(t *testing.T) {
	server := &Server{}
	stamp := int64(1)
	initial := agentproto.IndexSnapshot{
		Revision: 10,
		Projects: []agentproto.Project{{ID: "project"}},
		Sessions: []agentproto.Session{
			{ID: "first", ProjectID: "project", UpdatedAt: 2, Status: "idle"},
			{ID: "second", ProjectID: "project", UpdatedAt: 1, Status: "idle"},
		},
		ArchivedSessions: []agentproto.Session{{ID: "archive", ProjectID: "project", ArchivedAt: &stamp}},
	}
	server.publishAgentIndex(initial)
	legacy := newTestConn("legacy", kongproto.Principal{}, nil)
	modern := newTestConn("delta", kongproto.Principal{}, nil, kongproto.FeatureAgentIndexDelta)
	server.clients = map[string]*clientState{"legacy": legacy.cl, "delta": modern.cl}

	updated := initial.Sessions[1]
	updated.SideChat = &agentproto.SideChatState{ContextDigest: "private context"}
	if !server.publishAgentSessionIndex(updated, 11) || legacy.queued() != 0 || modern.queued() != 0 {
		t.Fatal("an internal-only change must advance the revision without an event")
	}
	updated.UpdatedAt = 3
	updated.Status = "running"
	updated.PendingApprovalCount = 1
	if !server.publishAgentSessionIndex(updated, 12) {
		t.Fatal("contiguous change should use the row-only path")
	}
	var delta agentproto.IndexDelta
	readAgentIndexEvent(t, modern, "agent_index_delta", &delta)
	if delta.BaseRevision != 10 || delta.BaseMaxRevision != 11 || delta.Revision != 12 || len(delta.UpsertedSessions) != 1 ||
		len(delta.UpsertedArchivedSessions) != 0 || delta.UpsertedSessions[0].SideChat != nil {
		t.Fatalf("wrong projected delta: %+v", delta)
	}
	want := agentproto.ProjectIndexForWire(initial)
	want.Revision = 12
	want.Sessions = []agentproto.Session{agentproto.ProjectSessionForWire(updated), want.Sessions[0]}
	// Legacy clients decode the snapshot with Session's wire defaults.
	wantRaw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var wantFull, full agentproto.IndexSnapshot
	if err := json.Unmarshal(wantRaw, &wantFull); err != nil {
		t.Fatal(err)
	}
	readAgentIndexEvent(t, legacy, "agent_index_changed", &full)
	if !reflect.DeepEqual(full, wantFull) {
		t.Fatalf("wrong legacy snapshot: %+v", full)
	}
	for _, revision := range []uint64{10, 11} {
		catchUp, unchanged, ok := server.agentSubState.deltaRing.catchUp(revision, 12, false)
		base := initial
		base.Revision = revision
		if !ok || unchanged || len(catchUp) != 1 {
			t.Fatalf("reconnect at %d: %+v", revision, catchUp)
		}
		got, applied := agentproto.ApplyIndexDelta(agentproto.ProjectIndexForWire(base), catchUp[0])
		if !applied || !reflect.DeepEqual(got, want) {
			t.Fatalf("wrong replay from revision %d: %+v", revision, got)
		}
	}

	updated.Status = "idle"
	if server.publishAgentSessionIndex(updated, 14) || server.publishAgentSessionIndex(updated, 12) {
		t.Fatal("a gap or a same-revision update requires the full snapshot")
	}
	if !server.publishAgentSessionIndex(updated, 11) || server.publishAgentSessionIndex(agentproto.Session{ID: "unknown"}, 13) ||
		modern.queued() != 0 || legacy.queued() != 0 {
		t.Fatal("stale and unknown rows must not be broadcast")
	}
}

func readAgentIndexEvent(t *testing.T, cc *testConn, wantType string, payload any) {
	t.Helper()
	raw, ok := cc.recv(0)
	if !ok {
		t.Fatalf("missing event %s", wantType)
	}
	var event kongproto.EventMessage
	if err := json.Unmarshal(raw, &event); err != nil || event.Payload.Type != wantType {
		t.Fatalf("expected event %s, got %s: %v", wantType, raw, err)
	}
	if err := json.Unmarshal(event.Payload.Payload, payload); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkAgentIndexBroadcast(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		for _, partial := range []bool{false, true} {
			mode := "FullProjection"
			if partial {
				mode = "OneRow"
			}
			b.Run(fmt.Sprintf("%s/%dArchived", mode, count), func(b *testing.B) {
				snapshot := agentproto.IndexSnapshot{
					Revision: 1, Projects: []agentproto.Project{{ID: "project"}},
					Sessions:         []agentproto.Session{{ID: "current", ProjectID: "project"}},
					ArchivedSessions: make([]agentproto.Session, count),
				}
				for i := range snapshot.ArchivedSessions {
					stamp := int64(count - i)
					snapshot.ArchivedSessions[i] = agentproto.Session{
						ID: fmt.Sprint(stamp), ProjectID: "project", Status: "archived", ArchivedAt: &stamp,
						UserSelection: agentproto.ExecutionProfile{Driver: agentproto.EngineCodex},
					}
				}
				server := &Server{}
				server.publishAgentIndex(snapshot)
				b.ReportAllocs()
				for b.Loop() {
					snapshot.Revision++
					snapshot.Sessions[0].UpdatedAt++
					if partial {
						if !server.publishAgentSessionIndex(snapshot.Sessions[0], snapshot.Revision) {
							b.Fatal("fell back to full snapshot")
						}
					} else {
						server.publishAgentIndex(snapshot)
					}
				}
			})
		}
	}
}

// A computer that only runs the agent of another computer's session keeps a
// copy of that session. Its news must not reach any list.
func TestAgentIndexKeepsRunnerCopiesToItself(t *testing.T) {
	server := &Server{}
	copied := agentproto.Session{ID: "copy", ProjectID: agentproto.EphemeralProjectPrefix + "copy", UpdatedAt: 3, Status: "idle"}
	subagent := agentproto.Session{ID: "copy-subagent", ProjectID: copied.ProjectID, UpdatedAt: 2, Status: "idle"}
	snap := agentproto.IndexSnapshot{
		Revision: 10,
		Projects: []agentproto.Project{{ID: "project"}, {ID: copied.ProjectID}},
		Sessions: []agentproto.Session{copied, subagent, {ID: "own", ProjectID: "project", UpdatedAt: 1, Status: "idle"}},
	}
	server.publishAgentIndex(snap)
	conn := newTestConn("delta", kongproto.Principal{}, nil, kongproto.FeatureAgentIndexDelta)
	server.clients = map[string]*clientState{"delta": conn.cl}

	listed := server.agentSubState.lastWireIndex
	if len(listed.Projects) != 1 || len(listed.Sessions) != 1 || listed.Sessions[0].ID != "own" {
		t.Fatalf("the list shows a runner copy: %+v", listed)
	}
	if len(snap.Sessions) != 3 || snap.Sessions[0].ID != "copy" || len(snap.Projects) != 2 {
		t.Fatalf("leaving the copies out changed the caller's snapshot: %+v", snap)
	}
	copied.Status = "running"
	if !server.publishAgentSessionIndex(copied, 11) || conn.queued() != 0 {
		t.Fatal("a change of a runner copy must advance the revision without an event")
	}
	own := snap.Sessions[2]
	own.Status = "running"
	if !server.publishAgentSessionIndex(own, 12) || conn.queued() != 1 {
		t.Fatal("the next change of an own session must go out as one row")
	}
	var delta agentproto.IndexDelta
	readAgentIndexEvent(t, conn, "agent_index_delta", &delta)
	if delta.BaseRevision != 11 || delta.Revision != 12 || len(delta.UpsertedSessions) != 1 || delta.UpsertedSessions[0].ID != "own" {
		t.Fatalf("wrong delta after a runner copy changed: %+v", delta)
	}
}
