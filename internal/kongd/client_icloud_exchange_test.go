//go:build !ios && !android

package kongd

import (
	"context"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/applecloud"
)

type fakeMeshExchangeBackend struct {
	mu           sync.Mutex
	accountScope string
	validReqID   string
	grantJSON    string
	issuedCalls  int
}

func (f *fakeMeshExchangeBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	return applecloud.AccountStatus{
		State:        "available",
		ContainerID:  "iCloud.app.kong",
		AccountScope: f.accountScope,
	}, nil
}

func (f *fakeMeshExchangeBackend) DevicePublicKey(context.Context, string) (string, error) {
	return "hpke-p256-sha256-aesgcm256-auth-v1:test", nil
}

func (f *fakeMeshExchangeBackend) PushSelfHost(context.Context, applecloud.CloudHostCard) error {
	return nil
}

func (f *fakeMeshExchangeBackend) PutSelfHostSecrets(context.Context, string, string, string, string) error {
	return nil
}

func (f *fakeMeshExchangeBackend) RemoveSelfHost(context.Context, string, string) error {
	return nil
}

func (f *fakeMeshExchangeBackend) IssuePeerCredentialGrant(
	_ context.Context,
	hostID, tlsFP, token, relayURL, requesterHostID string,
) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issuedCalls++
	if requesterHostID != f.validReqID || strings.TrimSpace(token) == "" || strings.TrimSpace(tlsFP) == "" || strings.TrimSpace(hostID) == "" {
		return "", nil
	}
	return f.grantJSON, nil
}

func TestICloudDirectCredentialExchangeEndToEnd(t *testing.T) {
	dir := t.TempDir()
	fake := &fakeMeshExchangeBackend{
		accountScope: "acct-scope-1",
		validReqID:   "client:11111111111111111111111111111111",
		grantJSON:    `{"version":1,"ciphertext":"hpke-sealed-ok"}`,
	}
	srv, err := NewServer(Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
		AppleCloudStatus: fake.Status,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.meshBackend = fake
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	ctx, ctxCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer ctxCancel()
	cli, boot := waitConnectLocal(t, ctx, dir, srv.cfg.Endpoint)
	defer cli.Close(ctx)

	deadline := time.Now().Add(3 * time.Second)
	var lanEP, fp string
	for time.Now().Before(deadline) {
		st, sErr := cli.ServerStatus(ctx)
		if sErr == nil && len(st.Network.LANAddresses) > 0 && st.Network.TLSFingerprint != "" {
			lanEP = st.Network.LANAddresses[0]
			fp = st.Network.TLSFingerprint
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if lanEP == "" || fp == "" {
		t.Fatalf("direct LAN listener did not advertise endpoint/fingerprint: %+v", boot.ServerStatus.Network)
	}

	// Authorized requester whose signed request exists in CloudKit Private DB gets HPKE grant immediately.
	got, err := ExchangeICloudCredentialGrant(
		ctx,
		[]string{lanEP},
		fp,
		"",
		fake.validReqID,
		boot.ServerStatus.HostID,
		"Test iPhone",
	)
	if err != nil {
		t.Fatalf("ExchangeICloudCredentialGrant valid requester failed: %v", err)
	}
	if got != fake.grantJSON {
		t.Fatalf("grant_json = %q, want %q", got, fake.grantJSON)
	}

	// Unknown requester (not in same Apple ID CloudKit Private DB) is rejected with 404.
	if _, err := ExchangeICloudCredentialGrant(
		ctx,
		[]string{lanEP},
		fp,
		"",
		"client:99999999999999999999999999999999",
		boot.ServerStatus.HostID,
		"Unknown Device",
	); err == nil {
		t.Fatal("expected unknown requester to be rejected")
	}
}

type fakePerPeerMeshExchangeBackend struct {
	mu           sync.Mutex
	accountScope string
	requests     map[string]applecloud.CloudCredentialRequest
	issuedTokens map[string]string
}

func (f *fakePerPeerMeshExchangeBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	return applecloud.AccountStatus{
		State:        "available",
		ContainerID:  "iCloud.app.kong",
		AccountScope: f.accountScope,
	}, nil
}

func (f *fakePerPeerMeshExchangeBackend) DevicePublicKey(context.Context, string) (string, error) {
	return "hpke-p256-sha256-aesgcm256-auth-v1:test", nil
}

func (f *fakePerPeerMeshExchangeBackend) PushSelfHost(context.Context, applecloud.CloudHostCard) error {
	return nil
}

func (f *fakePerPeerMeshExchangeBackend) PutSelfHostSecrets(context.Context, string, string, string, string) error {
	return nil
}

func (f *fakePerPeerMeshExchangeBackend) RemoveSelfHost(context.Context, string, string) error {
	return nil
}

func (f *fakePerPeerMeshExchangeBackend) PendingPeerCredentialRequests(
	_ context.Context,
	_, _ string,
) ([]applecloud.CloudCredentialRequest, error) {
	return nil, nil
}

func (f *fakePerPeerMeshExchangeBackend) SyncPeerCredentialGrants(
	_ context.Context,
	_, _ string,
	_ []applecloud.CloudPeerGrantInput,
) error {
	return nil
}

func (f *fakePerPeerMeshExchangeBackend) VerifyPeerCredentialRequest(
	_ context.Context,
	_, _, requesterHostID string,
) (applecloud.CloudCredentialRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req, ok := f.requests[requesterHostID]; ok {
		return req, nil
	}
	return applecloud.CloudCredentialRequest{}, nil
}

func (f *fakePerPeerMeshExchangeBackend) IssuePeerCredentialGrant(
	_ context.Context,
	hostID, tlsFP, token, _ string,
	requesterHostID string,
) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.requests[requesterHostID]; !ok || strings.TrimSpace(token) == "" || strings.TrimSpace(tlsFP) == "" || strings.TrimSpace(hostID) == "" {
		return "", nil
	}
	if f.issuedTokens == nil {
		f.issuedTokens = map[string]string{}
	}
	f.issuedTokens[requesterHostID] = token
	return `{"version":1,"peer":"` + requesterHostID + `"}`, nil
}

func TestICloudDirectCredentialExchangePerPeerDeviceNames(t *testing.T) {
	dir := t.TempDir()
	peer1 := "client:11111111111111111111111111111111"
	peer2 := "client:22222222222222222222222222222222"
	fake := &fakePerPeerMeshExchangeBackend{
		accountScope: "acct-scope-per-peer",
		requests: map[string]applecloud.CloudCredentialRequest{
			peer1: {RequesterHostID: peer1, RequesterLabel: "iPhone 16 Pro", RequestedAtUnix: 100},
			peer2: {RequesterHostID: peer2, RequesterLabel: "", RequestedAtUnix: 101},
		},
	}
	srv, err := NewServer(Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
		AppleCloudStatus: fake.Status,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.meshBackend = fake
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	ctx, ctxCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer ctxCancel()
	cli, boot := waitConnectLocal(t, ctx, dir, srv.cfg.Endpoint)
	defer cli.Close(ctx)

	deadline := time.Now().Add(3 * time.Second)
	var lanEP, fp string
	for time.Now().Before(deadline) {
		st, sErr := cli.ServerStatus(ctx)
		if sErr == nil && len(st.Network.LANAddresses) > 0 && st.Network.TLSFingerprint != "" {
			lanEP = st.Network.LANAddresses[0]
			fp = st.Network.TLSFingerprint
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Unverified requester must be rejected without creating any paired client entry.
	if _, err := ExchangeICloudCredentialGrant(ctx, []string{lanEP}, fp, "", "client:deadbeefdeadbeefdeadbeefdeadbeef", boot.ServerStatus.HostID, "Attacker"); err == nil {
		t.Fatal("expected unverified requester to fail")
	}
	if list, err := cli.ListPairedClients(ctx); err != nil || len(list) != 0 {
		t.Fatalf("unverified requester polluted paired clients: err=%v list=%+v", err, list)
	}

	// Peer 1 uses the CloudKit-verified device name.
	if _, err := ExchangeICloudCredentialGrant(ctx, []string{lanEP}, fp, "", peer1, boot.ServerStatus.HostID, "Fallback"); err != nil {
		t.Fatalf("peer1 exchange failed: %v", err)
	}
	// Peer 2 had no label in CloudKit request, so it falls back to HTTP requester_label.
	if _, err := ExchangeICloudCredentialGrant(ctx, []string{lanEP}, fp, "", peer2, boot.ServerStatus.HostID, "MacBook Air"); err != nil {
		t.Fatalf("peer2 exchange failed: %v", err)
	}
	// Repeating exchange for peer 1 reuses the same credential instead of duplicating.
	if _, err := ExchangeICloudCredentialGrant(ctx, []string{lanEP}, fp, "", peer1, boot.ServerStatus.HostID, "Fallback"); err != nil {
		t.Fatalf("peer1 repeat exchange failed: %v", err)
	}

	list, err := cli.ListPairedClients(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("paired clients = %+v (err=%v), want 2 per-device entries", list, err)
	}
	byPeer := map[string]PairedClientSummary{}
	for _, item := range list {
		byPeer[item.ICloudPeerID] = item
	}
	if byPeer[peer1].Label != "iPhone 16 Pro" {
		t.Fatalf("peer1 label = %q, want iPhone 16 Pro", byPeer[peer1].Label)
	}
	if byPeer[peer2].Label != "MacBook Air" {
		t.Fatalf("peer2 label = %q, want MacBook Air", byPeer[peer2].Label)
	}
	fake.mu.Lock()
	tok1 := fake.issuedTokens[peer1]
	tok2 := fake.issuedTokens[peer2]
	fake.mu.Unlock()
	if tok1 == "" || tok2 == "" || tok1 == tok2 {
		t.Fatalf("expected distinct per-peer tokens, got tok1=%q tok2=%q", tok1, tok2)
	}
}
