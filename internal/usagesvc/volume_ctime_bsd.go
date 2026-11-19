//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package usagesvc

import "syscall"

func statCtimeNanos(st *syscall.Stat_t) int64 {
	return st.Ctimespec.Nano()
}
