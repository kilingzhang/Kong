package kongrpc

import "kong/internal/kongproto"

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

	Version            = "0.2.41"
	ServerBundleID     = "app.kong.server"
	ServerDevBundleID  = "app.kong.server.dev"
	ControlProtocol    = kongproto.ControlProtocol
	MinAPIRevision     = kongproto.MinAPIRevision
	CurrentAPIRevision = kongproto.CurrentAPIRevision
	MaxMessageBytes    = kongproto.MaxMessageBytes
	MaxEventBacklog    = kongproto.MaxEventBacklog

	FeatureChunkedMessages   = kongproto.FeatureChunkedMessages
	FeatureAgentIndexDelta   = kongproto.FeatureAgentIndexDelta
	FeatureOmitMutationIndex = kongproto.FeatureOmitMutationIndex
	FeatureMeshRouting       = kongproto.FeatureMeshRouting
	FeatureP2PBidirectional  = kongproto.FeatureP2PBidirectional

	MaxChunkedMessageBytes       = kongproto.MaxChunkedMessageBytes
	chunkRawSliceBytes           = kongproto.ChunkRawSliceBytes
	maxConcurrentChunkAssemblies = kongproto.MaxConcurrentChunkAssemblies
)
