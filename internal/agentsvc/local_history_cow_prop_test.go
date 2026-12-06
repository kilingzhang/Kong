//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// localHistoryModel is the reference for a session's persisted turns: turn IDs
// keep their first-commit order and a re-commit replaces the turn's contents.
type localHistoryModel struct {
	order []string
	text  map[string]string
}

func (m *localHistoryModel) commit(turnID, text string) {
	if _, ok := m.text[turnID]; !ok {
		m.order = append(m.order, turnID)
	}
	m.text[turnID] = text
}

func (m *localHistoryModel) check(t *rapid.T, label string, doc PersistedSessionHistory) {
	t.Helper()
	if len(doc.Turns) != len(m.order) {
		t.Fatalf("%s: %d turns, model has %d", label, len(doc.Turns), len(m.order))
	}
	for i, id := range m.order {
		got := doc.Turns[i]
		if got.TurnID != id || len(got.Items) != 1 || got.Items[0].Text != m.text[id] {
			t.Fatalf("%s: turn %d = %+v, want %s %q", label, i, got, id, m.text[id])
		}
	}
}

func historyTurn(turnID, text string) agentproto.HydrateTurn {
	return agentproto.HydrateTurn{
		TurnID: turnID, Status: "completed",
		Items: []agentproto.TurnItem{{ID: turnID + "-answer", Kind: "assistant", Text: text}},
	}
}

func openHistoryTestDB(t *testing.T) (string, *kongdb.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return dir, db
}

// TestProp_LocalHistoryCopyOnWriteKeepsSnapshotsAndModel checks the contract
// that lets a turn commit share stored turns instead of deep-copying them:
//   - a document handed out by loadSharedLocalHistory never changes afterwards,
//     whatever is committed later (re-committing an existing turn included);
//   - documents from loadLocalHistory are private: scribbling on one is never
//     seen by the next load, and saveLocalHistory never keeps the caller's copy;
//   - the cache, the SQLite row, and a fresh service reading that row all agree
//     with a last-write-wins model of the committed turns.
func TestProp_LocalHistoryCopyOnWriteKeepsSnapshotsAndModel(t *testing.T) {
	const ns, sessionID = LocalHistoryNamespaceClaude, "sess-cow"
	rapid.Check(t, func(rt *rapid.T) {
		dir, db := openHistoryTestDB(t)
		svc := &Service{stateDir: dir, db: db}
		model := &localHistoryModel{text: map[string]string{}}
		type snapshot struct {
			doc  PersistedSessionHistory
			want PersistedSessionHistory
		}
		var snapshots []snapshot
		turnID := rapid.SampledFrom([]string{"t0", "t1", "t2", "t3"})
		text := rapid.StringMatching(`[a-z]{0,6}`)
		rt.Repeat(map[string]func(*rapid.T){
			"commit": func(rt *rapid.T) {
				id, body := turnID.Draw(rt, "turn"), text.Draw(rt, "text")
				svc.commitLocalHistoryTurn(ns, sessionID, historyTurn(id, body), func(doc *PersistedSessionHistory) {
					doc.TurnDiff = body
				})
				model.commit(id, body)
			},
			"saveCallerCopy": func(rt *rapid.T) {
				doc := svc.loadLocalHistory(ns, sessionID)
				id, body := turnID.Draw(rt, "turn"), text.Draw(rt, "text")
				doc.Turns = upsertPersistedTurn(doc.Turns, historyTurn(id, body))
				svc.saveLocalHistory(ns, sessionID, doc)
				model.commit(id, body)
				for i := range doc.Turns {
					doc.Turns[i].Items[0].Text = "caller kept writing"
				}
			},
			"scribbleOnLoad": func(rt *rapid.T) {
				doc := svc.loadLocalHistory(ns, sessionID)
				for i := range doc.Turns {
					doc.Turns[i].TurnID = "scribbled"
					doc.Turns[i].Items[0].Text = "scribbled"
				}
			},
			"takeSharedSnapshot": func(rt *rapid.T) {
				doc := svc.loadSharedLocalHistory(ns, sessionID)
				snapshots = append(snapshots, snapshot{doc: doc, want: clonePersistedSessionHistory(doc)})
			},
			"restart": func(rt *rapid.T) {
				svc = &Service{stateDir: dir, db: db}
			},
			"": func(rt *rapid.T) {
				model.check(rt, "load", svc.loadLocalHistory(ns, sessionID))
				model.check(rt, "fresh service", (&Service{stateDir: dir, db: db}).loadLocalHistory(ns, sessionID))
				for i, snap := range snapshots {
					if !reflect.DeepEqual(snap.doc, snap.want) {
						rt.Fatalf("shared snapshot %d changed after later commits:\n got %+v\nwant %+v", i, snap.doc, snap.want)
					}
				}
			},
		})
	})
}

// TestProof_LocalHistoryRecommitLeavesEarlierSharedDocument enumerates every
// sequence of 1..4 commits over two turn IDs (2+4+8+16 = 30 sequences) and,
// after each prefix, takes a shared document and re-commits every turn it
// holds. The shared document must still read exactly as it did when taken.
func TestProof_LocalHistoryRecommitLeavesEarlierSharedDocument(t *testing.T) {
	const ns, sessionID = LocalHistoryNamespaceFake, "sess-proof"
	ids := []string{"a", "b"}
	for length := 1; length <= 4; length++ {
		for mask := 0; mask < 1<<length; mask++ {
			dir, db := openHistoryTestDB(t)
			svc := &Service{stateDir: dir, db: db}
			for step := 0; step < length; step++ {
				id := ids[(mask>>step)&1]
				svc.commitLocalHistoryTurn(ns, sessionID, historyTurn(id, fmt.Sprintf("v%d", step)), nil)
			}
			shared := svc.loadSharedLocalHistory(ns, sessionID)
			want := clonePersistedSessionHistory(shared)
			for _, turn := range slices.Clone(shared.Turns) {
				svc.commitLocalHistoryTurn(ns, sessionID, historyTurn(turn.TurnID, "overwritten"), nil)
			}
			if !reflect.DeepEqual(shared, want) {
				t.Fatalf("length %d mask %b: shared document changed:\n got %+v\nwant %+v", length, mask, shared, want)
			}
		}
	}
}
