//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

// openDevicesTestServer returns a server with its own store and node
// identity, enough to hold a devices list.
func openDevicesTestServer(t *testing.T, label string) *Server {
	t.Helper()
	root := t.TempDir()
	db, err := kongdb.OpenStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := ensureNodeIdentity(db); err != nil {
		t.Fatal(err)
	}
	server := &Server{db: db, cfg: daemonctl.Config{StateDir: root}, goMethods: make(map[string]goMethodEntry)}
	server.settings.Hostname = label
	server.registerDevicesMethods()
	return server
}

// syncLists runs one devices.sync round from a to b, as a session that
// comes up does.
func syncLists(t *testing.T, a, b *Server) {
	t.Helper()
	raw, _ := json.Marshal(kongproto.DevicesSyncInput{Devices: a.devicesList().snapshot().Devices})
	out, apiErr := b.goMethods[kongproto.DevicesSyncMethod].handler(context.Background(), kongproto.Principal{Transport: "internal"}, raw)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	a.devicesList().merge(out.(kongproto.DevicesListOutput).Devices)
}

func TestDevicesListHoldsThisDevice(t *testing.T) {
	s := openDevicesTestServer(t, "dev")
	list := s.devicesList().snapshot()
	if list.Self == "" || list.Self != s.selfDeviceKey() {
		t.Fatalf("self = %q, want this device's key", list.Self)
	}
	if len(list.Devices) != 1 || list.Devices[0].Key != list.Self || list.Devices[0].Name != "dev" ||
		list.Devices[0].Kind != selfDeviceKind() || list.Devices[0].AddedVia != kongproto.DeviceAddedSelf {
		t.Fatalf("list = %+v", list.Devices)
	}
	// The entry is stored: a restarted server reads the same list.
	restarted := &Server{db: s.db}
	if got := restarted.devicesList().snapshot(); len(got.Devices) != 1 || got.Devices[0] != list.Devices[0] {
		t.Fatalf("after restart = %+v", got.Devices)
	}
}

func TestDevicesListSyncRemoveAndRename(t *testing.T) {
	dev := openDevicesTestServer(t, "dev")
	game := openDevicesTestServer(t, "game")
	devKey, gameKey := dev.selfDeviceKey(), game.selfDeviceKey()
	if dev.devicesList().isMember(gameKey) {
		t.Fatal("a device that was never added is a member")
	}

	syncLists(t, dev, game)
	for _, s := range []*Server{dev, game} {
		if !s.devicesList().isMember(devKey) || !s.devicesList().isMember(gameKey) {
			t.Fatal("one sync round did not give both devices the same list")
		}
	}

	if _, err := dev.devicesList().rename("game", "game-room"); err != nil {
		t.Fatal(err)
	}
	syncLists(t, dev, game)
	if e, _ := game.devicesList().entryFor(gameKey); e.Name != "game-room" {
		t.Fatalf("rename did not reach the device: %+v", e)
	}

	if _, err := dev.devicesList().remove(devKey); !errors.Is(err, errDeviceIsSelf) {
		t.Fatalf("removing this device from itself: err = %v", err)
	}
	removed, err := dev.devicesList().remove("game-room")
	if err != nil || !removed.Removed || removed.ChangedBy != devKey {
		t.Fatalf("remove = %+v, %v", removed, err)
	}
	if dev.devicesList().isMember(gameKey) {
		t.Fatal("a removed device is still a member")
	}
	if _, err := dev.devicesList().resolve("game-room"); !errors.Is(err, errDeviceNotFound) {
		t.Fatalf("a removed device is still found by name: %v", err)
	}

	// The removed device learns of it and refuses every other device.
	syncLists(t, dev, game)
	if game.devicesList().isMember(devKey) {
		t.Fatal("a removed device still lets the others in")
	}

	// A rename made later on a device that missed the removal does not bring
	// it back.
	stale := openDevicesTestServer(t, "stale")
	stale.devicesList().merge([]kongproto.DeviceEntry{{Key: gameKey, Name: "game", AddedVia: kongproto.DeviceAddedUpgrade, StateAtMs: 1}})
	stale.devicesList().now = func() time.Time { return time.Now().Add(time.Hour) }
	if _, err := stale.devicesList().rename(gameKey, "renamed late"); err != nil {
		t.Fatal(err)
	}
	syncLists(t, stale, dev)
	if dev.devicesList().isMember(gameKey) {
		t.Fatal("a stale rename brought a removed device back")
	}
	if e, _ := dev.devicesList().entryFor(gameKey); e.Name != "renamed late" {
		t.Fatalf("the newer name was lost: %+v", e)
	}
}

func TestDevicesResolve(t *testing.T) {
	s := openDevicesTestServer(t, "dev")
	a := "aaaaaaaa" + "11111111111111111111111111111111111111111111111111111111"
	b := "aaaaaaaa" + "22222222222222222222222222222222222222222222222222222222"
	s.devicesList().merge([]kongproto.DeviceEntry{
		{Key: a, Name: "Twin", AddedVia: kongproto.DeviceAddedCode, StateAtMs: 1},
		{Key: b, Name: "twin", AddedVia: kongproto.DeviceAddedCode, StateAtMs: 1},
	})
	if _, err := s.devicesList().resolve("TWIN"); !errors.Is(err, errDeviceAmbiguous) {
		t.Fatalf("two devices with one name: err = %v", err)
	}
	if _, err := s.devicesList().resolve("aaaaaaaa"); !errors.Is(err, errDeviceAmbiguous) {
		t.Fatalf("an ambiguous key prefix: err = %v", err)
	}
	if e, err := s.devicesList().resolve(a[:20]); err != nil || e.Key != a {
		t.Fatalf("key prefix = %+v, %v", e, err)
	}
	if e, err := s.devicesList().resolve(b); err != nil || e.Key != b {
		t.Fatalf("full key = %+v, %v", e, err)
	}
}

// isMember reports whether key is one of the user's devices, as this
// device's list says.
func (m *devicesModule) isMember(key string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	if m.removedLocked() {
		return false
	}
	e, ok := m.entries[key]
	return ok && !e.Removed
}

// entryFor returns the entry of key, removed or not.
func (m *devicesModule) entryFor(key string) (kongproto.DeviceEntry, bool) {
	key = strings.ToLower(strings.TrimSpace(key))
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	e, ok := m.entries[key]
	return e, ok
}
