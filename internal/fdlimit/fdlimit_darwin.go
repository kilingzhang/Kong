//go:build darwin

package fdlimit

import "syscall"

const darwinFallbackSoftCap uint64 = 65536

func targetSoftLimit(lim syscall.Rlimit) uint64 {
	target := darwinFallbackSoftCap
	if n, err := syscall.SysctlUint32("kern.maxfilesperproc"); err == nil && n > 0 {
		target = uint64(n)
	}
	if target > lim.Max {
		target = lim.Max
	}
	return target
}
