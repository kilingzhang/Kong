//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	a.devicesList().merge(out.(kongproto.DevicesSyncOutput).Devices)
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
		{Key: a, Name: "Twin", AddedVia: kongproto.DeviceAddedNearby, StateAtMs: 1},
		{Key: b, Name: "twin", AddedVia: kongproto.DeviceAddedNearby, StateAtMs: 1},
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

// A removed device its account still vouches for comes back with Add back
// and no code; another needs a code.
func TestDevicesAddBackNeedsTheAccount(t *testing.T) {
	s := openDevicesTestServer(t, "dev")
	list := s.devicesList()
	phone, stranger := testDeviceKey(0x81), testDeviceKey(0x82)
	list.addByAccount(phone, "iPhone", "ios", kongproto.DeviceAddedICloud)
	if _, err := list.remove(phone); err != nil {
		t.Fatal(err)
	}
	list.addByAccount(phone, "iPhone", "ios", kongproto.DeviceAddedICloud)
	if list.isMember(phone) {
		t.Fatal("the account brought a removed device back by itself")
	}

	add := func(device string) (kongproto.DevicesChangeOutput, *kongproto.APIError) {
		raw, _ := json.Marshal(kongproto.DevicesAddInput{Device: device})
		out, apiErr := s.goMethods[kongproto.DevicesAddMethod].handler(context.Background(), localTestPrincipal(), raw)
		if apiErr != nil {
			return kongproto.DevicesChangeOutput{}, apiErr
		}
		return out.(kongproto.DevicesChangeOutput), nil
	}
	out, apiErr := add(phone)
	if apiErr != nil || !list.isMember(phone) || out.Device.AddedVia != kongproto.DeviceAddedICloud || out.Device.Name != "iPhone" {
		t.Fatalf("add back = %+v, %v", out.Device, apiErr)
	}
	if _, apiErr := add(stranger); apiErr == nil || list.isMember(stranger) {
		t.Fatal("a device no account vouches for was added without a code")
	}
}

// TestDeviceNameIsOneNameEverywhere holds that a device has one name: a
// rename in the list relabels the computer this device keeps a record for,
// naming that computer in the app renames it in the list, and a device that
// joins leaves the name given to its computer here alone.
func TestDeviceNameIsOneNameEverywhere(t *testing.T) {
	dev := openDevicesTestServer(t, "dev")
	game := openDevicesTestServer(t, "game")
	dev.transports.hosts = newHostStoreWithDB(dev.cfg.StateDir, dev.db)
	dev.RegisterMethod("hosts.put", dev.handleHostsPut)
	gameKey := game.selfDeviceKey()
	if _, _, _, err := dev.transports.hosts.put(kongproto.HostRecord{Label: "Studio Mac", Endpoints: []string{kongproto.FormatIrohP2PEndpoint(gameKey)}}); err != nil {
		t.Fatal(err)
	}
	record := func() kongproto.HostRecord {
		t.Helper()
		out, err := dev.transports.hosts.list()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range out.Hosts {
			if recordDeviceKey(r) == gameKey {
				return r
			}
		}
		t.Fatal("no record for game")
		return kongproto.HostRecord{}
	}

	// It joins with its own name; the name given here stays.
	dev.devicesList().add(gameKey, "game", selfDeviceKind(), kongproto.DeviceAddedNearby)
	if got := record().Label; got != "Studio Mac" {
		t.Fatalf("a join relabeled the computer to %q", got)
	}

	// Renamed on another device: the record here follows.
	syncLists(t, dev, game)
	if _, err := game.devicesList().rename(gameKey, "game-room"); err != nil {
		t.Fatal(err)
	}
	syncLists(t, game, dev)
	if got := record().Label; got != "game-room" {
		t.Fatalf("record label = %q after a rename elsewhere", got)
	}

	// Named in the app here: the list follows and carries it to the others.
	rec := record()
	rec.Label = "Studio"
	raw, _ := json.Marshal(kongproto.HostsPutInput{Host: rec})
	if _, apiErr := dev.goMethods["hosts.put"].handler(context.Background(), localTestPrincipal(), raw); apiErr != nil {
		t.Fatal(apiErr)
	}
	if e, _ := dev.devicesList().entryFor(gameKey); e.Name != "Studio" {
		t.Fatalf("list name = %q after naming the computer", e.Name)
	}
	syncLists(t, dev, game)
	if e, _ := game.devicesList().entryFor(gameKey); e.Name != "Studio" {
		t.Fatalf("the name did not reach the device: %q", e.Name)
	}
}

// A device removed from the list is named as removed, not as offline, when
// this device still keeps a record for it.
func TestRemovedDeviceIsNamedRemovedNotOffline(t *testing.T) {
	a := openDevicesTestServer(t, "a")
	b := openDevicesTestServer(t, "b")
	keyB := b.selfDeviceKey()
	a.devicesList().add(keyB, "b", "macos", kongproto.DeviceAddedLink)
	rec := kongproto.HostRecord{Label: "b", Endpoints: []string{kongproto.FormatIrohP2PEndpoint(keyB)}}
	if a.removedFromDevices(rec) {
		t.Fatal("a device in the list counts as removed")
	}
	if a.removedFromDevices(kongproto.HostRecord{Label: "ssh-only", Endpoints: []string{"ssh://dev@ssh-only"}}) {
		t.Fatal("a record without a device key counts as removed")
	}
	if _, err := a.devicesList().remove(keyB); err != nil {
		t.Fatal(err)
	}
	if !a.removedFromDevices(rec) {
		t.Fatal("a removed device does not count as removed")
	}
	if e := peerUnreachableError(false, true, false, "b"); e.Code != kongproto.ErrCodeNotInDevices || !strings.HasPrefix(e.Message, "b was removed from your devices.") {
		t.Fatalf("refusal for a removed device = %+v", e)
	}
	if e := peerUnreachableError(false, false, false, "b"); e.Code != kongproto.ErrCodeClientUnavailable {
		t.Fatalf("refusal for an offline device = %+v", e)
	}
}

// A device that was off when it was removed learns of it from the first
// refusal: the refusing device sends its removed entry, and only a device's
// own removed entry is taken.
func TestRemovedDeviceLearnsItFromARefusal(t *testing.T) {
	a := openDevicesTestServer(t, "a")
	b := openDevicesTestServer(t, "b")
	keyB := b.selfDeviceKey()
	a.devicesList().add(keyB, "b", "macos", kongproto.DeviceAddedLink)
	refusal := func() *kongproto.APIError {
		t.Helper()
		rec := httptest.NewRecorder()
		a.writeNotInDevices(rec, keyB)
		var apiErr kongproto.APIError
		if err := json.Unmarshal(rec.Body.Bytes(), &apiErr); err != nil || rec.Code != http.StatusForbidden || apiErr.Code != kongproto.ErrCodeNotInDevices {
			t.Fatalf("refusal = %d %s, %v", rec.Code, rec.Body.String(), err)
		}
		return &apiErr
	}
	if e := refusal(); e.Removed != nil {
		t.Fatalf("a device never removed got a removed entry: %+v", e.Removed)
	}
	if _, err := a.devicesList().remove(keyB); err != nil {
		t.Fatal(err)
	}
	e := refusal()
	if e.Removed == nil || !e.Removed.Removed || e.Removed.Key != keyB || !strings.Contains(e.Message, "removed this device") {
		t.Fatalf("refusal of a removed device = %+v", e)
	}
	// Another device's removed entry is not taken from a refusal.
	other := *e.Removed
	other.Key = a.selfDeviceKey()
	b.learnRemoval(&kongproto.APIError{Code: kongproto.ErrCodeNotInDevices, Status: 403, Removed: &other})
	if b.devicesList().known(a.selfDeviceKey()) {
		t.Fatal("b took another device's entry from a refusal")
	}
	b.learnRemoval(fmt.Errorf("dial: %w", e))
	if !b.devicesList().selfRemoved() {
		t.Fatal("b did not learn its removal from the refusal")
	}
}
