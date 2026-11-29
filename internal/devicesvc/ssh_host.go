//go:build !ios && !android

package devicesvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/kongproto"
	"log"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sshUnhealthyProbeLimit = 3
	sshProbeInterval       = 10 * time.Second
)

var sshConnectErrorPatterns = []struct {
	reason  string
	pattern *regexp.Regexp
}{
	{"host_key_changed", regexp.MustCompile(`REMOTE HOST IDENTIFICATION HAS CHANGED`)},
	{"host_key_unknown", regexp.MustCompile(`^Host key verification failed\.$`)},
	{"auth", regexp.MustCompile(`^\S+: (?:Permission denied \(|No supported authentication methods)|: Too many authentication failures$`)},
	{"resolve", regexp.MustCompile(`^ssh: Could not resolve hostname `)},
	{"connect", regexp.MustCompile(`^ssh: connect to host `)},
}

func quoteRemoteArg(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'"'"'`) + "'"
}

const remoteDeviceEnvPrefix = `export PATH="$HOME/.n/bin:$HOME/.volta/bin:$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"
if [ "$(uname -s)" = "Darwin" ] && [ -z "$DEVELOPER_DIR" ]; then
  if ! xcrun simctl help >/dev/null 2>&1; then
    for xcode_dev in /Applications/Xcode.app/Contents/Developer /Applications/Xcode*.app/Contents/Developer; do
      if [ -x "$xcode_dev/usr/bin/simctl" ]; then export DEVELOPER_DIR="$xcode_dev"; break; fi
    done
  fi
fi
if [ -z "$ANDROID_HOME" ]; then
  if [ -n "$ANDROID_SDK_ROOT" ]; then export ANDROID_HOME="$ANDROID_SDK_ROOT";
  elif [ -d "$HOME/Library/Android/sdk" ]; then export ANDROID_HOME="$HOME/Library/Android/sdk";
  elif [ -d "$HOME/Android/Sdk" ]; then export ANDROID_HOME="$HOME/Android/Sdk"; fi
fi
if [ -n "$ANDROID_HOME" ]; then export PATH="$ANDROID_HOME/platform-tools:$ANDROID_HOME/emulator:$PATH"; fi
if [ -z "$JAVA_HOME" ] && ! command -v java >/dev/null 2>&1; then
  for device_java_home in "$HOME/.local/opt/android-studio/jbr" /opt/android-studio/jbr /Applications/Android\ Studio.app/Contents/jbr "$HOME/Applications/Android Studio.app/Contents/jbr"; do
    if [ -x "$device_java_home/bin/java" ]; then export JAVA_HOME="$device_java_home"; break; fi
  done
fi
if [ -n "$JAVA_HOME" ]; then export PATH="$JAVA_HOME/bin:$PATH"; fi
`

func buildRemoteDeviceScript(owner, mode string) string {
	header := fmt.Sprintf("const owner = %q;\nconst mode = %q;\nconst hubVersion = %q;\nconst agentVersion = %q;\n",
		owner, mode, DeviceHubVersion, AgentDeviceVersion)
	return header + remoteDeviceScriptHelpersJS() + remoteDeviceScriptMainJS()
}

func remoteDeviceScriptHelpersJS() string {
	return `
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const net = require('node:net');
const { spawn, spawnSync } = require('node:child_process');
const root = path.join(os.homedir(), '.kong', 'device');
const state = path.join(root, 'hosts', owner);
const run = (command, args, options = {}) => spawnSync(command, args, { encoding: 'utf8', timeout: 30000, ...options });
const read = (file) => { try { return JSON.parse(fs.readFileSync(file, 'utf8')); } catch { return null; } };
const write = (file, value) => { const tmp = file + '.' + process.pid; fs.writeFileSync(tmp, JSON.stringify(value), { mode: 0o600 }); fs.renameSync(tmp, file); };
const alive = (pid) => { try { process.kill(pid, 0); return true; } catch { return false; } };
const toolVersions = (name, requiredVersion, entry, record) => {
  const directory = path.join(root, 'tools');
  const prefix = name + '@';
  let names = [];
  try { names = fs.readdirSync(directory); } catch (error) { if (error.code !== 'ENOENT') return null; }
  const installedVersions = names.filter(n => n.startsWith(prefix)).map(n => n.slice(prefix.length)).filter(version => {
    if (!/^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?$/.test(version)) return false;
    const dir = path.join(directory, prefix + version);
    try { return fs.readFileSync(path.join(dir, '.install-complete'), 'utf8').trim() === version && fs.existsSync(path.join(dir, 'node_modules', name, entry)); } catch { return false; }
  }).sort();
  let runningVersion = null;
  if (record?.entryPath && record?.pid) {
    const command = run('ps', ['-p', String(record.pid), '-o', 'command=']).stdout || '';
    runningVersion = installedVersions.find(version => {
      const install = path.join(directory, prefix + version);
      return record.entryPath === path.join(install, 'node_modules', name, entry) && command.includes(install + path.sep);
    }) ?? null;
  }
  return { requiredVersion, installedVersions, runningVersion };
};
const versions = () => {
  const result = {
    hub: toolVersions('expo-device-hub', hubVersion, 'dist/server/cli.mjs', read(path.join(state, 'hub.json'))),
    agent: toolVersions('agent-device', agentVersion, 'bin/agent-device.mjs', { ...read(path.join(state, 'agent.json')), ...read(path.join(state, 'daemon.json')) }),
  };
  return result.hub && result.agent ? result : undefined;
};
const stopHub = hub => {
  if (!hub || hub.owner !== owner) return;
  const command = run('ps', ['-p', String(hub.pid), '-o', 'command=']).stdout || '';
  if (command.includes(hub.entryPath) && command.includes(String(hub.port))) {
    try { process.kill(hub.pid, 'SIGTERM'); } catch {}
  }
};
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const healthy = async (port, route) => { try { return (await fetch('http://127.0.0.1:' + port + route, { signal: AbortSignal.timeout(2000) })).ok; } catch { return false; } };
const reservePort = () => new Promise((resolve, reject) => { const server = net.createServer(); server.once('error', reject); server.listen(0, '127.0.0.1', () => { const value = server.address().port; server.close(() => resolve(value)); }); });
async function acquireLock(lock, complete = () => false) {
  const deadline = Date.now() + 600000;
  const token = process.pid + ':' + require('node:crypto').randomUUID();
  const ownerOf = () => { try { return fs.readlinkSync(lock); } catch (error) { if (error.code === 'ENOENT') return null; throw error; } };
  while (true) {
    try {
      fs.symlinkSync(token, lock);
      return () => { if (ownerOf() === token) fs.unlinkSync(lock); };
    } catch (error) {
      if (error.code !== 'EEXIST') throw error;
      if (complete()) return null;
      const previous = ownerOf();
      if (previous === null) continue;
      const pid = Number(previous.split(':')[0]);
      if (!Number.isSafeInteger(pid) || pid <= 0) throw Error('Invalid device lock at ' + lock);
      try { process.kill(pid, 0); } catch (e) {
        if (e.code === 'ESRCH' && ownerOf() === previous) {
          try { fs.unlinkSync(lock); } catch (ue) { if (ue.code !== 'ENOENT') throw ue; }
          continue;
        }
      }
      if (Date.now() > deadline) throw Error('Device operation is locked at ' + lock);
      await sleep(500);
    }
  }
}
async function install(name, version, entry) {
  const dir = path.join(root, 'tools', name + '@' + version);
  const file = path.join(dir, 'node_modules', name, entry);
  const complete = () => fs.existsSync(file) && fs.existsSync(path.join(dir, '.install-complete')) && fs.readFileSync(path.join(dir, '.install-complete'), 'utf8').trim() === version;
  if (complete()) return file;
  fs.mkdirSync(path.dirname(dir), { recursive: true });
  const release = await acquireLock(dir + '.lock', complete);
  if (!release) return file;
  let staging;
  try {
    if (complete()) return file;
    staging = fs.mkdtempSync(path.join(path.dirname(dir), '.install-'));
    const installEnv = { ...process.env };
    if (!installEnv.NODE_EXTRA_CA_CERTS) {
      const extraCA = [
        installEnv.SSL_CERT_FILE,
        installEnv.NIX_SSL_CERT_FILE,
        '/etc/ssl/cert.pem',
        '/opt/homebrew/etc/ca-certificates/cert.pem',
        '/usr/local/etc/ca-certificates/cert.pem',
        '/etc/ssl/certs/ca-certificates.crt',
        '/etc/pki/tls/certs/ca-bundle.crt',
        '/etc/ssl/certs/ca-bundle.crt',
      ].find(p => { try { return Boolean(p) && fs.statSync(p).isFile(); } catch { return false; } });
      if (extraCA) installEnv.NODE_EXTRA_CA_CERTS = extraCA;
    }
    const result = run('npm', ['install', '--prefix', staging, '--no-fund', '--no-audit', name + '@' + version], { timeout: 600000, maxBuffer: 8 * 1024 * 1024, env: installEnv });
    if (result.status !== 0) throw Error('Installing ' + name + ': ' + (result.error?.message || result.stderr?.slice(-2000)));
    if (!fs.existsSync(path.join(staging, 'node_modules', name, entry))) throw Error('Missing installed entry for ' + name);
    fs.writeFileSync(path.join(staging, '.install-complete'), version);
    fs.rmSync(dir, { recursive: true, force: true });
    fs.renameSync(staging, dir);
    return file;
  } finally {
    if (staging) fs.rmSync(staging, { recursive: true, force: true });
    release();
  }
}`
}

func remoteDeviceScriptMainJS() string {
	return `
(async () => {
  const ios = process.platform === 'darwin' && run('xcrun', ['simctl', 'help']).status === 0;
  const sdk = process.env.ANDROID_HOME;
  const executable = (relative) => {
    try {
      const file = path.join(sdk, relative);
      fs.accessSync(file, fs.constants.X_OK);
      return fs.statSync(file).isFile();
    } catch { return false; }
  };
  const androidReason = !sdk ? 'Android SDK was not found. Install it with Android Studio or set ANDROID_HOME on the SSH host.'
    : !executable('platform-tools/adb') ? 'Android SDK Platform-Tools are missing from ' + sdk + '. Install them in Android Studio SDK Manager.'
    : !executable('emulator/emulator') ? 'Android Emulator is missing from ' + sdk + '. Install it in Android Studio SDK Manager.'
    : !executable('cmdline-tools/latest/bin/avdmanager') ? 'Android SDK Command-line Tools (latest) are missing from ' + sdk + '. Install them in Android Studio SDK Manager.'
    : run(path.join(sdk, 'platform-tools', 'adb'), ['version']).status !== 0 ? 'adb in ' + sdk + ' failed to run.'
    : null;
  const android = androidReason === null;
  const platforms = [
    { platform: 'ios', available: ios, ...(!ios ? { reason: 'iOS needs macOS with Xcode and working xcrun simctl.' } : {}) },
    { platform: 'android', available: android, ...(!android ? { reason: androidReason } : {}) },
  ];
  if (mode === 'probe') {
    const [nodeMajor, nodeMinor] = process.versions.node.split('.').map(Number);
    if (nodeMajor < 22 || (nodeMajor === 22 && nodeMinor < 12)) throw Error('Node 22.12 or newer is required on the device host.');
    if (run('npm', ['--version']).status !== 0) throw Error('npm is missing from the non-interactive SSH PATH.');
    console.log(JSON.stringify({ nodePath: process.execPath, platforms, tools: versions() }));
    return;
  }
  fs.mkdirSync(state, { recursive: true, mode: 0o700 });
  const releaseHost = await acquireLock(path.join(state, 'runtime.lock'));
  try {
    const hubFile = path.join(state, 'hub.json');
    const daemonFile = path.join(state, 'daemon.json');
    const agentFile = path.join(state, 'agent.json');
    const stopAgent = () => {
      const entry = read(agentFile)?.entryPath || path.join(root, 'tools', 'agent-device@' + agentVersion, 'node_modules', 'agent-device', 'bin', 'agent-device.mjs');
      if (fs.existsSync(entry)) return run(process.execPath, [entry, 'daemon', 'stop', '--state-dir', state]).status === 0;
      const pid = read(daemonFile)?.pid;
      return Number.isSafeInteger(pid) && pid > 0 && !alive(pid);
    };
    if (mode === 'stop' || mode === 'stop-agent') {
      const hub = read(hubFile);
      if (mode === 'stop' && hub && hub.owner === owner) {
        stopHub(hub);
        fs.rmSync(hubFile, { force: true });
      }
      stopAgent();
      return;
    }
    if (mode === 'start' && read(daemonFile)) {
      if (!stopAgent()) throw Error('Could not stop the agent-device daemon in ' + state);
      fs.rmSync(daemonFile, { force: true });
    }
    if (!ios && !android) throw Error(platforms.map(p => p.reason).join(' '));
    const hubEntry = await install('expo-device-hub', hubVersion, 'dist/server/cli.mjs');
    const hubPlatform = process.platform === 'darwin' ? undefined : 'android';
    const cameraArgs = android ? ['front', 'back'].flatMap(facing => {
      const emulator = process.env.ANDROID_HOME ? path.join(process.env.ANDROID_HOME, 'emulator', 'emulator') : 'emulator';
      const help = run(emulator, ['-help-camera-' + facing], { timeout: 5000 });
      const text = (help.stdout || '') + '\n' + (help.stderr || '');
      return help.status === 0 && /\bemulated\b/.test(text) && !/\bimagefile\b/.test(text) ? ['-camera-' + facing, 'emulated'] : [];
    }) : [];
    const emulatorExtraArgs = [cameraArgs.join(' '), process.env.EXPO_DEVICE_HUB_EMULATOR_EXTRA_ARGS].filter(Boolean).join(' ');
    let hub = read(hubFile);
    if (!hub || hub.owner !== owner || hub.entryPath !== hubEntry || hub.platform !== hubPlatform || hub.emulatorExtraArgs !== emulatorExtraArgs || !await healthy(hub.port, '/readyz')) {
      stopHub(hub);
      for (let attempt = 0; attempt < 5; attempt++) {
        const hubPort = await reservePort();
        const logFd = fs.openSync(path.join(state, 'hub.log'), 'a');
        const child = spawn(process.execPath, [hubEntry, '--port', String(hubPort), '--host', '127.0.0.1', '--hide-sidebar', '--hide-boot-device', ...(hubPlatform ? ['--platform', hubPlatform] : [])], {
          cwd: state, detached: true, stdio: ['ignore', logFd, logFd], env: { ...process.env, EXPO_DEVICE_HUB_EMULATOR_EXTRA_ARGS: emulatorExtraArgs, FORCE_COLOR: '0', NO_COLOR: '1' },
        });
        try { await new Promise((resolve, reject) => { child.once('spawn', resolve); child.once('error', reject); }); }
        finally { fs.closeSync(logFd); }
        child.unref();
        hub = { owner, pid: child.pid, port: hubPort, entryPath: hubEntry, platform: hubPlatform, emulatorExtraArgs };
        write(hubFile, hub);
        const deadline = Date.now() + 30000;
        let listening = false;
        while (child.exitCode === null && child.signalCode === null) {
          if (await healthy(hub.port, '/readyz')) { listening = true; break; }
          if (Date.now() > deadline) { stopHub(hub); throw Error('Device hub did not become ready. See ' + path.join(state, 'hub.log')); }
          await sleep(200);
        }
        if (listening) break;
        fs.rmSync(hubFile, { force: true });
        if (attempt === 4) throw Error('Device hub exited before becoming ready.');
      }
    }
    let agentResult = {};
    if (mode === 'agent-start') {
      const agentEntry = await install('agent-device', agentVersion, 'bin/agent-device.mjs');
      const previousAgent = read(agentFile)?.entryPath;
      let daemon = read(daemonFile);
      if (daemon && (previousAgent !== agentEntry || !await healthy(daemon.httpPort, '/health'))) {
        const stopped = run(process.execPath, [previousAgent || agentEntry, 'daemon', 'stop', '--state-dir', state]);
        if (stopped.status !== 0) throw Error('Could not stop previous agent-device daemon.');
        fs.rmSync(daemonFile, { force: true });
        daemon = null;
      }
      if (!daemon) {
        fs.rmSync(daemonFile, { force: true });
        const env = { ...process.env, AGENT_DEVICE_STATE_DIR: state, AGENT_DEVICE_DAEMON_SERVER_MODE: 'http', AGENT_DEVICE_DAEMON_IDLE_TIMEOUT_MS: '0', AGENT_DEVICE_NO_UPDATE_NOTIFIER: '1' };
        delete env.AGENT_DEVICE_DAEMON_BASE_URL; delete env.AGENT_DEVICE_DAEMON_AUTH_TOKEN; delete env.AGENT_DEVICE_CONFIG;
        run(process.execPath, [agentEntry, 'devices', '--json'], { env });
        daemon = read(daemonFile);
      }
      if (!daemon || !await healthy(daemon.httpPort, '/health')) throw Error('agent-device daemon did not become ready.');
      write(agentFile, { entryPath: agentEntry });
      agentResult = { daemonPort: daemon.httpPort, token: daemon.token, entryPath: agentEntry };
    }
    const vendor = path.resolve(path.dirname(hubEntry), '../../vendor/serve-sim/dist');
    const optional = file => fs.existsSync(file) ? file : null;
    console.log(JSON.stringify({ nodePath: process.execPath, platforms, tools: versions(), hubPort: hub.port, ...agentResult,
      helpers: { serveSimAxSettings: optional(path.join(vendor, 'simax/serve-sim-ax-settings')), serveSimCli: optional(path.join(vendor, 'serve-sim.js')) } }));
  } finally { releaseHost(); }
})().catch(error => { console.error(error.message); process.exitCode = 1; });
`
}

func sshBaseArgs(cfg kongproto.SSHHostConfig) []string {
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=15"}
	if cfg.Port > 0 {
		args = append(args, "-p", strconv.Itoa(cfg.Port))
	}
	if strings.TrimSpace(cfg.IdentityFile) != "" {
		args = append(args, "-i", strings.TrimSpace(cfg.IdentityFile))
	}
	return args
}

func explainSSHFailure(cfg kongproto.SSHHostConfig, exitCode int, stderr string) error {
	if exitCode == 255 {
		for _, line := range strings.Split(strings.ReplaceAll(stderr, "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(line)
			for _, pat := range sshConnectErrorPatterns {
				if pat.pattern.MatchString(t) {
					detail := strings.TrimSuffix(t, ".")
					switch pat.reason {
					case "host_key_unknown":
						return fmt.Errorf("SSH encountered an untrusted host key while connecting to %s. Connect once with ssh to verify and accept its key.", cfg.Target)
					case "host_key_changed":
						return fmt.Errorf("SSH encountered a changed host key while connecting to %s. Verify its key or remove the old key with ssh-keygen -R.", cfg.Target)
					case "auth":
						return fmt.Errorf("SSH login failed while connecting to %s: %s. SSH must log in without a password prompt.", cfg.Target, detail)
					case "resolve":
						return fmt.Errorf("Could not resolve host name %s: %s.", cfg.Target, detail)
					case "connect":
						return fmt.Errorf("Could not reach %s: %s.", cfg.Target, detail)
					}
				}
			}
		}
		return fmt.Errorf("Could not connect to %s over SSH.", cfg.Target)
	}
	for _, line := range strings.Split(strings.ReplaceAll(stderr, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "Node is missing from the non-interactive SSH PATH" {
			return fmt.Errorf("Connected over SSH to %s, but Node is not on the non-interactive SSH PATH.", cfg.Target)
		}
	}
	msg := strings.TrimSpace(stderr)
	if len(msg) > 400 {
		msg = msg[len(msg)-400:]
	}
	if msg != "" {
		return fmt.Errorf("SSH device host %s failed (exit code %d): %s", cfg.Label, exitCode, msg)
	}
	return fmt.Errorf("SSH device host %s failed (exit code %d).", cfg.Label, exitCode)
}

func sshOwnerHash(stateDir, hostID string) string {
	sum := sha256.Sum256([]byte(stateDir + "\x00" + hostID))
	return hex.EncodeToString(sum[:])[:24]
}

type sshProbePayload struct {
	NodePath  string                           `json:"nodePath"`
	Tools     *kongproto.ToolVersions          `json:"tools,omitempty"`
	Platforms []kongproto.PlatformAvailability `json:"platforms"`
}

type sshStartedPayload struct {
	sshProbePayload
	HubPort    int    `json:"hubPort"`
	DaemonPort int    `json:"daemonPort,omitempty"`
	Token      string `json:"token,omitempty"`
	EntryPath  string `json:"entryPath,omitempty"`
	Helpers    struct {
		ServeSimAxSettings string `json:"serveSimAxSettings"`
		ServeSimCLI        string `json:"serveSimCli"`
	} `json:"helpers"`
}

func runSSHBootstrap(ctx context.Context, cfg kongproto.SSHHostConfig, owner, mode string) (string, error) {
	timeout := 45 * time.Second
	if mode == "start" || mode == "agent-start" {
		timeout = 20 * time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return "", errors.New("ssh executable was not found on PATH")
	}
	args := append(sshBaseArgs(cfg),
		cfg.Target,
		"sh", "-c",
		quoteRemoteArg(remoteDeviceEnvPrefix+`command -v node >/dev/null 2>&1 || { echo "Node is missing from the non-interactive SSH PATH" >&2; exit 1; }; exec node`),
	)
	cmd := exec.CommandContext(cctx, sshBin, args...)
	cmd.Stdin = strings.NewReader(buildRemoteDeviceScript(owner, mode))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		code := 127
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		}
		return "", explainSSHFailure(cfg, code, stderr.String())
	}
	return strings.TrimSpace(stdout.String()), nil
}

// ProbeSSHHost checks SSH connectivity, Node, npm, and iOS/Android toolchains without installing anything.
func ProbeSSHHost(ctx context.Context, stateDir string, cfg kongproto.SSHHostConfig) (kongproto.HostSummary, error) {
	owner := sshOwnerHash(stateDir, cfg.ID)
	out, err := runSSHBootstrap(ctx, cfg, owner, "probe")
	if err != nil {
		return kongproto.HostSummary{}, err
	}
	var payload sshProbePayload
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		return kongproto.HostSummary{}, fmt.Errorf("failed to parse SSH probe result from %s: %w", cfg.Label, err)
	}
	hubInstalled := false
	agentInstalled := false
	if payload.Tools != nil {
		for _, v := range payload.Tools.Hub.InstalledVersions {
			if v == payload.Tools.Hub.RequiredVersion {
				hubInstalled = true
			}
		}
		for _, v := range payload.Tools.Agent.InstalledVersions {
			if v == payload.Tools.Agent.RequiredVersion {
				agentInstalled = true
			}
		}
	}
	return kongproto.HostSummary{
		ID:                   cfg.ID,
		Label:                cfg.Label,
		Kind:                 kongproto.HostKindSSH,
		Platforms:            payload.Platforms,
		Tools:                payload.Tools,
		HubInstalled:         hubInstalled,
		AgentDeviceInstalled: agentInstalled,
	}, nil
}

type SSHHost struct {
	cfg        kongproto.SSHHostConfig
	stateDir   string
	owner      string
	httpClient *http.Client
	logger     *log.Logger
	onStatus   func(status kongproto.HostStatus, detail string)

	opMu        sync.Mutex
	mu          sync.RWMutex
	summary     kongproto.HostSummary
	ready       *HostReady
	tunnelCmd   *exec.Cmd
	tunnelStdin io.WriteCloser
	tunnelDone  chan struct{}
	tunnelStop  context.CancelFunc
	stopped     bool
	activated   bool
	wantsAgent  bool
}

func NewSSHHost(stateDir string, cfg kongproto.SSHHostConfig, logger *log.Logger, onStatus func(kongproto.HostStatus, string)) *SSHHost {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &SSHHost{
		cfg:        cfg,
		stateDir:   stateDir,
		owner:      sshOwnerHash(stateDir, cfg.ID),
		httpClient: &http.Client{},
		logger:     logger,
		onStatus:   onStatus,
		summary: kongproto.HostSummary{
			ID:        cfg.ID,
			Label:     cfg.Label,
			Kind:      kongproto.HostKindSSH,
			Platforms: []kongproto.PlatformAvailability{},
		},
	}
}

func (h *SSHHost) ID() string { return h.cfg.ID }

func (h *SSHHost) Label() string { return h.cfg.Label }

func (h *SSHHost) Kind() kongproto.HostKind { return kongproto.HostKindSSH }

func (h *SSHHost) Summary(_ context.Context) kongproto.HostSummary {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.summary
}

func (h *SSHHost) Inspect(ctx context.Context) (kongproto.HostSummary, error) {
	s, err := ProbeSSHHost(ctx, h.stateDir, h.cfg)
	if err != nil {
		return kongproto.HostSummary{}, err
	}
	h.mu.Lock()
	h.summary = s
	h.mu.Unlock()
	return s, nil
}

func (h *SSHHost) PlatformAvailability(ctx context.Context, platform kongproto.Platform) kongproto.PlatformAvailability {
	s, err := h.Inspect(ctx)
	if err != nil {
		return kongproto.PlatformAvailability{
			Platform:  platform,
			Available: false,
			Reason:    "Cannot reach device host. Test its SSH connection in Settings.",
		}
	}
	for _, p := range s.Platforms {
		if p.Platform == platform {
			return p
		}
	}
	return kongproto.PlatformAvailability{Platform: platform, Available: false, Reason: "Platform unavailable on SSH host."}
}
