package kongd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"kong/internal/kongd/relay"
)

const maxHostsStoreBytes = 1 << 20 // 1 MiB

// HostRecord describes a configured remote Kong host in the server-authoritative overlay directory.
type HostRecord struct {
	ID                             string   `json:"id" toml:"id"`
	Label                          string   `json:"label" toml:"label"`
	Endpoints                      []string `json:"endpoints" toml:"endpoints"`
	HostID                         string   `json:"host_id,omitempty" toml:"host_id"`
	TLSFingerprint                 string   `json:"tls_fingerprint,omitempty" toml:"tls_fingerprint"`
	Icon                           string   `json:"icon,omitempty" toml:"icon"`
	SSHAgent                       string   `json:"ssh_agent,omitempty" toml:"ssh_agent"`
	Token                          string   `json:"token,omitempty" toml:"token"`
	RelayURL                       string   `json:"relay_url,omitempty" toml:"relay_url"`
	IrohRelayURL                   string   `json:"iroh_relay_url,omitempty" toml:"iroh_relay_url"`
	IrohDirectAddrs                []string `json:"iroh_direct_addrs,omitempty" toml:"iroh_direct_addrs"`
	Disabled                       bool     `json:"disabled,omitempty" toml:"disabled"`
	Source                         string   `json:"source,omitempty" toml:"-"`
	UpdatedAt                      string   `json:"updated_at,omitempty" toml:"-"`
	RegistryManaged                bool     `json:"registry_managed,omitempty" toml:"-"`
	RegistryAccount                string   `json:"registry_account,omitempty" toml:"-"`
	RegistryCredentialVersion      string   `json:"registry_credential_version,omitempty" toml:"-"`
	RegistryCredentialIssuedAtUnix int64    `json:"registry_credential_issued_at_unix,omitempty" toml:"-"`
	TransportSelections            []string `json:"transport_selections,omitempty" toml:"-"`
}

type HostsListOutput struct {
	Hosts         []HostRecord `json:"hosts"`
	Hash          string       `json:"hash"`
	Diagnostics   []string     `json:"diagnostics,omitempty"`
	PublicChanged bool         `json:"-"`
}

type HostsPutInput struct {
	Host HostRecord `json:"host"`
}

type HostsPutOutput struct {
	Host    HostRecord   `json:"host"`
	Hosts   []HostRecord `json:"hosts"`
	Hash    string       `json:"hash"`
	Changed bool         `json:"changed,omitempty"`
}

type HostsApplyRegistryInput struct {
	Host          HostRecord `json:"host"`
	SupportsRelay bool       `json:"supports_relay"`
}

type HostsRemoveInput struct {
	ID    string `json:"id,omitempty"`
	Label string `json:"label,omitempty"`
}

type HostsRemoveOutput struct {
	Removed bool         `json:"removed"`
	Hosts   []HostRecord `json:"hosts"`
	Hash    string       `json:"hash"`
}

type hostsStoreFile struct {
	Version    int               `json:"version"`
	Records    []HostRecord      `json:"records"`
	Tombstones map[string]string `json:"tombstones,omitempty"`
}

const hostsStoreVersion = 1

type declarativeHostsFile struct {
	Hosts []HostRecord `toml:"hosts"`
}

type hostStore struct {
	mu       sync.Mutex
	stateDir string
	lastHash string
}

func newHostStore(stateDir string) *hostStore {
	hs := &hostStore{stateDir: stateDir}
	if out, err := hs.list(true); err == nil {
		hs.lastHash = out.Hash
	}
	return hs
}

func (hs *hostStore) jsonPath() string {
	return filepath.Join(hs.stateDir, "hosts.json")
}

func (hs *hostStore) tomlPath() string {
	return filepath.Join(hs.stateDir, "hosts.toml")
}

func validateEndpointScheme(ep string) error {
	ep = strings.TrimSpace(ep)
	if ep == "" {
		return errors.New("endpoint cannot be empty")
	}
	for _, prefix := range []string{"unix://", "tcp://", "ws://", "wss://", "http://", "https://", "p2p://", "relay://", "ssh://"} {
		if strings.HasPrefix(ep, prefix) {
			rest := strings.TrimSpace(strings.TrimPrefix(ep, prefix))
			if rest == "" {
				return fmt.Errorf("endpoint %q is missing target address", ep)
			}
			if prefix == "p2p://" || prefix == "relay://" {
				if _, ok := ParseP2PEndpoint(ep); !ok && prefix == "p2p://" {
					return fmt.Errorf("invalid P2P endpoint %q", ep)
				}
				if _, ok := ParseRelayEndpoint(ep); !ok && prefix == "relay://" {
					return fmt.Errorf("invalid relay endpoint %q", ep)
				}
				return nil
			}
			if prefix == "http://" || prefix == "https://" || prefix == "ws://" || prefix == "wss://" {
				u, err := url.Parse(ep)
				if err != nil || u.Host == "" {
					return fmt.Errorf("invalid URL endpoint %q", ep)
				}
			}
			return nil
		}
	}
	return fmt.Errorf("unsupported endpoint scheme in %q (expected unix://, tcp://, ws://, wss://, http://, https://, p2p://, relay://, or ssh://)", ep)
}

func normalizeHostRecord(in HostRecord, defaultSource string) (HostRecord, error) {
	out := in
	out.ID = strings.TrimSpace(out.ID)
	if strings.EqualFold(out.ID, "local") {
		return out, errors.New(`host id "local" is reserved`)
	}
	if out.ID == "" {
		out.ID = "host:" + randomHex(12)
	} else if !strings.HasPrefix(out.ID, "host:") {
		out.ID = "host:" + out.ID
	}
	if len(out.ID) > 96 {
		return out, errors.New("host id is too long")
	}

	out.Label = strings.TrimSpace(out.Label)
	if out.Label == "" {
		return out, errors.New("host label is required")
	}
	if len(out.Label) > 128 {
		return out, errors.New("host label must be 128 characters or fewer")
	}
	if strings.EqualFold(out.Label, "local") {
		return out, errors.New(`host label "local" is reserved`)
	}

	cleanEndpoints := make([]string, 0, len(out.Endpoints))
	seen := make(map[string]struct{}, len(out.Endpoints))
	for _, rawEP := range out.Endpoints {
		ep := strings.TrimSpace(rawEP)
		if ep == "" {
			continue
		}
		if err := validateEndpointScheme(ep); err != nil {
			return out, err
		}
		if _, dup := seen[ep]; !dup {
			seen[ep] = struct{}{}
			cleanEndpoints = append(cleanEndpoints, ep)
		}
	}
	if len(cleanEndpoints) == 0 && !out.RegistryManaged {
		return out, errors.New("at least one endpoint is required")
	}
	if len(cleanEndpoints) > 16 {
		return out, errors.New("at most 16 endpoints are allowed per host")
	}
	out.Endpoints = cleanEndpoints
	out.HostID = strings.TrimSpace(out.HostID)
	if fp := strings.TrimSpace(out.TLSFingerprint); fp != "" {
		normFP, ok := NormalizeTLSFingerprint(fp)
		if !ok {
			return out, errors.New("invalid tls_fingerprint")
		}
		out.TLSFingerprint = normFP
	} else {
		out.TLSFingerprint = ""
	}
	out.Icon = strings.TrimSpace(out.Icon)
	out.SSHAgent = strings.TrimSpace(out.SSHAgent)
	out.Token = strings.TrimSpace(out.Token)
	out.RelayURL = strings.TrimSpace(out.RelayURL)
	out.IrohRelayURL = strings.TrimSpace(out.IrohRelayURL)
	out.IrohDirectAddrs = uniqueTrimmedStrings(out.IrohDirectAddrs)
	out.RegistryAccount = strings.TrimSpace(out.RegistryAccount)
	out.RegistryCredentialVersion = strings.TrimSpace(out.RegistryCredentialVersion)
	if out.RegistryCredentialIssuedAtUnix < 0 {
		out.RegistryCredentialIssuedAtUnix = 0
	}
	if out.RelayURL != "" {
		cfg, err := relay.ParseURL(out.RelayURL)
		if err != nil || cfg.Kind != relay.KindKongRelay {
			return out, errors.New("relay_url must be a valid kong-relay:// URL")
		}
	}
	out.TransportSelections = NormalizeTransportSelections(out.TransportSelections)
	if out.Source == "" {
		out.Source = defaultSource
	}
	if out.UpdatedAt == "" {
		out.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return out, nil
}

func (hs *hostStore) loadImperativeLocked() (hostsStoreFile, error) {
	st := hostsStoreFile{
		Version:    hostsStoreVersion,
		Tombstones: make(map[string]string),
	}
	data, err := os.ReadFile(hs.jsonPath())
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if len(data) > maxHostsStoreBytes {
		return st, errors.New("hosts.json exceeds 1 MiB limit")
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, fmt.Errorf("parse hosts.json: %w", err)
	}
	if st.Tombstones == nil {
		st.Tombstones = make(map[string]string)
	}
	return st, nil
}

func (hs *hostStore) saveImperativeLocked(st hostsStoreFile) error {
	st.Version = hostsStoreVersion
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > maxHostsStoreBytes {
		return errors.New("hosts.json would exceed 1 MiB limit")
	}
	return writeFileAtomic(hs.jsonPath(), data, 0600)
}

func (hs *hostStore) loadDeclarativeLocked() ([]HostRecord, []string) {
	var diags []string
	data, err := os.ReadFile(hs.tomlPath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, []string{fmt.Sprintf("hosts.toml: %v", err)}
	}
	if len(data) > maxHostsStoreBytes {
		return nil, []string{"hosts.toml exceeds 1 MiB limit"}
	}
	var parsed declarativeHostsFile
	if _, err := toml.Decode(string(data), &parsed); err != nil {
		return nil, []string{fmt.Sprintf("hosts.toml syntax error: %v", err)}
	}
	var out []HostRecord
	for i, raw := range parsed.Hosts {
		if raw.ID == "" && raw.Label != "" {
			sum := sha256.Sum256([]byte("decl:" + strings.ToLower(strings.TrimSpace(raw.Label))))
			raw.ID = "host:" + hex.EncodeToString(sum[:8])
		}
		norm, vErr := normalizeHostRecord(raw, "declarative")
		if vErr != nil {
			diags = append(diags, fmt.Sprintf("hosts.toml entry #%d (%s): %v", i+1, raw.Label, vErr))
			continue
		}
		norm.Source = "declarative"
		norm.UpdatedAt = ""
		out = append(out, norm)
	}
	return out, diags
}

func computeHostsHash(records []HostRecord) string {
	// UpdatedAt changes on every write, including a no-op put. Excluding it
	// keeps the public hash stable so clients get hosts_changed only when the
	// visible host directory actually changed.
	canonical := make([]HostRecord, len(records))
	for i, r := range records {
		r.UpdatedAt = ""
		canonical[i] = r
	}
	h := sha256.New()
	b, _ := json.Marshal(canonical)
	_, _ = h.Write(b)
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func redactHostsForCaller(records []HostRecord, includeSecrets bool) []HostRecord {
	out := make([]HostRecord, len(records))
	for i, r := range records {
		r.Endpoints = slices.Clone(r.Endpoints)
		if !includeSecrets {
			r.Token = ""
			r.RelayURL = ""
		}
		out[i] = r
	}
	return out
}

func (hs *hostStore) mergeLocked(imp hostsStoreFile, decl []HostRecord) []HostRecord {
	byID := make(map[string]HostRecord)
	labelToID := make(map[string]string)

	for _, d := range decl {
		lblKey := strings.ToLower(d.Label)
		if _, dead := imp.Tombstones["id:"+d.ID]; dead {
			continue
		}
		if _, dead := imp.Tombstones["label:"+lblKey]; dead {
			continue
		}
		byID[d.ID] = d
		labelToID[lblKey] = d.ID
	}

	for _, r := range imp.Records {
		lblKey := strings.ToLower(r.Label)
		if prevID, exists := labelToID[lblKey]; exists && prevID != r.ID {
			delete(byID, prevID)
		}
		if prev, exists := byID[r.ID]; exists {
			delete(labelToID, strings.ToLower(prev.Label))
		}
		if r.Source == "" {
			r.Source = "user"
		}
		byID[r.ID] = r
		labelToID[lblKey] = r.ID
	}

	merged := make([]HostRecord, 0, len(byID))
	for _, r := range byID {
		merged = append(merged, r)
	}
	sort.Slice(merged, func(i, j int) bool {
		li := strings.ToLower(merged[i].Label)
		lj := strings.ToLower(merged[j].Label)
		if li != lj {
			return li < lj
		}
		return merged[i].ID < merged[j].ID
	})
	return merged
}

func (hs *hostStore) list(includeSecrets bool) (HostsListOutput, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	imp, err := hs.loadImperativeLocked()
	if err != nil {
		return HostsListOutput{}, err
	}
	decl, diags := hs.loadDeclarativeLocked()
	merged := hs.mergeLocked(imp, decl)
	hash := computeHostsHash(redactHostsForCaller(merged, false))
	return HostsListOutput{
		Hosts:       redactHostsForCaller(merged, includeSecrets),
		Hash:        hash,
		Diagnostics: diags,
	}, nil
}

func (hs *hostStore) put(in HostRecord, includeSecrets bool) (HostRecord, HostsListOutput, bool, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()

	imp, err := hs.loadImperativeLocked()
	if err != nil {
		return HostRecord{}, HostsListOutput{}, false, err
	}
	decl, diags := hs.loadDeclarativeLocked()
	existingMerged := hs.mergeLocked(imp, decl)

	trimmedID := strings.TrimSpace(in.ID)
	trimmedHostID := strings.TrimSpace(in.HostID)
	trimmedLabel := strings.ToLower(strings.TrimSpace(in.Label))

	mergeMatchedRecord := func(ex HostRecord, mergeEndpoints bool) {
		in.ID = ex.ID
		if in.HostID == "" && ex.HostID != "" {
			in.HostID = ex.HostID
		}
		if strings.TrimSpace(in.Label) == "" && ex.Label != "" {
			in.Label = ex.Label
		}
		// Editing an existing host (label, endpoints, ...) must not downgrade the
		// discovery source, e.g. "icloud" or "tailscale", to "user".
		if strings.TrimSpace(in.Source) == "" && ex.Source != "" && ex.Source != "declarative" {
			in.Source = ex.Source
		}
		incomingFP := ""
		if fp := strings.TrimSpace(in.TLSFingerprint); fp != "" {
			if normalized, ok := NormalizeTLSFingerprint(fp); ok {
				incomingFP = normalized
			}
		}
		existingFP := ""
		if fp := strings.TrimSpace(ex.TLSFingerprint); fp != "" {
			if normalized, ok := NormalizeTLSFingerprint(fp); ok {
				existingFP = normalized
			}
		}
		sameIdentity := incomingFP == "" || existingFP == "" || incomingFP == existingFP
		if in.Token == "" && ex.Token != "" && sameIdentity {
			in.Token = ex.Token
		}
		if strings.TrimSpace(in.RelayURL) == "" && ex.RelayURL != "" && sameIdentity {
			in.RelayURL = ex.RelayURL
		}
		if !sameIdentity {
			in.RegistryCredentialVersion = ""
			in.RegistryCredentialIssuedAtUnix = 0
		}
		if strings.TrimSpace(in.TLSFingerprint) == "" && ex.TLSFingerprint != "" {
			in.TLSFingerprint = ex.TLSFingerprint
		}
		if strings.TrimSpace(in.Icon) == "" && ex.Icon != "" {
			in.Icon = ex.Icon
		}
		if strings.TrimSpace(in.SSHAgent) == "" && ex.SSHAgent != "" {
			in.SSHAgent = ex.SSHAgent
		}
		if len(in.TransportSelections) == 0 && len(ex.TransportSelections) > 0 {
			in.TransportSelections = slices.Clone(ex.TransportSelections)
		}
		if !in.RegistryManaged && ex.RegistryManaged {
			in.RegistryManaged = true
		}
		if strings.TrimSpace(in.RegistryAccount) == "" && ex.RegistryAccount != "" && sameIdentity {
			in.RegistryAccount = ex.RegistryAccount
		}
		if strings.TrimSpace(in.RegistryCredentialVersion) == "" &&
			ex.RegistryCredentialVersion != "" &&
			sameIdentity {
			in.RegistryCredentialVersion = ex.RegistryCredentialVersion
			in.RegistryCredentialIssuedAtUnix = ex.RegistryCredentialIssuedAtUnix
		}
		if mergeEndpoints && !in.RegistryManaged {
			var combined []string
			for _, ep := range in.Endpoints {
				if ep = strings.TrimSpace(ep); ep != "" {
					combined = appendUniqueString(combined, ep)
				}
			}
			for _, ep := range ex.Endpoints {
				if len(combined) >= 16 {
					break
				}
				if ep = strings.TrimSpace(ep); ep != "" {
					combined = appendUniqueString(combined, ep)
				}
			}
			in.Endpoints = combined
		}
	}

	if trimmedID != "" {
		checkID := trimmedID
		if !strings.HasPrefix(checkID, "host:") {
			checkID = "host:" + checkID
		}
		for _, ex := range existingMerged {
			if ex.ID == checkID {
				mergeMatchedRecord(ex, false)
				break
			}
		}
	} else if trimmedHostID != "" {
		// Merge re-paired / re-discovered records with the same HostID in place instead of duplicating.
		for _, ex := range existingMerged {
			if ex.HostID == trimmedHostID && ex.Source != "declarative" {
				mergeMatchedRecord(ex, true)
				// An automatic upsert that only identifies the host by HostID never
				// renames it or undoes a user-initiated disconnect.
				if strings.TrimSpace(ex.Label) != "" {
					in.Label = ex.Label
				}
				if in.Source == "icloud" && len(in.TransportSelections) == 0 {
					in.Disabled = ex.Disabled
				}
				break
			}
		}
	}
	if strings.TrimSpace(in.ID) == "" && trimmedLabel != "" {
		for _, ex := range existingMerged {
			if strings.ToLower(ex.Label) == trimmedLabel {
				mergeMatchedRecord(ex, false)
				break
			}
		}
	}

	in.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	norm, err := normalizeHostRecord(in, "user")
	if err != nil {
		return HostRecord{}, HostsListOutput{}, false, err
	}

	// Enforce case-insensitive label uniqueness against other host IDs.
	for _, ex := range existingMerged {
		if strings.EqualFold(ex.Label, norm.Label) && ex.ID != norm.ID {
			return HostRecord{}, HostsListOutput{}, false, fmt.Errorf("a host with label %q already exists", norm.Label)
		}
	}

	delete(imp.Tombstones, "id:"+norm.ID)
	delete(imp.Tombstones, "label:"+strings.ToLower(norm.Label))

	replaced := false
	for i, r := range imp.Records {
		if r.ID == norm.ID {
			imp.Records[i] = norm
			replaced = true
			break
		}
	}
	if !replaced {
		imp.Records = append(imp.Records, norm)
	}
	if err := hs.saveImperativeLocked(imp); err != nil {
		return HostRecord{}, HostsListOutput{}, false, err
	}

	merged := hs.mergeLocked(imp, decl)
	publicHash := computeHostsHash(redactHostsForCaller(merged, false))
	changed := publicHash != hs.lastHash
	hs.lastHash = publicHash

	retHost := norm
	if !includeSecrets {
		retHost.Token = ""
		retHost.RelayURL = ""
	}
	return retHost, HostsListOutput{
		Hosts:       redactHostsForCaller(merged, includeSecrets),
		Hash:        publicHash,
		Diagnostics: diags,
	}, changed, nil
}

// applyRegistry synchronizes an explicit imported host with a complete iCloud
// registry card. It never creates a record or touches manual and declarative
// hosts, so a concurrent local removal cannot be undone by discovery.
func (hs *hostStore) applyRegistry(in HostRecord, supportsRelay, includeSecrets bool) (HostRecord, HostsListOutput, bool, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()

	imp, err := hs.loadImperativeLocked()
	if err != nil {
		return HostRecord{}, HostsListOutput{}, false, err
	}
	decl, diags := hs.loadDeclarativeLocked()
	publicBefore := computeRegistryPublicHash(hs.mergeLocked(imp, decl))

	inputID := strings.TrimSpace(in.ID)
	if inputID != "" && !strings.HasPrefix(inputID, "host:") {
		inputID = "host:" + inputID
	}
	hostID := strings.TrimSpace(in.HostID)
	if hostID == "" {
		return HostRecord{}, HostsListOutput{}, false, nil
	}

	recordIndex := -1
	for i, existing := range imp.Records {
		if !existing.RegistryManaged || existing.HostID != hostID {
			continue
		}
		if inputID != "" && existing.ID != inputID {
			continue
		}
		recordIndex = i
		break
	}
	if recordIndex < 0 {
		merged := hs.mergeLocked(imp, decl)
		return HostRecord{}, HostsListOutput{
			Hosts:       redactHostsForCaller(merged, includeSecrets),
			Hash:        computeHostsHash(redactHostsForCaller(merged, false)),
			Diagnostics: diags,
		}, false, nil
	}

	existing := imp.Records[recordIndex]
	registryAccount := strings.TrimSpace(in.RegistryAccount)
	fingerprint := ""
	if normalized, ok := NormalizeTLSFingerprint(in.TLSFingerprint); ok && normalized != "" {
		fingerprint = normalized
	}
	selections := slices.Clone(existing.TransportSelections)

	// Public registry synchronization must not start from a copy of the old
	// record. Construct the public portion explicitly and add credentials only
	// after account, HostID and current TLS identity all match.
	updated := HostRecord{
		ID:                  existing.ID,
		Label:               existing.Label,
		Endpoints:           SortEndpointsByPreference(in.Endpoints),
		HostID:              existing.HostID,
		TLSFingerprint:      fingerprint,
		Icon:                existing.Icon,
		SSHAgent:            strings.TrimSpace(in.SSHAgent),
		IrohRelayURL:        strings.TrimSpace(in.IrohRelayURL),
		Disabled:            existing.Disabled,
		Source:              "icloud",
		UpdatedAt:           time.Now().UTC().Format(time.RFC3339),
		RegistryManaged:     true,
		RegistryAccount:     registryAccount,
		TransportSelections: selections,
	}
	// Empty TransportSelections means Automatic mode: follow every advertised route.
	// Non-empty TransportSelections means the user explicitly pinned specific transports.
	if len(updated.TransportSelections) > 0 {
		updated.Endpoints = EndpointsForTransports(updated.Endpoints, updated.TransportSelections)
	}
	if updated.IrohRelayURL == "" {
		updated.IrohRelayURL = strings.TrimSpace(existing.IrohRelayURL)
	}
	updated.IrohDirectAddrs = uniqueTrimmedStrings(in.IrohDirectAddrs)
	if len(updated.IrohDirectAddrs) == 0 {
		updated.IrohDirectAddrs = uniqueTrimmedStrings(existing.IrohDirectAddrs)
	}

	sameAccount := registryAccount != "" &&
		existing.RegistryAccount != "" &&
		registryAccount == existing.RegistryAccount
	sameIdentity := fingerprint != "" &&
		existing.TLSFingerprint == fingerprint &&
		existing.HostID == updated.HostID
	if sameAccount && sameIdentity {
		updated.Token = existing.Token
		updated.RegistryCredentialVersion = existing.RegistryCredentialVersion
		updated.RegistryCredentialIssuedAtUnix = existing.RegistryCredentialIssuedAtUnix
		if supportsRelay {
			updated.RelayURL = existing.RelayURL
		}
	}

	incomingToken := strings.TrimSpace(in.Token)
	incomingVersion := strings.TrimSpace(in.RegistryCredentialVersion)
	incomingIssuedAt := in.RegistryCredentialIssuedAtUnix
	acceptIncomingCredential := registryAccount != "" &&
		fingerprint != "" &&
		incomingToken != "" &&
		incomingVersion != "" &&
		incomingIssuedAt > 0
	if acceptIncomingCredential && sameAccount && sameIdentity && updated.Token != "" {
		if incomingIssuedAt < updated.RegistryCredentialIssuedAtUnix {
			acceptIncomingCredential = false
		} else if incomingIssuedAt == updated.RegistryCredentialIssuedAtUnix &&
			updated.RegistryCredentialIssuedAtUnix > 0 &&
			incomingVersion != updated.RegistryCredentialVersion &&
			updated.RegistryCredentialVersion != "" {
			// A different credential with the same issue time has no ordering
			// evidence and could replace a newer accepted authorization.
			acceptIncomingCredential = false
		}
	}
	if acceptIncomingCredential {
		updated.Token = incomingToken
		updated.RegistryCredentialVersion = incomingVersion
		updated.RegistryCredentialIssuedAtUnix = incomingIssuedAt
		if supportsRelay {
			updated.RelayURL = strings.TrimSpace(in.RelayURL)
		} else {
			updated.RelayURL = ""
		}
	}

	normalized, err := normalizeHostRecord(updated, "icloud")
	if err != nil {
		return HostRecord{}, HostsListOutput{}, false, err
	}

	comparableExisting := existing
	comparableUpdated := normalized
	comparableExisting.UpdatedAt = ""
	comparableUpdated.UpdatedAt = ""
	if reflect.DeepEqual(comparableExisting, comparableUpdated) {
		merged := hs.mergeLocked(imp, decl)
		retHost := existing
		if !includeSecrets {
			retHost.Token = ""
			retHost.RelayURL = ""
		}
		return retHost, HostsListOutput{
			Hosts:       redactHostsForCaller(merged, includeSecrets),
			Hash:        computeHostsHash(redactHostsForCaller(merged, false)),
			Diagnostics: diags,
		}, false, nil
	}

	imp.Records[recordIndex] = normalized
	if err := hs.saveImperativeLocked(imp); err != nil {
		return HostRecord{}, HostsListOutput{}, false, err
	}

	merged := hs.mergeLocked(imp, decl)
	publicHash := computeHostsHash(redactHostsForCaller(merged, false))
	hs.lastHash = publicHash
	retHost := normalized
	if !includeSecrets {
		retHost.Token = ""
		retHost.RelayURL = ""
	}
	return retHost, HostsListOutput{
		Hosts:         redactHostsForCaller(merged, includeSecrets),
		Hash:          publicHash,
		Diagnostics:   diags,
		PublicChanged: computeRegistryPublicHash(merged) != publicBefore,
	}, true, nil
}

func computeRegistryPublicHash(hosts []HostRecord) string {
	public := redactHostsForCaller(hosts, false)
	for i := range public {
		public[i].UpdatedAt = ""
		public[i].RegistryAccount = ""
		public[i].RegistryCredentialVersion = ""
		public[i].RegistryCredentialIssuedAtUnix = 0
	}
	return computeHostsHash(public)
}

func (hs *hostStore) remove(id, label string, includeSecrets bool) (bool, HostsListOutput, bool, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()

	id = strings.TrimSpace(id)
	label = strings.TrimSpace(label)
	if id == "" && label == "" {
		return false, HostsListOutput{}, false, errors.New("id or label is required")
	}

	imp, err := hs.loadImperativeLocked()
	if err != nil {
		return false, HostsListOutput{}, false, err
	}
	decl, diags := hs.loadDeclarativeLocked()
	mergedBefore := hs.mergeLocked(imp, decl)

	var target *HostRecord
	for i := range mergedBefore {
		r := &mergedBefore[i]
		if (id != "" && r.ID == id) || (label != "" && strings.EqualFold(r.Label, label)) {
			target = r
			break
		}
	}
	if target == nil {
		publicHash := computeHostsHash(redactHostsForCaller(mergedBefore, false))
		return false, HostsListOutput{
			Hosts:       redactHostsForCaller(mergedBefore, includeSecrets),
			Hash:        publicHash,
			Diagnostics: diags,
		}, false, nil
	}

	nextRecords := make([]HostRecord, 0, len(imp.Records))
	for _, r := range imp.Records {
		if r.ID == target.ID || strings.EqualFold(r.Label, target.Label) {
			continue
		}
		nextRecords = append(nextRecords, r)
	}
	imp.Records = nextRecords

	// If a declarative host shares this ID or label, write a tombstone so hosts.toml stays untouched.
	for _, d := range decl {
		if d.ID == target.ID || strings.EqualFold(d.Label, target.Label) {
			ts := time.Now().UTC().Format(time.RFC3339)
			imp.Tombstones["id:"+d.ID] = ts
			imp.Tombstones["label:"+strings.ToLower(d.Label)] = ts
		}
	}

	if err := hs.saveImperativeLocked(imp); err != nil {
		return false, HostsListOutput{}, false, err
	}

	mergedAfter := hs.mergeLocked(imp, decl)
	publicHash := computeHostsHash(redactHostsForCaller(mergedAfter, false))
	changed := publicHash != hs.lastHash
	hs.lastHash = publicHash

	return true, HostsListOutput{
		Hosts:       redactHostsForCaller(mergedAfter, includeSecrets),
		Hash:        publicHash,
		Diagnostics: diags,
	}, changed, nil
}

// LoadEffectiveHostRecords loads merged declarative + runtime host records from stateDir.
func LoadEffectiveHostRecords(stateDir string, includeSecrets bool) ([]HostRecord, error) {
	if stateDir == "" {
		var err error
		stateDir, err = DefaultStateDir()
		if err != nil {
			return nil, err
		}
	}
	hs := newHostStore(stateDir)
	out, err := hs.list(includeSecrets)
	if err != nil {
		return nil, err
	}
	return out.Hosts, nil
}

// LookupHostRecord finds a configured remote host by ID or case-insensitive
// label in <StateDir>/hosts.json + hosts.toml. Explicit URL selectors and
// "local" return found=false without error.
func LookupHostRecord(stateDir, selector string) (HostRecord, bool, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" || strings.EqualFold(selector, "local") {
		return HostRecord{}, false, nil
	}
	for _, prefix := range []string{"unix://", "tcp://", "ws://", "wss://", "http://", "https://", "p2p://", "relay://", "ssh://"} {
		if strings.HasPrefix(selector, prefix) {
			return HostRecord{}, false, nil
		}
	}
	if stateDir == "" {
		var err error
		stateDir, err = DefaultStateDir()
		if err != nil {
			return HostRecord{}, false, err
		}
	}
	hs := newHostStore(stateDir)
	out, err := hs.list(true)
	if err != nil {
		return HostRecord{}, false, err
	}
	for _, h := range out.Hosts {
		if h.ID == selector || strings.EqualFold(h.Label, selector) {
			return h, true, nil
		}
	}
	return HostRecord{}, false, nil
}

// HostCandidate describes one resolved transport endpoint for a host selector.
type HostCandidate struct {
	Endpoint        string
	Token           string
	TLSFingerprint  string
	SSHAgent        string
	HostID          string
	RelayURL        string
	IrohRelayURL    string
	IrohDirectAddrs []string
}

// ResolveHostCandidates resolves a CLI `-S <label|endpoint>` or `KONG_SERVER` selector
// into an ordered list of candidate endpoints (preferred transport first) so CLI commands
// can automatically fall back from unreachable LAN endpoints to P2P/Tailscale/Relay/SSH.
func ResolveHostCandidates(stateDir, selector string) ([]HostCandidate, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" || strings.EqualFold(selector, "local") {
		return nil, nil
	}
	for _, prefix := range []string{"unix://", "tcp://", "ws://", "wss://", "http://", "https://", "p2p://", "relay://", "ssh://"} {
		if strings.HasPrefix(selector, prefix) {
			return []HostCandidate{{Endpoint: selector}}, nil
		}
	}
	h, found, err := LookupHostRecord(stateDir, selector)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("unknown host %q (use a configured host label or a unix:///https:///p2p:///ssh:// endpoint)", selector)
	}
	var rawEndpoints []string
	if len(h.TransportSelections) == 1 && h.TransportSelections[0] == "p2p" {
		for _, candidate := range h.Endpoints {
			if _, _, ok := ParseP2PTarget(candidate); ok {
				rawEndpoints = append(rawEndpoints, strings.TrimSpace(candidate))
			}
		}
		if len(rawEndpoints) == 0 && strings.TrimSpace(h.HostID) != "" {
			rawEndpoints = append(rawEndpoints, FormatP2PEndpoint(h.HostID))
		}
	} else {
		rawEndpoints = SortEndpointsByPreference(h.Endpoints)
	}
	if len(rawEndpoints) == 0 {
		return nil, fmt.Errorf("host %q has no configured endpoints", h.Label)
	}
	fp, _ := NormalizeTLSFingerprint(h.TLSFingerprint)
	out := make([]HostCandidate, 0, len(rawEndpoints))
	for _, ep := range rawEndpoints {
		out = append(out, HostCandidate{
			Endpoint:        ep,
			Token:           h.Token,
			TLSFingerprint:  fp,
			SSHAgent:        h.SSHAgent,
			HostID:          h.HostID,
			RelayURL:        h.RelayURL,
			IrohRelayURL:    h.IrohRelayURL,
			IrohDirectAddrs: append([]string(nil), h.IrohDirectAddrs...),
		})
	}
	return out, nil
}

// ResolveHostSelector resolves a CLI `-S <label|endpoint>` or `KONG_SERVER` selector
// against `<StateDir>/hosts.json` + `hosts.toml` when it is not already an explicit scheme URL.
func ResolveHostSelector(stateDir, selector string) (endpoint string, token string, sshAgent string, err error) {
	candidates, err := ResolveHostCandidates(stateDir, selector)
	if err != nil || len(candidates) == 0 {
		return "", "", "", err
	}
	return candidates[0].Endpoint, candidates[0].Token, candidates[0].SSHAgent, nil
}

func uniqueTrimmedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
