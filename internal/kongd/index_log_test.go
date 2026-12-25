//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// indexClient is a client that follows an index by its deltas.
type indexClient struct {
	index  agentproto.IndexSnapshot
	cursor kongproto.PeerIndexCursor
}

func (c *indexClient) take(t *testing.T, log *indexLog, omitArchived bool) {
	t.Helper()
	if delta, ok := log.catchUp(c.cursor, omitArchived); ok {
		next, applied := agentproto.ApplyIndexDelta(c.index, delta)
		if !applied {
			t.Fatalf("the catch up from %d does not fit: %+v", c.cursor.Revision, delta)
		}
		c.index = next
	} else {
		c.index = log.whole(omitArchived)
	}
	c.cursor = log.cursor()
}

// indexRows are rows in the form they have after they were read from JSON.
func indexRows(ids ...string) []agentproto.Session {
	rows := make([]agentproto.Session, len(ids))
	for i, id := range ids {
		rows[i] = agentproto.Session{
			ID: id, ProjectID: "p", Title: id, UpdatedAt: int64(len(ids) - i),
			Lineage:     agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
			RuntimeMode: agentproto.NormalizeRuntimeMode(""), ProviderThreads: []agentproto.ProviderThreadBinding{},
		}
	}
	return rows
}

func sameIndex(a, b agentproto.IndexSnapshot) bool {
	return slices.EqualFunc(a.Sessions, b.Sessions, func(x, y agentproto.Session) bool { return reflect.DeepEqual(x, y) }) &&
		slices.EqualFunc(a.ArchivedSessions, b.ArchivedSessions, func(x, y agentproto.Session) bool { return reflect.DeepEqual(x, y) }) &&
		slices.EqualFunc(a.Projects, b.Projects, func(x, y agentproto.Project) bool { return reflect.DeepEqual(x, y) })
}

// A client that was away gets each row that changed once, as it is now,
// however often it changed and however long the client was away.
func TestIndexLogTellsWhatChangedSince(t *testing.T) {
	log := &indexLog{}
	log.take(agentproto.IndexSnapshot{Revision: 10, Sessions: indexRows("a", "b", "c", "d")}, "one")
	client := &indexClient{}
	client.take(t, log, true)

	for rev := uint64(11); rev <= 1000; rev++ {
		rows := slices.Clone(log.Index.Sessions)
		rows[1].Title = fmt.Sprintf("title %d", rev)
		if rev == 500 {
			rows = slices.Delete(rows, 3, 4)
		}
		log.take(agentproto.IndexSnapshot{Revision: rev, Sessions: rows}, "one")
	}
	delta, ok := log.catchUp(client.cursor, true)
	if !ok || len(delta.UpsertedSessions) != 1 || delta.UpsertedSessions[0].Title != "title 1000" ||
		!slices.Equal(delta.RemovedSessionIDs, []string{"d"}) || delta.ProjectsReplaced || delta.Revision != 1000 {
		t.Fatalf("wrong delta after 990 changes: ok %v, %+v", ok, delta)
	}
	client.take(t, log, true)
	if !sameIndex(client.index, log.whole(true)) {
		t.Fatalf("the client ends with %+v", client.index)
	}
	if delta, ok := log.catchUp(client.cursor, true); !ok || !upToDate(delta) {
		t.Fatalf("a client with everything gets %+v (ok %v)", delta, ok)
	}

	// A revision that changed nothing only moves the client on.
	if _, news := log.take(agentproto.IndexSnapshot{Revision: 1005, Sessions: log.Index.Sessions}, "one"); news != indexSame {
		t.Fatalf("an equal index is news %v", news)
	}
	if delta, ok := log.catchUp(client.cursor, true); !ok || upToDate(delta) || agentproto.IndexDeltaHasChanges(delta) || delta.Revision != 1005 {
		t.Fatalf("after a revision without changes: %+v (ok %v)", delta, ok)
	}
}

// Contents can change under a revision a client already knows. It cannot tell
// which of the two it has, so it gets them again.
func TestIndexLogChangeUnderTheSameRevision(t *testing.T) {
	log := &indexLog{}
	log.take(agentproto.IndexSnapshot{Revision: 5, Sessions: indexRows("a", "b")}, "one")
	before := &indexClient{}
	before.take(t, log, true)
	rows := slices.Clone(log.Index.Sessions)
	rows[0].BackgroundTaskCount = 2
	delta, news := log.take(agentproto.IndexSnapshot{Revision: 5, Sessions: rows}, "one")
	if news != indexChanged {
		t.Fatalf("news %v", news)
	}
	if next, ok := agentproto.ApplyIndexDelta(before.index, delta); !ok || next.Sessions[0].BackgroundTaskCount != 2 || next.Revision != 5 {
		t.Fatalf("a client that follows live does not get it: %+v (ok %v)", next, ok)
	}
	if delta, ok := log.catchUp(before.cursor, true); !ok || upToDate(delta) || len(delta.UpsertedSessions) != 1 {
		t.Fatalf("a client that was away does not get it: %+v (ok %v)", delta, ok)
	}
	rows = slices.Clone(rows)
	rows[1].Title = "later"
	log.take(agentproto.IndexSnapshot{Revision: 6, Sessions: rows}, "one")
	if delta, ok := log.catchUp(before.cursor, true); !ok || len(delta.UpsertedSessions) != 2 {
		t.Fatalf("after one more change: %+v (ok %v)", delta, ok)
	}
}

// A restarted server goes on from what the process before it stored, so its
// clients need no more than what changed.
func TestIndexLogOutlivesTheServer(t *testing.T) {
	first := &indexLog{}
	first.take(agentproto.IndexSnapshot{Revision: 5, Sessions: indexRows("a", "b", "c")}, "one")
	client := &indexClient{}
	client.take(t, first, true)
	rows := slices.Clone(first.Index.Sessions)
	rows[2].Title = "before the restart"
	first.take(agentproto.IndexSnapshot{Revision: 6, Sessions: rows}, "one")

	raw, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	second := &indexLog{}
	if err := json.Unmarshal(raw, second); err != nil || !second.restored() {
		t.Fatalf("restore: %v", err)
	}
	rows = slices.Clone(rows)
	rows[0].Title = "after the restart"
	if delta, news := second.take(agentproto.IndexSnapshot{Revision: 100, Sessions: rows}, "two"); news != indexChanged || len(delta.UpsertedSessions) != 1 {
		t.Fatalf("the restart is news %v: %+v", news, delta)
	}
	delta, ok := second.catchUp(client.cursor, true)
	if !ok || len(delta.UpsertedSessions) != 2 {
		t.Fatalf("a client of the process before gets %+v (ok %v)", delta, ok)
	}
	client.take(t, second, true)
	if !sameIndex(client.index, second.whole(true)) || client.cursor.InstanceID != "two" {
		t.Fatalf("the client ends with %+v", client)
	}

	// Revisions the stored log never saw, or of a process it does not know,
	// say nothing about what the client has.
	for _, cursor := range []kongproto.PeerIndexCursor{
		{InstanceID: "one", Revision: 7}, {InstanceID: "other", Revision: 6}, {InstanceID: "two", Revision: 101},
		{InstanceID: "two", Revision: 4}, {Revision: 6}, {InstanceID: "two"},
	} {
		if delta, ok := second.catchUp(cursor, true); ok {
			t.Errorf("a client at %+v gets %+v instead of the whole index", cursor, delta)
		}
	}

	// A server that counts from an older revision again starts over.
	if _, news := second.take(agentproto.IndexSnapshot{Revision: 50, Sessions: rows}, "three"); news != indexWhole {
		t.Fatalf("news %v", news)
	}
	if _, news := second.take(agentproto.IndexSnapshot{Revision: 49, Sessions: rows}, "three"); news != indexStale {
		t.Fatalf("an older index of the same process is news %v", news)
	}
}

// A log stored by an earlier version holds only the index.
func TestIndexLogStoredWithoutChanges(t *testing.T) {
	var log indexLog
	raw := `{"host_id":"h","instance_id":"one","agent_index":{"projects":[],"sessions":[{"id":"a"}],"revision":7}}`
	if err := json.Unmarshal([]byte(raw), &log); err != nil || !log.restored() {
		t.Fatalf("restore: %v", err)
	}
	if delta, ok := log.catchUp(kongproto.PeerIndexCursor{InstanceID: "one", Revision: 7}, true); !ok || !upToDate(delta) {
		t.Fatalf("a client at the stored revision gets %+v (ok %v)", delta, ok)
	}
	if _, ok := log.catchUp(kongproto.PeerIndexCursor{InstanceID: "one", Revision: 6}, true); ok {
		t.Fatal("a client from before the stored revision must take the index whole")
	}
	if (&indexLog{}).restored() {
		t.Fatal("an empty document is no log")
	}
}

// The rows a log remembers after they left the index are bounded.
func TestIndexLogForgetsOldRemovals(t *testing.T) {
	log := &indexLog{}
	log.take(agentproto.IndexSnapshot{Revision: 1, Sessions: indexRows("keep")}, "one")
	rev := uint64(1)
	for i := range indexLogRemovals + 10 {
		id := fmt.Sprintf("gone-%d", i)
		rev++
		log.take(agentproto.IndexSnapshot{Revision: rev, Sessions: append(indexRows("keep"), agentproto.Session{ID: id})}, "one")
		rev++
		log.take(agentproto.IndexSnapshot{Revision: rev, Sessions: indexRows("keep")}, "one")
	}
	if n := len(log.Sessions.Removed); n > indexLogRemovals {
		t.Fatalf("%d removals kept", n)
	}
	if _, ok := log.catchUp(kongproto.PeerIndexCursor{InstanceID: "one", Revision: 1}, true); ok {
		t.Fatal("a client from before the forgotten removals must take the index whole")
	}
	if delta, ok := log.catchUp(kongproto.PeerIndexCursor{InstanceID: "one", Revision: rev - 20}, true); !ok || len(delta.RemovedSessionIDs) != 10 {
		t.Fatalf("a recent client gets %d removals (ok %v)", len(delta.RemovedSessionIDs), ok)
	}
}

// Whatever happens to an index and whenever clients look, each ends with
// exactly what the server has.
func TestIndexLogKeepsEveryClientExact(t *testing.T) {
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, 7))
		log := &indexLog{}
		instance, restarts := "server-0", 0
		var active, archived []agentproto.Session
		projects := []agentproto.Project{{ID: "p"}}
		rev, nextID := uint64(rng.IntN(3)), 0
		clients := []*indexClient{{}, {}, {}, {}}
		for step := range 120 {
			before := log.whole(false)
			switch rng.IntN(9) {
			case 0, 1:
				nextID++
				active = append(slices.Clone(active), agentproto.Session{ID: fmt.Sprintf("s%03d", nextID), ProjectID: "p", UpdatedAt: int64(step)})
			case 2, 3, 4:
				if len(active) > 0 {
					active = slices.Clone(active)
					active[rng.IntN(len(active))].Title = fmt.Sprintf("t%d", step)
				}
			case 5:
				if len(active) > 0 {
					i, at := rng.IntN(len(active)), int64(step)
					row := active[i]
					row.ArchivedAt = &at
					active = slices.Delete(slices.Clone(active), i, i+1)
					archived = append(slices.Clone(archived), row)
				}
			case 6:
				if len(archived) > 0 {
					i := rng.IntN(len(archived))
					row := archived[i]
					row.ArchivedAt = nil
					archived = slices.Delete(slices.Clone(archived), i, i+1)
					if rng.IntN(2) == 0 {
						active = append(slices.Clone(active), row)
					}
				}
			case 7:
				projects = []agentproto.Project{{ID: "p", Name: fmt.Sprintf("n%d", step)}}
			case 8:
				restarts++
				instance = fmt.Sprintf("server-%d", restarts)
				raw, _ := json.Marshal(log)
				*log = indexLog{}
				if json.Unmarshal(raw, log) == nil {
					log.restored()
				}
				rev += 1000
			}
			if rng.IntN(5) > 0 || rev == 0 {
				rev++
			}
			delta, news := log.take(agentproto.IndexSnapshot{Revision: rev, Projects: projects, Sessions: active, ArchivedSessions: archived}, instance)
			if news == indexChanged {
				// A client that followed live has the same.
				live, ok := agentproto.ApplyIndexDelta(before, delta)
				if !ok || !sameIndexRows(live, log.whole(false)) {
					t.Fatalf("seed %d step %d: a client that follows live is off (ok %v)", seed, step, ok)
				}
			}
			client := clients[rng.IntN(len(clients))]
			if rng.IntN(3) == 0 {
				client.take(t, log, false)
				if !sameIndexRows(client.index, log.whole(false)) {
					t.Fatalf("seed %d step %d: the client has %+v, the server %+v", seed, step, client.index, log.whole(false))
				}
			}
		}
	}
}

// sameIndexRows compares two indexes without the order of their rows, which a
// client makes itself.
func sameIndexRows(a, b agentproto.IndexSnapshot) bool {
	byID := func(rows []agentproto.Session) []agentproto.Session {
		return slices.SortedFunc(slices.Values(rows), func(x, y agentproto.Session) int {
			if x.ID < y.ID {
				return -1
			}
			return 1
		})
	}
	a.Sessions, b.Sessions = byID(a.Sessions), byID(b.Sessions)
	a.ArchivedSessions, b.ArchivedSessions = byID(a.ArchivedSessions), byID(b.ArchivedSessions)
	return sameIndex(a, b)
}
