package kongproto

import (
	"slices"
	"sort"
	"strings"
)

// DiscoveredHost describes a reachable Kong server discovered via iCloud,
// Tailscale, or LAN mDNS.
type DiscoveredHost struct {
	HostID          string   `json:"host_id,omitempty"`
	Label           string   `json:"label"`
	Endpoints       []string `json:"endpoints"`
	TLSFingerprint  string   `json:"tls_fingerprint,omitempty"`
	IrohEndpointID  string   `json:"iroh_endpoint_id,omitempty"`
	IrohRelayURL    string   `json:"iroh_relay_url,omitempty"`
	IrohDirectAddrs []string `json:"iroh_direct_addrs,omitempty"`
	Source          string   `json:"source"` // "icloud" | "tailscale" | "lan"
	RequiresPairing bool     `json:"requires_pairing"`
	Token           string   `json:"-"`
	RecordID        string   `json:"-"`
	RelayURL        string   `json:"-"`
}

// HostsDiscoverOutput returns discovered hosts not yet saved on this client.
type HostsDiscoverOutput struct {
	Hosts []DiscoveredHost `json:"hosts"`
}

func discoverySourcePriority(source string) int {
	switch NormalizeDiscoverySource(source) {
	case "icloud":
		return 3
	case "tailscale":
		return 2
	case "lan":
		return 1
	default:
		return 0
	}
}

func NormalizeDiscoverySource(source string) string {
	return strings.ToLower(strings.TrimSpace(source))
}

func normalizeDiscoveredHost(host DiscoveredHost) DiscoveredHost {
	host.Source = NormalizeDiscoverySource(host.Source)
	host.Endpoints = slices.Clone(host.Endpoints)
	host.IrohEndpointID = strings.ToLower(strings.TrimSpace(host.IrohEndpointID))
	host.IrohRelayURL = strings.TrimSpace(host.IrohRelayURL)
	host.IrohDirectAddrs = UniqueTrimmedStrings(host.IrohDirectAddrs)
	token := strings.TrimSpace(host.Token)
	recordID := strings.TrimSpace(host.RecordID)
	relayURL := strings.TrimSpace(host.RelayURL)
	host.Token = ""
	host.RecordID = ""
	host.RelayURL = ""
	if host.Source != "icloud" || strings.TrimSpace(host.HostID) == "" {
		return host
	}
	if fp, ok := NormalizeTLSFingerprint(host.TLSFingerprint); !ok || fp == "" {
		host.TLSFingerprint = ""
		return host
	} else {
		host.TLSFingerprint = fp
	}
	host.Token = token
	host.RecordID = recordID
	host.RelayURL = relayURL
	return host
}

func MergeAndFilterDiscoveredHosts(selfHostID string, saved []HostRecord, lists ...[]DiscoveredHost) []DiscoveredHost {
	savedIDs := make(map[string]struct{}, len(saved)+1)
	if selfHostID != "" {
		savedIDs[selfHostID] = struct{}{}
	}
	savedEPs := make(map[string]struct{}, len(saved)*2)
	for _, rec := range saved {
		if rec.HostID != "" {
			savedIDs[rec.HostID] = struct{}{}
		}
		for _, ep := range rec.Endpoints {
			norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(ep), "/"))
			if norm != "" {
				savedEPs[norm] = struct{}{}
			}
		}
	}

	byKey := make(map[string]*DiscoveredHost)
	for _, list := range lists {
		for _, raw := range list {
			d := normalizeDiscoveredHost(raw)
			if d.HostID == "" && len(d.Endpoints) == 0 {
				continue
			}
			if d.HostID != "" {
				if _, skip := savedIDs[d.HostID]; skip {
					continue
				}
			}
			if d.HostID == "" {
				alreadySaved := false
				for _, ep := range d.Endpoints {
					norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(ep), "/"))
					if _, ok := savedEPs[norm]; ok {
						alreadySaved = true
						break
					}
				}
				if alreadySaved {
					continue
				}
			}

			key := d.HostID
			if key == "" {
				key = strings.ToLower(strings.TrimRight(d.Endpoints[0], "/"))
			}
			existing, ok := byKey[key]
			if !ok {
				byKey[key] = &d
				continue
			}
			// Keep the strongest identity metadata while combining LAN endpoints
			// ahead of network transports in the displayed endpoint list.
			existingPriority := discoverySourcePriority(existing.Source)
			incomingPriority := discoverySourcePriority(d.Source)
			if incomingPriority > existingPriority ||
				(incomingPriority == existingPriority && existing.RequiresPairing && !d.RequiresPairing) {
				existing.Source = d.Source
				existing.RequiresPairing = d.RequiresPairing
			}
			if incomingPriority > existingPriority ||
				(incomingPriority == existingPriority && d.Source == "icloud") {
				if strings.TrimSpace(d.Label) != "" {
					existing.Label = d.Label
				}
				existing.TLSFingerprint = d.TLSFingerprint
				if d.IrohRelayURL != "" {
					existing.IrohRelayURL = d.IrohRelayURL
				}
				if d.IrohEndpointID != "" {
					existing.IrohEndpointID = d.IrohEndpointID
				}
			} else {
				if existing.IrohRelayURL == "" && d.IrohRelayURL != "" {
					existing.IrohRelayURL = d.IrohRelayURL
				}
				if existing.IrohEndpointID == "" && d.IrohEndpointID != "" {
					existing.IrohEndpointID = d.IrohEndpointID
				}
			}
			for _, addr := range d.IrohDirectAddrs {
				existing.IrohDirectAddrs = AppendUniqueString(existing.IrohDirectAddrs, addr)
			}
			if d.Source == "icloud" && incomingPriority >= existingPriority {
				existing.Token = d.Token
				existing.RelayURL = d.RelayURL
				if d.RecordID != "" {
					existing.RecordID = d.RecordID
				}
			} else if incomingPriority > existingPriority {
				existing.Token = ""
				existing.RelayURL = ""
				existing.RecordID = ""
			}
			var combined []string
			if d.Source == "lan" {
				combined = append(combined, d.Endpoints...)
				combined = append(combined, existing.Endpoints...)
			} else {
				combined = append(combined, existing.Endpoints...)
				combined = append(combined, d.Endpoints...)
			}
			dedup := make([]string, 0, len(combined))
			for _, ep := range combined {
				dedup = AppendUniqueString(dedup, ep)
			}
			existing.Endpoints = dedup
		}
	}

	// Hosts without an ID are keyed by their first endpoint, so the merge key is
	// the final tie-break: without it, same-label hosts would come back in map
	// order and the list would reshuffle between identical calls.
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := byKey[keys[i]], byKey[keys[j]]
		if a.RequiresPairing != b.RequiresPairing {
			return !a.RequiresPairing
		}
		if a.Label != b.Label {
			return a.Label < b.Label
		}
		if a.HostID != b.HostID {
			return a.HostID < b.HostID
		}
		return keys[i] < keys[j]
	})
	out := make([]DiscoveredHost, 0, len(keys))
	for _, key := range keys {
		out = append(out, *byKey[key])
	}
	return out
}

// MergeDiscoveredHosts combines discovery sources while excluding this device
// and every host already imported into the local host store.
func MergeDiscoveredHosts(selfHostID string, saved []HostRecord, lists ...[]DiscoveredHost) []DiscoveredHost {
	return MergeAndFilterDiscoveredHosts(selfHostID, saved, lists...)
}
