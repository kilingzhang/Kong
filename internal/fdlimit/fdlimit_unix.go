//go:build unix

package fdlimit

import "syscall"

const defaultSoftCap uint64 = 1048576

func init() {
	_, _ = Raise()
}

// MaxOpenFiles returns the highest per-process soft open-file limit permitted
// by the operating system.
func MaxOpenFiles() uint64 {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return 0
	}
	target := targetSoftLimit(lim)
	if lim.Cur > target {
		return lim.Cur
	}
	return target
}

// Raise elevates RLIMIT_NOFILE to the OS per-process ceiling and clears Go's
// saved initial RLIMIT_NOFILE so spawned child processes inherit the raised limit.
func Raise() (syscall.Rlimit, error) {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return lim, err
	}
	desired := lim
	if target := targetSoftLimit(lim); target > desired.Cur {
		desired.Cur = target
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &desired); err != nil {
		if desired.Cur != lim.Cur {
			if fallbackErr := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim); fallbackErr == nil {
				return lim, nil
			}
		}
		return lim, err
	}
	_ = syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim)
	return lim, nil
}
