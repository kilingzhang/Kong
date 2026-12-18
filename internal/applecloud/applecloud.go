// Package applecloud provides Apple CloudKit KongMeshZone single-table NodeCard
// synchronization and NWPathMonitor local network snapshots on macOS and iOS.
package applecloud

import (
	"context"
	"iter"
	"time"
)

const HostHeartbeatInterval = 5 * time.Minute

// AccountStatus reports whether the host build is provisioned for iCloud and whether
// the user is signed in to an Apple Account.
type AccountStatus struct {
	State              string // "available", "signed_out", "restricted", "not_provisioned", "temporarily_unavailable", "unsupported"
	ContainerID        string
	AccountScope       string
	LegacyAccountScope string
	Detail             string
}

// CloudNodeEntry is one row in the KongMesh CloudKit zone (recordName =
// HostID): a device's NodeCard JSON, which names its device key. Devices of
// the account add each other by these keys (docs/specs/devices.md 2.3).
type CloudNodeEntry struct {
	HostID       string
	NodeCardJSON string
	UpdatedAtMs  int64
}

// Service manages KongMeshZone single-table NodeCard sync and NWPathMonitor transitions.
//
//mygo:native
type Service interface {
	Status(ctx context.Context) (AccountStatus, error)
	DeviceName(ctx context.Context) (string, error)
	PutNodeCard(ctx context.Context, entry CloudNodeEntry) error
	DeleteNodeCard(ctx context.Context, hostID string) error
	FetchNodeCards(ctx context.Context, excludeHostID string, forceRefresh bool) ([]CloudNodeEntry, error)
	WatchNetwork(ctx context.Context) iter.Seq2[string, error]
}
