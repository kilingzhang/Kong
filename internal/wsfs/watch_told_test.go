//go:build !ios && !android

package wsfs

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"kong/internal/kongproto"
)

func writeAt(t *testing.T, root, rel, data string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func listed(t *testing.T, store *LeaseStore, auth kongproto.WSFSAuth, folder string) kongproto.WSFSReaddirPlusOutput {
	t.Helper()
	out, err := store.ReaddirPlus(kongproto.WSFSReaddirPlusInput{WSFSAuth: auth, Path: folder})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// nextWith returns the next event that names path as changed, or fails.
func nextWith(t *testing.T, ch <-chan kongproto.WSFSChangeEvent, path string) kongproto.WSFSChangeEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			if slices.Contains(ev.ChangedPaths, path) {
				return ev
			}
		case <-deadline:
			t.Fatalf("no report of %s", path)
		}
	}
}

func TestWSFSPromisesReportsOnlyForWatchedFolders(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeAt(t, root, "src/a.go", "a")
	writeAt(t, root, "node_modules/pkg/index.js", "x")
	store, _, auth, _ := newWatchedLease(t, root)
	for folder, want := range map[string]bool{".": true, "src": true, "node_modules": false, "node_modules/pkg": false} {
		if got := listed(t, store, auth, folder).Reported; got != want {
			t.Errorf("the listing of %s promises reports: %v, want %v", folder, got, want)
		}
	}
}

func TestWSFSReportsSayWhatIsThereNow(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeAt(t, root, "src/a.go", "a")
	_, _, _, ch := newWatchedLease(t, root)
	writeAt(t, root, "src/new.go", "four")
	stat := func(ev kongproto.WSFSChangeEvent, path string, folder bool) (kongproto.WSFSChangedStat, bool) {
		i := slices.IndexFunc(ev.Stats, func(s kongproto.WSFSChangedStat) bool { return s.Path == path && s.Folder == folder })
		if i < 0 {
			return kongproto.WSFSChangedStat{}, false
		}
		return ev.Stats[i], true
	}
	// The first report can come before the text is in the file.
	for {
		ev := nextWith(t, ch, "src/new.go")
		if _, ok := stat(ev, "src", true); !ok {
			t.Fatalf("the report does not say the new date of the folder: %+v", ev)
		}
		if st, ok := stat(ev, "src/new.go", false); ok && st.Stat != nil && st.Stat.Size == 4 {
			break
		}
	}
	if err := os.Remove(filepath.Join(root, "src", "new.go")); err != nil {
		t.Fatal(err)
	}
	for {
		if st, ok := stat(nextWith(t, ch, "src/new.go"), "src/new.go", false); ok && st.Stat == nil {
			return
		}
	}
}

func TestWSFSFindsChangesTheSystemDidNotReport(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeAt(t, root, "src/a.go", "a")
	store, lease, auth, ch := newWatchedLease(t, root)
	if !listed(t, store, auth, "src").Reported {
		t.Fatal("the folder is not watched")
	}
	// The system stops reporting on the folder without a word.
	dir := lease.watcher.folderOnDisk("src")
	lease.watcher.forgetNames([]string{dir})
	if err := lease.watcher.watcher.Remove(dir); err != nil {
		t.Fatal(err)
	}
	writeAt(t, root, "src/b.go", "b")
	lease.watcher.checkTold()
	nextWith(t, ch, "src/b.go")
	// The watch works again as well.
	writeAt(t, root, "src/c.go", "c")
	nextWith(t, ch, "src/c.go")
	lease.watcher.checkTold()
	if left := lease.watcher.differsIn("src"); len(left) != 0 {
		t.Errorf("after the reports %v still differ", left)
	}
}

func TestWSFSLostReportsResetTheRunnerAndPausePromises(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeAt(t, root, "src/a.go", "a")
	store, lease, auth, ch := newWatchedLease(t, root)
	for range maxLosses {
		if !listed(t, store, auth, "src").Reported {
			t.Fatal("the folder is not promised")
		}
		lease.watcher.reportsLost()
		for reset := false; !reset; {
			select {
			case ev := <-ch:
				reset = ev.Reset
			case <-time.After(5 * time.Second):
				t.Fatal("no reset after reports were lost")
			}
		}
	}
	if listed(t, store, auth, "src").Reported {
		t.Error("a system that keeps losing reports still promises them")
	}
}

// What the system sends is taken at once, however long handling it takes.
func TestWSFSQueueTakesReportsWithoutWaiting(t *testing.T) {
	t.Parallel()
	q := newEventQueue()
	for range maxQueuedEvents {
		q.add(fsnotify.Event{Name: "a", Op: fsnotify.Write})
	}
	if events, lost, troubled := q.take(); len(events) != maxQueuedEvents || lost || troubled {
		t.Errorf("%d events, lost %v, troubled %v", len(events), lost, troubled)
	}
	q.fail(os.ErrPermission)
	if _, lost, troubled := q.take(); lost || !troubled {
		t.Error("a watch that failed counts as lost reports")
	}
	q.fail(fsnotify.ErrEventOverflow)
	if _, lost, _ := q.take(); !lost {
		t.Error("an overflow does not count as lost reports")
	}
}

// A folder that was moved away and made again is another one. Files in it are
// reported whatever the names in the first one were.
func TestWSFSWatchesAFolderThatWasMovedAndMadeAgain(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for f := range 5 {
		writeAt(t, root, fmt.Sprintf("dist/f%d.js", f), "old")
	}
	store, _, auth, ch := newWatchedLease(t, root)
	listed(t, store, auth, "dist")
	if err := os.Rename(filepath.Join(root, "dist"), filepath.Join(root, "dist-old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	nextWith(t, ch, "dist")
	deadline := time.Now().Add(5 * time.Second)
	for !listed(t, store, auth, "dist").Reported {
		if time.Now().After(deadline) {
			t.Fatal("the new folder is not watched")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for f := range 5 {
		name := fmt.Sprintf("dist/f%d.js", f)
		writeAt(t, root, name, "new")
		nextWith(t, ch, name)
	}
}

// The runner's own change does not hide what another program does to the same
// path right after, even when that looks the same in the end.
func TestWSFSReportsAFolderMadeAgainAfterTheRunnersOwnChange(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store, _, auth, ch := newWatchedLease(t, root)
	if _, err := store.Mkdir(kongproto.WSFSMkdirInput{WSFSAuth: auth, Path: "out", Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	writeAt(t, root, "out/a.txt", "a")
	nextWith(t, ch, "out/a.txt")
	if err := os.RemoveAll(filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	for {
		if ev := nextWith(t, ch, "out"); ev.OriginAttachmentID == "" {
			return
		}
	}
}

func TestWSFSTreeHandsOverTheWatchedFolders(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for d := range 30 {
		for f := range 60 {
			writeAt(t, root, fmt.Sprintf("src/p%02d/f%02d.go", d, f), "x")
		}
	}
	writeAt(t, root, "node_modules/pkg/index.js", "x")
	store, _, auth, _ := newWatchedLease(t, root)
	var folders []string
	files, replies, after := 0, 0, ""
	for more := true; more; replies++ {
		out, err := store.Tree(kongproto.WSFSTreeInput{WSFSAuth: auth, After: after})
		if err != nil {
			t.Fatal(err)
		}
		in := 0
		for _, folder := range out.Folders {
			folders = append(folders, folder.Path)
			in += len(folder.Entries)
			after = folder.Path
			if (folder.Path == ".") != (folder.Self != nil) {
				t.Errorf("%s has a stat of its own: %v", folder.Path, folder.Self != nil)
			}
		}
		if in > treeReplyEntries {
			t.Errorf("a reply holds %d entries", in)
		}
		files += in
		more = out.HasMore
	}
	if len(folders) != 32 || folders[0] != "." || folders[1] != "src" || slices.Contains(folders, "node_modules") {
		t.Errorf("folders: %v", folders)
	}
	if want := 30*60 + 30 + 2; files != want || replies < 2 {
		t.Errorf("%d entries in %d replies, want %d in several", files, replies, want)
	}
}

func TestWSFSReadsSeveralSmallFilesAtOnce(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeAt(t, root, "a.go", "package a")
	writeAt(t, root, "b.go", "package b")
	writeAt(t, root, "big.bin", string(make([]byte, smallFileBytes+1)))
	store, _, auth, _ := newWatchedLease(t, root)
	out, err := store.ReadFiles(kongproto.WSFSReadFilesInput{WSFSAuth: auth, Paths: []string{"a.go", "missing.go", "big.bin", "../outside", "b.go"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Files) != 2 || out.Files[0].Path != "a.go" || string(out.Files[1].Data) != "package b" || out.Files[1].Stat.Size != 9 {
		t.Errorf("got %+v", out.Files)
	}
	if _, err := store.ReadFiles(kongproto.WSFSReadFilesInput{Paths: []string{"a.go"}}); err == nil {
		t.Error("a request without a lease was answered")
	}
}
