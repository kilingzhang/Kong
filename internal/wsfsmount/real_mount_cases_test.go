//go:build !ios && !android

package wsfsmount_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// realMount is one workspace as the host has it and as the mount shows it.
type realMount struct {
	t     *testing.T
	mount string
	root  string
}

func (m realMount) fatal(format string, args ...any) {
	m.t.Helper()
	m.t.Fatalf(format, args...)
}

// at is rel as a path through the mount.
func (m realMount) at(rel string) string {
	return filepath.Join(m.mount, filepath.FromSlash(rel))
}

// host is rel as a path on the workspace host.
func (m realMount) host(rel string) string {
	return filepath.Join(m.root, filepath.FromSlash(rel))
}

// writeThrough writes data through the mount and checks what the host kept.
func (m realMount) writeThrough(rel string, data []byte) {
	m.t.Helper()
	if err := os.WriteFile(m.at(rel), data, 0o644); err != nil {
		m.fatal("write %s through the mount: %v", rel, err)
	}
	m.assertHost(rel, data)
}

func (m realMount) assertHost(rel string, want []byte) {
	m.t.Helper()
	got, err := os.ReadFile(m.host(rel))
	if err != nil {
		m.fatal("host copy of %s: %v", rel, err)
	}
	if !bytes.Equal(got, want) {
		m.fatal("host copy of %s is %q (%d bytes), want %q (%d bytes)", rel, got, len(got), want, len(want))
	}
}

func (m realMount) assertMount(rel string, want []byte) {
	m.t.Helper()
	got, err := os.ReadFile(m.at(rel))
	if err != nil {
		m.fatal("read %s through the mount: %v", rel, err)
	}
	if !bytes.Equal(got, want) {
		m.fatal("%s reads as %q (%d bytes) through the mount, want %q (%d bytes)", rel, got, len(got), want, len(want))
	}
}

func (m realMount) assertHostMissing(rel string) {
	m.t.Helper()
	if _, err := os.Stat(m.host(rel)); !os.IsNotExist(err) {
		m.fatal("host still has %s: %v", rel, err)
	}
}

func (m realMount) assertMountMissing(rel string) {
	m.t.Helper()
	if _, err := os.Stat(m.at(rel)); !os.IsNotExist(err) {
		m.fatal("the mount still has %s: %v", rel, err)
	}
}

// runRealMountCases covers what a program does to files beyond writing them
// from start to end.
func runRealMountCases(t *testing.T, m realMount) {
	t.Helper()
	openMount := func(rel string, flag int) *os.File {
		t.Helper()
		f, err := os.OpenFile(m.at(rel), flag, 0o644)
		if err != nil {
			m.fatal("open %s with flag 0x%x through the mount: %v", rel, flag, err)
		}
		return f
	}

	// A write at an offset leaves the rest of the file as it was.
	m.writeThrough("rw.txt", []byte("AAAA"))
	f := openMount("rw.txt", os.O_RDWR)
	if n, err := f.WriteAt([]byte("bb"), 1); err != nil || n != 2 {
		m.fatal("write at offset 1 of rw.txt: n=%d err=%v", n, err)
	}
	f.Close()
	m.assertHost("rw.txt", []byte("AbbA"))
	m.assertMount("rw.txt", []byte("AbbA"))

	// Creating a file that exists replaces its content. The second content
	// is shorter, so a leftover of the first would show.
	m.writeThrough("replace.txt", []byte("first-and-longer"))
	m.writeThrough("replace.txt", []byte("x"))
	m.assertMount("replace.txt", []byte("x"))

	// Exclusive creation gets a new name and refuses one that exists.
	f = openMount("exclusive.txt", os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if _, err := f.Write([]byte("ex")); err != nil {
		m.fatal("write the exclusively created file: %v", err)
	}
	f.Close()
	if f, err := os.OpenFile(m.at("exclusive.txt"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644); !errors.Is(err, os.ErrExist) {
		if f != nil {
			f.Close()
		}
		m.fatal("exclusive creation of an existing name: err=%v, want a file-exists error", err)
	}
	m.assertHost("exclusive.txt", []byte("ex"))

	// What one handle wrote is read back through the same handle.
	f = openMount("readback.txt", os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	if _, err := f.Write([]byte("12345")); err != nil {
		m.fatal("write readback.txt: %v", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		m.fatal("seek readback.txt: %v", err)
	}
	got, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(got) != "12345" {
		m.fatal("read back through the same handle: %q err=%v", got, err)
	}

	// A write past the end of a file fills the gap with zeros.
	f = openMount("sparse.bin", os.O_RDWR|os.O_CREATE)
	if n, err := f.WriteAt([]byte("X"), 100); err != nil || n != 1 {
		m.fatal("write at offset 100 of a new file: n=%d err=%v", n, err)
	}
	f.Close()
	sparse := make([]byte, 101)
	sparse[100] = 'X'
	m.assertHost("sparse.bin", sparse)
	m.assertMount("sparse.bin", sparse)

	// Truncating makes a file longer with zeros and shorter by cutting.
	m.writeThrough("t.txt", []byte("abc"))
	if err := os.Truncate(m.at("t.txt"), 10); err != nil {
		m.fatal("truncate t.txt to 10: %v", err)
	}
	m.assertHost("t.txt", append([]byte("abc"), make([]byte, 7)...))
	if err := os.Truncate(m.at("t.txt"), 2); err != nil {
		m.fatal("truncate t.txt to 2: %v", err)
	}
	m.assertHost("t.txt", []byte("ab"))
	f = openMount("t.txt", os.O_WRONLY)
	if err := f.Truncate(1); err != nil {
		m.fatal("truncate t.txt through its handle: %v", err)
	}
	f.Close()
	m.assertHost("t.txt", []byte("a"))

	// An appending write lands at the end.
	f = openMount("t.txt", os.O_APPEND|os.O_WRONLY)
	if n, err := f.Write([]byte("Z")); err != nil || n != 1 {
		m.fatal("append to t.txt: n=%d err=%v", n, err)
	}
	f.Close()
	m.assertHost("t.txt", []byte("aZ"))

	// Renaming onto an existing name replaces it, also across directories.
	m.writeThrough("over-a.txt", []byte("AAA"))
	m.writeThrough("over-b.txt", []byte("BB"))
	if err := os.Rename(m.at("over-a.txt"), m.at("over-b.txt")); err != nil {
		m.fatal("rename over an existing file: %v", err)
	}
	m.assertHostMissing("over-a.txt")
	m.assertMount("over-b.txt", []byte("AAA"))
	if err := os.Mkdir(m.at("d1"), 0o755); err != nil {
		m.fatal("mkdir d1: %v", err)
	}
	if err := os.Rename(m.at("newdir/child.txt"), m.at("d1/moved.txt")); err != nil {
		m.fatal("move a file into another directory: %v", err)
	}
	m.assertHostMissing("newdir/child.txt")
	m.assertHost("d1/moved.txt", []byte("child\n"))

	// A file removed while another handle is open stays removed. The other
	// handle is opened the way programs that rely on this share deletion.
	// What it reads then differs by system; the name must not come back
	// when that handle closes.
	m.writeThrough("open-remove.txt", []byte("keep"))
	f, err = openForRemoval(m.at("open-remove.txt"))
	if err != nil {
		m.fatal("open open-remove.txt sharing deletion: %v", err)
	}
	if err := os.Remove(m.at("open-remove.txt")); err != nil {
		m.fatal("remove a file that is open: %v", err)
	}
	m.assertHostMissing("open-remove.txt")
	buf := make([]byte, 8)
	n, readErr := f.Read(buf)
	f.Close()
	t.Logf("reading an open handle after its file was removed: n=%d err=%v", n, readErr)
	if runtime.GOOS == "windows" && readErr == nil {
		m.fatal("Windows reports a removed file as still pending delete, so the read must fail")
	}
	time.Sleep(200 * time.Millisecond)
	m.assertHostMissing("open-remove.txt")
	m.assertMountMissing("open-remove.txt")

	// A directory with more entries than one listing page has them all.
	if err := os.MkdirAll(m.host("many"), 0o755); err != nil {
		m.fatal("create the directory many on the host: %v", err)
	}
	for i := 0; i < 600; i++ {
		if err := os.WriteFile(m.host(filepath.Join("many", nameOf(i))), []byte("m"), 0o644); err != nil {
			m.fatal("create %s on the host: %v", nameOf(i), err)
		}
	}
	entries, err := os.ReadDir(m.at("many"))
	if err != nil {
		m.fatal("list a directory of 600 files: %v", err)
	}
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		seen[entry.Name()] = true
	}
	if len(entries) != 600 || len(seen) != 600 {
		m.fatal("directory of 600 files lists %d entries (%d names)", len(entries), len(seen))
	}
	for i := 0; i < 600; i++ {
		if !seen[nameOf(i)] {
			m.fatal("directory listing lacks %s", nameOf(i))
		}
	}
	if info, err := os.Stat(m.at("many/" + nameOf(599))); err != nil || info.Size() != 1 {
		m.fatal("stat the last of 600 files: info=%v err=%v", info, err)
	}

	// A file past the size where reads skip the page cache stays whole in
	// both directions.
	big := make([]byte, 5<<20)
	for i := range big {
		big[i] = byte(i*7 + i>>8)
	}
	m.writeThrough("big.bin", big)
	m.assertMount("big.bin", big)
	f = openMount("big-copy.bin", os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	for off := int64(1 << 20); off < int64(len(big)); off += 128 << 10 {
		if _, err := f.WriteAt(big[off:off+(128<<10)], off); err != nil {
			m.fatal("write big-copy.bin at %d: %v", off, err)
		}
	}
	f.Close()
	wantCopy := make([]byte, len(big))
	copy(wantCopy[1<<20:], big[1<<20:])
	m.assertHost("big-copy.bin", wantCopy)

	runRealMountPlatformCases(t, m)
	runRealMountHostChanges(t, m)
}

// nameOf is the name of the i-th file of the directory with many entries.
func nameOf(i int) string {
	return "f" + string(rune('0'+i/100)) + string(rune('0'+i/10%10)) + string(rune('0'+i%10)) + ".txt"
}

// runRealMountHostChanges checks that a change made on the host, which this
// test's transport does not report, still reaches the mount.
func runRealMountHostChanges(t *testing.T, m realMount) {
	t.Helper()
	if err := os.WriteFile(m.host("late.txt"), []byte("late"), 0o644); err != nil {
		m.fatal("create late.txt on the host: %v", err)
	}
	waitFor(t, 15*time.Second, func() error {
		_, err := os.Stat(m.at("late.txt"))
		return err
	})
	m.assertMount("late.txt", []byte("late"))

	// hello.txt was read through the mount before, so its old size is
	// cached on this side.
	grown := []byte("grown on the host, longer than before")
	if err := os.WriteFile(m.host("hello.txt"), grown, 0o644); err != nil {
		m.fatal("replace hello.txt on the host: %v", err)
	}
	waitFor(t, 15*time.Second, func() error {
		got, err := os.ReadFile(m.at("hello.txt"))
		if err != nil {
			return err
		}
		if !bytes.Equal(got, grown) {
			return errors.New("the mount still serves the previous content of hello.txt")
		}
		return nil
	})

	if err := os.Remove(m.host("large.bin")); err != nil {
		m.fatal("remove large.bin on the host: %v", err)
	}
	waitFor(t, 15*time.Second, func() error {
		_, err := os.Stat(m.at("large.bin"))
		if err == nil {
			return errors.New("the mount still lists large.bin")
		}
		return nil
	})
}
