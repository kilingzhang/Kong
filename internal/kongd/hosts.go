package kongd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/transport/relay"
	"kong/internal/kongdb"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// HostRecord describes a configured remote Kong host in the server-authoritative overlay directory.
type HostRecord struct {
	ID                             string    `json:"id"`
	Label                          string    `json:"label"`
	Endpoints                      []string  `json:"endpoints"`
	HostID                         string    `json:"host_id,omitempty"`
	TLSFingerprint                 string    `json:"tls_fingerprint,omitempty"`
	Icon                           string    `json:"icon,omitempty"`
	SSHAgent                       string    `json:"ssh_agent,omitempty"`
	Token                          string    `json:"token,omitempty"`
	RelayURL                       string    `json:"relay_url,omitempty"`
	IrohRelayURL                   string    `json:"iroh_relay_url,omitempty"`
	IrohDirectAddrs                []string  `json:"iroh_direct_addrs,omitempty"`
	Disabled                       bool      `json:"disabled,omitempty"`
	AuthFailed                     bool      `json:"auth_failed,omitempty"`
	AuthError                      string    `json:"auth_error,omitempty"`
	Card                           *NodeCard `json:"card,omitempty"`
	Source                         string    `json:"source,omitempty"`
	UpdatedAt                      string    `json:"updated_at,omitempty"`
	RegistryManaged                bool      `json:"registry_managed,omitempty"`
	RegistryAccount                string    `json:"registry_account,omitempty"`
	RegistryCredentialVersion      string    `json:"registry_credential_version,omitempty"`
	RegistryCredentialIssuedAtUnix int64     `json:"registry_credential_issued_at_unix,omitempty"`
	TransportSelections            []string  `json:"transport_selections,omitempty"`
}

type HostsListOutput struct {
	Hosts       []HostRecord `json:"hosts"`
	Hash        string       `json:"hash"`
	Diagnostics []string     `json:"diagnostics,omitempty"`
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

type HostsRemoveInput struct {
	ID    string `json:"id,omitempty"`
	Label string `json:"label,omitempty"`
}

type HostsRemoveOutput struct {
	Removed bool         `json:"removed"`
	Hosts   []HostRecord `json:"hosts"`
	Hash    string       `json:"hash"`
}

type hostStore struct {
	mu       sync.Mutex
	stateDir string
	db       *kongdb.DB
	lastHash string
}

func newHostStore(stateDir string) *hostStore {
	return newHostStoreWithDB(stateDir, nil)
}

func newHostStoreWithDB(stateDir string, db *kongdb.DB) *hostStore {
	hs := &hostStore{stateDir: stateDir, db: db}
	if out, err := hs.list(true); err == nil {
		hs.lastHash = out.Hash
	}
	return hs
}

func (hs *hostStore) openDBLocked() (*kongdb.DB, func(), error) {
	if hs.db != nil {
		return hs.db, func() {}, nil
	}
	if strings.TrimSpace(hs.stateDir) == "" {
		return nil, func() {}, nil
	}
	db, err := kongdb.OpenStateDir(hs.stateDir)
	if err != nil {
		return nil, nil, err
	}
	return db, func() { _ = db.Close() }, nil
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

func peerSourceForHostRecord(r HostRecord) string {
	src := strings.ToLower(strings.TrimSpace(r.Source))
	if src == "icloud" || (src == "" && r.RegistryManaged) {
		return "icloud"
	}
	for _, ep := range r.Endpoints {
		if strings.HasPrefix(strings.TrimSpace(ep), "ssh://") {
			return "ssh"
		}
	}
	return "paired"
}

func sshEndpointFromRecord(r HostRecord) string {
	for _, ep := range r.Endpoints {
		if clean := strings.TrimSpace(ep); strings.HasPrefix(clean, "ssh://") {
			return clean
		}
	}
	return ""
}

func (hs *hostStore) loadRecordsLocked() ([]HostRecord, error) {
	db, cleanup, err := hs.openDBLocked()
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if db == nil {
		return nil, nil
	}

	rows, err := db.ListPeerNodes()
	if err != nil {
		return nil, err
	}
	records := make([]HostRecord, 0, len(rows))
	for _, row := range rows {
		var r HostRecord
		if strings.TrimSpace(row.NodeCardJSON) != "" && row.NodeCardJSON != "{}" {
			_ = json.Unmarshal([]byte(row.NodeCardJSON), &r)
		}
		if r.ID == "" {
			r.ID = row.ID
		}
		if r.HostID == "" {
			r.HostID = row.HostID
		}
		if r.Label == "" {
			r.Label = row.Label
		}
		if r.SSHAgent == "" {
			r.SSHAgent = row.SSHAgent
		}
		if len(r.Endpoints) == 0 && row.SSHEndpoint != "" {
			r.Endpoints = []string{row.SSHEndpoint}
		}
		r.Token = row.AccessToken
		r.RelayURL = row.RelaySecret
		r.Disabled = row.Disabled
		r.AuthFailed = row.AuthFailed
		r.AuthError = row.AuthError
		if r.Card == nil && row.Source != "ssh" {
			nc := NodeCardFromHostRecord(r)
			r.Card = &nc
		}
		if r.Source == "" {
			if row.Source == "icloud" {
				r.Source = "icloud"
			} else {
				r.Source = "user"
			}
		}
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool {
		li := strings.ToLower(records[i].Label)
		lj := strings.ToLower(records[j].Label)
		if li != lj {
			return li < lj
		}
		return records[i].ID < records[j].ID
	})
	return records, nil
}

func peerNodeRowFromHostRecord(r HostRecord, nowMs int64) (kongdb.PeerNodeRow, error) {
	publicCopy := r
	publicCopy.Token = ""
	publicCopy.RelayURL = ""
	if peerSourceForHostRecord(r) != "ssh" {
		nc := NodeCardFromHostRecord(r)
		publicCopy.Card = &nc
	}
	cardBytes, err := json.Marshal(publicCopy)
	if err != nil {
		return kongdb.PeerNodeRow{}, err
	}
	updMs := nowMs
	if ts, pErr := time.Parse(time.RFC3339, r.UpdatedAt); pErr == nil {
		updMs = ts.UnixMilli()
	}
	return kongdb.PeerNodeRow{
		ID:           r.ID,
		HostID:       r.HostID,
		Label:        r.Label,
		Source:       peerSourceForHostRecord(r),
		NodeCardJSON: string(cardBytes),
		SSHEndpoint:  sshEndpointFromRecord(r),
		SSHAgent:     r.SSHAgent,
		AccessToken:  r.Token,
		RelaySecret:  r.RelayURL,
		Disabled:     r.Disabled,
		AuthFailed:   r.AuthFailed,
		AuthError:    r.AuthError,
		CreatedAtMs:  updMs,
		UpdatedAtMs:  updMs,
	}, nil
}

func (hs *hostStore) saveRecordsLocked(records []HostRecord) error {
	db, cleanup, err := hs.openDBLocked()
	if err != nil {
		return err
	}
	defer cleanup()
	if db == nil {
		return nil
	}

	nowMs := time.Now().UnixMilli()
	rows := make([]kongdb.PeerNodeRow, 0, len(records))
	for _, r := range records {
		row, mErr := peerNodeRowFromHostRecord(r, nowMs)
		if mErr != nil {
			return mErr
		}
		rows = append(rows, row)
	}
	return db.ReplacePeerNodes(rows)
}

func (hs *hostStore) upsertRecordLocked(r HostRecord) error {
	db, cleanup, err := hs.openDBLocked()
	if err != nil {
		return err
	}
	defer cleanup()
	if db == nil {
		return nil
	}
	row, err := peerNodeRowFromHostRecord(r, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	return db.UpsertPeerNode(row)
}

func (hs *hostStore) deleteRecordLocked(ids []string) error {
	db, cleanup, err := hs.openDBLocked()
	if err != nil {
		return err
	}
	defer cleanup()
	if db == nil {
		return nil
	}
	for _, id := range ids {
		if _, err := db.DeletePeerNode(id); err != nil {
			return err
		}
	}
	return nil
}

func (hs *hostStore) setAuthFailureRowsLocked(ids []string, authFailed bool, authErr string, nowMs int64) error {
	db, cleanup, err := hs.openDBLocked()
	if err != nil {
		return err
	}
	defer cleanup()
	if db == nil {
		return nil
	}
	for _, id := range ids {
		if err := db.SetPeerNodeAuthFailure(id, authFailed, authErr, nowMs); err != nil {
			return err
		}
	}
	return nil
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

func (hs *hostStore) list(includeSecrets bool) (HostsListOutput, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	records, err := hs.loadRecordsLocked()
	if err != nil {
		return HostsListOutput{}, err
	}
	hash := computeHostsHash(redactHostsForCaller(records, false))
	return HostsListOutput{
		Hosts: redactHostsForCaller(records, includeSecrets),
		Hash:  hash,
	}, nil
}

func (hs *hostStore) setAuthFailure(id string, authFailed bool, authErr string) (HostsListOutput, bool, error) {
	return hs.setAuthFailureForToken(id, "", authFailed, authErr)
}

func (hs *hostStore) setAuthFailureForToken(id, expectedToken string, authFailed bool, authErr string) (HostsListOutput, bool, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	records, err := hs.loadRecordsLocked()
	if err != nil {
		return HostsListOutput{}, false, err
	}
	changed := false
	now := time.Now().UTC()
	var updatedIDs []string
	for i := range records {
		if records[i].ID == id || (records[i].HostID != "" && strings.EqualFold(records[i].HostID, id)) {
			if authFailed && expectedToken != "" && records[i].Token != expectedToken {
				continue
			}
			if records[i].AuthFailed != authFailed || records[i].AuthError != authErr {
				records[i].AuthFailed = authFailed
				records[i].AuthError = authErr
				records[i].UpdatedAt = now.Format(time.RFC3339)
				updatedIDs = append(updatedIDs, records[i].ID)
				changed = true
			}
		}
	}
	if changed {
		if err := hs.setAuthFailureRowsLocked(updatedIDs, authFailed, authErr, now.UnixMilli()); err != nil {
			return HostsListOutput{}, false, err
		}
	}
	pub := redactHostsForCaller(records, false)
	hash := computeHostsHash(pub)
	hs.lastHash = hash
	return HostsListOutput{Hosts: pub, Hash: hash}, changed, nil
}

func (hs *hostStore) put(in HostRecord, includeSecrets bool) (HostRecord, HostsListOutput, bool, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()

	existingRecords, err := hs.loadRecordsLocked()
	if err != nil {
		return HostRecord{}, HostsListOutput{}, false, err
	}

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
		if strings.TrimSpace(in.Source) == "" && ex.Source != "" {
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
		for _, ex := range existingRecords {
			if ex.ID == checkID {
				mergeMatchedRecord(ex, false)
				break
			}
		}
	} else if trimmedHostID != "" {
		for _, ex := range existingRecords {
			if ex.HostID == trimmedHostID {
				mergeMatchedRecord(ex, true)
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
		for _, ex := range existingRecords {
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

	for _, ex := range existingRecords {
		if strings.EqualFold(ex.Label, norm.Label) && ex.ID != norm.ID {
			return HostRecord{}, HostsListOutput{}, false, fmt.Errorf("a host with label %q already exists", norm.Label)
		}
	}

	replaced := false
	for i, r := range existingRecords {
		if r.ID == norm.ID {
			existingRecords[i] = norm
			replaced = true
			break
		}
	}
	if !replaced {
		existingRecords = append(existingRecords, norm)
	}
	sort.Slice(existingRecords, func(i, j int) bool {
		li := strings.ToLower(existingRecords[i].Label)
		lj := strings.ToLower(existingRecords[j].Label)
		if li != lj {
			return li < lj
		}
		return existingRecords[i].ID < existingRecords[j].ID
	})
	if err := hs.upsertRecordLocked(norm); err != nil {
		return HostRecord{}, HostsListOutput{}, false, err
	}

	publicHash := computeHostsHash(redactHostsForCaller(existingRecords, false))
	changed := publicHash != hs.lastHash
	hs.lastHash = publicHash

	retHost := norm
	if !includeSecrets {
		retHost.Token = ""
		retHost.RelayURL = ""
	}
	return retHost, HostsListOutput{
		Hosts: redactHostsForCaller(existingRecords, includeSecrets),
		Hash:  publicHash,
	}, changed, nil
}
