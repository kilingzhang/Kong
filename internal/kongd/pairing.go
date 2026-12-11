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
	"kong/internal/pathfmt"
	"math/big"
	"net/http"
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
	// PairingDeviceKey belongs only to a manual pairing and is not a bearer credential.
	PairingDeviceKey string `json:"-"`

	// Purpose is ""/"general" for connectivity-only credentials and
	// "desktop" for independent per-device host credentials.
	Purpose string `json:"purpose,omitempty"`
	// DesktopDeviceID is immutable for the life of a desktop credential.
	DesktopDeviceID string `json:"desktop_device_id,omitempty"`
	// ICloudPeerID binds a credential to a specific same-iCloud peer device.
	ICloudPeerID string `json:"icloud_peer_id,omitempty"`
	// HostScreenView, HostDesktopControl and RemoteExec are per-device grants.
	// A device that joins the Kong network receives all three by default; the
	// owner can turn any of them off without revoking the pairing.
	HostScreenView     bool `json:"host_screen_view,omitempty"`
	HostDesktopControl bool `json:"host_desktop_control,omitempty"`
	// RemoteExec allows this device to run commands through remote.exec.
	RemoteExec bool `json:"remote_exec,omitempty"`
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
	needsPersist := false
	for _, r := range rows {
		kind := "paired"
		if strings.EqualFold(strings.TrimSpace(r.Kind), "icloud") {
			kind = "icloud"
		} else if strings.HasPrefix(r.PairingDeviceKey, remoteExecMeshKeyPrefix) {
			// paired_devices stores only "paired" and "icloud". A Tailscale mesh
			// credential is recognised by its device key, so it is still a mesh
			// credential after a restart: it has to be trusted before it may run
			// commands, and re-bootstrapping the peer replaces it.
			kind = remoteExecTailscaleKind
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
			RemoteExec:         r.RemoteExec,
			AuthzVersion:       max(1, r.AuthzVersion),
		}
		if kind == "icloud" {
			cred.ICloudPeerID = r.DeviceID
			cred.PairingDeviceKey = r.PairingDeviceKey
		} else {
			cred.DesktopDeviceID = r.DeviceID
			cred.PairingDeviceKey = r.PairingDeviceKey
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
			ID:               c.ID,
			TokenSHA256:      hash,
			TokenPlaintext:   plain,
			Kind:             kind,
			DeviceID:         deviceID,
			PairingDeviceKey: c.PairingDeviceKey,
			Label:            c.Label,
			ScreenView:       c.HostScreenView,
			DesktopControl:   c.HostDesktopControl,
			RemoteExec:       c.RemoteExec,
			AuthzVersion:     max(1, c.AuthzVersion),
			CreatedAtMs:      c.CreatedAt.UnixMilli(),
			LastSeenAtMs:     lastSeenMs,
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
}

// create starts a pairing session for this device's card: the code carries
// the card (device key and roads) and a one-time token; the PIN is the
// short form for the local network.
func (p *pairingService) create(card kongproto.NodeCard) (kongproto.PairingInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return kongproto.PairingInfo{}, p.loadErr
	}
	if card.DeviceKey() == "" {
		return kongproto.PairingInfo{}, errors.New("Other devices can't reach this one yet. Try again in a moment.")
	}
	pin, err := randomPIN6()
	if err != nil {
		return kongproto.PairingInfo{}, err
	}
	nonce := randomHex(32)
	bundle := kongproto.PairingBundle{
		Version: kongrpc.PairingBundleVersion,
		Card:    &card,
		HostID:  strings.TrimSpace(card.HostID),
		Label:   strings.TrimSpace(card.Label),
		Token:   nonce,
	}
	code, err := kongrpc.EncodePairingCode(bundle)
	if err != nil {
		return kongproto.PairingInfo{}, err
	}
	p.nonceHash = secretHash(nonce)
	p.pinHash = secretHash(pin)
	p.pinFailures = 0
	p.expires = time.Now().Add(10 * time.Minute)
	return kongproto.PairingInfo{
		Code:      code,
		PIN:       pin,
		Bundle:    bundle,
		ExpiresAt: p.expires,
	}, nil
}

func (p *pairingService) cancel() {
	p.mu.Lock()
	p.clearChallengeLocked()
	p.mu.Unlock()
}

func isInternalPeerLabel(label string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(label)), "kongd-peer:")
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
	return visiblePairedDeviceLabel(info.Label)
}

func visiblePairedDeviceLabel(raw string) string {
	label := truncatePairedLabel(pathfmt.DisplayHostLabel(raw))
	if kongproto.IsGenericPairedClientLabel(label) || isInternalPeerLabel(label) {
		return ""
	}
	return label
}

func (p *pairingService) issueCredentialLocked(cred pairedCredential) (string, kongproto.PairedClientSummary, []string, error) {
	if len(cred.Label) > 128 {
		return "", kongproto.PairedClientSummary{}, nil, errors.New("Client label is too long.")
	}
	var previous map[string]pairedCredential
	if cred.PairingDeviceKey != "" {
		previous = make(map[string]pairedCredential)
		for hash, existing := range p.credentials {
			sameDevice := existing.Kind == cred.Kind && existing.PairingDeviceKey == cred.PairingDeviceKey
			sameICloudDevice := cred.Kind == "icloud" && cred.ICloudPeerID != "" &&
				existing.Kind == "icloud" && existing.ICloudPeerID == cred.ICloudPeerID
			if sameDevice || sameICloudDevice {
				previous[hash] = existing
			}
		}
		// Re-pairing must not silently restore permissions the owner turned
		// off. The replacement credential inherits every grant from the device
		// it replaces.
		for _, existing := range previous {
			cred.HostScreenView = existing.HostScreenView
			cred.HostDesktopControl = existing.HostDesktopControl
			cred.RemoteExec = existing.RemoteExec
			break
		}
	}
	if len(p.credentials)-len(previous) >= 128 {
		return "", kongproto.PairedClientSummary{}, nil, errors.New("Too many paired clients.")
	}
	var replaced []string
	for hash, existing := range previous {
		delete(p.credentials, hash)
		replaced = append(replaced, existing.ID)
	}
	cred.ID = randomHex(16)
	cred.Label = strings.TrimSpace(cred.Label)
	cred.CreatedAt = time.Now()
	cred.AuthzVersion = 1
	token := randomHex(32)
	hash := secretHash(token)
	p.credentials[hash] = cred
	var plainMap map[string]string
	if cred.Kind == "icloud" && cred.ICloudPeerID == "" {
		plainMap = map[string]string{cred.ID: token}
	}
	if err := p.persistCredentialsLocked(plainMap); err != nil {
		delete(p.credentials, hash)
		for hash, existing := range previous {
			p.credentials[hash] = existing
		}
		return "", kongproto.PairedClientSummary{}, nil, err
	}
	return token, summaryFromCredential(cred), replaced, nil
}

func summaryFromCredential(c pairedCredential) kongproto.PairedClientSummary {
	return kongproto.PairedClientSummary{
		ID:                 c.ID,
		Label:              pathfmt.DisplayHostLabel(c.Label),
		Kind:               c.Kind,
		CreatedAt:          c.CreatedAt,
		LastSeenAt:         c.LastSeenAt,
		Purpose:            c.Purpose,
		DesktopDeviceID:    c.DesktopDeviceID,
		ICloudPeerID:       c.ICloudPeerID,
		HostScreenView:     c.HostScreenView,
		HostDesktopControl: c.HostDesktopControl,
		RemoteExec:         c.RemoteExec,
		AuthzVersion:       c.AuthzVersion,
		AutoPaired:         strings.HasPrefix(c.PairingDeviceKey, autoPairDeviceKeyPrefix),
	}
}

func (p *pairingService) mint(label string) (string, kongproto.PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", kongproto.PairedClientSummary{}, p.loadErr
	}
	token, summary, _, err := p.issueCredentialLocked(pairedCredential{
		Label: label, Kind: "paired",
		HostScreenView: true, HostDesktopControl: true, RemoteExec: true,
	})
	return token, summary, err
}

func (p *pairingService) ensureTailscalePeerToken(peerHostID, label string) (string, kongproto.PairedClientSummary, error) {
	hid := strings.ToLower(strings.TrimSpace(peerHostID))
	if hid == "" {
		return "", kongproto.PairedClientSummary{}, errors.New("peer_host_id is required")
	}
	lbl := strings.TrimSpace(label)
	if lbl == "" {
		lbl = hid
	}
	if len(lbl) > 128 {
		lbl = lbl[:128]
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", kongproto.PairedClientSummary{}, p.loadErr
	}
	token, summary, _, err := p.issueCredentialLocked(pairedCredential{
		Label:            lbl,
		Kind:             "tailscale",
		Purpose:          kongproto.PairingPurposeGeneral,
		PairingDeviceKey: "ts-mesh:" + hid,
	})
	return token, summary, err
}

const autoPairDeviceKeyPrefix = "auto:"

// ensureAutoPeerToken grants a credential to a device that reached this
// computer over its own device link. handlePairAuto validates that the request
// arrived over a link whose p2p endpoint ID names the device; that link is the
// membership check, and its path (LAN, tailnet, relay or public direct) does
// not change trust.
//
// pairingDeviceKey is the proof key of the device that will use the token.
// It is namespaced so an auto-pair credential never replaces a manual pairing
// credential, while repeated auto-pair requests from the same device replace
// their own earlier credential. sharedICloud marks a request that presented a
// host's shared same-account credential: the replacement is bound to this
// physical device so its three grants can be managed independently.
func (p *pairingService) ensureAutoPeerToken(deviceKey, pairingDeviceKey, label string, sharedICloud bool) (string, kongproto.PairedClientSummary, []string, error) {
	key := strings.ToLower(strings.TrimSpace(deviceKey))
	if !kongproto.IsIrohEndpointID(key) {
		return "", kongproto.PairedClientSummary{}, nil, errors.New("Invalid device link.")
	}
	credentialKey := autoPairDeviceKeyPrefix + "iroh:" + key
	if proofKey := strings.TrimSpace(pairingDeviceKey); proofKey != "" {
		credentialKey = autoPairDeviceKeyPrefix + proofKey
		key = proofKey
	}
	lbl := truncatePairedLabel(label)
	if lbl == "" {
		lbl = "Kong device"
	}
	kind := "paired"
	icloudPeerID := ""
	if sharedICloud {
		kind = "icloud"
		icloudPeerID = key
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", kongproto.PairedClientSummary{}, nil, p.loadErr
	}
	return p.issueCredentialLocked(pairedCredential{
		Label:              lbl,
		Kind:               kind,
		Purpose:            kongproto.PairingPurposeGeneral,
		PairingDeviceKey:   credentialKey,
		ICloudPeerID:       icloudPeerID,
		HostScreenView:     true,
		HostDesktopControl: true,
		RemoteExec:         true,
	})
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
						dirty := false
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
	token, summary, _, err := p.issueCredentialLocked(pairedCredential{
		Label: label, Kind: "icloud", Purpose: kongproto.PairingPurposeGeneral,
		HostScreenView: true, HostDesktopControl: true, RemoteExec: true,
	})
	return token, summary, true, err
}

// updatePairedDevice records a name and binds a legacy manual credential to a
// device key only after that device has authenticated with the old credential.
func (p *pairingService) updatePairedDevice(id, label, deviceKey string) (kongproto.PairedClientSummary, bool, error) {
	id = strings.TrimSpace(id)
	label = visiblePairedDeviceLabel(label)
	if id == "" || (label == "" && deviceKey == "") {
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
		prev := c
		if label != "" && (visiblePairedDeviceLabel(c.Label) == "" || c.ICloudPeerID != "") {
			c.Label = label
		}
		if c.Kind == "paired" && c.PairingDeviceKey == "" {
			c.PairingDeviceKey = deviceKey
		}
		if c == prev {
			return summaryFromCredential(c), false, nil
		}
		p.credentials[h] = c
		if err := p.persistCredentialsLocked(nil); err != nil {
			p.credentials[h] = prev
			return kongproto.PairedClientSummary{}, false, err
		}
		return summaryFromCredential(c), c.Label != prev.Label, nil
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
	sort.Strings(ids)
	return ids, nil
}

func (p *pairingService) exchangeSummary(secret, label string, device *kongproto.PairingDeviceProof) (string, kongproto.PairedClientSummary, []string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", kongproto.PairedClientSummary{}, nil, p.loadErr
	}
	secret = strings.TrimSpace(secret)
	if (p.nonceHash == "" && p.pinHash == "") || time.Now().After(p.expires) {
		p.clearChallengeLocked()
		return "", kongproto.PairedClientSummary{}, nil, errors.New("The pairing code is invalid or expired.")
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
		return "", kongproto.PairedClientSummary{}, nil, errors.New("The pairing code is invalid or expired.")
	}
	key := device.VerifiedKey(kongproto.PairingProofExchange, secret)
	if device != nil && key == "" {
		return "", kongproto.PairedClientSummary{}, nil, errors.New("The pairing device proof is invalid.")
	}
	token, summary, replaced, err := p.issueCredentialLocked(pairedCredential{
		Label: label, Kind: "paired", PairingDeviceKey: key,
		HostScreenView: true, HostDesktopControl: true, RemoteExec: true,
	})
	if err != nil {
		return "", kongproto.PairedClientSummary{}, nil, err
	}
	p.clearChallengeLocked()
	return token, summary, replaced, nil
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
