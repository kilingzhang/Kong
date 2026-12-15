//go:build darwin && !ios

package wsfsmount_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/wsfs"
	"kong/internal/wsfsclient"
	"kong/internal/wsfsmount"
)

const (
	// slowLinkDelay is what one request costs between two computers that
	// reach each other through a relay.
	slowLinkDelay = 80 * time.Millisecond
	// hostChangeLimit is how long a change on the host may stay hidden: the
	// host's check for missing names, and a few requests.
	hostChangeLimit = 4 * time.Second
)

// changedFolders are one folder the host watches and one it does not.
var changedFolders = []string{"src", ".build"}

// slowTransport makes every request take as long as on a slow link. Faults in
// what macOS keeps about a file hardly show on a fast one.
type slowTransport struct {
	liveLeaseTransport
}

func (s *slowTransport) Call(ctx context.Context, method string, in, out any) error {
	time.Sleep(slowLinkDelay / 2)
	defer time.Sleep(slowLinkDelay / 2)
	return s.liveLeaseTransport.Call(ctx, method, in, out)
}

func realFSKitMounter(t *testing.T) wsfsmount.Mounter {
	t.Helper()
	if os.Getenv("KONG_REAL_FSKIT_MOUNT") != "1" {
		t.Skip("set KONG_REAL_FSKIT_MOUNT=1 on a Mac with KongFSKitExtension enabled")
	}
	mounter := wsfsmount.NewMounter(t.TempDir())
	requireRealMounter(t, mounter, "FSKit")
	return mounter
}

func mountRealWorkspaceSlowly(t *testing.T) realMount {
	t.Helper()
	_, m := mountRealWorkspaceThrough(t, realFSKitMounter(t), func(store *wsfs.LeaseStore) wsfsclient.Transport {
		return &slowTransport{liveLeaseTransport{leaseTransport{store: store}}}
	})
	for _, dir := range changedFolders {
		must(t, os.MkdirAll(m.host(dir), 0o755))
	}
	return m
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestRealFSKitSingleRead changes a file on the host and reads it once. A
// program opens a file once and works with what it gets, so a second read that
// is right does not help it.
func TestRealFSKitSingleRead(t *testing.T) {
	m := mountRealWorkspaceSlowly(t)
	body := func(version string, size int) string { return strings.Repeat(version, size) }
	readOnly := func(hostPath, body string) error {
		if err := os.WriteFile(hostPath+".new", []byte(body), 0o444); err != nil {
			return err
		}
		return os.Rename(hostPath+".new", hostPath)
	}
	changes := []struct {
		name     string
		from, to string
		save     func(hostPath, body string) error
	}{
		{"grown", body("a", 20_000), body("b", 90_000), writeHostFile},
		{"cut short", body("a", 200_000), body("b", 70_000), writeHostFile},
		{"a small one cut short", body("a", 5_000), body("b", 900), writeHostFile},
		{"emptied", body("a", 5_000), "", writeHostFile},
		{"same length", body("a", 70_000), body("b", 70_000), writeHostFile},
		{"replaced", body("a", 70_000), body("b", 30_000), replaceHostFile},
		{"replaced, read-only", body("a", 70_000), body("b", 30_000), readOnly},
	}
	for _, dir := range changedFolders {
		for _, idle := range []time.Duration{300 * time.Millisecond, cachedCopyLifetime + time.Second} {
			for i, change := range changes {
				name := fmt.Sprintf("%s/single-%d-%d.txt", dir, i, idle.Milliseconds())
				what := fmt.Sprintf("%s, read %s after it was %s", name, idle, change.name)
				must(t, change.save(m.host(name), change.from))
				m.assertMount(name, []byte(change.from))
				must(t, change.save(m.host(name), change.to))
				time.Sleep(idle)
				got, err := os.ReadFile(m.at(name))
				if err != nil || string(got) != change.to {
					t.Errorf("%s: got %s, want %s, error %v", what, versionsIn(got), versionsIn([]byte(change.to)), err)
					continue
				}
				// Correcting the kernel sets the date for a moment.
				time.Sleep(5 * slowLinkDelay)
				shown, err := os.Stat(m.at(name))
				must(t, err)
				real, err := os.Stat(m.host(name))
				must(t, err)
				if shown.Size() != real.Size() || shown.ModTime().Unix() != real.ModTime().Unix() {
					t.Errorf("%s: shown as %d bytes of %v, want %d bytes of %v", what,
						shown.Size(), shown.ModTime(), real.Size(), real.ModTime())
				}
			}
		}
	}
}

// TestRealFSKitCreatesAgainWhatTheHostDeleted deletes on the host what a
// program wrote through the mount, and lets the program write it again.
func TestRealFSKitCreatesAgainWhatTheHostDeleted(t *testing.T) {
	m := mountRealWorkspaceSlowly(t)
	write := func(files []string, body string) error {
		for _, name := range files {
			if err := os.MkdirAll(filepath.Dir(m.at(name)), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(m.at(name), []byte(body), 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	for _, dir := range changedFolders {
		for _, idle := range []time.Duration{0, 100 * time.Millisecond, 500 * time.Millisecond, cachedCopyLifetime + time.Second} {
			for _, gone := range []struct {
				name  string
				files []string
			}{
				{dir + "/file.txt", []string{dir + "/file.txt"}},
				{dir + "/out", []string{dir + "/out/sub/a.txt", dir + "/out/b.txt"}},
			} {
				must(t, write(gone.files, "one\n"))
				must(t, os.RemoveAll(m.host(gone.name)))
				time.Sleep(idle)
				began := time.Now()
				err := write(gone.files, "two\n")
				for err != nil && time.Since(began) < hostChangeLimit {
					time.Sleep(50 * time.Millisecond)
					err = write(gone.files, "two\n")
				}
				if err != nil {
					m.fatal("%s, deleted %s before, cannot be created again: %v", gone.name, idle, err)
				}
				for _, name := range gone.files {
					m.assertHost(name, []byte("two\n"))
				}
				t.Logf("%s, deleted %s before, was created again after %s", gone.name, idle, time.Since(began).Round(time.Millisecond))
			}
		}
	}
}

// TestRealFSKitShowsWhatTheHostCreated lets a program look for something before
// the host creates it. macOS remembers that it is missing.
func TestRealFSKitShowsWhatTheHostCreated(t *testing.T) {
	m := mountRealWorkspaceSlowly(t)
	for _, dir := range changedFolders {
		for i, idle := range []time.Duration{0, 500 * time.Millisecond, cachedCopyLifetime + time.Second} {
			for _, name := range []string{fmt.Sprintf("%s/new%d.txt", dir, i), fmt.Sprintf("%s/new%d/in.txt", dir, i)} {
				never := filepath.Dir(name) + "/never.txt"
				m.assertMountMissing(name)
				m.assertMountMissing(never)
				time.Sleep(idle)
				must(t, os.MkdirAll(filepath.Dir(m.host(name)), 0o755))
				must(t, writeHostFile(m.host(name), "here\n"))
				began := time.Now()
				waitFor(t, hostChangeLimit, func() error {
					got, err := os.ReadFile(m.at(name))
					if err == nil && string(got) != "here\n" {
						err = fmt.Errorf("%s reads as %q", name, got)
					}
					return err
				})
				t.Logf("%s, created %s after a program looked for it, showed after %s", name, idle, time.Since(began).Round(time.Millisecond))
				m.assertMountMissing(never)
			}
		}
	}
}

// TestRealFSKitShowsWhatReplacedAPath replaces files, folders and links on the
// host by one another.
func TestRealFSKitShowsWhatReplacedAPath(t *testing.T) {
	m := mountRealWorkspaceSlowly(t)
	const name = "src/thing"
	type kind struct {
		shown string
		make  func() error
	}
	kinds := []kind{
		{"file hello", func() error { return writeHostFile(m.host(name), "hello") }},
		{"folder", func() error {
			if err := os.Mkdir(m.host(name), 0o755); err != nil {
				return err
			}
			return writeHostFile(m.host(name+"/in.txt"), "in")
		}},
		{"link to x", func() error { return os.Symlink("x", m.host(name)) }},
		{"link to y", func() error { return os.Symlink("y", m.host(name)) }},
	}
	look := func() (string, error) {
		info, err := os.Lstat(m.at(name))
		if err != nil {
			return "", err
		}
		if info.IsDir() {
			_, err := os.ReadFile(m.at(name + "/in.txt"))
			return "folder", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(m.at(name))
			return "link to " + target, err
		}
		data, err := os.ReadFile(m.at(name))
		return "file " + string(data), err
	}
	for _, from := range kinds {
		for _, to := range kinds {
			for _, now := range []kind{from, to} {
				must(t, os.RemoveAll(m.host(name)))
				must(t, now.make())
				waitFor(t, hostChangeLimit, func() error {
					shown, err := look()
					if err == nil && shown != now.shown {
						err = fmt.Errorf("shown as %q, want %q", shown, now.shown)
					}
					return err
				})
			}
		}
	}
}

// TestRealFSKitEverydayTools runs the programs an agent uses to copy, sign and
// commit. They set extended attributes, and they write to files they created
// read-only.
func TestRealFSKitEverydayTools(t *testing.T) {
	_, m := mountRealWorkspaceReporting(t, realFSKitMounter(t))
	source := t.TempDir()
	for _, command := range []string{
		`printf 'hello\n' > "$SRC/q.txt" && xattr -w com.apple.quarantine "0081;0;x;" "$SRC/q.txt" && xattr -w user.note hi "$SRC/q.txt"`,
		`cp "$SRC/q.txt" a1.txt`,
		`cp -p "$SRC/q.txt" a2.txt`,
		`cp -R "$SRC" tree`,
		`mv "$SRC/q.txt" a3.txt`,
		`test "$(cat a1.txt a2.txt a3.txt tree/q.txt | grep -c hello)" = 4`,
		`test "$(xattr -p user.note a2.txt)" = hi`,
		`ditto a1.txt a4.txt`,
		`rsync -a a1.txt a5.txt`,
		`install -m 755 a1.txt a6.txt`,
		`tar cf - a1.txt | (mkdir un && cd un && tar xf -)`,
		`git init -q g && cd g && cp ../a1.txt . && git add . && git -c user.name=x -c user.email=x@example.invalid commit -qm x && test -z "$(git status --short)"`,
		`sed -i "" s/hello/bye/ a1.txt && grep -q bye a1.txt`,
		`codesign -s - -f a6.txt`,
		`printf kept > ._mine && test "$(cat ._mine)" = kept && mv ._mine mine.txt`,
	} {
		cmd := exec.Command("/bin/sh", "-c", command)
		cmd.Dir = m.at(".")
		cmd.Env = append(os.Environ(), "SRC="+source)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", command, err, out)
		}
	}
	m.assertHost("mine.txt", []byte("kept"))
	must(t, filepath.WalkDir(m.host("."), func(path string, _ os.DirEntry, err error) error {
		if strings.HasPrefix(filepath.Base(path), "._") {
			t.Errorf("a companion file of macOS reached the host: %s", path)
		}
		return err
	}))
}
