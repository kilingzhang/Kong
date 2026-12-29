//go:build !ios && !android

package kongd

import (
	"sync/atomic"

	"kong/internal/fdlimit"
)

// A process that may open no more files can start no program, list no folder
// and write no new file, and says so nowhere the user looks
// (docs/incidents/2026-12-28-shared-folders-used-every-file-handle.md). The
// server therefore says that it is getting close while everything still works.
const (
	openFilesLowPercent = 80 // from here on its files count as nearly used up
	openFilesOKPercent  = 70 // and below this no longer
)

// openFilesState is whether the server has nearly used up the files it may
// have open. The node card tells the other computers.
type openFilesState struct {
	low atomic.Bool
	// inUse counts in a test; nil asks the system.
	inUse func() (used, limit uint64)
}

// checkOpenFiles counts the server's open files, and tells everyone when they
// begin to run out or no longer do. It also holds back again what running a
// command for another device took (fdlimit.WithSpare). Only one check runs at
// a time, and the caller must not hold the server's mutex.
func (s *Server) checkOpenFiles() {
	fdlimit.KeepSpare()
	count := s.meshSync.openFiles.inUse
	if count == nil {
		count = fdlimit.InUse
	}
	used, limit := count()
	if limit == 0 {
		return
	}
	was := s.meshSync.openFiles.low.Load()
	from := uint64(openFilesLowPercent)
	if was {
		from = openFilesOKPercent
	}
	low := used*100 >= limit*from
	if low == was {
		return
	}
	s.meshSync.openFiles.low.Store(low)
	if s.logger != nil {
		s.logger.Printf("open files: %d of %d, low=%v", used, limit, low)
	}
	s.mu.Lock()
	s.broadcastNodeCardIfChangedLocked()
	s.mu.Unlock()
}
