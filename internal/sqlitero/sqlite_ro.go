package sqlitero

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
)

const sqliteHeaderMagic = "SQLite format 3\x00"

type ValKind uint8

const (
	Null ValKind = iota
	Int
	Float
	Blob
	Text
)

type Value struct {
	kind ValKind
	i    int64
	f    float64
	b    []byte
	s    string
}

func (v Value) IsNull() bool { return v.kind == Null }

func (v Value) Int64() (int64, bool) {
	switch v.kind {
	case Int:
		return v.i, true
	case Float:
		if math.IsNaN(v.f) || math.IsInf(v.f, 0) {
			return 0, false
		}
		return int64(v.f), true
	default:
		return 0, false
	}
}

func (v Value) Text() (string, bool) {
	switch v.kind {
	case Text:
		return v.s, true
	case Blob:
		return string(v.b), true
	default:
		return "", false
	}
}

func (v Value) Blob() ([]byte, bool) {
	switch v.kind {
	case Blob:
		return v.b, true
	case Text:
		return []byte(v.s), true
	default:
		return nil, false
	}
}

type TableInfo struct {
	Name          string
	RootPage      uint32
	ColIndex      map[string]int
	RowidAliasCol int
}

// DB is a pure-Go, zero-CGO read-only SQLite3 B-tree + committed-WAL reader.
// It avoids external sqlite3 subprocesses and skips trailing large overflow columns
// such as steps.step_payload when callers only request leading column indices.
type DB struct {
	dbFile         *os.File
	walFile        *os.File
	pageSize       int
	usableSize     int
	committedPages map[uint32]int64 // pageNo (1-based) -> byte offset in walFile
	tables         map[string]TableInfo
	pagePool       [][]byte
	ovBuf          []byte
}

func (r *DB) getPageBuf() []byte {
	if n := len(r.pagePool); n > 0 {
		b := r.pagePool[n-1]
		r.pagePool = r.pagePool[:n-1]
		return b
	}
	return make([]byte, r.pageSize)
}

func (r *DB) putPageBuf(b []byte) {
	if len(b) == r.pageSize && len(r.pagePool) < 32 {
		r.pagePool = append(r.pagePool, b)
	}
}

// Open opens an SQLite3 database (and committed WAL) read-only.
func Open(path string) (*DB, error) {
	dbFile, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	r := &DB{
		dbFile: dbFile,
		tables: make(map[string]TableInfo),
	}
	ok := false
	defer func() {
		if !ok {
			_ = r.Close()
		}
	}()

	var hdr [100]byte
	if _, err := readFullAt(dbFile, hdr[:], 0); err != nil {
		return nil, fmt.Errorf("read sqlite header: %w", err)
	}
	if string(hdr[:16]) != sqliteHeaderMagic {
		return nil, errors.New("not an sqlite3 database")
	}
	pageSize := int(binary.BigEndian.Uint16(hdr[16:18]))
	if pageSize == 1 {
		pageSize = 65536
	}
	if pageSize < 512 || pageSize > 65536 || (pageSize&(pageSize-1)) != 0 {
		return nil, fmt.Errorf("invalid sqlite page size: %d", pageSize)
	}
	reserved := int(hdr[20])
	usableSize := pageSize - reserved
	if usableSize < 480 {
		return nil, fmt.Errorf("invalid sqlite usable page size: %d", usableSize)
	}
	r.pageSize = pageSize
	r.usableSize = usableSize

	if err := r.loadWAL(path + "-wal"); err != nil {
		return nil, err
	}
	if err := r.loadSchema(); err != nil {
		return nil, err
	}
	ok = true
	return r, nil
}

func (r *DB) Close() error {
	var firstErr error
	if r.walFile != nil {
		if err := r.walFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		r.walFile = nil
	}
	if r.dbFile != nil {
		if err := r.dbFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		r.dbFile = nil
	}
	return firstErr
}

func readFullAt(f *os.File, buf []byte, off int64) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := f.ReadAt(buf[total:], off+int64(total))
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func walChecksumStep(data []byte, s0, s1 uint32, bigEndianWords bool) (uint32, uint32) {
	for i := 0; i+8 <= len(data); i += 8 {
		var x0, x1 uint32
		if bigEndianWords {
			x0 = binary.BigEndian.Uint32(data[i : i+4])
			x1 = binary.BigEndian.Uint32(data[i+4 : i+8])
		} else {
			x0 = binary.LittleEndian.Uint32(data[i : i+4])
			x1 = binary.LittleEndian.Uint32(data[i+4 : i+8])
		}
		s0 += x0 + s1
		s1 += x1 + s0
	}
	return s0, s1
}

func (r *DB) loadWAL(walPath string) error {
	wf, err := os.Open(walPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	st, err := wf.Stat()
	if err != nil {
		_ = wf.Close()
		return err
	}
	walSize := st.Size()
	if walSize < 32 {
		_ = wf.Close()
		return nil
	}

	var whdr [32]byte
	if _, err := readFullAt(wf, whdr[:], 0); err != nil {
		_ = wf.Close()
		return nil
	}
	magic := binary.BigEndian.Uint32(whdr[0:4])
	var bigEndianCksum bool
	switch magic {
	case 0x377f0682:
		bigEndianCksum = false
	case 0x377f0683:
		bigEndianCksum = true
	default:
		_ = wf.Close()
		return nil
	}
	if binary.BigEndian.Uint32(whdr[4:8]) != 3007000 {
		_ = wf.Close()
		return nil
	}
	if int(binary.BigEndian.Uint32(whdr[8:12])) != r.pageSize {
		_ = wf.Close()
		return nil
	}
	hdrSalt1 := binary.BigEndian.Uint32(whdr[16:20])
	hdrSalt2 := binary.BigEndian.Uint32(whdr[20:24])
	s0, s1 := walChecksumStep(whdr[0:24], 0, 0, bigEndianCksum)
	if s0 != binary.BigEndian.Uint32(whdr[24:28]) || s1 != binary.BigEndian.Uint32(whdr[28:32]) {
		_ = wf.Close()
		return nil
	}

	committed := make(map[uint32]int64)
	pending := make(map[uint32]int64)
	frameSize := int64(24 + r.pageSize)
	frameBuf := make([]byte, frameSize)

	for off := int64(32); off+frameSize <= walSize; off += frameSize {
		if _, err := readFullAt(wf, frameBuf, off); err != nil {
			break
		}
		pageNo := binary.BigEndian.Uint32(frameBuf[0:4])
		dbSizeAfter := binary.BigEndian.Uint32(frameBuf[4:8])
		salt1 := binary.BigEndian.Uint32(frameBuf[8:12])
		salt2 := binary.BigEndian.Uint32(frameBuf[12:16])
		frameS0 := binary.BigEndian.Uint32(frameBuf[16:20])
		frameS1 := binary.BigEndian.Uint32(frameBuf[20:24])
		if pageNo == 0 || salt1 != hdrSalt1 || salt2 != hdrSalt2 {
			break
		}
		s0, s1 = walChecksumStep(frameBuf[0:8], s0, s1, bigEndianCksum)
		s0, s1 = walChecksumStep(frameBuf[24:], s0, s1, bigEndianCksum)
		if s0 != frameS0 || s1 != frameS1 {
			break
		}
		pending[pageNo] = off + 24
		if dbSizeAfter > 0 {
			for p, pOff := range pending {
				committed[p] = pOff
			}
			clear(pending)
			for p := range committed {
				if p > dbSizeAfter {
					delete(committed, p)
				}
			}
		}
	}

	if len(committed) == 0 {
		_ = wf.Close()
		return nil
	}
	r.walFile = wf
	r.committedPages = committed
	return nil
}

func (r *DB) readPage(pageNo uint32, dst []byte) error {
	if pageNo == 0 {
		return errors.New("sqlite page 0 reference")
	}
	if len(dst) < r.pageSize {
		return errors.New("sqlite page buffer too small")
	}
	if r.walFile != nil {
		if walOff, ok := r.committedPages[pageNo]; ok {
			_, err := readFullAt(r.walFile, dst[:r.pageSize], walOff)
			return err
		}
	}
	dbOff := int64(pageNo-1) * int64(r.pageSize)
	_, err := readFullAt(r.dbFile, dst[:r.pageSize], dbOff)
	return err
}

func (r *DB) loadSchema() error {
	return r.ScanTableCols(1, 4, -1, func(_ int64, cols []Value) error {
		if len(cols) < 5 {
			return nil
		}
		objType, _ := cols[0].Text()
		if !strings.EqualFold(objType, "table") {
			return nil
		}
		name, _ := cols[1].Text()
		rp, ok := cols[3].Int64()
		if name == "" || !ok || rp <= 0 {
			return nil
		}
		sqlStr, _ := cols[4].Text()
		colIndex, rowidAliasCol := parseSQLiteCreateTable(sqlStr)
		r.tables[name] = TableInfo{
			Name:          name,
			RootPage:      uint32(rp),
			ColIndex:      colIndex,
			RowidAliasCol: rowidAliasCol,
		}
		return nil
	})
}

func (r *DB) Table(name string) (TableInfo, bool) {
	info, ok := r.tables[name]
	return info, ok
}

func (r *DB) ScanTableCols(rootPage uint32, maxCol int, rowidAliasCol int, fn func(rowID int64, cols []Value) error) error {
	return r.ScanTableFiltered(rootPage, -1, maxCol, rowidAliasCol, nil, fn)
}

func (r *DB) ScanTableFiltered(
	rootPage uint32,
	prefixMaxCol int,
	fullMaxCol int,
	rowidAliasCol int,
	accept func(rowID int64, prefix []Value, serialSizes []int) bool,
	fn func(rowID int64, cols []Value) error,
) error {
	if rootPage == 0 {
		return nil
	}
	visited := make(map[uint32]bool)
	return r.walkTablePage(rootPage, prefixMaxCol, fullMaxCol, rowidAliasCol, visited, accept, fn)
}

func (r *DB) walkTablePage(
	pageNo uint32,
	prefixMaxCol int,
	fullMaxCol int,
	rowidAliasCol int,
	visited map[uint32]bool,
	accept func(rowID int64, prefix []Value, serialSizes []int) bool,
	fn func(rowID int64, cols []Value) error,
) error {
	if visited[pageNo] {
		return fmt.Errorf("sqlite btree cycle on page %d", pageNo)
	}
	visited[pageNo] = true

	page := r.getPageBuf()
	defer r.putPageBuf(page)
	if err := r.readPage(pageNo, page); err != nil {
		return err
	}
	hdrOff := 0
	if pageNo == 1 {
		hdrOff = 100
	}
	if hdrOff+8 > r.usableSize {
		return errors.New("corrupt sqlite btree page header")
	}
	pageType := page[hdrOff]
	cellCount := int(binary.BigEndian.Uint16(page[hdrOff+3 : hdrOff+5]))

	switch pageType {
	case 0x05: // interior table b-tree page
		if hdrOff+12 > r.usableSize {
			return errors.New("corrupt sqlite interior page header")
		}
		rightChild := binary.BigEndian.Uint32(page[hdrOff+8 : hdrOff+12])
		ptrBase := hdrOff + 12
		if ptrBase+cellCount*2 > r.usableSize {
			return errors.New("corrupt sqlite interior cell pointer array")
		}
		for i := 0; i < cellCount; i++ {
			cellOff := int(binary.BigEndian.Uint16(page[ptrBase+i*2 : ptrBase+i*2+2]))
			if cellOff+4 > r.usableSize {
				return errors.New("corrupt sqlite interior cell")
			}
			leftChild := binary.BigEndian.Uint32(page[cellOff : cellOff+4])
			if err := r.walkTablePage(leftChild, prefixMaxCol, fullMaxCol, rowidAliasCol, visited, accept, fn); err != nil {
				return err
			}
		}
		return r.walkTablePage(rightChild, prefixMaxCol, fullMaxCol, rowidAliasCol, visited, accept, fn)

	case 0x0d: // leaf table b-tree page
		ptrBase := hdrOff + 8
		if ptrBase+cellCount*2 > r.usableSize {
			return errors.New("corrupt sqlite leaf cell pointer array")
		}
		for i := 0; i < cellCount; i++ {
			cellOff := int(binary.BigEndian.Uint16(page[ptrBase+i*2 : ptrBase+i*2+2]))
			if cellOff >= r.usableSize {
				return errors.New("corrupt sqlite leaf cell offset")
			}
			rowID, cols, matched, err := r.decodeLeafCellFiltered(page, cellOff, prefixMaxCol, fullMaxCol, rowidAliasCol, accept)
			if err != nil {
				return err
			}
			if !matched {
				continue
			}
			if err := fn(rowID, cols); err != nil {
				return err
			}
		}
		return nil

	default:
		return fmt.Errorf("unexpected sqlite table page type 0x%02x on page %d", pageType, pageNo)
	}
}

func readSQLiteVarint(b []byte) (int64, int, error) {
	if len(b) == 0 {
		return 0, 0, errors.New("truncated sqlite varint")
	}
	var v uint64
	limit := min(8, len(b))
	for i := 0; i < limit; i++ {
		by := b[i]
		v = (v << 7) | uint64(by&0x7f)
		if by < 0x80 {
			return int64(v), i + 1, nil
		}
	}
	if len(b) < 9 {
		return 0, 0, errors.New("truncated sqlite 9-byte varint")
	}
	v = (v << 8) | uint64(b[8])
	return int64(v), 9, nil
}

func sqliteInlinePayloadLen(payloadSize, usableSize int) int {
	maxLocal := usableSize - 35
	if payloadSize <= maxLocal {
		return payloadSize
	}
	minLocal := ((usableSize - 12) * 32 / 255) - 23
	k := minLocal + ((payloadSize - minLocal) % (usableSize - 4))
	if k <= maxLocal {
		return k
	}
	return minLocal
}

func (r *DB) decodeLeafCellFiltered(
	page []byte,
	cellOff int,
	prefixMaxCol int,
	fullMaxCol int,
	rowidAliasCol int,
	accept func(rowID int64, prefix []Value, serialSizes []int) bool,
) (int64, []Value, bool, error) {
	payloadSize64, n1, err := readSQLiteVarint(page[cellOff:])
	if err != nil || payloadSize64 < 0 {
		return 0, nil, false, errors.New("invalid sqlite cell payload size")
	}
	rowID, n2, err := readSQLiteVarint(page[cellOff+n1:])
	if err != nil {
		return 0, nil, false, errors.New("invalid sqlite cell rowid")
	}
	payloadSize := int(payloadSize64)
	payloadStart := cellOff + n1 + n2
	localLen := sqliteInlinePayloadLen(payloadSize, r.usableSize)
	if payloadStart+localLen > r.usableSize {
		return 0, nil, false, errors.New("sqlite leaf cell exceeds usable page")
	}

	var nextOverflow uint32
	if localLen < payloadSize {
		if payloadStart+localLen+4 > r.usableSize {
			return 0, nil, false, errors.New("sqlite leaf cell overflow pointer truncated")
		}
		nextOverflow = binary.BigEndian.Uint32(page[payloadStart+localLen : payloadStart+localLen+4])
	}

	buf := make([]byte, localLen, min(payloadSize, localLen+4096))
	copy(buf, page[payloadStart:payloadStart+localLen])
	var ovVisited map[uint32]bool

	ensureBytes := func(need int) error {
		if need > payloadSize {
			return errors.New("sqlite record exceeds payload size")
		}
		for len(buf) < need {
			if nextOverflow == 0 {
				return errors.New("sqlite overflow chain ended early")
			}
			if ovVisited == nil {
				ovVisited = make(map[uint32]bool)
			}
			if ovVisited[nextOverflow] {
				return errors.New("sqlite overflow page cycle")
			}
			ovVisited[nextOverflow] = true
			if len(r.ovBuf) != r.pageSize {
				r.ovBuf = make([]byte, r.pageSize)
			}
			if err := r.readPage(nextOverflow, r.ovBuf); err != nil {
				return err
			}
			nxt := binary.BigEndian.Uint32(r.ovBuf[0:4])
			avail := min(r.usableSize-4, payloadSize-len(buf))
			if avail <= 0 {
				return errors.New("invalid sqlite overflow page size")
			}
			buf = append(buf, r.ovBuf[4:4+avail]...)
			nextOverflow = nxt
		}
		return nil
	}

	if err := ensureBytes(min(payloadSize, 9)); err != nil {
		return 0, nil, false, err
	}
	hdrLen64, pos, err := readSQLiteVarint(buf)
	if err != nil || hdrLen64 < int64(pos) || hdrLen64 > int64(payloadSize) {
		return 0, nil, false, errors.New("invalid sqlite record header size")
	}
	hdrLen := int(hdrLen64)
	if err := ensureBytes(hdrLen); err != nil {
		return 0, nil, false, err
	}

	maxLimit := fullMaxCol
	if prefixMaxCol > maxLimit && fullMaxCol >= 0 {
		maxLimit = prefixMaxCol
	}
	if fullMaxCol < 0 {
		maxLimit = -1
	}

	serialTypes := make([]uint64, 0, max(4, maxLimit+1))
	serialSizes := make([]int, 0, max(4, maxLimit+1))
	prefixBody := 0
	fullBody := 0
	for pos < hdrLen {
		st64, n, err := readSQLiteVarint(buf[pos:hdrLen])
		if err != nil || st64 < 0 {
			return 0, nil, false, errors.New("invalid sqlite record serial type")
		}
		pos += n
		st := uint64(st64)
		sz := sqliteSerialSize(st)
		if sz < 0 {
			return 0, nil, false, fmt.Errorf("unsupported sqlite serial type %d", st)
		}
		// A column cannot be larger than what is left of the payload. Checking
		// each size against the remainder also keeps the running sum from
		// overflowing: serial types near 2^63 declare sizes near 2^62, and two
		// of them used to wrap the sum negative and slip past ensureBytes.
		if sz > payloadSize-hdrLen-fullBody {
			return 0, nil, false, errors.New("sqlite record exceeds payload size")
		}
		colIdx := len(serialTypes)
		serialTypes = append(serialTypes, st)
		serialSizes = append(serialSizes, sz)
		fullBody += sz
		if prefixMaxCol >= 0 && colIdx <= prefixMaxCol {
			prefixBody += sz
		}
		if maxLimit >= 0 && len(serialTypes) > maxLimit {
			break
		}
	}

	var vals []Value
	prefixCount := 0
	off := hdrLen
	if accept != nil {
		needPrefix := hdrLen + prefixBody
		if err := ensureBytes(needPrefix); err != nil {
			return 0, nil, false, err
		}
		if prefixMaxCol >= 0 {
			prefixCount = min(len(serialTypes), prefixMaxCol+1)
		}
		vals = make([]Value, len(serialTypes))
		for i := 0; i < prefixCount; i++ {
			sz := serialSizes[i]
			vals[i] = decodeSQLiteValue(serialTypes[i], buf[off:off+sz])
			off += sz
		}
		if rowidAliasCol >= 0 && rowidAliasCol < prefixCount && vals[rowidAliasCol].IsNull() {
			vals[rowidAliasCol] = Value{kind: Int, i: rowID}
		}
		if !accept(rowID, vals[:prefixCount], serialSizes) {
			return rowID, nil, false, nil
		}
	}

	if err := ensureBytes(hdrLen + fullBody); err != nil {
		return 0, nil, false, err
	}
	if vals == nil {
		vals = make([]Value, len(serialTypes))
	}
	for i := prefixCount; i < len(serialTypes); i++ {
		sz := serialSizes[i]
		vals[i] = decodeSQLiteValue(serialTypes[i], buf[off:off+sz])
		off += sz
	}
	if rowidAliasCol >= 0 && rowidAliasCol < len(vals) && vals[rowidAliasCol].IsNull() {
		vals[rowidAliasCol] = Value{kind: Int, i: rowID}
	}
	return rowID, vals, true, nil
}

func sqliteSerialSize(st uint64) int {
	switch st {
	case 0, 8, 9:
		return 0
	case 1:
		return 1
	case 2:
		return 2
	case 3:
		return 3
	case 4:
		return 4
	case 5:
		return 6
	case 6, 7:
		return 8
	case 10, 11:
		return -1
	default:
		if st%2 == 0 {
			return int((st - 12) / 2)
		}
		return int((st - 13) / 2)
	}
}

func decodeSQLiteValue(st uint64, b []byte) Value {
	switch st {
	case 0:
		return Value{kind: Null}
	case 1:
		return Value{kind: Int, i: int64(int8(b[0]))}
	case 2:
		return Value{kind: Int, i: int64(int16(binary.BigEndian.Uint16(b)))}
	case 3:
		v := int64(b[0])<<16 | int64(b[1])<<8 | int64(b[2])
		if v&(1<<23) != 0 {
			v -= 1 << 24
		}
		return Value{kind: Int, i: v}
	case 4:
		return Value{kind: Int, i: int64(int32(binary.BigEndian.Uint32(b)))}
	case 5:
		v := int64(b[0])<<40 | int64(b[1])<<32 | int64(b[2])<<24 | int64(b[3])<<16 | int64(b[4])<<8 | int64(b[5])
		if v&(int64(1)<<47) != 0 {
			v -= int64(1) << 48
		}
		return Value{kind: Int, i: v}
	case 6:
		return Value{kind: Int, i: int64(binary.BigEndian.Uint64(b))}
	case 7:
		return Value{kind: Float, f: math.Float64frombits(binary.BigEndian.Uint64(b))}
	case 8:
		return Value{kind: Int, i: 0}
	case 9:
		return Value{kind: Int, i: 1}
	default:
		cp := slices.Clone(b)
		if st%2 == 0 {
			return Value{kind: Blob, b: cp}
		}
		return Value{kind: Text, s: string(cp)}
	}
}

func parseSQLiteCreateTable(ddl string) (map[string]int, int) {
	colIndex := make(map[string]int)
	rowidAliasCol := -1

	openIdx := strings.IndexByte(ddl, '(')
	if openIdx == -1 {
		return colIndex, rowidAliasCol
	}
	closeIdx := matchingParen(ddl, openIdx)
	if closeIdx == -1 {
		return colIndex, rowidAliasCol
	}
	tailUpper := strings.ToUpper(ddl[closeIdx+1:])
	withoutRowID := strings.Contains(tailUpper, "WITHOUT") && strings.Contains(tailUpper, "ROWID")

	clauses := splitTopLevelCommas(ddl[openIdx+1 : closeIdx])
	colTypes := make([]string, 0, len(clauses))
	var inlinePKCol = -1
	var tablePKCols []string

	for _, rawClause := range clauses {
		clause := strings.TrimSpace(rawClause)
		if clause == "" {
			continue
		}
		firstTok, rest := nextSQLToken(clause)
		upperFirst := strings.ToUpper(firstTok)
		if upperFirst == "CONSTRAINT" {
			_, afterName := nextSQLToken(rest)
			kw, kwRest := nextSQLToken(afterName)
			upperFirst = strings.ToUpper(kw)
			rest = kwRest
		}
		switch upperFirst {
		case "PRIMARY":
			kw2, afterKey := nextSQLToken(rest)
			if strings.EqualFold(kw2, "KEY") {
				if pOpen := strings.IndexByte(afterKey, '('); pOpen != -1 {
					if pClose := matchingParen(afterKey, pOpen); pClose != -1 {
						pkParts := splitTopLevelCommas(afterKey[pOpen+1 : pClose])
						for _, p := range pkParts {
							pkCol, _ := nextSQLToken(p)
							tablePKCols = append(tablePKCols, strings.ToLower(unquoteSQLIdent(pkCol)))
						}
					}
				}
			}
			continue
		case "UNIQUE", "CHECK", "FOREIGN":
			continue
		}

		colName := strings.ToLower(unquoteSQLIdent(firstTok))
		if colName == "" {
			continue
		}
		idx := len(colTypes)
		colIndex[colName] = idx

		typeTok, _ := nextSQLToken(rest)
		typeUpper := strings.ToUpper(unquoteSQLIdent(typeTok))
		colTypes = append(colTypes, typeUpper)

		restUpper := " " + strings.ToUpper(rest) + " "
		if typeUpper == "INTEGER" && strings.Contains(restUpper, "PRIMARY") && strings.Contains(restUpper, "KEY") && !strings.Contains(restUpper, "DESC") {
			inlinePKCol = idx
		}
	}

	if !withoutRowID {
		if inlinePKCol >= 0 {
			rowidAliasCol = inlinePKCol
		} else if len(tablePKCols) == 1 {
			if idx, ok := colIndex[tablePKCols[0]]; ok && idx < len(colTypes) && colTypes[idx] == "INTEGER" {
				rowidAliasCol = idx
			}
		}
	}
	return colIndex, rowidAliasCol
}

func matchingParen(s string, openIdx int) int {
	depth := 0
	var quote byte
	for i := openIdx; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				if i+1 < len(s) && s[i+1] == quote {
					i++
					continue
				}
				quote = 0
			} else if quote == '[' && ch == ']' {
				quote = 0
			}
			continue
		}
		switch ch {
		case '`', '"', '\'':
			quote = ch
		case '[':
			quote = '['
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func splitTopLevelCommas(s string) []string {
	var parts []string
	depth := 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				if i+1 < len(s) && s[i+1] == quote {
					i++
					continue
				}
				quote = 0
			} else if quote == '[' && ch == ']' {
				quote = 0
			}
			continue
		}
		switch ch {
		case '`', '"', '\'':
			quote = ch
		case '[':
			quote = '['
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	if start <= len(s) {
		parts = append(parts, s[start:])
	}
	return parts
}

func nextSQLToken(s string) (tok, rest string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	ch := s[0]
	if ch == '`' || ch == '"' || ch == '\'' || ch == '[' {
		endCh := ch
		if ch == '[' {
			endCh = ']'
		}
		for i := 1; i < len(s); i++ {
			if s[i] == endCh {
				if ch != '[' && i+1 < len(s) && s[i+1] == endCh {
					i++
					continue
				}
				return s[:i+1], strings.TrimSpace(s[i+1:])
			}
		}
		return s, ""
	}
	i := 0
	for i < len(s) {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '(' || c == ')' || c == ',' {
			break
		}
		i++
	}
	if i == 0 {
		return s[:1], strings.TrimSpace(s[1:])
	}
	return s[:i], strings.TrimSpace(s[i:])
}

func unquoteSQLIdent(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '`' && s[len(s)-1] == '`') || (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '[' && s[len(s)-1] == ']') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// SafeTextCol returns cols[idx].Text() if idx is in bounds.
func SafeTextCol(cols []Value, idx int) (string, bool) {
	if idx < 0 || idx >= len(cols) {
		return "", false
	}
	return cols[idx].Text()
}

// SafeIntCol returns cols[idx].Int64() if idx is in bounds.
func SafeIntCol(cols []Value, idx int) (int64, bool) {
	if idx < 0 || idx >= len(cols) {
		return 0, false
	}
	return cols[idx].Int64()
}

// SafeBlobOrTextCol returns cols[idx].Blob() if idx is in bounds.
func SafeBlobOrTextCol(cols []Value, idx int) ([]byte, bool) {
	if idx < 0 || idx >= len(cols) {
		return nil, false
	}
	return cols[idx].Blob()
}
