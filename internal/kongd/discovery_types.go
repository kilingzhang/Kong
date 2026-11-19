package kongd

import (
	"slices"
	"sort"
	"strings"
)

// DiscoveredHost describes a reachable Kong server discovered via Tailscale or LAN mDNS.
type DiscoveredHost struct {
	HostID          string   `json:"host_id,omitempty"`
	Label           string   `json:"label"`
	Endpoints       []string `json:"endpoints"`
	TLSFingerprint  string   `json:"tls_fingerprint,omitempty"`
	Source          string   `json:"source"` // "tailscale" | "lan"
	RequiresPairing bool     `json:"requires_pairing"`
}

// HostsDiscoverOutput returns discovered hosts not yet saved on this client.
type HostsDiscoverOutput struct {
	Hosts []DiscoveredHost `json:"hosts"`
}

func mergeAndFilterDiscoveredHosts(selfHostID string, saved []HostRecord, lists ...[]DiscoveredHost) []DiscoveredHost {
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
		for _, d := range list {
			if d.HostID != "" {
				if _, skip := savedIDs[d.HostID]; skip {
					continue
				}
			}
			alreadySaved := false
			for _, ep := range d.Endpoints {
				norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(ep), "/"))
				if _, ok := savedEPs[norm]; ok {
					alreadySaved = true
					break
				}
			}
			if alreadySaved || len(d.Endpoints) == 0 {
				continue
			}

			key := d.HostID
			if key == "" {
				key = strings.ToLower(strings.TrimRight(d.Endpoints[0], "/"))
			}
			existing, ok := byKey[key]
			if !ok {
				cp := d
				cp.Endpoints = slices.Clone(d.Endpoints)
				byKey[key] = &cp
				continue
			}
			// Prefer Tailscale no-pairing metadata while combining LAN endpoints ahead of Tailscale.
			if existing.Source != "tailscale" && d.Source == "tailscale" {
				existing.Source = "tailscale"
				existing.RequiresPairing = d.RequiresPairing
			}
			if existing.Label == "" && d.Label != "" {
				existing.Label = d.Label
			}
			if existing.TLSFingerprint == "" && d.TLSFingerprint != "" {
				existing.TLSFingerprint = d.TLSFingerprint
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
				dedup = appendUniqueString(dedup, ep)
			}
			existing.Endpoints = dedup
		}
	}

	out := make([]DiscoveredHost, 0, len(byKey))
	for _, item := range byKey {
		out = append(out, *item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RequiresPairing != out[j].RequiresPairing {
			return !out[i].RequiresPairing
		}
		if out[i].Label != out[j].Label {
			return out[i].Label < out[j].Label
		}
		return out[i].HostID < out[j].HostID
	})
	return out
}
