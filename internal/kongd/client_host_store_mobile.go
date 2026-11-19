//go:build ios || android

package kongd

import (
	"context"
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
	normalized, err := normalizeHostRecord(record, "user")
	if err != nil {
		return HostsPutOutput{}, err
	}
	for _, endpoint := range normalized.Endpoints {
		if err := ValidateRemoteEndpoint(endpoint); err != nil {
			return HostsPutOutput{}, err
		}
	}

	saved, listing, _, err := s.store.put(normalized, true)
	return HostsPutOutput{Host: saved, Hosts: listing.Hosts, Hash: listing.Hash}, err
}

func (s *ClientHostStore) PairHost(ctx context.Context, in HostsPairInput) (HostsPutOutput, error) {
	rec, err := executeHostsPairInput(ctx, in, s.clientLabel)
	if err != nil {
		return HostsPutOutput{}, err
	}
	saved, listing, _, err := s.store.put(rec, true)
	return HostsPutOutput{Host: saved, Hosts: listing.Hosts, Hash: listing.Hash}, err
}

func (s *ClientHostStore) RemoveHost(_ context.Context, id, label string) (HostsRemoveOutput, error) {
	removed, listing, _, err := s.store.remove(id, label, true)
	return HostsRemoveOutput{Removed: removed, Hosts: listing.Hosts, Hash: listing.Hash}, err
}

func (s *ClientHostStore) DiscoverHosts(ctx context.Context) (HostsDiscoverOutput, error) {
	lanList, err := DiscoverLANHosts(ctx, s.MDNSDiscoverAddr)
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
