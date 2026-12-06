//go:build !ios && !android

package kongdb

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// genConfigKey draws from a small pool; padded variants alias the trimmed key.
func genConfigKey() *rapid.Generator[string] {
	return rapid.SampledFrom([]string{"k1", "k2", " k1", "k2\t", "", "K1", "node_config"})
}

// TestProp_ConfigStoreMatchesModel: configs is a map from trimmed key to the
// last row put under it. Revisions below 1 are stored as 1, the origin host id
// is trimmed, the JSON payload is kept byte for byte, deleting a missing key is
// a no-op, and keys that differ after trimming never see each other's rows.
func TestProp_ConfigStoreMatchesModel(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		model := map[string]ConfigRow{}
		rt.Repeat(map[string]func(*rapid.T){
			"put": func(rt *rapid.T) {
				row := ConfigRow{
					Key:          genConfigKey().Draw(rt, "key"),
					Revision:     rapid.Int64Range(-2, 6).Draw(rt, "revision"),
					OriginHostID: genEdgeText().Draw(rt, "origin"),
					UpdatedAtMs:  genStampMs().Draw(rt, "updated"),
					ValueJSON:    genEdgeText().Draw(rt, "value"),
				}
				expectOK(rt, db.PutConfig(row), "PutConfig")
				row.Key = strings.TrimSpace(row.Key)
				row.OriginHostID = strings.TrimSpace(row.OriginHostID)
				if row.Revision < 1 {
					row.Revision = 1
				}
				model[row.Key] = row
			},
			"delete": func(rt *rapid.T) {
				key := genConfigKey().Draw(rt, "key")
				expectOK(rt, db.DeleteConfig(key), "DeleteConfig")
				delete(model, strings.TrimSpace(key))
			},
			"": func(rt *rapid.T) {
				for _, key := range []string{"k1", "k2", " k1", "k2\t", "", "K1", "node_config", "missing"} {
					got, ok, err := db.GetConfig(key)
					expectOK(rt, err, "GetConfig")
					want, wantOK := model[strings.TrimSpace(key)]
					if ok != wantOK || got != want {
						rt.Fatalf("GetConfig(%q) = (%+v, %v), want (%+v, %v)", key, got, ok, want, wantOK)
					}
				}
				if n := countRows(rt, db, `SELECT COUNT(*) FROM configs`); n != len(model) {
					rt.Fatalf("configs holds %d rows, model holds %d", n, len(model))
				}
			},
		})
	})
}

// genJSONValue draws a JSON document: scalars, and maps and lists of them.
func genJSONValue() *rapid.Generator[any] {
	scalar := rapid.OneOf(
		rapid.Just[any](nil),
		rapid.Map(rapid.Bool(), func(v bool) any { return v }),
		rapid.Map(rapid.Int64Range(-1<<40, 1<<40), func(v int64) any { return v }),
		rapid.Map(rapid.String(), func(v string) any { return v }),
	)
	return rapid.OneOf(
		scalar,
		rapid.Map(rapid.SliceOfN(scalar, 0, 4), func(v []any) any { return v }),
		rapid.Map(rapid.MapOfN(rapid.String(), scalar, 0, 4), func(v map[string]any) any { return v }),
	)
}

// TestProp_ConfigJSONRoundTrip: PutConfigJSON followed by GetConfigJSON yields
// exactly what encoding/json itself would yield for the same value, so the
// store adds no loss on top of JSON.
func TestProp_ConfigJSONRoundTrip(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		val := genJSONValue().Draw(rt, "value")
		expectOK(rt, db.PutConfigJSON("doc", 3, "host", 7, val), "PutConfigJSON")

		raw, err := json.Marshal(val)
		expectOK(rt, err, "json.Marshal")
		var want any
		expectOK(rt, json.Unmarshal(raw, &want), "json.Unmarshal")

		var got any
		row, ok, err := db.GetConfigJSON("doc", &got)
		expectOK(rt, err, "GetConfigJSON")
		if !ok || !reflect.DeepEqual(got, want) {
			rt.Fatalf("GetConfigJSON = (%#v, %v), want %#v", got, ok, want)
		}
		if row.ValueJSON != string(raw) || row.Revision != 3 || row.OriginHostID != "host" || row.UpdatedAtMs != 7 {
			rt.Fatalf("stored config row = %+v, want json %s rev 3 origin host updated 7", row, raw)
		}
	})
}

type engineStateKey struct{ engine, session string }

type engineStateVal struct {
	data    string
	updated int64
}

// TestProp_EngineSessionStateMatchesModel: engine_session_states is a map from
// trimmed (engine, session id) to the last payload put. The metadata accessor
// reports the payload's exact byte length (not its rune count, and not cut at a
// NUL byte), and rows of one engine are invisible under another engine or
// session id.
func TestProp_EngineSessionStateMatchesModel(t *testing.T) {
	db := openPropDB(t)
	engines := []string{"claude", "codex", " claude "}
	sessions := []string{"s1", "s1 ", ""}
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		model := map[engineStateKey]engineStateVal{}
		keyOf := func(engine, session string) engineStateKey {
			return engineStateKey{strings.TrimSpace(engine), strings.TrimSpace(session)}
		}
		rt.Repeat(map[string]func(*rapid.T){
			"put": func(rt *rapid.T) {
				engine := rapid.SampledFrom(engines).Draw(rt, "engine")
				session := rapid.SampledFrom(sessions).Draw(rt, "session")
				data := genEdgeText().Draw(rt, "data")
				updated := genStampMs().Draw(rt, "updated")
				expectOK(rt, db.PutEngineSessionState(engine, session, data, updated), "PutEngineSessionState")
				model[keyOf(engine, session)] = engineStateVal{data, updated}
			},
			"delete": func(rt *rapid.T) {
				engine := rapid.SampledFrom(engines).Draw(rt, "engine")
				session := rapid.SampledFrom(sessions).Draw(rt, "session")
				expectOK(rt, db.DeleteEngineSessionState(engine, session), "DeleteEngineSessionState")
				delete(model, keyOf(engine, session))
			},
			"": func(rt *rapid.T) {
				for _, engine := range append([]string{"missing"}, engines...) {
					for _, session := range sessions {
						want, wantOK := model[keyOf(engine, session)]
						data, updated, ok, err := db.GetEngineSessionState(engine, session)
						expectOK(rt, err, "GetEngineSessionState")
						if ok != wantOK || data != want.data || updated != want.updated {
							rt.Fatalf("GetEngineSessionState(%q, %q) = (%q, %d, %v), want (%q, %d, %v)",
								engine, session, data, updated, ok, want.data, want.updated, wantOK)
						}
						metaUpdated, size, metaOK, err := db.GetEngineSessionStateMeta(engine, session)
						expectOK(rt, err, "GetEngineSessionStateMeta")
						if metaOK != wantOK || metaUpdated != want.updated || size != int64(len(want.data)) {
							rt.Fatalf("GetEngineSessionStateMeta(%q, %q) = (%d, %d bytes, %v), want (%d, %d bytes, %v)",
								engine, session, metaUpdated, size, metaOK, want.updated, len(want.data), wantOK)
						}
					}
				}
				if n := countRows(rt, db, `SELECT COUNT(*) FROM engine_session_states`); n != len(model) {
					rt.Fatalf("engine_session_states holds %d rows, model holds %d", n, len(model))
				}
			},
		})
	})
}

// TestProp_TurnOverlayStoreMatchesModel: turn_overlays is a map from the exact
// (scope id, item id) pair to the last payload, and ListAllTurnOverlays returns
// it ordered by scope id then item id in byte order.
func TestProp_TurnOverlayStoreMatchesModel(t *testing.T) {
	db := openPropDB(t)
	ids := rapid.SampledFrom([]string{"", "a", "b", " a", "a ", "A", "é", "a\x00", "\xff"})
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		model := map[[2]string]TurnOverlayRow{}
		rt.Repeat(map[string]func(*rapid.T){
			"put": func(rt *rapid.T) {
				row := TurnOverlayRow{
					ScopeID:     ids.Draw(rt, "scope"),
					ItemID:      ids.Draw(rt, "item"),
					DataJSON:    genEdgeText().Draw(rt, "data"),
					UpdatedAtMs: genStampMs().Draw(rt, "updated"),
				}
				expectOK(rt, db.PutTurnOverlay(row.ScopeID, row.ItemID, row.DataJSON, row.UpdatedAtMs), "PutTurnOverlay")
				model[[2]string{row.ScopeID, row.ItemID}] = row
			},
			"": func(rt *rapid.T) {
				want := make([]TurnOverlayRow, 0, len(model))
				for _, row := range model {
					want = append(want, row)
				}
				sort.Slice(want, func(i, j int) bool {
					if want[i].ScopeID != want[j].ScopeID {
						return want[i].ScopeID < want[j].ScopeID
					}
					return want[i].ItemID < want[j].ItemID
				})
				got, err := db.ListAllTurnOverlays()
				expectOK(rt, err, "ListAllTurnOverlays")
				if len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
					rt.Fatalf("ListAllTurnOverlays = %+v\nwant %+v", got, want)
				}
			},
		})
	})
}
