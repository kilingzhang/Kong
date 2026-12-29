//go:build darwin && !ios

package fdlimit

import (
	"os"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	procPIDListFDs = 1 // PROC_PIDLISTFDS in sys/proc_info.h
	procFDInfoSize = 8 // struct proc_fdinfo: the number and its kind
)

var procPIDInfo = sync.OnceValue(func() (info func(pid, flavor int32, arg uint64, buf unsafe.Pointer, size int32) int32) {
	sym, err := purego.Dlsym(purego.RTLD_DEFAULT, "proc_pidinfo")
	if err != nil {
		return nil
	}
	purego.RegisterFunc(&info, sym)
	return info
})

// openNow counts the files this process has open. It opens none itself.
func openNow() (uint64, bool) {
	info := procPIDInfo()
	if info == nil {
		return 0, false
	}
	pid := int32(os.Getpid())
	// Without a buffer it answers with the room its whole table needs.
	room := info(pid, procPIDListFDs, 0, nil, 0)
	if room <= 0 {
		return 0, false
	}
	buf := make([]byte, room)
	n := info(pid, procPIDListFDs, 0, unsafe.Pointer(&buf[0]), room)
	if n <= 0 {
		return 0, false
	}
	return uint64(n) / procFDInfoSize, true
}

// allowed is how many files the system lets a process with this limit open:
// macOS keeps to its own ceiling also when the limit is higher.
func allowed(lim syscall.Rlimit) uint64 {
	if n, err := syscall.SysctlUint32("kern.maxfilesperproc"); err == nil && n > 0 {
		return min(lim.Cur, uint64(n))
	}
	return lim.Cur
}
