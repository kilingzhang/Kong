//go:build !ios && !android

package wsfsmount_test

import (
	"bytes"
	"fmt"
	"os"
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
