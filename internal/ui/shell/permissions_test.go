package shell

import (
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/permissionflow"
)

func TestPermissionFlowStatusMappingAndProbe(t *testing.T) {
	if got := permissionFlowStatusString(permissionflow.Granted); got != "granted" {
		t.Fatalf("Granted -> %q", got)
	}
	if got := permissionFlowStatusString(permissionflow.Denied); got != "denied" {
		t.Fatalf("Denied -> %q", got)
	}
	if got := permissionFlowStatusString(permissionflow.Restricted); got != "denied" {
		t.Fatalf("Restricted -> %q", got)
	}
	if got := permissionFlowStatusString(permissionflow.NotDetermined); got != "not_determined" {
		t.Fatalf("NotDetermined -> %q", got)
	}
	if got := normalizeNotificationPermissionEntry("authorized", nil).State; got != "granted" {
		t.Fatalf("authorized notification -> %q", got)
	}
	if got := normalizeNotificationPermissionEntry("not-determined", nil).State; got != "not_determined" {
		t.Fatalf("not-determined notification -> %q", got)
	}
	if got := normalizeNotificationPermissionEntry("denied", nil).State; got != "denied" {
		t.Fatalf("denied notification -> %q", got)
	}

	ctl := New(newFakeHost())
	ctl.Notices.RunOnMain = func(fn func()) { fn() }
	// The first read starts the probe in the background instead of blocking
	// the frame that asked, and reports that it is still loading.
	perms, loading := ctl.LocalPermissions()
	if !loading {
		t.Fatalf("first read reported no probe in progress: %+v", perms)
	}
	deadline := time.Now().Add(10 * time.Second)
	for loading {
		if time.Now().After(deadline) {
			t.Fatal("the background permission probe never finished")
		}
		time.Sleep(5 * time.Millisecond)
		perms, loading = ctl.LocalPermissions()
	}
	if _, ok := perms["microphone"]; !ok {
		t.Fatalf("expected microphone entry in LocalPermissions, got %+v", perms)
	}
	if _, ok := perms["camera"]; ok {
		t.Fatalf("a computer has no use for the camera, so it must not ask for it: %+v", perms)
	}
}
