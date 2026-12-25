//go:build !ios && !android

package agentsvc

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

func TestStoreSessionUpdatePersistence(t *testing.T) {
	stateDir := t.TempDir()
	s, projectID := newSessionStoreTest(t, stateDir)
	nowMs := int64(1000)
	s.now = func() time.Time { return time.UnixMilli(nowMs) }
	archived := createSessionStoreTestSession(t, s, projectID, "Archived")
	active := createSessionStoreTestSession(t, s, projectID, "Active")
	if _, _, err := s.UpdateSession(archived.ID, func(st *agentproto.Session) {
		st.Status = "archived"
		archivedAt := nowMs
		st.ArchivedAt = &archivedAt
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetProfiles([]agentproto.ExecutionProfile{{ID: "writer"}, {ID: "reviewer"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDismissedWarning("warning"); err != nil {
		t.Fatal(err)
	}
	if err := s.setBackgroundSessionIDs([]string{active.ID}); err != nil {
		t.Fatal(err)
	}
	before := loadSessionStoreTestRows(t, s)
	if len(before.Sessions) != 2 || before.Sessions[0].ID != archived.ID || !before.Sessions[0].Archived {
		t.Fatalf("archived flag or persisted order is wrong: %+v", before.Sessions)
	}
	// A full save would touch the archive even if it replaced the row with identical values.
	execSessionStoreTestSQL(t, s, `CREATE TRIGGER keep_archive BEFORE DELETE ON sessions
		WHEN OLD.archived = 1 BEGIN SELECT RAISE(ABORT, 'archive row must not be rewritten'); END;
		CREATE TRIGGER keep_archive_update BEFORE UPDATE ON sessions
		WHEN OLD.archived = 1 BEGIN SELECT RAISE(ABORT, 'archive row must not be rewritten'); END;`)

	nowMs = 2000
	updated, snap, err := s.UpdateSession(active.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.UserSelection.ProviderInstanceID = "codex:secondary"
		started := nowMs
		st.TurnStartedAt = &started
	})
	if err != nil {
		t.Fatal(err)
	}
	wantRev := before.Meta.Revision + 1
	if updated.UpdatedAt != nowMs || snap.Revision != wantRev || len(snap.ArchivedSessions) != 1 {
		t.Fatalf("update returned session timestamp %d, index revision %d and %d archive rows", updated.UpdatedAt, snap.Revision, len(snap.ArchivedSessions))
	}
	after := loadSessionStoreTestRows(t, s)
	wantMeta := before.Meta
	wantMeta.Revision = wantRev
	if !reflect.DeepEqual(after.Meta, wantMeta) || !slices.Equal(after.Projects, before.Projects) || !slices.Equal(after.Profiles, before.Profiles) {
		t.Fatalf("update changed unrelated data or wrote the wrong metadata: %+v", after)
	}
	if len(after.Sessions) != 2 || after.Sessions[0] != before.Sessions[0] {
		t.Fatalf("update changed the archived row or persisted order: %+v", after.Sessions)
	}
	row := after.Sessions[1]
	if row.ID != active.ID || row.ProjectID != projectID || row.Provider != agentproto.EngineCodex || row.Status != "running" || row.UpdatedAtMs != nowMs || row.Archived || !row.Background {
		t.Fatalf("updated row = %+v", row)
	}
	cfg, ok, err := s.db.GetConfig("agent_store_meta")
	if err != nil || !ok || cfg.Revision != int64(wantRev) {
		t.Fatalf("metadata row revision = %d, found %t, err %v; want %d", cfg.Revision, ok, err, wantRev)
	}

	// Reject metadata at SQLite after the session write, not before the transaction starts.
	execSessionStoreTestSQL(t, s, `CREATE TRIGGER reject_revision BEFORE UPDATE ON configs
		WHEN OLD.key = 'agent_store_meta' BEGIN SELECT RAISE(ABORT, 'revision rejected'); END;`)
	nowMs = 3000
	_, revision, err := s.updateSession(active.ID, func(st *agentproto.Session) {
		st.Status = "idle"
		*st.TurnStartedAt = nowMs
	})
	if err == nil || !strings.Contains(err.Error(), "revision rejected") || revision != 0 {
		t.Fatalf("failed update returned revision %d, err %v", revision, err)
	}
	if got := s.Snapshot(); !reflect.DeepEqual(got, snap) {
		t.Fatalf("failed update changed the in-memory index: %+v", got)
	}
	if got := loadSessionStoreTestRows(t, s); !reflect.DeepEqual(got, after) {
		t.Fatalf("failed update changed SQLite rows or metadata: %+v", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	assertSessionStoreTestReopens(t, stateDir, snap)
}

func TestStoreSessionLifecyclePersistence(t *testing.T) {
	s, projectID := newSessionStoreTest(t, t.TempDir())
	first := createSessionStoreTestSession(t, s, projectID, "First")
	middle := createSessionStoreTestSession(t, s, projectID, "Middle")
	last := createSessionStoreTestSession(t, s, projectID, "Last")
	before := loadSessionStoreTestRows(t, s)
	if _, _, err := s.DeleteSession(middle.ID); err != nil {
		t.Fatal(err)
	}
	added := createSessionStoreTestSession(t, s, projectID, "Added")
	after := loadSessionStoreTestRows(t, s)
	if len(after.Sessions) != 3 || after.Sessions[0] != before.Sessions[0] || after.Sessions[1] != before.Sessions[2] || after.Sessions[2].ID != added.ID {
		t.Fatalf("delete/append changed siblings or their persisted order: %+v", after.Sessions)
	}
	if after.Meta.Revision != before.Meta.Revision+2 {
		t.Fatalf("delete/append revision = %d, want %d", after.Meta.Revision, before.Meta.Revision+2)
	}

	if err := s.setBackgroundSessionIDs([]string{first.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.setBackgroundSessionIDs([]string{last.ID}); err != nil {
		t.Fatal(err)
	}
	got := loadSessionStoreTestRows(t, s)
	wantRows := slices.Clone(after.Sessions)
	wantRows[1].Background = true
	if !slices.Equal(got.Sessions, wantRows) || got.Meta.Revision != after.Meta.Revision || !slices.Equal(got.Meta.BackgroundSessionIDs, []string{last.ID}) {
		t.Fatalf("background transition changed other row data or index revision: %+v", got)
	}
}

func TestStorePinRebalanceRollback(t *testing.T) {
	stateDir := t.TempDir()
	s, projectID := newSessionStoreTest(t, stateDir)
	first := createSessionStoreTestSession(t, s, projectID, "First")
	second := createSessionStoreTestSession(t, s, projectID, "Second")
	_, before, err := s.UpdateSession(first.ID, func(st *agentproto.Session) {
		pinnedAt := st.CreatedAt
		st.PinnedAt = &pinnedAt
		st.PinOrderKey = "legacy-key"
	})
	if err != nil {
		t.Fatal(err)
	}
	s.db.SetFailWritesForTest(true)
	_, _, err = s.SetSessionPinned(second.ID, true)
	s.db.SetFailWritesForTest(false)
	if err == nil {
		t.Fatal("rebalance unexpectedly persisted during SQLite failure")
	}
	if got := s.Snapshot(); !reflect.DeepEqual(got, before) {
		t.Fatalf("failed rebalance changed sessions or revision: %+v", got)
	}
	_, after, err := s.SetSessionPinned(second.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	assertSessionStoreTestOrder(t, agentproto.SortPinnedSessions(after.Sessions), []string{first.ID, second.ID})
	if after.Revision != before.Revision+1 {
		t.Fatalf("rebalance revision = %d, want %d", after.Revision, before.Revision+1)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	assertSessionStoreTestReopens(t, stateDir, after)
}

func TestStoreRetriesBulkSessionWrite(t *testing.T) {
	s, projectID := newSessionStoreTest(t, t.TempDir())
	first := createSessionStoreTestSession(t, s, projectID, "First")
	second := createSessionStoreTestSession(t, s, projectID, "Second")
	other := createSessionStoreTestSession(t, s, projectID, "Other")
	before := loadSessionStoreTestRows(t, s)
	s.db.SetFailWritesForTest(true)
	failedSnap, failed := s.FailSessions([]string{first.ID, second.ID}, "provider stopped")
	s.db.SetFailWritesForTest(false)
	if len(failed) != 2 || failedSnap.Revision != before.Meta.Revision+1 {
		t.Fatalf("failed disk write must not hide the provider exit in memory: %+v", failedSnap)
	}
	if got := loadSessionStoreTestRows(t, s); !reflect.DeepEqual(got, before) {
		t.Fatalf("failed bulk write changed the database: %+v", got)
	}
	_, revision, err := s.updateSession(other.ID, func(st *agentproto.Session) { st.Status = "running" })
	if err != nil || revision != failedSnap.Revision+1 {
		t.Fatalf("update returned revision %d, err %v", revision, err)
	}
	got := loadSessionStoreTestRows(t, s)
	if got.Meta.Revision != revision || len(got.Sessions) != 3 || got.Sessions[0].Status != "error" || got.Sessions[1].Status != "error" || got.Sessions[2].Status != "running" {
		t.Fatalf("successful write did not persist earlier bulk changes: %+v", got)
	}
}

func TestStoreSnapshotOrderAndOwnership(t *testing.T) {
	s, err := NewStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	archiveEarly, archiveLate, settledAt := int64(10), int64(20), int64(30)
	s.projects = []agentproto.Project{
		{ID: "project", TrackedRepos: []string{"repo"}},
		{ID: "hidden", ArchivedAt: &archiveEarly},
	}
	s.sessions = []agentproto.Session{
		{ID: "active-b", ProjectID: "project", UpdatedAt: 3},
		{ID: "active-a", ProjectID: "project", UpdatedAt: 3},
		{ID: "active-old", ProjectID: "project", UpdatedAt: 1},
		{ID: "archive-early", ProjectID: "project", ArchivedAt: &archiveEarly, UpdatedAt: 4},
		{ID: "archive-old", ProjectID: "project", ArchivedAt: &archiveLate, UpdatedAt: 1},
		{ID: "archive-b", ProjectID: "project", ArchivedAt: &archiveLate, UpdatedAt: 2},
		{ID: "archive-a", ProjectID: "project", ArchivedAt: &archiveLate, UpdatedAt: 2, LastSettledAt: &settledAt,
			SessionBackgroundState: agentproto.SessionBackgroundState{TurnStall: &agentproto.SessionStallState{Kind: "test"}}},
		{ID: "hidden-active", ProjectID: "hidden"},
		{ID: "hidden-archive", ProjectID: "hidden", ArchivedAt: &archiveLate},
	}
	snap := s.Snapshot()
	assertSessionStoreTestOrder(t, snap.Sessions, []string{"active-a", "active-b", "active-old"})
	assertSessionStoreTestOrder(t, snap.ArchivedSessions, []string{"archive-a", "archive-b", "archive-old", "archive-early"})
	wantActive := snap
	wantActive.ArchivedSessions = nil
	if active := s.snapshotActive(); !reflect.DeepEqual(active, wantActive) {
		t.Fatalf("active-only index did not match the active portion of the full index: %+v", active)
	}
	snap.Projects[0].TrackedRepos[0] = "changed"
	*snap.ArchivedSessions[0].ArchivedAt = 99
	*snap.ArchivedSessions[0].LastSettledAt = 99
	snap.ArchivedSessions[0].TurnStall.Kind = "changed"
	got := s.Snapshot()
	archive := got.ArchivedSessions[0]
	if got.Projects[0].TrackedRepos[0] != "repo" || *archive.ArchivedAt != 20 || *archive.LastSettledAt != 30 || archive.TurnStall.Kind != "test" {
		t.Fatalf("snapshot aliases Store fields: project %+v archive %+v", got.Projects[0], archive)
	}
	if _, revision, err := s.updateSession("active-a", func(st *agentproto.Session) { st.Status = "running" }); err != nil || revision != got.Revision+1 {
		t.Fatalf("in-memory update returned revision %d, err %v", revision, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.updateSession("active-a", func(st *agentproto.Session) { st.Status = "idle" }); !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("update after close returned %v, want ErrStoreClosed", err)
	}
}

func newSessionStoreTest(t *testing.T, stateDir string) (*Store, string) {
	t.Helper()
	s, err := NewStore(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	p, _, _, err := s.AddProject("Workspace", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s, p.ID
}

// assertSessionStoreTestReopens opens the store again and wants what it held.
// The revision in the file must be the one of want; the reopened store may count
// on from the clock, which has passed that revision on a slow computer.
func assertSessionStoreTestReopens(t *testing.T, stateDir string, want agentproto.IndexSnapshot) {
	t.Helper()
	reopened, err := NewStore(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if saved := loadSessionStoreTestRows(t, reopened).Meta.Revision; saved != want.Revision {
		t.Fatalf("saved revision = %d, want %d", saved, want.Revision)
	}
	got := reopened.Snapshot()
	if got.Revision < want.Revision {
		t.Fatalf("reopened revision = %d, want at least %d", got.Revision, want.Revision)
	}
	got.Revision = want.Revision
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reopened index = %+v\nwant %+v", got, want)
	}
}

func createSessionStoreTestSession(t *testing.T, s *Store, projectID, title string) agentproto.Session {
	t.Helper()
	sess, _, err := s.CreateSession(projectID, title, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func loadSessionStoreTestRows(t *testing.T, s *Store) kongdb.AgentStoreState {
	t.Helper()
	rows, err := s.db.LoadAgentStore()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func execSessionStoreTestSQL(t *testing.T, s *Store, stmt string) {
	t.Helper()
	db, err := sql.Open("sqlite", s.db.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatal(err)
	}
}

func assertSessionStoreTestOrder(t *testing.T, sessions []agentproto.Session, want []string) {
	t.Helper()
	got := make([]string, len(sessions))
	for i, sess := range sessions {
		got[i] = sess.ID
	}
	if !slices.Equal(got, want) {
		t.Fatalf("session order = %v, want %v", got, want)
	}
}

func TestStoreSetSessionsSettledAtomic(t *testing.T) {
	stateDir := t.TempDir()
	s, projectID := newSessionStoreTest(t, stateDir)
	nowMs := int64(5_000_000)
	s.now = func() time.Time { return time.UnixMilli(nowMs) }

	parent := createSessionStoreTestSession(t, s, projectID, "Parent")
	childA := createSessionStoreTestSession(t, s, projectID, "Child A")
	childB := createSessionStoreTestSession(t, s, projectID, "Child B")
	archived := createSessionStoreTestSession(t, s, projectID, "Archived")

	if _, _, err := s.SetSessionPinned(parent.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UpdateSession(childA.ID, func(st *agentproto.Session) {
		st.HasUnread = true
		st.LastUnreadKey = "turn:1"
	}); err != nil {
		t.Fatal(err)
	}
	_, before, err := s.UpdateSession(archived.ID, func(st *agentproto.Session) {
		st.Status = "archived"
		arch := nowMs
		st.ArchivedAt = &arch
	})
	if err != nil {
		t.Fatal(err)
	}

	// Missing primary session returns ErrSessionNotFound.
	if _, _, err := s.SetSessionsSettled([]string{"missing", childA.ID}, true); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for missing primary, got %v", err)
	}

	// DB write failure rolls back all in-memory sessions and revision cleanly.
	nowMs = 6_000_000
	s.db.SetFailWritesForTest(true)
	_, _, err = s.SetSessionsSettled([]string{parent.ID, childA.ID, childB.ID}, true)
	s.db.SetFailWritesForTest(false)
	if err == nil {
		t.Fatal("expected SetSessionsSettled to fail on write error")
	}
	if got := s.Snapshot(); !reflect.DeepEqual(got, before) {
		t.Fatalf("failed atomic settle leaked into store snapshot: %+v", got)
	}

	// Atomic settle bumps revision once, shares SettledAt, clears pin/unread, and skips missing/archived secondaries.
	nowMs = 7_000_000
	settled, after, err := s.SetSessionsSettled([]string{parent.ID, childA.ID, "missing", archived.ID, childB.ID, childA.ID}, true)
	if err != nil {
		t.Fatalf("SetSessionsSettled: %v", err)
	}
	if after.Revision != before.Revision+1 {
		t.Fatalf("expected single revision bump %d -> %d, got %d", before.Revision, before.Revision+1, after.Revision)
	}
	if len(settled) != 3 || settled[0].ID != parent.ID || settled[1].ID != childA.ID || settled[2].ID != childB.ID {
		t.Fatalf("unexpected settled sessions returned: %+v", settled)
	}
	for _, sess := range settled {
		if sess.SettledAt == nil || *sess.SettledAt != nowMs || sess.PinnedAt != nil || sess.PinOrderKey != "" || sess.HasUnread {
			t.Fatalf("session %s did not settle cleanly: %+v", sess.ID, sess)
		}
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	assertSessionStoreTestReopens(t, stateDir, after)
}

func TestStoreClearSessionsUnreadAtomic(t *testing.T) {
	stateDir := t.TempDir()
	s, projectID := newSessionStoreTest(t, stateDir)
	s1 := createSessionStoreTestSession(t, s, projectID, "Parent")
	s2 := createSessionStoreTestSession(t, s, projectID, "Child A")
	s3 := createSessionStoreTestSession(t, s, projectID, "Child B")
	for _, id := range []string{s1.ID, s2.ID, s3.ID} {
		if _, _, err := s.UpdateSession(id, func(st *agentproto.Session) {
			st.HasUnread = true
			st.LastUnreadKey = "turn:1"
		}); err != nil {
			t.Fatal(err)
		}
	}
	before := s.Snapshot()

	if _, _, err := s.ClearSessionsUnread([]string{"missing", s2.ID}); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for missing primary, got %v", err)
	}

	s.db.SetFailWritesForTest(true)
	_, _, err := s.ClearSessionsUnread([]string{s1.ID, s2.ID, s3.ID})
	s.db.SetFailWritesForTest(false)
	if err == nil {
		t.Fatal("expected write error")
	}
	if got := s.Snapshot(); !reflect.DeepEqual(got, before) {
		t.Fatalf("failed batch clear unread leaked into store: %+v", got)
	}

	updated, after, err := s.ClearSessionsUnread([]string{s1.ID, s2.ID, "missing", s3.ID})
	if err != nil {
		t.Fatalf("ClearSessionsUnread: %v", err)
	}
	if after.Revision != before.Revision+1 {
		t.Fatalf("expected single revision bump %d -> %d, got %d", before.Revision, before.Revision+1, after.Revision)
	}
	if len(updated) != 3 {
		t.Fatalf("expected 3 updated sessions, got %d", len(updated))
	}
	for _, sess := range updated {
		if sess.HasUnread || sess.AckedUnreadKey != "turn:1" {
			t.Fatalf("unread not cleared cleanly on %s: %+v", sess.ID, sess)
		}
	}
}
