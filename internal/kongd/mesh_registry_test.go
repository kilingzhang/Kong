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

	// Verify kong.db peer_nodes on Server A has source='icloud' with canonical NodeCard JSON.
	rowsA, err := srvA.db.ListPeerNodes()
	if err != nil {
		t.Fatalf("ListPeerNodes A: %v", err)
	}
	var icloudRowFound bool
	for _, row := range rowsA {
		if row.HostID == srvB.hostID {
			icloudRowFound = true
			if row.Source != "icloud" || row.AccessToken == "" {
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

	// Verify shared iCloud credential keeps its "iCloud Mesh" label even after Server B connects as a mesh peer.
	pairedClientsA, err := cliA.ListPairedClients(ctx)
	if err != nil {
		t.Fatalf("ListPairedClients A: %v", err)
	}
	var foundSharedICloud bool
	for _, pc := range pairedClientsA {
		if pc.Kind == "icloud" && pc.IsSharedICloud() {
			foundSharedICloud = true
			if pc.Label != "iCloud Mesh" {
				t.Fatalf("shared iCloud credential label overwritten by mesh peer: got %q, want %q", pc.Label, "iCloud Mesh")
			}
		}
	}
	if !foundSharedICloud {
		t.Fatalf("missing shared iCloud credential in ListPairedClients A: %+v", pairedClientsA)
	}

	// Record A's old iCloud token, then switch A to a different Apple Account ("apple-acct-2"):
	// old token must be revoked and B must be purged from A's peer_nodes while linux-dev SSH host remains!
	idRowBefore, ok, _ := srvA.db.GetNodeIdentity()
	if !ok || idRowBefore.ICloudAccountScope != "apple-acct-1" || idRowBefore.ICloudTokenID == "" {
		t.Fatalf("unexpected node_identity before switch: %+v", idRowBefore)
	}
	oldTokenID := idRowBefore.ICloudTokenID

	clientA.setStatus(applecloud.AccountStatus{
		State:        "available",
		ContainerID:  "iCloud.app.kong",
		AccountScope: "apple-acct-2",
	})
	if err := srvA.meshSync.meshRegistrar.syncNow(ctx); err != nil {
		t.Fatalf("syncNow after account switch: %v", err)
	}
	if _, stillExists := srvA.transports.pairing.pairedCredentialByID(oldTokenID); stillExists {
		t.Fatalf("expected previous iCloud token %s to be revoked on account switch", oldTokenID)
	}
	hostsAfterSwitch, err := cliA.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts after switch: %v", err)
	}
	if len(hostsAfterSwitch.Hosts) != 1 || hostsAfterSwitch.Hosts[0].Label != "linux-dev" {
		t.Fatalf("expected only linux-dev SSH host to remain after switching Apple ID, got %+v", hostsAfterSwitch.Hosts)
	}

	// Sign out completely on A: new account's token is also revoked and node_identity iCloud fields are cleared.
	idRowAcct2, _, _ := srvA.db.GetNodeIdentity()
	acct2TokenID := idRowAcct2.ICloudTokenID
	clientA.setStatus(applecloud.AccountStatus{
		State:       "signed_out",
		ContainerID: "iCloud.app.kong",
	})
	if err := srvA.meshSync.meshRegistrar.syncNow(ctx); err != nil {
		t.Fatalf("syncNow after sign-out: %v", err)
	}
	if _, stillExists := srvA.transports.pairing.pairedCredentialByID(acct2TokenID); stillExists {
		t.Fatalf("expected acct2 iCloud token %s to be revoked on sign-out", acct2TokenID)
	}
	idRowSignedOut, _, _ := srvA.db.GetNodeIdentity()
	if idRowSignedOut.ICloudAccountScope != "" || idRowSignedOut.ICloudTokenID != "" {
		t.Fatalf("expected node_identity iCloud fields cleared on sign-out, got %+v", idRowSignedOut)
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
		HostID:      "hostid:d3a49483b041a1963293253f83f9bd99",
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

func TestMeshRegistryPrunesSupersededSelfRecordAndRespectsRemoveOptOut(t *testing.T) {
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
		AccessToken:  "stale-self-token",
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
		AccessToken:  "retired-token",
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
	if err := srvA.meshSync.meshRegistrar.syncNow(ctx); err != nil {
		t.Fatalf("syncNow: %v", err)
	}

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

	// 1. Removing the ONLINE iCloud peer (srvB) opts it out locally so syncNow does NOT re-add it,
	//    while leaving srvB's live CloudKit record intact for other devices.
	if _, err := cliA.RemoveHost(ctx, recB.ID, ""); err != nil {
		t.Fatalf("RemoveHost online srvB: %v", err)
	}
	if err := srvA.meshSync.meshRegistrar.syncNow(ctx); err != nil {
		t.Fatalf("syncNow after removing online srvB: %v", err)
	}
	hostsAfterRemoveB, err := cliA.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts after removing srvB: %v", err)
	}
	for _, h := range hostsAfterRemoveB.Hosts {
		if h.HostID == srvB.hostID {
			t.Fatalf("expected removed online iCloud peer %s to stay opted out after syncNow", srvB.hostID)
		}
	}
	zone.mu.Lock()
	_, srvBStillInCloud := zone.byScope["apple-acct-1"][srvB.hostID]
	zone.mu.Unlock()
	if !srvBStillInCloud {
		t.Fatalf("expected removing online peer %s to keep its live CloudKit record", srvB.hostID)
	}

	// Re-adding srvB via hosts.put clears opt-out so iCloud sync restores it cleanly.
	if _, err := cliA.PutHost(ctx, kongproto.HostRecord{
		HostID:          srvB.hostID,
		Label:           recB.Label,
		Endpoints:       recB.Endpoints,
		Card:            recB.Card,
		Source:          "icloud",
		RegistryManaged: true,
	}); err != nil {
		t.Fatalf("PutHost re-add srvB: %v", err)
	}
	if optOut := srvA.icloudOptOutSet(); optOut[strings.ToLower(srvB.hostID)] {
		t.Fatalf("expected hosts.put to clear iCloud opt-out for %s", srvB.hostID)
	}

	// 2. Removing the OFFLINE/stale iCloud peer opts it out locally AND deletes its CloudKit record.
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
	if err := srvA.meshSync.meshRegistrar.syncNow(ctx); err != nil {
		t.Fatalf("syncNow after removing offline peer: %v", err)
	}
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

func TestLegacyUbiquityAccountScopeMigratesWithoutRevokingToken(t *testing.T) {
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

	if err := srvA.meshSync.meshRegistrar.syncNow(ctx); err != nil {
		t.Fatalf("initial syncNow: %v", err)
	}
	idBefore, ok, err := srvA.db.GetNodeIdentity()
	if err != nil || !ok || idBefore.ICloudAccountScope != "legacy-ubiq-1" || idBefore.ICloudTokenID == "" {
		t.Fatalf("unexpected initial node_identity: %+v (err=%v)", idBefore, err)
	}
	oldTokenID := idBefore.ICloudTokenID

	// Seed an existing iCloud peer record as if synced before upgrade.
	if _, _, _, err := srvA.transports.hosts.put(kongproto.HostRecord{
		HostID:          "hostid:peer-remote",
		Label:           "kong-dev-remote",
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(strings.Repeat("aa", 32))},
		Token:           "peer-tok-1",
		Source:          "icloud",
		RegistryManaged: true,
	}, true); err != nil {
		t.Fatalf("seed icloud peer: %v", err)
	}
	// The same account's registry lists that peer under either scope, so a
	// background sync after the upgrade keeps it rather than removing a peer
	// the new scope seems not to know.
	peerCard, err := json.Marshal(kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   "hostid:peer-remote",
		Label:    "kong-dev-remote",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: strings.Repeat("aa", 32)}},
	}.Normalized())
	if err != nil {
		t.Fatal(err)
	}
	zone.mu.Lock()
	for _, scope := range []string{"legacy-ubiq-1", "ck-acct-1"} {
		if zone.byScope[scope] == nil {
			zone.byScope[scope] = make(map[string]applecloud.CloudNodeEntry)
		}
		zone.byScope[scope]["hostid:peer-remote"] = applecloud.CloudNodeEntry{HostID: "hostid:peer-remote", NodeCardJSON: string(peerCard), AccessToken: "peer-tok-1"}
	}
	zone.mu.Unlock()

	// Simulate upgrade to CloudKit user-record scope for the same Apple Account.
	clientA.setStatus(applecloud.AccountStatus{
		State:              "available",
		ContainerID:        "iCloud.app.kong",
		AccountScope:       "ck-acct-1",
		LegacyAccountScope: "legacy-ubiq-1",
	})

	tok, summary, changed, err := srvA.ensureICloudMeshCredential(ctx, "iCloud Mesh", "", "ck-acct-1")
	if err != nil {
		t.Fatalf("ensureICloudMeshCredential after scope upgrade: %v", err)
	}
	if tok == "" || changed || summary.ID != oldTokenID {
		t.Fatalf("expected existing iCloud token %s preserved without rotation, got id=%s changed=%v", oldTokenID, summary.ID, changed)
	}
	if _, stillExists := srvA.transports.pairing.pairedCredentialByID(oldTokenID); !stillExists {
		t.Fatalf("expected previous iCloud token %s NOT to be revoked on legacy scope upgrade", oldTokenID)
	}
	idAfter, ok, err := srvA.db.GetNodeIdentity()
	if err != nil || !ok || idAfter.ICloudAccountScope != "ck-acct-1" || idAfter.ICloudTokenID != oldTokenID {
		t.Fatalf("expected node_identity upgraded in place to ck-acct-1 keeping token %s, got %+v (err=%v)", oldTokenID, idAfter, err)
	}
	listOut, err := srvA.transports.hosts.list(true)
	if err != nil || len(listOut.Hosts) != 1 || listOut.Hosts[0].Token != "peer-tok-1" {
		t.Fatalf("expected existing iCloud peer preserved on legacy scope upgrade, got %+v (err=%v)", listOut.Hosts, err)
	}
}
