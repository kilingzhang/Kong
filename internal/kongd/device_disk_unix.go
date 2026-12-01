//go:build (darwin && !ios) || (linux && !android)

package kongd

import "golang.org/x/sys/unix"

func deviceFreeDisk(root string) uint64 {
	var stats unix.Statfs_t
	if unix.Statfs(root, &stats) != nil || stats.Bsize <= 0 {
		return 0
	}
	return stats.Bavail * uint64(stats.Bsize)
}
