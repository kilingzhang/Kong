//go:build linux

package usagesvc

import "syscall"

func statCtimeNanos(st *syscall.Stat_t) int64 {
	return st.Ctim.Nano()
}
