//go:build !ios && !android

package wsfs

import "sync/atomic"

// handleShare bounds the file handles that watching single files takes, over all
// leases of a store. macOS holds one open for each. Without a bound, enough
// sessions together would leave none to start a program or open a file with.
type handleShare struct {
	// limit is how many there may be at once. Zero is no limit.
	limit int64
	used  atomic.Int64
}

// take claims one handle and returns whether there was one left.
func (s *handleShare) take() bool {
	for {
		used := s.used.Load()
		if s.limit > 0 && used >= s.limit {
			return false
		}
		if s.used.CompareAndSwap(used, used+1) {
			return true
		}
	}
}

func (s *handleShare) give(n int) { s.used.Add(-int64(n)) }

// sharedWatches is what the leases of one store have in common.
type sharedWatches struct {
	files handleShare
	trees projectTrees
}

func newSharedWatches() *sharedWatches {
	return &sharedWatches{files: handleShare{limit: watchedFilesOfProcess()}}
}
