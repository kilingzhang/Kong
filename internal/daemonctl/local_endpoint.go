//go:build !ios && !android

package daemonctl

import (
	"context"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ResolveLocalServerConfig resolves the desktop app's own local server
// without inheriting a stale endpoint selector from the process environment.
//
// A Kong state directory can contain server records written under an older
// spelling of the same socket path, for example after the macOS home directory
// moved. Those records own the launchd label, the helper activation history,
// and the per-endpoint stable app path that macOS TCC granted permission to.
// Recomputing the endpoint from the current home directory would create a new
// identity, miss the existing activation record, and race the old daemon for
// the same socket. Keep the recorded identity and pair it with the socket that
// is actually reachable.
func ResolveLocalServerConfig(stateDir string) (Config, error) {
	return resolveLocalServerConfig(stateDir, ProbeStatus, ProcessAlive)
}

func resolveLocalServerConfig(
	stateDir string,
	probe func(context.Context, string) (kongproto.ServerStatus, error),
	alive func(int) bool,
) (Config, error) {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		resolved, err := pathfmt.DefaultStateDir()
		if err != nil {
			return Config{}, err
		}
		dir = resolved
	}
	dir = filepath.Clean(dir)

	socketPath := filepath.Join(dir, "server.sock")
	cfg, err := ResolveConfig(Config{StateDir: dir, SocketPath: socketPath})
	if err != nil {
		return Config{}, err
	}
	if cfg.SocketPath != socketPath {
		socketPath = cfg.SocketPath
	}

	livePID := 0
	if probe != nil {
		probeCtx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		st, probeErr := probe(probeCtx, socketPath)
		cancel()
		if probeErr == nil && st.Running {
			livePID = st.PID
		}
	}

	endpoint, recordedSocket := localServerEndpointRecord(dir, livePID, alive)
	if endpoint == "" {
		return cfg, nil
	}
	cfg.Endpoint = endpoint
	if recordedSocket != "" && socketStillBelongsToEndpoint(recordedSocket, endpoint) {
		cfg.SocketPath = recordedSocket
	}
	return cfg, nil
}

type localEndpointCandidate struct {
	endpoint  string
	socket    string
	score     int
	startedAt time.Time
}

// localServerEndpointRecord prefers the endpoint of the process that is
// actually serving this state directory. When the daemon is stopped, an
// endpoint with a committed helper and a valid stable app link keeps its
// identity so the next start can roll back and reuse existing TCC grants.
func localServerEndpointRecord(stateDir string, livePID int, alive func(int) bool) (endpoint, socket string) {
	serversDir := filepath.Join(stateDir, "servers")
	entries, err := os.ReadDir(serversDir)
	if err != nil {
		return "", ""
	}
	var best localEndpointCandidate
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		serverDir := filepath.Join(serversDir, ent.Name())
		rec, _ := ReadRuntimeRecord(filepath.Join(serverDir, "runtime.json"))
		ep := strings.TrimSpace(rec.Endpoint)
		if ep == "" {
			if state, err := ReadHelperActivation(filepath.Join(serverDir, helperActivationFileName)); err == nil {
				ep = strings.TrimSpace(state.Endpoint)
			}
		}
		if !strings.HasPrefix(ep, "unix://") || kongproto.EndpointHash(ep) != ent.Name() {
			continue
		}
		recordedSocket, err := kongproto.ParseUnixEndpoint(ep)
		if err != nil {
			continue
		}
		startedAt, _ := time.Parse(time.RFC3339, strings.TrimSpace(rec.StartedAt))
		if startedAt.IsZero() {
			if info, statErr := os.Stat(filepath.Join(serverDir, helperActivationFileName)); statErr == nil {
				startedAt = info.ModTime()
			}
		}
		candidate := localEndpointCandidate{
			endpoint:  ep,
			socket:    recordedSocket,
			startedAt: startedAt,
		}
		switch {
		case livePID > 0 && rec.PID == livePID:
			candidate.score = 4
		case helperActivationCommitted(serverDir):
			candidate.score = 3
		case alive != nil && rec.PID > 0 && alive(rec.PID):
			candidate.score = 2
		default:
			continue
		}
		if candidate.score > best.score ||
			(candidate.score == best.score && candidate.startedAt.After(best.startedAt)) {
			best = candidate
		}
	}
	return best.endpoint, best.socket
}

func helperActivationCommitted(serverDir string) bool {
	state, err := ReadHelperActivation(filepath.Join(serverDir, helperActivationFileName))
	if err != nil || strings.TrimSpace(state.Active) == "" {
		return false
	}
	exe := filepath.Join(serverDir, ServerHelperAppName, "Contents", "MacOS", "kong")
	return isRegularFile(exe)
}

// socketStillBelongsToEndpoint keeps a recorded socket only when it is a real
// socket or the endpoint uses the short /tmp fallback for an overlong state
// path. A stale home-directory spelling is replaced with the canonical socket
// under the current state directory.
func socketStillBelongsToEndpoint(socketPath, endpoint string) bool {
	if st, err := os.Lstat(socketPath); err == nil && st.Mode()&os.ModeSocket != 0 {
		return true
	}
	decoded, err := kongproto.ParseUnixEndpoint(endpoint)
	if err != nil || decoded != socketPath {
		return false
	}
	base := filepath.Base(decoded)
	return filepath.Dir(decoded) == filepath.Clean(os.TempDir()) &&
		strings.HasPrefix(base, "kong-") && strings.HasSuffix(base, ".sock")
}
