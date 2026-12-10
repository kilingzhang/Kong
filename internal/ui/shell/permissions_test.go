package shell

import (
	"testing"

	"github.com/egoist/mygo/plugins/permissionflow"
)

func TestPermissionFlowStatusMappingAndProbe(t *testing.T) {
	if got := permissionFlowStatusString(permissionflow.Granted); got != "granted" {
		t.Fatalf("Granted -> %q", got)
	}
	if got := permissionFlowStatusString(permissionflow.Denied); got != "denied" {
		t.Fatalf("Denied -> %q", got)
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
	perms := ctl.LocalPermissions()
	if _, ok := perms["microphone"]; !ok {
		t.Fatalf("expected microphone entry in LocalPermissions, got %+v", perms)
	}
	if _, ok := perms["camera"]; !ok {
		t.Fatalf("expected camera entry in LocalPermissions, got %+v", perms)
	}
}
