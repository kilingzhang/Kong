//go:build !ios && !android

package kongdb

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// labelCase pairs a raw source/kind label with the value the store must persist.
// The table is the oracle: expectations are written out, not derived from the
// normalisers under test.
type labelCase struct{ raw, stored string }

func peerSourceCases() []labelCase {
	return []labelCase{
		{"icloud", "icloud"}, {" ICloud\t", "icloud"}, {"ssh", "ssh"}, {"SSH ", "ssh"},
		{"paired", "paired"}, {"user", "paired"}, {"", "paired"}, {"tailscale", "paired"},
	}
}

func pairedKindCases() []labelCase {
	return []labelCase{
		{"icloud", "icloud"}, {" ICLOUD ", "icloud"}, {"paired", "paired"},
		{"", "paired"}, {"desktop", "paired"}, {"icloud2", "paired"},
	}
}

// genRowID draws an id from a small pool so upserts collide; padded variants
// name the same row because every accessor trims ids.
func genRowID() *rapid.Generator[string] {
	return rapid.SampledFrom([]string{"a", "b", "c", "d", " a", "b ", "\tc\n", "A"})
}

// --- node identity ---

func genNodeIdentity() *rapid.Generator[NodeIdentity] {
	return rapid.Custom(func(t *rapid.T) NodeIdentity {
		return NodeIdentity{
			HostID:        genEdgeText().Draw(t, "host"),
			IrohSecretHex: genEdgeText().Draw(t, "iroh"),
			CreatedAtMs:   genStampMs().Draw(t, "created"),
			UpdatedAtMs:   genStampMs().Draw(t, "updated"),
		}
	})
}

// TestProp_NodeIdentityMatchesSingletonModel: the identity table behaves like one
// optional record. An upsert replaces every field except the first creation time.
func TestProp_NodeIdentityMatchesSingletonModel(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		var model *NodeIdentity
		rt.Repeat(map[string]func(*rapid.T){
			"upsert": func(rt *rapid.T) {
				in := genNodeIdentity().Draw(rt, "identity")
				expectOK(rt, db.UpsertNodeIdentity(in), "UpsertNodeIdentity")
				if model != nil {
					in.CreatedAtMs = model.CreatedAtMs
				}
				model = &in
			},
			"": func(rt *rapid.T) {
				got, ok, err := db.GetNodeIdentity()
				expectOK(rt, err, "GetNodeIdentity")
				if ok != (model != nil) {
					rt.Fatalf("identity present = %v, model present = %v", ok, model != nil)
				}
				if ok && got != *model {
					rt.Fatalf("identity = %+v, want %+v", got, *model)
				}
				if n := countRows(rt, db, `SELECT COUNT(*) FROM node_identity`); n > 1 {
					rt.Fatalf("node_identity holds %d rows, want at most one", n)
				}
			},
		})
	})
}

// --- peer nodes ---

type peerModel struct{ rows map[string]PeerNodeRow }

// upsert mirrors the documented contract: ids and host ids are trimmed, a blank
// node card becomes "{}", one non-empty host id maps to at most one row (the
// newest writer wins), and created_at is fixed by the first insert of an id.
func (m *peerModel) upsert(in PeerNodeRow, storedSource string) {
	r := in
	r.ID = strings.TrimSpace(r.ID)
	r.HostID = strings.TrimSpace(r.HostID)
	r.Source = storedSource
	if strings.TrimSpace(r.NodeCardJSON) == "" {
		r.NodeCardJSON = "{}"
	}
	if r.HostID != "" {
		for id, old := range m.rows {
			if id != r.ID && old.HostID == r.HostID {
				delete(m.rows, id)
			}
		}
	}
	if old, ok := m.rows[r.ID]; ok {
		r.CreatedAtMs = old.CreatedAtMs
	}
	m.rows[r.ID] = r
}

func (m *peerModel) listed() []PeerNodeRow {
	out := make([]PeerNodeRow, 0, len(m.rows))
	for _, r := range m.rows {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs < out[j].CreatedAtMs
		}
		return out[i].ID < out[j].ID
	})
	return out
}

type peerDraw struct {
	row    PeerNodeRow
	stored string
}

func genPeerDraw() *rapid.Generator[peerDraw] {
	return rapid.Custom(func(t *rapid.T) peerDraw {
		src := rapid.SampledFrom(peerSourceCases()).Draw(t, "source")
		return peerDraw{stored: src.stored, row: PeerNodeRow{
			ID:           genRowID().Draw(t, "id"),
			HostID:       rapid.SampledFrom([]string{"", "", "h1", "h2", " h1 ", "H1"}).Draw(t, "host"),
			Label:        genEdgeText().Draw(t, "label"),
			Source:       src.raw,
			NodeCardJSON: rapid.OneOf(rapid.SampledFrom([]string{"", "  ", "{}"}), genEdgeText()).Draw(t, "card"),
			SSHEndpoint:  genEdgeText().Draw(t, "ssh_endpoint"),
			SSHAgent:     genEdgeText().Draw(t, "ssh_agent"),
			Disabled:     rapid.Bool().Draw(t, "disabled"),
			CreatedAtMs:  genTieMs().Draw(t, "created"),
			UpdatedAtMs:  genStampMs().Draw(t, "updated"),
		}}
	})
}

func peerNodeActions(db *DB, model *peerModel) map[string]func(*rapid.T) {
	return map[string]func(*rapid.T){
		"upsert": func(rt *rapid.T) {
			d := genPeerDraw().Draw(rt, "peer")
			expectOK(rt, db.UpsertPeerNode(d.row), "UpsertPeerNode")
			model.upsert(d.row, d.stored)
		},
		"replace": func(rt *rapid.T) {
			draws := rapid.SliceOfN(genPeerDraw(), 0, 5).Draw(rt, "peers")
			rows := make([]PeerNodeRow, 0, len(draws))
			model.rows = map[string]PeerNodeRow{}
			for _, d := range draws {
				rows = append(rows, d.row)
				model.upsert(d.row, d.stored)
			}
			expectOK(rt, db.ReplacePeerNodes(rows), "ReplacePeerNodes")
		},
		"delete": func(rt *rapid.T) {
			id := genRowID().Draw(rt, "id")
			deleted, err := db.DeletePeerNode(id)
			expectOK(rt, err, "DeletePeerNode")
			_, existed := model.rows[strings.TrimSpace(id)]
			if deleted != existed {
				rt.Fatalf("DeletePeerNode(%q) = %v, model had row = %v", id, deleted, existed)
			}
			delete(model.rows, strings.TrimSpace(id))
		},
		"delete_by_source": func(rt *rapid.T) {
			src := rapid.SampledFrom(peerSourceCases()).Draw(rt, "source")
			n, err := db.DeletePeerNodesBySource(src.raw)
			expectOK(rt, err, "DeletePeerNodesBySource")
			want := 0
			for id, r := range model.rows {
				if r.Source == src.stored {
					delete(model.rows, id)
					want++
				}
			}
			if int(n) != want {
				rt.Fatalf("DeletePeerNodesBySource(%q) removed %d rows, want %d", src.raw, n, want)
			}
		},
	}
}

// TestProp_PeerNodeStoreMatchesModel: after any sequence of upsert, replace,
// delete and delete-by-source writes, ListPeerNodes equals the
// model sorted by (created_at, id), GetPeerNode and GetPeerNodeByHostID agree
// with it for every id and host id, and no two rows share a non-empty host id.
func TestProp_PeerNodeStoreMatchesModel(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		model := &peerModel{rows: map[string]PeerNodeRow{}}
		actions := peerNodeActions(db, model)
		actions[""] = func(rt *rapid.T) {
			got, err := db.ListPeerNodes()
			expectOK(rt, err, "ListPeerNodes")
			want := model.listed()
			if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
				rt.Fatalf("ListPeerNodes = %+v\nwant %+v", got, want)
			}
			for _, id := range []string{"a", "b", "c", "d", " a", "A", "missing"} {
				row, ok, gErr := db.GetPeerNode(id)
				expectOK(rt, gErr, "GetPeerNode")
				wantRow, wantOK := model.rows[strings.TrimSpace(id)]
				if ok != wantOK || row != wantRow {
					rt.Fatalf("GetPeerNode(%q) = (%+v, %v), want (%+v, %v)", id, row, ok, wantRow, wantOK)
				}
			}
			for _, host := range []string{"h1", "h2", " h1", "H1", "", "missing"} {
				row, ok, gErr := db.GetPeerNodeByHostID(host)
				expectOK(rt, gErr, "GetPeerNodeByHostID")
				var wantRow PeerNodeRow
				wantOK := false
				for _, r := range model.rows {
					if clean := strings.TrimSpace(host); clean != "" && r.HostID == clean {
						if wantOK {
							rt.Fatalf("model holds two rows for host id %q", clean)
						}
						wantRow, wantOK = r, true
					}
				}
				if ok != wantOK || row != wantRow {
					rt.Fatalf("GetPeerNodeByHostID(%q) = (%+v, %v), want (%+v, %v)", host, row, ok, wantRow, wantOK)
				}
			}
		}
		rt.Repeat(actions)
	})
}

// TestProp_PaddedRowIDNamesTheSameRow is the shrunk form of a counterexample
// the state machines found: ids were stored verbatim but looked up trimmed, so
// a row written under a padded id could not be fetched or deleted.
// For every padding of an id, a write followed by a delete under any other
// padding of the same id removes the row.
func TestProp_PaddedRowIDNamesTheSameRow(t *testing.T) {
	db := openPropDB(t)
	pad := rapid.SampledFrom([]string{"", " ", "\t", "\n", " \r\n"})
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		core := rapid.StringMatching(`[a-z0-9]{1,8}`).Draw(rt, "id")
		written := pad.Draw(rt, "lead") + core + pad.Draw(rt, "trail")
		asked := pad.Draw(rt, "lead2") + core + pad.Draw(rt, "trail2")

		expectOK(rt, db.UpsertPeerNode(PeerNodeRow{ID: written, Label: "mac", Source: "paired", CreatedAtMs: 1, UpdatedAtMs: 1}), "UpsertPeerNode")
		if _, ok, gErr := db.GetPeerNode(asked); gErr != nil || !ok {
			rt.Fatalf("peer written as %q is not readable as %q (ok=%v, err=%v)", written, asked, ok, gErr)
		}
		removed, err := db.DeletePeerNode(asked)
		expectOK(rt, err, "DeletePeerNode")
		if left := countRows(rt, db, `SELECT COUNT(*) FROM peer_nodes`); !removed || left != 0 {
			rt.Fatalf("peer written as %q survived deletion as %q (deleted=%v, rows left=%d)", written, asked, removed, left)
		}
	})
}
