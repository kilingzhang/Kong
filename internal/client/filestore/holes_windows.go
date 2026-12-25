package filestore

import (
	"os"

	"golang.org/x/sys/windows"
)

// allowHoles has the disk leave out what was never written. Without it, the
// end of a film that arrives first makes Windows write everything before it.
func allowHoles(f *os.File) {
	var n uint32
	_ = windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil)
}
