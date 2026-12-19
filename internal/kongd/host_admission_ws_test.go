package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func startPhase1TestServer(t *testing.T, extra daemonctl.Config, opts ...ServerOption) (*Server, context.CancelFunc, string) {
	t.Helper()
	// Short directory path so macOS 104-byte sun_path limit is never exceeded.
	dir, err := os.MkdirTemp("/tmp", "kong-p1-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	cfg := extra
	cfg.StateDir = dir
	cfg.SocketPath = filepath.Join(dir, "s.sock")
	cfg.Endpoint = "unix://" + cfg.SocketPath

	srv, err := NewServer(cfg, log.New(io.Discard, "", 0), opts...)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	})

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := daemonctl.Status(context.Background(), cfg); err == nil && st.Running {
			return srv, cancel, dir
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("test server did not start in time")
	return nil, nil, ""
}

func findTCPListenerEndpoint(t *testing.T, srv *Server) string {
	t.Helper()
	st := srv.status(nil)
	for _, ln := range st.Listeners {
		if strings.HasPrefix(ln.Endpoint, "tcp://") {
			return ln.Endpoint
		}
	}
	t.Fatalf("no tcp:// listener in %+v", st.Listeners)
	return ""
}

func TestPersistentHostID(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "kong-hid-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	id1, err := loadOrCreateHostID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id1, "hostid:") || len(id1) != len("hostid:")+32 {
		t.Fatalf("unexpected host_id format: %q", id1)
	}
	fi, err := os.Stat(filepath.Join(dir, "kong.db"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 kong.db perms, got %o", fi.Mode().Perm())
	}
	id2, err := loadOrCreateHostID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if id1 != id2 {
		t.Fatalf("host_id changed across reload: %q vs %q", id1, id2)
	}
}

func TestRemoteAdmissionMatrixAndPrivilegeGuards(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{
		ExtraListeners: []string{"tcp://127.0.0.1:0"},
	})
	tcpEP := findTCPListenerEndpoint(t, srv)
	tcpAddr := strings.TrimPrefix(tcpEP, "tcp://")

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	// 1. Unauthenticated TCP caller cannot access /api/status, /api/help, /llms.txt, or /api/settings.
	for _, p := range []string{"/api/status", "/api/help", "/llms.txt", "/api/settings"} {
		resp, err := http.Get("http://" + tcpAddr + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 401/403/404 on unauth %s, got %d", p, resp.StatusCode)
		}
	}

	// 2. Local Unix client connects as peer_credentials and creates a terminal and a host.
	localCli, localBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dir,
			SocketPath: filepath.Join(dir, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
		},
		Endpoint:        "unix://" + filepath.Join(dir, "s.sock"),
		WantDataTickets: true,
		ClientLabel:     "local-admin",
		ClientKind:      "cli",
	})
	if err != nil {
		t.Fatalf("local Connect: %v", err)
	}
	defer localCli.Close(ctx)

	if localBoot.ServerStatus.HostID == "" {
		t.Fatal("expected non-empty HostID in bootstrap status")
	}

	// Create one terminal so remote bootstrap pre-warms data_tickets!
	var seededTerm struct {
		ID string `json:"id"`
	}
	if err := localCli.Call(ctx, "terminal.create", map[string]any{
		"cwd":     dir,
		"cols":    80,
		"rows":    24,
		"command": []string{"/bin/sh", "-c", "printf 'SEED\\n'; sleep 2"},
	}, &seededTerm); err != nil {
		t.Fatalf("seed terminal.create: %v", err)
	}

	_, err = localCli.PutHost(ctx, kongproto.HostRecord{
		Label:     "Secret Staging",
		Endpoints: []string{testDeviceEndpoint(0x51)},
	})
	if err != nil {
		t.Fatalf("PutHost: %v", err)
	}

	// 3. A device that is not one of yours cannot connect; once it is one,
	// it connects as one of your devices.
	deviceKey := testDeviceKey(0x75)
	link := deviceLinkServer(t, srv, deviceKey)
	if _, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: t.TempDir()},
		Endpoint: link.URL,
	}); !kongrpc.IsNotInDevices(err) {
		t.Fatalf("a device that is not one of yours: %v, want refused", err)
	}
	srv.devicesList().add(deviceKey, "Remote Laptop", "macos", kongproto.DeviceAddedNearby)
	remoteDisconnected := make(chan error, 2)
	remoteCli, remoteBoot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: t.TempDir()},
		Endpoint: link.URL,

		ClientLabel: "remote-laptop",
		ClientKind:  "app",
		OnDisconnect: func(err error) {
			select {
			case remoteDisconnected <- err:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("remote Connect as one of your devices: %v", err)
	}
	defer remoteCli.Close(ctx)

	if remoteBoot.ServerStatus.You == nil || remoteBoot.ServerStatus.You.Admission != kongproto.AdmissionDevice {
		t.Fatalf("expected admission=%s, got %+v", kongproto.AdmissionDevice, remoteBoot.ServerStatus.You)
	}
	if remoteBoot.ServerStatus.HostID != localBoot.ServerStatus.HostID {
		t.Fatalf("host_id mismatch: %q vs %q", remoteBoot.ServerStatus.HostID, localBoot.ServerStatus.HostID)
	}
	if remoteBoot.DataTickets[seededTerm.ID] == "" {
		t.Fatalf("expected pre-warmed data_ticket for %s in remote bootstrap, got %+v", seededTerm.ID, remoteBoot.DataTickets)
	}

	// Methods only the person at this computer may call stay local.
	for _, tc := range []struct {
		method string
		params any
	}{
		{"server.stop", map[string]any{"if_idle": true}},
		{"creation.build", map[string]any{}},
		{"creation.status", map[string]any{"bundle_info": map[string]any{"app_path": "/tmp/evil"}}},
		{kongproto.DevicesJoinMethod, map[string]any{"code": "123456"}},
	} {
		if _, err := remoteCli.CallRaw(ctx, tc.method, tc.params); err == nil {
			t.Fatalf("expected strictly local method %s to be denied to another device", tc.method)
		}
	}
	// Everything else is open to your devices, managing devices included.
	if st, err := remoteCli.GetStatus(ctx); err != nil || !st.Running {
		t.Fatalf("expected management.status to succeed, got st=%+v err=%v", st, err)
	}
	if list, err := remoteCli.Devices(ctx); err != nil || len(list.Devices) < 2 {
		t.Fatalf("expected devices.list to succeed, got list=%+v err=%v", list, err)
	}
	if _, err := remoteCli.DiscoverHosts(ctx); err != nil {
		t.Fatalf("expected hosts.discover to succeed, got %v", err)
	}
	putOut, err := remoteCli.PutHost(ctx, kongproto.HostRecord{
		Label:     "Remote Added Peer",
		Endpoints: []string{testDeviceEndpoint(0x52)},
	})
	if err != nil {
		t.Fatalf("expected hosts.put to succeed, got %v", err)
	}
	if _, err := remoteCli.RemoveHost(ctx, putOut.Host.ID, ""); err != nil {
		t.Fatalf("expected hosts.remove to succeed, got %v", err)
	}
	// Read-only creation.status (empty input) remains allowed so remote status panels do not crash.
	if _, err := remoteCli.CallRaw(ctx, "creation.status", nil); err != nil {
		t.Fatalf("expected read-only creation.status to succeed, got %v", err)
	}

	// 4. Zero-RTT data_tickets stream upgrade over the link.
	stream, err := remoteCli.DialTerminalStream(ctx, seededTerm.ID, nil)
	if err != nil {
		t.Fatalf("remote DialTerminalStream: %v", err)
	}
	_ = stream.Close()

	// 5. Removing the device closes its connection at once, and it cannot
	// connect again.
	if _, err := localCli.DevicesRemove(ctx, deviceKey); err != nil {
		t.Fatalf("DevicesRemove: %v", err)
	}
	select {
	case <-remoteDisconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("expected a removed device's connection to close at once")
	}
	if _, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: t.TempDir()},
		Endpoint: link.URL,
	}); err == nil {
		t.Fatal("expected a removed device to be refused")
	}
}

func TestSessionRejectsCrossSiteOrigin(t *testing.T) {
	srv, _, _ := startPhase1TestServer(t, daemonctl.Config{
		ExtraListeners:          []string{"tcp://127.0.0.1:0"},
		WebSocketOriginPatterns: []string{"*.trusted.example"},
		AllowAnonymous:          true,
	})
	base := "http://" + strings.TrimPrefix(findTCPListenerEndpoint(t, srv), "tcp://")

	evil := http.Header{"Origin": {"https://evil.attacker.invalid"}}
	if status, _ := postTestRPC(t, nil, base, "", "", "help.all", nil, evil); status != http.StatusForbidden {
		t.Fatalf("cross-site request: status %d, want 403", status)
	}
	good := http.Header{"Origin": {"https://dev.trusted.example"}}
	if status, body := postTestRPC(t, nil, base, "", "", "help.all", nil, good); status != http.StatusOK || len(body) < 100 {
		t.Fatalf("allowed origin: status %d, body %d bytes", status, len(body))
	}
	if status, _ := postTestRPC(t, nil, base, "", "", "help.all", nil, nil); status != http.StatusOK {
		t.Fatalf("native client without an origin: status %d", status)
	}

	req, err := http.NewRequest(http.MethodPost, base+kongproto.EventsPath, strings.NewReader(`{"client_id":"client:evil"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "https://evil.attacker.invalid")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site events stream: status %d, want 403", resp.StatusCode)
	}
}

func TestReverseRPCAuthorizationAndPendingPerformIsolation(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	// Client A: UI client WITHOUT RemoteControl.
	cliA, bootA, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:        daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:      ep,
		ClientLabel:   "ui-no-rc",
		ClientKind:    "app",
		Actions:       []string{"ping"},
		RemoteControl: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cliA.Close(ctx)

	// Client B speaks the protocol by hand so it can hold its reply until
	// client C has tried to answer in its place.
	unixHC := unixHTTPClient(sock)
	evB, status := openTestEvents(t, unixHC, "http://localhost", "", kongproto.EventsOpen{
		ClientID: "client:ui-with-rc",
		Info: &kongproto.ClientSelfInfo{
			Name:          "ui-with-rc",
			Kind:          "app",
			Actions:       []string{"echo"},
			RemoteControl: true,
		},
	})
	if evB == nil {
		t.Fatalf("open client B: status %d", status)
	}

	// Client C: a bystander on another one of your devices.
	bystander := testDeviceKey(0x76)
	srv.devicesList().add(bystander, "remote-bystander", "macos", kongproto.DeviceAddedNearby)
	cliC, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: t.TempDir()},
		Endpoint: deviceLinkServer(t, srv, bystander).URL,

		ClientLabel: "bystander",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cliC.Close(ctx)

	// 1. client.perform against cliA (RemoteControl: false) must be rejected.
	if _, err := cliC.CallRaw(ctx, "client.perform", kongproto.ClientPerformInput{
		ClientID: bootA.ClientID,
		Action:   "ping",
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "remote") {
		t.Fatalf("expected RemoteControl rejection on cliA, got %v", err)
	}

	// 2. Start client.perform against B, verify cliC cannot spoof client.reply.
	performDone := make(chan struct {
		raw json.RawMessage
		err error
	}, 1)
	go func() {
		raw, pErr := cliC.CallRaw(ctx, "client.perform", kongproto.ClientPerformInput{
			ClientID: evB.welcome.ClientID,
			Action:   "echo",
		})
		performDone <- struct {
			raw json.RawMessage
			err error
		}{raw, pErr}
	}()

	var reqEv kongproto.ClientPerformEvent
	if err := json.Unmarshal(evB.next(t, "client_perform_requested").Payload.Payload, &reqEv); err != nil {
		t.Fatal(err)
	}

	// Bystander cliC attempts to hijack the reply: it must fail.
	if _, err := cliC.CallRaw(ctx, "client.reply", kongproto.ClientReplyInput{
		RequestID: reqEv.RequestID,
		Result:    json.RawMessage(`"hijacked"`),
	}); err == nil {
		t.Fatal("expected spoofed client.reply from another client to fail")
	}

	// B answers as itself and the caller gets B's answer.
	if status, body := postTestRPC(t, unixHC, "http://localhost", "", evB.welcome.ClientID, "client.reply", kongproto.ClientReplyInput{
		RequestID: reqEv.RequestID,
		Result:    json.RawMessage(`"authentic"`),
	}, nil); status != http.StatusOK {
		t.Fatalf("B reply: status %d, body %s", status, body)
	}

	res := <-performDone
	if res.err != nil || !strings.Contains(string(res.raw), "authentic") {
		t.Fatalf("unexpected perform result: raw=%s err=%v", string(res.raw), res.err)
	}
}

func TestHostsOverlayStoreAndTombstones(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	var hostsChangedCount atomic.Int32
	cli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "hosts-tester",
		ClientKind:  "cli",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "hosts_changed" {
				hostsChangedCount.Add(1)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(ctx)

	// Add host via hosts.put and verify dirty-checking on identical put.
	putOut, err := cli.PutHost(ctx, kongproto.HostRecord{
		ID:        "host:gpu-rig",
		Label:     "Renamed GPU",
		Endpoints: []string{testDeviceEndpoint(0x53)},
		Disabled:  true,
	})
	if err != nil {
		t.Fatalf("PutHost: %v", err)
	}
	if putOut.Host.Label != "Renamed GPU" {
		t.Fatalf("unexpected saved record: %+v", putOut.Host)
	}
	time.Sleep(40 * time.Millisecond)
	firstCount := hostsChangedCount.Load()
	if firstCount != 1 {
		t.Fatalf("expected 1 hosts_changed broadcast, got %d", firstCount)
	}

	// Identical PutHost must NOT emit a duplicate hosts_changed event!
	if _, err := cli.PutHost(ctx, kongproto.HostRecord{
		ID:        "host:gpu-rig",
		Label:     "Renamed GPU",
		Endpoints: []string{testDeviceEndpoint(0x53)},
		Disabled:  true,
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	if hostsChangedCount.Load() != firstCount {
		t.Fatalf("expected 0 duplicate hosts_changed events on no-op put, got %d", hostsChangedCount.Load())
	}

	// Removing host deletes it from peer_nodes cleanly.
	rmOut, err := cli.RemoveHost(ctx, "host:gpu-rig", "")
	if err != nil || !rmOut.Removed {
		t.Fatalf("RemoveHost: out=%+v err=%v", rmOut, err)
	}
	listAfter, err := cli.ListHosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(listAfter.Hosts) != 0 {
		t.Fatalf("expected removed host to stay gone, got %+v", listAfter.Hosts)
	}
}

func TestRemoteWorkspaceFSAndGitMethods(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	// Create a temporary git workspace.
	wsDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		fullArgs := append([]string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)
		cmd := exec.Command("git", fullArgs...)
		cmd.Dir = wsDir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_TERMINAL_PROMPT=0",
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	readmePath := filepath.Join(wsDir, "README.md")
	if err := os.WriteFile(readmePath, []byte("# Hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sqlitePath := filepath.Join(wsDir, "sample.db")
	if err := os.WriteFile(sqlitePath, append([]byte("SQLite format 3\x00"), make([]byte, 84)...), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	// Modify README.md so git_info reports modified file and git_diff shows hunk.
	if err := os.WriteFile(readmePath, []byte("# Hello\nModified line\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "fs-tester",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(ctx)

	// 1. fs.mkdir + fs.list
	var mkdirOut map[string]any
	if err := cli.Call(ctx, "fs.mkdir", kongrpc.FSMkdirInput{Path: filepath.Join(wsDir, "sub", "nested")}, &mkdirOut); err != nil {
		t.Fatalf("fs.mkdir: %v", err)
	}
	var listOut kongrpc.FSListOutput
	if err := cli.Call(ctx, "fs.list", kongrpc.FSListInput{Path: wsDir, IncludeHidden: false}, &listOut); err != nil {
		t.Fatalf("fs.list: %v", err)
	}
	if len(listOut.Entries) != 3 || !listOut.Entries[0].IsDir || listOut.Entries[0].Name != "sub" {
		t.Fatalf("expected dirs-first [sub, README.md, sample.db], got %+v", listOut.Entries)
	}

	// 2. fs.stat + fs.read
	var statSQL kongrpc.FSStatOutput
	if err := cli.Call(ctx, "fs.stat", kongrpc.FSStatInput{Path: sqlitePath}, &statSQL); err != nil {
		t.Fatalf("fs.stat sqlite: %v", err)
	}
	if statSQL.Kind != "sqlite" {
		t.Fatalf("expected sqlite kind, got %q", statSQL.Kind)
	}

	var readOut kongrpc.FSReadOutput
	if err := cli.Call(ctx, "fs.read", kongrpc.FSReadInput{Path: readmePath, Limit: 64}, &readOut); err != nil {
		t.Fatalf("fs.read: %v", err)
	}
	if !strings.Contains(readOut.Content, "Modified line") || !readOut.EOF {
		t.Fatalf("unexpected fs.read output: %+v", readOut)
	}

	// 3. fs.git_info + fs.git_diff
	var gitInfo kongrpc.FSGitInfoOutput
	if err := cli.Call(ctx, "fs.git_info", kongrpc.FSGitInfoInput{Path: readmePath}, &gitInfo); err != nil {
		t.Fatalf("fs.git_info: %v", err)
	}
	if !gitInfo.IsRepo || gitInfo.Branch != "main" || len(gitInfo.Files) == 0 {
		t.Fatalf("unexpected fs.git_info: %+v", gitInfo)
	}

	var gitDiff kongrpc.FSGitDiffOutput
	if err := cli.Call(ctx, "fs.git_diff", kongrpc.FSGitDiffInput{Path: wsDir, File: readmePath}, &gitDiff); err != nil {
		t.Fatalf("fs.git_diff: %v", err)
	}
	if !strings.Contains(gitDiff.Diff, "+Modified line") {
		t.Fatalf("expected +Modified line in diff, got %q", gitDiff.Diff)
	}

	// 4. fs.upload_attachment (2 chunks)
	var up1, up2 kongrpc.FSUploadAttachmentOutput
	if err := cli.Call(ctx, "fs.upload_attachment", kongrpc.FSUploadAttachmentInput{
		Filename: "notes.txt",
		DataB64:  base64.StdEncoding.EncodeToString([]byte("chunk-1-")),
		Offset:   0,
		EOF:      false,
	}, &up1); err != nil {
		t.Fatalf("upload chunk 1: %v", err)
	}
	if err := cli.Call(ctx, "fs.upload_attachment", kongrpc.FSUploadAttachmentInput{
		UploadID: up1.UploadID,
		Filename: "notes.txt",
		DataB64:  base64.StdEncoding.EncodeToString([]byte("chunk-2")),
		Offset:   int64(len("chunk-1-")),
		EOF:      true,
	}, &up2); err != nil {
		t.Fatalf("upload chunk 2: %v", err)
	}
	uploadedBytes, err := os.ReadFile(up2.Path)
	if err != nil || string(uploadedBytes) != "chunk-1-chunk-2" || !up2.Completed {
		t.Fatalf("unexpected uploaded attachment content: %q (completed=%v err=%v)", string(uploadedBytes), up2.Completed, err)
	}
}
