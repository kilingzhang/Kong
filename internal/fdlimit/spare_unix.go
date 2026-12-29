//go:build unix

package fdlimit

import (
	"sync"
	"syscall"
)

// spareFiles is what starting a few programs at once takes: each one needs
// three pipes and /dev/null while it starts, and one more pipe to tell that it
// did.
const spareFiles = 32

// spare holds files open for no other reason than to have them to give up.
// The limit counts for the whole process, and so there is one of it.
var spare struct {
	mu      sync.Mutex
	held    []int
	lending int
}

// KeepSpare holds a few files back for WithSpare, and takes back those it
// could not get the last time.
func KeepSpare() {
	spare.mu.Lock()
	defer spare.mu.Unlock()
	if spare.lending == 0 {
		holdSpare()
	}
}

// WithSpare runs start with the files that were held back free to use, so it
// works in a process that has no other left. Those it does not need are held
// again afterwards.
func WithSpare(start func() error) error {
	spare.mu.Lock()
	kept := len(spare.held) > 0 || spare.lending > 0
	if !kept {
		spare.mu.Unlock()
		return start()
	}
	spare.lending++
	for _, fd := range spare.held {
		_ = syscall.Close(fd)
	}
	spare.held = spare.held[:0]
	spare.mu.Unlock()
	defer func() {
		spare.mu.Lock()
		defer spare.mu.Unlock()
		if spare.lending--; spare.lending == 0 {
			holdSpare()
		}
	}()
	return start()
}

func holdSpare() {
	for len(spare.held) < spareFiles {
		fd, err := syscall.Open("/dev/null", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != nil {
			return
		}
		spare.held = append(spare.held, fd)
	}
}
