//go:build !ios && !android

package wsfsmount_test

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"kong/internal/wsfsmount"
)

// cachedCopyLifetime is how long a mount keeps its copy of a file when
// nothing tells it otherwise. It mirrors the cache lifetime wsfsclient uses
// for OS mounts.
const cachedCopyLifetime = 3 * time.Second

// requireRealMounter fails unless mounter can mount on this machine.
func requireRealMounter(t *testing.T, mounter wsfsmount.Mounter, component string) {
	t.Helper()
	ready, status := mounter.CheckAvailable()
	if !ready {
		t.Fatalf("%s is not available: status=%q", component, status)
	}
}

// runRealMountReportedChanges mounts a workspace whose host reports its
// changes, which is how every mount in use is served, and checks that the
// mount shows each change as soon as it is reported.
//
// The time tells a reported change from one that only arrives because a
// cached copy has grown old. Every change is made after the mount shows the
// previous one, and reading it leaves a copy that lives for
// cachedCopyLifetime, so age alone needs one lifetime less than there are
// changes. A reported change waits for no copy, only for the kernel's own
// short cache timeout.
func runRealMountReportedChanges(t *testing.T, mounter wsfsmount.Mounter) {
	t.Helper()
	_, m := mountRealWorkspaceReporting(t, mounter)

	// The sizes matter: a file system may learn that a file was rewritten
	// in place and still hold the old length of one that grew or shrank.
	changes := []struct {
		name string
		body string
		save func(hostPath, body string) error
	}{
		{"created", "reported change 1\n", writeHostFile},
		{"rewritten, same length", "reported change 2\n", writeHostFile},
		{"grown", "reported change 3, with more text than the one before\n", writeHostFile},
		{"cut short", "cut\n", writeHostFile},
		{"replaced by a rename", "reported change 5\n", replaceHostFile},
	}
	began := time.Now()
	for i, change := range changes {
		if err := change.save(m.host("reported.txt"), change.body); err != nil {
			m.fatal("%s reported.txt on the host: %v", change.name, err)
		}
		written := time.Now()
		waitFor(t, 30*time.Second, func() error {
			got, err := os.ReadFile(m.at("reported.txt"))
			if err != nil {
				return err
			}
			if !bytes.Equal(got, []byte(change.body)) {
				return fmt.Errorf("reported.txt reads as %q, want %q", got, change.body)
			}
			return nil
		})
		t.Logf("reported change %d of %d (%s) showed after %s", i+1, len(changes), change.name,
			time.Since(written).Round(time.Millisecond))
	}

	elapsed := time.Since(began)
	ageAloneNeeds := time.Duration(len(changes)-1) * cachedCopyLifetime
	if elapsed >= ageAloneNeeds/2 {
		m.fatal("%d changes reported by the host took %s in total. Without the reports the sequence takes %s, so the mount is not told of changes",
			len(changes), elapsed.Round(time.Millisecond), ageAloneNeeds)
	}
}

// unreportedChangeLimit is how long a change that nothing reports may stay
// hidden: one lifetime of the cached copy, and one more for the kernel to
// drop what it holds and for the program to read again.
const unreportedChangeLimit = 2 * cachedCopyLifetime

// runRealMountUnreportedChanges changes a file in a folder the host does not
// watch, while a program keeps reading it through the mount, which is what a
// build does. No report names these changes, so the mount has to notice each
// one on its own. The file spans several cached pages, so that a page left
// over from an earlier version shows.
func runRealMountUnreportedChanges(t *testing.T, mounter wsfsmount.Mounter) {
	t.Helper()
	_, m := mountRealWorkspaceReporting(t, mounter)
	if err := os.MkdirAll(m.host(".build"), 0o755); err != nil {
		t.Fatal(err)
	}

	body := func(version byte, size int) string {
		line := strings.Repeat(string(version), 63) + "\n"
		return strings.Repeat(line, size/len(line)+1)[:size]
	}
	changes := []struct {
		name string
		body string
		save func(hostPath, body string) error
	}{
		{"created", body('a', 456_000), writeHostFile},
		{"grown", body('a', 456_000) + body('b', 114_000), writeHostFile},
		{"cut short", body('c', 76_000), writeHostFile},
		{"rewritten, same length", body('d', 76_000), writeHostFile},
		{"replaced by a rename", body('e', 342_000), replaceHostFile},
	}
	const name = ".build/output.txt"
	for i, change := range changes {
		if err := change.save(m.host(name), change.body); err != nil {
			m.fatal("%s %s on the host: %v", change.name, name, err)
		}
		written := time.Now()
		for {
			got, err := os.ReadFile(m.at(name))
			if err == nil && string(got) == change.body {
				break
			}
			if time.Since(written) > unreportedChangeLimit {
				m.fatal("change %d (%s) is hidden after %s: read %s, want %s, error %v", i+1, change.name,
					unreportedChangeLimit, versionsIn(got), versionsIn([]byte(change.body)), err)
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Logf("unreported change %d of %d (%s) showed after %s", i+1, len(changes), change.name,
			time.Since(written).Round(time.Millisecond))
		// The reader goes on, so that its copy is in use when the next
		// change arrives.
		for until := time.Now().Add(cachedCopyLifetime + time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
			if got, err := os.ReadFile(m.at(name)); err != nil || string(got) != change.body {
				m.fatal("change %d (%s) was shown and then lost: read %s, error %v", i+1, change.name, versionsIn(got), err)
			}
		}
	}
}

// versionsIn describes the content runRealMountUnreportedChanges writes: the
// letter of each version it finds, with the number of bytes it covers.
func versionsIn(content []byte) string {
	var parts []string
	for start := 0; start < len(content); {
		end := start
		for end < len(content) && (content[end] == content[start] || content[end] == '\n') {
			end++
		}
		parts = append(parts, fmt.Sprintf("%q x%d", content[start], end-start))
		start = end
	}
	return fmt.Sprintf("%d bytes [%s]", len(content), strings.Join(parts, " "))
}

func writeHostFile(hostPath, body string) error {
	return os.WriteFile(hostPath, []byte(body), 0o644)
}

// replaceHostFile writes a new file and renames it over the old one, the
// way an editor and a version control tool save.
func replaceHostFile(hostPath, body string) error {
	if err := os.WriteFile(hostPath+".tmp", []byte(body), 0o644); err != nil {
		return err
	}
	return os.Rename(hostPath+".tmp", hostPath)
}
