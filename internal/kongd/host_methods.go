//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"strings"
	"sync"
	"time"
)

const (
	hostDiscoveryLANBudget       = 1500 * time.Millisecond
	hostDiscoveryTailscaleBudget = 6500 * time.Millisecond
)

func canMutateHosts(p kongproto.Principal) bool {
	return canManageDevice(p)
}

func filterSelfHostRecords(records []kongproto.HostRecord, selfHostID string) []kongproto.HostRecord {
	selfID := strings.TrimSpace(selfHostID)
	if len(records) == 0 {
		return []kongproto.HostRecord{}
	}
	if selfID == "" {
		return records
	}
	filtered := make([]kongproto.HostRecord, 0, len(records))
	for _, r := range records {
		if hid := strings.TrimSpace(r.HostID); hid != "" && strings.EqualFold(hid, selfID) {
			continue
		}
		filtered = append(filtered, r)
	}
	return filtered
}

func (s *Server) broadcastHostsChanged(listOut kongproto.HostsListOutput) {
	publicList := kongproto.HostsListOutput{
		Hosts:       redactHostsForCaller(filterSelfHostRecords(listOut.Hosts, s.hostID), false),
		Hash:        listOut.Hash,
		Diagnostics: listOut.Diagnostics,
	}
	s.mu.Lock()
	s.broadcastAllLocked("hosts_changed", publicList)
	s.mu.Unlock()
	if s.transports.peerHub != nil {
		go s.transports.peerHub.Reconcile()
	}
}

func (s *Server) registerHostMethods() {
	s.RegisterMethod("hosts.list", func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		out, err := s.transports.hosts.list(sameUserManagement(p))
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		out.Hosts = filterSelfHostRecords(out.Hosts, s.hostID)
		return out, nil
	})
	s.RegisterMethod("hosts.put", s.handleHostsPut)
	s.RegisterMethod("hosts.remove", s.handleHostsRemove)
	s.RegisterMethod("hosts.pair", s.handleHostsPair)
	s.RegisterMethod("hosts.auto_pair", s.handleHostsAutoPair)
	s.RegisterMethod("hosts.discover", s.handleHostsDiscover)
}

func (s *Server) saveHostRecordAndBroadcast(p kongproto.Principal, record kongproto.HostRecord) (kongproto.HostsPutOutput, *kongproto.APIError) {
	saved, listOut, changed, err := s.transports.hosts.put(record, sameUserManagement(p))
	if err != nil {
		return kongproto.HostsPutOutput{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if saved.HostID != "" {
		s.clearTailscaleOptOut(saved.HostID)
		if s.clearICloudOptOut(saved.HostID) && peerSourceForHostRecord(saved) == "icloud" {
			s.wakeICloudMesh()
		}
	}
	if changed {
		s.broadcastHostsChanged(listOut)
	}
	return kongproto.HostsPutOutput{
		Host:    saved,
		Hosts:   filterSelfHostRecords(listOut.Hosts, s.hostID),
		Hash:    listOut.Hash,
		Changed: changed,
	}, nil
}

func (s *Server) handleHostsPut(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !canMutateHosts(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Modifying the host directory requires a local owner or paired device.")
	}
	var wrapper kongproto.HostsPutInput
	var record kongproto.HostRecord
	if err := json.Unmarshal(payload, &wrapper); err == nil && (wrapper.Host.Label != "" || len(wrapper.Host.Endpoints) > 0) {
		record = wrapper.Host
	} else if err := json.Unmarshal(payload, &record); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid host record payload")
	}
	if hid := strings.TrimSpace(record.HostID); hid != "" && s.hostID != "" && strings.EqualFold(hid, strings.TrimSpace(s.hostID)) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "cannot add the local server as a remote host")
	}
	return s.saveHostRecordAndBroadcast(p, record)
}

func (s *Server) handleHostsRemove(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !canMutateHosts(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Modifying the host directory requires a local owner or paired device.")
	}
	var in kongproto.HostsRemoveInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid hosts.remove payload")
	}
	var removedTailscaleHostID string
	var removedICloudHostID string
	var removedICloudOnline bool
	if before, lErr := s.transports.hosts.list(false); lErr == nil {
		id := strings.TrimSpace(in.ID)
		label := strings.TrimSpace(in.Label)
		for _, rec := range before.Hosts {
			if (id != "" && rec.ID == id) || (label != "" && strings.EqualFold(rec.Label, label)) {
				if strings.EqualFold(strings.TrimSpace(rec.Source), "tailscale") && strings.TrimSpace(rec.HostID) != "" {
					removedTailscaleHostID = strings.TrimSpace(rec.HostID)
				}
				if peerSourceForHostRecord(rec) == "icloud" && strings.TrimSpace(rec.HostID) != "" {
					removedICloudHostID = strings.TrimSpace(rec.HostID)
					if s.transports.peerHub != nil {
						_, okByID := s.transports.peerHub.PeerClient(rec.ID)
						_, okByHost := s.transports.peerHub.PeerClient(removedICloudHostID)
						removedICloudOnline = okByID || okByHost
					}
				}
				break
			}
		}
	}
	removed, listOut, changed, err := s.transports.hosts.remove(in.ID, in.Label, sameUserManagement(p))
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if removed && removedTailscaleHostID != "" {
		s.addTailscaleOptOut(removedTailscaleHostID)
	}
	if removed && removedICloudHostID != "" {
		s.addICloudOptOut(removedICloudHostID)
		if !removedICloudOnline {
			s.deleteICloudNodeCardAsync(removedICloudHostID)
		}
	}
	if changed {
		s.broadcastHostsChanged(listOut)
	}
	return kongproto.HostsRemoveOutput{
		Removed: removed,
		Hosts:   filterSelfHostRecords(listOut.Hosts, s.hostID),
		Hash:    listOut.Hash,
	}, nil
}

func (s *Server) handleHostsPair(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !canMutateHosts(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Pairing a host requires a local owner or paired device.")
	}
	var in kongproto.HostsPairInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid hosts.pair payload")
	}
	s.mu.Lock()
	defaultLabel := s.currentHostLabelLocked()
	s.mu.Unlock()

	rec, err := kongrpc.ExecuteHostsPairInput(ctx, in, defaultLabel, s.pairingLink)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if hid := strings.TrimSpace(rec.HostID); hid != "" && s.hostID != "" && strings.EqualFold(hid, strings.TrimSpace(s.hostID)) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "cannot pair the local server with itself")
	}
	return s.saveHostRecordAndBroadcast(p, rec)
}

func (s *Server) handleHostsAutoPair(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	// This computer asks for itself, with the credential it already holds on
	// the host. A paired device must ask the host on its own link, so it
	// cannot borrow this computer's credential for a host it was never paired
	// with.
	if !isPrincipalLocal(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Automatic pairing requires the local owner.")
	}
	var in kongproto.HostsAutoPairInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid hosts.auto_pair payload")
	}
	want := strings.TrimSpace(in.HostID)
	wantKey := ""
	if in.Card != nil {
		wantKey = in.Card.DeviceKey()
	}
	var rec kongproto.HostRecord
	if out, err := s.transports.hosts.list(true); err == nil {
		for _, candidate := range out.Hosts {
			key := kongproto.NodeCardFromHostRecord(candidate).DeviceKey()
			if (want != "" && (strings.EqualFold(candidate.HostID, want) || strings.EqualFold(candidate.ID, want))) ||
				(wantKey != "" && key != "" && strings.EqualFold(key, wantKey)) {
				rec = candidate
				break
			}
		}
	}
	if rec.Card == nil && in.Card != nil {
		rec.Card = in.Card
	}
	card := kongproto.NodeCardFromHostRecord(rec)
	if card.DeviceKey() == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "The host has no device key yet.")
	}
	if hid := strings.TrimSpace(rec.HostID); hid != "" && s.hostID != "" && strings.EqualFold(hid, strings.TrimSpace(s.hostID)) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "cannot pair the local server with itself")
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = strings.TrimSpace(p.Display)
	}
	if label == "" {
		s.mu.Lock()
		label = s.currentHostLabelLocked()
		s.mu.Unlock()
	}
	if strings.TrimSpace(rec.Token) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "This computer holds no credential for that host yet. Pair with it first.")
	}
	paired, err := kongrpc.AutoPairRemoteDesktop(ctx, card, label, rec.Token, in.Device, s.pairingLink)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	paired.ID = rec.ID
	if strings.TrimSpace(paired.Source) == "" {
		paired.Source = rec.Source
	}
	if paired.Source == "" {
		paired.Source = "paired"
	}
	if rec.RegistryManaged {
		paired.RegistryManaged = true
	}
	saved, apiErr := s.saveHostRecordAndBroadcast(p, paired)
	if apiErr != nil {
		return nil, apiErr
	}
	// The caller may be a paired phone whose host records are redacted. Return
	// the credential this request minted separately so it can use it.
	return kongproto.HostsAutoPairOutput{Host: saved.Host, Token: paired.Token}, nil
}

func (s *Server) handleHostsDiscover(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if !canMutateHosts(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Discovering hosts requires a local owner or paired device.")
	}
	lanCtx, cancelLAN := context.WithTimeout(ctx, hostDiscoveryLANBudget)
	defer cancelLAN()
	tailscaleCtx, cancelTailscale := context.WithTimeout(ctx, hostDiscoveryTailscaleBudget)
	defer cancelTailscale()

	var (
		wg      sync.WaitGroup
		lanList []kongproto.DiscoveredHost
		tsList  []kongproto.DiscoveredHost
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		list, _ := DiscoverLANHosts(lanCtx, s.cfg.MDNSDiscoverAddr)
		lanList = list
	}()
	go func() {
		defer wg.Done()
		if s.transports.tailnet != nil {
			list, _ := s.transports.tailnet.DiscoverPeers(tailscaleCtx)
			tsList = list
		}
	}()
	wg.Wait()

	var saved []kongproto.HostRecord
	if listed, err := s.transports.hosts.list(sameUserManagement(p)); err == nil {
		saved = listed.Hosts
	}
	hosts := kongproto.MergeAndFilterDiscoveredHosts(s.hostID, saved, tsList, lanList)
	if hosts == nil {
		hosts = []kongproto.DiscoveredHost{}
	}
	return kongproto.HostsDiscoverOutput{Hosts: hosts}, nil
}
