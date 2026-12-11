//go:build !darwin && !linux && !windows

package wsfs

import "io/fs"

// accessTimeUnixMs is 0: this system reports no access time.
func accessTimeUnixMs(fs.FileInfo) int64 {
	return 0
}
