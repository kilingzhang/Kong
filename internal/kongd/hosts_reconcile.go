package kongd

import (
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/applecloud"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"slices"
	"sort"
	"strings"
	"time"
)

func (hs *hostStore) applyNodeCard(card kongproto.NodeCard) (bool, kongproto.HostsListOutput) {
	norm := card.Normalized()
	if norm.HostID == "" {
		return false, kongproto.HostsListOutput{}
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	records, err := hs.loadRecordsLocked()
	if err != nil {
		return false, kongproto.HostsListOutput{}
	}
	idx := -1
	for i, r := range records {
		if strings.EqualFold(strings.TrimSpace(r.HostID), norm.HostID) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, kongproto.HostsListOutput{}
	}
	rec := records[idx]
	if rec.Card != nil && norm.UpdatedAtMs > 0 && rec.Card.UpdatedAtMs > norm.UpdatedAtMs {
		return false, kongproto.HostsListOutput{}
	}
	rec.Card = &norm
	if len(norm.Channels.P2P.RelayURLs) > 0 {
		rec.IrohRelayURLs = norm.Channels.P2P.RelayURLs
	}
	rec.IrohDirectAddrs = norm.Channels.P2P.DirectAddrs
	if key := strings.ToLower(strings.TrimSpace(norm.Channels.P2P.EndpointID)); kongproto.IsIrohEndpointID(key) {
		// A device is reached by its key; an SSH endpoint stays beside it.
		eps := []string{kongproto.FormatIrohP2PEndpoint(key)}
		if ssh := recordSSHEndpoint(rec); ssh != "" {
			eps = append(eps, ssh)
		}
		rec.Endpoints = eps
	}
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	records[idx] = rec
	if err := hs.saveRecordsLocked(records); err != nil {
		return false, kongproto.HostsListOutput{}
	}
	publicHash := computeHostsHash(redactHostsForCaller(records, false))
	changed := publicHash != hs.lastHash
	hs.lastHash = publicHash
	return changed, kongproto.HostsListOutput{
		Hosts: redactHostsForCaller(records, false),
		Hash:  publicHash,
	}
}

// indexOfSameMachineRecord returns the index of the record that already stands
// for the machine with this host ID or device key, or -1. A machine with an SSH
// endpoint is reached another way too, so its record stays apart.
func indexOfSameMachineRecord(records []kongproto.HostRecord, hostID, deviceKey string) int {
	for i, r := range records {
		if peerSourceForHostRecord(r) == "ssh" {
			continue
		}
		if rid := strings.TrimSpace(r.HostID); rid != "" {
			if strings.EqualFold(rid, strings.TrimSpace(hostID)) {
				return i
			}
			continue
		}
		if deviceKey != "" && recordDeviceKey(r) == deviceKey {
			return i
		}
	}
	return -1
}

func uniqueICloudPeerLabel(desired string, hostID string, existing []kongproto.HostRecord, skipID string) string {
	base := strings.TrimSpace(desired)
	if base == "" || strings.EqualFold(base, "local") {
		base = strings.TrimSpace(hostID)
	}
	conflict := func(candidate string) bool {
		for _, r := range existing {
			if r.ID == skipID {
				continue
			}
			if strings.EqualFold(r.Label, candidate) {
				return true
			}
		}
		return false
	}
	if !conflict(base) {
		return base
	}
	suffix := strings.TrimPrefix(strings.TrimSpace(hostID), "hostid:")
	if len(suffix) > 6 {
		suffix = suffix[:6]
	}
	if suffix == "" {
		suffix = randomHex(3)
	}
	cand := fmt.Sprintf("%s (%s)", base, suffix)
	if !conflict(cand) {
		return cand
	}
	return fmt.Sprintf("%s (%s)", base, randomHex(4))
}

func (hs *hostStore) reconcileICloudPeers(entries []applecloud.CloudNodeEntry, selfHostID string, optedOut map[string]bool) (bool, kongproto.HostsListOutput) {
	hs.mu.Lock()
	defer hs.mu.Unlock()

	existing, err := hs.loadRecordsLocked()
	if err != nil {
		return false, kongproto.HostsListOutput{}
	}
	prevAllHash := computeHostsHash(existing)

	kept := make([]kongproto.HostRecord, 0, len(existing)+len(entries))
	existingICloudByHost := make(map[string]kongproto.HostRecord)
	for _, r := range existing {
		if peerSourceForHostRecord(r) == "icloud" {
			if hid := strings.TrimSpace(r.HostID); hid != "" {
				existingICloudByHost[strings.ToLower(hid)] = r
			}
			continue
		}
		kept = append(kept, r)
	}

	selfLower := strings.ToLower(strings.TrimSpace(selfHostID))
	nowRFC := time.Now().UTC().Format(time.RFC3339)

	for _, entry := range entries {
		hid := strings.TrimSpace(entry.HostID)
		hidLower := strings.ToLower(hid)
		if hid == "" || hidLower == selfLower {
			continue
		}
		if optedOut != nil && optedOut[hidLower] {
			continue
		}
		var card kongproto.NodeCard
		if err := json.Unmarshal([]byte(entry.NodeCardJSON), &card); err != nil {
			continue
		}
		if card.HostID == "" {
			card.HostID = hid
		}
		card = card.Normalized()
		key := card.DeviceKey()
		if key == "" {
			continue
		}
		prev, hadPrev := existingICloudByHost[strings.ToLower(card.HostID)]
		// A computer is listed once. When it was paired by hand (or came from
		// the tailnet) before iCloud introduced it, that record takes over, so
		// its ID, name, and settings stay as they were. A computer that was
		// already saved twice becomes one record here.
		adopted := false
		if i := indexOfSameMachineRecord(kept, card.HostID, key); i >= 0 {
			prev, hadPrev, adopted = kept[i], true, true
			kept = slices.Delete(kept, i, i+1)
		}
		id := "host:peer-" + strings.TrimPrefix(card.HostID, "hostid:")
		if hadPrev && prev.ID != "" {
			id = prev.ID
		}
		sameIdentity := hadPrev && recordDeviceKey(prev) == key
		desiredLabel := card.Label
		if hadPrev && strings.TrimSpace(prev.Label) != "" {
			prevCardLabel := ""
			if prev.Card != nil {
				prevCardLabel = strings.TrimSpace(prev.Card.Label)
			}
			remoteRenamed := prevCardLabel != "" &&
				strings.EqualFold(strings.TrimSpace(prev.Label), prevCardLabel) &&
				strings.TrimSpace(card.Label) != "" &&
				!strings.EqualFold(strings.TrimSpace(card.Label), prevCardLabel)
			if !remoteRenamed {
				desiredLabel = prev.Label
			}
		}
		label := uniqueICloudPeerLabel(desiredLabel, card.HostID, kept, id)
		token := strings.TrimSpace(entry.AccessToken)
		if adopted && token == "" && sameIdentity {
			token = prev.Token
		}

		authFailed := false
		authErr := ""
		if sameIdentity && prev.AuthFailed && prev.Token == token {
			authFailed = true
			authErr = prev.AuthError
		}
		cardCopy := card
		rec := kongproto.HostRecord{
			ID:              id,
			HostID:          card.HostID,
			Label:           label,
			Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
			IrohRelayURLs:   slices.Clone(card.Channels.P2P.RelayURLs),
			IrohDirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
			Token:           token,
			Disabled:        hadPrev && prev.Disabled,
			AuthFailed:      authFailed,
			AuthError:       authErr,
			Card:            &cardCopy,
			Source:          "icloud",
			RegistryManaged: true,
			UpdatedAt:       nowRFC,
		}
		if hadPrev {
			rec.Icon = prev.Icon
			rec.SSHAgent = prev.SSHAgent
			rec.RemoteDesktopMode = prev.RemoteDesktopMode
			rec.AppleShareAddr = prev.AppleShareAddr
			rec.AppleShareUser = prev.AppleShareUser
			if sameIdentity {
				rec.RegistryAccount = prev.RegistryAccount
				rec.RegistryCredentialVersion = prev.RegistryCredentialVersion
				rec.RegistryCredentialIssuedAtUnix = prev.RegistryCredentialIssuedAtUnix
			}
		}
		kept = append(kept, rec)
	}

	sort.Slice(kept, func(i, j int) bool {
		li := strings.ToLower(kept[i].Label)
		lj := strings.ToLower(kept[j].Label)
		if li != lj {
			return li < lj
		}
		return kept[i].ID < kept[j].ID
	})

	nextAllHash := computeHostsHash(kept)
	if nextAllHash == prevAllHash {
		if icloudHeartbeatAdvanced(existingICloudByHost, kept) {
			_ = hs.saveRecordsLocked(kept)
		}
		publicHash := computeHostsHash(redactHostsForCaller(kept, false))
		return false, kongproto.HostsListOutput{
			Hosts: redactHostsForCaller(kept, false),
			Hash:  publicHash,
		}
	}
	if err := hs.saveRecordsLocked(kept); err != nil {
		return false, kongproto.HostsListOutput{}
	}
	publicHash := computeHostsHash(redactHostsForCaller(kept, false))
	hs.lastHash = publicHash
	return true, kongproto.HostsListOutput{
		Hosts: redactHostsForCaller(kept, false),
		Hash:  publicHash,
	}
}

func icloudHeartbeatAdvanced(prevByHost map[string]kongproto.HostRecord, next []kongproto.HostRecord) bool {
	const minPersistDeltaMs = int64(4 * time.Minute / time.Millisecond)
	for _, r := range next {
		if peerSourceForHostRecord(r) != "icloud" || r.Card == nil {
			continue
		}
		nextHB := r.Card.Presence.HeartbeatAtMs
		if nextHB <= 0 {
			continue
		}
		prev, ok := prevByHost[strings.ToLower(strings.TrimSpace(r.HostID))]
		if !ok || prev.Card == nil || prev.Card.Presence.HeartbeatAtMs <= 0 {
			return true
		}
		if nextHB-prev.Card.Presence.HeartbeatAtMs >= minPersistDeltaMs {
			return true
		}
	}
	return false
}

func (hs *hostStore) clearICloudPeers() (bool, kongproto.HostsListOutput) {
	return hs.reconcileICloudPeers(nil, "", nil)
}

func isTailscaleAutoMeshRecord(r kongproto.HostRecord) bool {
	return strings.EqualFold(strings.TrimSpace(r.Source), "tailscale") && r.RegistryManaged
}

// reconcileTailscalePeers saves the devices the tailnet introduced: each
// with its device key and the card it introduced itself with. Tokens are
// fetched afterwards (ensureTailnetTokens); a record keeps its token.
func (hs *hostStore) reconcileTailscalePeers(discovered []kongproto.DiscoveredHost, selfHostID string, optedOut map[string]bool) (bool, kongproto.HostsListOutput) {
	if len(discovered) == 0 {
		return false, kongproto.HostsListOutput{}
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()

	existing, err := hs.loadRecordsLocked()
	if err != nil {
		return false, kongproto.HostsListOutput{}
	}
	prevAllHash := computeHostsHash(existing)

	selfLower := strings.ToLower(strings.TrimSpace(selfHostID))
	nowRFC := time.Now().UTC().Format(time.RFC3339)

	idxByHost := make(map[string]int, len(existing))
	for i, r := range existing {
		if hid := strings.ToLower(strings.TrimSpace(r.HostID)); hid != "" {
			idxByHost[hid] = i
		}
	}

	for _, raw := range discovered {
		hid := strings.TrimSpace(raw.HostID)
		hidLower := strings.ToLower(hid)
		key := strings.ToLower(strings.TrimSpace(raw.IrohEndpointID))
		if hid == "" || hidLower == selfLower || raw.Card == nil || !kongproto.IsIrohEndpointID(key) {
			continue
		}
		if optedOut != nil && optedOut[hidLower] {
			continue
		}
		card := raw.Card.Normalized()
		if card.HostID == "" {
			card.HostID = hid
		}

		if idx, exists := idxByHost[hidLower]; exists {
			prev := existing[idx]
			// iCloud, paired, user, and SSH records are left as they are.
			if !strings.EqualFold(strings.TrimSpace(prev.Source), "tailscale") {
				continue
			}
			next := prev
			if strings.TrimSpace(raw.Label) != "" && strings.TrimSpace(prev.Label) == "" {
				next.Label = uniqueICloudPeerLabel(raw.Label, hid, existing, prev.ID)
			}
			next.Endpoints = []string{kongproto.FormatIrohP2PEndpoint(key)}
			next.IrohRelayURLs = card.Channels.P2P.RelayURLs
			next.IrohDirectAddrs = card.Channels.P2P.DirectAddrs
			next.Card = &card
			next.Source = "tailscale"
			next.RegistryManaged = true
			if recordDeviceKey(prev) != key {
				// Another installation on that machine: its token is not ours.
				next.Token = ""
				next.AuthFailed = false
				next.AuthError = ""
			}
			if computeHostsHash([]kongproto.HostRecord{next}) != computeHostsHash([]kongproto.HostRecord{prev}) {
				next.UpdatedAt = nowRFC
			}
			existing[idx] = next
			continue
		}

		id := "host:ts-" + strings.TrimPrefix(hid, "hostid:")
		rec := kongproto.HostRecord{
			ID:              id,
			HostID:          hid,
			Label:           uniqueICloudPeerLabel(raw.Label, hid, existing, id),
			Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
			IrohRelayURLs:   card.Channels.P2P.RelayURLs,
			IrohDirectAddrs: card.Channels.P2P.DirectAddrs,
			Card:            &card,
			Source:          "tailscale",
			RegistryManaged: true,
			UpdatedAt:       nowRFC,
		}
		idxByHost[hidLower] = len(existing)
		existing = append(existing, rec)
	}

	sort.Slice(existing, func(i, j int) bool {
		li := strings.ToLower(existing[i].Label)
		lj := strings.ToLower(existing[j].Label)
		if li != lj {
			return li < lj
		}
		return existing[i].ID < existing[j].ID
	})

	nextAllHash := computeHostsHash(existing)
	if nextAllHash == prevAllHash {
		publicHash := computeHostsHash(redactHostsForCaller(existing, false))
		return false, kongproto.HostsListOutput{
			Hosts: redactHostsForCaller(existing, false),
			Hash:  publicHash,
		}
	}
	if err := hs.saveRecordsLocked(existing); err != nil {
		return false, kongproto.HostsListOutput{}
	}
	publicHash := computeHostsHash(redactHostsForCaller(existing, false))
	hs.lastHash = publicHash
	return true, kongproto.HostsListOutput{
		Hosts: redactHostsForCaller(existing, false),
		Hash:  publicHash,
	}
}

// applyTailnetToken stores the token a tailnet device issued to this server.
func (hs *hostStore) applyTailnetToken(hostID, token string) (bool, kongproto.HostsListOutput) {
	hid := strings.TrimSpace(hostID)
	tok := strings.TrimSpace(token)
	if hid == "" || tok == "" {
		return false, kongproto.HostsListOutput{}
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	records, err := hs.loadRecordsLocked()
	if err != nil {
		return false, kongproto.HostsListOutput{}
	}
	idx := -1
	for i, r := range records {
		if strings.EqualFold(strings.TrimSpace(r.HostID), hid) && strings.EqualFold(strings.TrimSpace(r.Source), "tailscale") {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, kongproto.HostsListOutput{}
	}
	rec := records[idx]
	rec.Token = tok
	rec.AuthFailed = false
	rec.AuthError = ""
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	records[idx] = rec
	if err := hs.saveRecordsLocked(records); err != nil {
		return false, kongproto.HostsListOutput{}
	}
	publicHash := computeHostsHash(redactHostsForCaller(records, false))
	changed := publicHash != hs.lastHash
	hs.lastHash = publicHash
	return changed, kongproto.HostsListOutput{
		Hosts: redactHostsForCaller(records, false),
		Hash:  publicHash,
	}
}

func (hs *hostStore) clearTailscalePeers() (bool, kongproto.HostsListOutput) {
	hs.mu.Lock()
	defer hs.mu.Unlock()

	existing, err := hs.loadRecordsLocked()
	if err != nil {
		return false, kongproto.HostsListOutput{}
	}
	prevAllHash := computeHostsHash(existing)

	kept := make([]kongproto.HostRecord, 0, len(existing))
	for _, r := range existing {
		if isTailscaleAutoMeshRecord(r) && strings.TrimSpace(r.Token) == "" {
			continue
		}
		kept = append(kept, r)
	}
	nextAllHash := computeHostsHash(kept)
	if nextAllHash == prevAllHash {
		publicHash := computeHostsHash(redactHostsForCaller(kept, false))
		return false, kongproto.HostsListOutput{
			Hosts: redactHostsForCaller(kept, false),
			Hash:  publicHash,
		}
	}
	if err := hs.saveRecordsLocked(kept); err != nil {
		return false, kongproto.HostsListOutput{}
	}
	publicHash := computeHostsHash(redactHostsForCaller(kept, false))
	hs.lastHash = publicHash
	return true, kongproto.HostsListOutput{
		Hosts: redactHostsForCaller(kept, false),
		Hash:  publicHash,
	}
}

func (hs *hostStore) remove(id, label string, includeSecrets bool) (bool, kongproto.HostsListOutput, bool, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()

	id = strings.TrimSpace(id)
	label = strings.TrimSpace(label)
	if id == "" && label == "" {
		return false, kongproto.HostsListOutput{}, false, errors.New("id or label is required")
	}

	records, err := hs.loadRecordsLocked()
	if err != nil {
		return false, kongproto.HostsListOutput{}, false, err
	}

	var target *kongproto.HostRecord
	for i := range records {
		r := &records[i]
		if (id != "" && r.ID == id) || (label != "" && strings.EqualFold(r.Label, label)) {
			target = r
			break
		}
	}
	if target == nil {
		publicHash := computeHostsHash(redactHostsForCaller(records, false))
		return false, kongproto.HostsListOutput{
			Hosts: redactHostsForCaller(records, includeSecrets),
			Hash:  publicHash,
		}, false, nil
	}

	nextRecords := make([]kongproto.HostRecord, 0, len(records))
	var removedIDs []string
	for _, r := range records {
		if r.ID == target.ID || strings.EqualFold(r.Label, target.Label) {
			removedIDs = append(removedIDs, r.ID)
			continue
		}
		nextRecords = append(nextRecords, r)
	}
	if err := hs.deleteRecordLocked(removedIDs); err != nil {
		return false, kongproto.HostsListOutput{}, false, err
	}

	publicHash := computeHostsHash(redactHostsForCaller(nextRecords, false))
	changed := publicHash != hs.lastHash
	hs.lastHash = publicHash

	return true, kongproto.HostsListOutput{
		Hosts: redactHostsForCaller(nextRecords, includeSecrets),
		Hash:  publicHash,
	}, changed, nil
}

// PutHostRecordInStateDir inserts or updates a HostRecord in <StateDir>/kong.db.
func PutHostRecordInStateDir(stateDir string, rec kongproto.HostRecord) (kongproto.HostRecord, error) {
	hs := newHostStore(stateDir)
	saved, _, _, err := hs.put(rec, true)
	return saved, err
}

// LoadEffectiveHostRecords loads host records from <StateDir>/kong.db.
func LoadEffectiveHostRecords(stateDir string, includeSecrets bool) ([]kongproto.HostRecord, error) {
	if stateDir == "" {
		var err error
		stateDir, err = pathfmt.DefaultStateDir()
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

// LookupHostRecord finds a configured remote host by ID, HostID, or
// case-insensitive label in <StateDir>/kong.db. Explicit URL selectors and
// "local" return found=false without error.
func LookupHostRecord(stateDir, selector string) (kongproto.HostRecord, bool, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" || strings.EqualFold(selector, "local") {
		return kongproto.HostRecord{}, false, nil
	}
	for _, prefix := range []string{"unix://", "tcp://", "ws://", "wss://", "http://", "https://", "p2p://", "ssh://"} {
		if strings.HasPrefix(selector, prefix) {
			return kongproto.HostRecord{}, false, nil
		}
	}
	if stateDir == "" {
		var err error
		stateDir, err = pathfmt.DefaultStateDir()
		if err != nil {
			return kongproto.HostRecord{}, false, err
		}
	}
	hs := newHostStore(stateDir)
	out, err := hs.list(true)
	if err != nil {
		return kongproto.HostRecord{}, false, err
	}
	for _, h := range out.Hosts {
		if h.ID == selector || strings.EqualFold(h.Label, selector) ||
			(strings.TrimSpace(h.HostID) != "" && strings.EqualFold(strings.TrimSpace(h.HostID), selector)) {
			return h, true, nil
		}
	}
	return kongproto.HostRecord{}, false, nil
}

// HostCandidate describes one resolved endpoint for a host selector.
type HostCandidate struct {
	Endpoint string
	Token    string
	SSHAgent string
	HostID   string
	// Card gives the roads to the host's device link.
	Card *kongproto.NodeCard
}

// ResolveHostCandidates resolves a CLI `-S <label|host_id|endpoint>` or
// `KONG_SERVER` selector into the endpoint a host is reached on: its device
// link, or SSH for a server reached only by SSH.
func ResolveHostCandidates(stateDir, selector string) ([]HostCandidate, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" || strings.EqualFold(selector, "local") {
		return nil, nil
	}
	for _, prefix := range []string{"unix://", "tcp://", "ws://", "wss://", "http://", "https://", "p2p://", "ssh://"} {
		if strings.HasPrefix(selector, prefix) {
			return []HostCandidate{{Endpoint: selector}}, nil
		}
	}
	h, found, err := LookupHostRecord(stateDir, selector)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("unknown host %q (use a configured host label or a unix:///p2p:///ssh:// endpoint)", selector)
	}
	var endpoints []string
	if key := recordDeviceKey(h); key != "" {
		endpoints = append(endpoints, kongproto.FormatIrohP2PEndpoint(key))
	}
	if ep := recordSSHEndpoint(h); ep != "" {
		endpoints = append(endpoints, ep)
	}
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("host %q has no device key or SSH endpoint", h.Label)
	}
	card := kongproto.NodeCardFromHostRecord(h)
	out := make([]HostCandidate, 0, len(endpoints))
	for _, ep := range endpoints {
		out = append(out, HostCandidate{
			Endpoint: ep,
			Token:    h.Token,
			SSHAgent: h.SSHAgent,
			HostID:   h.HostID,
			Card:     &card,
		})
	}
	return out, nil
}

// ResolveHostSelector resolves a CLI `-S <label|endpoint>` or `KONG_SERVER` selector
// against `<StateDir>/kong.db` when it is not already an explicit scheme URL.
func ResolveHostSelector(stateDir, selector string) (endpoint string, token string, sshAgent string, err error) {
	candidates, err := ResolveHostCandidates(stateDir, selector)
	if err != nil || len(candidates) == 0 {
		return "", "", "", err
	}
	return candidates[0].Endpoint, candidates[0].Token, candidates[0].SSHAgent, nil
}
