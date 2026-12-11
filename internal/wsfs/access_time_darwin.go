//go:build darwin && !ios && !android

package wsfs

import (
	"io/fs"
	"syscall"
	"time"
)

// accessTimeUnixMs is when the file of info was last read, or 0 when the
// system did not report it.
func accessTimeUnixMs(info fs.FileInfo) int64 {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	return syscall.TimespecToNsec(st.Atimespec) / int64(time.Millisecond)
}
