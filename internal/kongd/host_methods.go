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
	s.RegisterMethod("hosts.list", "List configured remote Kong hosts from the overlay directory.", false, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		out, err := s.transports.hosts.list(sameUserManagement(p))
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		out.Hosts = filterSelfHostRecords(out.Hosts, s.hostID)
		return out, nil
	})

	s.RegisterMethod("hosts.put", "Add or update a remote host record in the overlay directory.", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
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
		saved, listOut, changed, err := s.transports.hosts.put(record, sameUserManagement(p))
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
	})

	s.RegisterMethod("hosts.remove", "Remove a remote host record (or tombstone a declarative entry).", true, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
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
	})

	s.RegisterMethod("hosts.pair", "Exchange a v2 pairing code or 6-digit LAN PIN and save the remote host record.", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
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

		rec, err := kongrpc.ExecuteHostsPairInput(ctx, in, defaultLabel)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if hid := strings.TrimSpace(rec.HostID); hid != "" && s.hostID != "" && strings.EqualFold(hid, strings.TrimSpace(s.hostID)) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "cannot pair the local server with itself")
		}
		saved, listOut, changed, err := s.transports.hosts.put(rec, sameUserManagement(p))
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
	})

	s.RegisterMethod("hosts.discover", "Discover reachable Kong servers on the local network and same-account Tailscale tailnet.", false, func(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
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
	})
}
