//go:build !darwin && !ios && !android

package wsfs

// fileNames is only needed where the system watches files one by one.
type fileNames struct{}

func newFileNames() fileNames { return fileNames{} }

func (lw *leaseWatcher) noteNames(string)      {}
func (lw *leaseWatcher) noteName(string)       {}
func (lw *leaseWatcher) forgetNames([]string)  {}
func (lw *leaseWatcher) watchAgainSoon(string) {}
