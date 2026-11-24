//go:build !darwin && !ios && !android

package worktree

import (
	"errors"
	"os"
)

// StatIndexEntry returns basic lstat metadata on non-darwin platforms (where CoW cache is disabled).
func StatIndexEntry(path string) (*IndexEntryStat, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	kind := IndexKindOther
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		kind = IndexKindSymlink
	case fi.IsDir():
		kind = IndexKindDirectory
	case fi.Mode().IsRegular():
		if fi.Mode()&0o111 != 0 {
			kind = IndexKindExecutable
		} else {
			kind = IndexKindFile
		}
	}
	mt := fi.ModTime()
	return &IndexEntryStat{
		CtimeSeconds:     uint32(mt.Unix()),
		CtimeNanoseconds: uint32(mt.Nanosecond()),
		MtimeSeconds:     uint32(mt.Unix()),
		MtimeNanoseconds: uint32(mt.Nanosecond()),
		Size:             uint32(fi.Size()),
		Kind:             kind,
	}, nil
}

func cloneFileOrDir(src, dst string) error {
	return errors.New("copy-on-write clone not supported on this platform")
}

func sameDevice(a, b string) bool {
	return false
}

func lstatMtimeNs(path string) (int64, bool) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, false
	}
	return fi.ModTime().UnixNano(), true
}

func platformSupportsClone() bool {
	return false
}
