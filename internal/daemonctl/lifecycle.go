//go:build !ios && !android

package daemonctl

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ExistingHostIDLookup optionally resolves the persisted node host_id from the
// server database for a state directory. Registered by internal/kongd init() so
// thin client builds do not link internal/kongdb.
var ExistingHostIDLookup func(stateDir string) string

// ServerDomainIDFunc optionally returns the build-injected server domain hash.
// Registered by internal/kongd init() to preserve -X kong/internal/kongd.ServerDomainHash.
var ServerDomainIDFunc func() string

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
func ProbeStatus(ctx context.Context, sockPath string) (kongproto.ServerStatus, error) {
	var st kongproto.ServerStatus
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
func Status(ctx context.Context, cfg Config) (kongproto.ServerStatus, error) {
	resolved, err := ResolveConfig(cfg)
	if err != nil {
		return kongproto.ServerStatus{}, err
	}
	st, err := ProbeStatus(ctx, resolved.SocketPath)
	if err == nil {
		return st, nil
	}
	return kongproto.ServerStatus{
		Running:    false,
		Endpoint:   resolved.Endpoint,
		SocketPath: resolved.SocketPath,
	}, err
}

// Start idempotently ensures the persistent Kong daemon is running.
// If an instance is already serving on the Unix socket, it adopts it.
// refusesProductionTestServer keeps `go test` binaries from adopting or
// starting the user's real server. Tests must pass an isolated StateDir.
func isTestBinaryName(path string) bool {
	base := filepath.Base(path)
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

// IsTestProcess reports whether this is a Go test binary, whatever it is called.
func IsTestProcess() bool {
	return flag.Lookup("test.v") != nil || (len(os.Args) > 0 && isTestBinaryName(os.Args[0]))
}

func refusesProductionTestServer(cfg Config) bool {
	testProcess := IsTestProcess()
	testExecutable := isTestBinaryName(cfg.Executable)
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
	if ExistingHostIDLookup != nil {
		return ExistingHostIDLookup(stateDir)
	}
	return ""
}

func statusMatchesExpectedHostID(expectedHostID string, st kongproto.ServerStatus) bool {
	return expectedHostID == "" || st.HostID == "" || st.HostID == expectedHostID
}

// ErrForeignServer marks a shutdown refused because the socket belongs to a
// different Kong state directory.
var ErrForeignServer = errors.New("server belongs to another state directory")

func evictForeignSocketDaemon(ctx context.Context, resolved Config, st kongproto.ServerStatus) {
	stopCfg := Config{
		StateDir:   resolved.StateDir,
		SocketPath: resolved.SocketPath,
		Endpoint:   resolved.Endpoint,
	}
	stopCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := Stop(stopCtx, stopCfg, StopOptions{}); err != nil && st.PID > 0 && ProcessAlive(st.PID) {
		terminateProcess(st.PID)
	}
	_ = launchctlBootout(stopCtx, resolved.Endpoint)
	_ = os.Remove(resolved.SocketPath)
}

func Start(ctx context.Context, cfg Config) (kongproto.StartResult, error) {
	resolved, err := ResolveConfig(cfg)
	if err != nil {
		return kongproto.StartResult{}, err
	}
	if refusesProductionTestServer(resolved) {
		return kongproto.StartResult{}, fmt.Errorf("refusing to start test server against production state dir %q", resolved.StateDir)
	}
	if err := os.MkdirAll(resolved.ServerDir(), 0700); err != nil {
		return kongproto.StartResult{}, err
	}
	resolved.OwnerBundleID = resolveOwnerBundleID(resolved.OwnerBundleID)
	expectedHID := existingHostID(resolved.StateDir)

	probeCtx, cancelProbe := context.WithTimeout(ctx, 500*time.Millisecond)
	st, err := ProbeStatus(probeCtx, resolved.SocketPath)
	cancelProbe()
	if err == nil && st.Running && statusMatchesExpectedHostID(expectedHID, st) {
		return kongproto.StartResult{Started: false, Adopted: true, Status: st}, nil
	}

	lockCtx, cancelLock := context.WithTimeout(ctx, 5*time.Second)
	lock, err := acquireFileLock(lockCtx, resolved.StartLockPath())
	cancelLock()
	if err != nil {
		return kongproto.StartResult{}, fmt.Errorf("acquire start lock: %w", err)
	}
	defer lock.Close()

	probeCtx2, cancelProbe2 := context.WithTimeout(ctx, 500*time.Millisecond)
	st, err = ProbeStatus(probeCtx2, resolved.SocketPath)
	cancelProbe2()
	if err == nil && st.Running {
		if statusMatchesExpectedHostID(expectedHID, st) {
			return kongproto.StartResult{Started: false, Adopted: true, Status: st}, nil
		}
		if !pathfmt.SameStateDir(st.StateDir, resolved.StateDir) {
			// A live daemon from another state directory owns this socket.
			// Never take it over: that is how a stray test server used to
			// steal (and kill) the user's daily server.
			return kongproto.StartResult{}, fmt.Errorf("refusing to take over %s: %w (serves %q, host %s)", resolved.SocketPath, ErrForeignServer, st.StateDir, st.HostID)
		}
		evictForeignSocketDaemon(ctx, resolved, st)
	}

	if adopted, evictErr := reconcileExistingDaemonBeforeStart(ctx, resolved, expectedHID); evictErr != nil {
		return kongproto.StartResult{}, evictErr
	} else if adopted != nil {
		return *adopted, nil
	}

	exePath, activation, adopted, err := stageDaemonHelperExecutable(ctx, resolved, expectedHID)
	if err != nil {
		return kongproto.StartResult{}, err
	}
	if adopted != nil {
		return *adopted, nil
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
		kongproto.EnvReadyPath:  readyFIFO,
		kongproto.EnvStateDir:   resolved.StateDir,
		kongproto.EnvSocketPath: resolved.SocketPath,
		kongproto.EnvServer:     resolved.Endpoint,
	}
	if runtime.GOOS == "darwin" && strings.Contains(exePath, ServerHelperAppName) && hasGraphicalConsole() {
		// The trusted helper owns the menu-bar stop entry and the permission
		// guides, so it always runs with the hidden UI loop.
		args = append(args, "--ui")
		// Permission guides must point at the per-endpoint stable app, not at
		// the immutable version directory TCC has never seen.
		envVars[kongproto.EnvServerAppPath] = resolved.StableHelperAppPath()
	} else if runtime.GOOS == "windows" && hasGraphicalConsole() && os.Getenv("KONG_SERVER_HEADLESS") != "1" {
		args = append(args, "--ui")
	}
	if base := filepath.Base(exePath); base == "kong" || strings.EqualFold(base, "kong.exe") {
		for name, value := range nativeServerEnv(exePath) {
			envVars[name] = value
		}
	}
	for name, value := range ownerMountComponentEnv(resolved.Executable) {
		envVars[name] = value
	}
	for name, value := range ownerAppExecutableEnv(resolved.Executable) {
		envVars[name] = value
	}

	rotateServerLog(resolved.LogPath())

	var associatedBundleIdentifiers []string
	if runtime.GOOS == "darwin" && strings.Contains(exePath, ServerHelperAppName) {
		// macOS local-network privacy needs the bundle that owns a legacy
		// launchd agent so it can record one authorization for the whole app.
		associatedBundleIdentifiers = resolved.associatedBundleIdentifiers()
	}
	job := LaunchdJob{
		Label:                       launchdJobLabel(resolved.Endpoint),
		ProgramArguments:            args,
		AssociatedBundleIdentifiers: associatedBundleIdentifiers,
		WorkingDirectory:            resolved.StateDir,
		StandardOutPath:             resolved.LogPath(),
		StandardErrorPath:           resolved.LogPath(),
		EnvironmentVariables:        envVars,
		KeepAlive:                   resolved.KeepAlive,
	}

	useSetsid := strings.EqualFold(resolved.DetachMode, "setsid") || runtime.GOOS != "darwin"
	if useSetsid {
		if err := detachSpawn(job); err != nil {
			spawnErr := fmt.Errorf("spawn detached server: %w", err)
			if activation != nil {
				return kongproto.StartResult{}, activation.Rollback(spawnErr)
			}
			return kongproto.StartResult{}, spawnErr
		}
	} else {
		if err := launchctlBootstrap(ctx, job, resolved.ServerDir()); err != nil {
			if activation != nil {
				return kongproto.StartResult{}, activation.Rollback(err)
			}
			return kongproto.StartResult{}, err
		}
	}

	ready, err := waitDaemonSocketReady(ctx, resolved.SocketPath, readyCh)
	if err != nil {
		if activation != nil {
			return kongproto.StartResult{}, activation.Rollback(err)
		}
		return kongproto.StartResult{}, err
	}

	if err := verifyAndCommitDaemonActivation(ctx, activation); err != nil {
		return kongproto.StartResult{}, err
	}
	go sweepHelperVersions(resolved.StateDir)
	return kongproto.StartResult{Started: true, Adopted: false, Status: *ready}, nil
}

func stageDaemonHelperExecutable(ctx context.Context, resolved Config, expectedHID string) (string, *helperActivationPlan, *kongproto.StartResult, error) {
	exePath := resolved.Executable
	if exePath == "" {
		return "", nil, nil, errors.New("server executable path is empty")
	}
	if !resolved.StageBin {
		return exePath, nil, nil, nil
	}
	staged, stageErr := StageServerHelperBundle(resolved, exePath)
	if stageErr != nil {
		// A broken update must not take the endpoint down. The version
		// this endpoint committed last keeps serving until a candidate
		// passes staging and the trial start.
		fallback := ActivatedHelperExe(resolved)
		if fallback == "" {
			return "", nil, nil, fmt.Errorf("stage server helper: %w", stageErr)
		}
		fmt.Fprintf(os.Stderr, "stage server helper failed, keeping the activated version: %v\n", stageErr)
		staged = fallback
	}
	exePath = staged
	// Re-probe before touching <ServerDir>/Kong Server.app: staging runs
	// codesign/ditto and can take several seconds, during which launchd
	// KeepAlive may have already respawned the healthy permanent daemon.
	// Adopting it avoids swapping the bundle or launching a .trial job
	// concurrently against a live daemon.
	probeCtx3, cancelProbe3 := context.WithTimeout(ctx, 300*time.Millisecond)
	stAfterStage, stageProbeErr := ProbeStatus(probeCtx3, resolved.SocketPath)
	cancelProbe3()
	if stageProbeErr == nil && stAfterStage.Running && statusMatchesExpectedHostID(expectedHID, stAfterStage) {
		adopted := kongproto.StartResult{Started: false, Adopted: true, Status: stAfterStage}
		return "", nil, &adopted, nil
	}
	// Per-endpoint activation: the fixed real <ServerDir>/Kong Server.app
	// bundle is what macOS Local Network Privacy and TCC anchor on, so a
	// version change is atomically swapped in, trial-started from that
	// fixed path, and only committed after it proves healthy.
	if runtime.GOOS == "darwin" {
		if tag, ok := helperTagFromExePath(staged); ok {
			plan, aErr := PrepareHelperActivation(ctx, resolved, tag)
			if aErr != nil {
				return "", nil, nil, aErr
			}
			return plan.StableExe, plan, nil, nil
		}
	}
	return exePath, nil, nil, nil
}

func waitDaemonSocketReady(ctx context.Context, socketPath string, readyCh <-chan struct{}) (*kongproto.ServerStatus, error) {
	// A first start on a busy machine can load a large agent store and many
	// sessions before the socket answers. Keep this above the app's connect
	// deadline instead of rolling a healthy candidate back early.
	waitCtx, cancelWait := context.WithTimeout(ctx, 20*time.Second)
	defer cancelWait()

	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-waitCtx.Done():
			return nil, fmt.Errorf("timed out waiting for kong server at %s: %w", socketPath, waitCtx.Err())
		case <-readyCh:
			pCtx, pCancel := context.WithTimeout(waitCtx, time.Second)
			st, err := ProbeStatus(pCtx, socketPath)
			pCancel()
			if err == nil && st.Running {
				return &st, nil
			}
		case <-ticker.C:
			pCtx, pCancel := context.WithTimeout(waitCtx, 300*time.Millisecond)
			st, err := ProbeStatus(pCtx, socketPath)
			pCancel()
			if err == nil && st.Running {
				return &st, nil
			}
		}
	}
}

func verifyAndCommitDaemonActivation(ctx context.Context, activation *helperActivationPlan) error {
	// The candidate is only committed once the permanent KeepAlive instance —
	// not just the trial — proves it loaded the native desktop backend. A
	// failure here restores the previous version instead of leaving the
	// endpoint on an unverified build. Once the permanent server is already up
	// and answering, give verification its own bounded 8s window unless the
	// caller explicitly canceled, so a tight outer connect deadline never
	// rolls back a healthy freshly-started daemon.
	if activation == nil {
		return nil
	}
	verifyParent := ctx
	if !errors.Is(ctx.Err(), context.Canceled) {
		verifyParent = context.WithoutCancel(ctx)
	}
	verifyCtx, cancelVerify := context.WithTimeout(verifyParent, 8*time.Second)
	verifyErr := activation.Verify(verifyCtx)
	cancelVerify()
	if verifyErr != nil {
		return activation.Rollback(verifyErr)
	}
	if err := activation.Commit(); err != nil {
		return activation.Rollback(err)
	}
	return nil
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
	// Reason distinguishes clean shutdown ("stopping" / "shutdown") from
	// expected quick restarts ("restarting").
	Reason string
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

	stoppedPID := st.PID
	if stoppedPID <= 0 {
		if rec, recErr := ReadRuntimeRecord(resolved.RuntimePath()); recErr == nil {
			stoppedPID = rec.PID
		}
	}

	stopPayload := map[string]any{"if_idle": opts.IfIdle, "force": opts.Force}
	if reason := strings.TrimSpace(opts.Reason); reason != "" {
		stopPayload["reason"] = reason
	}
	callErr := callUnixRPC(ctx, resolved.SocketPath, "server.stop", stopPayload, nil)
	if callErr != nil {
		var dialErr *unixDialError
		if errors.As(callErr, &dialErr) && !opts.IfIdle {
			evictUnresponsiveOnStop(ctx, resolved)
			return nil
		}
		if errors.Is(callErr, kongproto.ErrOutdatedServer) {
			return stopOutdatedServer(ctx, resolved, st, opts)
		}
		if opts.Force && !opts.IfIdle {
			pCtx, pCancel := context.WithTimeout(ctx, 500*time.Millisecond)
			_, probeErr := ProbeStatus(pCtx, resolved.SocketPath)
			pCancel()
			if probeErr != nil {
				evictUnresponsiveOnStop(ctx, resolved)
				return nil
			}
		}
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
		pidGone := stoppedPID <= 0 || stoppedPID == selfPID || !ProcessAlive(stoppedPID)
		if probeErr != nil && sockGone && pidGone {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = launchctlBootout(ctx, resolved.Endpoint)
	return nil
}

func helperAppInfoPlistFor(bundleID string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleLocalizations</key>
	<array>
		<string>en</string>
	</array>
	<key>CFBundleExecutable</key>
	<string>kong</string>
	<key>CFBundleIdentifier</key>
	<string>` + bundleID + `</string>
	<key>CFBundleName</key>
	<string>Kong Server</string>
	<key>CFBundleDisplayName</key>
	<string>Kong Server</string>
	<key>CFBundleIconFile</key>
	<string>AppIcon.icns</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>` + kongproto.Version + `</string>
	<key>CFBundleVersion</key>
	<string>1</string>
	<key>NSLocalNetworkUsageDescription</key>
	<string>Kong finds your own Macs on the local network to share terminals, files and the desktop.</string>
	<key>NSBonjourServices</key>
	<array>
		<string>_kong._tcp</string>
	</array>
	<key>NSPrincipalClass</key>
	<string>NSApplication</string>
	<key>LSUIElement</key>
	<true/>
</dict>
</plist>
`
}

var HelperAppInfoPlist = helperAppInfoPlistFor(kongproto.ServerBundleID)

// nativeServerEnv pins the native libraries a Kong server executable must
// load to the bundle it was started from. A trial launch and the real launch
// share this so an upgrade is tested with the same libraries it will run with.
func nativeServerEnv(exePath string) map[string]string {
	env := map[string]string{}
	realExe := exePath
	if r, err := filepath.EvalSymlinks(exePath); err == nil {
		realExe = r
	}
	bases := []string{
		filepath.Dir(realExe),
		filepath.Dir(exePath),
		filepath.Dir(filepath.Dir(realExe)),
		filepath.Dir(filepath.Dir(exePath)),
	}
	irohLib := "libIrohp2p.dylib"
	if runtime.GOOS == "windows" {
		irohLib = "Irohp2p.dll"
	} else if runtime.GOOS == "linux" {
		irohLib = "libIrohp2p.so"
	}
	nativeLibs := []struct {
		envName string
		libName string
		subdirs []string
	}{
		{envName: "MYGO_NATIVE_REMOTEHOST", libName: "libRemotehost.dylib", subdirs: []string{"Frameworks"}},
		{envName: "MYGO_NATIVE_SCREENWATCH", libName: "libScreenwatch.dylib", subdirs: []string{"Frameworks"}},
		{envName: "MYGO_NATIVE_APPLECLOUD", libName: "libApplecloud.dylib", subdirs: []string{"Frameworks"}},
		{envName: "MYGO_NATIVE_IROHP2P", libName: irohLib, subdirs: []string{"", "lib", "Resources", "Frameworks"}},
	}
	if runtime.GOOS == "windows" {
		nativeLibs = append(nativeLibs, struct {
			envName string
			libName string
			subdirs []string
		}{envName: "MYGO_NATIVE_WINHOST", libName: "Winhost.dll", subdirs: []string{"", "lib"}})
	}
	for _, native := range nativeLibs {
		for _, base := range bases {
			found := false
			for _, sub := range native.subdirs {
				cand := filepath.Join(base, sub, native.libName)
				if isRegularFile(cand) {
					env[native.envName] = cand
					found = true
					break
				}
			}
			if found {
				break
			}
		}
	}
	if ghosttyVT := strings.TrimSpace(os.Getenv("MYGO_GHOSTTY_VT")); ghosttyVT != "" {
		env["MYGO_GHOSTTY_VT"] = ghosttyVT
		return env
	}
	libName := "libghostty-vt.so"
	switch runtime.GOOS {
	case "darwin":
		libName = "libghostty-vt.dylib"
	case "windows":
		libName = "ghostty-vt.dll"
	}
	for _, base := range bases {
		for _, sub := range []string{"", "lib", "Resources"} {
			cand := filepath.Join(base, sub, libName)
			if isRegularFile(cand) {
				env["MYGO_GHOSTTY_VT"] = cand
				break
			}
		}
		if env["MYGO_GHOSTTY_VT"] != "" {
			break
		}
	}
	return env
}

// isDeadUnixSocket reports whether an existing Unix socket file has no live
// listener accepting connections (e.g. left behind after an ungraceful exit).
func isDeadUnixSocket(sockPath string) bool {
	conn, err := net.DialTimeout("unix", sockPath, 200*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return false
	}
	return true
}
