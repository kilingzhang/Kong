//go:build !ios && !android

package wsfs

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func newWatchedLease(t *testing.T, root string) (*LeaseStore, *Lease, kongproto.WSFSAuth, <-chan kongproto.WSFSChangeEvent) {
	t.Helper()
	return newWatchedLeaseWithin(t, root, newSharedWatches())
}

func newWatchedLeaseWithin(t *testing.T, root string, shared *sharedWatches) (*LeaseStore, *Lease, kongproto.WSFSAuth, <-chan kongproto.WSFSChangeEvent) {
	t.Helper()
	store := NewLeaseStore()
	store.watches = shared
	store.SetDisableSleepLock(true)
	t.Cleanup(store.CloseAll)
	lease, err := store.CreateLease(CreateLeaseOptions{
		HostDeviceKey: "host-a", SessionID: "sess-files", RepoName: "repo", RootPath: root,
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	auth := kongproto.WSFSAuth{AttachmentID: lease.Attachment.AttachmentID, CapabilityToken: lease.Attachment.CapabilityToken}
	ch, unsub, _, err := store.Subscribe(auth.AttachmentID, auth.CapabilityToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unsub)
	return store, lease, auth, ch
}

func waitReported(t *testing.T, ch <-chan kongproto.WSFSChangeEvent, path, what string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			if slices.Contains(ev.ChangedPaths, path) {
				return
			}
		case <-deadline:
			t.Fatalf("%s: no report of %s", what, path)
		}
	}
}

// Build output lies in a folder the host does not watch. A file the runner was
// told about must be reported all the same, also after it was replaced.
func TestWSFSReportsHandedFilesInFoldersThatAreNotWatched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("single files are not watched on Windows")
	}
	root := t.TempDir()
	out := filepath.Join(root, ".build", "out.txt")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(out, "one\n")
	store, _, auth, ch := newWatchedLease(t, root)

	asks := map[string]func() error{
		"stat": func() error {
			_, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, Path: ".build/out.txt"})
			return err
		},
		"read": func() error {
			_, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: ".build/out.txt"}, false)
			return err
		},
		"listing": func() error {
			_, err := store.ReaddirPlus(kongproto.WSFSReaddirPlusInput{WSFSAuth: auth, Path: ".build"})
			return err
		},
	}
	for name, ask := range asks {
		for _, change := range []struct {
			what string
			make func()
		}{
			{"rewritten", func() { write(out, name+" rewritten\n") }},
			{"rewritten again", func() { write(out, name+" rewritten again\n") }},
			{"replaced", func() {
				write(out+".tmp", name+" replaced\n")
				if err := os.Rename(out+".tmp", out); err != nil {
					t.Fatal(err)
				}
			}},
			{"rewritten after it was replaced", func() { write(out, name+" rewritten last\n") }},
		} {
			// Only the first change follows a request: the watch has to last
			// through the others by itself.
			if change.what == "rewritten" {
				if err := ask(); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
			change.make()
			waitReported(t, ch, ".build/out.txt", name+", "+change.what)
			// Let the rest of this change pass before the next one.
			time.Sleep(4 * watchBatchWindow)
		}
	}

	if err := asks["stat"](); err != nil {
		t.Fatal(err)
	}
	for len(ch) > 0 {
		<-ch
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	waitReported(t, ch, ".build/out.txt", "deleted")
}

func TestWSFSWatchesABoundedNumberOfSingleFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("single files are not watched on Windows")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "node_modules")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The files are older than the watch. A report that one was just made would
	// count as a use of it, and the oldest would not be the oldest any more.
	const extra = 10
	names := make([]string, maxWatchedFiles+extra)
	for i := range names {
		names[i] = fmt.Sprintf("node_modules/f%04d.js", i)
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(names[i])), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store, lease, auth, ch := newWatchedLease(t, root)
	for _, name := range names {
		if _, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, Path: name}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"main.go", "node_modules"} {
		if _, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, Path: path}); err != nil {
			t.Fatal(err)
		}
	}
	lw := lease.watcher
	lw.mu.Lock()
	count := lw.files.order.Len()
	_, oldest := lw.files.byPath[filepath.Join(lw.rootPath, "node_modules", "f0000.js")]
	_, whole := lw.files.byPath[filepath.Join(lw.rootPath, "main.go")]
	lw.mu.Unlock()
	if count != maxWatchedFiles || oldest || whole {
		t.Fatalf("%d files watched, the oldest still among them %v, one of a watched folder among them %v", count, oldest, whole)
	}
	last := names[len(names)-1]
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(last)), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitReported(t, ch, last, "the file used last")
}

// A change another program makes right after the runner's own is not an echo
// of it.
func TestWSFSReportsAForeignChangeRightAfterTheRunnersOwn(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	store, _, auth, ch := newWatchedLease(t, root)
	foreign := func(what string) {
		t.Helper()
		deadline := time.After(selfEchoWindow / 2)
		for {
			select {
			case ev := <-ch:
				if ev.OriginAttachmentID == "" && slices.Contains(ev.ChangedPaths, "src/a.txt") {
					return
				}
			case <-deadline:
				t.Fatalf("%s: not reported as a change of the host", what)
			}
		}
	}
	for name, change := range map[string]func(path string) error{
		"rewritten": func(path string) error { return os.WriteFile(path, []byte("by the host\n"), 0o644) },
		"deleted":   os.Remove,
	} {
		if _, err := store.Write(kongproto.WSFSWriteInput{WSFSAuth: auth, Path: "src/a.txt", Data: []byte("by the runner\n"), Create: true, Truncate: true}); err != nil {
			t.Fatal(err)
		}
		// The echo alone is the runner's.
		time.Sleep(6 * watchBatchWindow)
		for len(ch) > 0 {
			if ev := <-ch; ev.OriginAttachmentID == "" && slices.Contains(ev.ChangedPaths, "src/a.txt") {
				t.Fatalf("%s: the runner's own write was reported as a change of the host", name)
			}
		}
		if err := change(filepath.Join(root, "src", "a.txt")); err != nil {
			t.Fatal(err)
		}
		foreign(name)
	}
}
