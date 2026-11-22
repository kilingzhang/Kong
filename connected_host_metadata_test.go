package main

import (
	"slices"
	"strings"
	"testing"

	"kong/internal/kongd"
)

func TestMergeConnectedHostMetadataKeepsUserOwnedFields(t *testing.T) {
	rec := kongd.HostRecord{
		ID:        "host:game",
		Label:     "game",
		HostID:    "peer-game",
		Endpoints: []string{"https://10.0.0.231:8421"},
		Token:     "tok",
		Source:    "icloud",
		Disabled:  true,
	}
	st := kongd.ServerStatus{
		HostID: "peer-game",
		Network: kongd.NetworkStatus{
			TLSFingerprint: "sha256:" + strings.Repeat("ab", 32),
			LANAddresses:   []string{"https://192.168.4.9:8421"},
		},
	}

	updated, changed := mergeConnectedHostMetadata(rec, st)
	if !changed {
		t.Fatal("expected learned fingerprint and LAN route to require a write")
	}
	if updated.Label != "" || updated.Source != "" {
		t.Fatalf("background metadata must not carry a label or source: %+v", updated)
	}
	if updated.ID != rec.ID || updated.HostID != rec.HostID {
		t.Fatalf("unexpected identity fields: %+v", updated)
	}
	if !updated.Disabled {
		t.Fatal("metadata merge dropped the disabled state")
	}
	if updated.TLSFingerprint != st.Network.TLSFingerprint {
		t.Fatalf("expected learned fingerprint, got %q", updated.TLSFingerprint)
	}
	wantEPs := []string{"https://192.168.4.9:8421", "https://10.0.0.231:8421"}
	if !slices.Equal(updated.Endpoints, wantEPs) {
		t.Fatalf("unexpected endpoints: %+v", updated.Endpoints)
	}
}

func TestMergeConnectedHostMetadataSkipsNoOpWrites(t *testing.T) {
	rec := kongd.HostRecord{
		ID:             "host:game",
		Label:          "game",
		HostID:         "peer-game",
		Endpoints:      []string{"https://192.168.4.9:8421", "https://10.0.0.231:8421"},
		TLSFingerprint: "sha256:" + strings.Repeat("ab", 32),
		Token:          "tok",
		Source:         "icloud",
	}
	st := kongd.ServerStatus{
		HostID: "peer-game",
		Network: kongd.NetworkStatus{
			TLSFingerprint: rec.TLSFingerprint,
			LANAddresses:   []string{"https://192.168.4.9:8421"},
		},
	}
	if _, changed := mergeConnectedHostMetadata(rec, st); changed {
		t.Fatal("expected no write when learned metadata is already stored")
	}
}
