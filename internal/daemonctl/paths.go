//go:build !ios && !android

package daemonctl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"kong/internal/applecloud"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

// Config configures local Kong daemon discovery, launch, and listeners.
//
//archlint:allow ARCH-STATE public daemon startup configuration
type Config struct {
	StateDir                string
	SocketPath              string
	Endpoint                string
	ExtraListeners          []string
	DirectListenAddr        string
	IrohP2PEnabled          bool `json:"-"`
	IrohDisableDefaultRelay bool `json:"-"`
	IrohDisableDiscovery    bool `json:"-"`
	MDNSListenAddr          string
	MDNSDiscoverAddr        string
	WebSocketOriginPatterns []string
	TailscaledSocket        string
	AllowAnonymous          bool
	ExitEmpty               bool
	Executable              string
	// OwnerBundleID is the host application that owns the LaunchAgent. macOS
	// uses it to attribute local-network and other privacy decisions to that
	// app instead of the background helper process. Empty means "discover the
	// enclosing .app"; a helper that is not nested in an app has no owner.
	OwnerBundleID string
	DetachMode    string // "", "launchd", or "setsid"
	StageBin      bool
	// KeepAlive asks launchd to restart the daemon after an abnormal exit
	// (crash or kill), so the server self-heals even while the app is closed.
	// A deliberate `kong server stop` exits cleanly and boots the job out, so
	// only unintended deaths come back.
	KeepAlive      bool
	DisableMCPHTTP bool `json:"-"`
	// AppleCloudStatus supplies the current Apple Account status when the
	// daemon runs without its native registrar, such as isolated tests.
	AppleCloudStatus func(context.Context) (applecloud.AccountStatus, error) `json:"-"`
	// MachineSlot optionally overrides the derived per-machine installation slot
	// identifier used to prune superseded CloudKit records in tests.
	MachineSlot string `json:"-"`
	// ServerUI runs the hidden macOS event loop that owns the sharing
	// indicator and permission guides.
	ServerUI bool `json:"-"`
}

func ResolveConfig(cfg Config) (Config, error) {
	// Discovery env vars (set by a running kong for its children) may only
	// pick the endpoint when the caller did not request a specific state dir
	// and KONG_STATE_DIR does not point at a different isolated directory.
	// Otherwise any isolated test or embedded instance would silently attach to
	// the user's production server and write real projects/sessions into it.
	explicitStateDir := strings.TrimSpace(cfg.StateDir) != ""
	envStateDir := strings.TrimSpace(os.Getenv(kongproto.EnvStateDir))
	if !explicitStateDir {
		dir, err := pathfmt.DefaultStateDir()
		if err != nil {
			return cfg, err
		}
		cfg.StateDir = dir
	} else {
		cfg.StateDir = filepath.Clean(cfg.StateDir)
	}

	discoveredFromEnv := false
	if strings.TrimSpace(cfg.SocketPath) == "" {
		if !explicitStateDir {
			if envSock := strings.TrimSpace(os.Getenv(kongproto.EnvSocketPath)); envSock != "" {
				cleanSock := filepath.Clean(envSock)
				if envStateDir == "" || DiscoverySocketMatchesStateDir(cleanSock, envStateDir) {
					cfg.SocketPath = cleanSock
					discoveredFromEnv = true
				}
			} else if envSrv := strings.TrimSpace(os.Getenv(kongproto.EnvServer)); strings.HasPrefix(envSrv, "unix://") {
				if parsed, err := kongproto.ParseUnixEndpoint(envSrv); err == nil {
					if envStateDir == "" || DiscoverySocketMatchesStateDir(parsed, envStateDir) {
						cfg.SocketPath = parsed
						cfg.Endpoint = envSrv
						discoveredFromEnv = true
					}
				}
			}
		}
		if cfg.SocketPath == "" {
			cand := filepath.Join(cfg.StateDir, "server.sock")
			if len(cand) > 96 {
				cfg.SocketPath = shortUnixSocketPath(cfg.StateDir)
			} else {
				cfg.SocketPath = cand
			}
		}
	} else {
		cfg.SocketPath = filepath.Clean(cfg.SocketPath)
		if len(cfg.SocketPath) > 103 && !discoveredFromEnv {
			cfg.SocketPath = shortUnixSocketPath(cfg.StateDir)
		}
	}

	if strings.TrimSpace(cfg.Endpoint) == "" {
		cfg.Endpoint = kongproto.UnixEndpoint(cfg.SocketPath)
	}

	if strings.TrimSpace(cfg.DetachMode) == "" {
		cfg.DetachMode = strings.TrimSpace(os.Getenv(kongproto.EnvDetachMode))
	}

	if strings.TrimSpace(cfg.Executable) == "" {
		if envBin := strings.TrimSpace(os.Getenv(kongproto.EnvServerBin)); envBin != "" {
			cfg.Executable = envBin
		} else if exe, err := os.Executable(); err == nil {
			cfg.Executable = ResolveDefaultServerExecutable(exe)
		}
	}
	return cfg, nil
}

func shortUnixSocketPath(stateDir string) string {
	cleanDir := filepath.Clean(strings.TrimSpace(stateDir))
	sum := kongproto.Sha256Hex(cleanDir)
	cand := filepath.Clean(filepath.Join(os.TempDir(), "kong-"+sum[:16]+".sock"))
	if len(cand) <= 102 {
		return cand
	}
	compact := filepath.Clean(filepath.Join(os.TempDir(), "k-"+sum[:10]+".sock"))
	if len(compact) <= 102 {
		return compact
	}
	return filepath.Clean(filepath.Join("/tmp", "kong-"+sum[:16]+".sock"))
}

// DiscoverySocketMatchesStateDir reports whether an inherited discovery socket
// belongs to stateDir rather than a different parent Kong state directory.
func DiscoverySocketMatchesStateDir(sockPath, stateDir string) bool {
	cleanSock := filepath.Clean(strings.TrimSpace(sockPath))
	cleanDir := filepath.Clean(strings.TrimSpace(stateDir))
	if cleanSock == "" || cleanDir == "" {
		return false
	}
	directSock := filepath.Join(cleanDir, "server.sock")
	sum := kongproto.Sha256Hex(cleanDir)
	shortSock := filepath.Clean(filepath.Join(os.TempDir(), "kong-"+sum[:16]+".sock"))
	compactSock := filepath.Clean(filepath.Join(os.TempDir(), "k-"+sum[:10]+".sock"))
	tmpSock := filepath.Clean(filepath.Join("/tmp", "kong-"+sum[:16]+".sock"))
	if cleanSock == directSock || cleanSock == shortSock || cleanSock == compactSock || cleanSock == tmpSock {
		return true
	}
	base := filepath.Base(cleanSock)
	if base == "server.sock" {
		return false
	}
	if strings.HasPrefix(base, "kong-") && strings.HasSuffix(base, ".sock") && len(base) == len("kong-")+16+len(".sock") {
		return false
	}
	if strings.HasPrefix(base, "k-") && strings.HasSuffix(base, ".sock") && len(base) == len("k-")+10+len(".sock") {
		return false
	}
	return true
}

// ShouldUseEnvServerSelector reports whether KONG_SERVER should be honored when
// no explicit -S/--server or --state-dir flag was passed on the command line.
func ShouldUseEnvServerSelector(selector string) bool {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return false
	}
	if strings.HasPrefix(sel, "unix://") {
		if envStateDir := strings.TrimSpace(os.Getenv(kongproto.EnvStateDir)); envStateDir != "" {
			sockPath, err := kongproto.ParseUnixEndpoint(sel)
			if err != nil || !DiscoverySocketMatchesStateDir(sockPath, envStateDir) {
				return false
			}
		}
	}
	return true
}

// ServerHelperExeName is the standalone server binary shipped next to the
// Windows desktop app. Windows has no app bundle to nest a helper in, so
// script/build-windows.sh places the ./cmd/kong build at the app root under
// this name and the app stages it as its daemon.
const ServerHelperExeName = "KongServer.exe"

// ResolveDefaultServerExecutable prefers the bundled server binary over the
// desktop executable: Contents/Helpers/kong inside a split kong-host bundle on
// macOS, KongServer.exe next to the app on Windows. KONG_SERVER_BIN still wins
// when set.
func ResolveDefaultServerExecutable(exe string) string {
	return resolveDefaultServerExecutable(runtime.GOOS, exe)
}

func resolveDefaultServerExecutable(goos, exe string) string {
	if goos == "windows" {
		helper := filepath.Join(filepath.Dir(exe), ServerHelperExeName)
		if isRegularFile(helper) {
			return helper
		}
		return exe
	}
	if filepath.Base(filepath.Dir(exe)) != "MacOS" {
		return exe
	}
	contents := filepath.Dir(filepath.Dir(exe))
	coreDylib := filepath.Join(contents, "Frameworks", "libKongCore.dylib")
	serverBin := filepath.Join(contents, "Helpers", "kong")
	if isRegularFile(coreDylib) && isRegularFile(serverBin) {
		return serverBin
	}
	return exe
}

func isRegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func (c Config) ServerDir() string {
	return filepath.Join(c.StateDir, "servers", kongproto.EndpointHash(c.Endpoint))
}

func (c Config) StartLockPath() string {
	return filepath.Join(c.ServerDir(), "start.lock")
}

func (c Config) ReadyFIFOPath() string {
	return filepath.Join(c.ServerDir(), "ready.fifo")
}

func (c Config) RuntimePath() string {
	return filepath.Join(c.ServerDir(), "runtime.json")
}

func (c Config) LogPath() string {
	return filepath.Join(c.StateDir, "servers", kongproto.EndpointHash(c.Endpoint)+".log")
}

func (c Config) ExtensionsDir() string {
	return filepath.Join(c.StateDir, "extensions")
}

func (c Config) ExtensionsDataDir() string {
	return filepath.Join(c.StateDir, "extensions-data")
}

func (c Config) ExtensionsStagingDir() string {
	return filepath.Join(c.StateDir, "extensions-staging")
}

func (c Config) ExtensionsRuntimeDir() string {
	return filepath.Join(c.StateDir, "extensions-runtime")
}

func (c Config) WorkshopExtensionsIndexPath() string {
	return filepath.Join(c.StateDir, "workshop", "extensions_index.json")
}

func (c Config) HelperVersionsDir() string {
	return filepath.Join(c.StateDir, "KongServer", "Versions")
}

func ReadRuntimeRecord(path string) (kongproto.RuntimeRecord, error) {
	var rec kongproto.RuntimeRecord
	data, err := os.ReadFile(path)
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, err
	}
	return rec, nil
}
