//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"time"

	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// devicesModule holds this device's copy of the user's devices list
// (docs/specs/devices.md). Every one of the user's devices keeps a copy; the
// copies merge entry by entry and reach the same list in any order.
type devicesModule struct {
	owner *Server

	mu      sync.Mutex
	loaded  bool
	self    string
	entries map[string]kongproto.DeviceEntry
	// now is the clock changes are stamped with; tests replace it.
	now func() time.Time
}

func newDevicesModule(owner *Server) *devicesModule {
	return &devicesModule{owner: owner, now: time.Now}
}

func (m *devicesModule) Name() string { return "devices" }

func (m *devicesModule) Register(s *Server) error {
	s.registerDevicesMethods()
	return nil
}

func (m *devicesModule) Close() error { return nil }

// devicesList returns this server's devices list, creating it on first use
// so a Server built without the full module list still works.
func (s *Server) devicesList() *devicesModule {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, mod := range s.modules {
		if list, ok := mod.(*devicesModule); ok {
			return list
		}
	}
	list := newDevicesModule(s)
	s.modules = append(s.modules, list)
	return list
}

// deviceKeyFromSecretHex returns the device key of an Iroh secret key: the
// Ed25519 public key of its seed, lower-case hex.
func deviceKeyFromSecretHex(secretHex string) string {
	seed, err := hex.DecodeString(strings.TrimSpace(secretHex))
	if err != nil || len(seed) != ed25519.SeedSize {
		return ""
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return hex.EncodeToString(pub)
}

// selfDeviceKey returns this device's key from its node identity.
func (s *Server) selfDeviceKey() string {
	if s.db == nil {
		return ""
	}
	row, ok, err := s.db.GetNodeIdentity()
	if err != nil || !ok {
		return ""
	}
	return deviceKeyFromSecretHex(row.IrohSecretHex)
}

func deviceEntryFromRow(r kongdb.DeviceRow) kongproto.DeviceEntry {
	return kongproto.DeviceEntry{
		Key: r.Key, Name: r.Name, Kind: r.Kind, InfoAtMs: r.InfoAtMs,
		Removed: r.Removed, AddedVia: r.AddedVia, StateAtMs: r.StateAtMs, ChangedBy: r.ChangedBy,
	}.Normalized()
}

func deviceRowFromEntry(e kongproto.DeviceEntry) kongdb.DeviceRow {
	return kongdb.DeviceRow{
		Key: e.Key, Name: e.Name, Kind: e.Kind, InfoAtMs: e.InfoAtMs,
		Removed: e.Removed, AddedVia: e.AddedVia, StateAtMs: e.StateAtMs, ChangedBy: e.ChangedBy,
	}
}

// selfDeviceKind names this device's kind in the list.
func selfDeviceKind() string {
	return kongproto.PlatformSlugForGOOS(runtime.GOOS)
}

// stampMs returns a change time later than prev, so a change made right
// after another one on a device with a coarse or skewed clock still wins.
func (m *devicesModule) stampMs(prev int64) int64 {
	now := m.now().UnixMilli()
	if now <= prev {
		return prev + 1
	}
	return now
}

func (m *devicesModule) ensureLoadedLocked() {
	if m.loaded {
		return
	}
	m.loaded = true
	m.entries = map[string]kongproto.DeviceEntry{}
	if m.owner == nil {
		return
	}
	m.self = m.owner.selfDeviceKey()
	if m.owner.db != nil {
		if rows, err := m.owner.db.ListDevices(); err == nil {
			for _, r := range rows {
				if e := deviceEntryFromRow(r); e.Valid() {
					m.entries[e.Key] = e
				}
			}
		} else if m.owner.logger != nil {
			m.owner.logger.Printf("devices: load list: %v", err)
		}
	}
	if m.self == "" {
		return
	}
	// This device is always in its own list, unless another one of the
	// user's devices removed it.
	if _, ok := m.entries[m.self]; !ok {
		m.owner.mu.Lock()
		label := m.owner.currentHostLabelLocked()
		m.owner.mu.Unlock()
		e := kongproto.DeviceEntry{
			Key: m.self, Name: label, Kind: selfDeviceKind(), InfoAtMs: m.stampMs(0),
			AddedVia: kongproto.DeviceAddedSelf, StateAtMs: m.stampMs(0), ChangedBy: m.self,
		}.Normalized()
		m.entries[m.self] = e
		m.persistLocked([]kongproto.DeviceEntry{e})
	}
}

func (m *devicesModule) persistLocked(changed []kongproto.DeviceEntry) {
	if m.owner == nil || m.owner.db == nil || len(changed) == 0 {
		return
	}
	rows := make([]kongdb.DeviceRow, 0, len(changed))
	for _, e := range changed {
		rows = append(rows, deviceRowFromEntry(e))
	}
	if err := m.owner.db.SaveDevices(rows); err != nil && m.owner.logger != nil {
		m.owner.logger.Printf("devices: save list: %v", err)
	}
}

// removedLocked reports whether another one of the user's devices removed
// this device. A removed device refuses every other device until it is
// added again.
func (m *devicesModule) removedLocked() bool {
	if m.self == "" {
		return false
	}
	e, ok := m.entries[m.self]
	return ok && e.Removed
}

func (m *devicesModule) listLocked() []kongproto.DeviceEntry {
	out := make([]kongproto.DeviceEntry, 0, len(m.entries))
	for _, e := range m.entries {
		out = append(out, e)
	}
	merged, _ := kongproto.MergeDeviceLists(nil, out)
	return merged
}

// snapshot returns the list as other devices and the app read it.
func (m *devicesModule) snapshot() kongproto.DevicesListOutput {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	return kongproto.DevicesListOutput{Self: m.self, Devices: m.listLocked()}
}

// merge folds incoming entries into the list, stores what changed, and
// tells the app. It returns the entries that changed.
func (m *devicesModule) merge(incoming []kongproto.DeviceEntry) []kongproto.DeviceEntry {
	m.mu.Lock()
	m.ensureLoadedLocked()
	wasRemoved := m.removedLocked()
	_, changed := kongproto.MergeDeviceLists(m.listLocked(), incoming)
	for _, e := range changed {
		m.entries[e.Key] = e
	}
	m.persistLocked(changed)
	nowRemoved := m.removedLocked()
	m.mu.Unlock()
	if len(changed) > 0 {
		m.owner.devicesChanged(changed, wasRemoved != nowRemoved)
	}
	return changed
}

// change applies one change made on this device and returns its entry.
func (m *devicesModule) change(key string, apply func(e *kongproto.DeviceEntry)) (kongproto.DeviceEntry, error) {
	m.mu.Lock()
	m.ensureLoadedLocked()
	prev, ok := m.entries[key]
	if !ok {
		m.mu.Unlock()
		return kongproto.DeviceEntry{}, errDeviceNotFound
	}
	next := prev
	apply(&next)
	next = next.Normalized()
	m.mu.Unlock()
	changed := m.merge([]kongproto.DeviceEntry{next})
	if len(changed) == 0 {
		return prev, nil
	}
	return changed[0], nil
}

var (
	errDeviceNotFound  = errors.New("no device of yours has that name or key")
	errDeviceAmbiguous = errors.New("more than one of your devices has that name; use its key")
	errDeviceIsSelf    = errors.New("this device cannot remove itself; remove it from another one of your devices")
)

// resolve finds the entry a user typed: a device key, a key prefix of at
// least 8 characters, or a name. Removed entries are not matched.
func (m *devicesModule) resolve(device string) (kongproto.DeviceEntry, error) {
	want := strings.TrimSpace(device)
	if want == "" {
		return kongproto.DeviceEntry{}, errDeviceNotFound
	}
	lower := strings.ToLower(want)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	if e, ok := m.entries[lower]; ok && !e.Removed {
		return e, nil
	}
	var found []kongproto.DeviceEntry
	for _, e := range m.entries {
		if e.Removed {
			continue
		}
		if strings.EqualFold(e.Name, want) || (len(lower) >= 8 && strings.HasPrefix(e.Key, lower)) {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 0:
		return kongproto.DeviceEntry{}, errDeviceNotFound
	case 1:
		return found[0], nil
	default:
		return kongproto.DeviceEntry{}, errDeviceAmbiguous
	}
}

// remove removes a device from the user's devices.
func (m *devicesModule) remove(device string) (kongproto.DeviceEntry, error) {
	target, err := m.resolve(device)
	if err != nil {
		return kongproto.DeviceEntry{}, err
	}
	if target.Key == m.self {
		return kongproto.DeviceEntry{}, errDeviceIsSelf
	}
	return m.change(target.Key, func(e *kongproto.DeviceEntry) {
		e.Removed = true
		e.AddedVia = ""
		e.StateAtMs = m.stampMs(e.StateAtMs)
		e.ChangedBy = m.self
	})
}

// rename gives a device of the user's devices a new name.
func (m *devicesModule) rename(device, name string) (kongproto.DeviceEntry, error) {
	name = kongproto.TruncateDeviceName(name)
	if name == "" {
		return kongproto.DeviceEntry{}, errors.New("a name is required")
	}
	target, err := m.resolve(device)
	if err != nil {
		return kongproto.DeviceEntry{}, err
	}
	return m.change(target.Key, func(e *kongproto.DeviceEntry) {
		e.Name = name
		e.InfoAtMs = m.stampMs(e.InfoAtMs)
	})
}

// devicesChanged tells the app and the other devices about entries that
// changed here, whether by a change made here or by a merge.
func (s *Server) devicesChanged(changed []kongproto.DeviceEntry, selfMembershipChanged bool) {
	list := s.devicesList().snapshot()
	s.mu.Lock()
	s.broadcastAllLocked(kongproto.DevicesChangedEvent, list)
	s.mu.Unlock()
	for _, e := range changed {
		if e.Removed && e.Key != list.Self {
			s.onDeviceRemoved(e.Key)
		}
	}
	if selfMembershipChanged && s.logger != nil {
		s.logger.Printf("devices: this device was removed from the user's devices or added back")
	}
	if s.transports.peerHub != nil {
		s.transports.peerHub.broadcastDevices(list.Devices, "")
	}
}

// onDeviceRemoved ends what a removed device has open here.
func (s *Server) onDeviceRemoved(key string) {
	if s.logger != nil {
		s.logger.Printf("devices: removed %s", shortDeviceKey(key))
	}
	s.disconnectDevice(key)
}

// disconnectDevice drops every client the device has open here.
func (s *Server) disconnectDevice(key string) {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return
	}
	type removed struct {
		cl     *clientState
		stream *eventsStream
	}
	var gone []removed
	s.mu.Lock()
	for _, cl := range s.clients {
		if principalDeviceKey(cl.Principal) == key {
			gone = append(gone, removed{cl: cl, stream: s.removeClientLocked(cl)})
		}
	}
	s.mu.Unlock()
	for _, r := range gone {
		s.releaseClient(r.cl, r.stream)
	}
}

// principalDeviceKey returns the device key behind a caller that arrived
// over a device link, or "".
func principalDeviceKey(p kongproto.Principal) string {
	return strings.ToLower(deviceLinkEndpointID(p))
}

func shortDeviceKey(key string) string {
	if len(key) > 12 {
		return key[:12]
	}
	return key
}

func devicesAPIError(err error) *kongproto.APIError {
	switch {
	case errors.Is(err, errDeviceNotFound):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, errDeviceAmbiguous), errors.Is(err, errDeviceIsSelf):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	default:
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
}

func (s *Server) registerDevicesMethods() {
	s.RegisterMethod(kongproto.DevicesListMethod, func(_ context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		return s.devicesList().snapshot(), nil
	})
	// The reply is the merged list, so the sender learns in the same round
	// trip what this device knew and it did not.
	s.RegisterMethod(kongproto.DevicesSyncMethod, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongproto.DevicesSyncInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid devices.sync input: "+err.Error())
		}
		list := s.devicesList()
		list.merge(in.Devices)
		return list.snapshot(), nil
	})
	s.RegisterMethod(kongproto.DevicesRemoveMethod, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongproto.DevicesRemoveInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid devices.remove input: "+err.Error())
		}
		list := s.devicesList()
		e, err := list.remove(in.Device)
		if err != nil {
			return nil, devicesAPIError(err)
		}
		return kongproto.DevicesChangeOutput{Device: e, List: list.snapshot()}, nil
	})
	s.RegisterMethod(kongproto.DevicesRenameMethod, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongproto.DevicesRenameInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid devices.rename input: "+err.Error())
		}
		list := s.devicesList()
		e, err := list.rename(in.Device, in.Name)
		if err != nil {
			return nil, devicesAPIError(err)
		}
		return kongproto.DevicesChangeOutput{Device: e, List: list.snapshot()}, nil
	})
}

// syncDevicesWithPeer exchanges lists with a device whose session just came
// up, so one that was off catches up in both directions.
func (h *peerHub) syncDevicesWithPeer(ctx context.Context, cli *kongrpc.Client) {
	if h == nil || h.server == nil || cli == nil {
		return
	}
	list := h.server.devicesList()
	var out kongproto.DevicesListOutput
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := cli.Call(callCtx, kongproto.DevicesSyncMethod, kongproto.DevicesSyncInput{Devices: list.snapshot().Devices}, &out); err != nil {
		return
	}
	list.merge(out.Devices)
}

// broadcastDevices sends the list to every device with a session up, except
// the one named by excludeKey. A device that merges something new sends it
// on in turn; merges converge, so the flood ends.
func (h *peerHub) broadcastDevices(devices []kongproto.DeviceEntry, excludeKey string) {
	if h == nil || h.server == nil {
		return
	}
	for _, tgt := range h.meshProfileSyncTargets(excludeKey) {
		go func(cli *kongrpc.Client) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var out kongproto.DevicesListOutput
			if err := cli.Call(ctx, kongproto.DevicesSyncMethod, kongproto.DevicesSyncInput{Devices: devices}, &out); err != nil {
				return
			}
			h.server.devicesList().merge(out.Devices)
		}(tgt.cli)
	}
}
