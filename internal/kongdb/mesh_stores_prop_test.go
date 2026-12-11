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
			HostID:             genEdgeText().Draw(t, "host"),
			IrohSecretHex:      genEdgeText().Draw(t, "iroh"),
			ICloudAccountScope: genEdgeText().Draw(t, "scope"),
			ICloudTokenID:      genEdgeText().Draw(t, "token"),
			CreatedAtMs:        genStampMs().Draw(t, "created"),
			UpdatedAtMs:        genStampMs().Draw(t, "updated"),
		}
	})
}

// TestProp_NodeIdentityMatchesSingletonModel: the identity table behaves like one
// optional record. An upsert replaces every field except the first creation time,
// an iCloud rebind touches only scope, token and update time, and a rebind with
// no identity row is a no-op that never fabricates an identity.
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
			"rebind": func(rt *rapid.T) {
				scope := genEdgeText().Draw(rt, "scope")
				token := genEdgeText().Draw(rt, "token")
				now := genStampMs().Draw(rt, "now")
				expectOK(rt, db.UpdateICloudBinding(scope, token, now), "UpdateICloudBinding")
				if model != nil {
					model.ICloudAccountScope = strings.TrimSpace(scope)
					model.ICloudTokenID = strings.TrimSpace(token)
					model.UpdatedAtMs = now
				}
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
			AccessToken:  genEdgeText().Draw(t, "access_token"),
			Disabled:     rapid.Bool().Draw(t, "disabled"),
			AuthFailed:   rapid.Bool().Draw(t, "auth_failed"),
			AuthError:    genEdgeText().Draw(t, "auth_error"),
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
		"auth_failure": func(rt *rapid.T) {
			id := genRowID().Draw(rt, "id")
			failed := rapid.Bool().Draw(rt, "failed")
			msg := genEdgeText().Draw(rt, "msg")
			now := genStampMs().Draw(rt, "now")
			expectOK(rt, db.SetPeerNodeAuthFailure(id, failed, msg, now), "SetPeerNodeAuthFailure")
			if r, ok := model.rows[strings.TrimSpace(id)]; ok {
				r.AuthFailed, r.AuthError, r.UpdatedAtMs = failed, strings.TrimSpace(msg), now
				model.rows[r.ID] = r
			}
		},
	}
}

// TestProp_PeerNodeStoreMatchesModel: after any sequence of upsert, replace,
// delete, delete-by-source and auth-failure writes, ListPeerNodes equals the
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

// --- paired devices ---

type pairedModel struct{ rows map[string]PairedDeviceRow }

// upsert mirrors the trust rules of paired_devices: the id is trimmed, only the
// shared iCloud kind may persist a plaintext token, a device-bound iCloud
// credential carries a proof key instead, authz_version is at least 1,
// created_at is fixed by the first insert, and one token hash can never
// authenticate two rows. It reports false when the write must be rejected.
func (m *pairedModel) upsert(in PairedDeviceRow, storedKind string) bool {
	r := in
	r.ID = strings.TrimSpace(r.ID)
	r.DeviceID = strings.TrimSpace(r.DeviceID)
	r.Kind = storedKind
	if storedKind == "icloud" {
		if r.DeviceID != "" {
			r.TokenPlaintext = ""
		} else {
			r.PairingDeviceKey = ""
		}
	} else {
		r.TokenPlaintext = ""
	}
	if r.AuthzVersion <= 0 {
		r.AuthzVersion = 1
	}
	for id, old := range m.rows {
		if id != r.ID && old.TokenSHA256 == r.TokenSHA256 {
			return false
		}
	}
	if old, ok := m.rows[r.ID]; ok {
		r.CreatedAtMs = old.CreatedAtMs
	}
	m.rows[r.ID] = r
	return true
}

func (m *pairedModel) listed() []PairedDeviceRow {
	out := make([]PairedDeviceRow, 0, len(m.rows))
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

type pairedDraw struct {
	row    PairedDeviceRow
	stored string
}

func genPairedDraw() *rapid.Generator[pairedDraw] {
	return rapid.Custom(func(t *rapid.T) pairedDraw {
		kind := rapid.SampledFrom(pairedKindCases()).Draw(t, "kind")
		return pairedDraw{stored: kind.stored, row: PairedDeviceRow{
			ID:               genRowID().Draw(t, "id"),
			TokenSHA256:      rapid.SampledFrom([]string{"t1", "t2", "t3", "t4", "t5", "t6", " t1"}).Draw(t, "token_hash"),
			TokenPlaintext:   rapid.SampledFrom([]string{"", "plain-1", " plain-2 ", "你好"}).Draw(t, "plaintext"),
			Kind:             kind.raw,
			DeviceID:         genEdgeText().Draw(t, "device_id"),
			PairingDeviceKey: rapid.SampledFrom([]string{"", "key-1", " key-2 "}).Draw(t, "device_key"),
			Label:            genEdgeText().Draw(t, "label"),
			ScreenView:       rapid.Bool().Draw(t, "screen_view"),
			DesktopControl:   rapid.Bool().Draw(t, "desktop_control"),
			RemoteExec:       rapid.Bool().Draw(t, "remote_exec"),
			AuthzVersion:     rapid.IntRange(-1, 4).Draw(t, "authz"),
			CreatedAtMs:      genTieMs().Draw(t, "created"),
			LastSeenAtMs:     rapid.Int64Range(0, 1<<41).Draw(t, "last_seen"),
		}}
	})
}

func pairedDeviceActions(db *DB, model *pairedModel) map[string]func(*rapid.T) {
	return map[string]func(*rapid.T){
		"upsert": func(rt *rapid.T) {
			d := genPairedDraw().Draw(rt, "device")
			err := db.UpsertPairedDevice(d.row)
			if model.upsert(d.row, d.stored) {
				expectOK(rt, err, "UpsertPairedDevice")
			} else {
				expectError(rt, err, "UpsertPairedDevice reusing another row's token hash")
			}
		},
		"replace": func(rt *rapid.T) {
			draws := rapid.SliceOfN(genPairedDraw(), 0, 5).Draw(rt, "devices")
			next := &pairedModel{rows: map[string]PairedDeviceRow{}}
			rows := make([]PairedDeviceRow, 0, len(draws))
			accepted := true
			for _, d := range draws {
				rows = append(rows, d.row)
				accepted = accepted && next.upsert(d.row, d.stored)
			}
			err := db.ReplacePairedDevices(rows)
			if accepted {
				expectOK(rt, err, "ReplacePairedDevices")
				model.rows = next.rows
			} else {
				expectError(rt, err, "ReplacePairedDevices with a token hash shared by two ids")
			}
		},
		"revoke": func(rt *rapid.T) {
			id := genRowID().Draw(rt, "id")
			deleted, err := db.DeletePairedDevice(id)
			expectOK(rt, err, "DeletePairedDevice")
			_, existed := model.rows[strings.TrimSpace(id)]
			if deleted != existed {
				rt.Fatalf("DeletePairedDevice(%q) = %v, model had row = %v", id, deleted, existed)
			}
			delete(model.rows, strings.TrimSpace(id))
		},
		"revoke_kind": func(rt *rapid.T) {
			kind := rapid.SampledFrom(pairedKindCases()).Draw(rt, "kind")
			n, err := db.DeletePairedDevicesByKind(kind.raw)
			expectOK(rt, err, "DeletePairedDevicesByKind")
			want := 0
			for id, r := range model.rows {
				if r.Kind == kind.stored {
					delete(model.rows, id)
					want++
				}
			}
			if int(n) != want {
				rt.Fatalf("DeletePairedDevicesByKind(%q) removed %d rows, want %d", kind.raw, n, want)
			}
		},
	}
}

// TestProp_PairedDeviceStoreMatchesModel: ListPairedDevices always equals the
// model sorted by (created_at, id). In particular a revoked id is gone, a
// rejected write changes nothing (a failed replace keeps every earlier
// pairing), and grants, device ids and keys round-trip byte for byte.
// The raw-SQL checks pin the trust rules without going through the accessors:
// no directly paired row and no device-bound iCloud row stores a plaintext
// token, only device-bound iCloud rows carry a proof key, and every token hash
// authenticates exactly one row.
func TestProp_PairedDeviceStoreMatchesModel(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		model := &pairedModel{rows: map[string]PairedDeviceRow{}}
		actions := pairedDeviceActions(db, model)
		actions[""] = func(rt *rapid.T) {
			got, err := db.ListPairedDevices()
			expectOK(rt, err, "ListPairedDevices")
			want := model.listed()
			if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
				rt.Fatalf("ListPairedDevices = %+v\nwant %+v", got, want)
			}
			if n := countRows(rt, db, `SELECT COUNT(*) FROM paired_devices WHERE kind != 'icloud' AND token_plaintext != ''`); n != 0 {
				rt.Fatalf("%d directly paired rows persist a plaintext token", n)
			}
			if n := countRows(rt, db, `SELECT COUNT(*) FROM paired_devices WHERE kind = 'icloud' AND pairing_device_key != '' AND trim(device_id) = ''`); n != 0 {
				rt.Fatalf("%d shared iCloud rows carry a pairing device key", n)
			}
			if n := countRows(rt, db, `SELECT COUNT(*) FROM paired_devices WHERE kind = 'icloud' AND trim(device_id) != '' AND token_plaintext != ''`); n != 0 {
				rt.Fatalf("%d device-bound iCloud rows persist a plaintext token", n)
			}
			if n := countRows(rt, db, `SELECT COUNT(*) FROM paired_devices WHERE kind NOT IN ('icloud', 'paired')`); n != 0 {
				rt.Fatalf("%d rows have a kind outside {icloud, paired}", n)
			}
			total := countRows(rt, db, `SELECT COUNT(*) FROM paired_devices`)
			distinct := countRows(rt, db, `SELECT COUNT(DISTINCT token_sha256) FROM paired_devices`)
			if total != distinct {
				rt.Fatalf("%d rows share %d token hashes", total, distinct)
			}
		}
		rt.Repeat(actions)
	})
}

// TestProp_PaddedRowIDNamesTheSameRow is the shrunk form of a counterexample
// the state machines found: ids were stored verbatim but looked up trimmed, so
// a row written under a padded id could not be fetched, flagged or revoked.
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

		expectOK(rt, db.UpsertPairedDevice(PairedDeviceRow{ID: written, TokenSHA256: "h", Kind: "paired", Label: "phone", CreatedAtMs: 1}), "UpsertPairedDevice")
		revoked, err := db.DeletePairedDevice(asked)
		expectOK(rt, err, "DeletePairedDevice")
		if left := countRows(rt, db, `SELECT COUNT(*) FROM paired_devices`); !revoked || left != 0 {
			rt.Fatalf("paired device written as %q survived revocation as %q (deleted=%v, rows left=%d)", written, asked, revoked, left)
		}

		expectOK(rt, db.UpsertPeerNode(PeerNodeRow{ID: written, Label: "mac", Source: "paired", CreatedAtMs: 1, UpdatedAtMs: 1}), "UpsertPeerNode")
		if _, ok, gErr := db.GetPeerNode(asked); gErr != nil || !ok {
			rt.Fatalf("peer written as %q is not readable as %q (ok=%v, err=%v)", written, asked, ok, gErr)
		}
		expectOK(rt, db.SetPeerNodeAuthFailure(asked, true, "denied", 2), "SetPeerNodeAuthFailure")
		if n := countRows(rt, db, `SELECT COUNT(*) FROM peer_nodes WHERE auth_failed = 1`); n != 1 {
			rt.Fatalf("auth failure for %q did not reach the row written as %q", asked, written)
		}
		removed, err := db.DeletePeerNode(asked)
		expectOK(rt, err, "DeletePeerNode")
		if left := countRows(rt, db, `SELECT COUNT(*) FROM peer_nodes`); !removed || left != 0 {
			rt.Fatalf("peer written as %q survived deletion as %q (deleted=%v, rows left=%d)", written, asked, removed, left)
		}
	})
}
