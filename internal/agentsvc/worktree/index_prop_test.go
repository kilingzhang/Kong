//go:build !ios && !android

package worktree

import (
	"crypto/sha1"
	"encoding/binary"
	"runtime"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// propSealIndex appends the SHA-1 trailer that makes body a well-formed index buffer.
func propSealIndex(body []byte) []byte {
	sum := sha1.Sum(body)
	return append(body, sum[:]...)
}

// propBuildIndex encodes a version 2 index holding one regular-file entry per path.
func propBuildIndex(paths []string) []byte {
	body := []byte("DIRC")
	body = binary.BigEndian.AppendUint32(body, 2)
	body = binary.BigEndian.AppendUint32(body, uint32(len(paths)))
	for _, p := range paths {
		start := len(body)
		entry := make([]byte, indexEntryFixedBytes)
		binary.BigEndian.PutUint32(entry[24:28], 0o100644)
		binary.BigEndian.PutUint16(entry[60:62], uint16(len(p)))
		body = append(body, entry...)
		body = append(body, p...)
		padded := (len(body) - start + 8) &^ 7
		body = append(body, make([]byte, start+padded-len(body))...)
	}
	return propSealIndex(body)
}

// TestProp_IndexRoundTrip: every generated index parses back to the same paths in order, and a
// restat with fresh stat values yields a buffer that parses to the same paths again and carries
// exactly the stat values written.
func TestProp_IndexRoundTrip(t *testing.T) {
	pathGen := rapid.StringMatching(`[a-zA-Z0-9._/ -]{1,40}`)
	rapid.Check(t, func(rt *rapid.T) {
		paths := rapid.SliceOfN(pathGen, 0, 12).Draw(rt, "paths")
		raw := propBuildIndex(paths)
		parsed := ParseIndex(raw)
		if parsed == nil {
			rt.Fatalf("well-formed index with %d entries was rejected", len(paths))
		}
		if len(parsed.Entries) != len(paths) {
			rt.Fatalf("parsed %d entries, want %d", len(parsed.Entries), len(paths))
		}
		stats := make([]*IndexEntryStat, len(paths))
		for i, entry := range parsed.Entries {
			if entry.Path != paths[i] {
				rt.Fatalf("entry %d path %q, want %q", i, entry.Path, paths[i])
			}
			stats[i] = &IndexEntryStat{
				MtimeSeconds: rapid.Uint32().Draw(rt, "mtime"),
				Size:         rapid.Uint32().Draw(rt, "size"),
				Dev:          1,
				Ino:          uint32(i + 1),
				Kind:         IndexKindFile,
			}
		}
		restated := RestatIndex(parsed, stats, false)
		if restated == nil {
			rt.Fatal("restat of a freshly parsed index failed")
		}
		again := ParseIndex(restated)
		if again == nil || len(again.Entries) != len(paths) {
			rt.Fatalf("restated index no longer parses: %+v", again)
		}
		for i, entry := range again.Entries {
			if entry.Path != paths[i] || entry.Offset != parsed.Entries[i].Offset {
				rt.Fatalf("restat moved entry %d: %+v", i, entry)
			}
			if got := binary.BigEndian.Uint32(restated[entry.Offset+8 : entry.Offset+12]); got != stats[i].MtimeSeconds {
				rt.Fatalf("entry %d mtime %d, want %d", i, got, stats[i].MtimeSeconds)
			}
			if got := binary.BigEndian.Uint32(restated[entry.Offset+36 : entry.Offset+40]); got != stats[i].Size {
				rt.Fatalf("entry %d size %d, want %d", i, got, stats[i].Size)
			}
		}
		if RestatIndex(again, stats, true) == nil {
			rt.Fatal("verify rejected stats that were just written")
		}
	})
}

// TestProp_ParseIndexAllocationBoundedByInput: an index header may claim any entry count, but the
// parser never reserves more memory than the buffer itself could describe.
func TestProp_ParseIndexAllocationBoundedByInput(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		paths := rapid.SliceOfN(rapid.StringMatching(`[a-z]{1,8}`), 0, 4).Draw(rt, "paths")
		raw := propBuildIndex(paths)
		body := raw[:len(raw)-indexSHA1Bytes]
		claimed := rapid.Uint32Range(1<<19, 1<<22).Draw(rt, "claimedCount")
		binary.BigEndian.PutUint32(body[8:12], claimed)
		forged := propSealIndex(append([]byte(nil), body...))

		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		parsed := ParseIndex(forged)
		runtime.ReadMemStats(&after)
		if parsed != nil {
			rt.Fatalf("index claiming %d entries in %d bytes was accepted", claimed, len(forged))
		}
		if grown := after.TotalAlloc - before.TotalAlloc; grown > 1<<20 {
			rt.Fatalf("parsing %d bytes claiming %d entries allocated %d bytes", len(forged), claimed, grown)
		}
	})
}

// FuzzParseIndex: arbitrary bytes never panic the parser, and anything it accepts has entry
// offsets inside the buffer and survives a no-op restat.
func FuzzParseIndex(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("DIRC"))
	f.Add(propBuildIndex(nil))
	f.Add(propBuildIndex([]string{"a.txt", "dir/b.txt"}))
	f.Add(propBuildIndex([]string{strings.Repeat("p", 200)}))
	f.Fuzz(func(t *testing.T, raw []byte) {
		check := func(buf []byte) {
			parsed := ParseIndex(buf)
			if parsed == nil {
				return
			}
			for _, entry := range parsed.Entries {
				if entry.Offset < 12 || entry.Offset+indexEntryFixedBytes > len(buf)-indexSHA1Bytes {
					t.Fatalf("entry offset %d outside a %d byte buffer", entry.Offset, len(buf))
				}
			}
			_ = RestatIndex(parsed, make([]*IndexEntryStat, len(parsed.Entries)), true)
		}
		check(raw)
		// Also exercise the parser past the checksum gate.
		if len(raw) >= 12 {
			check(propSealIndex(append([]byte(nil), raw...)))
		}
	})
}

// FuzzParseGoModRelativeReplaces: arbitrary go.mod text never panics, and every reported sibling
// is a single path segment that cannot climb out of the worktree parent directory.
func FuzzParseGoModRelativeReplaces(f *testing.F) {
	f.Add([]byte("module x\nreplace a => ../mygo\n"))
	f.Add([]byte("replace (\n\ta => ../../etc\n\tb => ../ok/sub // c\n)\n"))
	f.Add([]byte("replace a => ..\\win\nreplace b => ../..\n"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, name := range ParseGoModRelativeReplaces(raw) {
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
				t.Fatalf("unsafe sibling name %q from %q", name, raw)
			}
		}
		_ = parseGitStatusPorcelainZ(raw)
		_ = parseWorktreeListPorcelain(string(raw))
	})
}
