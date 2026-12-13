//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestManualPairingReplacesSameDevice(t *testing.T) {
	srv, dir, _ := startLinkedTestServer(t, daemonctl.Config{})
	// The phone reaches the server on its device link; every link stream is
	// served by this handler.
	linkSrv := httptest.NewServer(srv.remoteServeHandler(srv.authorizeLinkRequest))
	defer linkSrv.Close()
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
	if err != nil || first.Bundle.Card == nil {
		t.Fatalf("create first invitation: %v", err)
	}
	opts := kongrpc.ClientOptions{
		Config: daemonctl.Config{StateDir: t.TempDir()}, Endpoint: linkSrv.URL,
		ClientLabel: "iPhone", ClientKind: "app",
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
	rec, err := pairExchangeOverLink(ctx, linkSrv.URL, kongproto.PairExchangeInput{Token: first.Bundle.Token, Label: "iPhone"},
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
	if !ok || newCred.ID == old.ID || !newCred.HostScreenView || !newCred.HostDesktopControl {
		t.Fatal("replacement must have its own credential and inherit the device's enabled permissions")
	}

	sameName, err := owner.CreatePairing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := pairExchangeOverLink(ctx, linkSrv.URL, kongproto.PairExchangeInput{Token: sameName.Bundle.Token, Label: "iPhone"},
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
	// A PIN is redeemed only on a local path.
	rotated, err := pairExchangeOnLocalLink(srv, kongproto.PairExchangeInput{PIN: pin.PIN, Label: "Travel iPhone"},
		kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, pin.PIN))
	if err != nil || rotated.Token == rec.Token {
		t.Fatalf("PIN did not replace the prior code pairing: %v", err)
	}
	expectPairedDeviceReplacement(t, dir, owner, ctx, rotated.Token, rec.Token, shared.ID, unrecognized.ID, otherCred.ID)
}

// pairedToken is the token a pairing exchange issued.
type pairedToken struct{ Token string }

// pairExchangeOverLink posts a pairing exchange the way a device does on its
// link, with its signed device proof.
func pairExchangeOverLink(ctx context.Context, baseURL string, in kongproto.PairExchangeInput, device *kongproto.PairingDeviceProof) (pairedToken, error) {
	body, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/pair/exchange", bytes.NewReader(body))
	if err != nil {
		return pairedToken{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if device != nil {
		req.Header.Set(kongproto.PairingDeviceHeader, device.HeaderValue())
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return pairedToken{}, err
	}
	defer resp.Body.Close()
	var out kongproto.PairExchangeResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		return pairedToken{}, fmt.Errorf("pair exchange: %s (%v)", resp.Status, err)
	}
	return pairedToken{Token: out.AccessToken}, nil
}

// pairExchangeOnLocalLink runs a pairing exchange as if it arrived on a link
// whose path is the local network.
func pairExchangeOnLocalLink(srv *Server, in kongproto.PairExchangeInput, device *kongproto.PairingDeviceProof) (pairedToken, error) {
	body, _ := json.Marshal(in)
	req := httptest.NewRequest(http.MethodPost, "/api/pair/exchange", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if device != nil {
		req.Header.Set(kongproto.PairingDeviceHeader, device.HeaderValue())
	}
	p := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "link", Path: "lan"}
	req = req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, p))
	w := httptest.NewRecorder()
	srv.handlePairExchange(w, req)
	var out kongproto.PairExchangeResult
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil || w.Code != http.StatusOK || out.AccessToken == "" {
		return pairedToken{}, fmt.Errorf("pair exchange: %d (%v)", w.Code, err)
	}
	return pairedToken{Token: out.AccessToken}, nil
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
	card := testPairingCard("Kong")
	first, err := p.create(card, fullDeviceGrants())
	if err != nil {
		t.Fatal(err)
	}
	oldProof := kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, first.Bundle.Token)
	token, old, _, err := p.exchangeSummary(first.Bundle.Token, "iPhone", oldProof, "")
	if err != nil {
		t.Fatal(err)
	}
	next, err := p.create(card, fullDeviceGrants())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := p.exchangeSummary(next.Bundle.Token, "iPhone", oldProof, ""); err == nil {
		t.Fatal("a signature for another invitation cannot replace a pairing")
	}
	proof := kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, next.Bundle.Token)
	p.db.SetFailWritesForTest(true)
	if _, _, _, err := p.exchangeSummary(next.Bundle.Token, "iPhone", proof, ""); err == nil {
		t.Fatal("expected the simulated write failure to abort replacement")
	}
	p.db.SetFailWritesForTest(false)
	if p.authenticate(token) != old.ID {
		t.Fatal("failed replacement must keep the original token")
	}
	if _, _, replaced, err := p.exchangeSummary(next.Bundle.Token, "iPhone", proof, ""); err != nil || !slices.Equal(replaced, []string{old.ID}) {
		t.Fatalf("retry the same invitation: %v", err)
	}
	if _, _, _, err := p.exchangeSummary(next.Bundle.Token, "iPhone", proof, ""); err == nil {
		t.Fatal("a successful exchange must still consume the invitation")
	}
}
