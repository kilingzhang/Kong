package kongd

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/applecloud"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type inMemoryMeshZone struct {
	mu       sync.Mutex
	byScope  map[string]map[string]applecloud.CloudNodeEntry
	watchers map[*inMemoryMeshClient]chan string
}

func newInMemoryMeshZone() *inMemoryMeshZone {
	return &inMemoryMeshZone{
		byScope:  make(map[string]map[string]applecloud.CloudNodeEntry),
		watchers: make(map[*inMemoryMeshClient]chan string),
	}
}

func (z *inMemoryMeshZone) notifyAll() {
	z.mu.Lock()
	defer z.mu.Unlock()
	for _, ch := range z.watchers {
		select {
		case ch <- "icloud-ck-change":
		default:
		}
	}
}

type inMemoryMeshClient struct {
	zone   *inMemoryMeshZone
	mu     sync.Mutex
	status applecloud.AccountStatus
}

func (z *inMemoryMeshZone) client(scope string) *inMemoryMeshClient {
	return &inMemoryMeshClient{
		zone: z,
		status: applecloud.AccountStatus{
			State:        "available",
			ContainerID:  "iCloud.app.kong",
			AccountScope: scope,
		},
	}
}

func (c *inMemoryMeshClient) setStatus(st applecloud.AccountStatus) {
	c.mu.Lock()
	c.status = st
	c.mu.Unlock()
	c.zone.notifyAll()
}

func (c *inMemoryMeshClient) Status(context.Context) (applecloud.AccountStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status, nil
}

func (c *inMemoryMeshClient) PutNodeCard(_ context.Context, entry applecloud.CloudNodeEntry) error {
	c.mu.Lock()
	st := c.status
	c.mu.Unlock()
	if st.State != "available" || strings.TrimSpace(st.AccountScope) == "" {
		return nil
	}
	c.zone.mu.Lock()
	tbl := c.zone.byScope[st.AccountScope]
	if tbl == nil {
		tbl = make(map[string]applecloud.CloudNodeEntry)
		c.zone.byScope[st.AccountScope] = tbl
	}
	tbl[entry.HostID] = entry
	c.zone.mu.Unlock()
	c.zone.notifyAll()
	return nil
}

func (c *inMemoryMeshClient) DeleteNodeCard(_ context.Context, hostID string) error {
	c.mu.Lock()
	st := c.status
	c.mu.Unlock()
	c.zone.mu.Lock()
	if tbl := c.zone.byScope[st.AccountScope]; tbl != nil {
		delete(tbl, hostID)
	}
	c.zone.mu.Unlock()
	c.zone.notifyAll()
	return nil
}

func (c *inMemoryMeshClient) FetchNodeCards(_ context.Context, excludeHostID string, _ bool) ([]applecloud.CloudNodeEntry, error) {
	c.mu.Lock()
	st := c.status
	c.mu.Unlock()
	if st.State != "available" || strings.TrimSpace(st.AccountScope) == "" {
		return nil, nil
	}
	c.zone.mu.Lock()
	defer c.zone.mu.Unlock()
	tbl := c.zone.byScope[st.AccountScope]
	var out []applecloud.CloudNodeEntry
	for hid, rec := range tbl {
		if excludeHostID != "" && strings.EqualFold(hid, excludeHostID) {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func (c *inMemoryMeshClient) WatchNetwork(ctx context.Context) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		ch := make(chan string, 8)
		c.zone.mu.Lock()
		c.zone.watchers[c] = ch
		c.zone.mu.Unlock()
		defer func() {
			c.zone.mu.Lock()
			delete(c.zone.watchers, c)
			c.zone.mu.Unlock()
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case sig := <-ch:
				if !yield(sig, nil) {
					return
				}
			}
		}
	}
}

// Two computers on one Apple Account become each other's devices by
// themselves, and leaving the account keeps them.
func TestMeshRegistryAutoMeshTwoServersAccountSwitchAndSignOut(t *testing.T) {
	zone := newInMemoryMeshZone()
	clientA := zone.client("apple-acct-1")
	clientB := zone.client("apple-acct-1")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Spin up Server A and Server B sharing the same Apple ID CloudKit zone.
	srvA, err := NewServer(daemonctl.Config{
		StateDir:                t.TempDir(),
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer A: %v", err)
	}
	srvA.meshSync.meshBackend = clientA
	srvA.mu.Lock()
	srvA.settings.Hostname = "mac-studio"
	srvA.mu.Unlock()

	srvB, err := NewServer(daemonctl.Config{
		StateDir:                t.TempDir(),
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer B: %v", err)
	}
	srvB.meshSync.meshBackend = clientB
	srvB.mu.Lock()
	srvB.settings.Hostname = "macbook-pro"
	srvB.mu.Unlock()

	runCtxA, stopA := context.WithCancel(ctx)
	doneA := make(chan error, 1)
	go func() { doneA <- srvA.Run(runCtxA) }()
	defer func() {
		stopA()
		<-doneA
	}()

	runCtxB, stopB := context.WithCancel(ctx)
	doneB := make(chan error, 1)
	go func() { doneB <- srvB.Run(runCtxB) }()
	defer func() {
		stopB()
		<-doneB
	}()

	cliA, _ := waitConnectLocal(t, ctx, srvA.cfg.StateDir, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)

	cliB, _ := waitConnectLocal(t, ctx, srvB.cfg.StateDir, srvB.cfg.Endpoint)
	defer cliB.Close(ctx)

	// Add a static SSH host on A to verify sign-out only purges source='icloud' peers.
	if _, err := cliA.PutHost(ctx, kongproto.HostRecord{
		Label:     "linux-dev",
		Endpoints: []string{"ssh://dev@10.0.0.99:22"},
		Disabled:  true,
	}); err != nil {
		t.Fatalf("seed ssh host on A: %v", err)
	}

	// Wait for both servers to auto-publish their NodeCards, auto-upsert each other into peer_nodes,
	// and establish a live PeerHub connection without any manual pairing or UI import!
	deadline := time.Now().Add(8 * time.Second)
	var onlineOnA bool
	for time.Now().Before(deadline) {
		var meshOut kongrpc.MeshNodesListOutput
		if err := cliA.Call(ctx, "mesh.nodes.list", nil, &meshOut); err == nil {
			for _, n := range meshOut.Nodes {
				if n.HostID == srvB.hostID && n.Online {
					onlineOnA = true
					break
				}
			}
		}
		if onlineOnA {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !onlineOnA {
		t.Fatalf("expected Server A to auto-discover and connect to Server B via KongMeshZone")
	}

	// Each server added the other to the user's devices by the account. (The
	// entry may since carry the other device's own stamp: once linked, the
	// two lists merge.)
	for _, pair := range []struct{ on, of *Server }{{srvA, srvB}, {srvB, srvA}} {
		if _, member := pair.on.devicesList().member(pair.of.selfDeviceKey()); !member {
			t.Fatalf("%s does not hold %s", pair.on.hostID, pair.of.hostID)
		}
	}

	// Verify kong.db peer_nodes on Server A has source='icloud' with canonical NodeCard JSON.
	rowsA, err := srvA.db.ListPeerNodes()
	if err != nil {
		t.Fatalf("ListPeerNodes A: %v", err)
	}
	var icloudRowFound bool
	for _, row := range rowsA {
		if row.HostID == srvB.hostID {
			icloudRowFound = true
			if row.Source != "icloud" {
				t.Fatalf("unexpected icloud peer row: %+v", row)
			}
			var saved hostRecordEnvelopeForTest
			if err := json.Unmarshal([]byte(row.NodeCardJSON), &saved); err != nil || saved.Card == nil || saved.Card.HostID != srvB.hostID {
				t.Fatalf("expected canonical NodeCard inside peer_nodes.node_card_json, got %s (err=%v)", row.NodeCardJSON, err)
			}
		}
	}
	if !icloudRowFound {
		t.Fatalf("missing Server B row in Server A peer_nodes: %+v", rowsA)
	}

	// Switching A to another Apple Account publishes A's card in the new
	// account's zone and follows that zone's records (the linux-dev SSH host
	// stays), but the devices the old account added stay in the list:
	// joining was their check.
	clientA.setStatus(applecloud.AccountStatus{
		State:        "available",
		ContainerID:  "iCloud.app.kong",
		AccountScope: "apple-acct-2",
	})
	syncWithICloud(t, srvA)
	zone.mu.Lock()
	_, publishedInNewZone := zone.byScope["apple-acct-2"][srvA.hostID]
	zone.mu.Unlock()
	if !publishedInNewZone {
		t.Fatal("A's card was not published in the new account's zone")
	}
	hostsAfterSwitch, err := cliA.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts after switch: %v", err)
	}
	// B, still one of the user's devices, may have sent its own card since.
	var keptSSH bool
	for _, host := range hostsAfterSwitch.Hosts {
		keptSSH = keptSSH || host.Label == "linux-dev"
		if peerSourceForHostRecord(host) == "icloud" {
			t.Fatalf("a computer of the old account's zone is still listed from there: %+v", host)
		}
	}
	if !keptSSH {
		t.Fatalf("switching the Apple Account removed the SSH host: %+v", hostsAfterSwitch.Hosts)
	}
	if _, member := srvA.devicesList().member(srvB.selfDeviceKey()); !member {
		t.Fatal("switching the Apple Account removed a device from the list")
	}

	// Signing out of iCloud keeps the list too.
	clientA.setStatus(applecloud.AccountStatus{
		State:       "signed_out",
		ContainerID: "iCloud.app.kong",
	})
	syncWithICloud(t, srvA)
	if _, member := srvA.devicesList().member(srvB.selfDeviceKey()); !member {
		t.Fatal("signing out of iCloud removed a device from the list")
	}
}

// syncWithICloud has the server look at iCloud and waits until it has.
func syncWithICloud(t *testing.T, srv *Server) {
	t.Helper()
	reg := srv.meshSync.meshRegistrar
	reg.wakeNow()
	waitCond(t, 5*time.Second, "the registrar takes the call", func() bool { return len(reg.wake) == 0 })
	// It takes up nothing else before it is done with iCloud.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := reg.publishNow(ctx); err != nil {
		t.Fatalf("the registrar did not finish: %v", err)
	}
}

// stuckICloud never answers what the devices of the account are.
type stuckICloud struct {
	*inMemoryMeshClient
	asked chan struct{}
}

func (c stuckICloud) FetchNodeCards(ctx context.Context, _ string, _ bool) ([]applecloud.CloudNodeEntry, error) {
	select {
	case c.asked <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// Trying a computer again first waited up to 5 s for iCloud, and a phone that
// came back held a request open for up to 25 s.
func TestNothingWaitsForICloud(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cloud := stuckICloud{inMemoryMeshClient: newInMemoryMeshZone().client("apple-acct-1"), asked: make(chan struct{}, 1)}
	srv.meshSync.meshBackend = cloud
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- srv.Run(runCtx) }()
	defer func() {
		stop()
		<-done
	}()
	cli, _ := waitConnectLocal(t, ctx, srv.cfg.StateDir, srv.cfg.Endpoint)
	defer cli.Close(ctx)
	select {
	case <-cloud.asked:
	case <-ctx.Done():
		t.Fatal("the server never asked iCloud")
	}
	for method, in := range map[string]any{
		"mesh.peers.reconcile":   kongrpc.MeshPeersReconcileInput{Retry: true},
		"management.icloud.sync": nil,
	} {
		begin := time.Now()
		if err := cli.Call(ctx, method, in, nil); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if took := time.Since(begin); took > 2*time.Second {
			t.Errorf("%s took %v while iCloud did not answer", method, took)
		}
	}
}

type hostRecordEnvelopeForTest struct {
	Card *kongproto.NodeCard `json:"card"`
}

func TestShouldDisableRealAppleCloudIsolationGuards(t *testing.T) {
	if !shouldDisableRealAppleCloudFor(true, false, "/Users/dev/Library/Application Support/Kong") {
		t.Fatal("expected test binary to disable real AppleCloud")
	}
	if !shouldDisableRealAppleCloudFor(false, true, "/Users/dev/Library/Application Support/Kong") {
		t.Fatal("expected ExitEmpty server to disable real AppleCloud")
	}
	if !shouldDisableRealAppleCloudFor(false, false, "/tmp/kong-e2e-isolated") {
		t.Fatal("expected isolated /tmp state dir to disable real AppleCloud")
	}
}

func TestIsSupersededSelfNodeCard(t *testing.T) {
	selfCard := kongproto.NodeCard{
		HostID:      "hostid:b0b0b0b0c1c1c1c1d2d2d2d2e3e3e3e3",
		Label:       "kong-lab-pc-01",
		Platform:    "macos",
		MachineSlot: "slot:11112222333344445555666677778888",
		Capabilities: kongproto.NodeCapabilities{
			OS:       "darwin",
			Hostname: "LAB-PC-01.local",
		},
		Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{
				EndpointID:  "cfdcf1fc15325baa6835637335fee7321a4e178227e50e557e5b147211b9576c",
				DirectAddrs: []string{"10.0.0.231:51820"},
			},
		},
		UpdatedAtMs: 2000,
	}

	// Exact same HostID must never be flagged as a superseded duplicate.
	if kongproto.IsSupersededSelfNodeCard(selfCard, selfCard, 1000) {
		t.Fatal("exact self HostID must not be flagged as superseded")
	}

	// An older record of an earlier installation: same private address and
	// port, same hostname, another key.
	staleLegacy := kongproto.NodeCard{
		HostID:   "hostid:0bd1e200e3f765593b7aaeae1df41dee",
		Label:    "kong-lab-pc-01",
		Platform: "macos",
		Capabilities: kongproto.NodeCapabilities{
			OS:       "darwin",
			Hostname: "LAB-PC-01.local",
		},
		Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{
				EndpointID:  strings.Repeat("92", 32),
				DirectAddrs: []string{"10.0.0.231:51820"},
			},
		},
		UpdatedAtMs: 1500,
	}
	if !kongproto.IsSupersededSelfNodeCard(selfCard, staleLegacy, 1500) {
		t.Fatal("expected an older self record with the same address and hostname to be detected")
	}

	// Stale self record on a different network, matched by MachineSlot.
	staleSlot := kongproto.NodeCard{
		HostID:      "hostid:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Label:       "renamed-host",
		Platform:    "macos",
		MachineSlot: "slot:11112222333344445555666677778888",
		UpdatedAtMs: 1500,
	}
	if !kongproto.IsSupersededSelfNodeCard(selfCard, staleSlot, 1500) {
		t.Fatal("expected older record with matching MachineSlot to be detected")
	}
	if kongproto.IsSupersededSelfNodeCard(selfCard, staleSlot, 2500) {
		t.Fatal("newer record with matching MachineSlot must not be treated as superseded")
	}

	// The same device key is always this device, whatever its age.
	sameKey := staleLegacy
	sameKey.Channels.P2P = kongproto.P2PChannelInfo{EndpointID: selfCard.Channels.P2P.EndpointID}
	sameKey.UpdatedAtMs = 3000
	if !kongproto.IsSupersededSelfNodeCard(selfCard, sameKey, 3000) {
		t.Fatal("expected a matching device key to be detected as superseded self")
	}

	// Another installation on the same machine (same address, its own port)
	// is a live device, not an old record of this one.
	sideBySide := staleLegacy
	sideBySide.Channels.P2P.DirectAddrs = []string{"10.0.0.231:50311"}
	if kongproto.IsSupersededSelfNodeCard(selfCard, sideBySide, 1500) {
		t.Fatal("another installation on the same machine must not be treated as superseded self")
	}

	// Different machine sharing the same private LAN IP on another network must NOT match.
	otherMacSameIP := staleLegacy
	otherMacSameIP.Label = "kong-mac-mini"
	otherMacSameIP.Capabilities.Hostname = "mac-mini.local"
	if kongproto.IsSupersededSelfNodeCard(selfCard, otherMacSameIP, 1500) {
		t.Fatal("different hostname on same RFC1918 IP must not be treated as superseded self")
	}

	// Loopback addresses must never count as the same machine.
	loopbackSelf := selfCard
	loopbackSelf.Channels.P2P.DirectAddrs = []string{"127.0.0.1:51820"}
	loopbackPeer := staleLegacy
	loopbackPeer.Channels.P2P.DirectAddrs = []string{"127.0.0.1:51820"}
	if kongproto.IsSupersededSelfNodeCard(loopbackSelf, loopbackPeer, 1500) {
		t.Fatal("loopback addresses must not match as superseded self")
	}
}

func TestMeshRegistryPrunesSupersededSelfRecordAndRemovalSticks(t *testing.T) {
	zone := newInMemoryMeshZone()
	clientA := zone.client("apple-acct-1")
	clientB := zone.client("apple-acct-1")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Seed an older superseded record for Server A (same MachineSlot, different HostID/TLSFP)
	// and an unreachable offline zombie peer before Server A starts.
	const (
		slotA         = "slot:aaaa1111bbbb2222cccc3333dddd4444"
		slotB         = "slot:eeee5555ffff66660000111122223333"
		staleSelfID   = "hostid:0bd1e200e3f765593b7aaeae1df41dee"
		offlinePeerID = "hostid:deadbeef000011112222333344445555"
	)
	staleSelfCard := kongproto.NodeCard{
		HostID:      staleSelfID,
		Label:       "kong-lab-pc-01",
		Platform:    "macos",
		MachineSlot: slotA,
		UpdatedAtMs: time.Now().Add(-10 * time.Minute).UnixMilli(),
	}
	staleSelfBytes, _ := json.Marshal(staleSelfCard)
	_ = clientA.PutNodeCard(ctx, applecloud.CloudNodeEntry{
		HostID:       staleSelfID,
		NodeCardJSON: string(staleSelfBytes),
		UpdatedAtMs:  staleSelfCard.UpdatedAtMs,
	})

	offlinePeerCard := kongproto.NodeCard{
		HostID:      offlinePeerID,
		Label:       "retired-mac",
		Platform:    "macos",
		MachineSlot: "slot:99998888777766665555444433332222",
		Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{EndpointID: strings.Repeat("de", 32)},
		},
		UpdatedAtMs: time.Now().Add(-5 * time.Minute).UnixMilli(),
	}
	offlinePeerBytes, _ := json.Marshal(offlinePeerCard)
	_ = clientA.PutNodeCard(ctx, applecloud.CloudNodeEntry{
		HostID:       offlinePeerID,
		NodeCardJSON: string(offlinePeerBytes),
		UpdatedAtMs:  offlinePeerCard.UpdatedAtMs,
	})

	srvA, err := NewServer(daemonctl.Config{
		StateDir:                t.TempDir(),
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
		MachineSlot:             slotA,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer A: %v", err)
	}
	srvA.meshSync.meshBackend = clientA
	srvA.mu.Lock()
	srvA.settings.Hostname = "kong-lab-pc-01"
	srvA.mu.Unlock()

	srvB, err := NewServer(daemonctl.Config{
		StateDir:                t.TempDir(),
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
		MachineSlot:             slotB,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer B: %v", err)
	}
	srvB.meshSync.meshBackend = clientB
	srvB.mu.Lock()
	srvB.settings.Hostname = "macbook-pro"
	srvB.mu.Unlock()

	runCtxA, stopA := context.WithCancel(ctx)
	doneA := make(chan error, 1)
	go func() { doneA <- srvA.Run(runCtxA) }()
	defer func() {
		stopA()
		<-doneA
	}()

	runCtxB, stopB := context.WithCancel(ctx)
	doneB := make(chan error, 1)
	go func() { doneB <- srvB.Run(runCtxB) }()
	defer func() {
		stopB()
		<-doneB
	}()

	cliA, _ := waitConnectLocal(t, ctx, srvA.cfg.StateDir, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)

	// Wait until Server A connects online to Server B and has pruned staleSelfID from CloudKit.
	deadline := time.Now().Add(8 * time.Second)
	var bOnline bool
	for time.Now().Before(deadline) {
		var meshOut kongrpc.MeshNodesListOutput
		if err := cliA.Call(ctx, "mesh.nodes.list", nil, &meshOut); err == nil {
			for _, n := range meshOut.Nodes {
				if n.HostID == srvB.hostID && n.Online {
					bOnline = true
					break
				}
			}
		}
		if bOnline {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !bOnline {
		t.Fatal("expected Server A to connect online to Server B")
	}
	syncWithICloud(t, srvA)

	// Verify staleSelfID was never added to Server A's hosts and was deleted from CloudKit.
	hostsA, err := cliA.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts A: %v", err)
	}
	var recB, recOffline *kongproto.HostRecord
	for i := range hostsA.Hosts {
		h := &hostsA.Hosts[i]
		if h.HostID == staleSelfID {
			t.Fatalf("expected superseded self record %s to be pruned, got hosts=%+v", staleSelfID, hostsA.Hosts)
		}
		if h.HostID == srvB.hostID {
			recB = h
		}
		if h.HostID == offlinePeerID {
			recOffline = h
		}
	}
	if recB == nil || recOffline == nil {
		t.Fatalf("expected both live srvB and offlinePeerID in hosts, got %+v", hostsA.Hosts)
	}
	zone.mu.Lock()
	_, staleStillInCloud := zone.byScope["apple-acct-1"][staleSelfID]
	zone.mu.Unlock()
	if staleStillInCloud {
		t.Fatalf("expected superseded self record %s to be deleted from CloudKit zone", staleSelfID)
	}

	// 1. Removing srvB from the devices sticks: the next iCloud sync does not
	// add it again, and its live CloudKit record stays for other devices.
	if _, err := cliA.DevicesRemove(ctx, srvB.selfDeviceKey()); err != nil {
		t.Fatalf("DevicesRemove srvB: %v", err)
	}
	syncWithICloud(t, srvA)
	if _, member := srvA.devicesList().member(srvB.selfDeviceKey()); member {
		t.Fatal("the iCloud sync added a removed device again")
	}
	zone.mu.Lock()
	_, srvBStillInCloud := zone.byScope["apple-acct-1"][srvB.hostID]
	zone.mu.Unlock()
	if !srvBStillInCloud {
		t.Fatalf("expected removing %s to keep its live CloudKit record", srvB.hostID)
	}
	// Adding it on purpose brings it back.
	srvA.devicesList().add(srvB.selfDeviceKey(), recB.Label, "macos", kongproto.DeviceAddedNearby)
	if _, member := srvA.devicesList().member(srvB.selfDeviceKey()); !member {
		t.Fatal("adding a removed device on purpose did not bring it back")
	}

	// 2. Removing the OFFLINE/stale iCloud peer from the devices and then its
	// record keeps it out and deletes its CloudKit record. The list decides
	// who is a device (docs/specs/devices.md 2.4): removing only the record of
	// a device still in the list lets the next list sync bring its card back.
	if _, err := cliA.DevicesRemove(ctx, kongproto.NodeCardFromHostRecord(*recOffline).DeviceKey()); err != nil {
		t.Fatalf("DevicesRemove offline peer: %v", err)
	}
	if _, err := cliA.RemoveHost(ctx, recOffline.ID, ""); err != nil {
		t.Fatalf("RemoveHost offline peer: %v", err)
	}
	deleteDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deleteDeadline) {
		zone.mu.Lock()
		_, stillThere := zone.byScope["apple-acct-1"][offlinePeerID]
		zone.mu.Unlock()
		if !stillThere {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	zone.mu.Lock()
	_, offlineStillInCloud := zone.byScope["apple-acct-1"][offlinePeerID]
	zone.mu.Unlock()
	if offlineStillInCloud {
		t.Fatalf("expected removing offline iCloud peer %s to delete its stale CloudKit record", offlinePeerID)
	}
	syncWithICloud(t, srvA)
	hostsFinal, err := cliA.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts final: %v", err)
	}
	for _, h := range hostsFinal.Hosts {
		if h.HostID == offlinePeerID {
			t.Fatalf("expected removed offline iCloud peer %s not to reappear after syncNow", offlinePeerID)
		}
	}
}

// The upgrade from the legacy ubiquity scope to the CloudKit scope of the
// same Apple Account is no account switch: the account's devices and their
// records stay.
func TestLegacyUbiquityAccountScopeKeepsTheAccountsDevices(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	zone := newInMemoryMeshZone()
	clientA := zone.client("legacy-ubiq-1")
	srvA, err := NewServer(daemonctl.Config{
		StateDir:                t.TempDir(),
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer A: %v", err)
	}
	srvA.meshSync.meshBackend = clientA
	runCtxA, stopA := context.WithCancel(ctx)
	doneA := make(chan error, 1)
	go func() { doneA <- srvA.Run(runCtxA) }()
	defer func() {
		stopA()
		<-doneA
	}()

	cliA, _ := waitConnectLocal(t, ctx, srvA.cfg.StateDir, srvA.cfg.Endpoint)
	defer cliA.Close(ctx)

	// The same account's registry lists a peer under either scope.
	peerKey := strings.Repeat("aa", 32)
	peerCard, err := json.Marshal(kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   "hostid:peer-remote",
		Label:    "kong-dev-remote",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: peerKey}},
	}.Normalized())
	if err != nil {
		t.Fatal(err)
	}
	zone.mu.Lock()
	for _, scope := range []string{"legacy-ubiq-1", "ck-acct-1"} {
		if zone.byScope[scope] == nil {
			zone.byScope[scope] = make(map[string]applecloud.CloudNodeEntry)
		}
		zone.byScope[scope]["hostid:peer-remote"] = applecloud.CloudNodeEntry{HostID: "hostid:peer-remote", NodeCardJSON: string(peerCard)}
	}
	zone.mu.Unlock()
	syncWithICloud(t, srvA)
	if _, member := srvA.devicesList().member(peerKey); !member {
		t.Fatal("the account's device was not added")
	}

	// Simulate upgrade to CloudKit user-record scope for the same Apple Account.
	clientA.setStatus(applecloud.AccountStatus{
		State:              "available",
		ContainerID:        "iCloud.app.kong",
		AccountScope:       "ck-acct-1",
		LegacyAccountScope: "legacy-ubiq-1",
	})
	syncWithICloud(t, srvA)
	if _, member := srvA.devicesList().member(peerKey); !member {
		t.Fatal("the scope upgrade removed the account's device")
	}
	if hostRecordFor(srvA, "hostid:peer-remote") == "" {
		t.Fatal("the scope upgrade dropped the account's device record")
	}
}
