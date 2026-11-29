package sqlitero

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func openTestSQLite(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestOpenScanAllTypesOverflowAndInteriorPages(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "types.sqlite")
	db := openTestSQLite(t, dbPath)

	_, err := db.Exec(`
		CREATE TABLE records (
			id INTEGER PRIMARY KEY,
			tag TEXT,
			ival INTEGER,
			fval REAL,
			raw BLOB,
			payload BLOB
		);
	`)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}

	largePayload := bytes.Repeat([]byte("0123456789abcdef"), 1500) // 24 KB -> spans multiple overflow pages
	intSamples := []int64{0, 1, -1, 127, -128, 30000, -30000, 1 << 20, -(1 << 20), 1 << 40, -(1 << 40), math.MaxInt64, math.MinInt64}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO records (id, tag, ival, fval, raw, payload) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatal(err)
	}
	// Insert enough rows to force interior B-tree pages (0x05) plus overflow payloads.
	const totalRows = 260
	for i := 1; i <= totalRows; i++ {
		var ival any = intSamples[i%len(intSamples)]
		var fval any = float64(i) + 0.25
		var raw any = []byte{byte(i), byte(i >> 8), 0xaa}
		var payload any = []byte("small")
		if i == 1 {
			ival = nil
			fval = nil
			raw = nil
			payload = nil
		} else if i == 42 {
			payload = largePayload
		}
		if _, err := stmt.Exec(i, "row-"+string(rune('a'+(i%26))), ival, fval, raw, payload); err != nil {
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	ro, err := Open(dbPath)
	if err != nil {
		t.Fatalf("sqlitero.Open: %v", err)
	}
	defer ro.Close()

	tbl, ok := ro.Table("records")
	if !ok {
		t.Fatal("table records not found")
	}
	if tbl.RowidAliasCol != 0 {
		t.Fatalf("RowidAliasCol = %d, want 0", tbl.RowidAliasCol)
	}

	seen := 0
	var gotRow42Payload []byte
	var checkedRow1Null bool
	err = ro.ScanTableCols(tbl.RootPage, 5, tbl.RowidAliasCol, func(rowID int64, cols []Value) error {
		seen++
		idVal, ok := SafeIntCol(cols, tbl.ColIndex["id"])
		if !ok || idVal != rowID {
			t.Fatalf("row %d: id col = (%d, %v), want %d", rowID, idVal, ok, rowID)
		}
		if rowID == 1 {
			if !cols[2].IsNull() || !cols[3].IsNull() || !cols[4].IsNull() || !cols[5].IsNull() {
				t.Fatalf("row 1 expected NULLs, got %+v", cols)
			}
			checkedRow1Null = true
			return nil
		}
		gotInt, ok := SafeIntCol(cols, tbl.ColIndex["ival"])
		wantInt := intSamples[int(rowID)%len(intSamples)]
		if !ok || gotInt != wantInt {
			t.Fatalf("row %d: ival = (%d, %v), want %d", rowID, gotInt, ok, wantInt)
		}
		gotFloatInt, ok := SafeIntCol(cols, tbl.ColIndex["fval"])
		if !ok || gotFloatInt != rowID {
			t.Fatalf("row %d: fval Int64 = (%d, %v), want %d", rowID, gotFloatInt, ok, rowID)
		}
		if rowID == 42 {
			b, ok := SafeBlobOrTextCol(cols, tbl.ColIndex["payload"])
			if !ok {
				t.Fatal("row 42 payload missing")
			}
			gotRow42Payload = append([]byte(nil), b...)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ScanTableCols: %v", err)
	}
	if seen != totalRows {
		t.Fatalf("scanned %d rows, want %d", seen, totalRows)
	}
	if !checkedRow1Null {
		t.Fatal("row 1 was not visited")
	}
	if !bytes.Equal(gotRow42Payload, largePayload) {
		t.Fatalf("row 42 overflow payload mismatch: got %d bytes, want %d bytes", len(gotRow42Payload), len(largePayload))
	}

	// ScanTableFiltered should evaluate accept on leading columns and only return matching rows.
	matched := 0
	err = ro.ScanTableFiltered(
		tbl.RootPage,
		1, // prefixMaxCol: id, tag
		5, // fullMaxCol: up to payload
		tbl.RowidAliasCol,
		func(rowID int64, prefix []Value, _ []int) bool {
			tag, ok := SafeTextCol(prefix, 1)
			return ok && rowID == 42 && strings.HasPrefix(tag, "row-")
		},
		func(rowID int64, cols []Value) error {
			matched++
			b, ok := SafeBlobOrTextCol(cols, 5)
			if !ok || !bytes.Equal(b, largePayload) {
				t.Fatalf("filtered row %d payload mismatch", rowID)
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("ScanTableFiltered: %v", err)
	}
	if matched != 1 {
		t.Fatalf("filtered matched %d rows, want 1", matched)
	}
}

func TestOpenReadsCommittedWALAndIgnoresCorruptTrailingFrame(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "wal.sqlite")
	db := openTestSQLite(t, dbPath)

	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;`); err != nil {
		t.Fatalf("enable WAL: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT);`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO items (id, name) VALUES (1, 'base');`); err != nil {
		t.Fatalf("insert base: %v", err)
	}
	// Checkpoint base row so the second insert lives purely in the WAL file.
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO items (id, name) VALUES (2, 'from-wal');`); err != nil {
		t.Fatalf("insert wal: %v", err)
	}

	// Verify WAL file exists and has committed frames while DB connection stays open (no final checkpoint).
	walPath := dbPath + "-wal"
	walInfo, err := os.Stat(walPath)
	if err != nil || walInfo.Size() <= 32 {
		t.Fatalf("expected non-empty WAL at %s, stat=(%v, %v)", walPath, walInfo, err)
	}

	readRows := func(path string) map[int64]string {
		t.Helper()
		ro, err := Open(path)
		if err != nil {
			t.Fatalf("sqlitero.Open: %v", err)
		}
		defer ro.Close()
		tbl, ok := ro.Table("items")
		if !ok {
			t.Fatal("table items not found")
		}
		got := make(map[int64]string)
		if err := ro.ScanTableCols(tbl.RootPage, 1, tbl.RowidAliasCol, func(rowID int64, cols []Value) error {
			name, _ := SafeTextCol(cols, 1)
			got[rowID] = name
			return nil
		}); err != nil {
			t.Fatalf("ScanTableCols: %v", err)
		}
		return got
	}

	got := readRows(dbPath)
	if got[1] != "base" || got[2] != "from-wal" {
		t.Fatalf("WAL read mismatch: got %v, want {1:base 2:from-wal}", got)
	}

	// Copy db + wal to a fresh path and append a bogus trailing WAL frame; earlier committed frames must still load.
	copyDir := t.TempDir()
	copyDB := filepath.Join(copyDir, "copy.sqlite")
	dbBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	walBytes, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyDB, dbBytes, 0600); err != nil {
		t.Fatal(err)
	}
	corruptTail := bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef}, 1030)
	if err := os.WriteFile(copyDB+"-wal", append(walBytes, corruptTail...), 0600); err != nil {
		t.Fatal(err)
	}
	gotCopy := readRows(copyDB)
	if gotCopy[1] != "base" || gotCopy[2] != "from-wal" {
		t.Fatalf("WAL read with corrupt trailing frame mismatch: got %v", gotCopy)
	}
}

func TestParseSQLiteCreateTable(t *testing.T) {
	cases := []struct {
		name      string
		ddl       string
		wantCols  map[string]int
		wantRowID int
	}{
		{
			name:      "inline_integer_pk",
			ddl:       `CREATE TABLE "steps" ("id" INTEGER PRIMARY KEY, [step_payload] BLOB, "meta" TEXT CHECK(length("meta") > 0))`,
			wantCols:  map[string]int{"id": 0, "step_payload": 1, "meta": 2},
			wantRowID: 0,
		},
		{
			name:      "table_level_pk",
			ddl:       "CREATE TABLE t (`a` TEXT, `b` INTEGER, CONSTRAINT pk_t PRIMARY KEY (`b`))",
			wantCols:  map[string]int{"a": 0, "b": 1},
			wantRowID: 1,
		},
		{
			name:      "desc_pk_not_rowid_alias",
			ddl:       `CREATE TABLE t (id INTEGER PRIMARY KEY DESC, v TEXT)`,
			wantCols:  map[string]int{"id": 0, "v": 1},
			wantRowID: -1,
		},
		{
			name:      "without_rowid",
			ddl:       `CREATE TABLE kv (k INTEGER PRIMARY KEY, v TEXT) WITHOUT ROWID`,
			wantCols:  map[string]int{"k": 0, "v": 1},
			wantRowID: -1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cols, rowidCol := parseSQLiteCreateTable(tc.ddl)
			if rowidCol != tc.wantRowID {
				t.Fatalf("rowidAliasCol = %d, want %d", rowidCol, tc.wantRowID)
			}
			if len(cols) != len(tc.wantCols) {
				t.Fatalf("cols = %v, want %v", cols, tc.wantCols)
			}
			for k, want := range tc.wantCols {
				if got, ok := cols[k]; !ok || got != want {
					t.Fatalf("col %q = (%d, %v), want %d", k, got, ok, want)
				}
			}
		})
	}
}

func TestOpenAndWalkRejectMalformedInputs(t *testing.T) {
	dir := t.TempDir()

	// 1. Wrong magic header.
	badMagic := filepath.Join(dir, "bad.sqlite")
	if err := os.WriteFile(badMagic, bytes.Repeat([]byte("X"), 512), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(badMagic); err == nil {
		t.Fatal("expected error for invalid SQLite magic")
	}

	// 2. Truncated header.
	trunc := filepath.Join(dir, "trunc.sqlite")
	if err := os.WriteFile(trunc, []byte(sqliteHeaderMagic), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(trunc); err == nil {
		t.Fatal("expected error for truncated header")
	}

	// 3. Invalid page size (non-power-of-two).
	badPage := make([]byte, 512)
	copy(badPage[:16], sqliteHeaderMagic)
	binary.BigEndian.PutUint16(badPage[16:18], 1000)
	badPagePath := filepath.Join(dir, "badpage.sqlite")
	if err := os.WriteFile(badPagePath, badPage, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(badPagePath); err == nil {
		t.Fatal("expected error for invalid page size")
	}

	// 4. B-tree cycle detection on page 1 (interior table page whose rightChild points back to page 1).
	cyclePage := make([]byte, 4096)
	copy(cyclePage[:16], sqliteHeaderMagic)
	binary.BigEndian.PutUint16(cyclePage[16:18], 4096)
	cyclePage[100] = 0x05 // interior table b-tree page
	binary.BigEndian.PutUint16(cyclePage[103:105], 0)
	binary.BigEndian.PutUint32(cyclePage[108:112], 1) // rightChild = page 1 (self-cycle)
	cyclePath := filepath.Join(dir, "cycle.sqlite")
	if err := os.WriteFile(cyclePath, cyclePage, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(cyclePath); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected btree cycle error, got %v", err)
	}
}
