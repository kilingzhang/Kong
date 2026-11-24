//go:build !ios && !android

package worktree

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
)

// IndexEntryKind classifies a Git index entry's expected filesystem type.
type IndexEntryKind string

const (
	IndexKindFile       IndexEntryKind = "file"
	IndexKindExecutable IndexEntryKind = "executable"
	IndexKindSymlink    IndexEntryKind = "symlink"
	IndexKindDirectory  IndexEntryKind = "directory"
	IndexKindOther      IndexEntryKind = "other"
)

// IndexEntryStat holds the 32-bit stat fields Git compares inside an index entry.
type IndexEntryStat struct {
	CtimeSeconds     uint32
	CtimeNanoseconds uint32
	MtimeSeconds     uint32
	MtimeNanoseconds uint32
	Dev              uint32
	Ino              uint32
	UID              uint32
	GID              uint32
	Size             uint32
	Kind             IndexEntryKind
}

// ParsedIndexEntry locates one tracked path inside a parsed Git index buffer.
type ParsedIndexEntry struct {
	Offset int
	Path   string
}

// ParsedIndex is a validated Git v2/v3 SHA-1 index buffer and its entry table.
type ParsedIndex struct {
	Bytes   []byte
	Entries []ParsedIndexEntry
}

const (
	indexEntryFixedBytes   = 62
	indexSHA1Bytes         = 20
	indexModeTypeMask      = 0o170000
	indexModeRegular       = 0o100000
	indexModeSymlink       = 0o120000
	indexModeGitlink       = 0o160000
	indexFlagAssumeValid   = 0x8000
	indexFlagExtended      = 0x4000
	indexFlagStage         = 0x3000
	indexFlagNameLength    = 0x0fff
	indexExtSkipWorktree   = 0x4000
)

var unsafeIndexExtensions = map[string]bool{
	"link": true,
	"FSMN": true,
	"sdir": true,
	"UNTR": true,
}

// ParseIndex parses a SHA-1 Git index (version 2 or 3). Anything unsupported
// (v4, conflicts, assume-valid, skip-worktree, split-index, fsmonitor, bad checksum)
// returns nil so callers fall back to stock Git.
func ParseIndex(raw []byte) *ParsedIndex {
	if len(raw) < 12+indexSHA1Bytes {
		return nil
	}
	if string(raw[:4]) != "DIRC" {
		return nil
	}
	version := binary.BigEndian.Uint32(raw[4:8])
	if version != 2 && version != 3 {
		return nil
	}
	payloadEnd := len(raw) - indexSHA1Bytes
	sum := sha1.Sum(raw[:payloadEnd])
	if !bytes.Equal(sum[:], raw[payloadEnd:]) {
		return nil
	}

	count := int(binary.BigEndian.Uint32(raw[8:12]))
	maxPossible := (payloadEnd - 12) / indexEntryFixedBytes
	if count < 0 || count > maxPossible {
		return nil
	}
	entries := make([]ParsedIndexEntry, 0, count)
	offset := 12
	for i := 0; i < count; i++ {
		if offset+indexEntryFixedBytes > payloadEnd {
			return nil
		}
		flags := binary.BigEndian.Uint16(raw[offset+60 : offset+62])
		if flags&(indexFlagAssumeValid|indexFlagStage) != 0 {
			return nil
		}
		nameStart := offset + indexEntryFixedBytes
		if flags&indexFlagExtended != 0 {
			if version < 3 || nameStart+2 > payloadEnd {
				return nil
			}
			extFlags := binary.BigEndian.Uint16(raw[nameStart : nameStart+2])
			if extFlags&indexExtSkipWorktree != 0 {
				return nil
			}
			nameStart += 2
		}
		nameLen := int(flags & indexFlagNameLength)
		var nameEnd int
		if nameLen < indexFlagNameLength {
			nameEnd = nameStart + nameLen
		} else {
			rel := bytes.IndexByte(raw[nameStart:payloadEnd], 0)
			if rel < 0 {
				return nil
			}
			nameEnd = nameStart + rel
		}
		if nameEnd >= payloadEnd || raw[nameEnd] != 0 {
			return nil
		}
		entries = append(entries, ParsedIndexEntry{
			Offset: offset,
			Path:   string(raw[nameStart:nameEnd]),
		})
		// Entries are NUL-padded to an 8-byte boundary with at least one NUL.
		offset += (nameEnd - offset + 8) & ^7
	}

	for offset < payloadEnd {
		if offset+8 > payloadEnd {
			return nil
		}
		sig := string(raw[offset : offset+4])
		if unsafeIndexExtensions[sig] {
			return nil
		}
		extLen := int(binary.BigEndian.Uint32(raw[offset+4 : offset+8]))
		if extLen < 0 || offset+8+extLen > payloadEnd {
			return nil
		}
		offset += 8 + extLen
	}
	if offset != payloadEnd {
		return nil
	}
	return &ParsedIndex{Bytes: raw, Entries: entries}
}

func indexKindForMode(mode uint32) IndexEntryKind {
	switch mode & indexModeTypeMask {
	case indexModeRegular:
		if mode&0o111 != 0 {
			return IndexKindExecutable
		}
		return IndexKindFile
	case indexModeSymlink:
		return IndexKindSymlink
	case indexModeGitlink:
		return IndexKindDirectory
	default:
		return IndexKindOther
	}
}

// RestatIndex returns a copy of parsed.Bytes with every entry's stat fields rewritten from stats
// and the trailing SHA-1 recomputed. When verify is true, any mtime, size, kind, or dev:ino
// collision mismatch returns nil.
func RestatIndex(parsed *ParsedIndex, stats []*IndexEntryStat, verify bool) []byte {
	if parsed == nil || len(stats) != len(parsed.Entries) {
		return nil
	}
	out := make([]byte, len(parsed.Bytes))
	copy(out, parsed.Bytes)

	seenInodes := make(map[string]struct{}, len(parsed.Entries))
	for i, entry := range parsed.Entries {
		st := stats[i]
		off := entry.Offset
		mode := binary.BigEndian.Uint32(out[off+24 : off+28])
		kind := indexKindForMode(mode)
		if st == nil {
			if kind != IndexKindDirectory {
				return nil
			}
			continue
		}
		if st.Kind != kind {
			return nil
		}
		if kind != IndexKindDirectory {
			key := fmt.Sprintf("%d:%d", st.Dev, st.Ino)
			if _, dup := seenInodes[key]; dup {
				return nil
			}
			seenInodes[key] = struct{}{}
		}
		if verify && kind != IndexKindDirectory {
			if binary.BigEndian.Uint32(out[off+8:off+12]) != st.MtimeSeconds ||
				binary.BigEndian.Uint32(out[off+12:off+16]) != st.MtimeNanoseconds ||
				binary.BigEndian.Uint32(out[off+36:off+40]) != st.Size {
				return nil
			}
		}
		binary.BigEndian.PutUint32(out[off:off+4], st.CtimeSeconds)
		binary.BigEndian.PutUint32(out[off+4:off+8], st.CtimeNanoseconds)
		binary.BigEndian.PutUint32(out[off+8:off+12], st.MtimeSeconds)
		binary.BigEndian.PutUint32(out[off+12:off+16], st.MtimeNanoseconds)
		binary.BigEndian.PutUint32(out[off+16:off+20], st.Dev)
		binary.BigEndian.PutUint32(out[off+20:off+24], st.Ino)
		binary.BigEndian.PutUint32(out[off+28:off+32], st.UID)
		binary.BigEndian.PutUint32(out[off+32:off+36], st.GID)
		binary.BigEndian.PutUint32(out[off+36:off+40], st.Size)
	}

	payloadEnd := len(out) - indexSHA1Bytes
	sum := sha1.Sum(out[:payloadEnd])
	copy(out[payloadEnd:], sum[:])
	return out
}
