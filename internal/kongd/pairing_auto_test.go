//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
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
	p := kongproto.Principal{
		Kind:       "anonymous",
		Admission:  kongproto.AdmissionAnonymous,
		Transport:  "link",
		Path:       linkPath,
		RemoteAddr: "p2p://" + linkDeviceKey,
	}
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

func TestAutoPairAcceptsEveryLinkPathWithoutPriorRecord(t *testing.T) {
	for i, path := range []string{"lan", "tailnet", "relay", "direct"} {
		t.Run(path, func(t *testing.T) {
			srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
			key := strings.Repeat(fmt.Sprintf("%02x", 0x7e+i), 32)
			code, out := serveAutoPair(t, srv, key, path, "", nil)
			if code != http.StatusOK {
				t.Fatalf("auto pair status = %d, want 200", code)
			}
			cred, ok := srv.transports.pairing.authenticateInfo(out.AccessToken)
			if !ok || !cred.HostScreenView || !cred.HostDesktopControl || !cred.RemoteExec {
				t.Fatalf("auto pair credential = %+v, want view, control and command execution", cred)
			}
			if cred.PairingDeviceKey != autoPairDeviceKeyPrefix+"iroh:"+key {
				t.Fatalf("credential key = %q, want namespaced link key", cred.PairingDeviceKey)
			}
		})
	}
}

func TestAutoPairOverRealLANLink(t *testing.T) {
	dialer, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	host, _, hostCard := startLinkedTestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rec, err := kongrpc.AutoPairRemoteDesktop(ctx, hostCard, "Test Mac", "", nil, dialer.pairingLink)
	if err != nil {
		t.Fatalf("auto pair over the device link: %v", err)
	}
	cred, ok := host.transports.pairing.authenticateInfo(rec.Token)
	if !ok || !cred.HostScreenView || !cred.HostDesktopControl || !cred.RemoteExec {
		t.Fatalf("auto pair credential = %+v, want view, control and command execution", cred)
	}
}

func TestAutoPairReplacesRepeatedDeviceCredentials(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	key := newPairingDeviceTestKey(t)
	proof := kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, srv.hostID)
	proofKey := proof.VerifiedKey(kongproto.PairingProofExchange, srv.hostID)
	if proofKey == "" {
		t.Fatal("test device proof is invalid")
	}

	code, first := serveAutoPair(t, srv, strings.Repeat("ab", 32), "relay", "", proof)
	if code != http.StatusOK {
		t.Fatalf("first auto pair status = %d, want 200", code)
	}
	cred, ok := srv.transports.pairing.authenticateInfo(first.AccessToken)
	if !ok || cred.PairingDeviceKey != autoPairDeviceKeyPrefix+proofKey {
		t.Fatalf("credential key = %q, want %q", cred.PairingDeviceKey, autoPairDeviceKeyPrefix+proofKey)
	}

	code, second := serveAutoPair(t, srv, strings.Repeat("ab", 32), "relay", "", proof)
	if code != http.StatusOK {
		t.Fatalf("second auto pair status = %d, want 200", code)
	}
	if second.AccessToken == first.AccessToken {
		t.Fatal("a repeated auto pair must issue a new token")
	}
	if _, ok := srv.transports.pairing.authenticateInfo(first.AccessToken); ok {
		t.Fatal("a repeated auto pair must replace the previous credential")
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
	firstKey := newPairingDeviceTestKey(t)
	firstProof := kongproto.SignPairingDevice(firstKey, kongproto.PairingProofExchange, "host-1")
	firstProofKey := firstProof.VerifiedKey(kongproto.PairingProofExchange, "host-1")
	firstToken, first, replaced, err := pairing.ensureAutoPeerToken(strings.Repeat("ac", 32), firstProofKey, "Travel iPad", true)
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

	secondToken, second, replaced, err := pairing.ensureAutoPeerToken(strings.Repeat("ac", 32), firstProofKey, "Travel iPad", true)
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
	_, other, _, err := pairing.ensureAutoPeerToken(strings.Repeat("ad", 32), otherProofKey, "Work iPhone", true)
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
		key := newPairingDeviceTestKey(t)
		proof := kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, srv.hostID)
		proofKey := proof.VerifiedKey(kongproto.PairingProofExchange, srv.hostID)
		if proofKey == "" {
			t.Fatal("test device proof is invalid")
		}
		return proof, proofKey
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
