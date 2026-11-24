//go:build darwin && !ios

package worktree

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// StatIndexEntry reads Git-compatible 32-bit lstat metadata for path.
// Returns (nil, nil) if path does not exist.
func StatIndexEntry(path string) (*IndexEntryStat, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, nil
		}
		return nil, err
	}
	mode := uint32(st.Mode)
	var kind IndexEntryKind
	switch mode & unix.S_IFMT {
	case unix.S_IFREG:
		if mode&0o111 != 0 {
			kind = IndexKindExecutable
		} else {
			kind = IndexKindFile
		}
	case unix.S_IFLNK:
		kind = IndexKindSymlink
	case unix.S_IFDIR:
		kind = IndexKindDirectory
	default:
		kind = IndexKindOther
	}
	return &IndexEntryStat{
		CtimeSeconds:     uint32(st.Ctim.Sec),
		CtimeNanoseconds: uint32(st.Ctim.Nsec),
		MtimeSeconds:     uint32(st.Mtim.Sec),
		MtimeNanoseconds: uint32(st.Mtim.Nsec),
		Dev:              uint32(st.Dev),
		Ino:              uint32(st.Ino),
		UID:              st.Uid,
		GID:              st.Gid,
		Size:             uint32(st.Size),
		Kind:             kind,
	}, nil
}

func cloneFileOrDir(src, dst string) error {
	return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
}

func sameDevice(a, b string) bool {
	var sa, sb unix.Stat_t
	if err := unix.Stat(a, &sa); err != nil {
		return false
	}
	if err := unix.Stat(b, &sb); err != nil {
		return false
	}
	return sa.Dev == sb.Dev
}

func lstatMtimeNs(path string) (int64, bool) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return 0, false
	}
	return st.Mtim.Nano(), true
}

func platformSupportsClone() bool {
	return true
}

// Keep os referenced if needed by build tags.
var _ = os.ErrNotExist
