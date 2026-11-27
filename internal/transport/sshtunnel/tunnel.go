package sshtunnel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/transport/sshagent"
	"kong/internal/transport/sshaskpass"
)

// ErrRemoteKongMissing indicates the SSH connection succeeded, but `kong` is not installed on the remote host yet.
var ErrRemoteKongMissing = errors.New("kong server binary is not installed on the remote host")

// Target represents a parsed `ssh://[user@]host[:port]` endpoint.
type Target struct {
	Raw           string `json:"raw"`
	User          string `json:"user,omitempty"`
	Host          string `json:"host"`
	Port          int    `json:"port,omitempty"`
	RemoteSocket  string `json:"remote_socket,omitempty"`
	IdentityAgent string `json:"identity_agent,omitempty"`
}

// Destination formats `[user@]host` suitable for passing to the `ssh` CLI.
func (t Target) Destination() string {
	if t.User != "" {
		return t.User + "@" + t.Host
	}
	return t.Host
}

// ParseTarget parses `ssh://[user@]host[:port][?socket=...&agent=...]` or bare `[user@]host`.
func ParseTarget(raw string) (Target, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Target{}, errors.New("empty ssh target")
	}
	if !strings.Contains(s, "://") {
		s = "ssh://" + s
	}
	u, err := url.Parse(s)
	if err != nil || !strings.EqualFold(u.Scheme, "ssh") || u.Hostname() == "" {
		return Target{}, fmt.Errorf("invalid ssh endpoint %q", raw)
	}
	var port int
	if p := u.Port(); p != "" {
		port, err = strconv.Atoi(p)
		if err != nil || port <= 0 || port > 65535 {
			return Target{}, fmt.Errorf("invalid ssh port in %q", raw)
		}
	}
	var user string
	if u.User != nil {
		user = u.User.Username()
	}
	q := u.Query()
	return Target{
		Raw:           raw,
		User:          user,
		Host:          u.Hostname(),
		Port:          port,
		RemoteSocket:  strings.TrimSpace(q.Get("socket")),
		IdentityAgent: strings.TrimSpace(q.Get("agent")),
	}, nil
}

// Options configures an OpenSSH private ControlMaster tunnel.
type Options struct {
	Endpoint       string
	HostLabel      string
	SSHAgent       string
	HelperExe      string
	SSHBinary      string // optional override for tests
	SSHConfigFile  string // optional -F override for hermetic tests
	KnownHostsFile string // optional UserKnownHostsFile override for hermetic tests
	IdentityFile   string // optional -i key override for hermetic tests
	RemotePATH     string // optional extra remote PATH prefix for hermetic tests
	ForceStdioMode bool   // force dial-stdio fallback even if -O forward would succeed
	AskpassHandler sshaskpass.PromptHandler
}

// Tunnel manages an isolated `/tmp/kong-ssh-<hash>/` ControlMaster mux and local forwarded Unix socket.
type Tunnel struct {
	target         Target
	dir            string
	muxSock        string
	localSock      string
	remoteSock     string
	remoteHostID   string
	mode           string // "forward" or "dial-stdio"
	sshBin         string
	baseSSHArgs    []string
	env            []string
	remoteStartCmd string
	broker         *sshaskpass.Broker
	stdioLn        net.Listener

	closeOnce sync.Once
	closedCh  chan struct{}
}

type remoteStartResult struct {
	Status struct {
		HostID     string `json:"host_id"`
		SocketPath string `json:"socket_path"`
		Endpoint   string `json:"endpoint"`
	} `json:"status"`
}

// Open establishes a private OpenSSH ControlMaster, starts/adopts the remote `kong` daemon,
// and exposes its Unix socket locally via `-O forward -L` (falling back to zero-reauth `dial-stdio`).
func Open(ctx context.Context, opts Options) (*Tunnel, error) {
	target, err := ParseTarget(opts.Endpoint)
	if err != nil {
		return nil, err
	}
	sshBin := strings.TrimSpace(opts.SSHBinary)
	if sshBin == "" {
		sshBin, err = exec.LookPath("ssh")
		if err != nil {
			return nil, fmt.Errorf("openssh client not found in PATH: %w", err)
		}
	}

	helperExe := strings.TrimSpace(opts.HelperExe)
	if helperExe == "" {
		helperExe = resolveHelperBinary()
	}

	dir, muxSock, localSock, broker, env, agentSock, err := prepareSSHTunnelWorkEnv(target, opts, helperExe)
	if err != nil {
		return nil, err
	}

	useControlMaster := runtime.GOOS != "windows"
	commonArgs := buildSSHTunnelCommonArgs(target, opts, agentSock, broker != nil, useControlMaster)
	t := &Tunnel{
		target:      target,
		dir:         dir,
		muxSock:     muxSock,
		localSock:   localSock,
		sshBin:      sshBin,
		baseSSHArgs: commonArgs,
		env:         env,
		broker:      broker,
		closedCh:    make(chan struct{}),
	}
	if !useControlMaster {
		t.muxSock = ""
	}

	remotePathPrefix := "$HOME/.local/share/kong/bin:$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin"
	if extraPath := strings.TrimSpace(opts.RemotePATH); extraPath != "" {
		remotePathPrefix = extraPath + ":" + remotePathPrefix
	}

	if err := t.startControlMasterAndServer(ctx, remotePathPrefix, useControlMaster); err != nil {
		_ = t.Close()
		return nil, err
	}
	if err := t.attachForwardOrStdio(ctx, opts, remotePathPrefix, useControlMaster); err != nil {
		_ = t.Close()
		return nil, err
	}
	return t, nil
}

func prepareSSHTunnelWorkEnv(target Target, opts Options, helperExe string) (dir, muxSock, localSock string, broker *sshaskpass.Broker, env []string, agentSock string, err error) {
	shortHash := shortHexHash(opts.Endpoint + "|" + strconv.FormatInt(time.Now().UnixNano(), 10))[:10]
	tmpBase := "/tmp"
	if runtime.GOOS == "windows" {
		tmpBase = os.TempDir()
	}
	dir = filepath.Join(tmpBase, "kong-ssh-"+shortHash)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", "", "", nil, nil, "", err
	}
	if runtime.GOOS != "windows" {
		if err = os.Chmod(dir, 0700); err != nil {
			_ = os.RemoveAll(dir)
			return "", "", "", nil, nil, "", err
		}
	}

	if opts.AskpassHandler != nil {
		broker, err = sshaskpass.NewBroker(helperExe, opts.AskpassHandler)
		if err != nil {
			_ = os.RemoveAll(dir)
			return "", "", "", nil, nil, "", err
		}
	}

	muxSock = filepath.Join(dir, "m.sock")
	localSock = filepath.Join(dir, "f.sock")

	agentSock = strings.TrimSpace(opts.SSHAgent)
	if agentSock == "" {
		agentSock = target.IdentityAgent
	}
	agentSock = sshagent.ExpandPath(agentSock)

	env = os.Environ()
	if agentSock != "" {
		env = replaceEnv(env, "SSH_AUTH_SOCK", agentSock)
	}
	if broker != nil {
		label := opts.HostLabel
		if label == "" {
			label = target.Destination()
		}
		env = broker.Env(env, label)
	}
	return dir, muxSock, localSock, broker, env, agentSock, nil
}

func buildSSHTunnelCommonArgs(target Target, opts Options, agentSock string, hasBroker, useControlMaster bool) []string {
	var commonArgs []string
	if opts.SSHConfigFile != "" {
		commonArgs = append(commonArgs, "-F", opts.SSHConfigFile)
	}
	if target.Port > 0 {
		commonArgs = append(commonArgs, "-p", strconv.Itoa(target.Port))
	}
	if opts.IdentityFile != "" {
		commonArgs = append(commonArgs, "-i", opts.IdentityFile)
	}
	if opts.KnownHostsFile != "" {
		commonArgs = append(commonArgs, "-o", "UserKnownHostsFile="+opts.KnownHostsFile)
	}
	if agentSock != "" {
		commonArgs = append(commonArgs, "-o", "IdentityAgent="+agentSock)
	}
	if !hasBroker {
		commonArgs = append(commonArgs, "-o", "BatchMode=yes")
	} else {
		commonArgs = append(commonArgs, "-o", "BatchMode=no")
	}
	commonArgs = append(commonArgs,
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
	)
	if useControlMaster {
		commonArgs = append(commonArgs,
			"-o", "ControlPersist=60s",
			"-o", "StreamLocalBindMask=0177",
			"-o", "StreamLocalBindUnlink=yes",
		)
	}
	return commonArgs
}

func (t *Tunnel) startControlMasterAndServer(ctx context.Context, remotePathPrefix string, useControlMaster bool) error {
	// Step 1: Establish ControlMaster (`-M -S muxSock`) AND run `kong server start --json` in a single round-trip!
	muxLog := filepath.Join(t.dir, "mux.log")
	remoteCmd := "sh -c " + shellSingleQuote(fmt.Sprintf(`PATH="%s:$PATH"; export PATH; unset KONG_SERVER_SOCK KONG_SERVER; if ! command -v kong >/dev/null 2>&1; then echo "KONG_ERR_MISSING_BINARY" >&2; exit 127; fi; kong server start --json`, remotePathPrefix))
	masterArgs := append([]string{}, t.baseSSHArgs...)
	if useControlMaster {
		masterArgs = append(masterArgs, "-M", "-S", t.muxSock, "-E", muxLog, t.target.Destination(), remoteCmd)
	} else {
		masterArgs = append(masterArgs, "-E", muxLog, t.target.Destination(), remoteCmd)
	}

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, t.sshBin, masterArgs...)
	hideCmdWindow(cmd)
	cmd.Env = t.env
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if runErr := cmd.Run(); runErr != nil {
		muxLogBytes, _ := os.ReadFile(muxLog)
		errText := strings.TrimSpace(stderr.String() + "\n" + string(muxLogBytes))
		if strings.Contains(errText, "KONG_ERR_MISSING_BINARY") {
			return fmt.Errorf("%w (%s)", ErrRemoteKongMissing, t.target.Destination())
		}
		if errText != "" {
			return fmt.Errorf("ssh %s: %s", t.target.Destination(), errText)
		}
		return fmt.Errorf("ssh %s: %w", t.target.Destination(), runErr)
	}

	remoteSock := t.target.RemoteSocket
	var parsedStart remoteStartResult
	if err := json.Unmarshal(extractLastJSONLine(stdout.Bytes()), &parsedStart); err == nil {
		if remoteSock == "" {
			remoteSock = strings.TrimSpace(parsedStart.Status.SocketPath)
		}
		t.remoteHostID = strings.TrimSpace(parsedStart.Status.HostID)
	}
	if remoteSock == "" {
		return fmt.Errorf("remote kong server on %s did not report a socket_path (output: %s)", t.target.Destination(), strings.TrimSpace(stdout.String()))
	}
	t.remoteSock = remoteSock
	return nil
}

func (t *Tunnel) attachForwardOrStdio(ctx context.Context, opts Options, remotePathPrefix string, useControlMaster bool) error {
	// Step 2: Request local Unix stream forwarding (`-O forward -L localSock:remoteSock`), falling back to `dial-stdio` if disabled!
	if useControlMaster && !opts.ForceStdioMode {
		fwdArgs := append([]string{}, t.baseSSHArgs...)
		fwdArgs = append(fwdArgs,
			"-S", t.muxSock,
			"-O", "forward",
			"-o", "ExitOnForwardFailure=yes",
			"-L", t.localSock+":"+t.remoteSock,
			t.target.Destination(),
		)
		fwdCmd := exec.CommandContext(ctx, t.sshBin, fwdArgs...)
		hideCmdWindow(fwdCmd)
		fwdCmd.Env = t.env
		if fwdErr := fwdCmd.Run(); fwdErr == nil {
			if probeForwardedSocket(ctx, t.localSock) == nil {
				t.mode = "forward"
				return nil
			}
			_ = os.Remove(t.localSock)
		}
	}

	if err := t.startStdioBridge(remotePathPrefix); err != nil {
		return err
	}
	t.mode = "dial-stdio"
	return nil
}

// LocalSocketPath returns the local `0600` Unix socket bridged to the remote `kongd` socket.
func (t *Tunnel) LocalSocketPath() string { return t.localSock }

// LocalEndpoint returns `unix://<LocalSocketPath>`.
func (t *Tunnel) LocalEndpoint() string { return "unix://" + t.localSock }

// RemoteSocketPath returns the discovered Unix socket path on the remote host.
func (t *Tunnel) RemoteSocketPath() string { return t.remoteSock }

// RemoteHostID returns the remote server's `host_id` reported during `kong server start --json`.
func (t *Tunnel) RemoteHostID() string { return t.remoteHostID }

// Mode returns `"forward"` (native OpenSSH `-L` streamlocal) or `"dial-stdio"` (zero-reauth mux stdio bridge).
func (t *Tunnel) Mode() string { return t.mode }

// Close tears down any local stdio bridge, instructs the private ControlMaster to exit,
// closes the askpass broker, and removes `/tmp/kong-ssh-*`.
func (t *Tunnel) Close() error {
	t.closeOnce.Do(func() {
		close(t.closedCh)
		if t.stdioLn != nil {
			_ = t.stdioLn.Close()
		}
		if t.muxSock != "" {
			if _, err := os.Lstat(t.muxSock); err == nil {
				exitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				exitArgs := append([]string{}, t.baseSSHArgs...)
				exitArgs = append(exitArgs, "-S", t.muxSock, "-O", "exit", t.target.Destination())
				cmd := exec.CommandContext(exitCtx, t.sshBin, exitArgs...)
				hideCmdWindow(cmd)
				cmd.Env = t.env
				_ = cmd.Run()
				cancel()
			}
		}
		if t.broker != nil {
			_ = t.broker.Close()
		}
		if t.dir != "" {
			_ = os.RemoveAll(t.dir)
		}
	})
	return nil
}

func (t *Tunnel) startStdioBridge(remotePathPrefix string) error {
	_ = os.Remove(t.localSock)
	ln, err := net.Listen("unix", t.localSock)
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(t.localSock, 0600); err != nil {
			_ = ln.Close()
			return err
		}
	}
	t.stdioLn = ln

	remoteDialCmd := "sh -c " + shellSingleQuote(fmt.Sprintf(`PATH="%s:$PATH"; export PATH; exec kong __internal dial-stdio --socket %s`, remotePathPrefix, shellSingleQuote(t.remoteSock)))
	go func() {
		for {
			conn, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go t.serveStdioConn(conn, remoteDialCmd)
		}
	}()
	return nil
}

func (t *Tunnel) serveStdioConn(conn net.Conn, remoteDialCmd string) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		select {
		case <-t.closedCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	args := append([]string{}, t.baseSSHArgs...)
	if t.muxSock != "" {
		args = append(args, "-S", t.muxSock)
	}
	args = append(args, "-T", t.target.Destination(), remoteDialCmd)
	cmd := exec.CommandContext(ctx, t.sshBin, args...)
	hideCmdWindow(cmd)
	cmd.Env = t.env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		return
	}

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(stdin, conn)
		_ = stdin.Close()
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, stdout)
		if uc, ok := conn.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	drainTimer := time.NewTimer(1500 * time.Millisecond)
	select {
	case <-done:
	case <-drainTimer.C:
	}
	drainTimer.Stop()
	cancel()
	_ = cmd.Wait()
}

// RunDialStdio implements `kong __internal dial-stdio --socket <path>` on the remote host,
// bridging `stdin`/`stdout` directly to the remote `kongd` Unix domain socket.
func RunDialStdio(sockPath string, in io.Reader, out io.Writer) error {
	clean := strings.TrimSpace(sockPath)
	if clean == "" {
		return errors.New("--socket is required")
	}
	conn, err := net.DialTimeout("unix", clean, 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(conn, in)
		if uc, ok := conn.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(out, conn)
	}()
	wg.Wait()
	return nil
}

func probeForwardedSocket(ctx context.Context, sockPath string) error {
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, "http://localhost/api/status", nil)
	if err != nil {
		return err
	}
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 1500 * time.Millisecond}).DialContext(dCtx, "unix", sockPath)
		},
	}
	defer tr.CloseIdleConnections()
	hc := &http.Client{
		Transport: tr,
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("probe status %d", resp.StatusCode)
	}
	return nil
}

func resolveHelperBinary() string {
	exe, err := os.Executable()
	if err != nil {
		return "kong"
	}
	if filepath.Base(filepath.Dir(exe)) == "MacOS" {
		helper := filepath.Join(filepath.Dir(filepath.Dir(exe)), "Helpers", "kong")
		if st, sErr := os.Stat(helper); sErr == nil && !st.IsDir() {
			return helper
		}
	}
	return exe
}

func extractLastJSONLine(raw []byte) []byte {
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed := bytes.TrimSpace(lines[i])
		if len(trimmed) > 0 && trimmed[0] == '{' {
			return trimmed
		}
	}
	return bytes.TrimSpace(raw)
}

func shortHexHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func replaceEnv(base []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+val)
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
