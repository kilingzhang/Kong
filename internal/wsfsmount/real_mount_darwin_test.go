//go:build darwin && !ios

package wsfsmount_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/wsfsmount"
)

// TestRealFSKitMount needs Kong.app in /Applications and the switch named
// Kong Remote Workspace FS turned on in System Settings -> General -> Login
// Items & Extensions -> File System Extensions. It is skipped by default:
//
//	KONG_REAL_FSKIT_MOUNT=1 go test ./internal/wsfsmount -run TestRealFSKitMount -v -count=1
func TestRealFSKitMount(t *testing.T) {
	if os.Getenv("KONG_REAL_FSKIT_MOUNT") != "1" {
		t.Skip("set KONG_REAL_FSKIT_MOUNT=1 on a Mac with KongFSKitExtension enabled")
	}
	mounter := wsfsmount.NewMounter(t.TempDir())
	ready, status := mounter.CheckAvailable()
	if !ready {
		t.Fatalf("FSKit extension is not available: status=%q", status)
	}
	t.Logf("CheckAvailable: ready, status=%q", status)
	runRealMountRoundTrip(t, mounter)
}

// TestRealFSKitMountsAgain needs what TestRealFSKitMount needs.
func TestRealFSKitMountsAgain(t *testing.T) {
	runRealMountAgain(t, realFSKitMounter(t))
}

// TestRealFSKitReportedChanges needs what TestRealFSKitMount needs. Run it
// with KONG_REAL_FSKIT_MOUNT=1 and -run TestRealFSKitReportedChanges.
func TestRealFSKitReportedChanges(t *testing.T) {
	if os.Getenv("KONG_REAL_FSKIT_MOUNT") != "1" {
		t.Skip("set KONG_REAL_FSKIT_MOUNT=1 on a Mac with KongFSKitExtension enabled")
	}
	mounter := wsfsmount.NewMounter(t.TempDir())
	requireRealMounter(t, mounter, "FSKit")
	runRealMountReportedChanges(t, mounter)
}

func TestRealFSKitUnreportedChanges(t *testing.T) {
	if os.Getenv("KONG_REAL_FSKIT_MOUNT") != "1" {
		t.Skip("set KONG_REAL_FSKIT_MOUNT=1 on a Mac with KongFSKitExtension enabled")
	}
	mounter := wsfsmount.NewMounter(t.TempDir())
	requireRealMounter(t, mounter, "FSKit")
	runRealMountUnreportedChanges(t, mounter)
}

// TestRealFSKitOpenSetup needs what TestRealFSKitMount needs, and also
// KONG_REAL_FSKIT_OPEN_SETUP=1, because it changes the machine: it takes the
// extension out of pluginkit and opens System Settings the way the app's
// button does. The sheet that opens can only list the switch if the system
// knows the extension again by then.
func TestRealFSKitOpenSetup(t *testing.T) {
	if os.Getenv("KONG_REAL_FSKIT_MOUNT") != "1" || os.Getenv("KONG_REAL_FSKIT_OPEN_SETUP") != "1" {
		t.Skip("set KONG_REAL_FSKIT_MOUNT=1 and KONG_REAL_FSKIT_OPEN_SETUP=1 on a Mac with Kong.app installed")
	}
	listed, err := exec.Command("/usr/bin/pluginkit", "-m", "-v", "-p", "com.apple.fskit.fsmodule").Output()
	if err != nil {
		t.Fatal(err)
	}
	appex := ""
	for _, line := range strings.Split(string(listed), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && strings.Contains(line, "app.kong.fskit") {
			appex = fields[len(fields)-1]
		}
	}
	if appex == "" {
		t.Fatal("pluginkit does not list KongFSKitExtension; install Kong.app and launch it once")
	}
	if out, err := exec.Command("/usr/bin/pluginkit", "-r", appex).CombinedOutput(); err != nil {
		t.Fatalf("take the extension out of pluginkit: %v (%s)", err, out)
	}
	if err := wsfsmount.OpenMountSetup(); err != nil {
		t.Fatalf("OpenMountSetup: %v", err)
	}
	ready, status := wsfsmount.NewMounter(t.TempDir()).CheckAvailable()
	t.Logf("after OpenMountSetup: ready=%v status=%q", ready, status)
	if status != kongproto.AttachedWorkspaceStatusFSKitDisabled && status != kongproto.AttachedWorkspaceStatusReady {
		t.Fatalf("after OpenMountSetup the system still does not know the extension: status=%q", status)
	}
}
