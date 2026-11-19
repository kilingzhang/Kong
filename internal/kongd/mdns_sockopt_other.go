//go:build !darwin && !linux && !freebsd && !netbsd && !openbsd && !ios && !android

package kongd

import "syscall"

func mdnsReuseControl(_, _ string, _ syscall.RawConn) error { return nil }
