//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/ed25519"
	"slices"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestManualPairingReplacesSameDevice(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{DirectListenAddr: "127.0.0.1:0"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	owner, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dir, SocketPath: srv.cfg.SocketPath}})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	pairing := srv.transports.pairing
	oldToken, old, err := pairing.mint("Kong Mobile")
	if err != nil {
		t.Fatal(err)
	}
	_, unrecognized, err := pairing.mint("Kong Mobile")
	if err != nil {
		t.Fatal(err)
	}
	icloudToken, shared, _, err := pairing.ensureSharedICloudToken("iCloud Mesh", "")
	if err != nil {
		t.Fatal(err)
	}
	key := newPairingDeviceTestKey(t)
	unrelatedKey := newPairingDeviceTestKey(t)
	first, err := owner.CreatePairing(ctx)
	if err != nil || len(first.Bundle.Endpoints) == 0 {
		t.Fatalf("create first invitation: %v", err)
	}
	opts := kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: t.TempDir()}, Endpoint: first.Bundle.Endpoints[0],
		TLSFingerprint: first.Bundle.TLSFP, ClientLabel: "iPhone", ClientKind: "app",
	}
	connect := func(token string, disconnected chan<- error) (*kongrpc.Client, error) {
		opt := opts
		opt.BearerToken = token
		opt.PairingDevice = kongproto.SignPairingDevice(key, kongproto.PairingProofConnection, token)
		if disconnected != nil {
			opt.OnDisconnect = func(err error) { disconnected <- err }
		}
		return kongrpc.ConnectControl(ctx, opt)
	}
	disconnected := make(chan error, 1)
	legacy, err := connect(oldToken, disconnected)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close(ctx)
	// The first RPC is served only after the authenticated hello is processed.
	if _, err := legacy.GetStatus(ctx); err != nil {
		t.Fatal(err)
	}
	cloudClient, err := connect(icloudToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cloudClient.Close(ctx)
	if _, err := cloudClient.GetStatus(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := pairing.setDesktopPermissions(old.ID, true, true); err != nil || !ok {
		t.Fatalf("set old permissions: %v", err)
	}
	rec, err := kongrpc.ExchangePairingBundle(ctx, first.Bundle, "iPhone",
		kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, first.Bundle.Token))
	if err != nil || rec.Token == oldToken {
		t.Fatalf("repeat code pairing did not issue a new token: %v", err)
	}
	select {
	case <-disconnected:
	case <-ctx.Done():
		t.Fatal("previous connection was not closed")
	}
	if stale, err := connect(oldToken, nil); err == nil {
		stale.Close(ctx)
		t.Fatal("previous token still authenticates")
	}
	newCred, ok := pairing.authenticateInfo(rec.Token)
	if !ok || newCred.ID == old.ID || newCred.HostScreenView || newCred.HostDesktopControl {
		t.Fatal("replacement must have its own credential and default permissions")
	}

	sameName, err := owner.CreatePairing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := kongrpc.ExchangePairingBundle(ctx, sameName.Bundle, "iPhone",
		kongproto.SignPairingDevice(unrelatedKey, kongproto.PairingProofExchange, sameName.Bundle.Token))
	if err != nil {
		t.Fatal(err)
	}
	otherCred, ok := pairing.authenticateInfo(other.Token)
	if !ok {
		t.Fatal("another device with the same name could not pair")
	}

	pin, err := owner.CreatePairing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := kongrpc.ExchangePairingPIN(ctx, opts.Endpoint, opts.TLSFingerprint, pin.PIN, "Travel iPhone",
		kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, pin.PIN))
	if err != nil || rotated.Token == rec.Token {
		t.Fatalf("PIN did not replace the prior code pairing: %v", err)
	}
	expectPairedDeviceReplacement(t, dir, owner, ctx, rotated.Token, rec.Token, shared.ID, unrecognized.ID, otherCred.ID)
}

func newPairingDeviceTestKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func expectPairedDeviceReplacement(t *testing.T, dir string, owner *kongrpc.Client, ctx context.Context, token, staleToken string, untouched ...string) {
	t.Helper()
	reloaded := newPairingService(dir)
	if reloaded.loadErr != nil {
		t.Fatal(reloaded.loadErr)
	}
	defer reloaded.db.Close()
	cred, ok := reloaded.authenticateInfo(token)
	if !ok || cred.PairingDeviceKey == "" || cred.Label != "Travel iPhone" {
		t.Fatal("new pairing and its device key must survive loading from disk")
	}
	if reloaded.authenticate(staleToken) != "" {
		t.Fatal("the previously rotated token is still stored")
	}
	list, err := owner.ListPairedClients(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, item := range list {
		got = append(got, item.ID)
	}
	want := append(untouched, cred.ID)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("replacement must leave only the new record and unrelated devices: got %d rows, want %d", len(got), len(want))
	}
}

func TestManualPairingReplacementKeepsOldTokenOnError(t *testing.T) {
	p := newPairingService(t.TempDir())
	if p.loadErr != nil {
		t.Fatal(p.loadErr)
	}
	defer p.db.Close()
	key := newPairingDeviceTestKey(t)
	card := kongproto.HostCard{HostID: "test-host", Label: "Kong", Endpoints: []string{"https://127.0.0.1:8421"}}
	first, err := p.create(card)
	if err != nil {
		t.Fatal(err)
	}
	oldProof := kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, first.Bundle.Token)
	token, old, _, err := p.exchangeSummary(first.Bundle.Token, "iPhone", oldProof)
	if err != nil {
		t.Fatal(err)
	}
	next, err := p.create(card)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := p.exchangeSummary(next.Bundle.Token, "iPhone", oldProof); err == nil {
		t.Fatal("a signature for another invitation cannot replace a pairing")
	}
	proof := kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, next.Bundle.Token)
	p.db.SetFailWritesForTest(true)
	if _, _, _, err := p.exchangeSummary(next.Bundle.Token, "iPhone", proof); err == nil {
		t.Fatal("expected the simulated write failure to abort replacement")
	}
	p.db.SetFailWritesForTest(false)
	if p.authenticate(token) != old.ID {
		t.Fatal("failed replacement must keep the original token")
	}
	if _, _, replaced, err := p.exchangeSummary(next.Bundle.Token, "iPhone", proof); err != nil || !slices.Equal(replaced, []string{old.ID}) {
		t.Fatalf("retry the same invitation: %v", err)
	}
	if _, _, _, err := p.exchangeSummary(next.Bundle.Token, "iPhone", proof); err == nil {
		t.Fatal("a successful exchange must still consume the invitation")
	}
}
