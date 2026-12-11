//go:build windows

package wsfs

import (
	"io/fs"
	"syscall"
)

// accessTimeUnixMs is when the file of info was last read, or 0 when the
// system did not report it.
func accessTimeUnixMs(info fs.FileInfo) int64 {
	switch st := info.Sys().(type) {
	case *syscall.Win32FileAttributeData:
		return filetimeUnixMs(st.LastAccessTime)
	case *syscall.ByHandleFileInformation:
		return filetimeUnixMs(st.LastAccessTime)
	}
	return 0
}

// filetimeUnixMs converts a Windows file time, counted in units of 100 ns
// since the start of the year 1601, to Unix milliseconds.
func filetimeUnixMs(ft syscall.Filetime) int64 {
	const (
		ticksFrom1601To1970 = 116444736000000000
		ticksPerMillisecond = 10000
	)
	ticks := int64(ft.HighDateTime)<<32 | int64(ft.LowDateTime)
	return (ticks - ticksFrom1601To1970) / ticksPerMillisecond
}
