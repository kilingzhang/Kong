//go:build !ios && !android

package wsfsmount_test

import (
	"os"
	"testing"
	"time"

	"kong/internal/wsfsmount"
)

// TestRealMountHold needs the variable that lets TestRealMount run on this
// OS, and also KONG_REAL_MOUNT_HOLD=1. It mounts a workspace whose host
// reports its changes, prints where the host and the mount are, and keeps
// both until a file named stop appears on the host, so that what the mount
// serves can be measured from a shell.
func TestRealMountHold(t *testing.T) {
	if os.Getenv("KONG_REAL_MOUNT_HOLD") != "1" {
		t.Skip("set KONG_REAL_MOUNT_HOLD=1 together with the variable for this OS")
	}
	mounter := wsfsmount.NewMounter(t.TempDir())
	requireRealMounter(t, mounter, "mount")
	_, m := mountRealWorkspaceReporting(t, mounter)
	t.Logf("HOST=%s", m.host("."))
	t.Logf("MOUNT=%s", m.at("."))
	stop := m.host("stop")
	for seconds := 0; seconds < 600; seconds++ {
		if _, err := os.Stat(stop); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
}
