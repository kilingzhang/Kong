package kongd_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/sshagent"
	"kong/internal/transport/sshaskpass"
	"kong/internal/transport/sshconfig"
	"kong/internal/transport/sshtunnel"
)

func TestSSHAskpassClassifyAndBrokerRoundTrip(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantKind string
		check    func(t *testing.T, p sshaskpass.Prompt)
	}{
		{
			name: "host_key_new",
			raw: `The authenticity of host '[prod.example.com]:2222 ([203.0.113.10]:2222)' can't be established.
ED25519 key fingerprint is SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU.
Are you sure you want to continue connecting (yes/no/[fingerprint])?`,
			wantKind: sshaskpass.KindHostKeyNew,
			check: func(t *testing.T, p sshaskpass.Prompt) {
				if p.Host != "[prod.example.com]:2222" {
					t.Fatalf("unexpected Host=%q", p.Host)
				}
				if p.KeyType != "ED25519" {
					t.Fatalf("unexpected KeyType=%q", p.KeyType)
				}
				if p.Fingerprint != "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU" {
					t.Fatalf("unexpected Fingerprint=%q", p.Fingerprint)
				}
				if p.Secret {
					t.Fatalf("host_key_new should not mark Secret=true")
				}
			},
		},
		{
			name: "host_key_changed",
			raw: `@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@
@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @
@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@
Offending ED25519 key in /Users/example/.ssh/known_hosts:42
ED25519 key fingerprint is SHA256:abcdef0123456789ABCDEF0123456789abcdef01234.`,
			wantKind: sshaskpass.KindHostKeyChanged,
			check: func(t *testing.T, p sshaskpass.Prompt) {
				if p.KnownHostsLine != "/Users/example/.ssh/known_hosts:42" {
					t.Fatalf("unexpected KnownHostsLine=%q", p.KnownHostsLine)
				}
			},
		},
		{
			name:     "passphrase",
			raw:      "Enter passphrase for key '/Users/example/.ssh/id_ed25519': ",
			wantKind: sshaskpass.KindPassphrase,
			check: func(t *testing.T, p sshaskpass.Prompt) {
				if p.KeyPath != "/Users/example/.ssh/id_ed25519" || !p.Secret {
					t.Fatalf("unexpected passphrase prompt: %+v", p)
				}
			},
		},
		{
			name:     "password",
			raw:      "(deploy@example.com)'s password: ",
			wantKind: sshaskpass.KindPassword,
			check: func(t *testing.T, p sshaskpass.Prompt) {
				if p.Host != "deploy@example.com" || !p.Secret {
					t.Fatalf("unexpected password prompt: %+v", p)
				}
			},
		},
		{
			name:     "otp",
			raw:      "(dev@bastion) Verification code: ",
			wantKind: sshaskpass.KindOTP,
			check: func(t *testing.T, p sshaskpass.Prompt) {
				if !p.Secret {
					t.Fatalf("otp prompt should mark Secret=true")
				}
			},
		},
		{
			name:     "fido_touch",
			raw:      "Confirm user presence for key ED25519-SK SHA256:xyz987654321",
			wantKind: sshaskpass.KindFIDOTouch,
			check: func(t *testing.T, p sshaskpass.Prompt) {
				if !p.TouchOnly || p.KeyType != "ED25519-SK" {
					t.Fatalf("unexpected fido_touch prompt: %+v", p)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sshaskpass.ClassifyPrompt(tc.raw, "prod-gpu")
			if got.Kind != tc.wantKind {
				t.Fatalf("got kind %q, want %q", got.Kind, tc.wantKind)
			}
			tc.check(t, got)
		})
	}

	// Verify Broker + RunHelperClient round-trip, permissions, and cancellation on Broker.Close().
	var seenPrompt sshaskpass.Prompt
	broker, err := sshaskpass.NewBroker("/usr/bin/true", func(_ context.Context, p sshaskpass.Prompt) (sshaskpass.Response, error) {
		seenPrompt = p
		return sshaskpass.Response{Value: "correct-horse-battery"}, nil
	})
	if err != nil {
		t.Fatalf("NewBroker: %v", err)
	}
	sockInfo, err := os.Stat(broker.SocketPath())
	if err != nil {
		t.Fatalf("stat askpass socket: %v", err)
	}
	if perm := sockInfo.Mode().Perm(); perm != 0600 {
		t.Fatalf("askpass socket perm = %04o, want 0600", perm)
	}
	dirInfo, err := os.Stat(filepath.Dir(broker.SocketPath()))
	if err != nil {
		t.Fatalf("stat askpass dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0700 {
		t.Fatalf("askpass dir perm = %04o, want 0700", perm)
	}

	env := broker.Env(nil, "gpu-cluster")
	for _, kv := range env {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 {
			t.Setenv(parts[0], parts[1])
		}
	}

	var out, errOut bytes.Buffer
	code := sshaskpass.RunHelperClient([]string{"Enter passphrase for key '/tmp/k':"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("RunHelperClient failed (%d): %s", code, errOut.String())
	}
	if strings.TrimSpace(out.String()) != "correct-horse-battery" {
		t.Fatalf("unexpected askpass stdout: %q", out.String())
	}
	if seenPrompt.Kind != sshaskpass.KindPassphrase || seenPrompt.HostLabel != "gpu-cluster" {
		t.Fatalf("unexpected broker prompt: %+v", seenPrompt)
	}
	sockDir := filepath.Dir(broker.SocketPath())
	_ = broker.Close()
	if _, err := os.Stat(sockDir); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed after Broker.Close(), err=%v", sockDir, err)
	}

	// Verify Broker.Close() cancels an in-flight waiting prompt immediately.
	entered := make(chan struct{})
	b2, err := sshaskpass.NewBroker("/usr/bin/true", func(ctx context.Context, _ sshaskpass.Prompt) (sshaskpass.Response, error) {
		close(entered)
		<-ctx.Done()
		return sshaskpass.Response{Canceled: true}, ctx.Err()
	})
	if err != nil {
		t.Fatalf("NewBroker 2: %v", err)
	}
	for _, kv := range b2.Env(nil, "cancel-host") {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 {
			t.Setenv(parts[0], parts[1])
		}
	}
	doneCode := make(chan int, 1)
	go func() {
		var o, e bytes.Buffer
		doneCode <- sshaskpass.RunHelperClient([]string{"Password:"}, &o, &e)
	}()
	<-entered
	_ = b2.Close()
	select {
	case c := <-doneCode:
		if c == 0 {
			t.Fatalf("expected non-zero exit code when broker closes mid-prompt")
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("RunHelperClient hung after Broker.Close()")
	}
}

func TestSSHConfigIncludeGuardAndRPCAdmission(t *testing.T) {
	sshDir := t.TempDir()
	confD := filepath.Join(sshDir, "conf.d")
	if err := os.MkdirAll(confD, 0700); err != nil {
		t.Fatal(err)
	}
	incFile := filepath.Join(confD, "work.conf")
	if err := os.WriteFile(incFile, []byte(`
Host gpu-train *.internal !bad-host
    HostName 10.42.0.9
    User ubuntu
    Port 2202
    IdentityAgent ~/.1password/agent.sock
`), 0600); err != nil {
		t.Fatal(err)
	}
	mainCfg := filepath.Join(sshDir, "config")
	if err := os.WriteFile(mainCfg, []byte(`
Include conf.d/*.conf

Host dev-mac
    HostName dev-mac.tailnet.ts.net
    User dev

Host *
    ServerAliveInterval 30
`), 0600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	hosts, err := sshconfig.DiscoverHosts(ctx, mainCfg)
	if err != nil {
		t.Fatalf("DiscoverHosts: %v", err)
	}
	byAlias := make(map[string]sshconfig.DiscoveredHost, len(hosts))
	for _, h := range hosts {
		byAlias[h.Alias] = h
	}
	if _, ok := byAlias["*"]; ok {
		t.Fatalf("wildcard Host * should not be imported")
	}
	if _, ok := byAlias["*.internal"]; ok {
		t.Fatalf("wildcard *.internal should not be imported")
	}
	if g, ok := byAlias["gpu-train"]; !ok || g.Endpoint != "ssh://gpu-train" {
		t.Fatalf("missing or invalid gpu-train: %+v", g)
	}
	if d, ok := byAlias["dev-mac"]; !ok || d.Endpoint != "ssh://dev-mac" {
		t.Fatalf("missing or invalid dev-mac: %+v", d)
	}

	if maj, min, ok := sshconfig.ParseOpenSSHVersion("OpenSSH_7.7p1, LibreSSL 2.7.3"); !ok || maj != 7 || min != 7 {
		t.Fatalf("unexpected version parse 7.7: %d.%d (%v)", maj, min, ok)
	}
	if maj, min, ok := sshconfig.ParseOpenSSHVersion("OpenSSH_9.8p1, LibreSSL 3.3.6"); !ok || maj != 9 || min != 8 {
		t.Fatalf("unexpected version parse 9.8: %d.%d (%v)", maj, min, ok)
	}

	// Test SetTermFallbackGuard enable + idempotence + disable + 0600 mode.
	if err := sshconfig.SetTermFallbackGuard(mainCfg, true); err != nil {
		t.Fatalf("SetTermFallbackGuard(true): %v", err)
	}
	if err := sshconfig.SetTermFallbackGuard(mainCfg, true); err != nil {
		t.Fatalf("SetTermFallbackGuard(true) second call: %v", err)
	}
	afterEnable, err := os.ReadFile(mainCfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(afterEnable), "# BEGIN KONG TERM GUARD") != 1 {
		t.Fatalf("expected single TERM guard block, got:\n%s", string(afterEnable))
	}
	st, err := os.Stat(mainCfg)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 config mode, got %v (err=%v)", st.Mode().Perm(), err)
	}
	if err := sshconfig.SetTermFallbackGuard(mainCfg, false); err != nil {
		t.Fatalf("SetTermFallbackGuard(false): %v", err)
	}
	afterDisable, _ := os.ReadFile(mainCfg)
	if strings.Contains(string(afterDisable), "KONG TERM GUARD") {
		t.Fatalf("TERM guard not removed:\n%s", string(afterDisable))
	}

	// Verify local RPC works for local_owner and refuses paired_client / anonymous over TCP.
	stateDir := shortTempDir(t, "kssh-rpc-")
	srv, err := kongd.NewServer(daemonctl.Config{
		StateDir:       stateDir,
		SocketPath:     filepath.Join(stateDir, "s.sock"),
		Endpoint:       "unix://" + filepath.Join(stateDir, "s.sock"),
		ExtraListeners: []string{"tcp://127.0.0.1:0"},
		AllowAnonymous: true,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	go func() { _ = srv.Run(srvCtx) }()
	waitForSocket(t, filepath.Join(stateDir, "s.sock"))

	localCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: stateDir},
		Endpoint: "unix://" + filepath.Join(stateDir, "s.sock"),
	})
	if err != nil {
		t.Fatalf("ConnectControl local: %v", err)
	}
	defer localCli.Close(ctx)

	rpcHosts, err := localCli.DiscoverSSHConfigHosts(ctx, mainCfg)
	if err != nil || len(rpcHosts) < 2 {
		t.Fatalf("DiscoverSSHConfigHosts RPC: hosts=%v err=%v", rpcHosts, err)
	}
	caps, err := localCli.SetSSHTermGuard(ctx, true, mainCfg)
	if err != nil || !caps.TermGuardActive {
		t.Fatalf("SetSSHTermGuard RPC: caps=%+v err=%v", caps, err)
	}

	status, err := localCli.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("ServerStatus: %v", err)
	}
	var tcpEndpoint string
	for _, ln := range status.Listeners {
		if strings.HasPrefix(ln.Endpoint, "tcp://") {
			tcpEndpoint = ln.Endpoint
		}
	}
	remoteCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: stateDir},
		Endpoint: tcpEndpoint,
	})
	if err != nil {
		t.Fatalf("ConnectControl tcp: %v", err)
	}
	defer remoteCli.Close(ctx)

	if _, err := remoteCli.DiscoverSSHConfigHosts(ctx, mainCfg); err == nil {
		t.Fatalf("expected ssh.config.hosts to refuse non-local caller")
	}
	if _, err := remoteCli.ListSSHAgents(ctx); err == nil {
		t.Fatalf("expected ssh.agents.list to refuse non-local caller")
	}
}

func TestSSHAgentDiscoverRealSocket(t *testing.T) {
	sshAgentBin, err1 := exec.LookPath("ssh-agent")
	sshKeygenBin, err2 := exec.LookPath("ssh-keygen")
	sshAddBin, err3 := exec.LookPath("ssh-add")
	if err1 != nil || err2 != nil || err3 != nil {
		t.Skip("ssh-agent/ssh-keygen/ssh-add not installed")
	}

	dir := shortTempDir(t, "kag-")
	agentSock := filepath.Join(dir, "agent.sock")
	agentCmd := exec.Command(sshAgentBin, "-D", "-a", agentSock)
	if err := agentCmd.Start(); err != nil {
		t.Fatalf("start ssh-agent: %v", err)
	}
	t.Cleanup(func() {
		_ = agentCmd.Process.Kill()
		_, _ = agentCmd.Process.Wait()
	})
	waitForSocket(t, agentSock)

	// Empty unlocked agent should report Available=true, Locked=false, KeyCount=0.
	infoEmpty := sshagent.InspectSocket(context.Background(), "custom", "Empty Test Agent", agentSock)
	if !infoEmpty.Available || infoEmpty.Locked || infoEmpty.KeyCount != 0 {
		t.Fatalf("unexpected empty agent info: %+v", infoEmpty)
	}

	// Add an Ed25519 key and re-inspect.
	keyFile := filepath.Join(dir, "id_ed25519")
	if out, err := exec.Command(sshKeygenBin, "-t", "ed25519", "-N", "", "-C", "kong-agent-test", "-f", keyFile).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v (%s)", err, string(out))
	}
	addCmd := exec.Command(sshAddBin, keyFile)
	addCmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+agentSock)
	if out, err := addCmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-add: %v (%s)", err, string(out))
	}

	agents := sshagent.Discover(context.Background(), agentSock, filepath.Join(dir, "missing.sock"))
	var foundLoaded, foundMissing *sshagent.AgentInfo
	for i := range agents {
		switch agents[i].SocketPath {
		case agentSock:
			foundLoaded = &agents[i]
		case filepath.Join(dir, "missing.sock"):
			foundMissing = &agents[i]
		}
	}
	if foundLoaded == nil || !foundLoaded.Available || foundLoaded.KeyCount != 1 || len(foundLoaded.Keys) != 1 || foundLoaded.Keys[0].Comment != "kong-agent-test" {
		t.Fatalf("unexpected loaded agent info: %+v", foundLoaded)
	}
	if foundMissing == nil || foundMissing.Available {
		t.Fatalf("expected missing custom socket to report Available=false, got %+v", foundMissing)
	}
}

func buildKongCLIBinary(t *testing.T) string {
	t.Helper()
	binDir := shortTempDir(t, "kbin-")
	kongBin := filepath.Join(binDir, "kong")
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	// No Tailscale, as in buildKongCLIForIsolationTest: a real program's server
	// would otherwise join the developer's own tailnet.
	buildCmd := exec.Command("go", "build", "-tags", "kong_no_tailscale", "-o", kongBin, "./cmd/kong")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build ./cmd/kong: %v\n%s", err, string(out))
	}
	return kongBin
}

func startLocalTestSSHD(t *testing.T, allowStreamLocal bool) (port int, clientKeyPath string, keyPassphrase string) {
	t.Helper()
	sshdCandidates := []string{"/usr/sbin/sshd", "/usr/local/sbin/sshd", "/opt/homebrew/sbin/sshd"}
	var sshdBin string
	for _, c := range sshdCandidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			sshdBin = c
			break
		}
	}
	if sshdBin == "" {
		if p, err := exec.LookPath("sshd"); err == nil {
			sshdBin = p
		}
	}
	if sshdBin == "" {
		return 0, "", ""
	}

	curUser, err := user.Current()
	if err != nil || curUser.Username == "" {
		return 0, "", ""
	}
	dir := shortTempDir(t, "ksshd-")
	_ = os.Chmod(dir, 0700)

	hostKey := filepath.Join(dir, "ssh_host_ed25519_key")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", hostKey).CombinedOutput(); err != nil {
		t.Logf("ssh-keygen host key failed: %v (%s)", err, string(out))
		return 0, "", ""
	}
	passphrase := "kong-phase3-pass!"
	clientKey := filepath.Join(dir, "id_client_ed25519")
	if out, err := exec.Command("ssh-keygen", "-t", "ed25519", "-N", passphrase, "-f", clientKey).CombinedOutput(); err != nil {
		t.Logf("ssh-keygen client key failed: %v (%s)", err, string(out))
		return 0, "", ""
	}
	pubBytes, err := os.ReadFile(clientKey + ".pub")
	if err != nil {
		return 0, "", ""
	}
	authKeys := filepath.Join(dir, "authorized_keys")
	if err := os.WriteFile(authKeys, pubBytes, 0600); err != nil {
		return 0, "", ""
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, "", ""
	}
	freePort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	streamLocal := "yes"
	if !allowStreamLocal {
		streamLocal = "no"
	}
	cfgPath := filepath.Join(dir, "sshd_config")
	cfgContent := fmt.Sprintf(`Port %d
ListenAddress 127.0.0.1
HostKey %s
PidFile %s
AuthorizedKeysFile %s
PubkeyAuthentication yes
PasswordAuthentication no
KbdInteractiveAuthentication no
UsePAM no
StrictModes no
AllowUsers %s
AllowStreamLocalForwarding %s
Subsystem sftp internal-sftp
`, freePort, hostKey, filepath.Join(dir, "sshd.pid"), authKeys, curUser.Username, streamLocal)
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0600); err != nil {
		return 0, "", ""
	}

	var stderr bytes.Buffer
	cmd := exec.Command(sshdBin, "-D", "-e", "-f", cfgPath)
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Logf("unprivileged sshd start skipped: %v", err)
		return 0, "", ""
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", freePort), 150*time.Millisecond)
		if dErr == nil {
			_ = c.Close()
			return freePort, clientKey, passphrase
		}
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Logf("unprivileged sshd did not listen on %d: %s", freePort, stderr.String())
	return 0, "", ""
}

func TestSSHTunnelForwardAndZeroReauthStdioAndInstall(t *testing.T) {
	kongBin := buildKongCLIBinary(t)
	kongBinDir := filepath.Dir(kongBin)

	// Create an isolated HOME for the remote user session if sshd runs, or mock ssh if sshd is unavailable.
	portFwd, clientKey, keyPass := startLocalTestSSHD(t, true)
	if portFwd > 0 {
		curUser, _ := user.Current()
		knownHosts := filepath.Join(shortTempDir(t, "kkh-"), "known_hosts")
		sshCfg := filepath.Join(shortTempDir(t, "ksc-"), "ssh_config")
		remoteStateDir := shortTempDir(t, "krst-")
		// Create a wrapper `kong` in a dedicated remote bin dir that pins KONG_STATE_DIR=remoteStateDir
		// so we never touch the developer's real ~/.kong state directory!
		remoteWrapDir := shortTempDir(t, "krbin-")
		remoteKongWrap := filepath.Join(remoteWrapDir, "kong")
		wrapScript := fmt.Sprintf("#!/bin/sh\nunset KONG_SERVER_SOCK KONG_SERVER KONG_SERVER_READY_PATH\nexport KONG_STATE_DIR=%q\nexport KONG_DETACH_MODE=setsid\nexec %q \"$@\"\n", remoteStateDir, kongBin)
		if err := os.WriteFile(remoteKongWrap, []byte(wrapScript), 0755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			stopCmd := exec.Command(remoteKongWrap, "server", "stop", "--force", "--state-dir", remoteStateDir)
			_ = stopCmd.Run()
			killServerByRuntimeRecord(remoteStateDir)
		})
		if err := os.WriteFile(sshCfg, []byte("Host *\n  IdentitiesOnly yes\n  StrictHostKeyChecking ask\n"), 0600); err != nil {
			t.Fatal(err)
		}

		var mu sync.Mutex
		var promptKinds []string
		askpassHandler := func(_ context.Context, p sshaskpass.Prompt) (sshaskpass.Response, error) {
			mu.Lock()
			promptKinds = append(promptKinds, p.Kind)
			mu.Unlock()
			switch p.Kind {
			case sshaskpass.KindHostKeyNew:
				return sshaskpass.Response{Value: "yes"}, nil
			case sshaskpass.KindPassphrase:
				return sshaskpass.Response{Value: keyPass}, nil
			default:
				return sshaskpass.Response{Canceled: true}, fmt.Errorf("unexpected prompt kind %s: %s", p.Kind, p.RawPrompt)
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		sshEndpoint := fmt.Sprintf("ssh://%s@127.0.0.1:%d", curUser.Username, portFwd)

		// 1. Connect via kongrpc.Client over `ssh://` using native `-O forward -L` AND interactive SSH_ASKPASS!
		cliFwd, bootFwd, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
			Config:         daemonctl.Config{StateDir: shortTempDir(t, "klst-")},
			Endpoint:       sshEndpoint,
			HostLabel:      "local-sshd-fwd",
			AskpassHandler: askpassHandler,
			SSHOptions: &sshtunnel.Options{
				HelperExe:      kongBin,
				SSHConfigFile:  sshCfg,
				KnownHostsFile: knownHosts,
				IdentityFile:   clientKey,
				RemotePATH:     remoteWrapDir + ":" + kongBinDir,
			},
		})
		if err != nil {
			t.Fatalf("Connect over ssh:// (forward): %v", err)
		}
		defer cliFwd.Close(ctx)

		if cliFwd.SSHTunnelMode() != "forward" {
			t.Fatalf("SSHTunnelMode = %q, want forward", cliFwd.SSHTunnelMode())
		}
		if bootFwd.ServerStatus.HostID == "" {
			t.Fatalf("expected non-empty remote HostID over ssh://")
		}
		mu.Lock()
		gotPrompts := append([]string(nil), promptKinds...)
		mu.Unlock()
		if !containsString(gotPrompts, sshaskpass.KindHostKeyNew) || !containsString(gotPrompts, sshaskpass.KindPassphrase) {
			t.Fatalf("expected real OpenSSH SSH_ASKPASS to trigger host_key_new and passphrase, got %v", gotPrompts)
		}

		// Open a binary `kong.terminal.v1` PTY stream over the SSH tunnel and verify live echo!
		var created kongproto.SessionInfo
		if err := cliFwd.Call(ctx, "terminal.create", kongproto.CreateParams{
			Cols: 80,
			Rows: 24,
		}, &created); err != nil {
			t.Fatalf("terminal.create over ssh://: %v", err)
		}
		stream, err := cliFwd.DialTerminalStream(ctx, created.ID, nil)
		if err != nil {
			t.Fatalf("DialTerminalStream over ssh://: %v", err)
		}
		defer stream.Close()
		if _, err := stream.Write([]byte("echo KONG_SSH_PTY_OK\r")); err != nil {
			t.Fatalf("stream.Write: %v", err)
		}
		foundPTY := make(chan struct{})
		go func() {
			var ptyOut bytes.Buffer
			buf := make([]byte, 4096)
			for {
				n, rErr := stream.Read(buf)
				if n > 0 {
					ptyOut.Write(buf[:n])
					if strings.Contains(ptyOut.String(), "KONG_SSH_PTY_OK") {
						close(foundPTY)
						return
					}
				}
				if rErr != nil {
					return
				}
			}
		}()
		select {
		case <-foundPTY:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for PTY output over ssh://")
		}
		_ = cliFwd.Call(ctx, "terminal.kill", map[string]any{"terminal_id": created.ID}, nil)
		cliFwd.Close(ctx)

		// 2. Now start a SECOND sshd with `AllowStreamLocalForwarding no` and verify automatic
		//    zero-reauth fallback to `kong __internal dial-stdio` (passphrase prompted ONCE, NOT per connection)!
		portNoStream, clientKey2, keyPass2 := startLocalTestSSHD(t, false)
		if portNoStream > 0 {
			knownHosts2 := filepath.Join(shortTempDir(t, "kkh2-"), "known_hosts")
			var passphraseCount int
			askpassCounted := func(_ context.Context, p sshaskpass.Prompt) (sshaskpass.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				switch p.Kind {
				case sshaskpass.KindHostKeyNew:
					return sshaskpass.Response{Value: "yes"}, nil
				case sshaskpass.KindPassphrase:
					passphraseCount++
					return sshaskpass.Response{Value: keyPass2}, nil
				default:
					return sshaskpass.Response{Canceled: true}, errors.New("unexpected prompt")
				}
			}
			sshEndpointStdio := fmt.Sprintf("ssh://%s@127.0.0.1:%d", curUser.Username, portNoStream)
			cliStdio, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
				Config:         daemonctl.Config{StateDir: shortTempDir(t, "klst2-")},
				Endpoint:       sshEndpointStdio,
				HostLabel:      "local-sshd-stdio",
				AskpassHandler: askpassCounted,
				SSHOptions: &sshtunnel.Options{
					HelperExe:      kongBin,
					SSHConfigFile:  sshCfg,
					KnownHostsFile: knownHosts2,
					IdentityFile:   clientKey2,
					RemotePATH:     remoteWrapDir + ":" + kongBinDir,
				},
			})
			if err != nil {
				t.Fatalf("Connect over ssh:// with AllowStreamLocalForwarding=no: %v", err)
			}
			defer cliStdio.Close(ctx)

			if cliStdio.SSHTunnelMode() != "dial-stdio" {
				t.Fatalf("expected automatic fallback to dial-stdio when AllowStreamLocalForwarding=no, got %q", cliStdio.SSHTunnelMode())
			}
			// Issue an additional HTTP /llms.txt request over the same tunnel and verify ZERO extra passphrase prompts!
			hc, baseURL := cliStdio.HTTPClient(4 * time.Second)
			resp, err := hc.Get(baseURL + "/llms.txt")
			if err != nil {
				t.Fatalf("GET /llms.txt over dial-stdio: %v", err)
			}
			resp.Body.Close()
			mu.Lock()
			gotPassCount := passphraseCount
			mu.Unlock()
			if gotPassCount != 1 {
				t.Fatalf("expected zero-reauth mux reuse (passphraseCount=1), got %d", gotPassCount)
			}
		}
	}

	// 3. Deterministically test `sshtunnel.Install` with BOTH SHA256SUMS release server AND checksum mismatch rejection!
	testSSHInstallWithVerifiedTarball(t, kongBin)
}

func testSSHInstallWithVerifiedTarball(t *testing.T, kongBin string) {
	t.Helper()
	fakeRemoteHome := shortTempDir(t, "krhome-")
	fakeRemoteState := shortTempDir(t, "kirst-")
	t.Cleanup(func() {
		cmd := exec.Command(kongBin, "server", "stop", "--force", "--state-dir", fakeRemoteState)
		cmd.Env = append(os.Environ(), "KONG_STATE_DIR="+fakeRemoteState, "KONG_SERVER_SOCK=", "KONG_SERVER=", "KONG_DETACH_MODE=setsid")
		_ = cmd.Run()
		killServerByRuntimeRecord(fakeRemoteState)
	})

	// Build a minimal valid server tarball containing a wrapper `kong` binary that uses `fakeRemoteState`.
	goos := runtime.GOOS
	goarch := runtime.GOARCH
	ver := "0.2.5"
	assetName := fmt.Sprintf("kong-server-%s-%s-%s.tar.gz", ver, goos, goarch)

	var tarBuf bytes.Buffer
	gz := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gz)
	wrapperScript := []byte(fmt.Sprintf("#!/bin/sh\nunset KONG_SERVER_SOCK KONG_SERVER KONG_SERVER_READY_PATH\nexport KONG_STATE_DIR=%q\nexport KONG_DETACH_MODE=setsid\nexec %q \"$@\"\n", fakeRemoteState, kongBin))
	hdr := &tar.Header{
		Name: fmt.Sprintf("kong-server-%s-%s-%s/kong", ver, goos, goarch),
		Mode: 0755,
		Size: int64(len(wrapperScript)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(wrapperScript); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	tarBytes := tarBuf.Bytes()
	sum := sha256.Sum256(tarBytes)
	goodSHA := hex.EncodeToString(sum[:])

	// Mock `ssh` script that executes the remote shell command locally with HOME=fakeRemoteHome.
	mockSSH := filepath.Join(shortTempDir(t, "kmssh-"), "ssh")
	mockSSHScript := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "exit" ]; then
    exit 0
  fi
done
eval "last=\${$#}"
HOME=%q
export HOME
exec /bin/sh -c "$last"
`, fakeRemoteHome)
	if err := os.WriteFile(mockSSH, []byte(mockSSHScript), 0755); err != nil {
		t.Fatal(err)
	}

	// Serve release tarball + SHA256SUMS over httptest, testing mismatch rejection first, then valid install.
	serveBadHash := true
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/SHA256SUMS"):
			if serveBadHash {
				fmt.Fprintf(w, "%s  %s\n", strings.Repeat("0", 64), assetName)
			} else {
				fmt.Fprintf(w, "%s  %s\n", goodSHA, assetName)
			}
		case strings.HasSuffix(r.URL.Path, "/"+assetName):
			_, _ = w.Write(tarBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Expect checksum mismatch error when SHA256SUMS disagrees!
	_, badErr := sshtunnel.Install(ctx, sshtunnel.InstallOptions{
		Endpoint:       "ssh://builder@remote-box",
		Version:        ver,
		ReleaseBaseURL: ts.URL,
		SSHBinary:      mockSSH,
	})
	if badErr == nil || !strings.Contains(badErr.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", badErr)
	}

	// Now serve valid SHA256SUMS and verify end-to-end unpack, symlink, and `kong server start --json`!
	serveBadHash = false
	res, err := sshtunnel.Install(ctx, sshtunnel.InstallOptions{
		Endpoint:       "ssh://builder@remote-box",
		Version:        ver,
		ReleaseBaseURL: ts.URL,
		SSHBinary:      mockSSH,
	})
	if err != nil {
		t.Fatalf("sshtunnel.Install: %v", err)
	}
	if res.OS != goos || res.Arch != goarch || res.TarballSHA256 != goodSHA || res.HostID == "" {
		resJSON, _ := json.Marshal(res)
		t.Fatalf("unexpected InstallResult: %s", string(resJSON))
	}
	installedLink := filepath.Join(fakeRemoteHome, ".local", "share", "kong", "bin", "kong")
	if _, err := os.Stat(installedLink); err != nil {
		t.Fatalf("expected installed symlink at %s: %v", installedLink, err)
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func shortTempDir(t *testing.T, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", prefix+"*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func waitForSocket(t *testing.T, sockPath string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.DialTimeout("unix", sockPath, 100*time.Millisecond); err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("socket %s did not become ready", sockPath)
}

func killServerByRuntimeRecord(stateDir string) {
	serversDir := filepath.Join(stateDir, "servers")
	entries, err := os.ReadDir(serversDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		rec, err := daemonctl.ReadRuntimeRecord(filepath.Join(serversDir, ent.Name(), "runtime.json"))
		if err != nil || rec.PID <= 0 {
			continue
		}
		if p, pErr := os.FindProcess(rec.PID); pErr == nil {
			_ = p.Kill()
		}
	}
}
