//go:build windows && (amd64 || arm64)

package wsfsmount_test

import (
	"errors"
	"os"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

// listWithPattern lists a directory the way FindFirstFile does, with the
// pattern of the search name left to Windows.
func listWithPattern(searchName string) ([]string, error) {
	name, err := windows.UTF16PtrFromString(searchName)
	if err != nil {
		return nil, err
	}
	data := &windows.Win32finddata{}
	handle, err := windows.FindFirstFile(name, data)
	if err != nil {
		return nil, err
	}
	defer windows.FindClose(handle)
	var out []string
	for {
		out = append(out, windows.UTF16ToString(data.FileName[:]))
		if err := windows.FindNextFile(handle, data); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return nil, err
		}
	}
	slices.Sort(out)
	return out, nil
}

// openForRemoval opens path for reading while sharing its deletion, the way
// Node, Rust and other programs that expect a removed file to stay usable
// open files. A handle that does not share deletion keeps Windows itself
// from removing the file, on a local disk as much as here.
func openForRemoval(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

// runRealMountPlatformCases covers what is particular to Windows: the file
// identity programs compare, the pattern of a directory listing, and the
// read-only attribute.
func runRealMountPlatformCases(t *testing.T, m realMount) {
	t.Helper()
	info := func(rel string) os.FileInfo {
		t.Helper()
		got, err := os.Stat(m.at(rel))
		if err != nil {
			m.fatal("stat %s through the mount: %v", rel, err)
		}
		return got
	}
	// Two different files are not the same file.
	if os.SameFile(info("hello.txt"), info("t.txt")) {
		m.fatal("hello.txt and t.txt report the same file identity")
	}
	// The same file reached under another case of its name is.
	if !os.SameFile(info("hello.txt"), info("HELLO.TXT")) {
		m.fatal("hello.txt and HELLO.TXT are the same file on the host and must report one identity")
	}

	// A listing with a pattern names only the files that match it.
	if err := os.Mkdir(m.at("pattern"), 0o755); err != nil {
		m.fatal("mkdir pattern: %v", err)
	}
	m.writeThrough(`pattern\a.txt`, []byte("a"))
	m.writeThrough(`pattern\b.txt`, []byte("b"))
	m.writeThrough(`pattern\c.md`, []byte("c"))
	for _, tc := range []struct {
		pattern string
		want    []string
	}{
		{`*.txt`, []string{"a.txt", "b.txt"}},
		{`b.*`, []string{"b.txt"}},
		{`?.txt`, []string{"a.txt", "b.txt"}},
		// A directory other than the root of the volume starts with its
		// own dot entry and its parent's.
		{`*`, []string{".", "..", "a.txt", "b.txt", "c.md"}},
	} {
		got, err := listWithPattern(m.at(`pattern\` + tc.pattern))
		if err != nil {
			m.fatal("list the directory with the pattern %s: %v", tc.pattern, err)
		}
		if !slices.Equal(got, tc.want) {
			m.fatal("the pattern %s lists %q, want %q", tc.pattern, got, tc.want)
		}
	}
	// The root of the volume has no dot entries.
	if got, err := listWithPattern(m.at(`*`)); err != nil || slices.Contains(got, ".") || slices.Contains(got, "..") {
		m.fatal("the root of the volume lists %q with dot entries (err=%v)", got, err)
	}

	// The read-only attribute set through the mount is kept by the host and
	// stops a write through the mount.
	m.writeThrough("ro.txt", []byte("keep"))
	if err := os.Chmod(m.at("ro.txt"), 0o444); err != nil {
		m.fatal("make ro.txt read-only through the mount: %v", err)
	}
	if hostInfo, err := os.Stat(m.host("ro.txt")); err != nil || hostInfo.Mode().Perm()&0o200 != 0 {
		m.fatal("host copy of ro.txt is still writable: mode=%v err=%v", hostInfo, err)
	}
	if err := os.WriteFile(m.at("ro.txt"), []byte("changed"), 0o644); err == nil {
		m.fatal("writing the read-only ro.txt through the mount must fail")
	}
	m.assertHost("ro.txt", []byte("keep"))
	if err := os.Chmod(m.at("ro.txt"), 0o644); err != nil {
		m.fatal("make ro.txt writable again through the mount: %v", err)
	}
	m.writeThrough("ro.txt", []byte("changed"))
}
