package kongd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// recordDeviceKey returns the device key a record reaches its server by, or
// "" for a server reached only by SSH.
func recordDeviceKey(rec kongproto.HostRecord) string {
	for _, ep := range rec.Endpoints {
		if id, ok := kongproto.ParseP2PEndpoint(ep); ok {
			return strings.ToLower(id)
		}
	}
	if rec.Card != nil {
		if id := strings.ToLower(strings.TrimSpace(rec.Card.Channels.P2P.EndpointID)); kongproto.IsIrohEndpointID(id) {
			return id
		}
	}
	return ""
}

// recordSSHEndpoint returns the ssh:// endpoint of a record, or "".
func recordSSHEndpoint(rec kongproto.HostRecord) string {
	for _, ep := range rec.Endpoints {
		if strings.HasPrefix(strings.TrimSpace(ep), "ssh://") {
			return strings.TrimSpace(ep)
		}
	}
	return ""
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

// validateEndpointScheme accepts the endpoints a record can hold: the
// device endpoint (p2p://<device key>) and an SSH endpoint.
func validateEndpointScheme(ep string) error {
	ep = strings.TrimSpace(ep)
	switch {
	case ep == "":
		return errors.New("endpoint cannot be empty")
	case strings.HasPrefix(ep, "p2p://"):
		if _, ok := kongproto.ParseP2PEndpoint(ep); !ok {
			return fmt.Errorf("invalid device endpoint %q", ep)
		}
		return nil
	case strings.HasPrefix(ep, "ssh://"):
		if strings.TrimSpace(strings.TrimPrefix(ep, "ssh://")) == "" {
			return fmt.Errorf("endpoint %q is missing target address", ep)
		}
		return nil
	}
	return fmt.Errorf("unsupported endpoint %q (expected p2p:// or ssh://)", ep)
}

// recordEndpoints keeps the endpoints a stored record can still use: its
// device endpoint, taken from its card when the endpoints predate it, and
// its SSH endpoint.
func recordEndpoints(r kongproto.HostRecord) []string {
	var out []string
	key := recordDeviceKey(r)
	if key != "" {
		out = append(out, kongproto.FormatIrohP2PEndpoint(key))
	}
	if ssh := sshEndpointFromRecord(r); ssh != "" {
		out = append(out, ssh)
	}
	return out
}

func normalizeHostRecord(in kongproto.HostRecord, defaultSource string) (kongproto.HostRecord, error) {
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
	out.AppleShareAddr = strings.TrimSpace(out.AppleShareAddr)
	out.AppleShareUser = strings.TrimSpace(out.AppleShareUser)
	if rawMode := strings.TrimSpace(string(out.RemoteDesktopMode)); rawMode != "" {
		switch {
		case strings.EqualFold(rawMode, string(kongproto.RemoteDesktopModeAuto)):
			out.RemoteDesktopMode = kongproto.RemoteDesktopModeAuto
		case strings.EqualFold(rawMode, string(kongproto.RemoteDesktopModeKong)):
			out.RemoteDesktopMode = kongproto.RemoteDesktopModeKong
		case strings.EqualFold(rawMode, string(kongproto.RemoteDesktopModeAppleShare)):
			out.RemoteDesktopMode = kongproto.RemoteDesktopModeAppleShare
		default:
			return out, errors.New("unsupported remote_desktop_mode (expected auto, kong, or appleshare)")
		}
	} else {
		out.RemoteDesktopMode = ""
	}
	allowEmptyEndpoints := out.RegistryManaged || ((out.RemoteDesktopMode == kongproto.RemoteDesktopModeAppleShare || out.RemoteDesktopMode == kongproto.RemoteDesktopModeAuto) && out.AppleShareAddr != "")
	if len(cleanEndpoints) == 0 && !allowEmptyEndpoints {
		return out, errors.New("at least one endpoint is required")
	}
	if len(cleanEndpoints) > 16 {
		return out, errors.New("at most 16 endpoints are allowed per host")
	}
	out.Endpoints = cleanEndpoints
	out.HostID = strings.TrimSpace(out.HostID)
	out.Icon = strings.TrimSpace(out.Icon)
	out.SSHAgent = strings.TrimSpace(out.SSHAgent)
	out.Token = strings.TrimSpace(out.Token)
	out.IrohRelayURLs = kongproto.UniqueTrimmedStrings(out.IrohRelayURLs)
	out.IrohDirectAddrs = kongproto.UniqueTrimmedStrings(out.IrohDirectAddrs)
	out.RegistryAccount = strings.TrimSpace(out.RegistryAccount)
	out.RegistryCredentialVersion = strings.TrimSpace(out.RegistryCredentialVersion)
	if out.RegistryCredentialIssuedAtUnix < 0 {
		out.RegistryCredentialIssuedAtUnix = 0
	}
	if out.Source == "" {
		out.Source = defaultSource
	}
	if out.UpdatedAt == "" {
		out.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return out, nil
}

func peerSourceForHostRecord(r kongproto.HostRecord) string {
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

func sshEndpointFromRecord(r kongproto.HostRecord) string {
	for _, ep := range r.Endpoints {
		if clean := strings.TrimSpace(ep); strings.HasPrefix(clean, "ssh://") {
			return clean
		}
	}
	return ""
}

func (hs *hostStore) loadRecordsLocked() ([]kongproto.HostRecord, error) {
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
	records := make([]kongproto.HostRecord, 0, len(rows))
	for _, row := range rows {
		var r kongproto.HostRecord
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
		r.Endpoints = recordEndpoints(r)
		r.Token = row.AccessToken
		r.Disabled = row.Disabled
		r.AuthFailed = row.AuthFailed
		r.AuthError = row.AuthError
		if r.Card == nil && row.Source != "ssh" {
			nc := kongproto.NodeCardFromHostRecord(r)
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

func peerNodeRowFromHostRecord(r kongproto.HostRecord, nowMs int64) (kongdb.PeerNodeRow, error) {
	publicCopy := r
	publicCopy.Token = ""
	if peerSourceForHostRecord(r) != "ssh" {
		nc := kongproto.NodeCardFromHostRecord(r)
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
		Disabled:     r.Disabled,
		AuthFailed:   r.AuthFailed,
		AuthError:    r.AuthError,
		CreatedAtMs:  updMs,
		UpdatedAtMs:  updMs,
	}, nil
}

func (hs *hostStore) saveRecordsLocked(records []kongproto.HostRecord) error {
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

func (hs *hostStore) upsertRecordLocked(r kongproto.HostRecord) error {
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

func computeHostsHash(records []kongproto.HostRecord) string {
	// UpdatedAt and routine online HeartbeatAtMs refresh on periodic ticks.
	// Excluding them keeps the public hash stable so clients get hosts_changed
	// only when visible coordinates or presence state actually change.
	canonical := make([]kongproto.HostRecord, len(records))
	for i, r := range records {
		r.UpdatedAt = ""
		if r.Card != nil {
			cp := *r.Card
			cp.Presence.HeartbeatAtMs = 0
			r.Card = &cp
		}
		canonical[i] = r
	}
	h := sha256.New()
	b, _ := json.Marshal(canonical)
	_, _ = h.Write(b)
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func redactHostsForCaller(records []kongproto.HostRecord, includeSecrets bool) []kongproto.HostRecord {
	out := make([]kongproto.HostRecord, len(records))
	for i, r := range records {
		r.Endpoints = slices.Clone(r.Endpoints)
		if !includeSecrets {
			r.Token = ""
		}
		out[i] = r
	}
	return out
}

func (hs *hostStore) list(includeSecrets bool) (kongproto.HostsListOutput, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	records, err := hs.loadRecordsLocked()
	if err != nil {
		return kongproto.HostsListOutput{}, err
	}
	hash := computeHostsHash(redactHostsForCaller(records, false))
	return kongproto.HostsListOutput{
		Hosts: redactHostsForCaller(records, includeSecrets),
		Hash:  hash,
	}, nil
}

func (hs *hostStore) setAuthFailure(id string, authFailed bool, authErr string) (kongproto.HostsListOutput, bool, error) {
	return hs.setAuthFailureForToken(id, "", authFailed, authErr)
}

func (hs *hostStore) setAuthFailureForToken(id, expectedToken string, authFailed bool, authErr string) (kongproto.HostsListOutput, bool, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	records, err := hs.loadRecordsLocked()
	if err != nil {
		return kongproto.HostsListOutput{}, false, err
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
			return kongproto.HostsListOutput{}, false, err
		}
	}
	pub := redactHostsForCaller(records, false)
	hash := computeHostsHash(pub)
	hs.lastHash = hash
	return kongproto.HostsListOutput{Hosts: pub, Hash: hash}, changed, nil
}

func mergeMatchedHostRecord(in, ex kongproto.HostRecord, mergeEndpoints bool) kongproto.HostRecord {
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
	inKey, exKey := recordDeviceKey(in), recordDeviceKey(ex)
	sameIdentity := inKey == "" || exKey == "" || inKey == exKey
	if in.Token == "" && ex.Token != "" && sameIdentity {
		in.Token = ex.Token
	}
	if !sameIdentity {
		in.RegistryCredentialVersion = ""
		in.RegistryCredentialIssuedAtUnix = 0
	}
	if sameIdentity {
		if len(in.IrohRelayURLs) == 0 && len(ex.IrohRelayURLs) > 0 {
			in.IrohRelayURLs = ex.IrohRelayURLs
		}
		if len(in.IrohDirectAddrs) == 0 && len(ex.IrohDirectAddrs) > 0 {
			in.IrohDirectAddrs = slices.Clone(ex.IrohDirectAddrs)
		}
		if in.Card == nil && ex.Card != nil && (ex.RegistryManaged || len(in.Endpoints) == 0 || slices.Equal(in.Endpoints, ex.Endpoints)) {
			cp := ex.Card.Normalized()
			in.Card = &cp
		}
	}
	if strings.TrimSpace(in.Icon) == "" && ex.Icon != "" {
		in.Icon = ex.Icon
	}
	if strings.TrimSpace(in.SSHAgent) == "" && ex.SSHAgent != "" {
		in.SSHAgent = ex.SSHAgent
	}
	if strings.TrimSpace(string(in.RemoteDesktopMode)) == "" && ex.RemoteDesktopMode != "" {
		in.RemoteDesktopMode = ex.RemoteDesktopMode
	}
	if strings.TrimSpace(in.AppleShareAddr) == "" && ex.AppleShareAddr != "" {
		in.AppleShareAddr = ex.AppleShareAddr
	}
	if strings.TrimSpace(in.AppleShareUser) == "" && ex.AppleShareUser != "" {
		in.AppleShareUser = ex.AppleShareUser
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
				combined = kongproto.AppendUniqueString(combined, ep)
			}
		}
		for _, ep := range ex.Endpoints {
			if len(combined) >= 16 {
				break
			}
			if ep = strings.TrimSpace(ep); ep != "" {
				combined = kongproto.AppendUniqueString(combined, ep)
			}
		}
		in.Endpoints = combined
	}
	return in
}

func (hs *hostStore) put(in kongproto.HostRecord, includeSecrets bool) (kongproto.HostRecord, kongproto.HostsListOutput, bool, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()

	existingRecords, err := hs.loadRecordsLocked()
	if err != nil {
		return kongproto.HostRecord{}, kongproto.HostsListOutput{}, false, err
	}

	trimmedID := strings.TrimSpace(in.ID)
	trimmedHostID := strings.TrimSpace(in.HostID)
	trimmedLabel := strings.ToLower(strings.TrimSpace(in.Label))

	if trimmedID != "" {
		checkID := trimmedID
		if !strings.HasPrefix(checkID, "host:") {
			checkID = "host:" + checkID
		}
		for _, ex := range existingRecords {
			if ex.ID == checkID {
				in = mergeMatchedHostRecord(in, ex, false)
				break
			}
		}
	} else if trimmedHostID != "" || recordDeviceKey(in) != "" {
		// Without an ID the record is matched to the computer it describes: by
		// host ID, or by device key when a computer is added by its address
		// alone. An SSH record is another road and is not matched by key.
		inKey := recordDeviceKey(in)
		for _, ex := range existingRecords {
			sameHost := trimmedHostID != "" && ex.HostID == trimmedHostID
			sameKey := inKey != "" && recordDeviceKey(ex) == inKey &&
				recordSSHEndpoint(in) == "" && peerSourceForHostRecord(ex) != "ssh"
			if sameHost || sameKey {
				in = mergeMatchedHostRecord(in, ex, true)
				if strings.TrimSpace(ex.Label) != "" {
					in.Label = ex.Label
				}
				if in.Source == "icloud" {
					in.Disabled = ex.Disabled
				}
				break
			}
		}
	}
	if strings.TrimSpace(in.ID) == "" && trimmedLabel != "" {
		for _, ex := range existingRecords {
			if strings.ToLower(ex.Label) == trimmedLabel {
				in = mergeMatchedHostRecord(in, ex, false)
				break
			}
		}
	}

	in.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	norm, err := normalizeHostRecord(in, "user")
	if err != nil {
		return kongproto.HostRecord{}, kongproto.HostsListOutput{}, false, err
	}
	if peerSourceForHostRecord(norm) != "ssh" {
		nc := kongproto.NodeCardFromHostRecord(norm)
		norm.Card = &nc
	}

	for _, ex := range existingRecords {
		if strings.EqualFold(ex.Label, norm.Label) && ex.ID != norm.ID {
			return kongproto.HostRecord{}, kongproto.HostsListOutput{}, false, fmt.Errorf("a host with label %q already exists", norm.Label)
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
		return kongproto.HostRecord{}, kongproto.HostsListOutput{}, false, err
	}

	publicHash := computeHostsHash(redactHostsForCaller(existingRecords, false))
	changed := publicHash != hs.lastHash
	hs.lastHash = publicHash

	retHost := norm
	if !includeSecrets {
		retHost.Token = ""
	}
	return retHost, kongproto.HostsListOutput{
		Hosts: redactHostsForCaller(existingRecords, includeSecrets),
		Hash:  publicHash,
	}, changed, nil
}
