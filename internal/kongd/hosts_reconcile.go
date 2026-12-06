package kongd

import (
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/applecloud"
	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/relay"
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
	if strings.TrimSpace(rec.Token) == "" && strings.EqualFold(strings.TrimSpace(rec.Source), "tailscale") {
		// Tokenless Tailscale auto-mesh peers authenticate via Tailscale WhoIs.
		// Never inject LAN/P2P/Relay channels that require a paired bearer token,
		// and preserve verified Tailscale endpoint priority ahead of newly advertised ones.
		tsCard := norm
		tsCard.Channels.LAN = kongproto.LANChannelInfo{}
		tsCard.Channels.P2P = kongproto.P2PChannelInfo{}
		tsCard.Channels.Relay = kongproto.RelayChannelInfo{}
		mergedTS := make([]string, 0, len(rec.Endpoints)+len(norm.Channels.Tailscale.Endpoints))
		for _, ep := range rec.Endpoints {
			if kongproto.TransportForEndpoint(ep) == "tailscale" {
				mergedTS = kongproto.AppendUniqueString(mergedTS, ep)
			}
		}
		for _, ep := range norm.Channels.Tailscale.Endpoints {
			if kongproto.TransportForEndpoint(ep) == "tailscale" {
				mergedTS = kongproto.AppendUniqueString(mergedTS, ep)
			}
		}
		tsCard.Channels.Tailscale.Enabled = len(mergedTS) > 0
		tsCard.Channels.Tailscale.Endpoints = mergedTS
		tsCard = tsCard.Normalized()
		rec.Card = &tsCard
		if tsCard.TLSFP != "" {
			rec.TLSFingerprint = tsCard.TLSFP
		}
		if len(mergedTS) > 0 {
			rec.Endpoints = mergedTS
		}
	} else {
		rec.Card = &norm
		if norm.TLSFP != "" {
			rec.TLSFingerprint = norm.TLSFP
		}
		if norm.Channels.P2P.RelayURL != "" {
			rec.IrohRelayURL = norm.Channels.P2P.RelayURL
		}
		rec.IrohDirectAddrs = norm.Channels.P2P.DirectAddrs
		if eps := norm.AllEndpoints(); len(eps) > 0 && peerSourceForHostRecord(rec) != "ssh" {
			rec.Endpoints = eps
		}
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
		if card.TLSFP == "" {
			continue
		}
		if card.Channels.P2P.Enabled && kongproto.IsIrohEndpointID(card.Channels.P2P.EndpointID) && len(card.Channels.P2P.DirectAddrs) > 0 {
			meshconn.AddSharedIrohPeerAddr(irohp2p.PeerAddr{
				EndpointID:  card.Channels.P2P.EndpointID,
				RelayURL:    card.Channels.P2P.RelayURL,
				DirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
			})
		}

		prev, hadPrev := existingICloudByHost[strings.ToLower(card.HostID)]
		id := "host:peer-" + strings.TrimPrefix(card.HostID, "hostid:")
		if hadPrev && prev.ID != "" {
			id = prev.ID
		}
		sameIdentity := false
		if hadPrev {
			prevFP, _ := kongproto.NormalizeTLSFingerprint(prev.TLSFingerprint)
			nextFP, _ := kongproto.NormalizeTLSFingerprint(card.TLSFP)
			sameIdentity = prevFP == "" || nextFP == "" || prevFP == nextFP
		}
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
		relaySecret := strings.TrimSpace(entry.RelaySecret)
		if relaySecret != "" {
			if rCfg, rErr := relay.ParseURL(relaySecret); rErr != nil || rCfg.Kind != relay.KindKongRelay {
				relaySecret = ""
			}
		}

		authFailed := false
		authErr := ""
		if hadPrev && prev.AuthFailed && prev.Token == token && prev.TLSFingerprint == card.TLSFP {
			authFailed = true
			authErr = prev.AuthError
		}
		cardCopy := card
		rec := kongproto.HostRecord{
			ID:              id,
			HostID:          card.HostID,
			Label:           label,
			Endpoints:       card.AllEndpoints(),
			TLSFingerprint:  card.TLSFP,
			IrohRelayURL:    card.Channels.P2P.RelayURL,
			IrohDirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
			Token:           token,
			RelayURL:        relaySecret,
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
			rec.TransportSelections = slices.Clone(prev.TransportSelections)
			rec.RoutePolicy = prev.RoutePolicy
			rec.P2PPolicy = prev.P2PPolicy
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
		if hid == "" || hidLower == selfLower {
			continue
		}
		if optedOut != nil && optedOut[hidLower] {
			continue
		}
		tsEndpoints := make([]string, 0, len(raw.Endpoints))
		for _, ep := range raw.Endpoints {
			ep = strings.TrimSpace(ep)
			if ep != "" && validateEndpointScheme(ep) == nil && kongproto.TransportForEndpoint(ep) == "tailscale" {
				tsEndpoints = kongproto.AppendUniqueString(tsEndpoints, ep)
			}
		}
		if len(tsEndpoints) == 0 {
			continue
		}
		fp, _ := kongproto.NormalizeTLSFingerprint(raw.TLSFingerprint)

		if idx, exists := idxByHost[hidLower]; exists {
			prev := existing[idx]
			// Preserve iCloud, paired, user, or SSH records untouched.
			if !strings.EqualFold(strings.TrimSpace(prev.Source), "tailscale") || strings.TrimSpace(prev.Token) != "" {
				continue
			}
			label := prev.Label
			if strings.TrimSpace(raw.Label) != "" && strings.TrimSpace(prev.Label) == "" {
				label = uniqueICloudPeerLabel(raw.Label, hid, existing, prev.ID)
			}
			next := prev
			next.Label = label
			next.Endpoints = tsEndpoints
			if fp != "" {
				next.TLSFingerprint = fp
			}
			next.Source = "tailscale"
			next.RegistryManaged = true
			if next.AuthFailed && (next.TLSFingerprint != prev.TLSFingerprint || !slices.Equal(next.Endpoints, prev.Endpoints)) {
				next.AuthFailed = false
				next.AuthError = ""
			}
			var prevCaps kongproto.NodeCapabilities
			var prevPlatform string
			if prev.Card != nil {
				prevCaps = prev.Card.Capabilities
				prevPlatform = prev.Card.Platform
			}
			next.Card = nil
			nc := kongproto.NodeCardFromHostRecord(next)
			if prevCaps.OS != "" || len(prevCaps.Features) > 0 || prevCaps.Hostname != "" {
				nc.Capabilities = prevCaps
			}
			if prevPlatform != "" {
				nc.Platform = prevPlatform
			}
			nc = nc.Normalized()
			next.Card = &nc
			next.UpdatedAt = nowRFC
			existing[idx] = next
			continue
		}

		id := "host:ts-" + strings.TrimPrefix(hid, "hostid:")
		label := uniqueICloudPeerLabel(raw.Label, hid, existing, id)
		rec := kongproto.HostRecord{
			ID:              id,
			HostID:          hid,
			Label:           label,
			Endpoints:       tsEndpoints,
			TLSFingerprint:  fp,
			Source:          "tailscale",
			RegistryManaged: true,
			UpdatedAt:       nowRFC,
		}
		nc := kongproto.NodeCardFromHostRecord(rec)
		rec.Card = &nc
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

func (hs *hostStore) applyTailscaleBootstrap(hostID, token string, card kongproto.NodeCard) (bool, kongproto.HostsListOutput) {
	hid := strings.TrimSpace(hostID)
	tok := strings.TrimSpace(token)
	norm := card.Normalized()
	if hid == "" || tok == "" {
		return false, kongproto.HostsListOutput{}
	}
	if norm.HostID == "" {
		norm.HostID = hid
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	records, err := hs.loadRecordsLocked()
	if err != nil {
		return false, kongproto.HostsListOutput{}
	}
	idx := -1
	for i, r := range records {
		if strings.EqualFold(strings.TrimSpace(r.HostID), hid) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, kongproto.HostsListOutput{}
	}
	rec := records[idx]
	if !strings.EqualFold(strings.TrimSpace(rec.Source), "tailscale") {
		return false, kongproto.HostsListOutput{}
	}
	rec.Token = tok
	rec.AuthFailed = false
	rec.AuthError = ""
	rec.Card = &norm
	if norm.TLSFP != "" {
		rec.TLSFingerprint = norm.TLSFP
	}
	if norm.Channels.P2P.RelayURL != "" {
		rec.IrohRelayURL = norm.Channels.P2P.RelayURL
	}
	rec.IrohDirectAddrs = norm.Channels.P2P.DirectAddrs
	if eps := norm.AllEndpoints(); len(eps) > 0 {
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
	for _, prefix := range []string{"unix://", "tcp://", "ws://", "wss://", "http://", "https://", "p2p://", "relay://", "ssh://"} {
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
	P2PPolicy       kongproto.HostP2PPolicy
}

func dialInputFromHostRecord(rec kongproto.HostRecord) meshconn.HostDialInput {
	card := kongproto.NodeCardFromHostRecord(rec)
	return meshconn.HostDialInput{
		Card:         card,
		RawEndpoints: slices.Clone(rec.Endpoints),
		SSHEndpoint:  sshEndpointFromRecord(rec),
		RelaySecret:  strings.TrimSpace(rec.RelayURL),
		AllowSSH:     true,
		RoutePolicy:  rec.RoutePolicy,
		P2PPolicy:    rec.P2PPolicy,
	}
}

// ResolveHostCandidates resolves a CLI `-S <label|host_id|endpoint>` or `KONG_SERVER` selector
// into an ordered list of candidate endpoints respecting RoutePolicy so CLI commands match
// PeerHub's channel selection and fallback behavior.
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
	allReadySnap := meshconn.LocalNetSnapshot{HasAnyNetwork: true, HasLAN: true, TailscaleReady: true}
	fixed := kongproto.NormalizeHostRoutePolicy(h.RoutePolicy).FixedChannel()
	p2pPolicy := kongproto.NormalizeHostP2PPolicy(h.P2PPolicy)
	var rawEndpoints []string
	switch {
	case fixed != "":
		plan := meshconn.BuildHostDialPlan(dialInputFromHostRecord(h), allReadySnap, "")
		for _, cand := range plan.Candidates {
			for _, ep := range cand.Endpoints {
				if trimmed := strings.TrimSpace(ep); trimmed != "" {
					rawEndpoints = append(rawEndpoints, trimmed)
				}
			}
		}
		if len(rawEndpoints) == 0 {
			return nil, fmt.Errorf("host %q has no usable endpoint for fixed route %q", h.Label, fixed)
		}
	case len(h.TransportSelections) == 1 && h.TransportSelections[0] == "p2p":
		for _, candidate := range h.Endpoints {
			if _, _, ok := kongproto.ParseP2PTarget(candidate); ok {
				rawEndpoints = append(rawEndpoints, strings.TrimSpace(candidate))
			}
		}
		if len(rawEndpoints) == 0 && strings.TrimSpace(h.HostID) != "" {
			rawEndpoints = append(rawEndpoints, kongproto.FormatP2PEndpoint(h.HostID))
		}
	default:
		rawEndpoints = kongproto.SortEndpointsByPreference(h.Endpoints)
		if len(rawEndpoints) == 0 {
			plan := meshconn.BuildHostDialPlan(dialInputFromHostRecord(h), allReadySnap, "")
			for _, cand := range plan.Candidates {
				for _, ep := range cand.Endpoints {
					if trimmed := strings.TrimSpace(ep); trimmed != "" {
						rawEndpoints = append(rawEndpoints, trimmed)
					}
				}
			}
		}
	}
	if len(rawEndpoints) == 0 {
		return nil, fmt.Errorf("host %q has no configured endpoints", h.Label)
	}
	fp, _ := kongproto.NormalizeTLSFingerprint(h.TLSFingerprint)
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
			P2PPolicy:       p2pPolicy,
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
