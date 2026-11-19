//go:build unix && !darwin

package fdlimit

import "syscall"

func targetSoftLimit(lim syscall.Rlimit) uint64 {
	target := defaultSoftCap
	if target > lim.Max {
		target = lim.Max
	}
	return target
}
