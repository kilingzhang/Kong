//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

var storeScaleSizes = []int{100, 1000, 10000}

// seedScaleStore writes one project, one active session, and n archived
// sessions into a fresh kong.db, the shape months of daily use produce.
func seedScaleStore(b *testing.B, n int) (*kongdb.DB, string) {
	b.Helper()
	db, err := kongdb.OpenStateDir(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Close() })
	nowMs := time.Now().UnixMilli()
	root := b.TempDir()
	proj := agentproto.Project{ID: "proj-scale", Name: "scale", RootPath: root, CreatedAt: nowMs, UpdatedAt: nowMs}
	projJSON, _ := json.Marshal(proj)
	rows := make([]kongdb.SessionRow, 0, n+1)
	addRow := func(i int, sess agentproto.Session) {
		raw, err := json.Marshal(sess)
		if err != nil {
			b.Fatal(err)
		}
		rows = append(rows, kongdb.SessionRow{
			ID: sess.ID, ProjectID: proj.ID, Provider: agentproto.EngineCodex, Status: sess.Status,
			Archived: sess.ArchivedAt != nil, SortOrder: i, DataJSON: string(raw), UpdatedAtMs: sess.UpdatedAt,
		})
	}
	for i := 0; i < n; i++ {
		archivedAt := nowMs - int64(n-i)*1000
		sess := scaleSession(fmt.Sprintf("sess-archived-%05d", i), proj.ID, archivedAt)
		sess.Status = "archived"
		sess.ArchivedAt = &archivedAt
		addRow(i, sess)
	}
	addRow(n, scaleSession("sess-active", proj.ID, nowMs))
	if err := db.SaveAgentStore(kongdb.AgentStoreState{
		Meta:     kongdb.AgentStoreMeta{Revision: 1},
		Projects: []kongdb.ProjectRow{{ID: proj.ID, Name: proj.Name, RootPath: root, DataJSON: string(projJSON), UpdatedAtMs: nowMs}},
		Sessions: rows, UpdatedAtMs: nowMs,
	}); err != nil {
		b.Fatal(err)
	}
	return db, proj.ID
}

func scaleSession(id, projectID string, updatedAt int64) agentproto.Session {
	return agentproto.Session{
		ID: id, ProjectID: projectID,
		Title:   "Investigate flaky integration test in the payments pipeline " + id,
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
		UserSelection: agentproto.NormalizeExecutionProfile(
			agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.4", "medium", "")),
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		ProviderThreads: []agentproto.ProviderThreadBinding{{
			Ref: "codex", ProviderInstanceID: "codex", Driver: agentproto.DriverCodex,
			NativeThreadID: "thr-" + id, CreatedAt: updatedAt - 60_000,
		}},
		Status: "idle", MessageCount: 12, CreatedAt: updatedAt - 60_000, UpdatedAt: updatedAt,
	}
}

func openScaleStore(b *testing.B, n int) *Store {
	b.Helper()
	db, _ := seedScaleStore(b, n)
	st, err := NewStoreWithDB(db)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	return st
}

// BenchmarkStoreLoadScale measures reading and decoding N persisted sessions.
func BenchmarkStoreLoadScale(b *testing.B) {
	for _, n := range storeScaleSizes {
		b.Run(fmt.Sprintf("%dSessions", n), func(b *testing.B) {
			db, _ := seedScaleStore(b, n)
			b.ReportAllocs()
			for b.Loop() {
				st, err := NewStoreWithDB(db)
				if err != nil {
					b.Fatal(err)
				}
				_ = st.Close()
			}
		})
	}
}

// BenchmarkServiceColdStartScale measures New() plus the first full index the
// bootstrap RPC serves, with N persisted sessions.
func BenchmarkServiceColdStartScale(b *testing.B) {
	for _, n := range storeScaleSizes {
		b.Run(fmt.Sprintf("%dSessions", n), func(b *testing.B) {
			db, _ := seedScaleStore(b, n)
			b.ReportAllocs()
			for b.Loop() {
				svc, err := New(Options{DB: db})
				if err != nil {
					b.Fatal(err)
				}
				if snap := svc.Index(); len(snap.ArchivedSessions) != n {
					b.Fatalf("archived=%d", len(snap.ArchivedSessions))
				}
				_ = svc.Close()
			}
		})
	}
}

// BenchmarkStoreSessionOpsScale measures the per-event store operations on the
// one active session while N archived sessions sit in the store.
func BenchmarkStoreSessionOpsScale(b *testing.B) {
	for _, n := range storeScaleSizes {
		st := openScaleStore(b, n)
		b.Run(fmt.Sprintf("FindSession/%dSessions", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, ok := st.FindSession("sess-active"); !ok {
					b.Fatal("missing")
				}
			}
		})
		b.Run(fmt.Sprintf("FindSessionByThreadID/%dSessions", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, ok := st.FindSessionByThreadID("thr-sess-active"); !ok {
					b.Fatal("missing")
				}
			}
		})
		b.Run(fmt.Sprintf("UpdateRowOnly/%dSessions", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := st.updateSession("sess-active", func(s *agentproto.Session) { s.MessageCount++ }); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("UpdateWithSnapshot/%dSessions", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := st.UpdateSession("sess-active", func(s *agentproto.Session) { s.MessageCount++ }); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("Snapshot/%dSessions", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = st.Snapshot()
			}
		})
		b.Run(fmt.Sprintf("CreateAndDelete/%dSessions", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				sess, _, err := st.CreateSession("proj-scale", "new", "gpt-5.4", "medium")
				if err != nil {
					b.Fatal(err)
				}
				if _, _, err := st.DeleteSession(sess.ID); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
