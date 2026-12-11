//go:build !ios && !android

package kongd

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"

	"pgregory.net/rapid"
)

// Oracle for this file: a plain map from every bearer token the service ever
// handed out to what that token should be worth now. The model is updated only
// from the documented contract of each operation (issue, replace, revoke,
// permission change) and never reads the service's own credential table.

type propCredential struct {
	id             string
	kind           string // "paired", "icloud" or "tailscale"
	deviceKey      string
	peerHostID     string // tailscale only
	screenView     bool
	desktopControl bool
	authzVersion   int
}

type propChallenge struct {
	active   bool
	pin      string
	nonce    string
	failures int
}

type propPairingHarness struct {
	dir       string
	svc       *pairingService
	live      map[string]*propCredential // token -> credential
	dead      []string                   // tokens that must never work again
	challenge propChallenge
	devices   []ed25519.PrivateKey
}

func newPropPairingHarness(dir string) *propPairingHarness {
	h := &propPairingHarness{dir: dir, svc: newPairingService(dir), live: map[string]*propCredential{}}
	for i := byte(1); i <= 3; i++ {
		seed := make([]byte, ed25519.SeedSize)
		seed[0] = i
		h.devices = append(h.devices, ed25519.NewKeyFromSeed(seed))
	}
	return h
}

func (h *propPairingHarness) kill(token string) {
	delete(h.live, token)
	h.dead = append(h.dead, token)
}

func (h *propPairingHarness) liveIDs(kind string) []string {
	var ids []string
	for _, c := range h.live {
		if kind == "" || c.kind == kind {
			ids = append(ids, c.id)
		}
	}
	sort.Strings(ids)
	return ids
}

func (h *propPairingHarness) drawKnownOrBogusID(t *rapid.T) string {
	ids := h.liveIDs("")
	if len(ids) == 0 || rapid.IntRange(0, 4).Draw(t, "bogus_id") == 0 {
		return "no-such-credential"
	}
	return rapid.SampledFrom(ids).Draw(t, "id")
}

func (h *propPairingHarness) byID(id string) (string, *propCredential) {
	for tok, c := range h.live {
		if c.id == id {
			return tok, c
		}
	}
	return "", nil
}

func (h *propPairingHarness) mint(t *rapid.T) {
	token, summary, err := h.svc.mint(rapid.StringMatching(`[a-z]{0,8}`).Draw(t, "label"))
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	h.live[token] = &propCredential{id: summary.ID, kind: "paired", screenView: true, desktopControl: true, authzVersion: 1}
}

func (h *propPairingHarness) createChallenge(t *rapid.T) {
	info, err := h.svc.create(testPairingCard("Host"))
	if err != nil {
		t.Fatalf("create challenge: %v", err)
	}
	h.challenge = propChallenge{active: true, pin: info.PIN, nonce: info.Bundle.Token}
}

func (h *propPairingHarness) expireChallenge(*rapid.T) {
	h.svc.mu.Lock()
	h.svc.expires = time.Now().Add(-time.Minute)
	h.svc.mu.Unlock()
	h.challenge.active = false
}

func (h *propPairingHarness) cancelChallenge(*rapid.T) {
	h.svc.cancel()
	h.challenge.active = false
}

func propWrongPIN(pin string) string {
	last := pin[len(pin)-1]
	return pin[:len(pin)-1] + string('0'+(last-'0'+1)%10)
}

func (h *propPairingHarness) exchange(t *rapid.T) {
	secretKind := rapid.SampledFrom([]string{"pin", "nonce", "wrong_pin", "wrong_nonce", "garbage"}).Draw(t, "secret")
	secret := ""
	switch secretKind {
	case "pin":
		secret = h.challenge.pin
	case "nonce":
		secret = h.challenge.nonce
	case "wrong_pin":
		secret = "000000"
		if h.challenge.pin != "" {
			secret = propWrongPIN(h.challenge.pin)
		}
	case "wrong_nonce":
		secret = strings.Repeat("ab", 32)
	case "garbage":
		// Always carries a letter, so it is neither a PIN nor a 64-hex nonce.
		secret = rapid.StringMatching(`[g-z][a-z0-9]{0,11}`).Draw(t, "garbage")
	}
	if secret == "" { // no challenge was ever created
		secret = "123456"
	}
	correct := h.challenge.active && (secretKind == "pin" || secretKind == "nonce")

	deviceKind := rapid.SampledFrom([]string{"none", "valid", "valid", "forged"}).Draw(t, "device")
	var proof *kongproto.PairingDeviceProof
	deviceKey := ""
	if deviceKind != "none" {
		key := rapid.SampledFrom(h.devices).Draw(t, "device_key")
		signed := secret
		if deviceKind == "forged" {
			signed = secret + "-another-challenge"
		} else {
			deviceKey = base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
		}
		proof = kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, signed)
	}
	padded := rapid.SampledFrom([]string{"", " ", "\n"}).Draw(t, "pad") + secret

	token, summary, replaced, err := h.svc.exchangeSummary(padded, "phone", proof)

	switch {
	case !h.challenge.active:
		if err == nil {
			t.Fatalf("exchange succeeded without an open challenge (secret kind %s)", secretKind)
		}
	case !correct:
		if err == nil {
			t.Fatalf("exchange accepted a wrong secret (%s)", secretKind)
		}
		h.challenge.failures++
		if h.challenge.failures >= 5 {
			h.challenge.active = false
		}
	case deviceKind == "forged":
		if err == nil {
			t.Fatalf("exchange accepted a device proof signed for another challenge")
		}
	default:
		if err != nil {
			t.Fatalf("exchange with the right secret failed: %v", err)
		}
		var wantReplaced []string
		previousView, previousControl := false, false
		for tok, c := range h.live {
			if deviceKey != "" && c.kind == "paired" && c.deviceKey == deviceKey {
				wantReplaced = append(wantReplaced, c.id)
				previousView, previousControl = c.screenView, c.desktopControl
				h.kill(tok)
			}
		}
		sort.Strings(wantReplaced)
		sort.Strings(replaced)
		if fmt.Sprint(replaced) != fmt.Sprint(wantReplaced) {
			t.Fatalf("re-pairing device replaced %v, want %v", replaced, wantReplaced)
		}
		// A new paired device starts with every grant. Re-pairing the same
		// device keeps the owner's current choices instead of restoring them.
		screenView, desktopControl := true, true
		if len(wantReplaced) > 0 {
			screenView, desktopControl = previousView, previousControl
		}
		h.live[token] = &propCredential{
			id: summary.ID, kind: "paired", deviceKey: deviceKey,
			screenView: screenView, desktopControl: desktopControl, authzVersion: 1,
		}
		h.challenge.active = false // a challenge is single use
	}
	if err != nil && token != "" {
		t.Fatalf("failed exchange leaked a token")
	}
}

func (h *propPairingHarness) tailscale(t *rapid.T) {
	spelling := rapid.SampledFrom([]string{"hostid:aaa", " HostID:AAA ", "hostid:bbb", "HOSTID:BBB"}).Draw(t, "peer")
	hostID := strings.ToLower(strings.TrimSpace(spelling))
	token, summary, err := h.svc.ensureTailscalePeerToken(spelling, "")
	if err != nil {
		t.Fatalf("ensureTailscalePeerToken: %v", err)
	}
	next := &propCredential{id: summary.ID, kind: "tailscale", deviceKey: "ts-mesh:" + hostID, peerHostID: hostID, authzVersion: 1}
	for tok, c := range h.live {
		if c.kind == "tailscale" && c.peerHostID == hostID {
			// The peer's desktop permissions carry over to its new credential.
			next.screenView, next.desktopControl = c.screenView, c.desktopControl
			h.kill(tok)
		}
	}
	h.live[token] = next
}

func (h *propPairingHarness) ensureICloud(t *rapid.T) {
	existing := ""
	if ids := h.liveIDs("icloud"); len(ids) > 0 && rapid.Bool().Draw(t, "reuse") {
		existing = rapid.SampledFrom(ids).Draw(t, "existing")
	} else if rapid.Bool().Draw(t, "stale_id") {
		existing = "stale-id"
	}
	token, summary, changed, err := h.svc.ensureSharedICloudToken("", existing)
	if err != nil {
		t.Fatalf("ensureSharedICloudToken: %v", err)
	}
	if wantTok, c := h.byID(existing); c != nil {
		if changed || token != wantTok || summary.ID != existing {
			t.Fatalf("existing iCloud credential %s was rotated (changed=%v id=%s)", existing, changed, summary.ID)
		}
		return
	}
	if !changed {
		t.Fatalf("a freshly minted iCloud credential must report changed")
	}
	h.live[token] = &propCredential{id: summary.ID, kind: "icloud", screenView: true, desktopControl: true, authzVersion: 1}
}

func (h *propPairingHarness) revoke(t *rapid.T) {
	id := h.drawKnownOrBogusID(t)
	removed, err := h.svc.revoke(id)
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}
	tok, c := h.byID(id)
	if removed != (c != nil) {
		t.Fatalf("revoke(%s) removed=%v, want %v", id, removed, c != nil)
	}
	if c != nil {
		h.kill(tok)
	}
}

func (h *propPairingHarness) revokeAllICloud(t *rapid.T) {
	ids, err := h.svc.revokeAllICloud()
	if err != nil {
		t.Fatalf("revokeAllICloud: %v", err)
	}
	want := h.liveIDs("icloud")
	sort.Strings(ids)
	if fmt.Sprint(ids) != fmt.Sprint(want) {
		t.Fatalf("revokeAllICloud removed %v, want %v", ids, want)
	}
	for tok, c := range h.live {
		if c.kind == "icloud" {
			h.kill(tok)
		}
	}
}

func (h *propPairingHarness) setPermissions(t *rapid.T) {
	id := h.drawKnownOrBogusID(t)
	view := rapid.Bool().Draw(t, "view")
	control := rapid.Bool().Draw(t, "control")
	summary, ok, err := h.svc.setDesktopPermissions(id, view, control)
	if err != nil {
		t.Fatalf("setDesktopPermissions: %v", err)
	}
	_, c := h.byID(id)
	if ok != (c != nil) {
		t.Fatalf("setDesktopPermissions(%s) ok=%v, want %v", id, ok, c != nil)
	}
	if c == nil {
		return
	}
	// Control implies view; without view there is no control.
	c.screenView, c.desktopControl = view || control, control
	c.authzVersion++
	if summary.HostDesktopControl && !summary.HostScreenView {
		t.Fatalf("control granted without view: %+v", summary)
	}
}

func (h *propPairingHarness) restart(*rapid.T) {
	if h.svc.db != nil {
		_ = h.svc.db.Close()
	}
	h.svc = newPairingService(h.dir)
	h.challenge.active = false // challenges live in memory only
}

func (h *propPairingHarness) markAuthenticated(t *rapid.T) {
	for tok, c := range h.live {
		got, ok := h.svc.markAuthenticated(tok)
		if !ok || got.ID != c.id {
			t.Fatalf("live token for %s rejected by markAuthenticated", c.id)
		}
		break
	}
	for _, tok := range h.dead {
		if _, ok := h.svc.markAuthenticated(tok); ok {
			t.Fatalf("revoked token authenticated")
		}
	}
}

func (h *propPairingHarness) check(t *rapid.T) {
	for tok, c := range h.live {
		got, ok := h.svc.authenticateInfo(tok)
		if !ok {
			t.Fatalf("issued and never revoked token for %s (%s) no longer authenticates", c.id, c.kind)
		}
		if got.ID != c.id || got.Kind != c.kind || got.HostScreenView != c.screenView ||
			got.HostDesktopControl != c.desktopControl || got.AuthzVersion != c.authzVersion {
			t.Fatalf("credential drifted: got id=%s kind=%s view=%v control=%v authz=%d, want %+v",
				got.ID, got.Kind, got.HostScreenView, got.HostDesktopControl, got.AuthzVersion, *c)
		}
		// Trust decision: an untrusted Tailscale mesh peer must be refused in
		// every reachable state, a paired or iCloud device must be allowed.
		kind, peerHostID, found := h.svc.remoteExecCredential(c.id)
		facts := remoteExecCallerFacts{HasCredential: found, CredentialKind: kind}
		if kind == "paired" || kind == "icloud" {
			facts.RemoteExec = true
		}
		refused := decideRemoteExecAccess(facts) != nil
		if refused != (c.kind == "tailscale") {
			t.Fatalf("remote exec for untrusted %s credential %s: refused=%v (stored kind %q)", c.kind, c.id, refused, kind)
		}
		if peerHostID != c.peerHostID {
			t.Fatalf("credential %s names mesh peer %q, want %q", c.id, peerHostID, c.peerHostID)
		}
	}
	for _, tok := range h.dead {
		if _, ok := h.svc.authenticateInfo(tok); ok {
			t.Fatalf("revoked or replaced token still authenticates")
		}
	}
	for _, tok := range []string{"", "not-a-token", strings.Repeat("0", 64)} {
		if _, ok := h.svc.authenticateInfo(tok); ok {
			t.Fatalf("made-up token %q authenticates", tok)
		}
	}
	h.checkListing(t)
}

func (h *propPairingHarness) checkListing(t *rapid.T) {
	list, err := h.svc.list()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var ids []string
	for i, s := range list {
		ids = append(ids, s.ID)
		if i == 0 {
			continue
		}
		prev := list[i-1]
		switch {
		case prev.IsSharedICloud() != s.IsSharedICloud():
			if !prev.IsSharedICloud() {
				t.Fatalf("shared iCloud credential listed after a device credential")
			}
		case prev.CreatedAt.Before(s.CreatedAt):
			t.Fatalf("listing is not newest first: %s before %s", prev.ID, s.ID)
		case prev.CreatedAt.Equal(s.CreatedAt) && prev.ID >= s.ID:
			t.Fatalf("listing ties are not ordered by id: %s before %s", prev.ID, s.ID)
		}
	}
	sort.Strings(ids)
	if want := h.liveIDs(""); fmt.Sprint(ids) != fmt.Sprint(want) {
		t.Fatalf("listed credentials %v, want %v", ids, want)
	}
	var meshHosts, wantMeshHosts []string
	for _, p := range h.svc.tailscaleMeshPeers() {
		meshHosts = append(meshHosts, p.PeerHostID)
	}
	for _, c := range h.live {
		if c.kind == "tailscale" {
			wantMeshHosts = append(wantMeshHosts, c.peerHostID)
		}
	}
	sort.Strings(wantMeshHosts)
	if fmt.Sprint(meshHosts) != fmt.Sprint(wantMeshHosts) {
		t.Fatalf("tailscale mesh peers %v, want %v (one credential per peer)", meshHosts, wantMeshHosts)
	}
}

// State machine over the pairing service with a real database in a temp dir.
// Rules: a token authenticates exactly while it is issued and not revoked or
// replaced; kind, permissions and authz version survive a restart unchanged;
// a pairing challenge is single use, dies after five wrong secrets, and never
// accepts a device proof signed for another challenge; a device or mesh peer
// holds at most one credential; an untrusted Tailscale mesh credential can
// never run commands.
func TestProp_PairingServiceMatchesCredentialModel(t *testing.T) {
	nextDir := propTempDirs(t)
	rapid.Check(t, func(t *rapid.T) {
		h := newPropPairingHarness(nextDir())
		defer func() {
			if h.svc.db != nil {
				_ = h.svc.db.Close()
			}
		}()
		t.Repeat(map[string]func(*rapid.T){
			"mint":              h.mint,
			"createChallenge":   h.createChallenge,
			"expireChallenge":   h.expireChallenge,
			"cancelChallenge":   h.cancelChallenge,
			"exchange":          h.exchange,
			"exchangeAgain":     h.exchange,
			"tailscale":         h.tailscale,
			"ensureICloud":      h.ensureICloud,
			"revoke":            h.revoke,
			"revokeAllICloud":   h.revokeAllICloud,
			"setPermissions":    h.setPermissions,
			"restart":           h.restart,
			"markAuthenticated": h.markAuthenticated,
			"":                  h.check,
		})
	})
}

// Shrunk counterexample found by the state machine above, kept as a named
// regression: a Tailscale mesh credential was stored as kind "paired", so
// after a daemon restart the untrusted peer passed the remote exec rule and a
// fresh credential was minted beside the old one instead of replacing it.
func TestProp_Regression_TailscaleCredentialKindSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	svc := newPairingService(dir)
	oldToken, summary, err := svc.ensureTailscalePeerToken("hostid:aaa", "peer")
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.db.Close()
	svc = newPairingService(dir)
	defer func() { _ = svc.db.Close() }()

	kind, peerHostID, ok := svc.remoteExecCredential(summary.ID)
	if !ok || kind != remoteExecTailscaleKind || peerHostID != "hostid:aaa" {
		t.Fatalf("after restart: kind=%q peer=%q ok=%v, want tailscale/hostid:aaa", kind, peerHostID, ok)
	}
	if decideRemoteExecAccess(remoteExecCallerFacts{HasCredential: true, CredentialKind: kind}) == nil {
		t.Fatal("untrusted Tailscale mesh peer may run commands after restart")
	}
	if _, _, err := svc.ensureTailscalePeerToken("hostid:aaa", "peer"); err != nil {
		t.Fatal(err)
	}
	if _, stillValid := svc.authenticateInfo(oldToken); stillValid {
		t.Fatal("re-bootstrapping the peer after restart left its old token valid")
	}
	if peers := svc.tailscaleMeshPeers(); len(peers) != 1 {
		t.Fatalf("want exactly one credential for the peer, got %d", len(peers))
	}
}

// Domain: every sequence of up to 6 failed attempts over 3 kinds (wrong PIN,
// wrong nonce, right PIN with a forged device proof): 3^0+...+3^6 = 1093
// sequences, each against a fresh challenge. Rule: the right PIN still works
// afterwards exactly when fewer than five wrong secrets were tried; a forged
// proof never burns an attempt and never pairs.
func TestProof_PairingChallengeDiesAfterFiveWrongSecrets(t *testing.T) {
	device := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	var walk func(seq []int)
	walk = func(seq []int) {
		svc := newPairingService("")
		info, err := svc.create(testPairingCard("Host"))
		if err != nil {
			t.Fatal(err)
		}
		wrong := 0
		for _, kind := range seq {
			var attemptErr error
			switch kind {
			case 0:
				_, _, _, attemptErr = svc.exchangeSummary(propWrongPIN(info.PIN), "x", nil)
				wrong++
			case 1:
				_, _, _, attemptErr = svc.exchangeSummary(strings.Repeat("cd", 32), "x", nil)
				wrong++
			case 2:
				forged := kongproto.SignPairingDevice(device, kongproto.PairingProofExchange, "other")
				_, _, _, attemptErr = svc.exchangeSummary(info.PIN, "x", forged)
			}
			if attemptErr == nil {
				t.Fatalf("sequence %v: attempt of kind %d succeeded", seq, kind)
			}
		}
		_, _, _, err = svc.exchangeSummary(info.PIN, "x", nil)
		if alive := wrong < 5; alive != (err == nil) {
			t.Fatalf("sequence %v (%d wrong secrets): right PIN accepted=%v, want %v", seq, wrong, err == nil, alive)
		}
		if len(seq) == 6 {
			return
		}
		for kind := 0; kind < 3; kind++ {
			walk(append(append([]int(nil), seq...), kind))
		}
	}
	walk(nil)
}
