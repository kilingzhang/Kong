//go:build !ios && !android

package clientcache

import (
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSQLiteClientCacheRoundTripAndLRUEviction(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), FileName)
	st, err := OpenWithLimits(dbPath, 2, 1<<20)
	if err != nil {
		t.Fatalf("open client cache: %v", err)
	}
	defer st.Close()

	wantIdx := CachedNodeIndex{
		NodeID:     "local",
		InstanceID: "inst-1",
		Revision:   42,
		AgentIndex: agentproto.IndexSnapshot{
			Revision: 42,
			Projects: []agentproto.Project{{ID: "p1", Name: "Kong", RootPath: "/tmp/kong"}},
			Sessions: []agentproto.Session{{ID: "s1", ProjectID: "p1", Title: "Cached Thread"}},
		},
	}
	if err := st.SaveNodeIndex(wantIdx); err != nil {
		t.Fatalf("SaveNodeIndex: %v", err)
	}
	nodes, err := st.LoadNodeIndexes()
	if err != nil {
		t.Fatalf("LoadNodeIndexes: %v", err)
	}
	if len(nodes) != 1 || nodes[0].InstanceID != "inst-1" || nodes[0].Revision != 42 || len(nodes[0].AgentIndex.Sessions) != 1 {
		t.Fatalf("unexpected node indexes: %+v", nodes)
	}

	makeSess := func(id, text string) CachedSessionHydrate {
		return CachedSessionHydrate{
			SessionID:  id,
			ServerID:   "local",
			InstanceID: "inst-1",
			LastSeq:    15,
			Hydrate: agentproto.HydrateResult{
				Session: agentproto.Session{ID: id, ProjectID: "p1", Title: id},
				LastSeq: 15,
				Turns: []agentproto.HydrateTurn{{
					TurnID: "t1",
					Status: "completed",
					Items:  []agentproto.TurnItem{{ID: "i1", Kind: "assistant", Text: text, Status: "completed"}},
				}},
			},
		}
	}

	if err := st.SaveSession(makeSess("s1", "hello one")); err != nil {
		t.Fatalf("SaveSession s1: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := st.SaveSession(makeSess("s2", "hello two")); err != nil {
		t.Fatalf("SaveSession s2: %v", err)
	}
	// Touch s1 so s2 becomes the LRU victim when s3 is saved (maxSessions=2).
	time.Sleep(5 * time.Millisecond)
	got1, ok, err := st.LoadSession("s1")
	if err != nil || !ok || got1.LastSeq != 15 || len(got1.Hydrate.Turns) != 1 {
		t.Fatalf("LoadSession s1: ok=%v err=%v got=%+v", ok, err, got1)
	}
	time.Sleep(5 * time.Millisecond)
	if err := st.SaveSession(makeSess("s3", strings.Repeat("payload-", 64))); err != nil {
		t.Fatalf("SaveSession s3: %v", err)
	}
	if _, ok, _ := st.LoadSession("s2"); ok {
		t.Fatal("expected LRU session s2 to be evicted when maxSessions=2 exceeded")
	}
	if _, ok, _ := st.LoadSession("s1"); !ok {
		t.Fatal("expected recently accessed s1 to remain cached")
	}
	if _, ok, _ := st.LoadSession("s3"); !ok {
		t.Fatal("expected newly saved s3 to remain cached")
	}
}

func TestCopiesOfChatsThatAreGoneAreRemoved(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for id, server := range map[string]string{"@host:a/kept": "host:a", "@host:a/gone": "host:a", "@host:b/other": "host:b", "here": "local"} {
		if err := st.SaveSession(CachedSessionHydrate{SessionID: id, ServerID: server, Hydrate: agentproto.HydrateResult{Session: agentproto.Session{ID: id}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.KeepSessions("host:a", map[string]bool{"@host:a/kept": true}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"@host:a/kept": true, "@host:a/gone": false, "@host:b/other": true, "here": true} {
		if _, ok, err := st.LoadSession(id); err != nil || ok != want {
			t.Errorf("%s: has a copy %v, want %v (%v)", id, ok, want, err)
		}
	}
}

func TestTasksOfAComputerStayWithIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"host:a", "host:b"} {
		if err := st.SaveNodeIssues(id, []agentproto.IssueSummary{{ID: "old"}}); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveNodeIssues(id, []agentproto.IssueSummary{{ID: "i1", Number: 7, Title: "Of " + id}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.DeleteNodeIndex("host:b"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := st.LoadNodeIssues()
	if err != nil || len(got) != 1 || len(got["host:a"]) != 1 || got["host:a"][0].Title != "Of host:a" {
		t.Fatalf("read back %+v (%v), want the last copy of host:a's tasks only", got, err)
	}
}

func TestDeleteNodeIndexAlsoDeletesNodeSessions(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), FileName)
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open client cache: %v", err)
	}
	defer st.Close()

	for _, id := range []string{"host:stale", "host:keep"} {
		if err := st.SaveNodeIndex(CachedNodeIndex{
			NodeID:     id,
			InstanceID: "inst-" + id,
			Revision:   1,
			AgentIndex: agentproto.IndexSnapshot{Revision: 1},
		}); err != nil {
			t.Fatalf("SaveNodeIndex %s: %v", id, err)
		}
		if err := st.SaveSession(CachedSessionHydrate{
			SessionID:  "@" + id + "/sess-1",
			ServerID:   id,
			InstanceID: "inst-" + id,
			Hydrate:    agentproto.HydrateResult{Session: agentproto.Session{ID: "@" + id + "/sess-1"}},
		}); err != nil {
			t.Fatalf("SaveSession %s: %v", id, err)
		}
	}

	if err := st.DeleteNodeIndex("host:stale"); err != nil {
		t.Fatalf("DeleteNodeIndex: %v", err)
	}

	nodes, err := st.LoadNodeIndexes()
	if err != nil {
		t.Fatalf("LoadNodeIndexes: %v", err)
	}
	if len(nodes) != 1 || nodes[0].NodeID != "host:keep" {
		t.Fatalf("remaining node indexes = %+v, want only host:keep", nodes)
	}
	if _, ok, err := st.LoadSession("@host:stale/sess-1"); err != nil || ok {
		t.Fatalf("expected stale node session deleted, got ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.LoadSession("@host:keep/sess-1"); err != nil || !ok {
		t.Fatalf("expected kept node session intact, got ok=%v err=%v", ok, err)
	}
}
