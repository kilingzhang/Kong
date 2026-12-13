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
	deviceKey      string // the pairing key the device proved
	link           string // the device link it was issued to or first used from
	peerHostID     string // tailscale only
	icloudPeer     string // an iCloud credential bound to one device names it
	screenView     bool
	desktopControl bool
	remoteExec     bool
	authzVersion   int
}

type propChallenge struct {
	active   bool
	pin      string
	nonce    string
	failures int
	ceiling  deviceGrants
}

type propPairingHarness struct {
	dir       string
	svc       *pairingService
	live      map[string]*propCredential // token -> credential
	dead      []string                   // tokens that must never work again
	challenge propChallenge
	devices   []ed25519.PrivateKey
	links     []string
}

func newPropPairingHarness(dir string) *propPairingHarness {
	h := &propPairingHarness{
		dir: dir, svc: newPairingService(dir), live: map[string]*propCredential{},
		links: []string{strings.Repeat("ab", 32), strings.Repeat("cd", 32), strings.Repeat("ce", 32), strings.Repeat("ac", 32), strings.Repeat("ad", 32)},
	}
	for i := byte(1); i <= 3; i++ {
		seed := make([]byte, ed25519.SeedSize)
		seed[0] = i
		h.devices = append(h.devices, ed25519.NewKeyFromSeed(seed))
	}
	return h
}

// sharedICloud reports whether this is the one credential that belongs to the
// owner's iCloud account and not to a device.
func (c *propCredential) sharedICloud() bool {
	return c.kind == "icloud" && c.icloudPeer == ""
}

// sameDevice reports whether two credentials name one Kong installation: the
// device proved the same pairing key, or spoke from the same link, or is
// named by the same iCloud peer. The shared iCloud credential belongs to an
// account and a Tailscale credential to a tailnet host, so neither is one.
func (c *propCredential) sameDevice(o *propCredential) bool {
	if c.sharedICloud() || o.sharedICloud() {
		return false
	}
	if c.kind == "tailscale" || o.kind == "tailscale" {
		return c.kind == o.kind && c.peerHostID == o.peerHostID
	}
	switch {
	case c.icloudPeer != "" && c.icloudPeer == o.icloudPeer:
		return true
	case c.deviceKey != "" && c.deviceKey == o.deviceKey:
		return true
	}
	return c.link != "" && c.link == o.link
}

func (c *propCredential) grants() deviceGrants {
	return deviceGrants{ScreenView: c.screenView, DesktopControl: c.desktopControl, RemoteExec: c.remoteExec}
}

func (c *propCredential) takeGrants(g deviceGrants) {
	c.screenView, c.desktopControl, c.remoteExec = g.ScreenView, g.DesktopControl, g.RemoteExec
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

// drawDevice picks one of the installations that pair with this computer.
func (h *propPairingHarness) drawDevice(t *rapid.T) ed25519.PrivateKey {
	return rapid.SampledFrom(h.devices).Draw(t, "device_key")
}

func deviceProofKey(key ed25519.PrivateKey) string {
	return base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
}

// drawLink picks the device link a request arrives on.
func (h *propPairingHarness) drawLink(t *rapid.T) string {
	return rapid.SampledFrom(h.links).Draw(t, "link")
}

// drawLive picks a credential that is still valid, or none.
func (h *propPairingHarness) drawLive(t *rapid.T) *propCredential {
	ids := h.liveIDs("")
	if len(ids) == 0 || rapid.IntRange(0, 4).Draw(t, "no_credential") == 0 {
		return nil
	}
	_, c := h.byID(rapid.SampledFrom(ids).Draw(t, "live_id"))
	return c
}

// issued applies the contract of a new credential to the model and checks
// what the service did against it. A new credential takes the place of the
// device's earlier credential of the same kind, keeps the names the device
// was known by, and holds only what it asked for and every credential the
// device still holds. replaced is what the call reported; a call that
// reports nothing is covered by the next check, which refuses every token
// of a replaced credential.
func (h *propPairingHarness) issued(t *rapid.T, token string, want *propCredential, summary kongproto.PairedClientSummary, replaced []string, reportsReplaced bool) {
	var same, swapped []*propCredential
	for tok, c := range h.live {
		if !c.sameDevice(want) {
			continue
		}
		same = append(same, c)
		if c.kind == want.kind {
			swapped = append(swapped, c)
			h.kill(tok)
		}
	}
	grants := want.grants()
	for _, c := range same {
		grants = grants.within(c.grants())
	}
	want.takeGrants(grants)
	sort.Slice(swapped, func(i, j int) bool { return swapped[i].id < swapped[j].id })
	var wantReplaced []string
	for _, c := range swapped {
		wantReplaced = append(wantReplaced, c.id)
		if want.deviceKey == "" {
			want.deviceKey = c.deviceKey
		}
		if want.link == "" {
			want.link = c.link
		}
	}
	if reportsReplaced {
		sort.Strings(replaced)
		if fmt.Sprint(replaced) != fmt.Sprint(wantReplaced) {
			t.Fatalf("new credential replaced %v, want %v", replaced, wantReplaced)
		}
	}
	if token == "" || summary.ID == "" {
		t.Fatalf("the service issued an empty credential: %+v", summary)
	}
	want.id = summary.ID
	h.live[token] = want
}

func (h *propPairingHarness) mint(t *rapid.T) {
	token, summary, err := h.svc.mint(rapid.StringMatching(`[a-z]{0,8}`).Draw(t, "label"))
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	// A credential the owner mints names no device and holds every grant.
	want := &propCredential{kind: "paired", authzVersion: 1}
	want.takeGrants(fullDeviceGrants())
	h.issued(t, token, want, summary, nil, false)
}

// createChallenge opens a pairing session on behalf of the owner, of a device
// that holds a credential here, or of nobody. Whoever redeems it receives no
// more than that caller holds.
func (h *propPairingHarness) createChallenge(t *rapid.T) {
	var ceiling deviceGrants
	switch rapid.SampledFrom([]string{"owner", "device", "nobody"}).Draw(t, "opener") {
	case "owner":
		ceiling = fullDeviceGrants()
	case "device":
		if opener := h.drawLive(t); opener != nil {
			ceiling = opener.grants()
		}
	}
	info, err := h.svc.create(testPairingCard("Host"), ceiling)
	if err != nil {
		t.Fatalf("create challenge: %v", err)
	}
	h.challenge = propChallenge{active: true, pin: info.PIN, nonce: info.Bundle.Token, ceiling: ceiling}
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
		key := h.drawDevice(t)
		signed := secret
		if deviceKind == "forged" {
			signed = secret + "-another-challenge"
		} else {
			deviceKey = deviceProofKey(key)
		}
		proof = kongproto.SignPairingDevice(key, kongproto.PairingProofExchange, signed)
	}
	padded := rapid.SampledFrom([]string{"", " ", "\n"}).Draw(t, "pad") + secret
	link := h.drawLink(t)
	if rapid.Bool().Draw(t, "off_link") {
		link = ""
	}

	token, summary, replaced, err := h.svc.exchangeSummary(padded, "phone", proof, link)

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
		// A new device starts with what the caller that opened the session
		// holds. A device that pairs again keeps the owner's current choices.
		want := &propCredential{kind: "paired", deviceKey: deviceKey, link: link, authzVersion: 1}
		want.takeGrants(h.challenge.ceiling)
		h.issued(t, token, want, summary, replaced, true)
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
	// A mesh peer starts without any grant and keeps the owner's choice when
	// it bootstraps again.
	want := &propCredential{kind: "tailscale", peerHostID: hostID, authzVersion: 1}
	for _, c := range h.live {
		if c.sameDevice(want) {
			want.takeGrants(c.grants())
			break
		}
	}
	h.issued(t, token, want, summary, nil, false)
}

// autoPair is a device that reaches this computer on its link and presents
// the credential of a sponsor. The owner's iCloud account introduces the
// device with a credential of its own; any other sponsor only re-issues what
// it holds. Either way the device receives no more than the sponsor, and no
// more than it held before.
func (h *propPairingHarness) autoPair(t *rapid.T) {
	want := &propCredential{kind: "paired", link: h.drawLink(t), authzVersion: 1}
	if rapid.Bool().Draw(t, "proves_key") {
		want.deviceKey = deviceProofKey(h.drawDevice(t))
	}
	var sponsor pairedCredential
	if presented := h.drawLive(t); presented != nil {
		sponsor = pairedCredential{
			Kind: presented.kind, ICloudPeerID: presented.icloudPeer,
			HostScreenView: presented.screenView, HostDesktopControl: presented.desktopControl, RemoteExec: presented.remoteExec,
		}
		want.takeGrants(presented.grants())
	}
	if sponsor.isSharedICloud() {
		want.kind = "icloud"
		want.icloudPeer = want.deviceKey
		if want.icloudPeer == "" {
			want.icloudPeer = want.link
		}
	}
	token, summary, replaced, err := h.svc.ensureAutoPeerToken(autoPairRequest{
		sponsor: sponsor, endpoint: want.link, proofKey: want.deviceKey, label: "phone",
	})
	if err != nil {
		t.Fatalf("auto pair: %v", err)
	}
	h.issued(t, token, want, summary, replaced, true)
}

func (h *propPairingHarness) ensureICloud(t *rapid.T) {
	existing := ""
	// Only the account's own credential can be reused; a device-bound iCloud
	// credential belongs to one device and is not looked up by this call.
	var shared []string
	for _, c := range h.live {
		if c.sharedICloud() {
			shared = append(shared, c.id)
		}
	}
	sort.Strings(shared)
	if len(shared) > 0 && rapid.Bool().Draw(t, "reuse") {
		existing = rapid.SampledFrom(shared).Draw(t, "existing")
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
	want := &propCredential{kind: "icloud", authzVersion: 1}
	want.takeGrants(fullDeviceGrants())
	h.issued(t, token, want, summary, nil, false)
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
	exec := rapid.Bool().Draw(t, "exec")
	summary, ok, err := h.svc.setDesktopPermissions(id, view, control)
	if err != nil {
		t.Fatalf("setDesktopPermissions: %v", err)
	}
	_, c := h.byID(id)
	if ok != (c != nil) {
		t.Fatalf("setDesktopPermissions(%s) ok=%v, want %v", id, ok, c != nil)
	}
	_, execOK, err := h.svc.setRemoteExec(id, exec)
	if err != nil || execOK != ok {
		t.Fatalf("setRemoteExec(%s) ok=%v err=%v, want ok=%v", id, execOK, err, ok)
	}
	if c == nil {
		return
	}
	// Control implies view; without view there is no control.
	c.screenView, c.desktopControl = view || control, control
	c.remoteExec = exec
	c.authzVersion++ // only the desktop change has a version of its own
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

// useOnLink is a request that authenticates with a credential on a device
// link. A credential issued before links were recorded learns its device's
// link from the first such request.
func (h *propPairingHarness) useOnLink(t *rapid.T) {
	used := h.drawLive(t)
	if used == nil {
		return
	}
	link := h.drawLink(t)
	h.svc.observeEndpoint(used.id, link)
	if used.sharedICloud() || used.link != "" {
		return
	}
	var learns []*propCredential
	for _, c := range h.live {
		if c.sharedICloud() || c.link != "" {
			continue
		}
		if c == used || c.sameDevice(used) {
			learns = append(learns, c)
		}
	}
	for _, c := range learns {
		c.link = link
	}
}

func (h *propPairingHarness) check(t *rapid.T) {
	for tok, c := range h.live {
		got, ok := h.svc.authenticateInfo(tok)
		if !ok {
			t.Fatalf("issued and never revoked token for %s (%s) no longer authenticates", c.id, c.kind)
		}
		if got.ID != c.id || got.Kind != c.kind || got.HostScreenView != c.screenView ||
			got.HostDesktopControl != c.desktopControl || got.RemoteExec != c.remoteExec || got.AuthzVersion != c.authzVersion {
			t.Fatalf("credential drifted: got id=%s kind=%s view=%v control=%v exec=%v authz=%d, want %+v",
				got.ID, got.Kind, got.HostScreenView, got.HostDesktopControl, got.RemoteExec, got.AuthzVersion, *c)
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
// a pairing challenge is single use, dies after five wrong secrets, never
// accepts a device proof signed for another challenge, and hands out no more
// than the caller that opened it holds; a device that pairs again, by code,
// over its link or through the owner's iCloud account, receives no grant that
// any credential of its own lacks, and holds at most one credential of each
// kind; a mesh peer holds one credential and starts without any grant; an
// untrusted Tailscale mesh credential can never run commands.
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
			"autoPair":          h.autoPair,
			"tailscale":         h.tailscale,
			"ensureICloud":      h.ensureICloud,
			"revoke":            h.revoke,
			"revokeAllICloud":   h.revokeAllICloud,
			"setPermissions":    h.setPermissions,
			"restart":           h.restart,
			"markAuthenticated": h.markAuthenticated,
			"useOnLink":         h.useOnLink,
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
		info, err := svc.create(testPairingCard("Host"), fullDeviceGrants())
		if err != nil {
			t.Fatal(err)
		}
		wrong := 0
		for _, kind := range seq {
			var attemptErr error
			switch kind {
			case 0:
				_, _, _, attemptErr = svc.exchangeSummary(propWrongPIN(info.PIN), "x", nil, "")
				wrong++
			case 1:
				_, _, _, attemptErr = svc.exchangeSummary(strings.Repeat("cd", 32), "x", nil, "")
				wrong++
			case 2:
				forged := kongproto.SignPairingDevice(device, kongproto.PairingProofExchange, "other")
				_, _, _, attemptErr = svc.exchangeSummary(info.PIN, "x", forged, "")
			}
			if attemptErr == nil {
				t.Fatalf("sequence %v: attempt of kind %d succeeded", seq, kind)
			}
		}
		_, _, _, err = svc.exchangeSummary(info.PIN, "x", nil, "")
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
