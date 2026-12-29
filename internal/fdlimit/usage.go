//go:build (darwin && !ios) || linux

package fdlimit

import "syscall"

// InUse returns how many files this process has open and how many it may
// have. The limit is 0 where that cannot be told.
func InUse() (used, limit uint64) {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return 0, 0
	}
	used, ok := openNow()
	if !ok {
		return 0, 0
	}
	return used, allowed(lim)
}
