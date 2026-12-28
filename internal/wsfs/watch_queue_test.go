//go:build !ios && !android

package wsfs

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// On Windows the thread that watches a new folder is the one that sends the
// reports. Reports nobody took during the first walk stopped it for good, and
// the chat that asked for the folder waited until its request ran out.
func TestLeaseIsReadyWhileFilesChange(t *testing.T) {
	root := t.TempDir()
	busy := filepath.Join(root, "a-busy")
	for i := range 400 {
		if err := os.MkdirAll(filepath.Join(root, fmt.Sprintf("folder-%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(busy, 0o755); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var writers sync.WaitGroup
	for w := range 4 {
		writers.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
					file := filepath.Join(busy, fmt.Sprintf("%d-%d.tmp", w, i%50))
					_ = os.WriteFile(file, []byte("x"), 0o644)
					_ = os.Remove(file)
				}
			}
		})
	}
	t.Cleanup(writers.Wait)
	t.Cleanup(sync.OnceFunc(func() { close(stop) }))

	ready := make(chan *leaseWatcher, 1)
	go func() {
		lw, err := newLeaseWatcher("att-busy", root, newSharedWatches())
		if err != nil {
			t.Error(err)
		}
		ready <- lw
	}()
	select {
	case lw := <-ready:
		if lw != nil {
			lw.close(false)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the folder was not ready after 15 s while files in it changed")
	}
}

// A command can end at the moment its folder is taken back.
func TestAQueueThatEndedTakesNoMoreReports(t *testing.T) {
	t.Parallel()
	q := newEventQueue()
	q.end()
	q.add(fsnotify.Event{Name: "a", Op: fsnotify.Write})
	q.mark()
	if _, open := <-q.ready; open {
		t.Error("the queue does not say that it ended")
	}
}
