package sqlitero

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// propTB is the part of testing.TB that *testing.T, *testing.F and *rapid.T share.
type propTB interface {
	Helper()
	Fatalf(format string, args ...any)
}

// rowImage is one table row: nil, int64, float64, string or []byte per column.
type rowImage struct {
	rowID int64
	cols  []any
}

func imageOf(v Value) any {
	switch v.kind {
	case Null:
		return nil
	case Int:
		return v.i
	case Float:
		return v.f
	case Text:
		return v.s
	default:
		return v.b
	}
}

func sameCell(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case int64:
		y, ok := b.(int64)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && math.Float64bits(x) == math.Float64bits(y)
	case string:
		y, ok := b.(string)
		return ok && x == y
	case []byte:
		y, ok := b.([]byte)
		return ok && bytes.Equal(x, y)
	}
	return false
}

func describeCell(v any) string {
	switch x := v.(type) {
	case string:
		return fmt.Sprintf("text[%d]%.24q", len(x), x)
	case []byte:
		return fmt.Sprintf("blob[%d]%.12x", len(x), x)
	default:
		return fmt.Sprintf("%T(%v)", v, v)
	}
}

// diffRows returns "" when both row sequences agree, else the first difference.
func diffRows(got, want []rowImage) string {
	if len(got) != len(want) {
		return fmt.Sprintf("reader returned %d rows, driver %d", len(got), len(want))
	}
	for i := range want {
		if got[i].rowID != want[i].rowID {
			return fmt.Sprintf("row %d: reader rowid %d, driver rowid %d", i, got[i].rowID, want[i].rowID)
		}
		if len(got[i].cols) != len(want[i].cols) {
			return fmt.Sprintf("rowid %d: reader has %d columns, driver %d", want[i].rowID, len(got[i].cols), len(want[i].cols))
		}
		for c := range want[i].cols {
			if !sameCell(got[i].cols[c], want[i].cols[c]) {
				return fmt.Sprintf("rowid %d column %d: reader %s, driver %s",
					want[i].rowID, c, describeCell(got[i].cols[c]), describeCell(want[i].cols[c]))
			}
		}
	}
	return ""
}

// openOracle opens the real SQLite driver on path. It is the oracle: every
// expectation in this file is what the driver itself reads back.
func openOracle(t propTB, path string, pageSize int, wal bool) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=synchronous(OFF)&_pragma=wal_autocheckpoint(0)&_pragma=cache_size(8)")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	db.SetMaxOpenConns(1)
	// The page size must be fixed in the file before WAL mode is entered, so
	// set it, materialise the header with VACUUM, and only then switch modes.
	setup := []string{`PRAGMA page_size = ` + strconv.Itoa(pageSize), `VACUUM`}
	if wal {
		setup = append(setup, `PRAGMA journal_mode = WAL`)
	}
	for _, stmt := range setup {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	var gotSize int
	var gotMode string
	if err := db.QueryRow(`PRAGMA page_size`).Scan(&gotSize); err != nil || gotSize != pageSize {
		t.Fatalf("page size = %d (err %v), want %d", gotSize, err, pageSize)
	}
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&gotMode); err != nil || (gotMode == "wal") != wal {
		t.Fatalf("journal mode = %q (err %v), want wal=%v", gotMode, err, wal)
	}
	return db
}

// queryer is satisfied by *sql.DB and *sql.Tx.
type queryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func oracleRows(t propTB, q queryer, table string) []rowImage {
	t.Helper()
	rows, err := q.Query(`SELECT rowid, * FROM ` + table + ` ORDER BY rowid`)
	if err != nil {
		t.Fatalf("driver query: %v", err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		t.Fatalf("driver columns: %v", err)
	}
	var out []rowImage
	for rows.Next() {
		vals := make([]any, len(names))
		ptrs := make([]any, len(names))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("driver scan: %v", err)
		}
		out = append(out, rowImage{rowID: vals[0].(int64), cols: vals[1:]})
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("driver rows: %v", err)
	}
	return out
}

// readerRows scans table with the reader under test, limited to columns 0..maxCol (-1 = all).
func readerRows(t propTB, path, table string, maxCol int) []rowImage {
	t.Helper()
	ro, err := Open(path)
	if err != nil {
		t.Fatalf("sqlitero.Open: %v", err)
	}
	defer ro.Close()
	tbl, ok := ro.Table(table)
	if !ok {
		t.Fatalf("reader does not list table %q", table)
	}
	var out []rowImage
	err = ro.ScanTableCols(tbl.RootPage, maxCol, tbl.RowidAliasCol, func(rowID int64, cols []Value) error {
		img := rowImage{rowID: rowID, cols: make([]any, len(cols))}
		for i, v := range cols {
			img.cols[i] = imageOf(v)
		}
		out = append(out, img)
		return nil
	})
	if err != nil {
		t.Fatalf("ScanTableCols: %v", err)
	}
	return out
}

// dirImage hashes every file in dir, to show that reading changed nothing.
func dirImage(t propTB, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	out := map[string]string{}
	for _, e := range entries {
		raw, rErr := os.ReadFile(filepath.Join(dir, e.Name()))
		info, sErr := e.Info()
		if rErr != nil || sErr != nil {
			t.Fatalf("read %s: %v %v", e.Name(), rErr, sErr)
		}
		out[e.Name()] = fmt.Sprintf("%x %d %s", sha256.Sum256(raw), info.ModTime().UnixNano(), info.Mode())
	}
	return out
}

// fillBytes builds n deterministic bytes without drawing each one from rapid.
func fillBytes(n int, seed byte) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = seed + byte(i*7) + byte(i>>8)
	}
	return out
}

// genCell draws a value of any storage class. Lengths cluster around the page
// size, where a record stops fitting on its b-tree page and spills into
// overflow pages, and reach a few pages beyond it.
func genCell(pageSize int) *rapid.Generator[any] {
	length := rapid.OneOf(
		rapid.IntRange(0, 48),
		rapid.IntRange(max(0, pageSize-80), pageSize+80),
		rapid.IntRange(0, 2*pageSize+600),
	)
	ints := []int64{0, 1, -1, 127, 128, -128, -129, 32767, 32768, -32769, 1 << 23, -(1 << 23) - 1, 1 << 31, -(1 << 31) - 1, 1 << 47, -(1 << 47) - 1, math.MaxInt64, math.MinInt64}
	floats := []float64{0.5, -0.0, 3.0, 1e300, -1e-300, math.Inf(1), math.Inf(-1), math.MaxFloat64, math.SmallestNonzeroFloat64}
	return rapid.Custom(func(t *rapid.T) any {
		switch rapid.IntRange(0, 6).Draw(t, "class") {
		case 0:
			return nil
		case 1:
			return rapid.OneOf(rapid.SampledFrom(ints), rapid.Int64()).Draw(t, "int")
		case 2:
			return rapid.SampledFrom(floats).Draw(t, "float")
		case 3:
			return rapid.StringN(0, 12, -1).Draw(t, "short_text")
		case 4:
			return strings.ToValidUTF8(string(fillBytes(length.Draw(t, "text_len"), rapid.Byte().Draw(t, "seed"))), "é")
		default:
			return fillBytes(length.Draw(t, "blob_len"), rapid.Byte().Draw(t, "seed"))
		}
	})
}

// generatedTable describes one generated database.
type generatedTable struct {
	dir, path string
	pageSize  int
	columns   int // stored columns, including the rowid alias when present
	alias     bool
}

// buildGeneratedTable creates table t with the driver: an optional INTEGER
// PRIMARY KEY rowid alias followed by 1..5 untyped columns (untyped columns
// store each value in exactly the class it was given), generated rows, then a
// delete and an update pass that leave free blocks and reused overflow pages.
func buildGeneratedTable(rt *rapid.T, db *sql.DB, g generatedTable) {
	if _, err := db.Exec(`CREATE TABLE other (x, y)`); err != nil {
		rt.Fatalf("create: %v", err)
	}
	defs := make([]string, 0, g.columns)
	if g.alias {
		defs = append(defs, "id INTEGER PRIMARY KEY")
	}
	for len(defs) < g.columns {
		defs = append(defs, "c"+strconv.Itoa(len(defs)))
	}
	if _, err := db.Exec(`CREATE TABLE t (` + strings.Join(defs, ", ") + `)`); err != nil {
		rt.Fatalf("create: %v", err)
	}

	maxRows := 60
	if g.pageSize > 8192 {
		maxRows = 6
	}
	tx, err := db.Begin()
	if err != nil {
		rt.Fatalf("begin: %v", err)
	}
	insert := `INSERT OR REPLACE INTO t VALUES (?` + strings.Repeat(", ?", g.columns-1) + `)`
	for range rapid.IntRange(0, maxRows).Draw(rt, "rows") {
		args := make([]any, g.columns)
		for c := range args {
			args[c] = genCell(g.pageSize).Draw(rt, "cell")
		}
		if g.alias {
			args[0] = rapid.SampledFrom([]any{nil, nil, nil, int64(-9), int64(-1), int64(0), int64(3), int64(1 << 33), int64(1 << 62)}).Draw(rt, "id")
		}
		if _, err := tx.Exec(insert, args...); err != nil {
			rt.Fatalf("insert: %v", err)
		}
	}
	last := "c" + strconv.Itoa(g.columns-1)
	if rapid.Bool().Draw(rt, "churn") {
		if _, err := tx.Exec(`DELETE FROM t WHERE rowid % ? = 0`, rapid.IntRange(2, 4).Draw(rt, "delete_mod")); err != nil {
			rt.Fatalf("delete: %v", err)
		}
		if _, err := tx.Exec(`UPDATE t SET `+last+` = ? WHERE rowid % 3 = 1`, genCell(g.pageSize).Draw(rt, "update_cell")); err != nil {
			rt.Fatalf("update: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		rt.Fatalf("commit: %v", err)
	}
}

// checkProjectionAndFilter checks two relations that need no oracle beyond the
// full scan: limiting columns yields the same rows cut to that prefix, and a
// prefix filter yields exactly the rows a post-filter over the full scan keeps,
// having been shown each row's true leading values and byte sizes.
func checkProjectionAndFilter(rt *rapid.T, g generatedTable, full []rowImage) {
	maxCol := rapid.IntRange(0, g.columns-1).Draw(rt, "max_col")
	limited := readerRows(rt, g.path, "t", maxCol)
	wantLimited := make([]rowImage, len(full))
	for i, r := range full {
		wantLimited[i] = rowImage{rowID: r.rowID, cols: r.cols[:maxCol+1]}
	}
	if d := diffRows(limited, wantLimited); d != "" {
		rt.Fatalf("scan limited to column %d disagrees with the full scan: %s", maxCol, d)
	}

	ro, err := Open(g.path)
	if err != nil {
		rt.Fatalf("sqlitero.Open: %v", err)
	}
	defer ro.Close()
	tbl, _ := ro.Table("t")
	byID := map[int64]rowImage{}
	for _, r := range full {
		byID[r.rowID] = r
	}
	keep := func(r rowImage) bool { return r.rowID%2 == 0 || r.cols[0] == nil }
	var wantKept, kept []rowImage
	for _, r := range full {
		if keep(r) {
			wantKept = append(wantKept, r)
		}
	}
	err = ro.ScanTableFiltered(tbl.RootPage, maxCol, -1, tbl.RowidAliasCol,
		func(rowID int64, prefix []Value, sizes []int) bool {
			want := byID[rowID]
			if len(prefix) != maxCol+1 || len(sizes) != len(want.cols) {
				rt.Fatalf("rowid %d: filter saw %d prefix values and %d sizes for %d columns", rowID, len(prefix), len(sizes), len(want.cols))
			}
			for i, v := range prefix {
				if !sameCell(imageOf(v), want.cols[i]) {
					rt.Fatalf("rowid %d: filter saw column %d as %s, full scan has %s", rowID, i, describeCell(imageOf(v)), describeCell(want.cols[i]))
				}
			}
			for i, cell := range want.cols {
				text, isText := cell.(string)
				blob, isBlob := cell.([]byte)
				if (isText && sizes[i] != len(text)) || (isBlob && sizes[i] != len(blob)) {
					rt.Fatalf("rowid %d column %d: reported stored size %d for %s", rowID, i, sizes[i], describeCell(cell))
				}
			}
			return keep(rowImage{rowID: rowID, cols: []any{imageOf(prefix[0])}})
		},
		func(rowID int64, cols []Value) error {
			img := rowImage{rowID: rowID, cols: make([]any, len(cols))}
			for i, v := range cols {
				img.cols[i] = imageOf(v)
			}
			kept = append(kept, img)
			return nil
		})
	if err != nil {
		rt.Fatalf("ScanTableFiltered: %v", err)
	}
	if d := diffRows(kept, wantKept); d != "" {
		rt.Fatalf("filtered scan disagrees with filtering the full scan: %s", d)
	}
}

// TestProp_ReaderAgreesWithDriverOnGeneratedTables: for generated tables the
// reader returns exactly the rows the real SQLite driver returns, in rowid
// order, value for value and storage class for storage class. The generator
// covers page sizes 512, 1024, 4096 and 65536, rollback-journal and WAL files
// (WAL content not checkpointed), NULL, integers at every storage width,
// floats, text and blobs from empty to several overflow pages, negative and
// very large rowids, a rowid alias column, enough rows for interior b-tree
// pages, and pages fragmented by deletes and updates.
// The same check shows that reading never writes: every file in the database
// directory has the same bytes, mtime and mode afterwards, and no file appears.
func TestProp_ReaderAgreesWithDriverOnGeneratedTables(t *testing.T) {
	root := t.TempDir()
	run := 0
	rapid.Check(t, func(rt *rapid.T) {
		run++
		g := generatedTable{dir: filepath.Join(root, strconv.Itoa(run))}
		if err := os.MkdirAll(g.dir, 0o700); err != nil {
			rt.Fatalf("mkdir: %v", err)
		}
		g.path = filepath.Join(g.dir, "g.sqlite")
		g.pageSize = rapid.SampledFrom([]int{512, 512, 1024, 4096, 65536}).Draw(rt, "page_size")
		g.alias = rapid.Bool().Draw(rt, "rowid_alias")
		g.columns = rapid.IntRange(1, 5).Draw(rt, "columns")
		if g.alias {
			g.columns++
		}
		db := openOracle(rt, g.path, g.pageSize, rapid.Bool().Draw(rt, "wal"))
		defer db.Close()
		buildGeneratedTable(rt, db, g)
		want := oracleRows(rt, db, "t")

		before := dirImage(rt, g.dir)
		got := readerRows(rt, g.path, "t", -1)
		if d := diffRows(got, want); d != "" {
			rt.Fatalf("page size %d: %s", g.pageSize, d)
		}
		checkProjectionAndFilter(rt, g, got)
		if len(readerRows(rt, g.path, "other", -1)) != 0 {
			rt.Fatalf("empty table returned rows")
		}
		after := dirImage(rt, g.dir)
		if fmt.Sprint(before) != fmt.Sprint(after) {
			rt.Fatalf("reading changed the database directory:\nbefore %v\nafter  %v", before, after)
		}
	})
}

// TestProp_ReaderSeesExactlyTheCommittedState: against a WAL database that is
// never auto-checkpointed, after any sequence of committed transactions,
// rolled-back transactions and explicit checkpoints of every mode, the reader
// returns the last committed rows. In the middle of a transaction, when the
// driver has already spilled uncommitted pages into the WAL, the reader still
// returns the previous commit: frames without a commit record stay invisible.
func TestProp_ReaderSeesExactlyTheCommittedState(t *testing.T) {
	root := t.TempDir()
	run, spilled := 0, 0
	rapid.Check(t, func(rt *rapid.T) {
		run++
		dir := filepath.Join(root, strconv.Itoa(run))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			rt.Fatalf("mkdir: %v", err)
		}
		path := filepath.Join(dir, "w.sqlite")
		pageSize := rapid.SampledFrom([]int{512, 4096}).Draw(rt, "page_size")
		db := openOracle(rt, path, pageSize, true)
		defer db.Close()
		if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, body)`); err != nil {
			rt.Fatalf("create: %v", err)
		}
		committed := oracleRows(rt, db, "t")
		expect := func(when string) {
			if d := diffRows(readerRows(rt, path, "t", -1), committed); d != "" {
				rt.Fatalf("%s: %s", when, d)
			}
		}
		steps := rapid.SliceOfN(rapid.SampledFrom([]string{"commit", "commit", "rollback", "PASSIVE", "FULL", "RESTART", "TRUNCATE"}), 1, 6).Draw(rt, "steps")
		for _, step := range steps {
			if step != "commit" && step != "rollback" {
				if _, err := db.Exec(`PRAGMA wal_checkpoint(` + step + `)`); err != nil {
					rt.Fatalf("checkpoint: %v", err)
				}
				expect("after checkpoint " + step)
				continue
			}
			walBefore, _ := os.Stat(path + "-wal")
			tx, err := db.Begin()
			if err != nil {
				rt.Fatalf("begin: %v", err)
			}
			for range rapid.IntRange(1, 30).Draw(rt, "writes") {
				id := rapid.SampledFrom([]any{nil, nil, int64(1), int64(2), int64(40)}).Draw(rt, "id")
				body := fillBytes(rapid.IntRange(0, 3*pageSize).Draw(rt, "body_len"), rapid.Byte().Draw(rt, "seed"))
				if _, err := tx.Exec(`INSERT OR REPLACE INTO t VALUES (?, ?)`, id, body); err != nil {
					rt.Fatalf("insert: %v", err)
				}
			}
			if _, err := tx.Exec(`DELETE FROM t WHERE id % 5 = ?`, rapid.IntRange(0, 4).Draw(rt, "delete_class")); err != nil {
				rt.Fatalf("delete: %v", err)
			}
			if walMid, sErr := os.Stat(path + "-wal"); sErr == nil && (walBefore == nil || walMid.Size() > walBefore.Size()) {
				spilled++
			}
			expect("inside an open transaction")
			if step == "commit" {
				if err := tx.Commit(); err != nil {
					rt.Fatalf("commit: %v", err)
				}
				committed = oracleRows(rt, db, "t")
			} else if err := tx.Rollback(); err != nil {
				rt.Fatalf("rollback: %v", err)
			}
			expect("after " + step)
		}
	})
	if spilled == 0 {
		t.Fatal("no generated transaction spilled uncommitted pages into the WAL; the mid-transaction check was vacuous")
	}
}

// TestProof_IntegerStorageWidthBoundaries: integers on both sides of every
// signed width boundary of SQLite's six integer encodings (1, 2, 3, 4, 6 and 8
// bytes) and the two constant encodings (0 and 1) read back exactly.
// Domain: the 49 values listed below, each stored and compared individually.
func TestProof_IntegerStorageWidthBoundaries(t *testing.T) {
	values := []int64{0, 1, -1, 2, -2, math.MaxInt64, math.MinInt64, math.MaxInt64 - 1, math.MinInt64 + 1}
	for _, bits := range []uint{7, 15, 23, 31, 47} {
		edge := int64(1) << bits
		values = append(values, edge-2, edge-1, edge, edge+1, -edge-2, -edge-1, -edge, -edge+1)
	}
	if len(values) != 49 {
		t.Fatalf("domain has %d values, the comment says otherwise", len(values))
	}
	path := filepath.Join(t.TempDir(), "ints.sqlite")
	db := openOracle(t, path, 4096, false)
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE t (v)`); err != nil {
		t.Fatal(err)
	}
	for _, v := range values {
		if _, err := db.Exec(`INSERT INTO t VALUES (?)`, v); err != nil {
			t.Fatal(err)
		}
	}
	got := readerRows(t, path, "t", -1)
	if len(got) != len(values) {
		t.Fatalf("read %d rows, want %d", len(got), len(values))
	}
	for i, v := range values {
		if !sameCell(got[i].cols[0], v) {
			t.Errorf("stored %d, reader returned %s", v, describeCell(got[i].cols[0]))
		}
	}
}

// TestProof_OverflowSplitForEveryPayloadLength: the split of a record between
// its b-tree page and its overflow chain is right for every payload length.
// Domain: page size 512, blob lengths 0..1600 (1601 rows, record payloads from
// 2 to 1604 bytes), which spans the largest in-page payload (477) plus more
// than two full overflow pages (508 bytes each), so every residue of the split
// formula occurs at least twice.
func TestProof_OverflowSplitForEveryPayloadLength(t *testing.T) {
	const maxLen = 1600
	path := filepath.Join(t.TempDir(), "split.sqlite")
	db := openOracle(t, path, 512, false)
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, body)`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n <= maxLen; n++ {
		if _, err := tx.Exec(`INSERT INTO t VALUES (?, ?)`, n+1, fillBytes(n, byte(n))); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got := readerRows(t, path, "t", -1)
	if len(got) != maxLen+1 {
		t.Fatalf("read %d rows, want %d", len(got), maxLen+1)
	}
	for n, row := range got {
		if row.rowID != int64(n+1) || !sameCell(row.cols[1], fillBytes(n, byte(n))) {
			t.Fatalf("blob of length %d read back as rowid %d %s", n, row.rowID, describeCell(row.cols[1]))
		}
	}
}
