package main

import (
	"context"
	"io"
	"iter"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/applecloud"
	"kong/internal/kongd"
)

type fakeCloudMeshBackend struct {
	mu           sync.Mutex
	status       applecloud.AccountStatus
	pushedCards  []applecloud.CloudHostCard
	pushedTokens []string
	peers        []applecloud.CloudPeerHost
	savedTSKeys  []string
	sharedTSKey  string
	watchCh      chan string
}

func (f *fakeCloudMeshBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, nil
}

func (f *fakeCloudMeshBackend) PushSelfHost(_ context.Context, card applecloud.CloudHostCard, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pushedCards = append(f.pushedCards, card)
	f.pushedTokens = append(f.pushedTokens, token)
	return nil
}

func (f *fakeCloudMeshBackend) FetchPeerHosts(context.Context) ([]applecloud.CloudPeerHost, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]applecloud.CloudPeerHost, len(f.peers))
	copy(out, f.peers)
	return out, nil
}

func (f *fakeCloudMeshBackend) SaveSharedTailscaleKey(_ context.Context, authKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sharedTSKey = strings.TrimSpace(authKey)
	f.savedTSKeys = append(f.savedTSKeys, f.sharedTSKey)
	return nil
}

func (f *fakeCloudMeshBackend) LoadSharedTailscaleKey(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sharedTSKey, nil
}

func (f *fakeCloudMeshBackend) WatchNetwork(ctx context.Context) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		for {
			select {
			case <-ctx.Done():
				return
			case sig, ok := <-f.watchCh:
				if !ok || !yield(sig, nil) {
					return
				}
			}
		}
	}
}

func TestAppleCloudSyncNotProvisionedDegradesCleanly(t *testing.T) {
	fake := &fakeCloudMeshBackend{
		status: applecloud.AccountStatus{State: "not_provisioned", ContainerID: "iCloud.app.kong"},
	}
	a := newApp()
	a.cloudMesh.backend = fake
	a.server.connected = true
	a.server.status.HostID = "self-host-id"
	a.server.status.Network.LANAddresses = []string{"https://192.168.1.10:8421"}

	a.syncAppleCloudOnce(context.Background())

	st, _, _, _, lastErr := a.appleCloudStatusSnapshot()
	if st.State != "not_provisioned" || lastErr != "" {
		t.Fatalf("expected clean not_provisioned state without error, got st=%+v err=%q", st, lastErr)
	}
	fake.mu.Lock()
	pushed := len(fake.pushedCards)
	fake.mu.Unlock()
	if pushed != 0 {
		t.Fatalf("expected zero PushSelfHost calls when not_provisioned, got %d", pushed)
	}
}

func TestAppleCloudMeshPushPullDedupAndTokenMintReuse(t *testing.T) {
	dir := t.TempDir()
	srv, err := kongd.NewServer(kongd.Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	var cli *kongd.Client
	var boot kongd.BootstrapOutput
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{
			Config:    kongd.Config{StateDir: dir},
			AutoStart: false,
		})
		if cErr == nil {
			cli = c
			boot = b
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if cli == nil {
		t.Fatal("failed to connect to test local server")
	}
	defer cli.Close(ctx)

	fake := &fakeCloudMeshBackend{
		status: applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		peers: []applecloud.CloudPeerHost{
			{
				// Self host must be filtered out when pulling peers!
				Card: applecloud.CloudHostCard{
					HostID:    boot.ServerStatus.HostID,
					Label:     "Self Duplicate",
					Endpoints: []string{"https://192.168.1.99:8421"},
				},
				Token: strings.Repeat("d", 64),
			},
			{
				Card: applecloud.CloudHostCard{
					HostID:         "remote-office-mac",
					Label:          "Studio Mac",
					Endpoints:      []string{"https://192.168.1.50:8421", "https://studio.tailnet.ts.net"},
					TLSFingerprint: boot.ServerStatus.Network.TLSFingerprint,
					Platform:       "darwin",
				},
				Token: strings.Repeat("e", 64),
			},
		},
		sharedTSKey: "shared-key",
		watchCh:     make(chan string, 2),
	}

	a := newApp()
	a.cloudMesh.backend = fake
	a.cloudMesh.tokenCachePath = filepath.Join(dir, "icloud-token.json")
	a.server.cfg = kongd.Config{StateDir: dir}
	a.server.client = cli
	a.server.connected = true
	a.server.status = boot.ServerStatus
	a.server.status.Settings.TailscaleMode = "tsnet"
	a.server.status.Network.State = "signed-out"
	defer a.shutdownRemoteHub()

	a.syncAppleCloudOnce(ctx)

	// 1. Self host pushed once with a freshly minted "iCloud Mesh" paired credential.
	fake.mu.Lock()
	pushCount := len(fake.pushedCards)
	var firstToken string
	if pushCount > 0 {
		firstToken = fake.pushedTokens[0]
	}
	fake.mu.Unlock()
	if pushCount != 1 || len(firstToken) != 64 {
		t.Fatalf("expected 1 PushSelfHost with 64-hex token, got count=%d tokLen=%d", pushCount, len(firstToken))
	}
	if _, statErr := os.Stat(a.cloudMesh.tokenCachePath); statErr != nil {
		t.Fatalf("expected token cache persisted: %v", statErr)
	}

	// Second sync with identical state must NOT push again (dirty check) and must NOT mint a second credential.
	a.syncAppleCloudOnce(ctx)
	fake.mu.Lock()
	pushCount2 := len(fake.pushedCards)
	fake.mu.Unlock()
	if pushCount2 != 1 {
		t.Fatalf("expected dirty-checked second sync not to push again, got %d pushes", pushCount2)
	}
	pairedClients, err := cli.ListPairedClients(ctx)
	if err != nil || len(pairedClients) != 1 || pairedClients[0].Label != "iCloud Mesh" {
		t.Fatalf("expected exactly 1 'iCloud Mesh' paired client, got err=%v list=%+v", err, pairedClients)
	}

	// 2. Peer host merged into host store; self host filtered out.
	listed, err := cli.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts: %v", err)
	}
	if len(listed.Hosts) != 1 || listed.Hosts[0].HostID != "remote-office-mac" || listed.Hosts[0].Source != "icloud" {
		t.Fatalf("expected only remote-office-mac in hosts store, got %+v", listed.Hosts)
	}
	if listed.Hosts[0].Token != strings.Repeat("e", 64) {
		t.Fatalf("expected peer token persisted from iCloud Keychain")
	}

	// 3. Shared Tailscale Auth Key detected and applied state updated.
	st, hasTSKey, _, lastSync, lastErr := a.appleCloudStatusSnapshot()
	if st.State != "available" || !hasTSKey || lastSync.IsZero() || lastErr != "" {
		t.Fatalf("unexpected cloud snapshot: st=%+v hasTS=%v lastSync=%v err=%q", st, hasTSKey, lastSync, lastErr)
	}

	// 4. NWPathMonitor transition triggers failback timer + sync via WatchNetwork.
	beforeGen := a.hub.failbackGen
	a.startAppleCloudRuntime()
	defer a.stopAppleCloudRuntime()
	fake.watchCh <- "satisfied|en0:wifi"

	waitWatch := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitWatch) {
		a.hub.mu.RLock()
		g := a.hub.failbackGen
		a.hub.mu.RUnlock()
		if g > beforeGen {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("expected WatchNetwork path change to bump failbackGen via notifyNetworkPathChanged")
}
