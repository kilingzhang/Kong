package kongd

import (
	"bytes"
	"encoding/json"
	"testing"

	"kong/internal/daemonctl"
)

func TestLegacyDevicePreferencesSnapshotCapturedOnceAndKept(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	legacy := json.RawMessage(`{"version":2,"interface":{"sidebar_width":321,"show_on_launch":false},"notifications":{"position":2},"composer":{"last_project_id":"proj-legacy"}}`)
	if err := srv.db.PutConfigJSON(meshProfileConfigKey, 7, "host:legacy", 1000, legacy); err != nil {
		t.Fatal(err)
	}
	got := srv.LegacyDevicePreferencesRaw()
	if !bytes.Contains(got, []byte(`"sidebar_width"`)) || !bytes.Contains(got, []byte(`"last_project_id"`)) {
		t.Fatalf("expected pre-migration profile snapshot, got %s", got)
	}

	// A later profile write without the moved fields must not replace the
	// snapshot; installations that have not bootstrapped yet still adopt it.
	next := json.RawMessage(`{"version":2,"interface":{"font_size":15}}`)
	if err := srv.db.PutConfigJSON(meshProfileConfigKey, 8, "host:legacy", 2000, next); err != nil {
		t.Fatal(err)
	}
	if got2 := srv.LegacyDevicePreferencesRaw(); !bytes.Equal(got2, legacy) {
		t.Fatalf("captured snapshot changed after a new profile write: %s", got2)
	}
}

func TestLegacyDevicePreferencesSnapshotAbsentForFreshInstall(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	if got := srv.LegacyDevicePreferencesRaw(); got != nil {
		t.Fatalf("fresh install must not expose a legacy snapshot, got %s", got)
	}
}
