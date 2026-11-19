//go:build !windows

package usagesvc

import (
	"fmt"
	"os"
	"syscall"
)

func statVolumeID(path string, info os.FileInfo) string {
	if info == nil {
		return path
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	}
	return path
}

func statDBFingerprintPart(path string) (size int64, mtimeNano int64, part string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, "", err
	}
	size = info.Size()
	mtimeNano = info.ModTime().UnixNano()
	var ctimeNano int64
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		ctimeNano = statCtimeNanos(st)
	}
	return size, mtimeNano, fmt.Sprintf("%d:%d:%d", size, mtimeNano, ctimeNano), nil
}
