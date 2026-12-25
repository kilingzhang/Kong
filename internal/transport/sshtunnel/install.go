package sshtunnel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"kong/internal/silence"
	"kong/internal/transport/sshagent"
	"kong/internal/transport/sshaskpass"
)

const (
	EnvReleaseBaseURL     = "KONG_RELEASE_BASE_URL"
	defaultReleaseBaseURL = "https://github.com/kilingzhang/Kong/releases/download"
)

// InstallOptions configures `kong server install ssh://user@host`.
type InstallOptions struct {
	Endpoint       string
	Version        string
	TarballPath    string // optional offline tarball override (`--tarball FILE`)
	ReleaseBaseURL string // optional base URL override (`https://.../releases/download`)
	SSHAgent       string
	HelperExe      string
	SSHBinary      string
	SSHConfigFile  string
	KnownHostsFile string
	IdentityFile   string
	AskpassHandler sshaskpass.PromptHandler
}

// InstallResult reports the outcome of installing `kong` on a remote SSH host.
type InstallResult struct {
	Endpoint      string `json:"endpoint"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	Version       string `json:"version"`
	RemoteBin     string `json:"remote_bin"`
	ServiceKind   string `json:"service_kind"` // "systemd-user", "launchd", or "daemon"
	HostID        string `json:"host_id,omitempty"`
	RemoteSocket  string `json:"remote_socket,omitempty"`
	TarballSHA256 string `json:"tarball_sha256"`
}

// installSilence is how long an install may go without progress: signing in,
// a piece of the download or of the upload, the start on the other computer.
const installSilence = 2 * time.Minute

// Install deploys the matching `kong-server-<ver>-<os>-<arch>.tar.gz` bundle over SSH
// into `~/.local/share/kong`, configures `systemd --user` or `launchd` when available,
// and starts/verifies the remote `kong` daemon.
func Install(ctx context.Context, opts InstallOptions) (InstallResult, error) {
	target, err := ParseTarget(opts.Endpoint)
	if err != nil {
		return InstallResult{}, err
	}
	version := strings.TrimPrefix(strings.TrimSpace(opts.Version), "v")
	if version == "" {
		version = "0.2.12"
	}
	ctx, heard, stop := silence.Watch(ctx, installSilence)
	defer stop()

	sshBin := strings.TrimSpace(opts.SSHBinary)
	if sshBin == "" {
		sshBin, err = exec.LookPath("ssh")
		if err != nil {
			return InstallResult{}, fmt.Errorf("openssh client not found: %w", err)
		}
	}
	helperExe := strings.TrimSpace(opts.HelperExe)
	if helperExe == "" {
		helperExe = resolveHelperBinary()
	}

	var broker *sshaskpass.Broker
	if opts.AskpassHandler != nil {
		broker, err = sshaskpass.NewBroker(helperExe, opts.AskpassHandler)
		if err != nil {
			return InstallResult{}, err
		}
		defer broker.Close()
	}

	env := os.Environ()
	agentSock := sshagent.ExpandPath(firstNonEmpty(opts.SSHAgent, target.IdentityAgent))
	if agentSock != "" {
		env = replaceEnv(env, "SSH_AUTH_SOCK", agentSock)
	}
	if broker != nil {
		env = broker.Env(env, target.Destination())
	}

	var sshArgs []string
	if opts.SSHConfigFile != "" {
		sshArgs = append(sshArgs, "-F", opts.SSHConfigFile)
	}
	if target.Port > 0 {
		sshArgs = append(sshArgs, "-p", strconv.Itoa(target.Port))
	}
	if opts.IdentityFile != "" {
		sshArgs = append(sshArgs, "-i", opts.IdentityFile)
	}
	if opts.KnownHostsFile != "" {
		sshArgs = append(sshArgs, "-o", "UserKnownHostsFile="+opts.KnownHostsFile)
	}
	if agentSock != "" {
		sshArgs = append(sshArgs, "-o", "IdentityAgent="+agentSock)
	}
	if broker == nil {
		sshArgs = append(sshArgs, "-o", "BatchMode=yes")
	} else {
		sshArgs = append(sshArgs, "-o", "BatchMode=no")
	}

	// Open a short-lived ControlMaster for the install session on Unix so multi-step probe + upload authenticates once!
	useControlMaster := runtime.GOOS != "windows"
	tempRoot := "/tmp"
	if runtime.GOOS == "windows" {
		tempRoot = ""
	}
	muxDir, err := os.MkdirTemp(tempRoot, "kong-inst-*")
	if err != nil {
		return InstallResult{}, err
	}
	defer os.RemoveAll(muxDir)
	if runtime.GOOS != "windows" {
		_ = os.Chmod(muxDir, 0700)
	}
	muxSock := filepath.Join(muxDir, "m.sock")
	muxLog := filepath.Join(muxDir, "mux.log")
	if useControlMaster {
		sshArgs = append(sshArgs, "-o", "ControlMaster=auto", "-o", "ControlPersist=30s", "-S", muxSock, "-E", muxLog)
		defer func() {
			exitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			cmd := exec.CommandContext(exitCtx, sshBin, "-S", muxSock, "-O", "exit", target.Destination())
			hideCmdWindow(cmd)
			cmd.Env = env
			_ = cmd.Run()
		}()
	} else {
		sshArgs = append(sshArgs, "-E", muxLog)
	}

	// 1. Probe remote OS & Arch (`uname -s` / `uname -m`).
	probeArgs := append([]string{}, sshArgs...)
	probeArgs = append(probeArgs, target.Destination(), "sh -c 'uname -s; uname -m'")
	var probeOut, probeErr bytes.Buffer
	probeCmd := exec.CommandContext(ctx, sshBin, probeArgs...)
	hideCmdWindow(probeCmd)
	probeCmd.Env = env
	probeCmd.Stdout = &probeOut
	probeCmd.Stderr = &probeErr
	if err := probeCmd.Run(); err != nil {
		muxLogBytes, _ := os.ReadFile(muxLog)
		msg := strings.TrimSpace(probeErr.String() + "\n" + string(muxLogBytes))
		if msg == "" {
			msg = err.Error()
		}
		return InstallResult{}, fmt.Errorf("probe %s: %s", target.Destination(), msg)
	}
	remoteOS, remoteArch, err := normalizeRemoteUname(probeOut.String())
	if err != nil {
		return InstallResult{}, err
	}

	// 2. Resolve or download + SHA-256 verify tarball.
	heard()
	tarballBytes, tarballSHA, err := loadVerifiedServerTarball(ctx, heard, opts, version, remoteOS, remoteArch)
	if err != nil {
		return InstallResult{}, err
	}

	// 3. Stream tarball to remote `~/.local/share/kong/releases/<version>`, link `~/.local/share/kong/bin/kong`,
	//    install user service when available, and run `kong server start --json`.
	installScript := "sh -c " + shellSingleQuote(buildRemoteInstallScript(version, remoteOS))
	deployArgs := append([]string{}, sshArgs...)
	deployArgs = append(deployArgs, target.Destination(), installScript)

	var deployOut, deployErr bytes.Buffer
	deployCmd := exec.CommandContext(ctx, sshBin, deployArgs...)
	hideCmdWindow(deployCmd)
	deployCmd.Env = env
	deployCmd.Stdin = silence.Reader(bytes.NewReader(tarballBytes), heard)
	deployCmd.Stdout = &deployOut
	deployCmd.Stderr = &deployErr
	if err := deployCmd.Run(); err != nil {
		msg := strings.TrimSpace(deployErr.String())
		if msg == "" {
			msg = err.Error()
		}
		return InstallResult{}, fmt.Errorf("deploy to %s: %s", target.Destination(), msg)
	}

	// Parse final JSON output line(s) emitted by install script.
	rawLines := bytes.Split(bytes.TrimSpace(deployOut.Bytes()), []byte("\n"))
	var serviceKind, remoteBin string
	var startInfo remoteStartResult
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(string(line))
		switch {
		case strings.HasPrefix(trimmed, "KONG_SERVICE_KIND="):
			serviceKind = strings.TrimPrefix(trimmed, "KONG_SERVICE_KIND=")
		case strings.HasPrefix(trimmed, "KONG_REMOTE_BIN="):
			remoteBin = strings.TrimPrefix(trimmed, "KONG_REMOTE_BIN=")
		case strings.HasPrefix(trimmed, "{"):
			_ = json.Unmarshal([]byte(trimmed), &startInfo)
		}
	}
	if serviceKind == "" {
		serviceKind = "daemon"
	}

	return InstallResult{
		Endpoint:      "ssh://" + target.Destination(),
		OS:            remoteOS,
		Arch:          remoteArch,
		Version:       version,
		RemoteBin:     remoteBin,
		ServiceKind:   serviceKind,
		HostID:        startInfo.Status.HostID,
		RemoteSocket:  startInfo.Status.SocketPath,
		TarballSHA256: tarballSHA,
	}, nil
}

func normalizeRemoteUname(raw string) (string, string, error) {
	lines := strings.Fields(raw)
	if len(lines) < 2 {
		return "", "", fmt.Errorf("unexpected uname output %q", strings.TrimSpace(raw))
	}
	var goos, goarch string
	switch strings.ToLower(lines[0]) {
	case "linux":
		goos = "linux"
	case "darwin":
		goos = "darwin"
	default:
		return "", "", fmt.Errorf("unsupported remote OS %q", lines[0])
	}
	switch strings.ToLower(lines[1]) {
	case "x86_64", "amd64":
		goarch = "amd64"
	case "aarch64", "arm64":
		goarch = "arm64"
	default:
		return "", "", fmt.Errorf("unsupported remote architecture %q", lines[1])
	}
	return goos, goarch, nil
}

func loadVerifiedServerTarball(ctx context.Context, heard func(), opts InstallOptions, version, goos, goarch string) ([]byte, string, error) {
	if p := strings.TrimSpace(opts.TarballPath); p != "" {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, "", fmt.Errorf("read tarball %s: %w", p, err)
		}
		sum := sha256.Sum256(data)
		return data, hex.EncodeToString(sum[:]), nil
	}

	archiveName := fmt.Sprintf("kong-server-%s-%s-%s.tar.gz", version, goos, goarch)
	baseURL := strings.TrimRight(firstNonEmpty(opts.ReleaseBaseURL, os.Getenv(EnvReleaseBaseURL), defaultReleaseBaseURL), "/")
	tag := "v" + strings.TrimPrefix(version, "v")

	hc := &http.Client{}
	sumsURL := fmt.Sprintf("%s/%s/SHA256SUMS", baseURL, tag)
	sumsBytes, err := httpGetBytes(ctx, heard, hc, sumsURL, 1<<20)
	if err != nil {
		return nil, "", fmt.Errorf("fetch %s: %w", sumsURL, err)
	}
	expectedSHA := findSHA256ForAsset(string(sumsBytes), archiveName)
	if expectedSHA == "" {
		return nil, "", fmt.Errorf("asset %s not listed in %s", archiveName, sumsURL)
	}

	tarURL := fmt.Sprintf("%s/%s/%s", baseURL, tag, archiveName)
	tarBytes, err := httpGetBytes(ctx, heard, hc, tarURL, 128<<20)
	if err != nil {
		return nil, "", fmt.Errorf("download %s: %w", tarURL, err)
	}
	sum := sha256.Sum256(tarBytes)
	gotSHA := hex.EncodeToString(sum[:])
	if !strings.EqualFold(gotSHA, expectedSHA) {
		return nil, "", fmt.Errorf("SHA-256 mismatch for %s: got %s, want %s", archiveName, gotSHA, expectedSHA)
	}
	return tarBytes, gotSHA, nil
}

func httpGetBytes(ctx context.Context, heard func(), hc *http.Client, urlStr string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(silence.Reader(resp.Body, heard), maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response exceeds %d bytes", maxBytes)
	}
	return data, nil
}

func findSHA256ForAsset(sumsContent, assetName string) string {
	for _, line := range strings.Split(sumsContent, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 {
			candidate := strings.TrimPrefix(fields[1], "*")
			if filepath.Base(candidate) == assetName {
				return strings.ToLower(fields[0])
			}
		}
	}
	return ""
}

func buildRemoteInstallScript(version, goos string) string {
	safeVer := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			return r
		}
		return -1
	}, version)
	if safeVer == "" {
		safeVer = "current"
	}

	return fmt.Sprintf(`set -eu
KONG_ROOT="$HOME/.local/share/kong"
REL_DIR="$KONG_ROOT/releases/%s"
TMP_DIR="$KONG_ROOT/releases/.tmp-%s-$$"
BIN_DIR="$KONG_ROOT/bin"
mkdir -p "$TMP_DIR" "$BIN_DIR"
tar -xzf - -C "$TMP_DIR"
STAGE_SRC="$TMP_DIR"
for sub in "$TMP_DIR"/kong-server-*; do
  if [ -d "$sub" ]; then
    STAGE_SRC="$sub"
    break
  fi
done
REL_BIN="kong"
if [ -f "$STAGE_SRC/bin/kong" ]; then
  REL_BIN="bin/kong"
fi
chmod 0755 "$STAGE_SRC/$REL_BIN"
rm -rf "$REL_DIR"
mv "$TMP_DIR" "$REL_DIR"
if [ "$STAGE_SRC" != "$TMP_DIR" ]; then
  SUB_BASE=$(basename "$STAGE_SRC")
  ln -sfn "$REL_DIR/$SUB_BASE" "$KONG_ROOT/current"
else
  ln -sfn "$REL_DIR" "$KONG_ROOT/current"
fi
ln -sfn "$KONG_ROOT/current/$REL_BIN" "$BIN_DIR/kong"
SERVICE_KIND="daemon"
if [ "%s" = "darwin" ]; then
  SERVICE_KIND="launchd"
elif [ "%s" = "linux" ] && command -v systemctl >/dev/null 2>&1 && systemctl --user status >/dev/null 2>&1; then
  mkdir -p "$HOME/.config/systemd/user"
  cat > "$HOME/.config/systemd/user/kong.service" <<'EOF'
[Unit]
Description=Kong Multi-Host Server Daemon
After=network.target

[Service]
Type=simple
ExecStart=%%h/.local/share/kong/bin/kong server run
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
EOF
  if systemctl --user daemon-reload >/dev/null 2>&1 && systemctl --user enable --now kong.service >/dev/null 2>&1; then
    SERVICE_KIND="systemd-user"
  fi
fi
# Never let an inherited KONG_SERVER_SOCK/KONG_SERVER pick the socket: the
# stop below must only ever touch this install's own daemon.
unset KONG_SERVER_SOCK KONG_SERVER
if [ -x "$BIN_DIR/kong" ]; then
  # A busy server (running turns or an active desktop share) answers with a
  # conflict. Refuse the upgrade instead of silently cutting those sessions.
  if ! STOP_OUT=$("$BIN_DIR/kong" server stop 2>&1); then
    case "$STOP_OUT" in
      *conflict*|*"requires confirmation"*|*"sharing the desktop"*)
        echo "error: the remote Kong Server is busy; refusing to replace it" >&2
        echo "$STOP_OUT" >&2
        exit 3
        ;;
    esac
  fi
fi
echo "KONG_REMOTE_BIN=$BIN_DIR/kong"
echo "KONG_SERVICE_KIND=$SERVICE_KIND"
"$BIN_DIR/kong" server start --json
`, safeVer, safeVer, goos, goos)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
