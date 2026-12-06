//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"sort"
	"sync"
	"testing"

	"pgregory.net/rapid"
)

// agentModel is the in-memory picture of the agent store: ordered sessions,
// ordered projects, profiles in insertion order, and the last committed meta.
type agentModel struct {
	projects   []ProjectRow
	sessions   []SessionRow
	profiles   []ExecutionProfileRow
	meta       AgentStoreMeta
	metaAt     int64
	metaStored bool
}

func (m *agentModel) commitMeta(meta AgentStoreMeta, at int64) {
	m.meta, m.metaAt, m.metaStored = meta, at, true
}

func (m *agentModel) sessionIndex(id string) int {
	return slices.IndexFunc(m.sessions, func(s SessionRow) bool { return s.ID == id })
}

// genAgentMeta draws store metadata. Its strings are valid UTF-8 because the
// meta row is a JSON document and JSON cannot carry other byte sequences.
func genAgentMeta() *rapid.Generator[AgentStoreMeta] {
	text := rapid.OneOf(rapid.SampledFrom([]string{"", "a", " a", "é", "a\x00b"}), rapid.StringN(0, 8, -1))
	return rapid.Custom(func(t *rapid.T) AgentStoreMeta {
		return AgentStoreMeta{
			Revision:             rapid.SampledFrom([]uint64{0, 1, 2, 77, 1 << 62, 1<<64 - 1}).Draw(t, "revision"),
			DismissedWarnings:    rapid.SliceOfN(text, 0, 3).Draw(t, "dismissed"),
			BackgroundSessionIDs: rapid.SliceOfN(text, 0, 3).Draw(t, "background_ids"),
		}
	})
}

func genSession() *rapid.Generator[SessionRow] {
	return rapid.Custom(func(t *rapid.T) SessionRow {
		return SessionRow{
			ID:          genExactID().Draw(t, "id"),
			ProjectID:   genEdgeText().Draw(t, "project"),
			Provider:    rapid.SampledFrom([]string{"codex", "claude", ""}).Draw(t, "provider"),
			Status:      rapid.SampledFrom([]string{"idle", "running", ""}).Draw(t, "status"),
			Archived:    rapid.Bool().Draw(t, "archived"),
			Background:  rapid.Bool().Draw(t, "background"),
			SortOrder:   rapid.IntRange(-1, 3).Draw(t, "sort"),
			DataJSON:    genEdgeText().Draw(t, "data"),
			UpdatedAtMs: rapid.Int64Range(-2, 1<<41).Draw(t, "updated"),
		}
	})
}

func genAgentState() *rapid.Generator[AgentStoreState] {
	genProject := rapid.Custom(func(t *rapid.T) ProjectRow {
		return ProjectRow{
			ID:          genExactID().Draw(t, "id"),
			Name:        genEdgeText().Draw(t, "name"),
			RootPath:    genEdgeText().Draw(t, "root"),
			SortOrder:   rapid.IntRange(-1, 3).Draw(t, "sort"),
			Archived:    rapid.Bool().Draw(t, "archived"),
			DataJSON:    genEdgeText().Draw(t, "data"),
			UpdatedAtMs: rapid.Int64Range(-2, 1<<41).Draw(t, "updated"),
		}
	})
	genProfile := rapid.Custom(func(t *rapid.T) ExecutionProfileRow {
		return ExecutionProfileRow{
			ID:          genExactID().Draw(t, "id"),
			DataJSON:    genEdgeText().Draw(t, "data"),
			UpdatedAtMs: rapid.Int64Range(-2, 1<<41).Draw(t, "updated"),
		}
	})
	return rapid.Custom(func(t *rapid.T) AgentStoreState {
		return AgentStoreState{
			Meta:        genAgentMeta().Draw(t, "meta"),
			Projects:    rapid.SliceOfN(genProject, 0, 4).Draw(t, "projects"),
			Sessions:    rapid.SliceOfN(genSession(), 0, 5).Draw(t, "sessions"),
			Profiles:    rapid.SliceOfN(genProfile, 0, 3).Draw(t, "profiles"),
			UpdatedAtMs: genStampMs().Draw(t, "now"),
		}
	})
}

// agentWholeSaveAction replaces the complete store. Repeated ids in any table
// reject the save and must leave every table and the meta row as they were.
func agentWholeSaveAction(db *DB, m *agentModel) func(*rapid.T) {
	return func(rt *rapid.T) {
		st := genAgentState().Draw(rt, "state")
		err := db.SaveAgentStore(st)
		if hasRepeat(st.Projects, func(r ProjectRow) string { return r.ID }) ||
			hasRepeat(st.Sessions, func(r SessionRow) string { return r.ID }) ||
			hasRepeat(st.Profiles, func(r ExecutionProfileRow) string { return r.ID }) {
			expectError(rt, err, "SaveAgentStore with a repeated id")
			return
		}
		expectOK(rt, err, "SaveAgentStore")
		m.projects = append([]ProjectRow(nil), st.Projects...)
		sort.SliceStable(m.projects, func(i, j int) bool {
			a, b := m.projects[i], m.projects[j]
			return a.SortOrder < b.SortOrder || (a.SortOrder == b.SortOrder && a.ID < b.ID)
		})
		m.sessions = append([]SessionRow(nil), st.Sessions...)
		sort.SliceStable(m.sessions, func(i, j int) bool {
			a, b := m.sessions[i], m.sessions[j]
			return a.SortOrder < b.SortOrder || (a.SortOrder == b.SortOrder && a.ID < b.ID)
		})
		m.profiles = append([]ExecutionProfileRow(nil), st.Profiles...)
		m.commitMeta(st.Meta, st.UpdatedAtMs)
	}
}

func agentSessionActions(db *DB, m *agentModel) map[string]func(*rapid.T) {
	return map[string]func(*rapid.T){
		"insert_session": func(rt *rapid.T) {
			row := genSession().Draw(rt, "session")
			meta, now := genAgentMeta().Draw(rt, "meta"), genStampMs().Draw(rt, "now")
			err := db.SaveAgentSession(row, meta, now, true)
			if m.sessionIndex(row.ID) >= 0 {
				expectError(rt, err, "inserting a session id that already exists")
				return
			}
			expectOK(rt, err, "SaveAgentSession insert")
			m.sessions = append(m.sessions, row)
			m.commitMeta(meta, now)
		},
		"update_session": func(rt *rapid.T) {
			row := genSession().Draw(rt, "session")
			meta, now := genAgentMeta().Draw(rt, "meta"), genStampMs().Draw(rt, "now")
			err := db.SaveAgentSession(row, meta, now, false)
			idx := m.sessionIndex(row.ID)
			if idx < 0 {
				if !errors.Is(err, sql.ErrNoRows) {
					rt.Fatalf("updating a missing session returned %v, want sql.ErrNoRows", err)
				}
				return
			}
			expectOK(rt, err, "SaveAgentSession update")
			m.sessions[idx] = row
			m.commitMeta(meta, now)
		},
		"delete_session": func(rt *rapid.T) {
			id := genExactID().Draw(rt, "id")
			meta, now := genAgentMeta().Draw(rt, "meta"), genStampMs().Draw(rt, "now")
			expectOK(rt, db.DeleteAgentSession(id, meta, now), "DeleteAgentSession")
			if idx := m.sessionIndex(id); idx >= 0 {
				m.sessions = slices.Delete(m.sessions, idx, idx+1)
			}
			m.commitMeta(meta, now)
		},
		"background_flags": func(rt *rapid.T) {
			started := rapid.SliceOfN(genExactID(), 0, 3).Draw(rt, "started")
			finished := rapid.SliceOfN(genExactID(), 0, 3).Draw(rt, "finished")
			meta, now := genAgentMeta().Draw(rt, "meta"), genStampMs().Draw(rt, "now")
			expectOK(rt, db.SaveAgentStoreBackground(meta, now, started, finished), "SaveAgentStoreBackground")
			for i := range m.sessions {
				if slices.Contains(started, m.sessions[i].ID) {
					m.sessions[i].Background = true
				}
				if slices.Contains(finished, m.sessions[i].ID) {
					m.sessions[i].Background = false
				}
			}
			m.commitMeta(meta, now)
		},
	}
}

// checkAgentStore compares LoadAgentStore with the model. Sort positions are
// compared as an order, not as numbers: incremental inserts and deletes leave
// gaps on purpose.
func checkAgentStore(rt *rapid.T, db *DB, m *agentModel) {
	got, err := db.LoadAgentStore()
	expectOK(rt, err, "LoadAgentStore")

	if !sameRows(got.Projects, m.projects) {
		rt.Fatalf("projects = %+v\nwant %+v", got.Projects, m.projects)
	}
	if !sameRows(got.Profiles, m.profiles) {
		rt.Fatalf("profiles = %+v\nwant %+v", got.Profiles, m.profiles)
	}
	if len(got.Sessions) != len(m.sessions) {
		rt.Fatalf("loaded %d sessions, want %d: %+v", len(got.Sessions), len(m.sessions), got.Sessions)
	}
	for i, want := range m.sessions {
		have := got.Sessions[i]
		if i > 0 && have.SortOrder < got.Sessions[i-1].SortOrder {
			rt.Fatalf("session %d sort order %d precedes its predecessor's %d", i, have.SortOrder, got.Sessions[i-1].SortOrder)
		}
		have.SortOrder, want.SortOrder = 0, 0
		if have != want {
			rt.Fatalf("session %d = %+v\nwant %+v", i, have, want)
		}
	}

	wantMeta := AgentStoreMeta{Revision: m.meta.Revision}
	wantMeta.DismissedWarnings = append(wantMeta.DismissedWarnings, m.meta.DismissedWarnings...)
	wantMeta.BackgroundSessionIDs = append(wantMeta.BackgroundSessionIDs, m.meta.BackgroundSessionIDs...)
	if !reflect.DeepEqual(got.Meta, wantMeta) {
		rt.Fatalf("meta = %+v, want %+v", got.Meta, wantMeta)
	}
	row, ok, err := db.GetConfig(agentStoreMetaConfigKey)
	expectOK(rt, err, "GetConfig(agent_store_meta)")
	if ok != m.metaStored {
		rt.Fatalf("meta row present = %v, want %v", ok, m.metaStored)
	}
	if ok {
		wantRev := int64(1)
		if m.meta.Revision >= 1 && m.meta.Revision <= 1<<63-1 {
			wantRev = int64(m.meta.Revision)
		}
		if row.Revision != wantRev || row.UpdatedAtMs != m.metaAt {
			rt.Fatalf("meta row revision/updated = %d/%d, want %d/%d", row.Revision, row.UpdatedAtMs, wantRev, m.metaAt)
		}
	}
}

// TestProp_AgentStoreIncrementalWritesMatchWholeStoreModel: any mix of whole
// store saves and incremental session writes leaves LoadAgentStore equal to a
// plain in-memory model. That covers: a session insert appends to the end of
// the persisted order; an update or background-flag change never moves a row;
// a delete never reorders the rest; projects and sessions load in (sort_order,
// id) order and profiles in insertion order; every successful write commits its
// metadata in the same transaction; and a rejected write (repeated id, insert
// of an existing id, update of a missing id) changes neither rows nor metadata.
func TestProp_AgentStoreIncrementalWritesMatchWholeStoreModel(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		model := &agentModel{}
		actions := agentSessionActions(db, model)
		actions["save_all"] = agentWholeSaveAction(db, model)
		actions[""] = func(rt *rapid.T) { checkAgentStore(rt, db, model) }
		rt.Repeat(actions)
	})
}

// TestProp_ConcurrentSessionInsertsKeepOneTotalOrder: session inserts racing
// from several handles to the same database all succeed (no SQLITE_BUSY leaks
// out), none is lost, and the persisted order assigns every session its own
// position, so a reload never has to guess between two rows.
func TestProp_ConcurrentSessionInsertsKeepOneTotalOrder(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		writers := rapid.IntRange(2, 6).Draw(rt, "writers")
		perWriter := rapid.IntRange(1, 6).Draw(rt, "per_writer")

		errs := make(chan error, writers*perWriter)
		var wg sync.WaitGroup
		for w := range writers {
			handle := db.Clone()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer handle.Close()
				for i := range perWriter {
					id := string(rune('A'+w)) + string(rune('a'+i))
					errs <- handle.SaveAgentSession(SessionRow{ID: id, DataJSON: "{}"}, AgentStoreMeta{Revision: 1}, 1, true)
					if _, lErr := handle.LoadAgentStore(); lErr != nil {
						errs <- lErr
					}
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			expectOK(rt, err, "concurrent session insert")
		}

		st, err := db.LoadAgentStore()
		expectOK(rt, err, "LoadAgentStore")
		if len(st.Sessions) != writers*perWriter {
			rt.Fatalf("%d sessions persisted, want %d", len(st.Sessions), writers*perWriter)
		}
		seen := map[int]string{}
		for _, s := range st.Sessions {
			if other, dup := seen[s.SortOrder]; dup {
				rt.Fatalf("sessions %q and %q share sort position %d", other, s.ID, s.SortOrder)
			}
			seen[s.SortOrder] = s.ID
		}
	})
}
