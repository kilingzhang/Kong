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
	srvA, err := NewServer(Config{
		StateDir:         t.TempDir(),
		DirectListenAddr: "127.0.0.1:0",
	}, nil)
	if err != nil {
		t.Fatalf("NewServer A: %v", err)
	}
	srvA.meshBackend = clientA
	srvA.mu.Lock()
	srvA.settings.Hostname = "mac-studio"
	srvA.mu.Unlock()

	srvB, err := NewServer(Config{
		StateDir:         t.TempDir(),
		DirectListenAddr: "127.0.0.1:0",
	}, nil)
	if err != nil {
		t.Fatalf("NewServer B: %v", err)
	}
	srvB.meshBackend = clientB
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
	if _, err := cliA.PutHost(ctx, HostRecord{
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
		var meshOut MeshNodesListOutput
		if _, err := cliA.Call(ctx, "mesh.nodes.list", nil, &meshOut); err == nil {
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
	if err := srvA.meshRegistrar.syncNow(ctx); err != nil {
		t.Fatalf("syncNow after account switch: %v", err)
	}
	if _, stillExists := srvA.pairing.pairedCredentialByID(oldTokenID); stillExists {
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
	if err := srvA.meshRegistrar.syncNow(ctx); err != nil {
		t.Fatalf("syncNow after sign-out: %v", err)
	}
	if _, stillExists := srvA.pairing.pairedCredentialByID(acct2TokenID); stillExists {
		t.Fatalf("expected acct2 iCloud token %s to be revoked on sign-out", acct2TokenID)
	}
	idRowSignedOut, _, _ := srvA.db.GetNodeIdentity()
	if idRowSignedOut.ICloudAccountScope != "" || idRowSignedOut.ICloudTokenID != "" {
		t.Fatalf("expected node_identity iCloud fields cleared on sign-out, got %+v", idRowSignedOut)
	}
}

type hostRecordEnvelopeForTest struct {
	Card *NodeCard `json:"card"`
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
