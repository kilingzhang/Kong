//go:build !ios && !android

package wsfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func askMissing(t *testing.T, store *LeaseStore, auth kongproto.WSFSAuth, path string) {
	t.Helper()
	if _, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, Path: path}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat %s: error %v, want that it does not exist", path, err)
	}
}

func rememberedMissing(lease *Lease) (folders, names int) {
	lw := lease.watcher
	lw.mu.Lock()
	defer lw.mu.Unlock()
	return len(lw.missing.byFolder), lw.missing.count
}

// A system keeps that a file is missing, so the runner has to hear of one that
// appears, also in a folder the host does not watch.
func TestWSFSReportsNamesThatWereMissing(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{".build", "src"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	store, lease, auth, ch := newWatchedLease(t, root)
	for _, path := range []string{".build/done.txt", ".build/never.txt", ".build/out", "src/new.txt"} {
		askMissing(t, store, auth, path)
	}
	if folders, names := rememberedMissing(lease); folders != 1 || names != 3 {
		t.Fatalf("remembered %d names in %d folders, want the 3 in the folder that is not watched", names, folders)
	}

	if err := os.WriteFile(filepath.Join(root, ".build", "done.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitReported(t, ch, ".build/done.txt", "a file that was missing")
	if err := os.Mkdir(filepath.Join(root, ".build", "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	waitReported(t, ch, ".build/out", "a folder that was missing")
	if err := os.WriteFile(filepath.Join(root, "src", "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitReported(t, ch, "src/new.txt", "a file in a watched folder")
	if _, names := rememberedMissing(lease); names != 1 {
		t.Fatalf("%d names are still remembered, want only the one that never appeared", names)
	}
}

// What the runner creates itself is no news to it.
func TestWSFSForgetsMissingNamesTheRunnerCreated(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".build"), 0o755); err != nil {
		t.Fatal(err)
	}
	store, lease, auth, ch := newWatchedLease(t, root)
	askMissing(t, store, auth, ".build/own.txt")
	if _, err := store.Write(kongproto.WSFSWriteInput{WSFSAuth: auth, Path: ".build/own.txt", Data: []byte("own\n"), Create: true}); err != nil {
		t.Fatal(err)
	}
	if _, names := rememberedMissing(lease); names != 0 {
		t.Fatalf("%d names are still remembered", names)
	}
	deadline := time.After(missingCheckInterval + 500*time.Millisecond)
	for {
		select {
		case ev := <-ch:
			if ev.OriginAttachmentID == "" && slices.Contains(ev.ChangedPaths, ".build/own.txt") {
				t.Fatal("the runner's own file was reported as a change of the host")
			}
		case <-deadline:
			return
		}
	}
}

func TestWSFSRemembersABoundedNumberOfMissingNames(t *testing.T) {
	root := t.TempDir()
	modules := filepath.Join(root, "node_modules")
	if err := os.Mkdir(modules, 0o755); err != nil {
		t.Fatal(err)
	}
	store, lease, auth, _ := newWatchedLease(t, root)
	lw := lease.watcher
	for i := range maxMissingFolders + 5 {
		lw.rememberMissing(lease.workspaceRoot, fmt.Sprintf("node_modules/p%d", i), "index.js", time.Now())
	}
	if folders, names := rememberedMissing(lease); folders > maxMissingFolders || names != folders {
		t.Fatalf("remembered %d names in %d folders, want at most %d folders", names, folders, maxMissingFolders)
	}
	askMissing(t, store, auth, "node_modules/last.js")
	lw.mu.Lock()
	_, kept := lw.missing.byFolder["node_modules"]
	lw.mu.Unlock()
	if !kept {
		t.Fatal("the folder asked for last was forgotten")
	}
}

// Git creates an object read-only and writes to it until it closes it.
func TestWSFSWritesToAFileTheRunnerCreatedReadOnly(t *testing.T) {
	root := t.TempDir()
	foreign := filepath.Join(root, "foreign.txt")
	if err := os.WriteFile(foreign, []byte("keep\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if f, err := os.OpenFile(foreign, os.O_RDWR, 0); err == nil {
		_ = f.Close()
		t.Skip("this user may write to read-only files")
	}
	store, _, auth, _ := newWatchedLease(t, root)
	readOnly := uint32(0o444)
	write := func(path, data string, create bool) error {
		in := kongproto.WSFSWriteInput{WSFSAuth: auth, Path: path, Data: []byte(data), Create: create}
		if create {
			in.Mode = &readOnly
		}
		_, err := store.Write(in)
		return err
	}
	if err := write("object", "", true); err != nil {
		t.Fatal(err)
	}
	if err := write("object", "first", false); err != nil {
		t.Fatalf("write to a file the runner created read-only: %v", err)
	}
	if _, err := store.Rename(kongproto.WSFSRenameInput{WSFSAuth: auth, OldPath: "object", NewPath: "moved"}); err != nil {
		t.Fatal(err)
	}
	if err := write("moved", "second", false); err != nil {
		t.Fatalf("write to it under its new name: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, "moved"))
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "moved")); string(data) != "second" {
		t.Fatalf("the file holds %q", data)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o444 {
		t.Fatalf("the file is left with mode %v, want it read-only", info.Mode().Perm())
	}

	if err := write("foreign.txt", "lost", false); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("write to a read-only file of the host: error %v, want it refused", err)
	}
	if _, err := store.SetAttr(kongproto.WSFSSetAttrInput{WSFSAuth: auth, Path: "moved", Mode: &readOnly}); err != nil {
		t.Fatal(err)
	}
	if err := write("moved", "third", false); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("write after the permissions were set: error %v, want it refused", err)
	}
}
