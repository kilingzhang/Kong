//go:build !ios && !android

package worktree

import (
	"crypto/sha1"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func buildSyntheticIndexV2(t *testing.T, version uint32, entries []struct {
	path   string
	mode   uint32
	mtimeS uint32
	mtimeN uint32
	size   uint32
	flags  uint16
}) []byte {
	t.Helper()
	var buf []byte
	buf = append(buf, 'D', 'I', 'R', 'C')
	buf = binary.BigEndian.AppendUint32(buf, version)
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(entries)))
	for _, e := range entries {
		start := len(buf)
		buf = binary.BigEndian.AppendUint32(buf, e.mtimeS) // ctime_s
		buf = binary.BigEndian.AppendUint32(buf, e.mtimeN) // ctime_n
		buf = binary.BigEndian.AppendUint32(buf, e.mtimeS) // mtime_s
		buf = binary.BigEndian.AppendUint32(buf, e.mtimeN) // mtime_n
		buf = binary.BigEndian.AppendUint32(buf, 1)        // dev
		buf = binary.BigEndian.AppendUint32(buf, 100)      // ino
		buf = binary.BigEndian.AppendUint32(buf, e.mode)   // mode
		buf = binary.BigEndian.AppendUint32(buf, 501)      // uid
		buf = binary.BigEndian.AppendUint32(buf, 20)       // gid
		buf = binary.BigEndian.AppendUint32(buf, e.size)   // size
		var oid [20]byte
		oid[0] = 0xab
		buf = append(buf, oid[:]...)
		flags := e.flags
		if flags == 0 {
			nameLen := len(e.path)
			if nameLen > 0x0fff {
				nameLen = 0x0fff
			}
			flags = uint16(nameLen)
		}
		buf = binary.BigEndian.AppendUint16(buf, flags)
		buf = append(buf, []byte(e.path)...)
		buf = append(buf, 0)
		for (len(buf)-start)%8 != 0 {
			buf = append(buf, 0)
		}
	}
	sum := sha1.Sum(buf)
	buf = append(buf, sum[:]...)
	return buf
}

func TestRestatIndexRoundTripAndVerify(t *testing.T) {
	raw := buildSyntheticIndexV2(t, 2, []struct {
		path   string
		mode   uint32
		mtimeS uint32
		mtimeN uint32
		size   uint32
		flags  uint16
	}{
		{path: "a.txt", mode: 0o100644, mtimeS: 1700000000, mtimeN: 123456789, size: 42},
		{path: "bin/run.sh", mode: 0o100755, mtimeS: 1700000001, mtimeN: 987654321, size: 99},
	})

	parsed := ParseIndex(raw)
	if parsed == nil {
		t.Fatalf("ParseIndex returned nil for valid v2 index")
	}
	if len(parsed.Entries) != 2 || parsed.Entries[0].Path != "a.txt" || parsed.Entries[1].Path != "bin/run.sh" {
		t.Fatalf("unexpected parsed entries: %+v", parsed.Entries)
	}

	// Verify=true succeeds when mtime/size/kind match and updates dev/ino/ctime/uid/gid + SHA-1 trailer.
	stats := []*IndexEntryStat{
		{
			CtimeSeconds: 1700000100, CtimeNanoseconds: 1,
			MtimeSeconds: 1700000000, MtimeNanoseconds: 123456789,
			Dev: 7, Ino: 7001, UID: 502, GID: 21, Size: 42, Kind: IndexKindFile,
		},
		{
			CtimeSeconds: 1700000101, CtimeNanoseconds: 2,
			MtimeSeconds: 1700000001, MtimeNanoseconds: 987654321,
			Dev: 7, Ino: 7002, UID: 502, GID: 21, Size: 99, Kind: IndexKindExecutable,
		},
	}
	restated := RestatIndex(parsed, stats, true)
	if restated == nil {
		t.Fatalf("RestatIndex(verify=true) returned nil for matching stats")
	}
	reparsed := ParseIndex(restated)
	if reparsed == nil {
		t.Fatalf("ParseIndex rejected restated index (bad SHA-1 trailer or layout)")
	}
	if gotIno := binary.BigEndian.Uint32(restated[reparsed.Entries[0].Offset+20:]); gotIno != 7001 {
		t.Fatalf("updated ino: got %d, want 7001", gotIno)
	}

	// Verify=true rejects mismatched size or mtime.
	badStats := []*IndexEntryStat{
		{
			MtimeSeconds: 1700000000, MtimeNanoseconds: 123456789,
			Dev: 7, Ino: 7001, Size: 43, Kind: IndexKindFile,
		},
		stats[1],
	}
	if RestatIndex(parsed, badStats, true) != nil {
		t.Fatalf("RestatIndex(verify=true) should reject size mismatch")
	}

	// Duplicate dev:ino (case-insensitive collision) must be rejected.
	dupStats := []*IndexEntryStat{
		stats[0],
		{
			MtimeSeconds: 1700000001, MtimeNanoseconds: 987654321,
			Dev: 7, Ino: 7001, Size: 99, Kind: IndexKindExecutable,
		},
	}
	if RestatIndex(parsed, dupStats, true) != nil {
		t.Fatalf("RestatIndex should reject colliding dev:ino")
	}

	// Reject version 4 and corrupted SHA-1.
	v4 := buildSyntheticIndexV2(t, 4, nil)
	if ParseIndex(v4) != nil {
		t.Fatalf("ParseIndex should reject v4 index")
	}
	corrupt := append([]byte(nil), raw...)
	corrupt[len(corrupt)-1] ^= 0xff
	if ParseIndex(corrupt) != nil {
		t.Fatalf("ParseIndex should reject corrupted checksum")
	}

	// Real filesystem lstat helper smoke test.
	tmp := t.TempDir()
	f := filepath.Join(tmp, "hello.txt")
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := StatIndexEntry(f)
	if err != nil || st == nil || st.Kind != IndexKindFile || st.Size != 5 {
		t.Fatalf("StatIndexEntry: got (%+v, %v), want file size 5", st, err)
	}
}
