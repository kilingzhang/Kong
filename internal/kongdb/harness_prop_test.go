//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"sort"
	"testing"

	"pgregory.net/rapid"
)

// propTB is the part of testing.TB that *testing.T and *rapid.T share.
type propTB interface {
	Helper()
	Fatalf(format string, args ...any)
}

// openPropDB opens one kong.db under a fresh temp dir for the whole test.
// Property bodies reuse it and call resetPropDB at the start of every check,
// which keeps a check at a few SQLite statements instead of a full open.
func openPropDB(t *testing.T) *DB {
	t.Helper()
	db, err := OpenStateDir(t.TempDir())
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// propDataTables lists every table that holds store rows (all but schema_migrations).
func propDataTables() []string {
	return []string{
		"node_identity", "peer_nodes", "configs", "projects", "sessions",
		"drafts", "turn_overlays", "engine_session_states",
		"scheduled_tasks", "worktree_leases", "liveactivity_devices", "translation_cache",
		"bots", "bot_routines", "bot_session_marks", "bot_log", "bot_memories", "bot_talk", "bot_activity", "bot_activity_reports", "devices",
		"bot_usage", "bot_convs", "bot_places", "session_digests", "user_traces", "bot_sayings",
		"user_words", "interests", "bot_own_work",
		"room_reads", "room_records", "rooms",
		"lent_workspaces", "peer_notes", "peer_notes_applied",
		"issue_links", "issue_records", "issues", "issue_numbers", "issue_changes",
	}
}

// resetPropDB empties every data table so each rapid check starts from a blank store.
func resetPropDB(t propTB, db *DB) {
	t.Helper()
	db.SetFailWritesForTest(false)
	err := db.withWriteTx(func(tx *sql.Tx) error {
		for _, table := range propDataTables() {
			if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("reset store: %v", err)
	}
}

// countRows counts rows with raw SQL, independent of the store accessors under test.
func countRows(t propTB, db *DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.core.sqlDB.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// genEdgeText draws text that stresses TEXT column round trips: empty and
// whitespace-only values, quotes, NUL bytes, multi-byte runes, and byte
// sequences that are not valid UTF-8.
func genEdgeText() *rapid.Generator[string] {
	return rapid.OneOf(
		rapid.SampledFrom([]string{
			"", " ", "\x00", "a\x00b", "'", `"`, `\`, "%", "你好🚀", "\xff\xfe", " padded ", "\n\t", "{}", "[]",
		}),
		rapid.StringN(0, 24, -1),
		rapid.Map(rapid.SliceOfN(rapid.Byte(), 0, 16), func(b []byte) string { return string(b) }),
	)
}

// genTieMs draws a positive timestamp from a tiny range so list orderings hit ties.
func genTieMs() *rapid.Generator[int64] { return rapid.Int64Range(1, 4) }

// genStampMs draws a positive timestamp; positive values bypass the stores' wall-clock defaults.
func genStampMs() *rapid.Generator[int64] {
	return rapid.OneOf(rapid.Int64Range(1, 6), rapid.Int64Range(1, 1<<41))
}

// sortedKeys returns the map keys in byte order, the order SQLite's BINARY collation uses.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// expectError fails unless a write was rejected.
func expectError(t propTB, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected an error, write was accepted", what)
	}
}

// expectOK fails on any error.
func expectOK(t propTB, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}
