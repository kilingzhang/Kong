//go:build !darwin && !ios && !android

package wsfs

import "github.com/fsnotify/fsnotify"

const (
	// maxWatchSubDirs bounds the folders watched for one lease. The system
	// keeps something for each.
	maxWatchSubDirs = 4096
	// openFilesGoUnreported tells that a file is only reported once the
	// program that writes to it closes it.
	openFilesGoUnreported = false
)

// projectTrees is only needed where one watch covers a whole tree.
type projectTrees struct{}

// treeMember is only needed where one watch covers a whole tree.
type treeMember struct{}

func (lw *leaseWatcher) joinTree() (folders map[string]struct{}) { return nil }
func (lw *leaseWatcher) treeIsRead()                             {}
func (lw *leaseWatcher) leaveTree()                              {}
func (lw *leaseWatcher) catchUp()                                {}
func (lw *leaseWatcher) concerns(fsnotify.Event) bool            { return true }
func (lw *leaseWatcher) watchFolder(dir string) error            { return lw.watcher.Add(dir) }
func (lw *leaseWatcher) unwatchFolder(dir string)                { _ = lw.watcher.Remove(dir) }

// watchedFilesOfProcess has no limit: a watch takes no file handle of its own
// here.
func watchedFilesOfProcess() int64 { return 0 }
