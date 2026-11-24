// Package applecloud provides Apple iCloud mesh sync and OS network path
// monitoring for Kong.
package applecloud

import (
	"context"
	"iter"
	"time"
)

// CurrentHostCardSchemaVersion identifies the current public host registration contract.
// Older registrations are ignored because their lease and capability set cannot be
// interpreted safely.
const CurrentHostCardSchemaVersion = 4

// AccountStatus reports whether the host build is provisioned for iCloud and whether
// the user is signed in to an Apple Account.
type AccountStatus struct {
	State       string // "available", "signed_out", "restricted", "not_provisioned", "temporarily_unavailable", "unsupported"
	ContainerID string
	// AccountScope is a one-way digest used to isolate cached credentials and
	// device keys when the user switches Apple Accounts.
	AccountScope string
	Detail       string
}

// CloudHostCard mirrors a Kong host's public coordinates and pinned TLS fingerprint.
type CloudHostCard struct {
	SchemaVersion      int
	HostID             string
	InstanceID         string
	Label              string
	Endpoints          []string
	TLSFingerprint     string
	DevicePublicKey    string
	SSHAgent           string
	Platform           string
	UpdatedAtUnix      int64
	LeaseExpiresAtUnix int64
	SupportsRelay      bool
	IrohRelayURL       string
	IrohDirectAddrs    []string
	CapabilitiesJSON   string
}

// CloudPeerHost pairs a synced CloudHostCard with connection secrets encrypted
// to this device's local iCloud mesh key.
type CloudPeerHost struct {
	Card                   CloudHostCard
	Token                  string
	RelayURL               string
	CredentialVersion      string
	CredentialIssuedAtUnix int64
}

// PeerCredential is the decrypted payload of a device-to-device HPKE credential grant.
type PeerCredential struct {
	Token                  string
	RelayURL               string
	CredentialVersion      string
	CredentialIssuedAtUnix int64
}

// CloudCredentialRequest describes a verified same-Apple-ID peer requesting
// an encrypted credential grant from this host.
type CloudCredentialRequest struct {
	RequesterHostID string
	RequesterLabel  string
	RequestedAtUnix int64
}

// CloudPeerGrantInput supplies a per-peer bearer token and optional relay URL
// to seal for one requesting peer.
type CloudPeerGrantInput struct {
	RequesterHostID string
	Token           string
	RelayURL        string
}

const (
	HostLeaseDuration     = 60 * time.Minute
	HostHeartbeatInterval = 15 * time.Minute
)

// Service manages unified iCloud Private CloudKit host sync, device-to-device
// encrypted Kong credentials, and Network.NWPathMonitor interface transitions
// on macOS and iOS.
//
//mygo:native
type Service interface {
	Status(ctx context.Context) (AccountStatus, error)
	DeviceName(ctx context.Context) (string, error)
	DevicePublicKey(ctx context.Context, hostID string) (string, error)
	PushSelfHost(ctx context.Context, card CloudHostCard) error
	PutSelfHostSecrets(ctx context.Context, hostID string, tlsFingerprint string, token string, relayURL string) error
	PendingPeerCredentialRequests(ctx context.Context, hostID string, tlsFingerprint string) ([]CloudCredentialRequest, error)
	VerifyPeerCredentialRequest(ctx context.Context, hostID string, tlsFingerprint string, requesterHostID string) (CloudCredentialRequest, error)
	SyncPeerCredentialGrants(ctx context.Context, hostID string, tlsFingerprint string, grants []CloudPeerGrantInput) error
	IssuePeerCredentialGrant(ctx context.Context, hostID string, tlsFingerprint string, token string, relayURL string, requesterHostID string) (string, error)
	OpenPeerCredentialGrant(ctx context.Context, hostID string, senderHostID string, senderPublicKey string, expectedTLSFingerprint string, grantJSON string) (PeerCredential, error)
	RequestPeerCredential(ctx context.Context, hostID string, targetHostID string, targetTLSFingerprint string, requesterLabel string) error
	RevokePeerCredentialRequest(ctx context.Context, hostID string, targetHostID string) error
	RemoveSelfHost(ctx context.Context, hostID string, instanceID string) error
	FetchPeerHosts(ctx context.Context, hostID string, requestedPeerIDs []string) ([]CloudPeerHost, error)
	PutPersonalRelaysJSON(ctx context.Context, payloadJSON string) error
	FetchPersonalRelaysJSON(ctx context.Context) (string, error)
	WatchNetwork(ctx context.Context) iter.Seq2[string, error]
}
