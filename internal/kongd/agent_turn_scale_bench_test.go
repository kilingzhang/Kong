//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/fake"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

// seedArchivedAgentStore writes one project and n archived sessions straight
// into kong.db so a benchmark starts from a store that months of use produce.
func seedArchivedAgentStore(b *testing.B, db *kongdb.DB, root string, n int) {
	b.Helper()
	nowMs := time.Now().UnixMilli()
	proj := agentproto.Project{ID: "proj-bench", Name: "bench", RootPath: root, CreatedAt: nowMs, UpdatedAt: nowMs}
	projJSON, _ := json.Marshal(proj)
	rows := make([]kongdb.SessionRow, n)
	for i := range rows {
		archivedAt := nowMs - int64(n-i)*1000
		sess := agentproto.Session{
			ID: fmt.Sprintf("sess-archived-%05d", i), ProjectID: proj.ID,
			Title:   fmt.Sprintf("Investigate flaky integration test number %d in the payments pipeline", i),
			Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
			UserSelection: agentproto.NormalizeExecutionProfile(
				agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.4", "medium", "")),
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
			ProviderThreads: []agentproto.ProviderThreadBinding{{
				Ref: "codex", ProviderInstanceID: "codex", Driver: agentproto.DriverCodex,
				NativeThreadID: fmt.Sprintf("thr-%05d", i), CreatedAt: archivedAt - 60_000,
			}},
			Status: "archived", MessageCount: 12,
			CreatedAt: archivedAt - 60_000, UpdatedAt: archivedAt, ArchivedAt: &archivedAt,
		}
		raw, err := json.Marshal(sess)
		if err != nil {
			b.Fatal(err)
		}
		rows[i] = kongdb.SessionRow{
			ID: sess.ID, ProjectID: proj.ID, Provider: agentproto.EngineCodex, Status: sess.Status,
			Archived: true, SortOrder: i, DataJSON: string(raw), UpdatedAtMs: archivedAt,
		}
	}
	if err := db.SaveAgentStore(kongdb.AgentStoreState{
		Meta:     kongdb.AgentStoreMeta{Revision: 1},
		Projects: []kongdb.ProjectRow{{ID: proj.ID, Name: proj.Name, RootPath: root, DataJSON: string(projJSON), UpdatedAtMs: nowMs}},
		Sessions: rows, UpdatedAtMs: nowMs,
	}); err != nil {
		b.Fatal(err)
	}
}

// drainControlConn discards queued frames so a connected client never stalls the broadcaster.
func drainControlConn(cc *controlConn, stop <-chan struct{}) {
	for {
		select {
		case frame := <-cc.outCh:
			cc.mu.Lock()
			cc.backlogBytes = max(0, cc.backlogBytes-len(frame))
			cc.mu.Unlock()
		case <-stop:
			return
		}
	}
}

// BenchmarkAgentTurnScale runs one complete scripted fake-engine turn
// (thoughts, a command with streamed output, a final answer) per iteration
// against a store holding N archived sessions, with a desktop and a mobile
// client attached (both advertise agent_index_delta, as every persistent
// in-repo client does). full/turn and rows/turn count how many index
// publications took the full projection path versus the single-row path.
// Every iteration adds a turn to the same session, so a longer run also
// measures how turn cost grows with the session's own history.
func BenchmarkAgentTurnScale(b *testing.B) {
	for _, n := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("%dArchived", n), func(b *testing.B) {
			dir := b.TempDir()
			db, err := kongdb.OpenStateDir(dir)
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			seedArchivedAgentStore(b, db, b.TempDir(), n)

			server := &Server{}
			var fullCount, rowCount atomic.Int64
			done := make(chan string, 4)
			svc, err := agentsvc.New(agentsvc.Options{
				DB: db,
				OnIndexChanged: func(snap agentproto.IndexSnapshot) {
					fullCount.Add(1)
					server.publishAgentIndex(snap)
				},
				OnSessionIndexChanged: func(sess agentproto.Session, rev uint64) bool {
					rowCount.Add(1)
					return server.publishAgentSessionIndex(sess, rev)
				},
				OnSessionEvent: func(ev agentproto.SessionEvent) {
					server.emitAgentSessionEvent(ev)
					if ev.Type == "turn_completed" {
						done <- ev.Status
					}
				},
			})
			if err != nil {
				b.Fatal(err)
			}
			defer svc.Close()
			svc.RegisterDriver(fake.NewDriverWithOptions(fake.Options{ComplianceMode: true}))

			stop := make(chan struct{})
			defer close(stop)
			desktop := newControlConn(nil, 0, kongproto.Principal{}, nil, kongproto.FeatureChunkedMessages, kongproto.FeatureAgentIndexDelta)
			mobile := newControlConn(nil, 0, kongproto.Principal{}, nil, kongproto.FeatureChunkedMessages, kongproto.FeatureAgentIndexDelta)
			go drainControlConn(desktop, stop)
			go drainControlConn(mobile, stop)
			server.mu.Lock()
			server.clients = map[string]*clientState{"desktop": {ActiveConn: desktop}, "mobile": {ActiveConn: mobile}}
			server.mu.Unlock()
			server.publishAgentIndex(agentproto.ProjectIndexForWire(svc.Index()))

			sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
				ProjectID: "proj-bench", Title: "bench", Engine: agentproto.EngineFake,
				RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
			})
			if err != nil {
				b.Fatal(err)
			}
			server.agentSubState.agentSubMu.Lock()
			server.agentSubState.agentSubs = map[string]map[*controlConn]struct{}{sess.ID: {desktop: {}}}
			server.agentSubState.agentSubMu.Unlock()

			runTurn := func() {
				if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "compliance:interleave", agentproto.TurnOptions{}); err != nil {
					b.Fatal(err)
				}
				select {
				case status := <-done:
					if status != "completed" {
						b.Fatalf("turn ended %s", status)
					}
				case <-time.After(30 * time.Second):
					b.Fatal("turn did not complete")
				}
				for deadline := time.Now().Add(10 * time.Second); svc.IsTurnActive(sess.ID); {
					if time.Now().After(deadline) {
						b.Fatal("turn stayed active")
					}
					time.Sleep(50 * time.Microsecond)
				}
			}
			runTurn() // warm the provider session outside the timed loop
			fullCount.Store(0)
			rowCount.Store(0)
			b.ReportAllocs()
			b.ResetTimer()
			turns := 0
			for b.Loop() {
				runTurn()
				turns++
			}
			b.StopTimer()
			b.ReportMetric(float64(fullCount.Load())/float64(turns), "full/turn")
			b.ReportMetric(float64(rowCount.Load())/float64(turns), "rows/turn")
		})
	}
}
