//go:build darwin && !ios

package wsfs

import "syscall"

// newProcessWatchBudget leaves at least a quarter of the handles to everything
// else Kong does.
func newProcessWatchBudget() *watchBudget {
	most := int64(openFileLimit())
	b := &watchBudget{}
	b.folders.limit = most / 2
	b.files.limit = most / 4
	return b
}

// openFileLimit is how many handles this process may hold. The system enforces
// the lower of the two numbers.
func openFileLimit() uint64 {
	limit := uint64(10240)
	if n, err := syscall.SysctlUint32("kern.maxfilesperproc"); err == nil && n > 0 {
		limit = uint64(n)
	}
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err == nil && lim.Cur > 0 {
		limit = min(limit, lim.Cur)
	}
	return limit
}
