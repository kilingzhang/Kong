//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"iter"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/applecloud"
)

type recordedMeshSecret struct {
	hostID         string
	tlsFingerprint string
	token          string
	relayURL       string
}

type recordingMeshBackend struct {
	mu          sync.Mutex
	status      applecloud.AccountStatus
	statusErr   error
	publicKey   string
	cards       []applecloud.CloudHostCard
	secrets     []recordedMeshSecret
	removals    [][2]string
	pushErr     error
	secretError error
}

func TestEnsureICloudMeshCredentialUsesOneServerOwnedToken(t *testing.T) {
	dir := t.TempDir()
	server := &Server{
		hostID: "hostid:self",
		cfg: Config{
			StateDir: dir,
			AppleCloudStatus: func(context.Context) (applecloud.AccountStatus, error) {
				return applecloud.AccountStatus{
					State:        "available",
					ContainerID:  "iCloud.app.kong",
					AccountScope: "account-a",
				}, nil
			},
		},
		pairing: newPairingService(dir),
	}

	first, firstSummary, changed, err := server.ensureICloudMeshCredential(
		context.Background(),
		"iCloud Mesh",
		"",
		"account-a",
	)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || first == "" || firstSummary.Purpose != PairingPurposeGeneral {
		t.Fatalf("first credential = changed=%v token=%q summary=%+v", changed, first, firstSummary)
	}
	second, secondSummary, changed, err := server.ensureICloudMeshCredential(
		context.Background(),
		"iCloud Mesh",
		"",
		"account-a",
	)
	if err != nil {
		t.Fatal(err)
	}
	if changed || second != first || secondSummary.ID != firstSummary.ID {
		t.Fatalf("second credential = changed=%v token=%q summary=%+v", changed, second, secondSummary)
	}
	credential, ok := server.pairing.authenticateInfo(second)
	if !ok || credential.ID != firstSummary.ID || credential.Purpose != PairingPurposeGeneral {
		t.Fatalf("server-owned token = ok=%v credential=%+v", ok, credential)
	}
}

func TestEnsureICloudMeshCredentialResolvesCurrentAccountAndRejectsStaleCaller(t *testing.T) {
	dir := t.TempDir()
	accountScope := "account-a"
	server := &Server{
		hostID: "hostid:self",
		cfg: Config{
			StateDir: dir,
			AppleCloudStatus: func(context.Context) (applecloud.AccountStatus, error) {
				return applecloud.AccountStatus{
					State:        "available",
					ContainerID:  "iCloud.app.kong",
					AccountScope: accountScope,
				}, nil
			},
		},
		pairing: newPairingService(dir),
	}

	first, firstSummary, _, err := server.ensureICloudMeshCredential(
		context.Background(),
		"iCloud Mesh",
		"",
		accountScope,
	)
	if err != nil {
		t.Fatal(err)
	}

	accountScope = "account-b"
	if _, _, _, err := server.ensureICloudMeshCredential(
		context.Background(),
		"iCloud Mesh",
		"",
		"account-a",
	); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale caller error = %v", err)
	}
	if credential, ok := server.pairing.authenticateInfo(first); !ok || credential.ID != firstSummary.ID {
		t.Fatalf("stale caller revoked current cache: ok=%v credential=%+v", ok, credential)
	}

	second, secondSummary, changed, err := server.ensureICloudMeshCredential(
		context.Background(),
		"iCloud Mesh",
		"",
		"",
	)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || second == first || secondSummary.ID == firstSummary.ID {
		t.Fatalf("account change reused old credential: changed=%v second=%+v first=%+v", changed, secondSummary, firstSummary)
	}
	if credential, ok := server.pairing.authenticateInfo(first); ok {
		t.Fatalf("old account credential survived rotation: %+v", credential)
	}
}

func (b *recordingMeshBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.status, b.statusErr
}

func (b *recordingMeshBackend) DevicePublicKey(_ context.Context, _ string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.publicKey == "" {
		return "hpke-p256-sha256-aesgcm128:test-public-key", nil
	}
	return b.publicKey, nil
}

func (b *recordingMeshBackend) PushSelfHost(_ context.Context, card applecloud.CloudHostCard) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pushErr != nil {
		return b.pushErr
	}
	card.Endpoints = append([]string(nil), card.Endpoints...)
	b.cards = append(b.cards, card)
	return nil
}

func (b *recordingMeshBackend) PutSelfHostSecrets(_ context.Context, hostID, tlsFingerprint, token, relayURL string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.secretError != nil {
		return b.secretError
	}
	next := recordedMeshSecret{
		hostID:         hostID,
		tlsFingerprint: tlsFingerprint,
		token:          token,
		relayURL:       relayURL,
	}
	if len(b.secrets) > 0 && b.secrets[len(b.secrets)-1] == next {
		return nil
	}
	b.secrets = append(b.secrets, next)
	return nil
}

func (b *recordingMeshBackend) RemoveSelfHost(_ context.Context, hostID, instanceID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.removals = append(b.removals, [2]string{hostID, instanceID})
	return nil
}

func (b *recordingMeshBackend) snapshot() ([]applecloud.CloudHostCard, []recordedMeshSecret, [][2]string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]applecloud.CloudHostCard(nil), b.cards...),
		append([]recordedMeshSecret(nil), b.secrets...),
		append([][2]string(nil), b.removals...)
}

func TestMeshRegistrarRenewsWithoutClientsAndRemovesOwnInstance(t *testing.T) {
	backend := &recordingMeshBackend{
		status: applecloud.AccountStatus{
			State:        "available",
			ContainerID:  "iCloud.app.kong",
			AccountScope: "account-a",
		},
		publicKey: "hpke-p256-sha256-aesgcm128:test-public-key",
	}
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	var clockStep atomic.Int64
	token := "host-token"
	relayURL := "kong-relay://relay.example:8443"
	registrar := newMeshRegistrar(
		backend,
		"hostid:self",
		"instance-self",
		t.TempDir()+"/token.json",
		func() applecloud.CloudHostCard {
			return applecloud.CloudHostCard{
				Label:          "This Mac",
				Endpoints:      []string{"https://192.168.1.20:8421"},
				TLSFingerprint: "sha256:" + token,
				Platform:       "macos",
			}
		},
		func(context.Context, string) (string, string, error) {
			return token, relayURL, nil
		},
	)
	registrar.now = func() time.Time {
		return base.Add(time.Duration(clockStep.Add(1)-1) * time.Second)
	}
	registrar.heartbeat = 10 * time.Millisecond
	registrar.lease = time.Minute

	registrar.start(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for {
		cards, _, _ := backend.snapshot()
		if len(cards) >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("registrar did not renew autonomously, cards=%d", len(cards))
		}
		time.Sleep(10 * time.Millisecond)
	}
	registrar.stop()

	cards, secrets, removals := backend.snapshot()
	if len(cards) < 3 {
		t.Fatalf("published cards = %d, want at least 3 heartbeats", len(cards))
	}
	if len(secrets) != 1 {
		t.Fatalf("secret writes = %d, want one credential sync", len(secrets))
	}
	if secrets[0] != (recordedMeshSecret{
		hostID:         "hostid:self",
		tlsFingerprint: "sha256:" + token,
		token:          token,
		relayURL:       relayURL,
	}) {
		t.Fatalf("secret write = %+v", secrets[0])
	}
	for i, card := range cards {
		if card.SchemaVersion != applecloud.CurrentHostCardSchemaVersion ||
			card.HostID != "hostid:self" ||
			card.InstanceID != "instance-self" ||
			card.DevicePublicKey != "hpke-p256-sha256-aesgcm128:test-public-key" ||
			card.LeaseExpiresAtUnix != card.UpdatedAtUnix+int64(time.Minute/time.Second) ||
			!card.SupportsRelay {
			t.Fatalf("card %d = %+v", i, card)
		}
		if len(card.Endpoints) < 1 || card.Endpoints[0] != "https://192.168.1.20:8421" {
			t.Fatalf("card %d endpoints = %v", i, card.Endpoints)
		}
	}
	if cards[0].UpdatedAtUnix == cards[len(cards)-1].UpdatedAtUnix {
		t.Fatal("heartbeat did not advance the lease timestamp")
	}
	if len(removals) != 1 || removals[0] != [2]string{"hostid:self", "instance-self"} {
		t.Fatalf("normal-stop removals = %+v", removals)
	}
}

func TestMeshRegistrarResyncsSecretsOnlyWhenTheyChange(t *testing.T) {
	backend := &recordingMeshBackend{
		status: applecloud.AccountStatus{
			State:        "available",
			ContainerID:  "iCloud.app.kong",
			AccountScope: "account-a",
		},
		publicKey: "hpke-p256-sha256-aesgcm128:test-public-key",
	}
	var relayURL atomic.Value
	relayURL.Store("kong-relay://one.example:8443")
	registrar := newMeshRegistrar(
		backend,
		"hostid:self",
		"instance-self",
		t.TempDir()+"/token.json",
		func() applecloud.CloudHostCard {
			return applecloud.CloudHostCard{
				Label:          "This Mac",
				TLSFingerprint: "sha256:" + strings.Repeat("b", 64),
			}
		},
		func(context.Context, string) (string, string, error) {
			return "host-token", relayURL.Load().(string), nil
		},
	)
	registrar.now = func() time.Time { return time.Now().UTC() }

	registrar.publish(context.Background())
	registrar.publish(context.Background())
	relayURL.Store("kong-relay://two.example:8443")
	registrar.publish(context.Background())

	_, secrets, _ := backend.snapshot()
	if len(secrets) != 2 ||
		secrets[0].relayURL != "kong-relay://one.example:8443" ||
		secrets[1].relayURL != "kong-relay://two.example:8443" {
		t.Fatalf("secret writes = %+v, want initial and rotated relay", secrets)
	}
}

func TestMeshRegistrarRetriesAfterCardRemovalAndIgnoresUnavailableAccount(t *testing.T) {
	backend := &recordingMeshBackend{
		status:    applecloud.AccountStatus{State: "signed_out", ContainerID: "iCloud.app.kong"},
		publicKey: "hpke-p256-sha256-aesgcm128:test-public-key",
	}
	registrar := newMeshRegistrar(
		backend,
		"hostid:self",
		"instance-self",
		t.TempDir()+"/token.json",
		func() applecloud.CloudHostCard { return applecloud.CloudHostCard{Label: "This Mac"} },
		func(context.Context, string) (string, string, error) { return "host-token", "", nil },
	)
	registrar.now = func() time.Time { return time.Now().UTC() }

	registrar.publish(context.Background())
	if cards, _, _ := backend.snapshot(); len(cards) != 0 {
		t.Fatalf("signed-out account published %d cards", len(cards))
	}

	backend.mu.Lock()
	backend.status.State = "available"
	backend.status.AccountScope = "account-a"
	backend.mu.Unlock()
	registrar.publish(context.Background())
	registrar.publish(context.Background())
	cards, _, _ := backend.snapshot()
	if len(cards) != 2 {
		t.Fatalf("published cards after account recovery = %d, want 2", len(cards))
	}
	if len(cards[1].Endpoints) != 0 {
		t.Fatalf("empty endpoint set was not published as an explicit empty set: %v", cards[1].Endpoints)
	}

	backend.mu.Lock()
	backend.pushErr = errors.New("temporary KVS failure")
	backend.mu.Unlock()
	registrar.publish(context.Background())
	backend.mu.Lock()
	backend.pushErr = nil
	backend.mu.Unlock()
	before := len(cards)
	registrar.publish(context.Background())
	cards, _, _ = backend.snapshot()
	if len(cards) != before+1 {
		t.Fatalf("registrar did not republish after a missing/failed card, before=%d after=%d", before, len(cards))
	}
}

func TestMeshRegistrarRevokesSecretWhenAccountChangesOrSignsOut(t *testing.T) {
	backend := &recordingMeshBackend{
		status: applecloud.AccountStatus{
			State:        "available",
			AccountScope: "account-a",
		},
		publicKey: "hpke-p256-sha256-aesgcm128:test-public-key",
	}
	registrar := newMeshRegistrar(
		backend,
		"hostid:self",
		"instance-self",
		t.TempDir()+"/token.json",
		func() applecloud.CloudHostCard {
			return applecloud.CloudHostCard{
				Label:          "This Mac",
				TLSFingerprint: "sha256:" + strings.Repeat("a", 64),
			}
		},
		func(context.Context, string) (string, string, error) { return "mesh-token", "", nil },
	)
	revocations := 0
	registrar.revokeSecret = func(_ context.Context, accountScope string) error {
		if accountScope != "" && accountScope != "account-b" {
			t.Fatalf("account-change revocation scope = %q", accountScope)
		}
		revocations++
		return nil
	}
	registrar.now = func() time.Time { return time.Now().UTC() }

	registrar.publish(context.Background())
	if revocations != 0 {
		t.Fatalf("initial account published with %d revocations", revocations)
	}

	backend.mu.Lock()
	backend.status.AccountScope = "account-b"
	backend.mu.Unlock()
	registrar.publish(context.Background())
	if revocations != 1 {
		t.Fatalf("account change revocations = %d, want 1", revocations)
	}

	backend.mu.Lock()
	backend.status.State = "signed_out"
	backend.mu.Unlock()
	registrar.publish(context.Background())
	registrar.publish(context.Background())
	if revocations != 2 {
		t.Fatalf("sign-out revocations = %d, want one transition only", revocations)
	}
}

func TestRevokeCurrentMeshCredentialLeavesOtherPairedCredentials(t *testing.T) {
	dir := t.TempDir()
	server := &Server{
		hostID: "hostid:self",
		cfg: Config{
			StateDir: dir,
			AppleCloudStatus: func(context.Context) (applecloud.AccountStatus, error) {
				return applecloud.AccountStatus{
					State:        "available",
					ContainerID:  "iCloud.app.kong",
					AccountScope: "account-a",
				}, nil
			},
		},
		pairing: newPairingService(dir),
	}
	meshToken, meshSummary, _, err := server.ensureICloudMeshCredential(
		context.Background(),
		"iCloud Mesh",
		"",
		"account-a",
	)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, otherSummary, err := server.pairing.mint("Manual iPad")
	if err != nil {
		t.Fatal(err)
	}

	if err := server.revokeCurrentMeshCredential(context.Background()); err != nil {
		t.Fatal(err)
	}
	if credential, ok := server.pairing.authenticateInfo(meshToken); ok {
		t.Fatalf("mesh credential survived: %+v", credential)
	}
	if credential, ok := server.pairing.authenticateInfo(meshToken); ok && credential.ID == meshSummary.ID {
		t.Fatalf("mesh credential ID survived: %+v", credential)
	}
	if credential, ok := server.pairing.authenticateInfo(otherToken); !ok ||
		credential.ID != otherSummary.ID {
		t.Fatalf("other paired credential changed: ok=%v credential=%+v", ok, credential)
	}
	if cached := readMeshTokenCache(filepath.Join(dir, "icloud-mesh-token.json")); cached.Token != "" {
		t.Fatalf("mesh token cache survived revocation: %+v", cached)
	}
}

type watchingMeshBackend struct {
	recordingMeshBackend
	watchCh      chan string
	secretCalls  atomic.Int32
}

func (b *watchingMeshBackend) PutSelfHostSecrets(ctx context.Context, hostID, tlsFingerprint, token, relayURL string) error {
	b.secretCalls.Add(1)
	return b.recordingMeshBackend.PutSelfHostSecrets(ctx, hostID, tlsFingerprint, token, relayURL)
}

func (b *watchingMeshBackend) WatchNetwork(ctx context.Context) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		for {
			select {
			case <-ctx.Done():
				return
			case sig, ok := <-b.watchCh:
				if !ok || !yield(sig, nil) {
					return
				}
			}
		}
	}
}

func TestMeshRegistrarReactsToICloudKVSChangeWithoutRepublishingCard(t *testing.T) {
	backend := &watchingMeshBackend{
		recordingMeshBackend: recordingMeshBackend{
			status: applecloud.AccountStatus{
				State:        "available",
				ContainerID:  "iCloud.app.kong",
				AccountScope: "account-a",
			},
		},
		watchCh: make(chan string, 4),
	}
	registrar := newMeshRegistrar(
		backend,
		"hostid:self",
		"instance-1",
		filepath.Join(t.TempDir(), "icloud-mesh-token.json"),
		func() applecloud.CloudHostCard {
			return applecloud.CloudHostCard{
				Label:          "Studio Mac",
				TLSFingerprint: "sha256:" + strings.Repeat("a", 64),
			}
		},
		func(context.Context, string) (string, string, error) {
			return "mesh-token-1", "", nil
		},
	)
	registrar.heartbeat = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	registrar.start(ctx)
	defer func() {
		cancel()
		registrar.stop()
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if backend.secretCalls.Load() >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if backend.secretCalls.Load() != 1 {
		t.Fatalf("expected 1 initial PutSelfHostSecrets call, got %d", backend.secretCalls.Load())
	}

	// Simulate iPhone writing a credential request to iCloud KVS.
	backend.watchCh <- "icloud-kvs-change"
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if backend.secretCalls.Load() >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if backend.secretCalls.Load() < 2 {
		t.Fatalf("expected icloud-kvs-change to trigger PutSelfHostSecrets promptly, got %d calls", backend.secretCalls.Load())
	}
	cards, _, _ := backend.snapshot()
	if len(cards) != 1 {
		t.Fatalf("icloud-kvs-change must not republish host card (got %d cards, want 1)", len(cards))
	}

	// Simulate CloudKit silent push arriving on the peer.
	beforeCK := backend.secretCalls.Load()
	backend.watchCh <- "icloud-ck-change"
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if backend.secretCalls.Load() > beforeCK {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if backend.secretCalls.Load() <= beforeCK {
		t.Fatalf("expected icloud-ck-change to trigger PutSelfHostSecrets promptly, got %d calls (before %d)", backend.secretCalls.Load(), beforeCK)
	}
	cards, _, _ = backend.snapshot()
	if len(cards) != 1 {
		t.Fatalf("icloud-ck-change must not republish host card (got %d cards, want 1)", len(cards))
	}
}

type perPeerRecordingMeshBackend struct {
	recordingMeshBackend
	pendingReqs  []applecloud.CloudCredentialRequest
	syncedGrants [][]applecloud.CloudPeerGrantInput
}

func (b *perPeerRecordingMeshBackend) PendingPeerCredentialRequests(
	_ context.Context,
	_, _ string,
) ([]applecloud.CloudCredentialRequest, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]applecloud.CloudCredentialRequest(nil), b.pendingReqs...), nil
}

func (b *perPeerRecordingMeshBackend) SyncPeerCredentialGrants(
	_ context.Context,
	_, _ string,
	grants []applecloud.CloudPeerGrantInput,
) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.syncedGrants = append(b.syncedGrants, append([]applecloud.CloudPeerGrantInput(nil), grants...))
	return nil
}

func TestMeshRegistrarPerPeerCredentialsAndLegacyAdoption(t *testing.T) {
	dir := t.TempDir()
	backend := &perPeerRecordingMeshBackend{
		recordingMeshBackend: recordingMeshBackend{
			status: applecloud.AccountStatus{
				State:        "available",
				ContainerID:  "iCloud.app.kong",
				AccountScope: "account-a",
			},
		},
	}
	srv := &Server{
		hostID: "hostid:self",
		cfg: Config{
			StateDir:         dir,
			AppleCloudStatus: backend.Status,
		},
		pairing: newPairingService(dir),
	}
	registrar := newMeshRegistrar(
		backend,
		srv.hostID,
		"instance-1",
		filepath.Join(dir, "icloud-mesh-token.json"),
		func() applecloud.CloudHostCard {
			return applecloud.CloudHostCard{
				Label:          "Studio Mac",
				TLSFingerprint: "sha256:" + strings.Repeat("a", 64),
			}
		},
		srv.ensureMeshSecret,
	)
	registrar.ensurePeerGrants = srv.ensureICloudPeerGrants
	registrar.revokeSecret = srv.revokeMeshCredentialForAccount
	registrar.now = func() time.Time { return time.Now().UTC() }

	// 1. With zero pending peer requests, no phantom "iCloud Mesh" credential is minted.
	registrar.publish(context.Background())
	if list, err := srv.pairing.list(); err != nil || len(list) != 0 {
		t.Fatalf("expected 0 paired clients when no peer requested credentials, got err=%v list=%+v", err, list)
	}

	// 2. Seed a legacy shared "iCloud Mesh" credential with View+Control enabled and verify peer 1 adopts it in-place.
	legacyTok, legacySummary, _, err := srv.ensureICloudMeshCredential(context.Background(), "iCloud Mesh", "", "account-a")
	if err != nil {
		t.Fatalf("seed legacy credential: %v", err)
	}
	if _, ok, err := srv.pairing.setDesktopPermissions(legacySummary.ID, true, true); err != nil || !ok {
		t.Fatalf("setDesktopPermissions on legacy credential: ok=%v err=%v", ok, err)
	}

	backend.mu.Lock()
	backend.pendingReqs = []applecloud.CloudCredentialRequest{
		{RequesterHostID: "client:iphone-1", RequesterLabel: "Dev的iPhone", RequestedAtUnix: 100},
		{RequesterHostID: "client:ipad-2", RequesterLabel: "iPad Pro", RequestedAtUnix: 101},
	}
	backend.mu.Unlock()

	registrar.publish(context.Background())

	list, err := srv.pairing.list()
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 per-peer credentials after adoption, got err=%v list=%+v", err, list)
	}
	byPeer := map[string]PairedClientSummary{}
	for _, item := range list {
		byPeer[item.ICloudPeerID] = item
	}
	p1 := byPeer["client:iphone-1"]
	if p1.ID != legacySummary.ID || p1.Label != "Dev的iPhone" || !p1.HostScreenView || !p1.HostDesktopControl {
		t.Fatalf("peer 1 did not adopt legacy credential cleanly: %+v (legacy=%+v)", p1, legacySummary)
	}
	p2 := byPeer["client:ipad-2"]
	if p2.ID == "" || p2.ID == p1.ID || p2.Label != "iPad Pro" || !p2.HostScreenView || !p2.HostDesktopControl {
		t.Fatalf("peer 2 did not get same-account default RemoteView permissions: %+v", p2)
	}

	backend.mu.Lock()
	lastGrants := backend.syncedGrants[len(backend.syncedGrants)-1]
	backend.mu.Unlock()
	if len(lastGrants) != 2 {
		t.Fatalf("synced grants = %+v, want 2", lastGrants)
	}
	grantTokens := map[string]string{}
	for _, g := range lastGrants {
		grantTokens[g.RequesterHostID] = g.Token
	}
	if grantTokens["client:iphone-1"] != legacyTok {
		t.Fatalf("adopted peer token changed: got %q want %q", grantTokens["client:iphone-1"], legacyTok)
	}
	if grantTokens["client:ipad-2"] == "" || grantTokens["client:ipad-2"] == legacyTok {
		t.Fatalf("peer 2 did not get distinct token: %+v", grantTokens)
	}

	// 3. Signing out revokes all per-peer iCloud credentials.
	backend.mu.Lock()
	backend.status.State = "signed_out"
	backend.mu.Unlock()
	registrar.publish(context.Background())
	if list, err := srv.pairing.list(); err != nil || len(list) != 0 {
		t.Fatalf("expected all iCloud peer credentials revoked on sign-out, got err=%v list=%+v", err, list)
	}
}

func TestPairingUpdateLabelIfGenericOnConnect(t *testing.T) {
	p := newPairingService(t.TempDir())
	_, legacySummary, _, err := p.ensureICloudMesh("iCloud Mesh", "")
	if err != nil {
		t.Fatal(err)
	}
	_, manualSummary, err := p.mint("Work iPad")
	if err != nil {
		t.Fatal(err)
	}

	// Generic client labels must not overwrite "iCloud Mesh".
	if _, changed, err := p.updateLabelIfGeneric(legacySummary.ID, "Kong Mobile"); err != nil || changed {
		t.Fatalf("generic placeholder overwrote label: changed=%v err=%v", changed, err)
	}

	// Real device name replaces "iCloud Mesh".
	updated, changed, err := p.updateLabelIfGeneric(legacySummary.ID, "MacBook Pro")
	if err != nil || !changed || updated.Label != "MacBook Pro" {
		t.Fatalf("expected real device name to replace iCloud Mesh: updated=%+v changed=%v err=%v", updated, changed, err)
	}

	// Non-generic manual label is preserved.
	if _, changed, err := p.updateLabelIfGeneric(manualSummary.ID, "Other Mac"); err != nil || changed {
		t.Fatalf("manual paired label was overwritten: changed=%v err=%v", changed, err)
	}
}

type blockingMeshBackend struct {
	recordingMeshBackend
	hangFirst atomic.Bool
	attempts  atomic.Int32
}

func (b *blockingMeshBackend) PushSelfHost(ctx context.Context, card applecloud.CloudHostCard) error {
	attempt := b.attempts.Add(1)
	if attempt == 1 && b.hangFirst.Load() {
		<-ctx.Done()
		return ctx.Err()
	}
	return b.recordingMeshBackend.PushSelfHost(ctx, card)
}

func TestMeshRegistrarOpTimeoutRetryAndSyncNowRPC(t *testing.T) {
	backend := &blockingMeshBackend{
		recordingMeshBackend: recordingMeshBackend{
			status: applecloud.AccountStatus{
				State:        "available",
				ContainerID:  "iCloud.app.kong",
				AccountScope: "account-a",
			},
			publicKey: "hpke-p256-sha256-aesgcm128:test-public-key",
		},
	}
	backend.hangFirst.Store(true)

	registrar := newMeshRegistrar(
		backend,
		"hostid:self",
		"instance-self",
		filepath.Join(t.TempDir(), "token.json"),
		func() applecloud.CloudHostCard {
			return applecloud.CloudHostCard{
				Label:          "This Mac",
				Endpoints:      []string{"https://192.168.1.20:8421"},
				TLSFingerprint: "sha256:" + strings.Repeat("a", 64),
				Platform:       "macos",
			}
		},
		func(context.Context, string) (string, string, error) {
			return "host-token", "", nil
		},
	)
	registrar.heartbeat = time.Hour // Long heartbeat proves recovery comes from retry, not ticker.
	registrar.opTimeout = 40 * time.Millisecond
	registrar.retryBackoff = func(int) time.Duration { return 20 * time.Millisecond }

	registrar.start(context.Background())
	defer registrar.stop()

	// 1. First publish hangs and must time out cleanly, then retry automatically and succeed.
	deadline := time.Now().Add(2 * time.Second)
	for {
		cards, _, _ := backend.snapshot()
		if len(cards) >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("registrar failed to recover after timed-out publish; attempts=%d", backend.attempts.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := backend.attempts.Load(); got < 2 {
		t.Fatalf("expected retry after hung first attempt, attempts=%d", got)
	}

	// 2. syncNow triggers an immediate publish without waiting for the 1h heartbeat.
	beforeCards, _, _ := backend.snapshot()
	syncCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := registrar.syncNow(syncCtx); err != nil {
		t.Fatalf("syncNow failed: %v", err)
	}
	afterCards, _, _ := backend.snapshot()
	if len(afterCards) <= len(beforeCards) {
		t.Fatalf("syncNow did not publish a new card: before=%d after=%d", len(beforeCards), len(afterCards))
	}
}
