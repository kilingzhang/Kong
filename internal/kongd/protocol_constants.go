package kongd

const (
	EnvStateDir   = "KONG_STATE_DIR"
	EnvSocketPath = "KONG_SERVER_SOCK"
	EnvServer     = "KONG_SERVER"
	EnvReadyPath  = "KONG_SERVER_READY_PATH"
	EnvDetachMode = "KONG_DETACH_MODE"
	EnvServerBin  = "KONG_SERVER_BIN"

	Version            = "0.2.9"
	ServerBundleID     = "app.kong.server"
	ControlProtocol    = "kong.control.v1"
	MinAPIRevision     = 0
	CurrentAPIRevision = 1
	MaxMessageBytes    = 1 << 20 // 1 MiB
	MaxEventBacklog    = 8 << 20 // 8 MiB
)
