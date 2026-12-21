//go:build !ios && !android

package kongd

import (
	"context"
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
	// vouched holds the devices the user's iCloud or Tailscale account
	// showed since this server started, so one that was removed can be
	// added back without asking.
	vouched map[string]kongproto.DeviceEntry

	linkMu sync.Mutex
	link   *openJoinLink
	// sshLinks are the links made for computers reached over SSH, each
	// for the one device key its SSH session reported.
	sshLinks []*openJoinLink

	asks askBook
}

func newDevicesModule(owner *Server) *devicesModule {
	return &devicesModule{owner: owner, now: time.Now}
}

func (m *devicesModule) Name() string { return "devices" }

func (m *devicesModule) Register(s *Server) error {
	s.registerDevicesMethods()
	s.registerDevicesJoinMethods()
	s.registerDevicesAskMethods()
	return nil
}

func (m *devicesModule) Close() error { return nil }

// devicesList returns this server's devices list, creating it on first use
// so a Server built without the full module list still works. Every request
// over a link reads it, so it takes no server lock.
func (s *Server) devicesList() *devicesModule {
	s.yourDevices.once.Do(func() { s.yourDevices.list = newDevicesModule(s) })
	return s.yourDevices.list
}

// yourDevicesSlot holds the devices list a server creates on first use.
type yourDevicesSlot struct {
	once sync.Once
	list *devicesModule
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
	return kongproto.DeviceKeyFromSecretHex(row.IrohSecretHex)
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
	// user's devices removed it. Its own entry carries no change time, so
	// the entry of the device that added it, by account, by asking, or by
	// a link, wins everywhere and tells how it came in.
	if _, ok := m.entries[m.self]; !ok {
		m.owner.mu.Lock()
		label := m.owner.currentHostLabelLocked()
		m.owner.mu.Unlock()
		e := kongproto.DeviceEntry{
			Key: m.self, Name: label, Kind: selfDeviceKind(), InfoAtMs: m.stampMs(0),
			AddedVia: kongproto.DeviceAddedSelf, ChangedBy: m.self,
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

// selfRemoved reports whether another one of the user's devices removed
// this device.
func (m *devicesModule) selfRemoved() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	return m.removedLocked()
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
	// A rename is a name that replaces another one. A device that joins or
	// comes back brings its own name and leaves the name the user gave its
	// saved computer alone.
	var renamed []kongproto.DeviceEntry
	for _, e := range changed {
		if prev, ok := m.entries[e.Key]; ok && prev.Name != "" && e.Name != "" && prev.Name != e.Name && !e.Removed && e.Key != m.self {
			renamed = append(renamed, e)
		}
		m.entries[e.Key] = e
	}
	m.persistLocked(changed)
	nowRemoved := m.removedLocked()
	m.mu.Unlock()
	if len(changed) > 0 {
		m.owner.devicesChanged(changed, wasRemoved != nowRemoved)
		m.owner.relabelDevices(renamed)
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

// member returns the entry of key when it is one of the user's devices and
// this device has not been removed from them.
func (m *devicesModule) member(key string) (kongproto.DeviceEntry, bool) {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return kongproto.DeviceEntry{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	if m.removedLocked() {
		return kongproto.DeviceEntry{}, false
	}
	e, ok := m.entries[key]
	if !ok || e.Removed {
		return kongproto.DeviceEntry{}, false
	}
	return e, true
}

// removedEntry returns key's entry when the list holds it as removed.
func (m *devicesModule) removedEntry(key string) (kongproto.DeviceEntry, bool) {
	key = strings.ToLower(strings.TrimSpace(key))
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	e, ok := m.entries[key]
	if !ok || !e.Removed {
		return kongproto.DeviceEntry{}, false
	}
	return e, true
}

// known reports whether key has an entry in the list, removed or not.
func (m *devicesModule) known(key string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	_, ok := m.entries[key]
	return ok
}

// listed reports whether key is in the list and not removed, whether or
// not this device itself was removed. A removed device keeps trying the
// devices it knew, so it learns when one of them adds it back.
func (m *devicesModule) listed(key string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureLoadedLocked()
	e, ok := m.entries[key]
	return ok && !e.Removed
}

// accountAddedAtMs is the change time of a device added because its account
// proves it is the user's (iCloud, Tailscale) or carried over by the
// upgrade. It is older than any change a person makes, so such an add never
// overrides a removal and is repeated harmlessly on every sync.
const accountAddedAtMs = 1

// addByAccount adds a device its account vouches for, unless it is in the
// list already, removed included.
func (m *devicesModule) addByAccount(key, name, kind, via string) {
	key = strings.ToLower(strings.TrimSpace(key))
	if !kongproto.IsIrohEndpointID(key) {
		return
	}
	m.mu.Lock()
	m.ensureLoadedLocked()
	_, known := m.entries[key]
	self := m.self
	if key != self {
		if m.vouched == nil {
			m.vouched = make(map[string]kongproto.DeviceEntry)
		}
		m.vouched[key] = kongproto.DeviceEntry{Key: key, Name: name, Kind: kind, AddedVia: via}
	}
	m.mu.Unlock()
	if known || key == self {
		return
	}
	m.merge([]kongproto.DeviceEntry{{
		Key: key, Name: kongproto.TruncateDeviceName(name), Kind: kind, InfoAtMs: accountAddedAtMs,
		AddedVia: via, StateAtMs: accountAddedAtMs, ChangedBy: self,
	}})
}

// errNotVouched is returned when a device asked to be added back is not one
// the user's account shows.
var errNotVouched = errors.New("Your iCloud or Tailscale account doesn't show this device. Add it under Nearby, or open a link from Add Device on it.")

// addBack adds a device the user's account vouches for, removed or not.
func (m *devicesModule) addBack(device string) (kongproto.DeviceEntry, error) {
	key := strings.ToLower(strings.TrimSpace(device))
	m.mu.Lock()
	v, ok := m.vouched[key]
	m.mu.Unlock()
	if !ok {
		return kongproto.DeviceEntry{}, errNotVouched
	}
	return m.add(v.Key, v.Name, v.Kind, v.AddedVia), nil
}

// isVouched reports whether the user's account showed the device.
func (m *devicesModule) isVouched(key string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.vouched[key]
	return ok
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
	s.retireRemovedDeviceNames(list)
	removed := 0
	for _, e := range changed {
		if e.Removed && e.Key != list.Self {
			removed++
			s.onDeviceRemoved(e.Key)
		}
	}
	if selfMembershipChanged {
		if _, member := s.devicesList().member(list.Self); !member {
			// This device was removed: it refuses every other device now.
			if s.logger != nil {
				s.logger.Printf("devices: this device was removed from the user's devices")
			}
			s.disconnectDevice("")
		} else {
			if s.logger != nil {
				s.logger.Printf("devices: this device was added back to the user's devices")
			}
		}
	}
	hub := s.transports.peerHub
	if hub == nil {
		return
	}
	// Sessions run to the devices in the list: start the new ones, end the
	// removed ones, and retry the ones that refused this device. A removed
	// device hears of its removal before its session ends.
	sent := hub.broadcastDevices(list.Devices)
	if removed == 0 {
		hub.Reconcile()
		return
	}
	go func() {
		select {
		case <-sent:
		case <-time.After(removedNoticeWait):
		}
		hub.Reconcile()
	}()
}

// retireRemovedDeviceNames tells the saved computers which devices were
// removed, so a removed device gives its name up to one still in the list
// (hosts_labels.go).
func (s *Server) retireRemovedDeviceNames(list kongproto.DevicesListOutput) {
	if s == nil || s.transports.hosts == nil {
		return
	}
	var keys []string
	for _, e := range list.Devices {
		if e.Removed && e.Key != list.Self {
			keys = append(keys, e.Key)
		}
	}
	if ok, out := s.transports.hosts.setRetired(keys); ok {
		s.broadcastHostsChanged(out)
	}
}

// relabelDevices carries renamed devices' names onto the computers this
// device keeps records for.
func (s *Server) relabelDevices(renamed []kongproto.DeviceEntry) {
	if s == nil || len(renamed) == 0 || s.transports.hosts == nil {
		return
	}
	var last kongproto.HostsListOutput
	relabeled := false
	for _, e := range renamed {
		if ok, out := s.transports.hosts.relabelDevice(e.Key, e.Name); ok {
			last, relabeled = out, true
		}
	}
	if relabeled {
		s.broadcastHostsChanged(last)
	}
}

// renameFromHostRecord renames a device of the user's devices when the user
// gives its saved computer a new name, so the list and every device agree.
func (s *Server) renameFromHostRecord(rec kongproto.HostRecord) {
	key := recordDeviceKey(rec)
	// The list keeps the name itself, never the suffix that tells two
	// computers of the same name apart here.
	label := labelBase(rec)
	if key == "" || label == "" || peerSourceForHostRecord(rec) == "ssh" {
		return
	}
	list := s.devicesList()
	if key == list.snapshot().Self {
		return
	}
	e, err := list.resolve(key)
	if err != nil || e.Name == kongproto.TruncateDeviceName(label) {
		return
	}
	if _, err := list.rename(key, label); err != nil && s.logger != nil {
		s.logger.Printf("devices: rename %s: %v", shortDeviceKey(key), err)
	}
}

// removedNoticeWait bounds how long a removed device's session stays up so
// it can hear of its removal; within 5 s every device refuses it.
const removedNoticeWait = 3 * time.Second

// onDeviceRemoved ends what a removed device has open here.
func (s *Server) onDeviceRemoved(key string) {
	if s.logger != nil {
		s.logger.Printf("devices: removed %s", shortDeviceKey(key))
	}
	s.disconnectDevice(key)
	if s.remoteHost != nil {
		s.remoteHost.RevokeDevice(key)
	}
}

// disconnectDevice drops every client the device has open here, or every
// client of any other device when key is empty.
func (s *Server) disconnectDevice(key string) {
	key = strings.ToLower(strings.TrimSpace(key))
	type removed struct {
		cl     *clientState
		stream *eventsStream
	}
	var gone []removed
	s.mu.Lock()
	for _, cl := range s.clients {
		if k := principalDeviceKey(cl.Principal); k != "" && (key == "" || k == key) {
			gone = append(gone, removed{cl: cl, stream: s.removeClientLocked(cl)})
		}
	}
	s.mu.Unlock()
	for _, r := range gone {
		s.releaseClient(r.cl, r.stream)
	}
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
	// The reply is the merged list and this device's cards, so the sender
	// learns in the same round trip what this device knew and it did not.
	s.RegisterMethod(kongproto.DevicesSyncMethod, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongproto.DevicesSyncInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid devices.sync input: "+err.Error())
		}
		list := s.devicesList()
		list.merge(in.Devices)
		s.keepListedCards(in.Cards)
		return kongproto.DevicesSyncOutput{DevicesListOutput: list.snapshot(), Cards: s.deviceCards()}, nil
	})
	s.RegisterMethod(kongproto.DevicesAddMethod, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongproto.DevicesAddInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid devices.add input: "+err.Error())
		}
		list := s.devicesList()
		e, err := list.addBack(in.Device)
		if err != nil {
			return nil, devicesAPIError(err)
		}
		return kongproto.DevicesChangeOutput{Device: e, List: list.snapshot()}, nil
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
	var out kongproto.DevicesSyncOutput
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	in := kongproto.DevicesSyncInput{Devices: list.snapshot().Devices, Cards: h.server.deviceCards()}
	if err := cli.Call(callCtx, kongproto.DevicesSyncMethod, in, &out); err != nil {
		return
	}
	list.merge(out.Devices)
	h.server.keepListedCards(out.Cards)
}

// broadcastDevices sends the list, with this device's cards, to every
// device with a session up. A device that merges something new sends it on
// in turn; merges converge, so the flood ends. The returned channel closes
// when every send has finished.
func (h *peerHub) broadcastDevices(devices []kongproto.DeviceEntry) <-chan struct{} {
	done := make(chan struct{})
	if h == nil || h.server == nil {
		close(done)
		return done
	}
	in := kongproto.DevicesSyncInput{Devices: devices, Cards: h.server.deviceCards()}
	var wg sync.WaitGroup
	defer func() {
		go func() {
			wg.Wait()
			close(done)
		}()
	}()
	for _, tgt := range h.meshProfileSyncTargets("") {
		wg.Add(1)
		go func(cli *kongrpc.Client) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var out kongproto.DevicesSyncOutput
			if err := cli.Call(ctx, kongproto.DevicesSyncMethod, in, &out); err != nil {
				return
			}
			h.server.devicesList().merge(out.Devices)
			h.server.keepListedCards(out.Cards)
		}(tgt.cli)
	}
	return done
}
