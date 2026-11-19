package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/applecloud"
	"kong/internal/kongd"
	"kong/internal/kongd/p2p"
	"kong/internal/kongd/relay"
)

type fakeCloudMeshBackend struct {
	mu             sync.Mutex
	status         applecloud.AccountStatus
	pushedCards    []applecloud.CloudHostCard
	pushedTokens   []string
	peers          []applecloud.CloudPeerHost
	savedTSKeys    []string
	sharedTSKey    string
	sharedRelayURL string
	signals        map[string]applecloud.P2PSignal
	watchCh        chan string
	extraWatchers  []chan string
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

func (f *fakeCloudMeshBackend) SaveSharedRelayURL(_ context.Context, relayURL string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sharedRelayURL = strings.TrimSpace(relayURL)
	return nil
}

func (f *fakeCloudMeshBackend) LoadSharedRelayURL(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sharedRelayURL, nil
}

func (f *fakeCloudMeshBackend) PublishP2PSignal(_ context.Context, key string, payload string) error {
	f.mu.Lock()
	if f.signals == nil {
		f.signals = make(map[string]applecloud.P2PSignal)
	}
	if payload == "" {
		delete(f.signals, key)
	} else {
		f.signals[key] = applecloud.P2PSignal{
			Key:         key,
			Payload:     payload,
			UpdatedUnix: time.Now().Unix(),
		}
	}
	watchers := append([]chan string(nil), f.extraWatchers...)
	if f.watchCh != nil {
		watchers = append(watchers, f.watchCh)
	}
	f.mu.Unlock()
	for _, ch := range watchers {
		select {
		case ch <- "icloud-kvs-change":
		default:
		}
	}
	return nil
}

func (f *fakeCloudMeshBackend) FetchP2PSignals(_ context.Context, prefix string) ([]applecloud.P2PSignal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []applecloud.P2PSignal
	for k, v := range f.signals {
		if strings.HasPrefix(k, prefix) {
			out = append(out, v)
		}
	}
	return out, nil
}

func (f *fakeCloudMeshBackend) WatchNetwork(ctx context.Context) iter.Seq2[string, error] {
	ch := make(chan string, 16)
	f.mu.Lock()
	f.extraWatchers = append(f.extraWatchers, ch)
	primary := f.watchCh
	f.mu.Unlock()
	return func(yield func(string, error) bool) {
		for {
			select {
			case <-ctx.Done():
				return
			case sig, ok := <-ch:
				if !ok || !yield(sig, nil) {
					return
				}
			case sig, ok := <-primary:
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

func TestAppleCloudP2PSignalingAndHolePunchEndToEnd(t *testing.T) {
	// Start Server B with a real P2P QUIC listener on loopback UDP.
	dirB := t.TempDir()
	srvB, err := kongd.NewServer(kongd.Config{
		StateDir:      dirB,
		P2PListenAddr: "127.0.0.1:0",
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer B: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	doneB := make(chan error, 1)
	go func() { doneB <- srvB.Run(runCtx) }()
	t.Cleanup(func() {
		cancelRun()
		<-doneB
	})

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var cliB *kongd.Client
	var bootB kongd.BootstrapOutput
	for i := 0; i < 40; i++ {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{Config: kongd.Config{StateDir: dirB}})
		if cErr == nil {
			cliB, bootB = c, b
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cliB == nil {
		t.Fatal("failed to connect locally to Server B")
	}
	defer cliB.Close(context.Background())

	// Shared in-memory iCloud KVS signaling fabric between App A and App B!
	sharedCloud := &fakeCloudMeshBackend{
		status:  applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		watchCh: make(chan string, 16),
	}

	// App B owns Server B and listens on iCloud KVS for incoming P2P offers.
	appB := newApp()
	appB.cloudMesh.backend = sharedCloud
	appB.cloudMesh.tokenCachePath = filepath.Join(dirB, "icloud-token.json")
	appB.server.cfg = kongd.Config{StateDir: dirB}
	appB.server.client = cliB
	appB.server.connected = true
	appB.server.status = bootB.ServerStatus
	appB.startAppleCloudRuntime()
	defer appB.stopAppleCloudRuntime()
	defer appB.shutdownRemoteHub()

	// Wait for App B to push its host card & mint its iCloud Mesh token.
	var tokenB string
	for i := 0; i < 40; i++ {
		sharedCloud.mu.Lock()
		if len(sharedCloud.pushedTokens) > 0 {
			tokenB = sharedCloud.pushedTokens[0]
		}
		sharedCloud.mu.Unlock()
		if tokenB != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if tokenB == "" {
		t.Fatal("App B did not publish its iCloud Mesh token")
	}

	// App A dials Server B using ONLY p2p://<hostID> through sharedCloud signaling + KPG1 punch + QUIC!
	appA := newApp()
	appA.cloudMesh.backend = sharedCloud
	appA.p2pHooks = &p2pDialHooks{skipSTUN: true, forcedNAT: p2p.NATCone}
	appA.server.status.HostID = "hostid:11111111111111111111111111111111"
	appA.startAppleCloudRuntime()
	defer appA.stopAppleCloudRuntime()
	defer appA.shutdownRemoteHub()

	p2pEP := kongd.FormatP2PEndpoint(bootB.ServerStatus.HostID)
	rec := kongd.HostRecord{
		ID:             "host:peer-b",
		Label:          "Peer B",
		HostID:         bootB.ServerStatus.HostID,
		Endpoints:      []string{p2pEP},
		TLSFingerprint: bootB.ServerStatus.Network.TLSFingerprint,
		Token:          tokenB,
		Source:         "icloud",
	}

	remoteCli, remoteBoot, err := kongd.Connect(ctx, kongd.ClientOptions{
		Endpoint:       p2pEP,
		TLSFingerprint: rec.TLSFingerprint,
		BearerToken:    rec.Token,
		P2PDial: func(dCtx context.Context) (kongd.P2PDialResult, error) {
			return appA.dialP2PHost(dCtx, rec, p2pEP)
		},
	})
	if err != nil {
		t.Fatalf("iCloud P2P hole-punch + QUIC connect failed: %v", err)
	}
	defer remoteCli.Close(context.Background())

	if remoteCli.ResolvedTransport() != "p2p" {
		t.Fatalf("expected ResolvedTransport=p2p, got %q", remoteCli.ResolvedTransport())
	}
	if remoteBoot.ServerStatus.HostID != bootB.ServerStatus.HostID {
		t.Fatalf("host ID mismatch: got %q want %q", remoteBoot.ServerStatus.HostID, bootB.ServerStatus.HostID)
	}
}

func TestAppleCloudP2PDualSymmetricFallsBackToKongRelay(t *testing.T) {
	// 1. Start a self-hosted kong relay server.
	rs := relay.NewServer("icloud-shared-relay-secret", nil)
	relayHTTP := httptest.NewServer(rs.Handler())
	defer relayHTTP.Close()
	relayURL := strings.Replace(relayHTTP.URL, "http://", "kong-relay://icloud-shared-relay-secret@", 1) + "?insecure=1"

	// 2. Start Server B (NO P2P/LAN ports reachable) and register it on the relay via shared iCloud RelayURL.
	dirB := t.TempDir()
	srvB, err := kongd.NewServer(kongd.Config{StateDir: dirB}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer B: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	doneB := make(chan error, 1)
	go func() { doneB <- srvB.Run(runCtx) }()
	t.Cleanup(func() {
		cancelRun()
		<-doneB
	})

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var cliB *kongd.Client
	var bootB kongd.BootstrapOutput
	for i := 0; i < 40; i++ {
		c, b, cErr := kongd.Connect(ctx, kongd.ClientOptions{Config: kongd.Config{StateDir: dirB}})
		if cErr == nil {
			cliB, bootB = c, b
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cliB == nil {
		t.Fatal("failed to connect locally to Server B")
	}
	defer cliB.Close(context.Background())
	tokB, _, err := cliB.MintPairedClient(ctx, "iCloud Mesh")
	if err != nil {
		t.Fatalf("MintPairedClient: %v", err)
	}

	// Simulate dual symmetric NAT answer in shared iCloud KVS.
	sharedCloud := &fakeCloudMeshBackend{
		status:  applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"},
		watchCh: make(chan string, 16),
	}
	// Pre-respond to any req.<hostID>.<sid> with a symmetric NAT answer (no UPnP/IPv6).
	responderCtx, cancelResponder := context.WithCancel(ctx)
	defer cancelResponder()
	go func() {
		key := p2p.DerivePunchKey(tokB)
		for {
			select {
			case <-responderCtx.Done():
				return
			case <-time.After(30 * time.Millisecond):
				sigs, _ := sharedCloud.FetchP2PSignals(responderCtx, "req."+bootB.ServerStatus.HostID+".")
				for _, sig := range sigs {
					sid := strings.TrimPrefix(sig.Key, "req."+bootB.ServerStatus.HostID+".")
					ansKey := "ans." + sid
					existing, _ := sharedCloud.FetchP2PSignals(responderCtx, ansKey)
					if len(existing) > 0 {
						continue
					}
					ans := p2p.PunchAnswer{
						SessionID:  sid,
						FromHostID: bootB.ServerStatus.HostID,
						NATType:    p2p.NATSymmetric,
						Candidates: []p2p.Candidate{{Kind: "srflx", Addr: "203.0.113.10:55555", Priority: 80}},
						SentAtUnix: time.Now().Unix(),
					}
					ans.HMAC = p2p.SignAnswer(ans, key)
					raw, _ := json.Marshal(ans)
					_ = sharedCloud.PublishP2PSignal(responderCtx, ansKey, string(raw))
				}
			}
		}
	}()

	p2pEP := kongd.FormatP2PEndpoint(bootB.ServerStatus.HostID)
	rec := kongd.HostRecord{
		ID:             "host:peer-b-sym",
		Label:          "Peer B Symmetric",
		HostID:         bootB.ServerStatus.HostID,
		Endpoints:      []string{p2pEP},
		TLSFingerprint: bootB.ServerStatus.Network.TLSFingerprint,
		Token:          tokB,
		Source:         "icloud",
	}

	appA := newApp()
	appA.cloudMesh.backend = sharedCloud
	appA.p2pHooks = &p2pDialHooks{skipSTUN: true, forcedNAT: p2p.NATSymmetric}
	appA.server.status.HostID = "hostid:22222222222222222222222222222222"

	// A. Without relay configured -> fast-fails with ErrDualSymmetricNAT!
	_, err = appA.dialP2PHost(ctx, rec, p2pEP)
	if !errors.Is(err, ErrDualSymmetricNAT) {
		t.Fatalf("expected ErrDualSymmetricNAT when no relay configured, got %v", err)
	}

	// B. Configure RelayURL on Server B + sync via iCloud -> App A automatically falls back to encrypted relay!
	settingsB := bootB.ServerStatus.Settings
	settingsB.RelayURL = relayURL
	if _, err := cliB.UpdateSettings(ctx, settingsB); err != nil {
		t.Fatalf("UpdateSettings B relay: %v", err)
	}
	for i := 0; i < 40; i++ {
		var st kongd.ServerStatus
		if _, sErr := cliB.Call(ctx, "server.status", nil, &st); sErr == nil && st.Network.RelayState == "connected" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	// Share relay URL via iCloud and sync App A
	_ = sharedCloud.SaveSharedRelayURL(ctx, relayURL)
	appA.syncAppleCloudOnce(ctx)

	remoteCli, remoteBoot, err := kongd.Connect(ctx, kongd.ClientOptions{
		Endpoint:       p2pEP,
		TLSFingerprint: rec.TLSFingerprint,
		BearerToken:    rec.Token,
		P2PDial: func(dCtx context.Context) (kongd.P2PDialResult, error) {
			return appA.dialP2PHost(dCtx, rec, p2pEP)
		},
	})
	if err != nil {
		t.Fatalf("expected automatic relay fallback under dual symmetric NAT, got error: %v", err)
	}
	defer remoteCli.Close(context.Background())

	if remoteCli.ResolvedTransport() != "relay" {
		t.Fatalf("expected ResolvedTransport=relay, got %q", remoteCli.ResolvedTransport())
	}
	if remoteBoot.ServerStatus.HostID != bootB.ServerStatus.HostID {
		t.Fatalf("host ID mismatch over relay fallback: got %q want %q", remoteBoot.ServerStatus.HostID, bootB.ServerStatus.HostID)
	}
}
