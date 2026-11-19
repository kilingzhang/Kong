// Package applecloud provides Apple iCloud (CloudKit + Keychain) mesh sync
// and OS network path monitoring for Kong.
package applecloud

import (
	"context"
	"iter"
)

// AccountStatus reports whether the host build is provisioned for iCloud and whether
// the user is signed in to an Apple Account.
type AccountStatus struct {
	State       string // "available", "signed_out", "restricted", "not_provisioned", "unsupported"
	ContainerID string
	Detail      string
}

// CloudHostCard mirrors a Kong host's public coordinates and pinned TLS fingerprint.
type CloudHostCard struct {
	HostID         string
	Label          string
	Endpoints      []string
	TLSFingerprint string
	SSHAgent       string
	Platform       string
	UpdatedAtUnix  int64
}

// CloudPeerHost pairs a synced CloudHostCard with its Keychain-synced bearer secret.
type CloudPeerHost struct {
	Card  CloudHostCard
	Token string
}

// Service manages iCloud Private CloudKit host sync, iCloud Keychain secret sync,
// and Network.NWPathMonitor interface transitions on macOS and iOS.
//
//mygo:native
type Service interface {
	Status(ctx context.Context) (AccountStatus, error)
	PushSelfHost(ctx context.Context, card CloudHostCard, token string) error
	FetchPeerHosts(ctx context.Context) ([]CloudPeerHost, error)
	SaveSharedTailscaleKey(ctx context.Context, authKey string) error
	LoadSharedTailscaleKey(ctx context.Context) (string, error)
	WatchNetwork(ctx context.Context) iter.Seq2[string, error]
}
