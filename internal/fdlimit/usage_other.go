//go:build !(darwin && !ios) && !linux

package fdlimit

// InUse returns 0, 0: Windows sets no limit that a process reaches, and a
// phone runs no server.
func InUse() (used, limit uint64) { return 0, 0 }
