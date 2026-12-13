//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// autoPairLinkPrincipal is a device that reached this computer on its device
// link and holds nothing else.
func autoPairLinkPrincipal(deviceKey, path string) kongproto.Principal {
	return kongproto.Principal{
		Kind:       "anonymous",
		Admission:  kongproto.AdmissionAnonymous,
		Transport:  "link",
		Path:       path,
		RemoteAddr: "p2p://" + deviceKey,
	}
}

// autoPairProof is a device's proof of its pairing key for an automatic
// pairing request to hostID.
func autoPairProof(t *testing.T, hostID string, key ed25519.PrivateKey) *kongproto.PairingDeviceProof {
	t.Helper()
	hostID = strings.TrimSpace(hostID)
	proof := kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, hostID)
	if proof.VerifiedKey(kongproto.PairingProofExchange, hostID) == "" {
		t.Fatal("test device proof is invalid")
	}
	return proof
}

func serveAutoPair(t *testing.T, srv *Server, linkDeviceKey, linkPath, bearer string, device *kongproto.PairingDeviceProof) (int, kongproto.PairExchangeResult) {
	t.Helper()
	body, err := json.Marshal(kongproto.PairExchangeInput{Label: "Test Phone"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/pair/auto", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if device != nil {
		req.Header.Set(kongproto.PairingDeviceHeader, device.HeaderValue())
	}
	p := autoPairLinkPrincipal(linkDeviceKey, linkPath)
	req = req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, p))
	w := httptest.NewRecorder()
	srv.handlePairAuto(w, req, p)
	var out kongproto.PairExchangeResult
	if w.Code == http.StatusOK {
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, out
}

func TestAutoPairRefusesALinkThatHoldsNoCredential(t *testing.T) {
	for i, path := range []string{"lan", "tailnet", "relay", "direct"} {
		t.Run(path, func(t *testing.T) {
			srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
			key := strings.Repeat(fmt.Sprintf("%02x", 0x7e+i), 32)
			for _, bearer := range []string{"", strings.Repeat("00", 32)} {
				if code, _ := serveAutoPair(t, srv, key, path, bearer, nil); code != http.StatusForbidden {
					t.Fatalf("auto pair status without a credential = %d, want 403", code)
				}
			}
			if list, err := srv.transports.pairing.list(); err != nil || len(list) != 0 {
				t.Fatalf("a link that holds no credential paired a device: %+v, err = %v", list, err)
			}
		})
	}
}

// TestAutoPairIgnoresASessionCookie checks that only a credential in the
// Authorization header stands for the caller. A browser can attach its
// session cookie to a request it did not mean to make.
func TestAutoPairIgnoresASessionCookie(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	browserToken, _, err := srv.transports.pairing.mint("Browser session")
	if err != nil {
		t.Fatal(err)
	}
	h := srv.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
		return autoPairLinkPrincipal(strings.Repeat("be", 32), "lan"), nil
	})
	body, err := json.Marshal(kongproto.PairExchangeInput{Label: "Test Phone"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/pair/auto", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: sessionCookieHTTP, Value: browserToken})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("auto pair status with a session cookie = %d %s, want 403", w.Code, w.Body.String())
	}
	if list, err := srv.transports.pairing.list(); err != nil || len(list) != 1 {
		t.Fatalf("a session cookie must not pair a device: %+v, err = %v", list, err)
	}
}

func TestAutoPairWithTheSharedICloudCredential(t *testing.T) {
	for i, path := range []string{"lan", "tailnet", "relay", "direct"} {
		t.Run(path, func(t *testing.T) {
			srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
			sharedToken, shared, _, err := srv.transports.pairing.ensureSharedICloudToken("iCloud Mesh", "")
			if err != nil || !shared.IsSharedICloud() {
				t.Fatalf("shared iCloud credential: %+v, %v", shared, err)
			}
			key := strings.Repeat(fmt.Sprintf("%02x", 0x7e+i), 32)
			code, out := serveAutoPair(t, srv, key, path, sharedToken, nil)
			if code != http.StatusOK {
				t.Fatalf("auto pair status = %d, want 200", code)
			}
			cred, ok := srv.transports.pairing.authenticateInfo(out.AccessToken)
			if !ok || !cred.HostScreenView || !cred.HostDesktopControl || !cred.RemoteExec {
				t.Fatalf("auto pair credential = %+v, want view, control and command execution", cred)
			}
			if cred.Kind != "icloud" || cred.isSharedICloud() || cred.PairingDeviceKey != autoPairDeviceKeyPrefix+"iroh:"+key || cred.LinkEndpoint != key {
				t.Fatalf("credential = %+v, want a device-bound iCloud credential named by the link", cred)
			}
		})
	}
}

func TestAutoPairOverRealLANLink(t *testing.T) {
	dialer, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	host, _, hostCard := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if _, err := kongrpc.AutoPairRemoteDesktop(ctx, hostCard, "Test Mac", "", nil, dialer.pairingLink); !errors.Is(err, kongrpc.ErrPairingRejected) {
		t.Fatalf("a device that holds no credential on the host must be refused, got %v", err)
	}
	if list, err := host.transports.pairing.list(); err != nil || len(list) != 0 {
		t.Fatalf("the refused request still paired the device: %+v, err = %v", list, err)
	}

	sharedToken, _, _, err := host.transports.pairing.ensureSharedICloudToken("iCloud Mesh", "")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := kongrpc.AutoPairRemoteDesktop(ctx, hostCard, "Test Mac", sharedToken, nil, dialer.pairingLink)
	if err != nil {
		t.Fatalf("auto pair over the device link: %v", err)
	}
	cred, ok := host.transports.pairing.authenticateInfo(rec.Token)
	if !ok || !cred.HostScreenView || !cred.HostDesktopControl || !cred.RemoteExec || cred.Kind != "icloud" {
		t.Fatalf("auto pair credential = %+v, want a device-bound iCloud credential with every grant", cred)
	}
}

// TestAutoPairWithATailnetCredential covers a device the tailnet introduced.
// Its mesh credential stands for it over the link, and it holds no grant to
// pass on until the owner gives the peer one.
func TestAutoPairWithATailnetCredential(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	pairing := srv.transports.pairing
	meshToken, mesh, err := pairing.ensureTailscalePeerToken("hostid:aaa", "Tailnet Mac")
	if err != nil {
		t.Fatal(err)
	}
	if mesh.HostScreenView || mesh.HostDesktopControl || mesh.RemoteExec {
		t.Fatalf("a new mesh credential must start without any grant: %+v", mesh)
	}

	endpoint := strings.Repeat("af", 32)
	code, out := serveAutoPair(t, srv, endpoint, "tailnet", meshToken, nil)
	if code != http.StatusOK {
		t.Fatalf("auto pair status = %d, want 200", code)
	}
	cred, ok := pairing.authenticateInfo(out.AccessToken)
	if !ok || cred.Kind != "paired" || cred.HostScreenView || cred.HostDesktopControl || cred.RemoteExec {
		t.Fatalf("auto pair credential = %+v (ok = %v), want a paired credential without any grant", cred, ok)
	}
	if cred.LinkEndpoint != endpoint || cred.PairingDeviceKey != autoPairLinkKeyPrefix+endpoint {
		t.Fatalf("auto pair credential = %+v, want it named by the link %q", cred, endpoint)
	}
	meshCred, ok := pairing.authenticateInfo(meshToken)
	if !ok || meshCred.Kind != "tailscale" {
		t.Fatalf("the tailnet credential must remain valid: %+v (ok = %v)", meshCred, ok)
	}
	if list, err := pairing.list(); err != nil || len(list) != 2 {
		t.Fatalf("credentials = %+v, err = %v, want the mesh credential and the paired one", list, err)
	}
}

func TestAutoPairReplacesRepeatedDeviceCredentials(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	pairing := srv.transports.pairing
	earlierToken, earlier, err := pairing.mint("Travel iPad")
	if err != nil {
		t.Fatal(err)
	}
	proof := autoPairProof(t, srv.hostID, newPairingDeviceTestKey(t))
	proofKey := proof.VerifiedKey(kongproto.PairingProofExchange, srv.hostID)
	endpoint := strings.Repeat("ab", 32)

	code, first := serveAutoPair(t, srv, endpoint, "relay", earlierToken, proof)
	if code != http.StatusOK {
		t.Fatalf("first auto pair status = %d, want 200", code)
	}
	cred, ok := pairing.authenticateInfo(first.AccessToken)
	if !ok || cred.PairingDeviceKey != autoPairDeviceKeyPrefix+proofKey || cred.LinkEndpoint != endpoint {
		t.Fatalf("credential = %+v, want key %q on link %q", cred, autoPairDeviceKeyPrefix+proofKey, endpoint)
	}
	if _, ok := pairing.authenticateInfo(earlierToken); ok || earlier.ID == "" {
		t.Fatal("the credential the device re-paired with must take its place")
	}

	// The device may later show only its link. It is still the same device,
	// and keeps the key it proved before.
	code, second := serveAutoPair(t, srv, endpoint, "relay", first.AccessToken, nil)
	if code != http.StatusOK {
		t.Fatalf("second auto pair status = %d, want 200", code)
	}
	if second.AccessToken == first.AccessToken {
		t.Fatal("a repeated auto pair must issue a new token")
	}
	if _, ok := pairing.authenticateInfo(first.AccessToken); ok {
		t.Fatal("a repeated auto pair must replace the previous credential")
	}
	kept, ok := pairing.authenticateInfo(second.AccessToken)
	if !ok || kept.PairingDeviceKey != autoPairDeviceKeyPrefix+proofKey {
		t.Fatalf("credential = %+v, want the device key it proved before", kept)
	}
}

func TestAutoPairRequiresDeviceLink(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	body, _ := json.Marshal(kongproto.PairExchangeInput{Label: "Phone"})
	req := httptest.NewRequest(http.MethodPost, "/api/pair/auto", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	p := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tsnet", Path: "tailscale"}
	req = req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, p))
	w := httptest.NewRecorder()
	srv.handlePairAuto(w, req, p)
	if w.Code != http.StatusForbidden {
		t.Fatalf("auto pair status = %d, want 403", w.Code)
	}
}

// TestAutoPairKeepsTheGrantsTheOwnerTurnedOff covers a device the owner
// stripped of every grant. It must not get one back by asking again, with
// its own credential or with the shared credential of the owner's iCloud
// account, on either of its links, with or without its device key.
func TestAutoPairKeepsTheGrantsTheOwnerTurnedOff(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	pairing := srv.transports.pairing
	sharedToken, shared, _, err := pairing.ensureSharedICloudToken("iCloud Mesh", "")
	if err != nil || !shared.IsSharedICloud() {
		t.Fatalf("shared iCloud credential: %+v, %v", shared, err)
	}
	proof := autoPairProof(t, srv.hostID, newPairingDeviceTestKey(t))
	firstLink, secondLink := strings.Repeat("ab", 32), strings.Repeat("cd", 32)

	code, first := serveAutoPair(t, srv, firstLink, "lan", sharedToken, proof)
	if code != http.StatusOK {
		t.Fatalf("first auto pair status = %d, want 200", code)
	}
	issued, ok := pairing.authenticateInfo(first.AccessToken)
	if !ok {
		t.Fatal("the first auto pair issued no credential")
	}
	turnOffEveryGrant(t, pairing, issued.ID)

	own := first.AccessToken
	steps := []struct {
		name     string
		bearer   func() string
		endpoint string
		proof    *kongproto.PairingDeviceProof
	}{
		{"the same link with its own credential", func() string { return own }, firstLink, proof},
		{"the same link without its key", func() string { return own }, firstLink, nil},
		{"a new link with its key", func() string { return own }, secondLink, proof},
		{"the owner's iCloud account on the first link", func() string { return sharedToken }, firstLink, nil},
		{"the owner's iCloud account with its key", func() string { return sharedToken }, secondLink, proof},
	}
	for _, step := range steps {
		code, out := serveAutoPair(t, srv, step.endpoint, "lan", step.bearer(), step.proof)
		if code != http.StatusOK {
			t.Fatalf("%s: auto pair status = %d, want 200", step.name, code)
		}
		cred, ok := pairing.authenticateInfo(out.AccessToken)
		if !ok || cred.HostScreenView || cred.HostDesktopControl || cred.RemoteExec {
			t.Fatalf("%s: asking again gave back a grant the owner turned off: %+v (ok = %v)", step.name, cred, ok)
		}
		own = out.AccessToken
	}
}

func TestAutoPairFromSharedICloudGetsIndependentDeviceCredentials(t *testing.T) {
	dir := t.TempDir()
	pairing := newPairingService(dir)
	sharedToken, shared, _, err := pairing.ensureSharedICloudToken("iCloud Mesh", "")
	if err != nil {
		t.Fatal(err)
	}
	if !shared.IsSharedICloud() {
		t.Fatalf("shared credential = %+v, want shared iCloud", shared)
	}
	sponsor, ok := pairing.authenticateInfo(sharedToken)
	if !ok {
		t.Fatal("the shared iCloud credential does not authenticate")
	}
	firstKey := newPairingDeviceTestKey(t)
	firstProof := kongproto.SignPairingDevice(firstKey, kongproto.PairingProofExchange, "host-1")
	firstProofKey := firstProof.VerifiedKey(kongproto.PairingProofExchange, "host-1")
	if firstProofKey == "" {
		t.Fatal("test device proof is invalid")
	}
	firstToken, first, replaced, err := pairing.ensureAutoPeerToken(autoPairRequest{
		sponsor: sponsor, endpoint: strings.Repeat("ac", 32), proofKey: firstProofKey, label: "Travel iPad",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(replaced) != 0 || first.Kind != "icloud" || first.IsSharedICloud() || first.ICloudPeerID == "" {
		t.Fatalf("first device credential = %+v replaced=%v, want device-bound iCloud", first, replaced)
	}
	if !first.HostScreenView || !first.HostDesktopControl || !first.RemoteExec {
		t.Fatalf("first device grants = %+v, want all three", first)
	}
	if _, _, err := pairing.setDesktopPermissions(first.ID, false, false); err != nil {
		t.Fatal(err)
	}

	secondToken, second, replaced, err := pairing.ensureAutoPeerToken(autoPairRequest{
		sponsor: sponsor, endpoint: strings.Repeat("ac", 32), proofKey: firstProofKey, label: "Travel iPad",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(replaced) != 1 || replaced[0] != first.ID {
		t.Fatalf("replacement = %v, want the same device credential %s", replaced, first.ID)
	}
	if second.HostScreenView || second.HostDesktopControl {
		t.Fatalf("re-pair restored a disabled grant: %+v", second)
	}
	if _, ok := pairing.markAuthenticated(firstToken); ok {
		t.Fatal("the replaced device token must stop authenticating")
	}
	if _, ok := pairing.markAuthenticated(sharedToken); !ok {
		t.Fatal("the shared iCloud credential must remain valid")
	}

	otherKey := newPairingDeviceTestKey(t)
	otherProof := kongproto.SignPairingDevice(otherKey, kongproto.PairingProofExchange, "host-1")
	otherProofKey := otherProof.VerifiedKey(kongproto.PairingProofExchange, "host-1")
	if otherProofKey == "" {
		t.Fatal("test device proof is invalid")
	}
	_, other, _, err := pairing.ensureAutoPeerToken(autoPairRequest{
		sponsor: sponsor, endpoint: strings.Repeat("ad", 32), proofKey: otherProofKey, label: "Work iPhone",
	})
	if err != nil {
		t.Fatal(err)
	}
	if other.ID == second.ID || other.ICloudPeerID == second.ICloudPeerID {
		t.Fatalf("two devices share one credential: second=%+v other=%+v", second, other)
	}
	if !other.HostScreenView || !other.HostDesktopControl || !other.RemoteExec {
		t.Fatalf("the second device must start with its own grants: %+v", other)
	}
	if secondToken == "" {
		t.Fatal("second token is empty")
	}

	if err := pairing.db.Close(); err != nil {
		t.Fatal(err)
	}
	reloaded := newPairingService(dir)
	defer reloaded.db.Close()
	list, err := reloaded.list()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("reloaded credentials = %+v, want shared plus two devices", list)
	}
	byID := make(map[string]kongproto.PairedClientSummary, len(list))
	for _, cred := range list {
		byID[cred.ID] = cred
	}
	if !byID[shared.ID].IsSharedICloud() {
		t.Fatalf("shared credential did not survive reload: %+v", byID[shared.ID])
	}
	if cred, ok := byID[second.ID]; !ok || cred.IsSharedICloud() || cred.HostScreenView {
		t.Fatalf("device credential after reload = %+v (ok=%v)", cred, ok)
	}
	if cred, ok := byID[other.ID]; !ok || cred.IsSharedICloud() || !cred.HostScreenView {
		t.Fatalf("second device credential after reload = %+v (ok=%v)", cred, ok)
	}
}

func TestAutoPairHandlerBindsSharedICloudToEachDevice(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	sharedToken, shared, _, err := srv.transports.pairing.ensureSharedICloudToken("iCloud Mesh", "")
	if err != nil {
		t.Fatal(err)
	}
	if !shared.IsSharedICloud() {
		t.Fatalf("shared credential = %+v, want shared iCloud", shared)
	}
	newProof := func() (*kongproto.PairingDeviceProof, string) {
		proof := autoPairProof(t, srv.hostID, newPairingDeviceTestKey(t))
		return proof, proof.VerifiedKey(kongproto.PairingProofExchange, srv.hostID)
	}
	firstProof, firstKey := newProof()
	code, firstOut := serveAutoPair(t, srv, strings.Repeat("ba", 32), "relay", sharedToken, firstProof)
	if code != http.StatusOK {
		t.Fatalf("first auto pair status = %d, want 200", code)
	}
	first, ok := srv.transports.pairing.authenticateInfo(firstOut.AccessToken)
	if !ok || first.isSharedICloud() || first.Kind != "icloud" || first.ICloudPeerID != firstKey {
		t.Fatalf("first credential = %+v (ok=%v), want device-bound iCloud", first, ok)
	}
	if list, err := srv.transports.pairing.list(); err != nil {
		t.Fatal(err)
	} else {
		found := false
		for _, entry := range list {
			if entry.ID == first.ID {
				found = true
				if !entry.AutoPaired {
					t.Fatalf("auto-paired device summary = %+v, want AutoPaired", entry)
				}
			}
		}
		if !found {
			t.Fatalf("auto-paired credential %s missing from list %+v", first.ID, list)
		}
	}

	secondProof, secondKey := newProof()
	code, secondOut := serveAutoPair(t, srv, strings.Repeat("bb", 32), "relay", sharedToken, secondProof)
	if code != http.StatusOK {
		t.Fatalf("second auto pair status = %d, want 200", code)
	}
	second, ok := srv.transports.pairing.authenticateInfo(secondOut.AccessToken)
	if !ok || second.isSharedICloud() || second.Kind != "icloud" || second.ICloudPeerID != secondKey {
		t.Fatalf("second credential = %+v (ok=%v), want its own device-bound iCloud", second, ok)
	}
	if first.ID == second.ID {
		t.Fatalf("two physical devices share the credential %s", first.ID)
	}
	if cred, ok := srv.transports.pairing.authenticateInfo(sharedToken); !ok || !cred.isSharedICloud() {
		t.Fatalf("the shared iCloud credential must remain the account bootstrap: %+v (ok=%v)", cred, ok)
	}
}
