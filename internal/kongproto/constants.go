// Package kongproto defines the zero-dependency wire protocol constants,
// error codes, permission tiers, WebSocket close codes, and JSON control frames
// shared across Kong desktop clients, mobile clients, CLI tools, and kongd.
package kongproto

import ()

const (
	ControlProtocol         = "kong.control.v1"
	TerminalDataSubprotocol = "kong.terminal.v1"

	MinAPIRevision     = 2
	CurrentAPIRevision = 2
	MaxMessageBytes    = 1 << 20 // 1 MiB
	MaxEventBacklog    = 8 << 20 // 8 MiB

	// FeatureChunkedMessages enables transparent application-level chunking
	// (`type: "chunk"`) when an individual control response or event exceeds
	// MaxMessageBytes, keeping every WebSocket message strictly under 1 MiB.
	FeatureChunkedMessages = "chunked_messages"

	// FeatureAgentIndexDelta opts a control connection into incremental
	// `agent_index_delta` events instead of full `agent_index_changed` snapshots.
	FeatureAgentIndexDelta = "agent_index_delta"

	// FeatureOmitMutationIndex indicates the client handles mutation RPC
	// responses that omit the redundant full `"index"` snapshot and relies on
	// ordered `agent_index_delta` events instead.
	FeatureOmitMutationIndex = "omit_mutation_index"

	// FeatureMeshRouting advertises cross-node request routing (`node_id`),
	// delegated principal checks, and aggregated mesh views over one gateway link.
	FeatureMeshRouting = "mesh_routing_v1"

	// FeatureP2PBidirectional advertises that a mesh peer dialed this Iroh QUIC
	// connection from its persistent listening endpoint and is actively accepting
	// reverse control/data streams on the same QUIC connection.
	FeatureP2PBidirectional = "p2p_bidirectional"

	// MaxChunkedMessageBytes bounds a reassembled multi-chunk control message.
	MaxChunkedMessageBytes = 16 << 20 // 16 MiB
	// ChunkRawSliceBytes is the raw JSON byte slice carried per chunk frame
	// (512 KiB raw -> ~684 KiB base64 JSON envelope, safely under 1 MiB).
	ChunkRawSliceBytes = 512 << 10
	// MaxConcurrentChunkAssemblies bounds in-flight partial chunk transfers.
	MaxConcurrentChunkAssemblies = 16
)

// Error codes aligned with the control API specification.
const (
	ErrCodeBadRequest        = "bad_request"
	ErrCodeNotFound          = "not_found"
	ErrCodeMethodNotFound    = "method_not_found"
	ErrCodeConflict          = "conflict"
	ErrCodeNotSupported      = "not_supported"
	ErrCodeRefused           = "refused"
	ErrCodeClientUnavailable = "client_unavailable"
	ErrCodeTooLarge          = "too_large"
	ErrCodeRevisionTooLow    = "revision_too_low"
	ErrCodeTimeout           = "timeout"
	ErrCodeInternal          = "internal"
	ErrCodeTranslationFailed = "translation_failed"
	ErrCodeNoMatchingDevice  = "no_matching_device"
)

// PrincipalTier classifies post-admission business permissions into strictly two tiers.
type PrincipalTier string

const (
	PrincipalLocal    PrincipalTier = "local"
	PrincipalExternal PrincipalTier = "external"

	PrincipalKindLocal    = "local"
	PrincipalKindExternal = "external"
)

// Admission kinds reported on ListenerInfo and Principal.
const (
	AdmissionPeerCredentials = "peer_credentials"
	AdmissionTailscale       = "tailscale"
	AdmissionPairedBearer    = "paired_bearer"
	AdmissionAnonymous       = "anonymous"
)

// WebSocket status codes aligned with Kong's control & data connection specification.
const (
	WSCloseNormal          uint16 = 1000
	WSCloseGoingAway       uint16 = 1001
	WSCloseProtocolError   uint16 = 1002
	WSCloseUnsupportedData uint16 = 1003
	WSCloseInvalidUTF8     uint16 = 1007
	WSClosePolicyViolation uint16 = 1008
	WSCloseMessageTooBig   uint16 = 1009
	WSCloseInternalError   uint16 = 1011
	WSCloseTryAgainLater   uint16 = 1013
	WSCloseBlockClosed     uint16 = 4000
)

// Process environment variables, version, bundle identifiers, and shared wire defaults.
const (
	EnvStateDir      = "KONG_STATE_DIR"
	EnvSocketPath    = "KONG_SERVER_SOCK"
	EnvServer        = "KONG_SERVER"
	EnvReadyPath     = "KONG_SERVER_READY_PATH"
	EnvServerAppPath = "KONG_SERVER_APP_PATH"
	EnvDetachMode    = "KONG_DETACH_MODE"
	EnvServerBin     = "KONG_SERVER_BIN"

	Version           = "0.2.46-beta.1"
	ServerBundleID    = "app.kong.server"
	ServerDevBundleID = "app.kong.server.dev"

	IrohDgramMagic      = byte('K')
	IrohDgramKindRTP    = byte(1)
	IrohDgramKindRTCP   = byte(2)
	IrohDgramKindInput  = byte(3)
	IrohDgramKindFEC    = byte(4)
	IrohDgramKindAudio  = byte(5)
	IrohDgramHeaderSize = 6

	DefaultAutoArchiveSettledAfter = "3d"
	DefaultTranslateBaseURL        = "http://127.0.0.1:3425/v1"

	ServerErrScopeServer    = "server"
	ServerErrScopeTailscale = "tailscale"
	ServerErrScopeClient    = "client"
)
