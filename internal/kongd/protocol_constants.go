package kongd

const (
	EnvStateDir   = "KONG_STATE_DIR"
	EnvSocketPath = "KONG_SERVER_SOCK"
	EnvServer     = "KONG_SERVER"
	EnvReadyPath  = "KONG_SERVER_READY_PATH"
	// EnvServerAppPath points the permission guide at the stable helper app,
	// the bundle macOS has seen in the privacy list.
	EnvServerAppPath = "KONG_SERVER_APP_PATH"
	EnvDetachMode    = "KONG_DETACH_MODE"
	EnvServerBin     = "KONG_SERVER_BIN"

	Version            = "0.2.29"
	ServerBundleID     = "app.kong.server"
	ServerDevBundleID  = "app.kong.server.dev"
	ControlProtocol    = "kong.control.v1"
	MinAPIRevision     = 0
	CurrentAPIRevision = 1
	MaxMessageBytes    = 1 << 20 // 1 MiB
	MaxEventBacklog    = 8 << 20 // 8 MiB

	// FeatureChunkedMessages enables transparent application-level chunking
	// (`type: "chunk"`) when an individual control response or event exceeds
	// MaxMessageBytes, keeping every WebSocket message strictly under 1 MiB.
	FeatureChunkedMessages = "chunked_messages"

	// FeatureAgentIndexDelta opts a control connection into incremental
	// `agent_index_delta` events instead of full `agent_index_changed` snapshots.
	FeatureAgentIndexDelta = "agent_index_delta"

	// MaxChunkedMessageBytes bounds a reassembled multi-chunk control message.
	MaxChunkedMessageBytes = 16 << 20 // 16 MiB
	// chunkRawSliceBytes is the raw JSON byte slice carried per chunk frame
	// (512 KiB raw -> ~684 KiB base64 JSON envelope, safely under 1 MiB).
	chunkRawSliceBytes = 512 << 10
	// maxConcurrentChunkAssemblies bounds in-flight partial chunk transfers.
	maxConcurrentChunkAssemblies = 16
)
