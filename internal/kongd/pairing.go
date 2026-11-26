//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/kongdb"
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
	case PrincipalKindExternal, "paired_bearer", "tailscale_owner", "tailscale_identified":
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
	for _, r := range rows {
		var lastSeen time.Time
		if r.LastSeenAtMs > 0 {
			lastSeen = time.UnixMilli(r.LastSeenAtMs)
		}
		cred := pairedCredential{
			ID:                 r.ID,
			Label:              r.Label,
			CreatedAt:          time.UnixMilli(r.CreatedAtMs),
			LastSeenAt:         lastSeen,
			HostScreenView:     r.ScreenView,
			HostDesktopControl: r.DesktopControl,
			AuthzVersion:       max(1, r.AuthzVersion),
		}
		if r.Kind == "icloud" {
			cred.ICloudPeerID = r.DeviceID
		} else {
			cred.DesktopDeviceID = r.DeviceID
		}
		p.credentials[r.TokenSHA256] = cred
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
		if c.ICloudPeerID != "" || existingPlain[c.ID] != "" {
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

func (p *pairingService) create(card HostCard) (PairingInfo, error) {
	return p.createWithNodeCard(card, nil)
}

func (p *pairingService) createWithNodeCard(card HostCard, nodeCard *NodeCard) (PairingInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return PairingInfo{}, p.loadErr
	}
	var clean []string
	for _, ep := range card.Endpoints {
		ep = strings.TrimSpace(ep)
		if irohID, _, ok := ParseP2PTarget(ep); ok && irohID != "" {
			clean = appendUniqueString(clean, FormatIrohP2PEndpoint(irohID))
			continue
		}
		u, err := url.Parse(ep)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			continue
		}
		if ValidateRemoteEndpoint(ep) != nil {
			continue
		}
		clean = appendUniqueString(clean, ep)
	}
	clean = SortEndpointsByPreference(clean)
	if len(clean) == 0 {
		return PairingInfo{}, errors.New("A secure remote address is not available yet.")
	}
	pin, err := randomPIN6()
	if err != nil {
		return PairingInfo{}, err
	}
	nonce := randomHex(32)
	fp, _ := NormalizeTLSFingerprint(card.TLSFingerprint)
	var cardCopy *NodeCard
	if nodeCard != nil {
		nc := nodeCard.Normalized()
		cardCopy = &nc
	}
	bundle := PairingBundle{
		Version:         2,
		Card:            cardCopy,
		HostID:          strings.TrimSpace(card.HostID),
		Label:           strings.TrimSpace(card.Label),
		Endpoints:       clean,
		TLSFP:           fp,
		Token:           nonce,
		IrohRelayURL:    strings.TrimSpace(card.IrohRelayURL),
		IrohDirectAddrs: uniqueTrimmedStrings(card.IrohDirectAddrs),
	}
	code, err := EncodePairingCode(bundle)
	if err != nil {
		return PairingInfo{}, err
	}
	p.nonceHash = secretHash(nonce)
	p.pinHash = secretHash(pin)
	p.pinFailures = 0
	p.expires = time.Now().Add(10 * time.Minute)
	p.purpose = ""
	return PairingInfo{
		Code:      code,
		PIN:       pin,
		Bundle:    bundle,
		ExpiresAt: p.expires,
	}, nil
}

func normalizePairingPurpose(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", PairingPurposeGeneral:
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

func (p *pairingService) exchange(secret, label string) (string, error) {
	tok, _, err := p.exchangeSummary(secret, label, "")
	return tok, err
}

func isGenericPairedClientLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "", "kong", "kong.app", "kong desktop", "kong mobile", "icloud mesh",
		"kong-cli", "kong-update", "kong-stop", "kongd-remote-driver":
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

func observedPairedDeviceLabel(info *ClientSelfInfo) string {
	if info == nil {
		return ""
	}
	lbl := truncatePairedLabel(info.Label)
	if isGenericPairedClientLabel(lbl) {
		return ""
	}
	return lbl
}

func (p *pairingService) issueCredentialLocked(label, purpose, desktopDeviceID, icloudPeerID string, defaultRemoteView bool) (string, PairedClientSummary, error) {
	if len(label) > 128 {
		return "", PairedClientSummary{}, errors.New("Client label is too long.")
	}
	token := randomHex(32)
	hash := secretHash(token)
	if len(p.credentials) >= 128 {
		return "", PairedClientSummary{}, errors.New("Too many paired clients.")
	}
	cred := pairedCredential{
		ID:                 randomHex(16),
		Label:              strings.TrimSpace(label),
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
		return "", PairedClientSummary{}, err
	}
	return token, summaryFromCredential(cred), nil
}

func summaryFromCredential(c pairedCredential) PairedClientSummary {
	return PairedClientSummary{
		ID:                 c.ID,
		Label:              c.Label,
		CreatedAt:          c.CreatedAt,
		Purpose:            c.Purpose,
		DesktopDeviceID:    c.DesktopDeviceID,
		ICloudPeerID:       c.ICloudPeerID,
		HostScreenView:     c.HostScreenView,
		HostDesktopControl: c.HostDesktopControl,
		AuthzVersion:       c.AuthzVersion,
	}
}

func (p *pairingService) mint(label string) (string, PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", PairedClientSummary{}, p.loadErr
	}
	return p.issueCredentialLocked(label, "", "", "", false)
}

// ensureSharedICloudToken returns or mints the shared kind='icloud' credential for same-account CloudKit peers,
// reading token_plaintext from paired_devices across restarts when existingID still matches.
func (p *pairingService) ensureSharedICloudToken(label, existingID string) (string, PairedClientSummary, bool, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "iCloud Mesh"
	}
	if len(label) > 128 {
		return "", PairedClientSummary{}, false, errors.New("Client label is too long.")
	}
	existingID = strings.TrimSpace(existingID)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", PairedClientSummary{}, false, p.loadErr
	}
	if existingID != "" && p.db != nil {
		if rows, err := p.db.ListPairedDevices(); err == nil {
			for _, r := range rows {
				if r.ID == existingID && r.Kind == "icloud" && r.TokenPlaintext != "" {
					if c, ok := p.credentials[r.TokenSHA256]; ok && c.ID == existingID {
						return r.TokenPlaintext, summaryFromCredential(c), false, nil
					}
				}
			}
		}
	}
	token, summary, err := p.issueCredentialLocked(label, PairingPurposeGeneral, "", "", true)
	return token, summary, true, err
}

// ensureICloudMesh mints a credential for same-iCloud mesh traffic.
// Same-account mesh devices default-allow RemoteView screen view and desktop
// control while remaining individually toggleable and revocable on the host.
func (p *pairingService) ensureICloudMesh(label, existingID string) (string, PairedClientSummary, bool, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "iCloud Mesh"
	}
	if len(label) > 128 {
		return "", PairedClientSummary{}, false, errors.New("Client label is too long.")
	}
	existingID = strings.TrimSpace(existingID)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", PairedClientSummary{}, false, p.loadErr
	}
	if existingID != "" {
		for _, c := range p.credentials {
			if c.ID != existingID {
				continue
			}
			if c.Purpose == "" || c.Purpose == PairingPurposeGeneral {
				return "", summaryFromCredential(c), false, nil
			}
			break
		}
	}
	token, summary, err := p.issueCredentialLocked(label, PairingPurposeGeneral, "", "", true)
	return token, summary, true, err
}

// updateLabelIfGeneric replaces a placeholder label (or refreshes a bound
// iCloud peer's name) when the paired device connects and reports its real
// device name in WebSocket hello.
func (p *pairingService) updateLabelIfGeneric(id, label string) (PairedClientSummary, bool, error) {
	id = strings.TrimSpace(id)
	label = truncatePairedLabel(label)
	if id == "" || isGenericPairedClientLabel(label) {
		return PairedClientSummary{}, false, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return PairedClientSummary{}, false, p.loadErr
	}
	for h, c := range p.credentials {
		if c.ID != id {
			continue
		}
		if !isGenericPairedClientLabel(c.Label) && c.ICloudPeerID == "" {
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
			return PairedClientSummary{}, false, err
		}
		return summaryFromCredential(c), true, nil
	}
	return PairedClientSummary{}, false, nil
}

func (p *pairingService) exchangeSummary(secret, label, purpose string) (string, PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", PairedClientSummary{}, p.loadErr
	}
	want := normalizePairingPurpose(purpose)
	if want == "invalid" {
		return "", PairedClientSummary{}, errors.New("Unsupported pairing purpose.")
	}
	secret = strings.TrimSpace(secret)
	if (p.nonceHash == "" && p.pinHash == "") || time.Now().After(p.expires) {
		p.clearChallengeLocked()
		return "", PairedClientSummary{}, errors.New("The pairing code is invalid or expired.")
	}
	// Both sides must agree on the purpose. A desktop invitation cannot be
	// redeemed as a general credential (which old clients would store as a
	// generic HostRecord.Token), and a general invitation cannot be upgraded.
	if want != p.purpose {
		return "", PairedClientSummary{}, errors.New("This pairing invitation is for a different kind of client.")
	}
	h := secretHash(secret)
	nonceMatch := p.nonceHash != "" && validPairingSecret(secret) && h == p.nonceHash
	pinMatch := p.pinHash != "" && validPairingPIN(secret) && h == p.pinHash
	if !nonceMatch && !pinMatch {
		if p.pinHash != "" {
			p.pinFailures++
			if p.pinFailures >= 5 {
				p.clearChallengeLocked()
			}
		}
		return "", PairedClientSummary{}, errors.New("The pairing code is invalid or expired.")
	}
	token, summary, err := p.issueCredentialLocked(label, p.purpose, "", "", false)
	if err != nil {
		return "", PairedClientSummary{}, err
	}
	p.clearChallengeLocked()
	return token, summary, nil
}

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

func (p *pairingService) list() ([]PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return nil, p.loadErr
	}
	out := make([]PairedClientSummary, 0, len(p.credentials))
	for _, c := range p.credentials {
		out = append(out, summaryFromCredential(c))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// pairedCredentialByID returns the paired client matching this credential ID
// (or legacy desktop_device_id), if it still exists.
func (p *pairingService) pairedCredentialByID(id string) (PairedClientSummary, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return PairedClientSummary{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.credentials {
		if c.ID == id || (c.DesktopDeviceID != "" && c.DesktopDeviceID == id) {
			return summaryFromCredential(c), true
		}
	}
	return PairedClientSummary{}, false
}

// setDesktopPermissions updates one paired device's remote-host permissions and
// returns the new summary. Turning view off also clears control.
func (p *pairingService) setDesktopPermissions(deviceID string, screenView, desktopControl bool) (PairedClientSummary, bool, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return PairedClientSummary{}, false, errors.New("client_id is required")
	}
	if desktopControl && !screenView {
		screenView = true
	}
	if !screenView {
		desktopControl = false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return PairedClientSummary{}, false, p.loadErr
	}
	targetHash := ""
	var updated PairedClientSummary
	for h, c := range p.credentials {
		if c.ID == deviceID || (c.DesktopDeviceID != "" && c.DesktopDeviceID == deviceID) {
			targetHash = h
			c.HostScreenView = screenView
			c.HostDesktopControl = desktopControl
			if c.AuthzVersion == 0 {
				c.AuthzVersion = 1
			}
			c.AuthzVersion++
			p.credentials[h] = c
			updated = summaryFromCredential(c)
			break
		}
	}
	if targetHash == "" {
		return PairedClientSummary{}, false, nil
	}
	if err := p.persistCredentialsLocked(nil); err != nil {
		return PairedClientSummary{}, false, err
	}
	return updated, true, nil
}

func (p *pairingService) revoke(id string) (bool, error) {
	removed, _, err := p.revokeWithInfo(id)
	return removed, err
}

func (p *pairingService) revokeWithInfo(id string) (bool, pairedCredential, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, pairedCredential{}, errors.New("client id is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return false, pairedCredential{}, p.loadErr
	}
	targetHash := ""
	for h, c := range p.credentials {
		if c.ID == id {
			targetHash = h
			break
		}
	}
	if targetHash == "" {
		return false, pairedCredential{}, nil
	}
	removed := p.credentials[targetHash]
	delete(p.credentials, targetHash)
	if err := p.persistCredentialsLocked(nil); err != nil {
		p.credentials[targetHash] = removed
		return false, pairedCredential{}, err
	}
	return true, removed, nil
}

func extractBearerOrSessionCookie(r *http.Request) (token string, fromCookie bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		if tok := strings.TrimSpace(auth[7:]); tok != "" {
			return tok, false
		}
	}
	if c, err := r.Cookie(sessionCookieHost); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value), true
	}
	if c, err := r.Cookie(sessionCookieHTTP); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value), true
	}
	return "", false
}

func setPairedSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	isHTTPS := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	name := sessionCookieHTTP
	if isHTTPS {
		name = sessionCookieHost
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   365 * 24 * 3600,
	})
}

func (s *Server) registerManagementRoutes(m *http.ServeMux) {
	m.HandleFunc("/api/settings", s.localManagement(s.handleSettings))
	m.HandleFunc("/api/client/preferences", s.localManagement(s.handleClientPreferences))
	m.HandleFunc("/api/clients/command", s.localManagement(s.handleClientCommand))
	m.HandleFunc("/api/clients/command/result", s.localManagement(s.handleCommandResult))
	m.HandleFunc("/api/network/login", s.localManagement(s.handleNetworkLogin))
	m.HandleFunc("/api/network/logout", s.localManagement(s.handleNetworkLogout))
	m.HandleFunc("/api/network/rename", s.localManagement(s.handleNetworkRename))
	m.HandleFunc("/api/pairing", s.localManagement(s.handlePairing))
	m.HandleFunc("/api/pairing/clients", s.localManagement(s.handlePairedClients))
	m.HandleFunc("/api/icloud/sync", s.localManagement(s.handleICloudSync))
}

func (s *Server) currentHostCardLocked() HostCard {
	var endpoints []string
	for _, a := range s.network.LANAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = appendUniqueString(endpoints, a)
		}
	}
	for _, a := range s.network.TailscaleAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = appendUniqueString(endpoints, a)
		}
	}
	for _, a := range s.network.P2PAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = appendUniqueString(endpoints, a)
		}
	}
	if a := strings.TrimSpace(s.network.Address); a != "" {
		endpoints = appendUniqueString(endpoints, a)
	}
	endpoints = SortEndpointsByPreference(endpoints)
	return HostCard{
		HostID:          s.hostID,
		Label:           s.currentHostLabelLocked(),
		Endpoints:       endpoints,
		TLSFingerprint:  s.network.TLSFingerprint,
		IrohRelayURL:    strings.TrimSpace(s.network.IrohRelayURL),
		IrohDirectAddrs: FilterPublishableIrohDirectAddrs(s.network.IrohDirectAddrs),
	}
}

func (s *Server) handlePairing(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodDelete:
		s.pairing.cancel()
		w.WriteHeader(204)
	case http.MethodPost:
		s.mu.Lock()
		card := s.currentHostCardLocked()
		nodeCard := s.currentNodeCardLocked()
		s.mu.Unlock()
		info, err := s.pairing.createWithNodeCard(card, &nodeCard)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, info)
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) handlePairedClients(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.pairing.list()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"clients": list})
	case http.MethodPost:
		var req struct {
			Label        string `json:"label"`
			Purpose      string `json:"purpose"`
			ExistingID   string `json:"existing_id"`
			AccountScope string `json:"account_scope"`
		}
		if r.Body != nil && r.ContentLength != 0 {
			if !decodeManagement(w, r, &req) {
				return
			}
		}
		var tok string
		var summary PairedClientSummary
		var err error
		if strings.EqualFold(strings.TrimSpace(req.Purpose), PairingPurposeICloud) {
			var changed bool
			tok, summary, changed, err = s.ensureICloudMeshCredential(
				r.Context(),
				req.Label,
				req.ExistingID,
				req.AccountScope,
			)
			if err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			if changed {
				s.applyDesktopPermissionChange(summary)
				s.mu.Lock()
				s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
				s.mu.Unlock()
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]any{"token": tok, "client": summary})
			return
		}
		tok, summary, err = s.pairing.mint(req.Label)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		s.mu.Lock()
		s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
		s.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"token": tok, "client": summary})
	case http.MethodPatch:
		var req struct {
			ClientID           string `json:"client_id"`
			DesktopDeviceID    string `json:"desktop_device_id"`
			HostScreenView     bool   `json:"host_screen_view"`
			HostDesktopControl bool   `json:"host_desktop_control"`
		}
		if !decodeManagement(w, r, &req) {
			return
		}
		id := strings.TrimSpace(req.ClientID)
		if id == "" {
			id = strings.TrimSpace(req.DesktopDeviceID)
		}
		summary, apiErr := s.setDesktopDevicePermissions(principalFromContext(r.Context()), id, req.HostScreenView, req.HostDesktopControl)
		if apiErr != nil {
			status := apiErr.Status
			if status == 0 {
				status = 400
			}
			writeJSON(w, status, map[string]string{"code": apiErr.Code, "error": apiErr.Message})
			return
		}
		list, _ := s.pairing.list()
		writeJSON(w, 200, map[string]any{"client": summary, "clients": list})
	case http.MethodDelete:
		var req struct {
			ID string `json:"id"`
		}
		if !decodeManagement(w, r, &req) {
			return
		}
		removed, revokedCred, err := s.pairing.revokeWithInfo(req.ID)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if removed {
			s.onPairedClientRevoked(revokedCred)
			s.disconnectPairedClient(req.ID)
			if s.remoteHost != nil {
				s.remoteHost.RevokePairedClient(req.ID)
			}
			s.mu.Lock()
			s.broadcastAllLocked("pairing_changed", map[string]any{"revoked_id": req.ID})
			s.mu.Unlock()
		}
		list, _ := s.pairing.list()
		writeJSON(w, 200, map[string]any{"revoked": removed, "clients": list})
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) disconnectPairedClient(pairedID string) {
	pairedID = strings.TrimSpace(pairedID)
	if pairedID == "" {
		return
	}
	var toClose []*controlConn
	s.mu.Lock()
	for _, cl := range s.clients {
		if cl.Principal.PairedClientID == pairedID {
			if cl.ActiveConn != nil {
				toClose = append(toClose, cl.ActiveConn)
			}
			delete(s.tokens, cl.ReconnectToken)
			delete(s.clients, cl.ID)
		}
	}
	s.mu.Unlock()
	for _, cc := range toClose {
		_ = cc.ws.CloseWithStatus(WSClosePolicyViolation, "paired client revoked")
	}
}

func (s *Server) handleNetworkLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	s.mu.Lock()
	v := s.settings
	s.mu.Unlock()
	v.TailscaleEnabled = true
	if v.TailscaleMode == "off" {
		v.TailscaleMode = "tsnet"
	}
	if _, _, err := s.saveNetworkSettings(v); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if err := s.tailnet.Apply(r.Context(), v); err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	authURL, err := s.tailnet.Login(r.Context())
	if err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"url": authURL})
}

func (s *Server) handleNetworkLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	if err := s.tailnet.Logout(r.Context()); err != nil {
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	v := s.settings
	v.TailscaleEnabled = false
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if _, _, err := s.saveNetworkSettings(v); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.pairing.cancel()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleNetworkRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		Hostname string `json:"hostname"`
	}
	if !decodeManagement(w, r, &req) {
		return
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	s.mu.Lock()
	v := s.settings
	s.mu.Unlock()
	v.Hostname = strings.TrimSpace(req.Hostname)
	if err := validateServerSettings(v); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if _, _, err := s.saveNetworkSettings(v); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if err := s.tailnet.Rename(r.Context(), v.Hostname); err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	st := s.statusLocked(nil)
	s.mu.Unlock()
	writeJSON(w, 200, st)
}

func (s *Server) handlePairExchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Token string `json:"token"`
		PIN   string `json:"pin"`
		Label string `json:"label"`
	}
	if !decodeManagement(w, r, &req) {
		return
	}
	secret := strings.TrimSpace(req.Token)
	usedPIN := false
	if secret == "" {
		secret = strings.TrimSpace(req.PIN)
		usedPIN = true
	}
	if baseP, ok := r.Context().Value(ctxKeyPrincipal{}).(Principal); ok {
		if baseP.Transport == "p2p" || baseP.Transport == "relay" {
			// Disallow short 6-digit PIN redemption over public P2P/relay transports
			// (whether passed in "pin" or smuggled in "token").
			if usedPIN || len(secret) < 32 {
				writeJSON(w, 403, map[string]string{
					"error": "6-digit PIN pairing is restricted to local networks; use a full pairing token or iCloud Auto-Mesh over P2P/relay.",
				})
				return
			}
		}
	}
	token, summary, err := s.pairing.exchangeSummary(secret, req.Label, "")
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	card := s.currentHostCardLocked()
	nodeCard := s.currentNodeCardLocked()
	relaySecret := strings.TrimSpace(s.settings.RelayURL)
	s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
	s.mu.Unlock()
	setPairedSessionCookie(w, r, token)
	writeJSON(w, 200, PairExchangeResult{
		Card:        nodeCard,
		AccessToken: token,
		RelaySecret: relaySecret,
		Token:       token,
		Host:        card,
	})
}

func (s *Server) remoteHandler() http.Handler {
	return s.remoteServeHandler(func(r *http.Request) (Principal, error) {
		return s.tailnet.Authorize(r.Context(), r.RemoteAddr)
	})
}

func (s *Server) remoteServeHandler(authFn func(r *http.Request) (Principal, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		// Pairing exchange and same-Apple-ID CloudKit HPKE credential exchange
		// present their own cryptographic proof and must remain reachable across
		// Tailscale, LAN, and Iroh P2P even before a bearer token is issued.
		if r.URL.Path == "/api/pair/exchange" && r.Method == http.MethodPost {
			if baseP, err := authFn(r); err == nil && baseP.Transport != "" {
				r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, baseP))
			}
			s.handlePairExchange(w, r)
			return
		}

		baseP, authErr := authFn(r)
		p := baseP
		pairedOK := false
		if s.pairing != nil {
			if tok, fromCookie := extractBearerOrSessionCookie(r); tok != "" {
				if fromCookie && r.Method != http.MethodGet && r.Method != http.MethodHead && !checkWebSocketOrigin(r, s.cfg.WebSocketOriginPatterns) {
					http.Error(w, "forbidden origin", 403)
					return
				}
				if cred, ok := s.pairing.markAuthenticated(tok); ok {
					disp := cred.Label
					if disp == "" {
						disp = "paired:" + cred.ID[:8]
					}
					transport := "tsnet"
					pathName := "tailscale"
					if authErr == nil {
						if baseP.Transport != "" {
							transport = baseP.Transport
						}
						if baseP.Path != "" {
							pathName = baseP.Path
						}
					}
					if authErr == nil && p.Admission == AdmissionTailscale {
						p.Kind = PrincipalKindExternal
						p.PairedClientID = cred.ID
					} else {
						p = Principal{
							Kind:           PrincipalKindExternal,
							Admission:      AdmissionPairedBearer,
							Transport:      transport,
							Path:           pathName,
							Display:        disp,
							RemoteAddr:     r.RemoteAddr,
							PairedClientID: cred.ID,
						}
					}
					r = r.WithContext(context.WithValue(r.Context(), principalKey{}, cred.ID))
					pairedOK = true
				}
			}
		}
		if authErr != nil && !pairedOK {
			http.Error(w, authErr.Error(), 403)
			return
		}

		// Allow single-use data_ticket on /api/data without requiring headers on cross-origin/mobile WebSocket dialers.
		hasDataTicket := r.URL.Path == "/api/data" && strings.TrimSpace(r.URL.Query().Get("ticket")) != ""
		if !s.checkAdmission(p) && !hasDataTicket {
			http.Error(w, "Pair this client before connecting.", 401)
			return
		}

		r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, p))
		switch r.URL.Path {
		case "/api/ping":
			if r.Method != http.MethodGet {
				http.Error(w, "method not allowed", 405)
				return
			}
			writeJSON(w, 200, map[string]any{
				"ok":      true,
				"host_id": s.hostID,
				"ts":      time.Now().UnixMilli(),
			})
		case "/api/control":
			s.handleControlWS(w, r)
		case "/api/data":
			s.handleDataWS(w, r)
		case "/api/host/stream":
			s.handleHostStream(w, r)
		case "/api/status":
			if r.Method != "GET" {
				http.Error(w, "method not allowed", 405)
				return
			}
			s.mu.Lock()
			st := s.statusForRequestLocked(r)
			s.mu.Unlock()
			st.Network.AuthURL = ""
			st.SocketPath = ""
			if st.Network.Address != "" {
				st.Endpoint = st.Network.Address
			}
			writeJSON(w, 200, st)
		case "/api/help":
			s.handleHTTPHelp(w, r)
		case "/llms.txt":
			s.handleHTTPLLMsTxt(w, r)
		case "/api/clients/command":
			s.handleClientCommand(w, r)
		case "/api/clients/command/result":
			s.handleCommandResult(w, r)
		case "/api/fs/upload":
			s.handleFSUploadBinary(w, r)
		case "/api/fs/download":
			s.handleFSDownloadBinary(w, r)
		case "/api/fs/image":
			s.handleFSImagePreview(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, "/api/device-hub/") {
				s.handleDeviceHubHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/node/loopback/") {
				s.handleNodeLoopbackHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/mesh/node/") {
				s.handleMeshNodeProxyHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/ext/") {
				s.handleExtHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		}
	})
}
