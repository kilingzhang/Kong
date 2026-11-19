//go:build !ios && !android

package kongd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func newUnixHTTPClient(sockPath string, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", sockPath)
			},
		},
	}
}

// ProbeStatus queries /api/status on the Unix socket.
func ProbeStatus(ctx context.Context, sockPath string) (ServerStatus, error) {
	var st ServerStatus
	client := newUnixHTTPClient(sockPath, 2*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/api/status", nil)
	if err != nil {
		return st, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return st, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return st, fmt.Errorf("status HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return st, err
	}
	return st, nil
}

// Status checks whether the configured local server is currently reachable.
func Status(ctx context.Context, cfg Config) (ServerStatus, error) {
	resolved, err := ResolveConfig(cfg)
	if err != nil {
		return ServerStatus{}, err
	}
	st, err := ProbeStatus(ctx, resolved.SocketPath)
	if err == nil {
		return st, nil
	}
	return ServerStatus{
		Running:    false,
		Endpoint:   resolved.Endpoint,
		SocketPath: resolved.SocketPath,
	}, err
}

// Start idempotently ensures the persistent Kong daemon is running.
// If an instance is already serving on the Unix socket, it adopts it.
// refusesProductionTestServer keeps `go test` binaries from adopting or
// starting the user's real server. Tests must pass an isolated StateDir.
func refusesProductionTestServer(cfg Config) bool {
	testProcess := len(os.Args) > 0 && strings.HasSuffix(filepath.Base(os.Args[0]), ".test")
	testExecutable := strings.HasSuffix(filepath.Base(cfg.Executable), ".test")
	if !testProcess && !testExecutable {
		return false
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return false
	}
	prod := filepath.Join(base, "Kong")
	return filepath.Clean(cfg.StateDir) == filepath.Clean(prod)
}

func existingHostID(stateDir string) string {
	raw, err := os.ReadFile(filepath.Join(stateDir, "host_id"))
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(raw))
	if !isValidHostID(id) {
		return ""
	}
	return id
}

func statusMatchesExpectedHostID(expectedHostID string, st ServerStatus) bool {
	return expectedHostID == "" || st.HostID == "" || st.HostID == expectedHostID
}

// sameStateDir reports whether two state directory paths name the same
// directory, tolerating symlinked spellings of the same path.
func sameStateDir(a, b string) bool {
	ca := filepath.Clean(strings.TrimSpace(a))
	cb := filepath.Clean(strings.TrimSpace(b))
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	sa, errA := os.Stat(ca)
	sb, errB := os.Stat(cb)
	if errA == nil && errB == nil {
		return os.SameFile(sa, sb)
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && ra == rb
}

// ErrForeignServer marks a shutdown refused because the socket belongs to a
// different Kong state directory.
var ErrForeignServer = errors.New("server belongs to another state directory")

func evictForeignSocketDaemon(ctx context.Context, resolved Config, st ServerStatus) {
	stopCfg := Config{
		StateDir:   resolved.StateDir,
		SocketPath: resolved.SocketPath,
		Endpoint:   resolved.Endpoint,
	}
	stopCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := Stop(stopCtx, stopCfg, StopOptions{}); err != nil && st.PID > 0 && processAlive(st.PID) {
		if p, findErr := os.FindProcess(st.PID); findErr == nil {
			_ = p.Signal(syscall.SIGTERM)
		}
	}
	_ = launchctlBootout(stopCtx, resolved.Endpoint)
	_ = os.Remove(resolved.SocketPath)
}

func Start(ctx context.Context, cfg Config) (StartResult, error) {
	resolved, err := ResolveConfig(cfg)
	if err != nil {
		return StartResult{}, err
	}
	if refusesProductionTestServer(resolved) {
		return StartResult{}, fmt.Errorf("refusing to start test server against production state dir %q", resolved.StateDir)
	}
	if err := os.MkdirAll(resolved.ServerDir(), 0700); err != nil {
		return StartResult{}, err
	}
	expectedHID := existingHostID(resolved.StateDir)

	probeCtx, cancelProbe := context.WithTimeout(ctx, 500*time.Millisecond)
	st, err := ProbeStatus(probeCtx, resolved.SocketPath)
	cancelProbe()
	if err == nil && st.Running && statusMatchesExpectedHostID(expectedHID, st) {
		return StartResult{Started: false, Adopted: true, Status: st}, nil
	}

	lockCtx, cancelLock := context.WithTimeout(ctx, 5*time.Second)
	lock, err := acquireFileLock(lockCtx, resolved.StartLockPath())
	cancelLock()
	if err != nil {
		return StartResult{}, fmt.Errorf("acquire start lock: %w", err)
	}
	defer lock.Close()

	probeCtx2, cancelProbe2 := context.WithTimeout(ctx, 500*time.Millisecond)
	st, err = ProbeStatus(probeCtx2, resolved.SocketPath)
	cancelProbe2()
	if err == nil && st.Running {
		if statusMatchesExpectedHostID(expectedHID, st) {
			return StartResult{Started: false, Adopted: true, Status: st}, nil
		}
		if !sameStateDir(st.StateDir, resolved.StateDir) {
			// A live daemon from another state directory owns this socket.
			// Never take it over: that is how a stray test server used to
			// steal (and kill) the user's daily server.
			return StartResult{}, fmt.Errorf("refusing to take over %s: %w (serves %q, host %s)", resolved.SocketPath, ErrForeignServer, st.StateDir, st.HostID)
		}
		evictForeignSocketDaemon(ctx, resolved, st)
	}

	if rec, recErr := ReadRuntimeRecord(resolved.RuntimePath()); recErr == nil {
		if !processAlive(rec.PID) {
			_ = os.Remove(resolved.RuntimePath())
			_ = os.Remove(resolved.SocketPath)
		}
	} else if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
		_ = os.Remove(resolved.SocketPath)
	}

	exePath := resolved.Executable
	if exePath == "" {
		return StartResult{}, errors.New("server executable path is empty")
	}
	if resolved.StageBin {
		staged, stageErr := stageServerHelperBundle(resolved, exePath)
		if stageErr != nil {
			return StartResult{}, fmt.Errorf("stage server helper: %w", stageErr)
		}
		exePath = staged
	}

	readyFIFO := resolved.ReadyFIFOPath()
	_ = createFIFO(readyFIFO)
	defer os.Remove(readyFIFO)

	readyCh := make(chan struct{}, 1)
	go waitReadyFIFO(readyFIFO, readyCh)

	args := []string{
		exePath,
		"server",
		"run",
		"--listen", resolved.Endpoint,
		"--state-dir", resolved.StateDir,
	}
	if resolved.ExitEmpty {
		args = append(args, "--exit-empty")
	}
	if resolved.AllowAnonymous {
		args = append(args, "--allow-anonymous")
	}
	for _, extra := range resolved.ExtraListeners {
		args = append(args, "--extra-listen", extra)
	}

	envVars := map[string]string{
		EnvReadyPath:  readyFIFO,
		EnvStateDir:   resolved.StateDir,
		EnvSocketPath: resolved.SocketPath,
		EnvServer:     resolved.Endpoint,
	}
	if ghosttyVT := strings.TrimSpace(os.Getenv("MYGO_GHOSTTY_VT")); ghosttyVT != "" {
		envVars["MYGO_GHOSTTY_VT"] = ghosttyVT
	} else if filepath.Base(exePath) == "kong" {
		libName := "libghostty-vt.so"
		if runtime.GOOS == "darwin" {
			libName = "libghostty-vt.dylib"
		}
		realExe := exePath
		if r, rErr := filepath.EvalSymlinks(exePath); rErr == nil {
			realExe = r
		}
		for _, base := range []string{filepath.Dir(filepath.Dir(realExe)), filepath.Dir(filepath.Dir(exePath))} {
			for _, sub := range []string{"Resources", "lib"} {
				cand := filepath.Join(base, sub, libName)
				if isRegularFile(cand) {
					envVars["MYGO_GHOSTTY_VT"] = cand
					break
				}
			}
			if envVars["MYGO_GHOSTTY_VT"] != "" {
				break
			}
		}
	}

	rotateServerLog(resolved.LogPath())

	job := launchdJob{
		Label:                launchdJobLabel(resolved.Endpoint),
		ProgramArguments:     args,
		WorkingDirectory:     resolved.StateDir,
		StandardOutPath:      resolved.LogPath(),
		StandardErrorPath:    resolved.LogPath(),
		EnvironmentVariables: envVars,
		KeepAlive:            resolved.KeepAlive,
	}

	useSetsid := strings.EqualFold(resolved.DetachMode, "setsid") || runtime.GOOS != "darwin"
	if useSetsid {
		if err := detachSpawn(job); err != nil {
			return StartResult{}, fmt.Errorf("spawn detached server: %w", err)
		}
	} else {
		if err := launchctlBootstrap(ctx, job, resolved.ServerDir()); err != nil {
			return StartResult{}, err
		}
	}

	waitCtx, cancelWait := context.WithTimeout(ctx, 8*time.Second)
	defer cancelWait()

	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-waitCtx.Done():
			return StartResult{}, fmt.Errorf("timed out waiting for kong server at %s: %w", resolved.SocketPath, waitCtx.Err())
		case <-readyCh:
			pCtx, pCancel := context.WithTimeout(waitCtx, time.Second)
			st, err := ProbeStatus(pCtx, resolved.SocketPath)
			pCancel()
			if err == nil && st.Running {
				return StartResult{Started: true, Adopted: false, Status: st}, nil
			}
		case <-ticker.C:
			pCtx, pCancel := context.WithTimeout(waitCtx, 300*time.Millisecond)
			st, err := ProbeStatus(pCtx, resolved.SocketPath)
			pCancel()
			if err == nil && st.Running {
				return StartResult{Started: true, Adopted: false, Status: st}, nil
			}
		}
	}
}

func waitReadyFIFO(path string, readyCh chan<- struct{}) {
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if sc.Scan() {
		select {
		case readyCh <- struct{}{}:
		default:
		}
	}
}

// StopOptions tunes a deliberate server shutdown.
type StopOptions struct {
	// IfIdle refuses the stop while other clients stay connected.
	IfIdle bool
	// Force marks an interruption the user already confirmed. Without it the
	// server refuses to stop while a session has a running turn.
	Force bool
}

// Stop requests the running daemon to shut down cleanly over kong.control.v1.
func Stop(ctx context.Context, cfg Config, opts StopOptions) error {
	resolved, err := ResolveConfig(cfg)
	if err != nil {
		return err
	}

	// Refuse to touch a daemon that serves another state directory. A leaked
	// KONG_SERVER_SOCK or an aliased socket path must never be able to take
	// down the daily instance; host IDs identify the directory even when the
	// path is spelled through a symlink.
	probeCtx, cancelProbe := context.WithTimeout(ctx, time.Second)
	st, probeErr := ProbeStatus(probeCtx, resolved.SocketPath)
	cancelProbe()
	if probeErr == nil && st.Running {
		if ours := existingHostID(resolved.StateDir); ours != "" && st.HostID != "" && st.HostID != ours {
			return fmt.Errorf("refusing to stop %s: %w (serves %q, host %s)", resolved.SocketPath, ErrForeignServer, st.StateDir, st.HostID)
		}
	}

	c, err := ConnectControl(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "kong-stop",
		ClientKind:  "cli",
		AutoStart:   false,
	})
	if err != nil {
		if !opts.IfIdle {
			if rec, recErr := ReadRuntimeRecord(resolved.RuntimePath()); recErr == nil && processAlive(rec.PID) {
				if p, findErr := os.FindProcess(rec.PID); findErr == nil {
					_ = p.Signal(syscall.SIGTERM)
				}
			}
			_ = launchctlBootout(ctx, resolved.Endpoint)
			return nil
		}
		return err
	}

	stoppedPID := st.PID
	if stoppedPID <= 0 {
		if rec, recErr := ReadRuntimeRecord(resolved.RuntimePath()); recErr == nil {
			stoppedPID = rec.PID
		}
	}

	_, callErr := c.CallRaw(ctx, "server.stop", map[string]any{"if_idle": opts.IfIdle, "force": opts.Force})
	c.Close(ctx)
	if callErr != nil {
		return callErr
	}

	selfPID := os.Getpid()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		pCtx, pCancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_, probeErr := ProbeStatus(pCtx, resolved.SocketPath)
		pCancel()
		_, sockErr := os.Lstat(resolved.SocketPath)
		sockGone := errors.Is(sockErr, os.ErrNotExist)
		pidGone := stoppedPID <= 0 || stoppedPID == selfPID || !processAlive(stoppedPID)
		if probeErr != nil && sockGone && pidGone {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = launchctlBootout(ctx, resolved.Endpoint)
	return nil
}

const helperAppInfoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key>
	<string>kong</string>
	<key>CFBundleIdentifier</key>
	<string>` + ServerBundleID + `</string>
	<key>CFBundleName</key>
	<string>Kong Server</string>
	<key>CFBundleDisplayName</key>
	<string>Kong Server</string>
	<key>CFBundleIconFile</key>
	<string>AppIcon.icns</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>` + Version + `</string>
	<key>CFBundleVersion</key>
	<string>1</string>
	<key>LSUIElement</key>
	<true/>
</dict>
</plist>
`
