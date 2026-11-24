package mesh

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	DeviceCertVersion     = 1
	DefaultDeviceCertTTL  = 14 * 24 * time.Hour
	MaxDeviceCertTTL      = 15 * 24 * time.Hour
	certClockSkewAllowance = 5 * time.Minute
)

// NodeCapabilities describes what a Kong node can do across the mesh so clients
// and schedulers can route Agent, Terminal, File, and RemoteView workloads
// accurately without ad-hoc probing.
type NodeCapabilities struct {
	OS                   string   `json:"os,omitempty"`
	Arch                 string   `json:"arch,omitempty"`
	Hostname             string   `json:"hostname,omitempty"`
	Features             []string `json:"features,omitempty"`
	ScreenCaptureReady   bool     `json:"screen_capture_ready,omitempty"`
	AccessibilityReady   bool     `json:"accessibility_ready,omitempty"`
	RemoteDesktopEnabled bool     `json:"remote_desktop_enabled,omitempty"`
}

// DeviceCert is an offline-verifiable 14-day Ed25519-signed certificate binding
// a Kong node's Iroh Ed25519 public key and TLS fingerprint to a mesh network.
// Same-account Apple devices trust their iCloud root or primary Mac issuer;
// paired Linux/Windows nodes receive a 14-day cert signed by the primary Mac
// and synced to the mesh roster (Option B).
type DeviceCert struct {
	Version      int               `json:"v"`
	NetworkID    string            `json:"net"`
	HostID       string            `json:"hid"`
	Label        string            `json:"lbl,omitempty"`
	IrohPubKey   string            `json:"iroh_pk"` // 64-char hex Ed25519 public key
	TLSFP        string            `json:"tls_fp,omitempty"`
	Platform     string            `json:"plat,omitempty"`
	Capabilities *NodeCapabilities `json:"caps,omitempty"`
	IssuedAt     int64             `json:"iat"`
	ExpiresAt    int64             `json:"exp"`
	IssuerPubKey string            `json:"iss_pk"` // 64-char hex Ed25519 issuer public key
	Signature    string            `json:"sig"`    // base64url raw Ed25519 signature over canonical payload
}

type deviceCertSignPayload struct {
	Version      int               `json:"v"`
	NetworkID    string            `json:"net"`
	HostID       string            `json:"hid"`
	Label        string            `json:"lbl,omitempty"`
	IrohPubKey   string            `json:"iroh_pk"`
	TLSFP        string            `json:"tls_fp,omitempty"`
	Platform     string            `json:"plat,omitempty"`
	Capabilities *NodeCapabilities `json:"caps,omitempty"`
	IssuedAt     int64             `json:"iat"`
	ExpiresAt    int64             `json:"exp"`
	IssuerPubKey string            `json:"iss_pk"`
}

func (c DeviceCert) canonicalBytes() ([]byte, error) {
	p := deviceCertSignPayload{
		Version:      c.Version,
		NetworkID:    strings.TrimSpace(c.NetworkID),
		HostID:       strings.TrimSpace(c.HostID),
		Label:        strings.TrimSpace(c.Label),
		IrohPubKey:   strings.ToLower(strings.TrimSpace(c.IrohPubKey)),
		TLSFP:        strings.TrimSpace(c.TLSFP),
		Platform:     strings.TrimSpace(c.Platform),
		Capabilities: c.Capabilities,
		IssuedAt:     c.IssuedAt,
		ExpiresAt:    c.ExpiresAt,
		IssuerPubKey: strings.ToLower(strings.TrimSpace(c.IssuerPubKey)),
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	prefixed := make([]byte, 0, len("kong.mesh.cert.v1\n")+len(raw))
	prefixed = append(prefixed, "kong.mesh.cert.v1\n"...)
	prefixed = append(prefixed, raw...)
	return prefixed, nil
}

// Ed25519KeyFromSeedHex expands a 32-byte hex seed (the same format stored in
// iroh-secret.key) into an Ed25519 key pair.
func Ed25519KeyFromSeedHex(seedHex string) (ed25519.PrivateKey, ed25519.PublicKey, error) {
	seed, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(seedHex)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, nil, errors.New("invalid ed25519 seed hex")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return priv, pub, nil
}

// IssueDeviceCert signs a DeviceCert with the issuer's Ed25519 private key.
// If ttl <= 0, DefaultDeviceCertTTL (14 days) is used.
func IssueDeviceCert(issuerPriv ed25519.PrivateKey, cert DeviceCert, now time.Time, ttl time.Duration) (DeviceCert, error) {
	if len(issuerPriv) != ed25519.PrivateKeySize {
		return DeviceCert{}, errors.New("invalid issuer private key")
	}
	if ttl <= 0 {
		ttl = DefaultDeviceCertTTL
	}
	if ttl > MaxDeviceCertTTL {
		ttl = MaxDeviceCertTTL
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cert.Version = DeviceCertVersion
	cert.NetworkID = strings.TrimSpace(cert.NetworkID)
	cert.HostID = strings.TrimSpace(cert.HostID)
	cert.Label = strings.TrimSpace(cert.Label)
	cert.IrohPubKey = strings.ToLower(strings.TrimSpace(cert.IrohPubKey))
	cert.TLSFP = strings.TrimSpace(cert.TLSFP)
	cert.Platform = strings.TrimSpace(cert.Platform)
	if cert.NetworkID == "" || cert.HostID == "" {
		return DeviceCert{}, errors.New("device cert requires network_id and host_id")
	}
	if rawPK, err := hex.DecodeString(cert.IrohPubKey); err != nil || len(rawPK) != ed25519.PublicKeySize {
		return DeviceCert{}, errors.New("device cert requires 64-hex ed25519 iroh_pk")
	}
	issuerPub := issuerPriv.Public().(ed25519.PublicKey)
	cert.IssuerPubKey = hex.EncodeToString(issuerPub)
	cert.IssuedAt = now.Unix()
	cert.ExpiresAt = now.Add(ttl).Unix()
	payload, err := cert.canonicalBytes()
	if err != nil {
		return DeviceCert{}, err
	}
	sig := ed25519.Sign(issuerPriv, payload)
	cert.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return cert, nil
}

// VerifyDeviceCert validates certificate structure, TTL bounds, expiration,
// optional trusted issuer list, optional expected network ID, and Ed25519 signature.
func VerifyDeviceCert(cert DeviceCert, now time.Time, expectedNetworkID string, trustedIssuerHexKeys []string) error {
	if cert.Version != DeviceCertVersion {
		return fmt.Errorf("unsupported device cert version %d", cert.Version)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	netID := strings.TrimSpace(cert.NetworkID)
	if netID == "" || strings.TrimSpace(cert.HostID) == "" {
		return errors.New("missing cert identity fields")
	}
	if expNet := strings.TrimSpace(expectedNetworkID); expNet != "" && netID != expNet {
		return errors.New("device cert network_id mismatch")
	}
	if cert.IssuedAt <= 0 || cert.ExpiresAt <= cert.IssuedAt {
		return errors.New("invalid device cert validity window")
	}
	if time.Duration(cert.ExpiresAt-cert.IssuedAt)*time.Second > MaxDeviceCertTTL+time.Minute {
		return errors.New("device cert ttl exceeds maximum")
	}
	nowUnix := now.Unix()
	if cert.IssuedAt > nowUnix+int64(certClockSkewAllowance.Seconds()) {
		return errors.New("device cert not yet valid")
	}
	if cert.ExpiresAt < nowUnix-int64(certClockSkewAllowance.Seconds()) {
		return errors.New("device cert expired")
	}
	if rawPK, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(cert.IrohPubKey))); err != nil || len(rawPK) != ed25519.PublicKeySize {
		return errors.New("invalid subject iroh_pk")
	}
	issHex := strings.ToLower(strings.TrimSpace(cert.IssuerPubKey))
	issRaw, err := hex.DecodeString(issHex)
	if err != nil || len(issRaw) != ed25519.PublicKeySize {
		return errors.New("invalid issuer public key")
	}
	if len(trustedIssuerHexKeys) > 0 {
		trusted := false
		for _, k := range trustedIssuerHexKeys {
			if strings.ToLower(strings.TrimSpace(k)) == issHex {
				trusted = true
				break
			}
		}
		if !trusted {
			return errors.New("untrusted device cert issuer")
		}
	}
	sig, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cert.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("invalid device cert signature encoding")
	}
	payload, err := cert.canonicalBytes()
	if err != nil {
		return err
	}
	if !ed25519.Verify(ed25519.PublicKey(issRaw), payload, sig) {
		return errors.New("device cert signature verification failed")
	}
	return nil
}

// EncodeDeviceCertHeader encodes a DeviceCert into a compact base64url string
// suitable for HTTP headers (X-Kong-Device-Cert) or control handshake fields.
func EncodeDeviceCertHeader(cert DeviceCert) (string, error) {
	raw, err := json.Marshal(cert)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeDeviceCertHeader decodes a base64url header into a DeviceCert.
func DecodeDeviceCertHeader(encoded string) (DeviceCert, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return DeviceCert{}, err
	}
	var cert DeviceCert
	if err := json.Unmarshal(raw, &cert); err != nil {
		return DeviceCert{}, err
	}
	return cert, nil
}

// NetworkIDFromAccountScope derives a stable, non-reversible 16-byte hex mesh
// network identifier from an Apple iCloud account scope (or custom mesh seed).
func NetworkIDFromAccountScope(scope string) string {
	trimmed := strings.TrimSpace(scope)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("kong.mesh.net.v1:" + trimmed))
	return hex.EncodeToString(sum[:16])
}

// RosterEntry represents a persistently enrolled mesh peer. Unlike a 60-minute
// online lease, a RosterEntry survives device sleep and network disconnects so
// sleeping Macs remain visible and reconnect immediately on wake.
type RosterEntry struct {
	HostID          string            `json:"host_id"`
	Label           string            `json:"label,omitempty"`
	IrohEndpointID  string            `json:"iroh_endpoint_id,omitempty"`
	IrohRelayURL    string            `json:"iroh_relay_url,omitempty"`
	IrohDirectAddrs []string          `json:"iroh_direct_addrs,omitempty"`
	Endpoints       []string          `json:"endpoints,omitempty"`
	TLSFingerprint  string            `json:"tls_fingerprint,omitempty"`
	Platform        string            `json:"platform,omitempty"`
	Capabilities    *NodeCapabilities `json:"caps,omitempty"`
	Cert            *DeviceCert       `json:"cert,omitempty"`
	Revoked         bool              `json:"revoked,omitempty"`
	LastSeenUnix    int64             `json:"last_seen_unix,omitempty"`
	UpdatedAtUnix   int64             `json:"updated_at_unix,omitempty"`
}

// SignedRoster is the full mesh roster snapshot persisted locally or synced via
// kong relay serve for cross-platform (Linux/Windows/macOS/iOS) coordination.
type SignedRoster struct {
	Version        int           `json:"v"`
	NetworkID      string        `json:"net"`
	Revision       uint64        `json:"rev"`
	TrustedIssuers []string      `json:"trusted_issuers,omitempty"`
	Entries        []RosterEntry `json:"entries"`
	UpdatedAtUnix  int64         `json:"updated_at_unix"`
	SignerPubKey   string        `json:"signer_pk,omitempty"`
	Signature      string        `json:"sig,omitempty"`
}

// RosterStore persists enrolled mesh peers and trusted issuers atomically on disk.
type RosterStore struct {
	mu     sync.RWMutex
	path   string
	roster SignedRoster
}

func NewRosterStore(path string) (*RosterStore, error) {
	rs := &RosterStore{
		path: path,
		roster: SignedRoster{
			Version: 1,
		},
	}
	if path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			var loaded SignedRoster
			if uErr := json.Unmarshal(raw, &loaded); uErr == nil && loaded.Version == 1 {
				rs.roster = loaded
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	return rs, nil
}

func (rs *RosterStore) Snapshot() SignedRoster {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	cp := rs.roster
	cp.TrustedIssuers = slices.Clone(rs.roster.TrustedIssuers)
	cp.Entries = slices.Clone(rs.roster.Entries)
	return cp
}

func (rs *RosterStore) SetNetworkAndIssuer(networkID, issuerPubHex string) error {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	changed := false
	if nid := strings.TrimSpace(networkID); nid != "" && rs.roster.NetworkID != nid {
		rs.roster.NetworkID = nid
		changed = true
	}
	if pk := strings.ToLower(strings.TrimSpace(issuerPubHex)); pk != "" && !slices.Contains(rs.roster.TrustedIssuers, pk) {
		rs.roster.TrustedIssuers = append(rs.roster.TrustedIssuers, pk)
		changed = true
	}
	if !changed {
		return nil
	}
	rs.roster.Revision++
	rs.roster.UpdatedAtUnix = time.Now().UTC().Unix()
	return rs.saveLocked()
}

func (rs *RosterStore) UpsertEntry(entry RosterEntry) error {
	entry.HostID = strings.TrimSpace(entry.HostID)
	if entry.HostID == "" {
		return errors.New("roster entry missing host_id")
	}
	entry.IrohEndpointID = strings.ToLower(strings.TrimSpace(entry.IrohEndpointID))
	rs.mu.Lock()
	defer rs.mu.Unlock()
	now := time.Now().UTC().Unix()
	if entry.UpdatedAtUnix == 0 {
		entry.UpdatedAtUnix = now
	}
	found := false
	for i := range rs.roster.Entries {
		if rs.roster.Entries[i].HostID == entry.HostID {
			rs.roster.Entries[i] = entry
			found = true
			break
		}
	}
	if !found {
		rs.roster.Entries = append(rs.roster.Entries, entry)
	}
	rs.roster.Revision++
	rs.roster.UpdatedAtUnix = now
	return rs.saveLocked()
}

func (rs *RosterStore) RevokeHost(hostID string) error {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return nil
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	changed := false
	for i := range rs.roster.Entries {
		if rs.roster.Entries[i].HostID == hostID && !rs.roster.Entries[i].Revoked {
			rs.roster.Entries[i].Revoked = true
			rs.roster.Entries[i].UpdatedAtUnix = time.Now().UTC().Unix()
			changed = true
		}
	}
	if !changed {
		return nil
	}
	rs.roster.Revision++
	rs.roster.UpdatedAtUnix = time.Now().UTC().Unix()
	return rs.saveLocked()
}

// VerifyIncomingCert checks a peer's DeviceCert against this roster's network,
// trusted issuers, revocation list, and the QUIC-verified Iroh EndpointID.
func (rs *RosterStore) VerifyIncomingCert(cert DeviceCert, authenticatedIrohID string, now time.Time) error {
	rs.mu.RLock()
	netID := rs.roster.NetworkID
	issuers := slices.Clone(rs.roster.TrustedIssuers)
	revoked := false
	for _, e := range rs.roster.Entries {
		if e.HostID == strings.TrimSpace(cert.HostID) && e.Revoked {
			revoked = true
			break
		}
	}
	rs.mu.RUnlock()
	if revoked {
		return errors.New("device is revoked in mesh roster")
	}
	if len(issuers) == 0 {
		return errors.New("no trusted mesh issuers configured")
	}
	if err := VerifyDeviceCert(cert, now, netID, issuers); err != nil {
		return err
	}
	if authID := strings.ToLower(strings.TrimSpace(authenticatedIrohID)); authID != "" &&
		strings.ToLower(strings.TrimSpace(cert.IrohPubKey)) != authID {
		return errors.New("device cert subject does not match authenticated iroh peer")
	}
	return nil
}

func (rs *RosterStore) saveLocked() error {
	if rs.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(rs.path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rs.roster, "", "  ")
	if err != nil {
		return err
	}
	tmp := rs.path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, rs.path)
}
