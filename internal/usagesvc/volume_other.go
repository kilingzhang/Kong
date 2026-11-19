//go:build windows

package usagesvc

import (
	"fmt"
	"os"
)

func statVolumeID(path string, _ os.FileInfo) string {
	return path
}

func statDBFingerprintPart(path string) (size int64, mtimeNano int64, part string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, "", err
	}
	size = info.Size()
	mtimeNano = info.ModTime().UnixNano()
	return size, mtimeNano, fmt.Sprintf("%d:%d", size, mtimeNano), nil
}
