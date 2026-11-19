//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package usagesvc

import "syscall"

func statCtimeNanos(*syscall.Stat_t) int64 {
	return 0
}
