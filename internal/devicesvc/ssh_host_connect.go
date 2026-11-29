//go:build !ios && !android

package devicesvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"net"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (h *SSHHost) runRemote(ctx context.Context, command string, args []string, opts RunOptions) RunResult {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return RunResult{Stderr: "ssh not found", Code: 127}
	}
	quoted := make([]string, 0, len(args)+1)
	quoted = append(quoted, quoteRemoteArg(command))
	for _, a := range args {
		quoted = append(quoted, quoteRemoteArg(a))
	}
	script := fmt.Sprintf(`cd "$HOME/.kong/device/hosts/%s" && exec %s`, h.owner, strings.Join(quoted, " "))
	sshArgs := append(sshBaseArgs(h.cfg), h.cfg.Target, "sh", "-c", quoteRemoteArg(remoteDeviceEnvPrefix+script))
	cmd := exec.CommandContext(cctx, sshBin, sshArgs...)
	if opts.Stdin != "" {
		cmd.Stdin = strings.NewReader(opts.Stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	if err == nil {
		return RunResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: 0}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return RunResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: exitErr.ExitCode()}
	}
	return RunResult{Stdout: stdout.String(), Stderr: err.Error(), Code: 127}
}

func (h *SSHHost) closeTunnelLocked() {
	if h.tunnelStdin != nil {
		_ = h.tunnelStdin.Close()
		h.tunnelStdin = nil
	}
	if h.tunnelStop != nil {
		h.tunnelStop()
		h.tunnelStop = nil
	}
	if h.tunnelDone != nil {
		select {
		case <-h.tunnelDone:
		case <-time.After(2 * time.Second):
		}
		h.tunnelDone = nil
	}
	h.tunnelCmd = nil
	h.mu.Lock()
	h.ready = nil
	h.mu.Unlock()
}

func (h *SSHHost) connectLocked(ctx context.Context) (*HostReady, error) {
	h.activated = true
	mode := "start"
	if h.wantsAgent {
		mode = "agent-start"
	}
	raw, err := runSSHBootstrap(ctx, h.cfg, h.owner, mode)
	if err != nil {
		return nil, err
	}
	if h.onStatus != nil {
		h.onStatus(kongproto.HostStatusStarting, "")
	}
	var started sshStartedPayload
	if err := json.Unmarshal([]byte(raw), &started); err != nil {
		return nil, fmt.Errorf("failed reading SSH host endpoints: %w", err)
	}
	h.mu.Lock()
	h.summary.Platforms = started.Platforms
	h.summary.Tools = started.Tools
	h.summary.HubInstalled = true
	if h.wantsAgent {
		h.summary.AgentDeviceInstalled = true
	}
	h.mu.Unlock()

	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return nil, errors.New("ssh executable was not found")
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		hubPort, pErr := reserveLoopbackPort()
		if pErr != nil {
			return nil, pErr
		}
		daemonPort := 0
		if started.DaemonPort > 0 {
			daemonPort, pErr = reserveLoopbackPort()
			if pErr != nil {
				return nil, pErr
			}
		}
		fwdArgs := append(sshBaseArgs(h.cfg),
			"-o", "ExitOnForwardFailure=yes",
			"-o", "ControlMaster=no",
			"-o", "ControlPath=none",
			"-o", "ControlPersist=no",
			"-o", "ServerAliveInterval=10",
			"-o", "ServerAliveCountMax=3",
			"-T",
			"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", hubPort, started.HubPort),
		)
		if daemonPort > 0 {
			fwdArgs = append(fwdArgs, "-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", daemonPort, started.DaemonPort))
		}
		fwdArgs = append(fwdArgs, h.cfg.Target, "sh", "-c", quoteRemoteArg("exec cat >/dev/null"))

		tCtx, tCancel := context.WithCancel(context.Background())
		//archlint:allow ARCH-SUBPROC bounded retry loop for SSH forward tunnel
		cmd := exec.CommandContext(tCtx, sshBin, fwdArgs...)
		stdinPipe, pErr := cmd.StdinPipe()
		if pErr != nil {
			tCancel()
			return nil, pErr
		}
		var stderr bytes.Buffer
		cmd.Stderr = &limitedBuffer{buf: &stderr, max: 2048}
		cmd.Stdout = io.Discard
		if err := cmd.Start(); err != nil {
			_ = stdinPipe.Close()
			tCancel()
			lastErr = err
			continue
		}
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()

		hubOrigin := fmt.Sprintf("http://127.0.0.1:%d", hubPort)
		if err := waitForHTTPReady(ctx, h.httpClient, hubOrigin+"/readyz", 15*time.Second); err != nil {
			_ = stdinPipe.Close()
			tCancel()
			<-done
			lastErr = fmt.Errorf("SSH forward hub failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
			continue
		}
		var agentEP *AgentEndpoint
		if daemonPort > 0 && started.Token != "" && started.EntryPath != "" {
			baseURL := fmt.Sprintf("http://127.0.0.1:%d", daemonPort)
			if err := waitForHTTPReady(ctx, h.httpClient, baseURL+"/health", 15*time.Second); err != nil {
				_ = stdinPipe.Close()
				tCancel()
				<-done
				lastErr = fmt.Errorf("SSH forward agent daemon failed: %w", err)
				continue
			}
			agentEP = &AgentEndpoint{
				BaseURL:   baseURL,
				Token:     started.Token,
				EntryPath: started.EntryPath,
			}
		}

		ready := &HostReady{
			HostID:    h.cfg.ID,
			NodePath:  started.NodePath,
			HubOrigin: hubOrigin,
			Run:       h.runRemote,
			Helpers: HostHelpers{
				ServeSimAxSettings: started.Helpers.ServeSimAxSettings,
				ServeSimCLI:        started.Helpers.ServeSimCLI,
			},
			AgentDevice: agentEP,
		}
		ready.Devices = NewHubOperations(h.cfg.ID, hubOrigin, h.httpClient, h.runRemote, func(c context.Context, p kongproto.Platform) bool {
			h.mu.RLock()
			for _, pa := range h.summary.Platforms {
				if pa.Platform == p && pa.Available {
					h.mu.RUnlock()
					return true
				}
			}
			h.mu.RUnlock()
			return h.PlatformAvailability(c, p).Available
		})
		if agentEP != nil {
			ep := *agentEP
			ready.ReleaseAgentSession = func(c context.Context, session string) error {
				return ReleaseAgentDeviceSession(c, h.httpClient, ep, session)
			}
		}

		h.tunnelCmd = cmd
		h.tunnelStdin = stdinPipe
		h.tunnelDone = done
		h.tunnelStop = tCancel
		h.mu.Lock()
		h.ready = ready
		h.mu.Unlock()
		if h.onStatus != nil {
			h.onStatus(kongproto.HostStatusReady, "")
		}
		go h.monitorTunnel(done, ready)
		return ready, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("SSH port forwarding failed")
}

func (h *SSHHost) monitorTunnel(done chan struct{}, ready *HostReady) {
	ticker := time.NewTicker(sshProbeInterval)
	defer ticker.Stop()
	misses := 0
	for {
		select {
		case <-done:
			goto reconnect
		case <-ticker.C:
			h.mu.RLock()
			cur := h.ready
			stopped := h.stopped
			h.mu.RUnlock()
			if stopped || cur != ready {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			okHub := waitForHTTPReady(ctx, h.httpClient, ready.HubOrigin+"/readyz", 4*time.Second) == nil
			okAgent := true
			if ready.AgentDevice != nil {
				okAgent = waitForHTTPReady(ctx, h.httpClient, ready.AgentDevice.BaseURL+"/health", 4*time.Second) == nil
			}
			cancel()
			if okHub && okAgent {
				misses = 0
			} else {
				misses++
				if misses >= sshUnhealthyProbeLimit {
					goto reconnect
				}
			}
		}
	}

reconnect:
	h.mu.RLock()
	stopped := h.stopped
	same := h.ready == ready
	h.mu.RUnlock()
	if stopped || !same {
		return
	}
	if h.onStatus != nil {
		h.onStatus(kongproto.HostStatusStarting, "Reconnecting to device host…")
	}
	h.opMu.Lock()
	h.closeTunnelLocked()
	h.opMu.Unlock()

	delay := time.Second
	for {
		time.Sleep(delay)
		h.opMu.Lock()
		h.mu.RLock()
		if h.stopped || h.ready != nil {
			h.mu.RUnlock()
			h.opMu.Unlock()
			return
		}
		h.mu.RUnlock()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		_, err := h.connectLocked(ctx)
		cancel()
		h.opMu.Unlock()
		if err == nil {
			return
		}
		if h.onStatus != nil {
			h.onStatus(kongproto.HostStatusFailed, err.Error())
		}
		delay = min(delay*2, 30*time.Second)
	}
}

func (h *SSHHost) EnsureReady(ctx context.Context, onPhase PhaseCallback) (*HostReady, error) {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	h.mu.Lock()
	h.stopped = false
	cur := h.ready
	h.mu.Unlock()
	if cur != nil {
		return cur, nil
	}
	s, err := h.Inspect(ctx)
	if err != nil {
		return nil, err
	}
	if onPhase != nil {
		if s.HubInstalled {
			onPhase(kongproto.HostStatusStarting, "")
		} else {
			var hubVer *kongproto.ToolVersion
			if s.Tools != nil {
				hubVer = &s.Tools.Hub
			}
			onPhase(kongproto.HostStatusInstalling, kongproto.ToolInstallMessage("device hub", hubVer))
		}
	}
	return h.connectLocked(ctx)
}

func (h *SSHHost) EnsureAgentReady(ctx context.Context, onPhase PhaseCallback) (*HostReady, error) {
	if _, err := h.EnsureReady(ctx, onPhase); err != nil {
		return nil, err
	}
	h.opMu.Lock()
	defer h.opMu.Unlock()
	if h.ready != nil && h.ready.AgentDevice != nil {
		return h.ready, nil
	}
	h.mu.RLock()
	s := h.summary
	h.mu.RUnlock()
	if onPhase != nil {
		if s.AgentDeviceInstalled {
			onPhase(kongproto.HostStatusStarting, "")
		} else {
			var agentVer *kongproto.ToolVersion
			if s.Tools != nil {
				agentVer = &s.Tools.Agent
			}
			onPhase(kongproto.HostStatusInstalling, kongproto.ToolInstallMessage("agent tools", agentVer))
		}
	}
	h.wantsAgent = true
	h.closeTunnelLocked()
	return h.connectLocked(ctx)
}

func (h *SSHHost) Current() *HostReady {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.ready
}

func (h *SSHHost) StopAgent(ctx context.Context) {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	if !h.wantsAgent && (h.ready == nil || h.ready.AgentDevice == nil) {
		return
	}
	h.wantsAgent = false
	h.closeTunnelLocked()
	_, _ = runSSHBootstrap(ctx, h.cfg, h.owner, "stop-agent")
}

func (h *SSHHost) Stop(ctx context.Context) {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	h.mu.Lock()
	h.stopped = true
	h.mu.Unlock()
	h.closeTunnelLocked()
	if h.activated {
		_, _ = runSSHBootstrap(ctx, h.cfg, h.owner, "stop")
		h.activated = false
	}
	h.wantsAgent = false
}

// ValidateSSHHostConfig validates an SSH host configuration before saving.
func ValidateSSHHostConfig(cfg kongproto.SSHHostConfig) error {
	if strings.TrimSpace(cfg.ID) == "" || cfg.ID == kongproto.LocalHostID {
		return fmt.Errorf("invalid SSH host id %q", cfg.ID)
	}
	if strings.TrimSpace(cfg.Label) == "" {
		return errors.New("SSH host label is required")
	}
	target := strings.TrimSpace(cfg.Target)
	if target == "" || strings.HasPrefix(target, "-") || strings.ContainsAny(target, " \t\r\n") {
		return fmt.Errorf("invalid SSH target %q", cfg.Target)
	}
	if cfg.Port < 0 || cfg.Port > 65535 {
		return fmt.Errorf("invalid SSH port %d", cfg.Port)
	}
	return nil
}

// Ensure filepath is used if needed for identity file normalization.
func normalizeSSHHostConfig(cfg kongproto.SSHHostConfig) kongproto.SSHHostConfig {
	cfg.Kind = "ssh"
	cfg.ID = strings.TrimSpace(cfg.ID)
	cfg.Label = strings.TrimSpace(cfg.Label)
	cfg.Target = strings.TrimSpace(cfg.Target)
	if p := strings.TrimSpace(cfg.IdentityFile); p != "" {
		cfg.IdentityFile = filepath.Clean(p)
	} else {
		cfg.IdentityFile = ""
	}
	return cfg
}

// parseSSHConfigOutput parses `ssh -G` output lines into a lowercase key -> value map.
func parseSSHConfigOutput(stdout string) map[string]string {
	cfg := make(map[string]string)
	for _, line := range strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(key))
		if _, exists := cfg[k]; !exists {
			cfg[k] = strings.TrimSpace(val)
		}
	}
	return cfg
}

func normalizeIPString(raw string) (netip.Addr, bool) {
	s := strings.TrimSpace(raw)
	if i := strings.IndexByte(s, '%'); i >= 0 {
		s = s[:i]
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func localInterfaceAddresses() map[netip.Addr]struct{} {
	out := make(map[netip.Addr]struct{})
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip == nil {
			continue
		}
		if addr, ok := normalizeIPString(ip.String()); ok {
			out[addr] = struct{}{}
		}
	}
	return out
}

func isLocalSSHConfig(
	sshCfg map[string]string,
	resolve func(host string) []string,
	localAddrs map[netip.Addr]struct{},
) bool {
	// A non-default port or a proxy/jump host can lead to a different machine.
	if sshCfg["port"] != "22" {
		return false
	}
	for _, key := range []string{"proxycommand", "proxyjump"} {
		if v, ok := sshCfg[key]; ok && v != "" && !strings.EqualFold(v, "none") {
			return false
		}
	}
	host := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(sshCfg["hostname"]), "["), "]")
	if host == "" {
		return false
	}
	var addrs []string
	if _, ok := normalizeIPString(host); ok {
		addrs = []string{host}
	} else if resolve != nil {
		addrs = resolve(host)
	}
	if len(addrs) == 0 {
		return false
	}
	for _, raw := range addrs {
		addr, ok := normalizeIPString(raw)
		if !ok {
			return false
		}
		if addr.IsLoopback() {
			continue
		}
		if _, match := localAddrs[addr]; !match {
			return false
		}
	}
	return true
}

// IsLocalSSHHost returns true if the configured SSH host resolves directly to
// the current machine on port 22 without ProxyCommand/ProxyJump, matching T3 Code's
// localSshDeviceHost deduplication.
func IsLocalSSHHost(ctx context.Context, cfg kongproto.SSHHostConfig) bool {
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"-G"}
	if cfg.Port > 0 {
		args = append(args, "-p", strconv.Itoa(cfg.Port))
	}
	if strings.TrimSpace(cfg.IdentityFile) != "" {
		args = append(args, "-i", strings.TrimSpace(cfg.IdentityFile))
	}
	args = append(args, cfg.Target)
	out, err := exec.CommandContext(cctx, sshBin, args...).Output()
	if err != nil {
		return false
	}
	parsed := parseSSHConfigOutput(string(out))
	resolve := func(host string) []string {
		dctx, dcancel := context.WithTimeout(ctx, 2*time.Second)
		defer dcancel()
		ips, err := net.DefaultResolver.LookupIPAddr(dctx, host)
		if err != nil {
			return nil
		}
		res := make([]string, 0, len(ips))
		for _, ip := range ips {
			res = append(res, ip.IP.String())
		}
		return res
	}
	return isLocalSSHConfig(parsed, resolve, localInterfaceAddresses())
}
