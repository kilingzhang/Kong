//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

func pairedPrincipal(clientID string) kongproto.Principal {
	return kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		Admission:      kongproto.AdmissionPairedBearer,
		PairedClientID: clientID,
	}
}

func localTestPrincipal() kongproto.Principal {
	uid := os.Getuid()
	return kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}
}

// turnOffEveryGrant leaves a device paired with nothing allowed.
func turnOffEveryGrant(t *testing.T, pairing *pairingService, id string) {
	t.Helper()
	if _, _, err := pairing.setDesktopPermissions(id, false, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pairing.setRemoteExec(id, false); err != nil {
		t.Fatal(err)
	}
}

// redeemPairingCode redeems a pending pairing code with its PIN on a local
// network link, from the device that speaks on endpoint, and returns the
// credential the device receives.
func redeemPairingCode(t *testing.T, srv *Server, info kongproto.PairingInfo, device *kongproto.PairingDeviceProof, endpoint string) pairedCredential {
	t.Helper()
	body, err := json.Marshal(kongproto.PairExchangeInput{PIN: info.PIN, Label: "New device"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/pair/exchange", bytes.NewReader(body))
	if device != nil {
		req.Header.Set(kongproto.PairingDeviceHeader, device.HeaderValue())
	}
	p := autoPairLinkPrincipal(endpoint, "lan")
	req = req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, p))
	w := httptest.NewRecorder()
	srv.handlePairExchange(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("pair exchange status = %d %s", w.Code, w.Body.String())
	}
	var out kongproto.PairExchangeResult
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	cred, ok := srv.transports.pairing.authenticateInfo(out.AccessToken)
	if !ok {
		t.Fatal("the pairing code issued no credential")
	}
	return cred
}

// TestPairingCodeHandsOutOnlyWhatItsCreatorHolds covers a paired device that
// opens a pairing session itself. Before, the code it received handed out
// every grant, which undid the permissions the owner had turned off.
func TestPairingCodeHandsOutOnlyWhatItsCreatorHolds(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	pairing := srv.transports.pairing
	_, restricted, err := pairing.mint("Restricted tablet")
	if err != nil {
		t.Fatal(err)
	}
	turnOffEveryGrant(t, pairing, restricted.ID)

	cases := []struct {
		name       string
		caller     kongproto.Principal
		everyGrant bool
	}{
		{"a paired device with every grant off", pairedPrincipal(restricted.ID), false},
		{
			"a device known to the tailnet only",
			kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionTailscale, TailnetLogin: "someone@example.com"},
			false,
		},
		{"the local owner", localTestPrincipal(), true},
	}
	for i, tc := range cases {
		// Each case is another device, with its own key and its own link.
		deviceKey := newPairingDeviceTestKey(t)
		endpoint := strings.Repeat(fmt.Sprintf("%02x", 0x10+i), 32)
		for _, withKey := range []bool{false, true} {
			name := tc.name + " without a device key"
			if withKey {
				name = tc.name + " with a device key"
			}
			t.Run(name, func(t *testing.T) {
				raw, apiErr := srv.dispatchManagement(context.Background(), &clientState{ID: "caller", Principal: tc.caller}, tc.caller, "management.pairing.create", nil)
				if apiErr != nil {
					t.Fatalf("opening a pairing session: %v", apiErr)
				}
				var info kongproto.PairingInfo
				if err := json.Unmarshal(raw, &info); err != nil || info.PIN == "" {
					t.Fatalf("pairing info = %s, err = %v", raw, err)
				}
				var device *kongproto.PairingDeviceProof
				if withKey {
					device = kongproto.SignPairingDevice(deviceKey, kongproto.PairingProofExchange, info.PIN)
				}
				cred := redeemPairingCode(t, srv, info, device, endpoint)
				if cred.HostScreenView != tc.everyGrant || cred.HostDesktopControl != tc.everyGrant || cred.RemoteExec != tc.everyGrant {
					t.Fatalf("pairing code opened by %s issued %+v, every grant = %v", tc.name, cred, tc.everyGrant)
				}
			})
		}
	}
}

// TestPairingAgainByAnotherRouteKeepsTheOwnersGrants covers one device that
// pairs again through a different route: by code, and through the owner's
// iCloud account. The owner's decision follows the device, whichever name it
// shows.
func TestPairingAgainByAnotherRouteKeepsTheOwnersGrants(t *testing.T) {
	pairing := newPairingService(t.TempDir())
	if pairing.loadErr != nil {
		t.Fatal(pairing.loadErr)
	}
	defer pairing.db.Close()
	card := testPairingCard("Host")
	firstLink, secondLink, thirdLink := strings.Repeat("ab", 32), strings.Repeat("cd", 32), strings.Repeat("ce", 32)
	deviceKey := newPairingDeviceTestKey(t)
	assertNoGrant := func(step, id string) {
		t.Helper()
		cred := storedCredential(t, pairing, id)
		if cred.HostScreenView || cred.HostDesktopControl || cred.RemoteExec {
			t.Fatalf("%s: pairing again gave back a grant the owner turned off: %+v", step, cred)
		}
	}

	// Paired by code with its device key; the owner then turns everything off.
	byCode, err := pairing.create(card, fullDeviceGrants())
	if err != nil {
		t.Fatal(err)
	}
	proof := kongproto.SignPairingDevice(deviceKey, kongproto.PairingProofExchange, byCode.Bundle.Token)
	proofKey := proof.VerifiedKey(kongproto.PairingProofExchange, byCode.Bundle.Token)
	if proofKey == "" {
		t.Fatal("test device proof is invalid")
	}
	_, manual, _, err := pairing.exchangeSummary(byCode.Bundle.Token, "iPhone", proof, firstLink)
	if err != nil {
		t.Fatal(err)
	}
	turnOffEveryGrant(t, pairing, manual.ID)

	// Through the owner's iCloud account, from a new link.
	sharedToken, shared, _, err := pairing.ensureSharedICloudToken("iCloud Mesh", "")
	if err != nil || !shared.IsSharedICloud() {
		t.Fatalf("shared iCloud credential: %+v, %v", shared, err)
	}
	sponsor, ok := pairing.authenticateInfo(sharedToken)
	if !ok {
		t.Fatal("the shared iCloud credential does not authenticate")
	}
	_, viaICloud, _, err := pairing.ensureAutoPeerToken(autoPairRequest{sponsor: sponsor, endpoint: secondLink, proofKey: proofKey, label: "iPhone"})
	if err != nil {
		t.Fatal(err)
	}
	if viaICloud.Kind != "icloud" {
		t.Fatalf("pairing through iCloud issued %+v, want a device-bound iCloud credential", viaICloud)
	}
	assertNoGrant("through the owner's iCloud account", viaICloud.ID)

	// By a code the owner opens, known only by the link it used before.
	byCode, err = pairing.create(card, fullDeviceGrants())
	if err != nil {
		t.Fatal(err)
	}
	_, again, _, err := pairing.exchangeSummary(byCode.Bundle.Token, "iPhone", nil, secondLink)
	if err != nil {
		t.Fatal(err)
	}
	assertNoGrant("by a code, known by its link", again.ID)

	// By a code the owner opens, from a third link, with its device key.
	byCode, err = pairing.create(card, fullDeviceGrants())
	if err != nil {
		t.Fatal(err)
	}
	third := kongproto.SignPairingDevice(deviceKey, kongproto.PairingProofExchange, byCode.Bundle.Token)
	_, byKey, _, err := pairing.exchangeSummary(byCode.Bundle.Token, "iPhone", third, thirdLink)
	if err != nil {
		t.Fatal(err)
	}
	assertNoGrant("by a code, known by its device key", byKey.ID)
}

// storedCredential returns the credential the pairing service keeps under id.
func storedCredential(t *testing.T, pairing *pairingService, id string) pairedCredential {
	t.Helper()
	pairing.mu.Lock()
	defer pairing.mu.Unlock()
	for _, cred := range pairing.credentials {
		if cred.ID == id {
			return cred
		}
	}
	t.Fatalf("credential %s is no longer stored", id)
	return pairedCredential{}
}

func TestHostsAutoPairIsForTheLocalOwnerOnly(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	_, phone, err := srv.transports.pairing.mint("Remote phone")
	if err != nil {
		t.Fatal(err)
	}
	card := testPairingCard("Other Mac")
	payload, err := json.Marshal(kongproto.HostsAutoPairInput{HostID: "other-mac", Card: &card, Label: "Phone"})
	if err != nil {
		t.Fatal(err)
	}

	// A paired device must not borrow this computer's credential for a host.
	if _, apiErr := srv.handleHostsAutoPair(context.Background(), pairedPrincipal(phone.ID), payload); apiErr == nil || apiErr.Status != http.StatusForbidden {
		t.Fatalf("a paired device asked this computer to pair on its behalf, got %v", apiErr)
	}
	// The owner may ask, but only for a host this computer already reached.
	if _, apiErr := srv.handleHostsAutoPair(context.Background(), localTestPrincipal(), payload); apiErr == nil || apiErr.Status != http.StatusForbidden {
		t.Fatalf("a host without a stored credential was paired for the owner, got %v", apiErr)
	}
	if list, err := srv.transports.pairing.list(); err != nil || len(list) != 1 {
		t.Fatalf("a refused request must not pair anything: %+v, err = %v", list, err)
	}
}
