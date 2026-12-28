//go:build !ios && !android

package wsfs

import (
	"sync"
	"sync/atomic"
)

// watchBudget bounds the file handles that watching takes, over all leases of
// this process. macOS holds one open for every file in a watched folder, and
// each session that shares a folder watches it by itself. Without a bound a few
// sessions in a large project took every handle Kong may have, and it could not
// start a program, open a file or accept a connection any more.
//
// Folders and single files have shares of their own, so that folders nobody
// asks about cannot keep the files a session uses from being watched.
type watchBudget struct {
	folders, files handleShare
}

// handleShare is a number of handles that may be held at once. A limit of zero
// is none.
type handleShare struct {
	limit int64
	used  atomic.Int64
}

// take claims n handles and returns whether there were that many left.
func (s *handleShare) take(n int) bool {
	for {
		used := s.used.Load()
		if n > 0 && s.limit > 0 && used+int64(n) > s.limit {
			return false
		}
		if s.used.CompareAndSwap(used, used+int64(n)) {
			return true
		}
	}
}

// add counts handles that are held already, whether they fit or not.
func (s *handleShare) add(n int) { s.used.Add(int64(n)) }

func (s *handleShare) give(n int) { s.used.Add(-int64(n)) }

// processWatchBudget is shared by every lease of this process. It is made on
// first use, when the process has raised its limit of open files.
var processWatchBudget = sync.OnceValue(newProcessWatchBudget)
