//go:build darwin || linux

package wsfsmount_test

import (
	"io"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"
)

// runRealMountPlatformCases covers what a POSIX program does and Windows
// has no call for, and what it does to a file it keeps open: symbolic
// links, permission bits and times, and writes around truncation, rename
// and removal.
func runRealMountPlatformCases(t *testing.T, m realMount) {
	t.Helper()
	openMount := func(rel string, flag int) *os.File {
		t.Helper()
		f, err := os.OpenFile(m.at(rel), flag, 0o644)
		if err != nil {
			m.fatal("open %s with flag 0x%x through the mount: %v", rel, flag, err)
		}
		return f
	}
	writeAll := func(f *os.File, rel, data string) {
		t.Helper()
		if n, err := f.Write([]byte(data)); err != nil || n != len(data) {
			m.fatal("write %s through its handle: n=%d err=%v", rel, n, err)
		}
	}

	// What was written is cut by a truncation through the same handle,
	// and closing the handle afterwards does not bring it back.
	m.writeThrough("cut.txt", []byte("first-content"))
	f := openMount("cut.txt", os.O_RDWR)
	writeAll(f, "cut.txt", "written-then-cut")
	if err := f.Truncate(3); err != nil {
		m.fatal("truncate cut.txt through its handle: %v", err)
	}
	f.Close()
	m.assertHost("cut.txt", []byte("wri"))
	m.assertMount("cut.txt", []byte("wri"))

	// Another handle of the same file reads what this one wrote before
	// either is closed, and reports the length.
	f = openMount("shared.txt", os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	writeAll(f, "shared.txt", "through-another-handle")
	other := openMount("shared.txt", os.O_RDONLY)
	sharedInfo, statErr := other.Stat()
	if statErr != nil || sharedInfo.Size() != int64(len("through-another-handle")) {
		m.fatal("size of shared.txt through its other handle: size=%v err=%v", sharedInfo, statErr)
	}
	got, err := io.ReadAll(other)
	other.Close()
	f.Close()
	if err != nil || string(got) != "through-another-handle" {
		m.fatal("shared.txt through its other handle: %q err=%v", got, err)
	}

	// A file renamed while open takes its handle along: what is written
	// after the move is in the moved file, and the old name stays gone.
	m.writeThrough("move-open.txt", []byte("before-the-move"))
	f = openMount("move-open.txt", os.O_RDWR|os.O_APPEND)
	if err := os.Rename(m.at("move-open.txt"), m.at("d1/moved-open.txt")); err != nil {
		m.fatal("rename a file that is open: %v", err)
	}
	writeAll(f, "d1/moved-open.txt", "|after-the-move")
	f.Close()
	m.assertHost("d1/moved-open.txt", []byte("before-the-move|after-the-move"))
	m.assertHostMissing("move-open.txt")

	// A file removed while open stays removed when more is written to it.
	m.writeThrough("gone-open.txt", []byte("first"))
	f = openMount("gone-open.txt", os.O_WRONLY|os.O_APPEND)
	if err := os.Remove(m.at("gone-open.txt")); err != nil {
		m.fatal("remove a file that is open for writing: %v", err)
	}
	_, _ = f.Write([]byte("dropped"))
	f.Close()
	time.Sleep(200 * time.Millisecond)
	m.assertHostMissing("gone-open.txt")

	// Another file renamed onto one that is open: the new file keeps its
	// content and the handle of the old one does not change it.
	m.writeThrough("over-new.txt", []byte("new-content"))
	f = openMount("over-old.txt", os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	writeAll(f, "over-old.txt", "old-content")
	if err := os.Rename(m.at("over-new.txt"), m.at("over-old.txt")); err != nil {
		m.fatal("rename over a file that is open: %v", err)
	}
	_, _ = f.Write([]byte("|late"))
	f.Close()
	m.assertHost("over-old.txt", []byte("new-content"))

	// A symbolic link keeps its text and is followed when read.
	if err := os.Symlink("hello.txt", m.at("link.txt")); err != nil {
		m.fatal("create a symbolic link through the mount: %v", err)
	}
	if target, err := os.Readlink(m.at("link.txt")); err != nil || target != "hello.txt" {
		m.fatal("read link.txt through the mount: target=%q err=%v", target, err)
	}
	if target, err := os.Readlink(m.host("link.txt")); err != nil || target != "hello.txt" {
		m.fatal("read link.txt on the host: target=%q err=%v", target, err)
	}
	want, err := os.ReadFile(m.host("hello.txt"))
	if err != nil {
		m.fatal("read hello.txt on the host: %v", err)
	}
	m.assertMount("link.txt", want)
	m.assertMountMissing("link-to-nowhere")
	if err := os.Symlink("nowhere.txt", m.at("dangling.txt")); err != nil {
		m.fatal("create a link to a missing file: %v", err)
	}
	m.assertMountMissing("dangling.txt")

	// Permission bits and times set through the mount reach the host.
	if err := os.Chmod(m.at("t.txt"), 0o600); err != nil {
		m.fatal("chmod t.txt through the mount: %v", err)
	}
	info, err := os.Stat(m.host("t.txt"))
	if err != nil || info.Mode().Perm() != 0o600 {
		m.fatal("host mode of t.txt: mode=%v err=%v, want -rw-------", info, err)
	}
	future := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(m.at("t.txt"), future, future); err != nil {
		m.fatal("set the times of t.txt through the mount: %v", err)
	}
	info, err = os.Stat(m.host("t.txt"))
	if err != nil {
		m.fatal("stat t.txt on the host: %v", err)
	}
	if delta := info.ModTime().Sub(future); delta > 2*time.Second || delta < -2*time.Second {
		m.fatal("host modification time of t.txt is %s from the requested one", delta)
	}

	// A program that reads a directory in small pieces, as find and ls do
	// when their buffer is small, gets the dot entries too. The smallest
	// buffer holds one entry with the longest name here and no more; a
	// system call is refused a buffer that cannot hold a whole entry.
	for _, size := range []int{40, 64, 4096} {
		if got := readRawDirents(t, m.at("d1"), size); !slices.Equal(got, []string{".", "..", "moved-open.txt", "moved.txt"}) {
			m.fatal("raw directory read of d1 with a %d-byte buffer: %q", size, got)
		}
		if got := readRawDirents(t, m.at("many"), size); len(got) != 602 || got[0] != "." || got[1] != ".." {
			m.fatal("raw directory read of many with a %d-byte buffer: %d entries %q", size, len(got), got[:min(len(got), 4)])
		}
	}
}

// readRawDirents lists a directory with buffer-sized pieces of the system
// call, so that every entry the file system returns is seen, the dot
// entries included.
func readRawDirents(t *testing.T, dir string, bufSize int) []string {
	t.Helper()
	f, err := os.Open(dir)
	if err != nil {
		t.Fatalf("open %s: %v", dir, err)
	}
	defer f.Close()
	var names []string
	seen := make(map[string]bool)
	buf := make([]byte, bufSize)
	for {
		n, err := syscall.ReadDirent(int(f.Fd()), buf)
		if err != nil {
			t.Fatalf("read the directory %s: %v", dir, err)
		}
		if n == 0 {
			break
		}
		for _, name := range rawDirentNames(buf[:n]) {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}
