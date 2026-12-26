//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/kongproto"
	"strings"
	"sync"
	"time"
)

const (
	hostDiscoveryLANBudget = 1500 * time.Millisecond
	// hostDiscoveryTailscaleBudget is how long somebody waits for the answers
	// of the tailnet. A device there that has no Kong, or that may not be
	// called, never answers, so most searches last this long. It leaves time
	// for a first call that is lost once; the search in the background waits
	// longer.
	hostDiscoveryTailscaleBudget = 3 * time.Second
)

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
		Hosts:       cloneHostRecords(filterSelfHostRecords(listOut.Hosts, s.hostID)),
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
		out, err := s.transports.hosts.list()
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		out.Hosts = filterSelfHostRecords(out.Hosts, s.hostID)
		return out, nil
	})
	s.RegisterMethod("hosts.put", s.handleHostsPut)
	s.RegisterMethod("hosts.remove", s.handleHostsRemove)
	s.RegisterMethod("hosts.discover", s.handleHostsDiscover)
}

func (s *Server) saveHostRecordAndBroadcast(p kongproto.Principal, record kongproto.HostRecord) (kongproto.HostsPutOutput, *kongproto.APIError) {
	saved, listOut, changed, err := s.transports.hosts.put(record)
	if err != nil {
		return kongproto.HostsPutOutput{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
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
	if !isYourDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Only your devices can change the host directory.")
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
	out, apiErr := s.saveHostRecordAndBroadcast(p, record)
	if apiErr == nil {
		s.renameFromHostRecord(out.Host)
	}
	return out, apiErr
}

func (s *Server) handleHostsRemove(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !isYourDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Only your devices can change the host directory.")
	}
	var in kongproto.HostsRemoveInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid hosts.remove payload")
	}
	var removedICloudHostID string
	var removedICloudOnline bool
	if before, lErr := s.transports.hosts.list(); lErr == nil {
		id := strings.TrimSpace(in.ID)
		label := strings.TrimSpace(in.Label)
		for _, rec := range before.Hosts {
			if (id != "" && rec.ID == id) || (label != "" && strings.EqualFold(rec.Label, label)) {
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
	removed, listOut, changed, err := s.transports.hosts.remove(in.ID, in.Label)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	// A computer that is gone for good leaves its card in the iCloud zone;
	// removing its offline record clears that too.
	if removed && removedICloudHostID != "" && !removedICloudOnline {
		s.deleteICloudNodeCardAsync(removedICloudHostID)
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

func (s *Server) handleHostsDiscover(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	if !isYourDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Only your devices can discover hosts.")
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

	// Nearby is every Kong device found that is not one of the user's
	// devices, the ones the user removed included (docs/specs/devices.md
	// 3.1). A removed device the account still shows is offered back. A
	// device that was itself removed has no devices until it is added
	// again, so every device it finds is nearby (2.4).
	list := s.devicesList()
	selfRemoved := list.selfRemoved()
	mine := func(key string) bool { return !selfRemoved && list.listed(key) }
	var saved []kongproto.HostRecord
	var removed []kongproto.DiscoveredHost
	if listed, err := s.transports.hosts.list(); err == nil {
		for _, rec := range listed.Hosts {
			card := kongproto.NodeCardFromHostRecord(rec)
			key := card.DeviceKey()
			switch {
			case key == "" || mine(key):
				saved = append(saved, rec)
			case list.isVouched(key):
				source := "icloud"
				if strings.EqualFold(strings.TrimSpace(rec.Source), "tailscale") {
					source = "tailscale"
				}
				removed = append(removed, kongproto.DiscoveredHost{
					HostID:          rec.HostID,
					Label:           rec.Label,
					Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
					IrohEndpointID:  key,
					IrohRelayURLs:   card.Channels.P2P.RelayURLs,
					IrohDirectAddrs: card.Channels.P2P.DirectAddrs,
					Source:          source,
					Card:            &card,
				})
			}
		}
	}
	merged := kongproto.MergeAndFilterDiscoveredHosts(s.hostID, saved, tsList, lanList, removed)
	hosts := make([]kongproto.DiscoveredHost, 0, len(merged))
	for _, h := range merged {
		key := h.LinkCard().DeviceKey()
		if key != "" && mine(key) {
			continue
		}
		h.Vouched = key != "" && list.isVouched(key)
		hosts = append(hosts, h)
	}
	return kongproto.HostsDiscoverOutput{Hosts: hosts}, nil
}
