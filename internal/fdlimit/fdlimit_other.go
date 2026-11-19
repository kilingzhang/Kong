//go:build !unix

package fdlimit

// MaxOpenFiles returns 0 on platforms without POSIX RLIMIT_NOFILE.
func MaxOpenFiles() uint64 {
	return 0
}
