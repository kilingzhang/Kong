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

	Version            = "0.2.20"
	ServerBundleID     = "app.kong.server"
	ServerDevBundleID  = "app.kong.server.dev"
	ControlProtocol    = "kong.control.v1"
	MinAPIRevision     = 0
	CurrentAPIRevision = 1
	MaxMessageBytes    = 1 << 20 // 1 MiB
	MaxEventBacklog    = 8 << 20 // 8 MiB
)
