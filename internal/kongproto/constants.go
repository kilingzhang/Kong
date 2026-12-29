// Package kongproto defines the zero-dependency wire protocol constants,
// error codes, permission tiers, WebSocket close codes, and session wire types
// shared across Kong desktop clients, mobile clients, CLI tools, and kongd.
package kongproto

import ()

const (
	TerminalDataSubprotocol = "kong.terminal.v1"

	// MaxMessageBytes bounds one message on a WebSocket data stream.
	MaxMessageBytes = 1 << 20 // 1 MiB

	// FeatureAgentIndexDelta opts a client into incremental
	// `agent_index_delta` events instead of full `agent_index_changed` snapshots.
	FeatureAgentIndexDelta = "agent_index_delta"

	// FeatureOmitMutationIndex indicates the client handles mutation RPC
	// responses that omit the redundant full `"index"` snapshot and relies on
	// ordered `agent_index_delta` events instead.
	FeatureOmitMutationIndex = "omit_mutation_index"

	// FeatureMeshRouting advertises cross-node request routing (`node_id`),
	// delegated principal checks, and aggregated mesh views over one gateway link.
	FeatureMeshRouting = "mesh_routing_v1"

	// FeatureChatHome is on the card of a computer that keeps the chats of its
	// agents, also those in another computer's project (docs/specs/chat-home.md).
	FeatureChatHome = "chat_home"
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
	ErrCodeTimeout           = "timeout"
	ErrCodeInternal          = "internal"
	ErrCodeTranslationFailed = "translation_failed"
	ErrCodeNoMatchingDevice  = "no_matching_device"
	ErrCodeMountUnavailable  = "mount_unavailable"
	// ErrCodeFilesOffline answers a message to a chat whose project is on
	// another computer, Device, while that one is offline.
	ErrCodeFilesOffline = "files_offline"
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
	// AdmissionDevice is one of the user's devices, admitted by its device
	// key (docs/specs/devices.md).
	AdmissionDevice    = "device"
	AdmissionAnonymous = "anonymous"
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
	// EnvFSKitAppexPath names the KongFSKitExtension.appex inside the owner
	// Kong.app. The staged Kong Server helper runs from the state directory, so
	// it cannot find the extension by walking up from its own executable.
	EnvFSKitAppexPath = "KONG_FSKIT_APPEX_PATH"
	// EnvWinFspMSIPath names the WinFsp installer Kong ships in <install
	// dir>\drivers\winfsp for the same reason: the staged helper does not run
	// from the install directory.
	EnvWinFspMSIPath = "KONG_WINFSP_MSI_PATH"
	// EnvAppExecutable names the executable of the Kong app that owns the
	// server. The server's preview_ui tool starts it headless to draw a
	// kong-ui block; the staged helper could not find it beside itself.
	EnvAppExecutable = "KONG_APP_EXECUTABLE"
	EnvDetachMode    = "KONG_DETACH_MODE"
	EnvServerBin     = "KONG_SERVER_BIN"

	Version           = "0.2.69-beta.10"
	ServerBundleID    = "app.kong.server"
	ServerDevBundleID = "app.kong.server.dev"

	IrohDgramMagic      = byte('K')
	IrohDgramKindRTP    = byte(1)
	IrohDgramKindRTCP   = byte(2)
	IrohDgramKindInput  = byte(3)
	IrohDgramKindAudio  = byte(5)
	IrohDgramKindParity = byte(6) // 4 was the parity of versions up to 0.2.69-beta.6
	IrohDgramHeaderSize = 6

	DefaultAutoArchiveSettledAfter = "3d"
	DefaultTranslateBaseURL        = "http://127.0.0.1:3425/v1"

	ServerErrScopeServer    = "server"
	ServerErrScopeTailscale = "tailscale"
	ServerErrScopeClient    = "client"
)
