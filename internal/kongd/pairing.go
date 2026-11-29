//go:build !ios && !android

package kongd

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type principalKey struct{}

const (
	sessionCookieHost = "__Host-kong_session"
	sessionCookieHTTP = "kong_session"
)

func requestPrincipal(r *http.Request) string {
	if v, _ := r.Context().Value(principalKey{}).(string); v != "" {
		return v
	}
	p := principalFromContext(r.Context())
	switch p.Kind {
	case kongproto.PrincipalKindExternal, "paired_bearer", "tailscale_owner", "tailscale_identified":
		if p.PairedClientID != "" {
			return p.PairedClientID
		}
		if p.TailnetLogin != "" {
			return "ts:" + p.TailnetLogin
		}
		if p.TailnetNode != "" {
			return "ts-node:" + p.TailnetNode
		}
		if p.Display != "" {
			return "ext:" + p.Display
		}
		return "external"
	default:
		return ""
	}
}

func requestOwnsClient(r *http.Request, c *clientState) bool {
	p := requestPrincipal(r)
	return p == "" && sameUserManagement(principalFromContext(r.Context())) && c.Principal.UID != nil && *c.Principal.UID == os.Getuid()
}

type pairedCredential struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	Kind       string    `json:"kind,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at,omitempty"`
	// PendingFirstUse is true for newly auto-minted iCloud peer credentials
	// until that peer actually authenticates at least once. Never-used stale
	// entries are auto-pruned so abandoned CloudKit requests cannot accumulate.

	// Purpose is ""/"general" for connectivity-only credentials and
	// "desktop" for independent per-device host credentials.
	Purpose string `json:"purpose,omitempty"`
	// DesktopDeviceID is immutable for the life of a desktop credential.
	DesktopDeviceID string `json:"desktop_device_id,omitempty"`
	// ICloudPeerID binds a credential to a specific same-iCloud peer device.
	ICloudPeerID string `json:"icloud_peer_id,omitempty"`
	// HostScreenView and HostDesktopControl are off until the Mac user
	// explicitly grants them for this device.
	HostScreenView     bool `json:"host_screen_view,omitempty"`
	HostDesktopControl bool `json:"host_desktop_control,omitempty"`
	// AuthzVersion increments on every permission change and invalidates
	// outstanding host-stream tickets.
	AuthzVersion int `json:"authz_version,omitempty"`
}

func (c pairedCredential) isSharedICloud() bool {
	return strings.EqualFold(strings.TrimSpace(c.Kind), "icloud") && strings.TrimSpace(c.ICloudPeerID) == ""
}

type pairingService struct {
	mu          sync.Mutex
	db          *kongdb.DB
	nonceHash   string
	pinHash     string
	pinFailures int
	expires     time.Time
	purpose     string
	credentials map[string]pairedCredential
	loadErr     error
}

func newPairingService(dir string) *pairingService {
	p := &pairingService{credentials: map[string]pairedCredential{}}
	if strings.TrimSpace(dir) == "" {
		return p
	}
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		p.loadErr = err
		return p
	}
	p.db = db
	rows, lErr := db.ListPairedDevices()
	if lErr != nil {
		p.loadErr = lErr
		return p
	}
	hasSharedICloud := false
	for _, r := range rows {
		if strings.EqualFold(strings.TrimSpace(r.Kind), "icloud") &&
			strings.TrimSpace(r.DeviceID) == "" &&
			strings.TrimSpace(r.TokenPlaintext) != "" {
			hasSharedICloud = true
			break
		}
	}
	needsPersist := false
	for _, r := range rows {
		kind := "paired"
		if strings.EqualFold(strings.TrimSpace(r.Kind), "icloud") {
			kind = "icloud"
		}
		if hasSharedICloud && kind == "icloud" && strings.TrimSpace(r.DeviceID) != "" {
			needsPersist = true
			continue
		}
		var lastSeen time.Time
		if r.LastSeenAtMs > 0 {
			lastSeen = time.UnixMilli(r.LastSeenAtMs)
		}
		label := r.Label
		if kind == "icloud" && strings.TrimSpace(r.DeviceID) == "" && label != "iCloud Mesh" {
			label = "iCloud Mesh"
			needsPersist = true
		}
		cred := pairedCredential{
			ID:                 r.ID,
			Label:              label,
			Kind:               kind,
			CreatedAt:          time.UnixMilli(r.CreatedAtMs),
			LastSeenAt:         lastSeen,
			HostScreenView:     r.ScreenView,
			HostDesktopControl: r.DesktopControl,
			AuthzVersion:       max(1, r.AuthzVersion),
		}
		if kind == "icloud" {
			cred.ICloudPeerID = r.DeviceID
		} else {
			cred.DesktopDeviceID = r.DeviceID
		}
		p.credentials[r.TokenSHA256] = cred
	}
	if needsPersist {
		_ = p.persistCredentialsLocked(nil)
	}
	return p
}

func (p *pairingService) persistCredentialsLocked(icloudPlaintext map[string]string) error {
	if p.db == nil {
		return nil
	}
	// Preserve any existing token_plaintext for kind='icloud' rows unless overwritten.
	existingPlain := make(map[string]string)
	if oldRows, err := p.db.ListPairedDevices(); err == nil {
		for _, r := range oldRows {
			if r.Kind == "icloud" && r.TokenPlaintext != "" {
				existingPlain[r.ID] = r.TokenPlaintext
			}
		}
	}
	for id, tok := range icloudPlaintext {
		existingPlain[id] = tok
	}
	rows := make([]kongdb.PairedDeviceRow, 0, len(p.credentials))
	for hash, c := range p.credentials {
		kind := "paired"
		deviceID := c.DesktopDeviceID
		plain := ""
		if strings.EqualFold(strings.TrimSpace(c.Kind), "icloud") || c.ICloudPeerID != "" || existingPlain[c.ID] != "" {
			kind = "icloud"
			deviceID = c.ICloudPeerID
			plain = existingPlain[c.ID]
		}
		var lastSeenMs int64
		if !c.LastSeenAt.IsZero() {
			lastSeenMs = c.LastSeenAt.UnixMilli()
		}
		rows = append(rows, kongdb.PairedDeviceRow{
			ID:             c.ID,
			TokenSHA256:    hash,
			TokenPlaintext: plain,
			Kind:           kind,
			DeviceID:       deviceID,
			Label:          c.Label,
			ScreenView:     c.HostScreenView,
			DesktopControl: c.HostDesktopControl,
			AuthzVersion:   max(1, c.AuthzVersion),
			CreatedAtMs:    c.CreatedAt.UnixMilli(),
			LastSeenAtMs:   lastSeenMs,
		})
	}
	return p.db.ReplacePairedDevices(rows)
}

func secretHash(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }

func randomPIN6() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func (p *pairingService) clearChallengeLocked() {
	p.nonceHash = ""
	p.pinHash = ""
	p.pinFailures = 0
	p.expires = time.Time{}
	p.purpose = ""
}

//archlint:keep platform-specific helper invoked by package tests
func (p *pairingService) create(card kongproto.HostCard) (kongproto.PairingInfo, error) {
	return p.createWithNodeCard(card, nil)
}

func (p *pairingService) createWithNodeCard(card kongproto.HostCard, nodeCard *kongproto.NodeCard) (kongproto.PairingInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return kongproto.PairingInfo{}, p.loadErr
	}
	var clean []string
	for _, ep := range card.Endpoints {
		ep = strings.TrimSpace(ep)
		if irohID, _, ok := kongproto.ParseP2PTarget(ep); ok && irohID != "" {
			clean = kongproto.AppendUniqueString(clean, kongproto.FormatIrohP2PEndpoint(irohID))
			continue
		}
		u, err := url.Parse(ep)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			continue
		}
		if kongproto.ValidateRemoteEndpoint(ep) != nil {
			continue
		}
		clean = kongproto.AppendUniqueString(clean, ep)
	}
	clean = kongproto.SortEndpointsByPreference(clean)
	if len(clean) == 0 {
		return kongproto.PairingInfo{}, errors.New("A secure remote address is not available yet.")
	}
	pin, err := randomPIN6()
	if err != nil {
		return kongproto.PairingInfo{}, err
	}
	nonce := randomHex(32)
	fp, _ := kongproto.NormalizeTLSFingerprint(card.TLSFingerprint)
	var cardCopy *kongproto.NodeCard
	if nodeCard != nil {
		nc := nodeCard.Normalized()
		cardCopy = &nc
	}
	bundle := kongproto.PairingBundle{
		Version:         2,
		Card:            cardCopy,
		HostID:          strings.TrimSpace(card.HostID),
		Label:           strings.TrimSpace(card.Label),
		Endpoints:       clean,
		TLSFP:           fp,
		Token:           nonce,
		IrohRelayURL:    strings.TrimSpace(card.IrohRelayURL),
		IrohDirectAddrs: kongproto.UniqueTrimmedStrings(card.IrohDirectAddrs),
	}
	code, err := kongrpc.EncodePairingCode(bundle)
	if err != nil {
		return kongproto.PairingInfo{}, err
	}
	p.nonceHash = secretHash(nonce)
	p.pinHash = secretHash(pin)
	p.pinFailures = 0
	p.expires = time.Now().Add(10 * time.Minute)
	p.purpose = ""
	return kongproto.PairingInfo{
		Code:      code,
		PIN:       pin,
		Bundle:    bundle,
		ExpiresAt: p.expires,
	}, nil
}

func normalizePairingPurpose(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", kongproto.PairingPurposeGeneral:
		return ""
	default:
		return "invalid"
	}
}

func (p *pairingService) cancel() {
	p.mu.Lock()
	p.clearChallengeLocked()
	p.mu.Unlock()
}

//archlint:keep platform-specific helper invoked by package tests
func (p *pairingService) exchange(secret, label string) (string, error) {
	tok, _, err := p.exchangeSummary(secret, label, "")
	return tok, err
}

func isInternalPeerLabel(label string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(label)), "kongd-peer:")
}

func isGenericPairedClientLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "", "kong", "kong.app", "kong desktop", "kong mobile", "icloud mesh",
		"kong-cli", "kong-update", "kong-stop", "kong-activation", "kongd-remote-driver":
		return true
	default:
		return false
	}
}

func truncatePairedLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) <= 128 {
		return s
	}
	var b strings.Builder
	b.Grow(128)
	for _, r := range s {
		if b.Len()+len(string(r)) > 128 {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func observedPairedDeviceLabel(info *kongproto.ClientSelfInfo) string {
	if info == nil || strings.EqualFold(strings.TrimSpace(info.Kind), "mesh_peer") {
		return ""
	}
	lbl := truncatePairedLabel(info.Label)
	if isGenericPairedClientLabel(lbl) || isInternalPeerLabel(lbl) {
		return ""
	}
	return lbl
}

func (p *pairingService) issueCredentialLocked(label, purpose, desktopDeviceID, icloudPeerID string, defaultRemoteView bool) (string, kongproto.PairedClientSummary, error) {
	if len(label) > 128 {
		return "", kongproto.PairedClientSummary{}, errors.New("Client label is too long.")
	}
	token := randomHex(32)
	hash := secretHash(token)
	if len(p.credentials) >= 128 {
		return "", kongproto.PairedClientSummary{}, errors.New("Too many paired clients.")
	}
	kind := "paired"
	if strings.TrimSpace(icloudPeerID) != "" || defaultRemoteView {
		kind = "icloud"
	}
	cred := pairedCredential{
		ID:                 randomHex(16),
		Label:              strings.TrimSpace(label),
		Kind:               kind,
		CreatedAt:          time.Now(),
		Purpose:            purpose,
		HostScreenView:     defaultRemoteView,
		HostDesktopControl: defaultRemoteView,
		AuthzVersion:       1,
	}
	if strings.TrimSpace(desktopDeviceID) != "" {
		cred.DesktopDeviceID = strings.TrimSpace(desktopDeviceID)
	}
	if strings.TrimSpace(icloudPeerID) != "" {
		cred.ICloudPeerID = strings.TrimSpace(icloudPeerID)
	}
	p.credentials[hash] = cred
	var plainMap map[string]string
	if cred.ICloudPeerID != "" || defaultRemoteView {
		plainMap = map[string]string{cred.ID: token}
	}
	if err := p.persistCredentialsLocked(plainMap); err != nil {
		delete(p.credentials, hash)
		return "", kongproto.PairedClientSummary{}, err
	}
	return token, summaryFromCredential(cred), nil
}

func summaryFromCredential(c pairedCredential) kongproto.PairedClientSummary {
	return kongproto.PairedClientSummary{
		ID:                 c.ID,
		Label:              c.Label,
		Kind:               c.Kind,
		CreatedAt:          c.CreatedAt,
		LastSeenAt:         c.LastSeenAt,
		Purpose:            c.Purpose,
		DesktopDeviceID:    c.DesktopDeviceID,
		ICloudPeerID:       c.ICloudPeerID,
		HostScreenView:     c.HostScreenView,
		HostDesktopControl: c.HostDesktopControl,
		AuthzVersion:       c.AuthzVersion,
	}
}

func (p *pairingService) mint(label string) (string, kongproto.PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", kongproto.PairedClientSummary{}, p.loadErr
	}
	return p.issueCredentialLocked(label, "", "", "", false)
}

func (p *pairingService) pruneLegacyICloudPeersLocked() bool {
	pruned := false
	for h, c := range p.credentials {
		if strings.EqualFold(strings.TrimSpace(c.Kind), "icloud") && strings.TrimSpace(c.ICloudPeerID) != "" {
			delete(p.credentials, h)
			pruned = true
		}
	}
	return pruned
}

// ensureSharedICloudToken returns or mints the shared kind='icloud' credential for same-account CloudKit peers,
// reading token_plaintext from paired_devices across restarts when existingID still matches.
func (p *pairingService) ensureSharedICloudToken(label, existingID string) (string, kongproto.PairedClientSummary, bool, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "iCloud Mesh"
	}
	if len(label) > 128 {
		return "", kongproto.PairedClientSummary{}, false, errors.New("Client label is too long.")
	}
	existingID = strings.TrimSpace(existingID)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", kongproto.PairedClientSummary{}, false, p.loadErr
	}
	if existingID != "" && p.db != nil {
		if rows, err := p.db.ListPairedDevices(); err == nil {
			for _, r := range rows {
				if r.ID == existingID && r.Kind == "icloud" && r.TokenPlaintext != "" {
					if c, ok := p.credentials[r.TokenSHA256]; ok && c.ID == existingID {
						dirty := p.pruneLegacyICloudPeersLocked()
						if c.Label != "iCloud Mesh" {
							c.Label = "iCloud Mesh"
							dirty = true
						}
						if dirty {
							p.credentials[r.TokenSHA256] = c
							_ = p.persistCredentialsLocked(nil)
						}
						return r.TokenPlaintext, summaryFromCredential(c), false, nil
					}
				}
			}
		}
	}
	token, summary, err := p.issueCredentialLocked(label, kongproto.PairingPurposeGeneral, "", "", true)
	if err == nil && p.pruneLegacyICloudPeersLocked() {
		_ = p.persistCredentialsLocked(map[string]string{summary.ID: token})
	}
	return token, summary, true, err
}

// ensureICloudMesh mints a credential for same-iCloud mesh traffic.
// Same-account mesh devices default-allow RemoteView screen view and desktop
// control while remaining individually toggleable and revocable on the host.
//
//archlint:keep platform-specific helper invoked by package tests
func (p *pairingService) ensureICloudMesh(label, existingID string) (string, kongproto.PairedClientSummary, bool, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "iCloud Mesh"
	}
	if len(label) > 128 {
		return "", kongproto.PairedClientSummary{}, false, errors.New("Client label is too long.")
	}
	existingID = strings.TrimSpace(existingID)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", kongproto.PairedClientSummary{}, false, p.loadErr
	}
	if existingID != "" {
		for _, c := range p.credentials {
			if c.ID != existingID {
				continue
			}
			if c.Purpose == "" || c.Purpose == kongproto.PairingPurposeGeneral {
				return "", summaryFromCredential(c), false, nil
			}
			break
		}
	}
	token, summary, err := p.issueCredentialLocked(label, kongproto.PairingPurposeGeneral, "", "", true)
	return token, summary, true, err
}

// updateLabelIfGeneric replaces a placeholder label (or refreshes a bound
// iCloud peer's name) when the paired device connects and reports its real
// device name in WebSocket hello.
func (p *pairingService) updateLabelIfGeneric(id, label string) (kongproto.PairedClientSummary, bool, error) {
	id = strings.TrimSpace(id)
	label = truncatePairedLabel(label)
	if id == "" || isGenericPairedClientLabel(label) || isInternalPeerLabel(label) {
		return kongproto.PairedClientSummary{}, false, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return kongproto.PairedClientSummary{}, false, p.loadErr
	}
	for h, c := range p.credentials {
		if c.ID != id {
			continue
		}
		if c.isSharedICloud() {
			return summaryFromCredential(c), false, nil
		}
		if !isGenericPairedClientLabel(c.Label) && !isInternalPeerLabel(c.Label) && c.ICloudPeerID == "" {
			return summaryFromCredential(c), false, nil
		}
		if c.Label == label {
			return summaryFromCredential(c), false, nil
		}
		prev := c
		c.Label = label
		p.credentials[h] = c
		if err := p.persistCredentialsLocked(nil); err != nil {
			p.credentials[h] = prev
			return kongproto.PairedClientSummary{}, false, err
		}
		return summaryFromCredential(c), true, nil
	}
	return kongproto.PairedClientSummary{}, false, nil
}

func (p *pairingService) revokeAllICloud() ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return nil, p.loadErr
	}
	removed := make(map[string]pairedCredential)
	var ids []string
	for h, c := range p.credentials {
		if strings.EqualFold(strings.TrimSpace(c.Kind), "icloud") || strings.TrimSpace(c.ICloudPeerID) != "" {
			removed[h] = c
			ids = append(ids, c.ID)
			delete(p.credentials, h)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if err := p.persistCredentialsLocked(nil); err != nil {
		for h, c := range removed {
			p.credentials[h] = c
		}
		return nil, err
	}
	return ids, nil
}

func (p *pairingService) exchangeSummary(secret, label, purpose string) (string, kongproto.PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", kongproto.PairedClientSummary{}, p.loadErr
	}
	want := normalizePairingPurpose(purpose)
	if want == "invalid" {
		return "", kongproto.PairedClientSummary{}, errors.New("Unsupported pairing purpose.")
	}
	secret = strings.TrimSpace(secret)
	if (p.nonceHash == "" && p.pinHash == "") || time.Now().After(p.expires) {
		p.clearChallengeLocked()
		return "", kongproto.PairedClientSummary{}, errors.New("The pairing code is invalid or expired.")
	}
	// Both sides must agree on the purpose. A desktop invitation cannot be
	// redeemed as a general credential (which old clients would store as a
	// generic HostRecord.Token), and a general invitation cannot be upgraded.
	if want != p.purpose {
		return "", kongproto.PairedClientSummary{}, errors.New("This pairing invitation is for a different kind of client.")
	}
	h := secretHash(secret)
	nonceMatch := p.nonceHash != "" && kongrpc.ValidPairingSecret(secret) && h == p.nonceHash
	pinMatch := p.pinHash != "" && kongrpc.ValidPairingPIN(secret) && h == p.pinHash
	if !nonceMatch && !pinMatch {
		if p.pinHash != "" {
			p.pinFailures++
			if p.pinFailures >= 5 {
				p.clearChallengeLocked()
			}
		}
		return "", kongproto.PairedClientSummary{}, errors.New("The pairing code is invalid or expired.")
	}
	token, summary, err := p.issueCredentialLocked(label, p.purpose, "", "", false)
	if err != nil {
		return "", kongproto.PairedClientSummary{}, err
	}
	p.clearChallengeLocked()
	return token, summary, nil
}

//archlint:keep platform-specific helper invoked by package tests
func (p *pairingService) authenticate(token string) string {
	cred, ok := p.authenticateInfo(token)
	if !ok {
		return ""
	}
	return cred.ID
}

func (p *pairingService) authenticateInfo(token string) (pairedCredential, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if token == "" || p.loadErr != nil {
		return pairedCredential{}, false
	}
	cred, ok := p.credentials[secretHash(token)]
	return cred, ok && cred.ID != ""
}

// markAuthenticated authenticates a real peer request and lazily records
// first/periodic use (at most once per 24h after initial use to keep disk I/O
// at zero during ordinary traffic).
func (p *pairingService) markAuthenticated(token string) (pairedCredential, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if token == "" || p.loadErr != nil {
		return pairedCredential{}, false
	}
	hash := secretHash(token)
	cred, ok := p.credentials[hash]
	if !ok || cred.ID == "" {
		return pairedCredential{}, false
	}
	now := time.Now()
	if cred.LastSeenAt.IsZero() || now.Sub(cred.LastSeenAt) >= 24*time.Hour {
		cred.LastSeenAt = now
		p.credentials[hash] = cred
		_ = p.persistCredentialsLocked(nil)
	}
	return cred, true
}

func (p *pairingService) list() ([]kongproto.PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return nil, p.loadErr
	}
	out := make([]kongproto.PairedClientSummary, 0, len(p.credentials))
	for _, c := range p.credentials {
		out = append(out, summaryFromCredential(c))
	}
	sort.Slice(out, func(i, j int) bool {
		si, sj := out[i].IsSharedICloud(), out[j].IsSharedICloud()
		if si != sj {
			return si
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// pairedCredentialByID returns the paired client matching this credential ID
// (or legacy desktop_device_id), if it still exists.
func (p *pairingService) pairedCredentialByID(id string) (kongproto.PairedClientSummary, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return kongproto.PairedClientSummary{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.credentials {
		if c.ID == id || (c.DesktopDeviceID != "" && c.DesktopDeviceID == id) {
			return summaryFromCredential(c), true
		}
	}
	return kongproto.PairedClientSummary{}, false
}
