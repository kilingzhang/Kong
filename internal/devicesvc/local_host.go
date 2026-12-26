//go:build !ios && !android

package devicesvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/childproc"
	"kong/internal/kongproto"
	"kong/internal/resourcediag"
)

const (
	hubReadyTimeout       = 30 * time.Second
	daemonReadyTimeout    = 30 * time.Second
	daemonPollInterval    = 100 * time.Millisecond
	hubRestartStableAfter = 60 * time.Second
	hubRestartMaxDelay    = 30 * time.Second
)

type hubStateRecord struct {
	PID       int    `json:"pid"`
	Port      int    `json:"port"`
	EntryPath string `json:"entryPath"`
}

type agentDaemonFile struct {
	HTTPPort int    `json:"httpPort"`
	Token    string `json:"token"`
	PID      int    `json:"pid,omitempty"`
	Version  string `json:"version,omitempty"`
}

type runningLocalHub struct {
	cmd          *childproc.Cmd
	cancel       context.CancelFunc
	done         chan struct{}
	pid          int
	port         int
	origin       string
	nodePath     string
	entryPath    string
	startedAt    time.Time
	emulatorArgs string
}

type LocalHost struct {
	stateDir   string
	toolchain  *Toolchain
	httpClient *http.Client
	logger     *log.Logger
	baseEnvFn  func() []string

	opMu         sync.Mutex
	mu           sync.RWMutex
	hub          *runningLocalHub
	agent        *AgentEndpoint
	helpers      HostHelpers
	stopped      bool
	restartDelay time.Duration
}

func NewLocalHost(stateDir string, toolchain *Toolchain, logger *log.Logger, baseEnvFn func() []string) *LocalHost {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	if baseEnvFn == nil {
		baseEnvFn = os.Environ
	}
	return &LocalHost{
		stateDir:   stateDir,
		toolchain:  toolchain,
		httpClient: &http.Client{},
		logger:     logger,
		baseEnvFn:  baseEnvFn,
	}
}

func (h *LocalHost) ID() string               { return kongproto.LocalHostID }
func (h *LocalHost) Label() string            { return kongproto.LocalHostLabel }
func (h *LocalHost) Kind() kongproto.HostKind { return kongproto.HostKindLocal }

func (h *LocalHost) agentStateDir() string {
	return filepath.Join(h.stateDir, "device", "agent-device")
}

func (h *LocalHost) hubStatePath() string {
	return filepath.Join(h.agentStateDir(), "hub.json")
}

func (h *LocalHost) daemonFilePath() string {
	return filepath.Join(h.agentStateDir(), "daemon.json")
}

func (h *LocalHost) hostEnv(ctx context.Context, nodePath string) []string {
	base := h.baseEnvFn()
	devDir, _ := DetectXcodeDeveloperDir(ctx, base)
	sdk := DetectAndroidSDK(base)
	return BuildHostEnvironment(base, devDir, sdk.Root, nodePath)
}

func (h *LocalHost) PlatformAvailability(ctx context.Context, platform kongproto.Platform) kongproto.PlatformAvailability {
	return LocalPlatformAvailability(ctx, h.baseEnvFn(), platform)
}

func (h *LocalHost) Summary(ctx context.Context) kongproto.HostSummary {
	platforms := []kongproto.PlatformAvailability{
		h.PlatformAvailability(ctx, kongproto.PlatformIOS),
		h.PlatformAvailability(ctx, kongproto.PlatformAndroid),
	}
	h.mu.RLock()
	hub := h.hub
	agent := h.agent
	h.mu.RUnlock()

	runningHub := ""
	if hub != nil && hub.isAlive() {
		runningHub = DeviceHubVersion
	}
	runningAgent := ""
	if agent != nil {
		if df, ok := h.readDaemonFile(); ok && (df.PID == 0 || isProcessAlive(df.PID)) {
			if df.Version != "" {
				runningAgent = df.Version
			} else {
				runningAgent = AgentDeviceVersion
			}
		}
	}
	tools := h.toolchain.InspectVersions(runningHub, runningAgent)
	return kongproto.HostSummary{
		ID:                   kongproto.LocalHostID,
		Label:                kongproto.LocalHostLabel,
		Kind:                 kongproto.HostKindLocal,
		Platforms:            platforms,
		Tools:                tools,
		HubInstalled:         h.toolchain.IsDeviceHubInstalled(),
		AgentDeviceInstalled: h.toolchain.IsAgentDeviceInstalled(),
	}
}

func (h *LocalHost) Inspect(ctx context.Context) (kongproto.HostSummary, error) {
	return h.Summary(ctx), nil
}

func (rh *runningLocalHub) isAlive() bool {
	if rh == nil {
		return false
	}
	select {
	case <-rh.done:
		return false
	default:
		return true
	}
}

func (h *LocalHost) readDaemonFile() (agentDaemonFile, bool) {
	raw, err := os.ReadFile(h.daemonFilePath())
	if err != nil {
		return agentDaemonFile{}, false
	}
	var df agentDaemonFile
	if err := json.Unmarshal(raw, &df); err != nil || df.HTTPPort <= 0 || df.Token == "" {
		return agentDaemonFile{}, false
	}
	return df, true
}

func (h *LocalHost) reapStaleHub() {
	raw, err := os.ReadFile(h.hubStatePath())
	if err != nil {
		return
	}
	var rec hubStateRecord
	if json.Unmarshal(raw, &rec) == nil && rec.PID > 0 && isProcessAlive(rec.PID) {
		if runtime.GOOS != "windows" {
			if cmdLine, ok := resourcediag.ProcessCommandLine(rec.PID); ok && rec.EntryPath != "" && strings.Contains(cmdLine, rec.EntryPath) {
				h.logger.Printf("devicesvc: stopping stale expo-device-hub pid=%d port=%d", rec.PID, rec.Port)
				terminateProcess(rec.PID)
			}
		}
	}
	_ = os.Remove(h.hubStatePath())
}

func (h *LocalHost) recordHub(rh *runningLocalHub) {
	_ = os.MkdirAll(h.agentStateDir(), 0o700)
	raw, err := json.Marshal(hubStateRecord{
		PID:       rh.pid,
		Port:      rh.port,
		EntryPath: rh.entryPath,
	})
	if err != nil {
		return
	}
	tmp := h.hubStatePath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, h.hubStatePath())
	}
}

func reserveLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func waitForHTTPReady(ctx context.Context, client *http.Client, urlStr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, urlStr, nil)
		if err != nil {
			cancel()
			return err
		}
		resp, err := client.Do(req)
		cancel()
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	if lastErr != nil {
		return fmt.Errorf("timed out waiting for %s: %w", urlStr, lastErr)
	}
	return fmt.Errorf("timed out waiting for %s", urlStr)
}

func (h *LocalHost) spawnHub(ctx context.Context, hubTool ToolPaths, nodePath string, env []string) (*runningLocalHub, error) {
	h.reapStaleHub()
	_ = os.MkdirAll(h.agentStateDir(), 0o700)
	port, err := reserveLoopbackPort()
	if err != nil {
		return nil, fmt.Errorf("reserving loopback port for device hub: %w", err)
	}
	args := []string{
		hubTool.EntryPath,
		"--port", strconv.Itoa(port),
		"--host", "127.0.0.1",
		"--hide-sidebar",
		"--hide-boot-device",
	}
	if runtime.GOOS != "darwin" {
		args = append(args, "--platform", "android")
	}

	procCtx, procCancel := context.WithCancel(context.Background())
	cmd := childproc.Command(procCtx, nodePath, args...)
	cmd.Env = env
	var stderrTail bytes.Buffer
	cmd.Stderr = &limitedBuffer{buf: &stderrTail, max: 8192}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		procCancel()
		return nil, fmt.Errorf("starting device hub: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()

	origin := fmt.Sprintf("http://127.0.0.1:%d", port)
	if err := waitForHTTPReady(ctx, h.httpClient, origin+"/readyz", hubReadyTimeout); err != nil {
		procCancel()
		<-done
		tail := strings.TrimSpace(stderrTail.String())
		if tail != "" {
			return nil, fmt.Errorf("device hub did not become ready: %w (%s)", err, tail)
		}
		return nil, fmt.Errorf("device hub did not become ready: %w", err)
	}

	rh := &runningLocalHub{
		cmd:          cmd,
		cancel:       procCancel,
		done:         done,
		pid:          cmd.Process.Pid,
		port:         port,
		origin:       origin,
		nodePath:     nodePath,
		entryPath:    hubTool.EntryPath,
		startedAt:    time.Now(),
		emulatorArgs: envValue(env, "EXPO_DEVICE_HUB_EMULATOR_EXTRA_ARGS"),
	}
	h.recordHub(rh)
	h.logger.Printf("devicesvc: local expo-device-hub started pid=%d port=%d", rh.pid, rh.port)
	return rh, nil
}

func (h *LocalHost) superviseHub(rh *runningLocalHub, hubTool ToolPaths) {
	<-rh.done
	h.mu.Lock()
	if h.stopped || h.hub != rh {
		h.mu.Unlock()
		return
	}
	uptime := time.Since(rh.startedAt)
	delay := h.restartDelay
	if uptime >= hubRestartStableAfter {
		delay = 0
		h.restartDelay = 0
	} else {
		if delay == 0 {
			h.restartDelay = time.Second
		} else {
			h.restartDelay = min(delay*2, hubRestartMaxDelay)
		}
	}
	h.mu.Unlock()

	if delay > 0 {
		time.Sleep(delay)
	}
	h.opMu.Lock()
	defer h.opMu.Unlock()
	h.mu.RLock()
	stillTarget := !h.stopped && h.hub == rh
	h.mu.RUnlock()
	if !stillTarget {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	hostEnv := h.hostEnv(ctx, rh.nodePath)
	hubEnv := BuildHubEnvironment(ctx, hostEnv)
	replacement, err := h.spawnHub(ctx, hubTool, rh.nodePath, hubEnv)
	if err != nil {
		h.logger.Printf("devicesvc: failed to restart local device hub: %v", err)
		h.mu.Lock()
		if h.hub == rh {
			h.hub = nil
		}
		h.mu.Unlock()
		return
	}
	h.mu.Lock()
	if h.stopped || h.hub != rh {
		h.mu.Unlock()
		replacement.cancel()
		return
	}
	h.hub = replacement
	h.mu.Unlock()
	go h.superviseHub(replacement, hubTool)
}

func (h *LocalHost) discoverHelpers(hubTool ToolPaths) HostHelpers {
	serveSimDist := filepath.Join(hubTool.InstallDir, "node_modules", DeviceHubPackage, "vendor", "serve-sim", "dist")
	ax := filepath.Join(serveSimDist, "simax", "serve-sim-ax-settings")
	cli := filepath.Join(serveSimDist, "serve-sim.js")
	var out HostHelpers
	if info, err := os.Stat(ax); err == nil && !info.IsDir() {
		out.ServeSimAxSettings = ax
	}
	if info, err := os.Stat(cli); err == nil && !info.IsDir() {
		out.ServeSimCLI = cli
	}
	return out
}

func (h *LocalHost) ensureHubLocked(ctx context.Context, onPhase PhaseCallback) (*runningLocalHub, error) {
	h.mu.Lock()
	h.stopped = false
	existing := h.hub
	h.mu.Unlock()

	if existing != nil && existing.isAlive() {
		return existing, nil
	}

	preEnv := h.hostEnv(ctx, "")
	nodePath, err := ResolveNodeExecutable(preEnv)
	if err != nil {
		return nil, err
	}
	hostEnv := h.hostEnv(ctx, nodePath)

	if !h.toolchain.IsDeviceHubInstalled() {
		if onPhase != nil {
			summary := h.Summary(ctx)
			var hubVer *kongproto.ToolVersion
			if summary.Tools != nil {
				hubVer = &summary.Tools.Hub
			}
			onPhase(kongproto.HostStatusInstalling, kongproto.ToolInstallMessage("device hub", hubVer))
		}
	}
	hubTool, err := h.toolchain.EnsureDeviceHub(ctx, hostEnv)
	if err != nil {
		return nil, err
	}
	if onPhase != nil {
		onPhase(kongproto.HostStatusStarting, "")
	}
	hubEnv := BuildHubEnvironment(ctx, hostEnv)
	rh, err := h.spawnHub(ctx, hubTool, nodePath, hubEnv)
	if err != nil {
		return nil, err
	}
	helpers := h.discoverHelpers(hubTool)
	h.mu.Lock()
	h.hub = rh
	h.helpers = helpers
	h.restartDelay = 0
	h.mu.Unlock()
	go h.superviseHub(rh, hubTool)
	return rh, nil
}

func (h *LocalHost) startAgentDaemonLocked(ctx context.Context, entryPath, nodePath string) (*AgentEndpoint, error) {
	stateDir := h.agentStateDir()
	_ = os.MkdirAll(stateDir, 0o700)

	if existing, ok := h.readDaemonFile(); ok {
		healthURL := fmt.Sprintf("http://127.0.0.1:%d/health", existing.HTTPPort)
		if waitForHTTPReady(ctx, h.httpClient, healthURL, 2*time.Second) == nil {
			return &AgentEndpoint{
				BaseURL:   fmt.Sprintf("http://127.0.0.1:%d", existing.HTTPPort),
				Token:     existing.Token,
				EntryPath: entryPath,
			}, nil
		}
		_ = os.Remove(h.daemonFilePath())
	}

	daemonEnv := h.hostEnv(ctx, nodePath)
	daemonEnv = deleteEnvValue(daemonEnv, "AGENT_DEVICE_DAEMON_BASE_URL", "AGENT_DEVICE_DAEMON_AUTH_TOKEN", "AGENT_DEVICE_CONFIG")
	daemonEnv = setEnvValue(daemonEnv, "AGENT_DEVICE_STATE_DIR", stateDir)
	daemonEnv = setEnvValue(daemonEnv, "AGENT_DEVICE_DAEMON_SERVER_MODE", "http")
	daemonEnv = setEnvValue(daemonEnv, "AGENT_DEVICE_DAEMON_IDLE_TIMEOUT_MS", "0")
	daemonEnv = setEnvValue(daemonEnv, "AGENT_DEVICE_NO_UPDATE_NOTIFIER", "1")
	daemonEnv = setEnvValue(daemonEnv, "FORCE_COLOR", "0")
	daemonEnv = setEnvValue(daemonEnv, "NO_COLOR", "1")

	cctx, cancel := context.WithTimeout(ctx, daemonReadyTimeout)
	defer cancel()
	cmd := childproc.Command(cctx, nodePath, entryPath, "devices", "--json")
	cmd.Env = daemonEnv
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	if df, ok := h.readDaemonFile(); ok {
		return &AgentEndpoint{
			BaseURL:   fmt.Sprintf("http://127.0.0.1:%d", df.HTTPPort),
			Token:     df.Token,
			EntryPath: entryPath,
		}, nil
	}
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if len(msg) > 500 {
			msg = msg[len(msg)-500:]
		}
		return nil, fmt.Errorf("agent-device daemon failed to start: %w (%s)", runErr, msg)
	}
	deadline := time.Now().Add(daemonReadyTimeout)
	for time.Now().Before(deadline) {
		if df, ok := h.readDaemonFile(); ok {
			return &AgentEndpoint{
				BaseURL:   fmt.Sprintf("http://127.0.0.1:%d", df.HTTPPort),
				Token:     df.Token,
				EntryPath: entryPath,
			}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(daemonPollInterval):
		}
	}
	return nil, errors.New("agent-device daemon did not publish daemon.json in time")
}

func (h *LocalHost) stopAgentDaemonLocked(ctx context.Context) {
	df, ok := h.readDaemonFile()
	if !ok {
		return
	}
	if df.PID > 0 && !isProcessAlive(df.PID) {
		_ = os.Remove(h.daemonFilePath())
		return
	}
	entry := h.toolchain.InstalledAgentDeviceEntry([]string{df.Version, AgentDeviceVersion})
	if entry == "" {
		return
	}
	hostEnv := h.hostEnv(ctx, "")
	nodePath, err := ResolveNodeExecutable(hostEnv)
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := childproc.Command(cctx, nodePath, entry, "daemon", "stop", "--state-dir", h.agentStateDir())
	cmd.Env = setEnvValue(hostEnv, "AGENT_DEVICE_NO_UPDATE_NOTIFIER", "1")
	_ = cmd.Run()
	_ = os.Remove(h.daemonFilePath())
}

func (h *LocalHost) runCmd(ctx context.Context, command string, args []string, opts RunOptions) RunResult {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	env := h.hostEnv(cctx, "")
	resolvedCmd := command
	if command == "emulator" {
		if sdkRoot := envValue(env, "ANDROID_HOME"); sdkRoot != "" {
			emu := "emulator"
			if runtime.GOOS == "windows" {
				emu = "emulator.exe"
			}
			resolvedCmd = filepath.Join(sdkRoot, "emulator", emu)
		}
	} else if p := resolveCommandInEnv(command, env); p != "" {
		resolvedCmd = p
	}
	cmd := childproc.Command(cctx, resolvedCmd, args...)
	cmd.Env = env
	if opts.Stdin != "" {
		cmd.Stdin = strings.NewReader(opts.Stdin)
	}
	maxBytes := opts.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = 4 * 1024 * 1024
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &stdout, max: maxBytes}
	cmd.Stderr = &limitedBuffer{buf: &stderr, max: maxBytes}
	err := cmd.Run()
	if err == nil {
		return RunResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: 0}
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return RunResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: 124}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return RunResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: exitErr.ExitCode()}
	}
	return RunResult{Stdout: stdout.String(), Stderr: err.Error(), Code: 127}
}

func (h *LocalHost) buildReady(rh *runningLocalHub, agent *AgentEndpoint, helpers HostHelpers) *HostReady {
	if rh == nil {
		return nil
	}
	r := &HostReady{
		HostID:      kongproto.LocalHostID,
		NodePath:    rh.nodePath,
		HubOrigin:   rh.origin,
		Run:         h.runCmd,
		Helpers:     helpers,
		AgentDevice: agent,
	}
	r.Devices = NewHubOperations(kongproto.LocalHostID, rh.origin, h.httpClient, h.runCmd, func(ctx context.Context, p kongproto.Platform) bool {
		return h.PlatformAvailability(ctx, p).Available
	})
	if agent != nil {
		ep := *agent
		r.ReleaseAgentSession = func(ctx context.Context, session string) error {
			return ReleaseAgentDeviceSession(ctx, h.httpClient, ep, session)
		}
	}
	return r
}

func (h *LocalHost) EnsureReady(ctx context.Context, onPhase PhaseCallback) (*HostReady, error) {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	rh, err := h.ensureHubLocked(ctx, onPhase)
	if err != nil {
		return nil, err
	}
	h.mu.RLock()
	agent := h.agent
	helpers := h.helpers
	h.mu.RUnlock()
	return h.buildReady(rh, agent, helpers), nil
}

func (h *LocalHost) EnsureAgentReady(ctx context.Context, onPhase PhaseCallback) (*HostReady, error) {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	rh, err := h.ensureHubLocked(ctx, onPhase)
	if err != nil {
		return nil, err
	}
	h.mu.RLock()
	existingAgent := h.agent
	helpers := h.helpers
	h.mu.RUnlock()

	if existingAgent != nil {
		ep, err := h.startAgentDaemonLocked(ctx, existingAgent.EntryPath, rh.nodePath)
		if err != nil {
			return nil, err
		}
		h.mu.Lock()
		h.agent = ep
		h.mu.Unlock()
		return h.buildReady(rh, ep, helpers), nil
	}

	if !h.toolchain.IsAgentDeviceInstalled() {
		if onPhase != nil {
			summary := h.Summary(ctx)
			var agentVer *kongproto.ToolVersion
			if summary.Tools != nil {
				agentVer = &summary.Tools.Agent
			}
			onPhase(kongproto.HostStatusInstalling, kongproto.ToolInstallMessage("agent tools", agentVer))
		}
	}
	hostEnv := h.hostEnv(ctx, rh.nodePath)
	agentTool, err := h.toolchain.EnsureAgentDevice(ctx, hostEnv)
	if err != nil {
		return nil, err
	}
	if onPhase != nil {
		onPhase(kongproto.HostStatusStarting, "")
	}
	ep, err := h.startAgentDaemonLocked(ctx, agentTool.EntryPath, rh.nodePath)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.agent = ep
	h.mu.Unlock()
	return h.buildReady(rh, ep, helpers), nil
}

func (h *LocalHost) Current() *HostReady {
	h.mu.RLock()
	rh := h.hub
	agent := h.agent
	helpers := h.helpers
	h.mu.RUnlock()
	if rh == nil || !rh.isAlive() {
		return nil
	}
	return h.buildReady(rh, agent, helpers)
}

func (h *LocalHost) StopAgent(ctx context.Context) {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	h.stopAgentDaemonLocked(ctx)
	h.mu.Lock()
	h.agent = nil
	h.mu.Unlock()
}

func (h *LocalHost) Stop(ctx context.Context) {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	h.mu.Lock()
	h.stopped = true
	rh := h.hub
	h.hub = nil
	h.agent = nil
	h.mu.Unlock()

	if rh != nil {
		rh.cancel()
		select {
		case <-rh.done:
		case <-time.After(3 * time.Second):
		}
		_ = os.Remove(h.hubStatePath())
	}
	h.stopAgentDaemonLocked(ctx)
}

type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (lb *limitedBuffer) Write(p []byte) (int, error) {
	if lb.max <= 0 {
		return lb.buf.Write(p)
	}
	rem := lb.max - lb.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = lb.buf.Write(p[:rem])
		} else {
			_, _ = lb.buf.Write(p)
		}
	}
	return len(p), nil
}
