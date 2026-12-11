//go:build linux

package wsfsmount_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/wsfsmount"
)

// TestRealFUSETools runs everyday command-line tools against a mounted
// workspace and checks what they read and what they left on the workspace
// host. It is skipped by default:
//
//	KONG_REAL_FUSE_MOUNT=1 go test ./internal/wsfsmount -run TestRealFUSETools -v -count=1
func TestRealFUSETools(t *testing.T) {
	if os.Getenv("KONG_REAL_FUSE_MOUNT") != "1" {
		t.Skip("set KONG_REAL_FUSE_MOUNT=1 on a Linux machine with FUSE available")
	}
	for _, tool := range []string{"sh", "find", "grep", "tar", "cp", "dd", "awk", "md5sum", "stat", "diff"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	const dirs, files = 50, 40
	_, m := mountRealWorkspace(t, wsfsmount.NewMounter(t.TempDir()))
	for d := 0; d < dirs; d++ {
		dir := m.host(fmt.Sprintf("src/dir%02d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < files; i++ {
			body := strings.Repeat(fmt.Sprintf("file %02d-%02d line\n", d, i), 100)
			if i%10 == 3 {
				body += "needle\n"
			}
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.txt", i)), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The tree was made on the workspace host after the mount listed its
	// root. This test's transport reports no changes, so the mount reads
	// the listing again once its copy has grown old.
	waitFor(t, 15*time.Second, func() error {
		entries, err := os.ReadDir(m.mount)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.Name() == "src" {
				return nil
			}
		}
		return errors.New("the mount does not list src yet")
	})
	work := t.TempDir()

	// run runs a shell command with $M, $H and $W set to the mount, the
	// workspace on the host, and a scratch directory.
	run := func(name, cmd string) string {
		t.Helper()
		start := time.Now()
		command := exec.Command("sh", "-c", cmd)
		command.Env = append(os.Environ(), "M="+m.mount, "H="+m.root, "W="+work)
		out, err := command.CombinedOutput()
		t.Logf("%s: %s (out: %s)", name, time.Since(start).Round(time.Millisecond), strings.TrimSpace(string(out)))
		if err != nil {
			m.fatal("%s failed: %v", name, err)
		}
		return strings.TrimSpace(string(out))
	}
	same := func(what, throughMount, onHost string) {
		t.Helper()
		if throughMount != onHost {
			m.fatal("%s through the mount is %q, on the host %q", what, throughMount, onHost)
		}
	}

	same("number of files found",
		run("find", `find "$M/src" -type f | wc -l`),
		run("find on the host", `find "$H/src" -type f | wc -l`))
	same("files with a match",
		run("grep", `grep -rl needle "$M/src" | wc -l`),
		run("grep on the host", `grep -rl needle "$H/src" | wc -l`))
	run("tar", `tar cf "$W/m.tar" -C "$M" . && tar tf "$W/m.tar" | sort | grep -v metadata_never_index > "$W/m.lst"`)
	run("tar on the host", `tar cf "$W/h.tar" -C "$H" . && tar tf "$W/h.tar" | sort > "$W/h.lst"`)
	same("archive listing", run("archive contents", `cat "$W/m.lst"`), run("archive contents on the host", `cat "$W/h.lst"`))
	run("copy", `cp -a "$M/src" "$W/copy"`)
	same("copied tree", run("diff", `diff -r "$W/copy" "$H/src" && echo same`), "same")
	// The ten directories dir00 to dir09 hold the same forty names, so the
	// new directory holds one set of them.
	run("copy files into a new directory", `mkdir "$M/build" && for f in "$M"/src/dir0*/*; do cp "$f" "$M/build/$(basename "$f")"; done`)
	same("files in the new directory on the host", run("count", `ls "$H/build" | wc -l`), fmt.Sprint(files))

	run("dd", `dd if=/dev/urandom of="$M/zero.bin" bs=1M count=16 2>/dev/null`)
	same("checksum of the file dd wrote", run("sum", `md5sum < "$M/zero.bin"`), run("sum on the host", `md5sum < "$H/zero.bin"`))
	run("cat", `cat "$M"/src/dir*/f00*.txt > "$M/all.bin"`)
	same("checksum of the concatenated file", run("sum", `md5sum < "$M/all.bin"`), run("sum on the host", `cat "$H"/src/dir*/f00*.txt | md5sum`))
	run("many small writes", `awk 'BEGIN{for(i=0;i<20000;i++) printf "%d\n", i}' > "$M/many.txt"`)
	same("lines of the file with small writes", run("count", `wc -l < "$H/many.txt"`), "20000")
	run("dd with fsync", `dd if=/dev/urandom of="$M/sync.bin" bs=64k count=64 conv=fsync 2>/dev/null`)
	same("checksum of the file written with fsync", run("sum", `md5sum < "$M/sync.bin"`), run("sum on the host", `md5sum < "$H/sync.bin"`))

	run("remove a directory", `rm -rf "$M/src/dir17"`)
	run("move a directory", `mv "$M/src/dir18" "$M/src/dir18-moved"`)
	run("set a time", `touch -d '2020-01-02 03:04:05' "$M/src/dir01/f001.txt"`)
	run("set permission bits", `chmod 600 "$M/src/dir01/f002.txt"`)
	same("directory removed on the host", run("test", `test ! -e "$H/src/dir17" && echo removed`), "removed")
	same("directory moved on the host", run("test", `test -f "$H/src/dir18-moved/f039.txt" && echo moved`), "moved")
	same("time on the host", run("stat", `stat -c %y "$H/src/dir01/f001.txt" | cut -c1-19`), "2020-01-02 03:04:05")
	same("permission bits on the host", run("stat", `stat -c %a "$H/src/dir01/f002.txt"`), "600")

	// An editor saving a file writes a new one beside it and moves it over
	// the old one.
	run("save as an editor does", `printf 'new content\n' > "$M/src/dir01/.f003.tmp" && mv "$M/src/dir01/.f003.tmp" "$M/src/dir01/f003.txt"`)
	same("saved file on the host", run("cat", `cat "$H/src/dir01/f003.txt"`), "new content")
	same("temporary name left on the host", run("count", `ls -a "$H/src/dir01" | grep -c '\.tmp$' || true`), "0")
}
