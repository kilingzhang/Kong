//go:build ios || android

package kongd

import (
	"context"
	"strings"
)

// ClientHostStore manages the connection records in the mobile app's private data directory.
type ClientHostStore struct {
	store            hostStore
	clientLabel      string
	MDNSDiscoverAddr string
}

func NewClientHostStore(stateDir, clientLabel string) *ClientHostStore {
	return &ClientHostStore{store: hostStore{stateDir: stateDir}, clientLabel: clientLabel}
}

func (s *ClientHostStore) ListHosts(context.Context) (HostsListOutput, error) {
	return s.store.list(true)
}

func (s *ClientHostStore) PutHost(ctx context.Context, record HostRecord) (HostsPutOutput, error) {
	if len(record.Endpoints) == 0 {
		return HostsPutOutput{}, ErrInvalidRemoteEndpoint
	}
	record.SSHAgent = ""
	for _, endpoint := range record.Endpoints {
		trimmed := strings.TrimSpace(endpoint)
		if trimmed == "" {
			continue
		}
		if err := ValidateRemoteEndpoint(trimmed); err != nil {
			return HostsPutOutput{}, err
		}
	}

	// Pass the raw record so hostStore.put can still match by ID or HostID and
	// preserve the existing label and source before normalizing.
	saved, listing, changed, err := s.store.put(record, true)
	return HostsPutOutput{Host: saved, Hosts: listing.Hosts, Hash: listing.Hash, Changed: changed}, err
}

func (s *ClientHostStore) ApplyRegistryHost(ctx context.Context, record HostRecord, supportsRelay bool) (HostsPutOutput, error) {
	saved, listing, changed, err := s.store.applyRegistry(record, supportsRelay, true)
	return HostsPutOutput{Host: saved, Hosts: listing.Hosts, Hash: listing.Hash, Changed: changed}, err
}

func (s *ClientHostStore) PairHost(ctx context.Context, in HostsPairInput) (HostsPutOutput, error) {
	rec, err := executeHostsPairInput(ctx, in, s.clientLabel)
	if err != nil {
		return HostsPutOutput{}, err
	}
	saved, listing, changed, err := s.store.put(rec, true)
	return HostsPutOutput{Host: saved, Hosts: listing.Hosts, Hash: listing.Hash, Changed: changed}, err
}

func (s *ClientHostStore) RemoveHost(_ context.Context, id, label string) (HostsRemoveOutput, error) {
	removed, listing, _, err := s.store.remove(id, label, true)
	return HostsRemoveOutput{Removed: removed, Hosts: listing.Hosts, Hash: listing.Hash}, err
}

func (s *ClientHostStore) DiscoverHosts(ctx context.Context) (HostsDiscoverOutput, error) {
	lanCtx, cancel := context.WithTimeout(ctx, defaultMDNSScan)
	defer cancel()
	lanList, err := DiscoverLANHosts(lanCtx, s.MDNSDiscoverAddr)
	if err != nil {
		return HostsDiscoverOutput{Hosts: []DiscoveredHost{}}, err
	}
	var saved []HostRecord
	if listed, lErr := s.store.list(true); lErr == nil {
		saved = listed.Hosts
	}
	hosts := mergeAndFilterDiscoveredHosts("", saved, lanList)
	if hosts == nil {
		hosts = []DiscoveredHost{}
	}
	return HostsDiscoverOutput{Hosts: hosts}, nil
}
