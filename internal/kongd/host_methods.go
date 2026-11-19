//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

func canMutateHosts(p Principal) bool {
	return sameUserManagement(p) || p.Kind == "tailscale_owner" || p.Transport == "internal"
}

func (s *Server) broadcastHostsChanged(listOut HostsListOutput) {
	publicList := HostsListOutput{
		Hosts:       redactHostsForCaller(listOut.Hosts, false),
		Hash:        listOut.Hash,
		Diagnostics: listOut.Diagnostics,
	}
	s.mu.Lock()
	s.broadcastAllLocked("hosts_changed", publicList)
	s.mu.Unlock()
}

func (s *Server) registerHostMethods() {
	s.RegisterMethod("hosts.list", "List configured remote Kong hosts from the overlay directory.", false, func(_ context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
		out, err := s.hosts.list(sameUserManagement(p))
		if err != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		if out.Hosts == nil {
			out.Hosts = []HostRecord{}
		}
		return out, nil
	})

	s.RegisterMethod("hosts.put", "Add or update a remote host record in the overlay directory.", true, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canMutateHosts(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Modifying the host directory requires local or owner privileges.")
		}
		var wrapper HostsPutInput
		var record HostRecord
		if err := json.Unmarshal(payload, &wrapper); err == nil && (wrapper.Host.Label != "" || len(wrapper.Host.Endpoints) > 0) {
			record = wrapper.Host
		} else if err := json.Unmarshal(payload, &record); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid host record payload")
		}
		saved, listOut, changed, err := s.hosts.put(record, sameUserManagement(p))
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if changed {
			s.broadcastHostsChanged(listOut)
		}
		return HostsPutOutput{
			Host:  saved,
			Hosts: listOut.Hosts,
			Hash:  listOut.Hash,
		}, nil
	})

	s.RegisterMethod("hosts.remove", "Remove a remote host record (or tombstone a declarative entry).", true, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canMutateHosts(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Modifying the host directory requires local or owner privileges.")
		}
		var in HostsRemoveInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid hosts.remove payload")
		}
		removed, listOut, changed, err := s.hosts.remove(in.ID, in.Label, sameUserManagement(p))
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if changed {
			s.broadcastHostsChanged(listOut)
		}
		return HostsRemoveOutput{
			Removed: removed,
			Hosts:   listOut.Hosts,
			Hash:    listOut.Hash,
		}, nil
	})

	s.RegisterMethod("hosts.pair", "Exchange a v2 pairing code or 6-digit LAN PIN and save the remote host record.", true, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canMutateHosts(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Pairing a host requires local or owner privileges.")
		}
		var in HostsPairInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid hosts.pair payload")
		}
		s.mu.Lock()
		defaultLabel := s.currentHostLabelLocked()
		s.mu.Unlock()

		rec, err := executeHostsPairInput(ctx, in, defaultLabel)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		saved, listOut, changed, err := s.hosts.put(rec, sameUserManagement(p))
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if changed {
			s.broadcastHostsChanged(listOut)
		}
		return HostsPutOutput{
			Host:  saved,
			Hosts: listOut.Hosts,
			Hash:  listOut.Hash,
		}, nil
	})

	s.RegisterMethod("hosts.discover", "Discover reachable Kong servers on the local network and same-account Tailscale tailnet.", false, func(ctx context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
		if !canMutateHosts(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Discovering hosts requires local or owner privileges.")
		}
		scanCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		defer cancel()

		var (
			wg      sync.WaitGroup
			lanList []DiscoveredHost
			tsList  []DiscoveredHost
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			list, _ := DiscoverLANHosts(scanCtx, s.cfg.MDNSDiscoverAddr)
			lanList = list
		}()
		go func() {
			defer wg.Done()
			if s.tailnet != nil {
				list, _ := s.tailnet.DiscoverPeers(scanCtx)
				tsList = list
			}
		}()
		wg.Wait()

		var saved []HostRecord
		if listed, err := s.hosts.list(sameUserManagement(p)); err == nil {
			saved = listed.Hosts
		}
		hosts := mergeAndFilterDiscoveredHosts(s.hostID, saved, tsList, lanList)
		if hosts == nil {
			hosts = []DiscoveredHost{}
		}
		return HostsDiscoverOutput{Hosts: hosts}, nil
	})
}
