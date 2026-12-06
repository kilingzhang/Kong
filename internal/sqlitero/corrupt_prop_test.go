package sqlitero

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"pgregory.net/rapid"
)

// putSQLiteVarint encodes v the way SQLite writes varints: 7 bits per byte,
// most significant group first, and all 8 bits in a ninth byte when needed.
// It is the encoder, written from the file-format description; the decoder
// under test shares no code with it.
func putSQLiteVarint(dst []byte, v uint64) []byte {
	if v > 1<<56-1 {
		var out [9]byte
		out[8] = byte(v)
		v >>= 8
		for i := 7; i >= 0; i-- {
			out[i] = byte(v&0x7f) | 0x80
			v >>= 7
		}
		return append(dst, out[:]...)
	}
	var groups []byte
	for {
		groups = append(groups, byte(v&0x7f))
		v >>= 7
		if v == 0 {
			break
		}
	}
	for i := len(groups) - 1; i >= 0; i-- {
		b := groups[i]
		if i > 0 {
			b |= 0x80
		}
		dst = append(dst, b)
	}
	return dst
}

// TestProof_VarintDecodesEveryShortInputAndEveryLengthBoundary: the varint
// decoder is exact. Domain, part one: all 256 one-byte and all 65,536 two-byte
// inputs, each compared with the value the format defines. Part two: for every
// encoded length 1..9, the smallest and largest value of that length and its
// neighbours (39 values), encoded by an independent encoder, decode to the same
// value and consume exactly the encoded length, also with trailing bytes.
func TestProof_VarintDecodesEveryShortInputAndEveryLengthBoundary(t *testing.T) {
	for b0 := 0; b0 < 256; b0++ {
		v, n, err := readSQLiteVarint([]byte{byte(b0)})
		if b0 < 0x80 {
			if err != nil || v != int64(b0) || n != 1 {
				t.Fatalf("decode [%#x] = (%d, %d, %v), want (%d, 1, nil)", b0, v, n, err, b0)
			}
		} else if err == nil {
			t.Fatalf("decode [%#x] accepted a varint cut after its first byte", b0)
		}
		for b1 := 0; b1 < 256; b1++ {
			v, n, err := readSQLiteVarint([]byte{byte(b0), byte(b1)})
			switch {
			case b0 < 0x80:
				if err != nil || v != int64(b0) || n != 1 {
					t.Fatalf("decode [%#x %#x] = (%d, %d, %v), want (%d, 1, nil)", b0, b1, v, n, err, b0)
				}
			case b1 < 0x80:
				if want := int64(b0&0x7f)<<7 | int64(b1); err != nil || v != want || n != 2 {
					t.Fatalf("decode [%#x %#x] = (%d, %d, %v), want (%d, 2, nil)", b0, b1, v, n, err, want)
				}
			default:
				if err == nil {
					t.Fatalf("decode [%#x %#x] accepted a varint cut after two bytes", b0, b1)
				}
			}
		}
	}

	values := []uint64{0, 1, math.MaxUint64, math.MaxUint64 - 1, 1 << 63, 1<<63 - 1, 1<<63 + 1}
	for groups := uint(1); groups <= 8; groups++ {
		edge := uint64(1) << (7 * groups)
		values = append(values, edge-2, edge-1, edge, edge+1)
	}
	if len(values) != 39 {
		t.Fatalf("boundary domain has %d values", len(values))
	}
	for _, v := range values {
		enc := putSQLiteVarint(nil, v)
		wantLen := min(9, (max(1, bitLen(v))+6)/7)
		for _, input := range [][]byte{enc, append(append([]byte(nil), enc...), 0xff, 0x00)} {
			got, n, err := readSQLiteVarint(input)
			if err != nil || uint64(got) != v || n != len(enc) || n != wantLen {
				t.Fatalf("decode(encode(%d)) = (%d, %d, %v), want (%d, %d, nil)", v, uint64(got), n, err, v, wantLen)
			}
		}
		if len(enc) > 1 {
			if _, _, err := readSQLiteVarint(enc[:len(enc)-1]); err == nil {
				t.Fatalf("decode accepted encode(%d) with its last byte removed", v)
			}
		}
	}
}

func bitLen(v uint64) int { return new(big.Int).SetUint64(v).BitLen() }

// TestProp_VarintRoundTrip: decode(encode(v)) == v for any 64-bit value, with
// exactly the encoded bytes consumed.
func TestProp_VarintRoundTrip(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		v := rapid.Uint64().Draw(rt, "v")
		enc := putSQLiteVarint(nil, v)
		got, n, err := readSQLiteVarint(append(enc, rapid.SliceOfN(rapid.Byte(), 0, 3).Draw(rt, "tail")...))
		if err != nil || uint64(got) != v || n != len(enc) {
			rt.Fatalf("decode(encode(%d)) = (%d, %d, %v), encoded as %x", v, uint64(got), n, err, enc)
		}
	})
}

// craftSchemaCell builds a one-page database whose schema page holds a single
// record with the given declared payload size and column serial types. The
// record body is whatever zero bytes follow; only the header is controlled.
func craftSchemaCell(payloadSize uint64, serialTypes []uint64) []byte {
	const pageSize = 4096
	page := make([]byte, pageSize)
	copy(page, sqliteHeaderMagic)
	binary.BigEndian.PutUint16(page[16:18], pageSize)
	page[100] = 0x0d
	binary.BigEndian.PutUint16(page[103:105], 1)
	const cellOff = 2048
	binary.BigEndian.PutUint16(page[105:107], cellOff)
	binary.BigEndian.PutUint16(page[108:110], cellOff)

	var types []byte
	for _, st := range serialTypes {
		types = putSQLiteVarint(types, st)
	}
	cell := putSQLiteVarint(nil, payloadSize)
	cell = putSQLiteVarint(cell, 1)
	cell = putSQLiteVarint(cell, uint64(1+len(types)))
	cell = append(cell, types...)
	copy(page[cellOff:], cell)
	return page
}

// openAndScanEverything opens the given file images and walks every table the
// reader lists, touching every value. It returns normally whatever the bytes
// are; a panic or a hang is the failure.
func openAndScanEverything(t propTB, dir string, db, wal []byte) {
	t.Helper()
	path := filepath.Join(dir, "fuzz.sqlite")
	if err := os.WriteFile(path, db, 0o600); err != nil {
		t.Fatalf("write database: %v", err)
	}
	if wal != nil {
		if err := os.WriteFile(path+"-wal", wal, 0o600); err != nil {
			t.Fatalf("write wal: %v", err)
		}
	}
	ro, err := Open(path)
	if err != nil {
		return
	}
	defer ro.Close()
	touch := func(_ int64, cols []Value) error {
		for i := range cols {
			_, _ = SafeIntCol(cols, i)
			_, _ = SafeTextCol(cols, i)
			_, _ = SafeBlobOrTextCol(cols, i)
		}
		return nil
	}
	for _, tbl := range ro.tables {
		_ = ro.ScanTableCols(tbl.RootPage, -1, tbl.RowidAliasCol, touch)
		_ = ro.ScanTableFiltered(tbl.RootPage, 1, 2, tbl.RowidAliasCol,
			func(int64, []Value, []int) bool { return true }, touch)
	}
}

// seedImages builds a small real database with the driver (two tables, rows
// with every storage class, interior pages and overflow chains at page size
// 512) and returns its file image and, for WAL mode, the un-checkpointed WAL.
func seedImages(t propTB, dir string, wal bool) (db, walImage []byte) {
	t.Helper()
	path := filepath.Join(dir, "seed-"+strconv.FormatBool(wal)+".sqlite")
	oracle := openOracle(t, path, 512, wal)
	defer oracle.Close()
	stmts := []string{
		`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT, score REAL, body BLOB)`,
		`CREATE TABLE "kv" ([key] TEXT UNIQUE, value)`,
	}
	for _, stmt := range stmts {
		if _, err := oracle.Exec(stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	for i := range 60 {
		if _, err := oracle.Exec(`INSERT INTO items VALUES (?, ?, ?, ?)`, i+1, "row-"+strconv.Itoa(i), float64(i)+0.5, fillBytes(i*40, byte(i))); err != nil {
			t.Fatalf("seed: %v", err)
		}
		if _, err := oracle.Exec(`INSERT INTO kv VALUES (?, ?)`, "k"+strconv.Itoa(i), int64(i)<<uint(i%50)); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	db, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if wal {
		if walImage, err = os.ReadFile(path + "-wal"); err != nil || len(walImage) < 32 {
			t.Fatalf("seed wal: %d bytes, %v", len(walImage), err)
		}
	}
	return db, walImage
}

// FuzzOpenAndScan: Open and a full scan of every table return (with an error or
// with rows) for arbitrary database and WAL bytes; they never panic.
func FuzzOpenAndScan(f *testing.F) {
	dir := f.TempDir()
	plain, _ := seedImages(f, dir, false)
	walDB, walLog := seedImages(f, dir, true)
	f.Add(plain, []byte(nil))
	f.Add(walDB, walLog)
	f.Add(plain, walLog)
	f.Add([]byte(sqliteHeaderMagic), []byte{})
	f.Add(craftSchemaCell(19, []uint64{math.MaxInt64, math.MaxInt64}), []byte(nil))
	f.Add(craftSchemaCell(math.MaxInt64, []uint64{13, 12, 1, 7, 25}), []byte(nil))
	f.Fuzz(func(t *testing.T, db, wal []byte) {
		openAndScanEverything(t, t.TempDir(), db, wal)
	})
}

// TestOversizedColumnSizesAreRejectedNotSliced is the shrunk counterexample to
// "decoding never panics": a record declaring two columns of 2^62 bytes each
// made the summed body size wrap negative, pass the bounds check, and slice
// far past the buffer. The reader must report corruption instead.
func TestOversizedColumnSizesAreRejectedNotSliced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wrap.sqlite")
	if err := os.WriteFile(path, craftSchemaCell(19, []uint64{math.MaxInt64, math.MaxInt64}), 0o600); err != nil {
		t.Fatal(err)
	}
	ro, err := Open(path)
	if err == nil {
		_ = ro.Close()
		t.Fatal("Open accepted a record whose columns claim 2^63 bytes inside a 19-byte payload")
	}
}

// TestProp_ArbitraryRecordHeadersNeverPanic: a record header with any serial
// types (including sizes near 2^62 whose sum overflows) and any declared
// payload size is either decoded or rejected with an error.
func TestProp_ArbitraryRecordHeadersNeverPanic(t *testing.T) {
	root := t.TempDir()
	run := 0
	serial := rapid.OneOf(
		rapid.Uint64Range(0, 30),
		rapid.Uint64Range(math.MaxInt64-64, math.MaxInt64),
		rapid.Uint64Range(1<<61, 1<<62+64),
		rapid.Uint64Range(0, math.MaxInt64),
	)
	payload := rapid.OneOf(rapid.Uint64Range(0, 64), rapid.Uint64Range(4000, 4200), rapid.Uint64Range(math.MaxInt64-8, math.MaxUint64))
	rapid.Check(t, func(rt *rapid.T) {
		run++
		dir := filepath.Join(root, strconv.Itoa(run))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			rt.Fatalf("mkdir: %v", err)
		}
		types := rapid.SliceOfN(serial, 0, 6).Draw(rt, "serial_types")
		openAndScanEverything(rt, dir, craftSchemaCell(payload.Draw(rt, "payload_size"), types), nil)
	})
}

// TestProp_CorruptedDatabaseNeverPanics: starting from a real database (plain
// or with a live WAL), any handful of byte overwrites, biased towards page
// headers, cell pointers and child/overflow page numbers, plus an optional
// truncation, leaves Open and a full scan returning normally.
func TestProp_CorruptedDatabaseNeverPanics(t *testing.T) {
	root := t.TempDir()
	plain, _ := seedImages(t, root, false)
	walDB, walLog := seedImages(t, root, true)
	interesting := rapid.SampledFrom([]byte{0x00, 0x01, 0x02, 0x05, 0x0d, 0x0a, 0x7f, 0x80, 0x81, 0xfe, 0xff})
	run := 0
	rapid.Check(t, func(rt *rapid.T) {
		run++
		dir := filepath.Join(root, strconv.Itoa(run))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			rt.Fatalf("mkdir: %v", err)
		}
		db, wal := bytes.Clone(plain), []byte(nil)
		if rapid.Bool().Draw(rt, "with_wal") {
			db, wal = bytes.Clone(walDB), bytes.Clone(walLog)
		}
		for range rapid.IntRange(1, 8).Draw(rt, "overwrites") {
			target := db
			if wal != nil && rapid.IntRange(0, 3).Draw(rt, "in_wal") == 0 {
				target = wal
			}
			page := rapid.IntRange(0, len(target)/512-1).Draw(rt, "page")
			within := rapid.OneOf(rapid.IntRange(0, 127), rapid.IntRange(0, 511)).Draw(rt, "offset")
			target[page*512+within] = rapid.OneOf(interesting, rapid.Byte()).Draw(rt, "byte")
		}
		if rapid.IntRange(0, 4).Draw(rt, "truncate") == 0 {
			db = db[:rapid.IntRange(0, len(db)).Draw(rt, "length")]
		}
		openAndScanEverything(rt, dir, db, wal)
	})
}

// FuzzParseCreateTable: the CREATE TABLE parser returns for any text, every
// column index it reports is a valid position, and the rowid alias is either
// absent or one of the reported columns.
func FuzzParseCreateTable(f *testing.F) {
	for _, seed := range []string{
		`CREATE TABLE "steps" ("id" INTEGER PRIMARY KEY, [step_payload] BLOB, "meta" TEXT CHECK(length("meta") > 0))`,
		"CREATE TABLE t (`a` TEXT, `b` INTEGER, CONSTRAINT pk_t PRIMARY KEY (`b`))",
		`CREATE TABLE kv (k INTEGER PRIMARY KEY, v TEXT) WITHOUT ROWID`,
		`CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`,
		`CREATE TABLE t (a DEFAULT 'x,(y', b DEFAULT (1+(2)), "c""d" , [e]], f`,
		"", "(", ")", "((", `("`, "CREATE TABLE t (", "a,b,c", "(PRIMARY KEY (", "(CONSTRAINT",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, ddl string) {
		cols, alias := parseSQLiteCreateTable(ddl)
		found := alias == -1
		for name, idx := range cols {
			if idx < 0 || idx >= len(ddl) {
				t.Fatalf("column %q has index %d for a %d-byte statement", name, idx, len(ddl))
			}
			found = found || idx == alias
		}
		if !found {
			t.Fatalf("rowid alias %d is not one of the reported columns %v", alias, cols)
		}
	})
}
