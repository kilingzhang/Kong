//go:build linux && !android

package termsvc

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func openMaster() (*os.File, string, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", fmt.Errorf("pty: %w", err)
	}
	var unlock int32
	if err := ioctl(master, unix.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		_ = master.Close()
		return nil, "", fmt.Errorf("pty unlock: %w", err)
	}
	var ptn uint32
	if err := ioctl(master, unix.TIOCGPTN, unsafe.Pointer(&ptn)); err != nil {
		_ = master.Close()
		return nil, "", fmt.Errorf("pty ptsname: %w", err)
	}
	return master, fmt.Sprintf("/dev/pts/%d", ptn), nil
}
