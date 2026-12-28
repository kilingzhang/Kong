//go:build !darwin && !ios && !android

package wsfs

// newProcessWatchBudget has no limit: a watch takes no file handle of its own
// here.
func newProcessWatchBudget() *watchBudget { return &watchBudget{} }
