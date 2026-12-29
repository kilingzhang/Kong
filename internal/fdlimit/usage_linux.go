//go:build linux

package fdlimit

import (
	"errors"
	"os"
	"syscall"
)

// openNow counts the files this process has open.
func openNow() (uint64, bool) {
	dir, err := os.Open("/proc/self/fd")
	if errors.Is(err, syscall.EMFILE) {
		var lim syscall.Rlimit
		err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim)
		return lim.Cur, err == nil // all of them
	}
	if err != nil {
		return 0, false
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil || len(names) == 0 {
		return 0, false
	}
	return uint64(len(names) - 1), true // one of them is dir
}

func allowed(lim syscall.Rlimit) uint64 { return lim.Cur }
