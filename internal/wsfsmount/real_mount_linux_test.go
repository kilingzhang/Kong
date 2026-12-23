//go:build linux && !android

package wsfsmount_test

import (
	"os"
	"testing"

	"kong/internal/wsfsmount"
)

// TestRealFUSEMount needs /dev/fuse and the right to mount, which an ordinary
// user has through fusermount3. It is skipped by default:
//
//	KONG_REAL_FUSE_MOUNT=1 go test ./internal/wsfsmount -run TestRealFUSEMount -v -count=1
func TestRealFUSEMount(t *testing.T) {
	if os.Getenv("KONG_REAL_FUSE_MOUNT") != "1" {
		t.Skip("set KONG_REAL_FUSE_MOUNT=1 on a Linux machine with FUSE available")
	}
	mounter := wsfsmount.NewMounter(t.TempDir())
	ready, status := mounter.CheckAvailable()
	if !ready {
		t.Fatalf("FUSE is not available: status=%q", status)
	}
	t.Logf("CheckAvailable: ready, status=%q", status)
	runRealMountRoundTrip(t, mounter)
}

// TestRealFUSEMountsAgain needs what TestRealFUSEMount needs.
func TestRealFUSEMountsAgain(t *testing.T) {
	if os.Getenv("KONG_REAL_FUSE_MOUNT") != "1" {
		t.Skip("set KONG_REAL_FUSE_MOUNT=1 on a Linux machine with FUSE available")
	}
	mounter := wsfsmount.NewMounter(t.TempDir())
	requireRealMounter(t, mounter, "FUSE")
	runRealMountAgain(t, mounter)
}

// TestRealFUSEReportedChanges needs what TestRealFUSEMount needs. Run it with
// KONG_REAL_FUSE_MOUNT=1 and -run TestRealFUSEReportedChanges.
func TestRealFUSEReportedChanges(t *testing.T) {
	if os.Getenv("KONG_REAL_FUSE_MOUNT") != "1" {
		t.Skip("set KONG_REAL_FUSE_MOUNT=1 on a Linux machine with FUSE available")
	}
	mounter := wsfsmount.NewMounter(t.TempDir())
	requireRealMounter(t, mounter, "FUSE")
	runRealMountReportedChanges(t, mounter)
}
