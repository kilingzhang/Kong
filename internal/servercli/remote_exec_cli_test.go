//go:build !ios && !android

package servercli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestParseRemoteExecByteSize(t *testing.T) {
	cases := map[string]int{
		"1024":   1024,
		"64KiB":  65536,
		"64K":    65536,
		"1MiB":   1024 * 1024,
		"2mib":   2 * 1024 * 1024,
		"8G":     8 * 1024 * 1024 * 1024,
		" 4 KiB": 4096,
	}
	for raw, want := range cases {
		got, err := parseRemoteExecByteSize(raw)
		if err != nil || got != want {
			t.Errorf("parseRemoteExecByteSize(%q) = %d, %v; want %d", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "MiB", "-1K", "1.5K", "1KB", "abc"} {
		if _, err := parseRemoteExecByteSize(raw); err == nil {
			t.Errorf("parseRemoteExecByteSize(%q) must fail", raw)
		}
	}
}

func TestRemoteExecCLICode(t *testing.T) {
	cases := []struct {
		res  kongproto.RemoteExecOutput
		want int
	}{
		{res: kongproto.RemoteExecOutput{ExitCode: 0}, want: remoteExitOK},
		{res: kongproto.RemoteExecOutput{ExitCode: 7}, want: 7},
		{res: kongproto.RemoteExecOutput{ExitCode: 255}, want: 255},
		{res: kongproto.RemoteExecOutput{ExitCode: 143, Signaled: true}, want: 143},
		{res: kongproto.RemoteExecOutput{ExitCode: 137, TimedOut: true}, want: remoteExecCLITimeoutCode},
		{res: kongproto.RemoteExecOutput{ExitCode: -1}, want: remoteExitError},
	}
	for _, tc := range cases {
		if got := remoteExecCLICode(tc.res); got != tc.want {
			t.Errorf("remoteExecCLICode(%+v) = %d, want %d", tc.res, got, tc.want)
		}
	}
}

func TestParseRemoteExecArgs(t *testing.T) {
	opts, command, err := parseRemoteExecArgs([]string{"--server", "dev-magic", "--env", "A=1", "--env", "B=2=3", "--cwd", "/tmp", "--timeout", "90s", "--max-output", "64KiB", "--json", "--", "git", "status", "-sb"})
	if err != nil {
		t.Fatalf("parseRemoteExecArgs: %v", err)
	}
	if opts.device != "dev-magic" || opts.cwd != "/tmp" || opts.timeout != 90*time.Second || opts.maxOutput != "64KiB" || !opts.json {
		t.Fatalf("unexpected options: %+v", opts)
	}
	if strings.Join(opts.env, "|") != "A=1|B=2=3" {
		t.Fatalf("unexpected env flags: %v", opts.env)
	}
	if strings.Join(command, " ") != "git status -sb" {
		t.Fatalf("command flags after -- must stay untouched: %v", command)
	}

	// Without kong options the whole line is the command, flags included.
	_, command, err = parseRemoteExecArgs([]string{"sh", "-c", "echo x"})
	if err != nil {
		t.Fatalf("parseRemoteExecArgs without flags: %v", err)
	}
	if strings.Join(command, " ") != "sh -c echo x" {
		t.Fatalf("unexpected command: %v", command)
	}
	// From the first non-option token on, everything belongs to the command.
	opts, command, err = parseRemoteExecArgs([]string{"--server", "dev-magic", "--json", "git", "log", "--oneline", "-n", "5"})
	if err != nil {
		t.Fatalf("parseRemoteExecArgs with command flags: %v", err)
	}
	if opts.device != "dev-magic" || !opts.json || strings.Join(command, " ") != "git log --oneline -n 5" {
		t.Fatalf("options=%+v command=%v", opts, command)
	}
	// -- is accepted and dropped, which is what a command starting with a dash needs.
	_, command, err = parseRemoteExecArgs([]string{"--server", "x", "--", "-odd-program", "--flag"})
	if err != nil || strings.Join(command, " ") != "-odd-program --flag" {
		t.Fatalf("explicit -- must pass the command through untouched: %v, %v", command, err)
	}

	if _, _, err := parseRemoteExecArgs([]string{"--device", "x", "--", "true"}); err != nil {
		t.Fatalf("--device alias: %v", err)
	}
	if _, _, err := parseRemoteExecArgs(nil); err == nil {
		t.Fatal("a command is required")
	}
	if _, _, err := parseRemoteExecArgs([]string{"--shell"}); err == nil {
		t.Fatal("a command is required with --shell")
	}
	if _, _, err := parseRemoteExecArgs([]string{"--help"}); err != errRemoteExecHelp {
		t.Fatalf("expected the help signal, got %v", err)
	}
	if _, _, err := parseRemoteExecArgs([]string{"--nope", "x", "--", "true"}); err == nil {
		t.Fatal("an unknown flag must fail")
	}
	if _, _, err := parseRemoteExecArgs([]string{"--server"}); err == nil {
		t.Fatal("a device flag without a value must fail")
	}
}

func TestRemoteExecOptionsInput(t *testing.T) {
	base := remoteExecOptions{maxOutput: "1MiB", timeout: 2 * time.Minute}
	in, err := base.input([]string{"echo", "hi"})
	if err != nil {
		t.Fatalf("input: %v", err)
	}
	if in.TimeoutMs != 120000 || in.MaxOutputBytes != 1024*1024 || in.Env != nil || in.Shell != "" {
		t.Fatalf("limits must be written out for the target: %+v", in)
	}

	shell := base
	shell.shell = true
	in, err = shell.input([]string{"echo", "a b"})
	if err != nil {
		t.Fatalf("shell input: %v", err)
	}
	if in.Shell != kongproto.RemoteExecDefaultShell || len(in.Command) != 1 || in.Command[0] != "echo a b" {
		t.Fatalf("shell mode must send one script element: %+v", in)
	}

	env := base
	env.env = []string{"A=1", "B="}
	in, err = env.input([]string{"true"})
	if err != nil || in.Env["A"] != "1" || in.Env["B"] != "" {
		t.Fatalf("env flags must become the env map: %+v, %v", in, err)
	}
	env.env = []string{"BROKEN"}
	if _, err := env.input([]string{"true"}); err == nil || !strings.Contains(err.Error(), "KEY=VALUE") {
		t.Fatalf("an env flag without = must fail, got %v", err)
	}
	badSize := base
	badSize.maxOutput = "9MiB"
	if _, err := badSize.input([]string{"true"}); err == nil {
		t.Fatal("an output cap above the limit must fail before connecting")
	}
	badTimeout := base
	badTimeout.timeout = time.Hour
	if _, err := badTimeout.input([]string{"true"}); err == nil {
		t.Fatal("a timeout above the limit must fail before connecting")
	}
}

func TestReadRemoteExecStdin(t *testing.T) {
	if got, err := readRemoteExecStdin(nil); err != nil || got != "" {
		t.Fatalf("no reader must give empty stdin, got %q, %v", got, err)
	}
	got, err := readRemoteExecStdin(strings.NewReader("first\nsecond\n"))
	if err != nil || got != "first\nsecond\n" {
		t.Fatalf("piped stdin must be passed through, got %q, %v", got, err)
	}
	if _, err := readRemoteExecStdin(strings.NewReader(strings.Repeat("x", kongproto.RemoteExecMaxStdinBytes+1))); err == nil {
		t.Fatal("stdin above the limit must fail")
	}
}

func TestPrintRemoteExecResult(t *testing.T) {
	var out, errOut bytes.Buffer
	code := printRemoteExecResult(kongproto.RemoteExecOutput{
		Stdout: "data\n", Stderr: "warning\n", ExitCode: 3, Truncated: true,
	}, 64*1024, time.Minute, false, &out, &errOut)
	if code != 3 || out.String() != "data\n" {
		t.Fatalf("stdout and exit code must pass through, got code=%d out=%q", code, out.String())
	}
	if errOut.String() != "warning\n[kong] output truncated at 64KiB per stream\n" {
		t.Fatalf("unexpected stderr: %q", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code = printRemoteExecResult(kongproto.RemoteExecOutput{ExitCode: 0}, 1024, 2*time.Minute, false, &out, &errOut)
	if code != 0 || out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("a clean run must print nothing extra: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code = printRemoteExecResult(kongproto.RemoteExecOutput{Stdout: "x", ExitCode: 5, HostID: "hostid:b"}, 1024, time.Minute, true, &out, &errOut)
	var decoded kongproto.RemoteExecOutput
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || code != 0 || decoded.HostID != "hostid:b" || decoded.ExitCode != 5 {
		t.Fatalf("JSON mode must print the full result with exit code 0, got code=%d out=%s err=%v", code, out.String(), err)
	}
}

func TestRemoteExecUsageErrorsDoNotConnect(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "no-server-here")
	cases := [][]string{
		{"exec"},
		{"exec", "--"},
		{"exec", "--cwd", "relative", "--", "true"},
		{"exec", "--env", "BROKEN", "--", "true"},
		{"exec", "--max-output", "1", "--", "true"},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		code := dispatchRemoteGroupWithIO(cliTarget{stateDir: stateDir}, args, &out, &errOut)
		if code != remoteExitUsage {
			t.Errorf("%v: expected a usage error before connecting, got code=%d err=%q", args, code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "Usage:") {
			t.Errorf("%v: a usage error must print the usage, got %q", args, errOut.String())
		}
	}
}

func TestRemoteTrustUsageErrorsDoNotConnect(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "no-server-here")
	for _, args := range [][]string{
		{"trust", "--help"},
		{"trust", "-h"},
		{"untrust", "--help"},
	} {
		var out, errOut bytes.Buffer
		code := dispatchRemoteGroupWithIO(cliTarget{stateDir: stateDir}, args, &out, &errOut)
		if code != remoteExitOK || !strings.Contains(out.String(), "remote trust [--list]") || errOut.Len() != 0 {
			t.Errorf("%v: help must print the trust usage to stdout and exit 0, got code=%d err=%q", args, code, errOut.String())
		}
	}
	for _, args := range [][]string{
		{"trust", "--bogus"},
		{"untrust"},
		{"untrust", "a", "b"},
		{"untrust", "--list"},
	} {
		var out, errOut bytes.Buffer
		code := dispatchRemoteGroupWithIO(cliTarget{stateDir: stateDir}, args, &out, &errOut)
		if code != remoteExitUsage || !strings.Contains(errOut.String(), "remote trust [--list]") || out.Len() != 0 {
			t.Errorf("%v: a usage error must print the trust usage to stderr and exit 2, got code=%d out=%q", args, code, out.String())
		}
	}
}

// remoteExecTestKongd boots an isolated in-process kongd with its device
// link running on local addresses only, the way another Kong device is
// reached, and returns its state dir and card.
func remoteExecTestKongd(t *testing.T) (dir string, card kongproto.NodeCard) {
	t.Helper()
	t.Setenv("KONG_STATE_DIR", "")
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")

	dir, err := os.MkdirTemp("/tmp", "kngre-*")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(daemonctl.Config{
		StateDir:                dir,
		DisableMCPHTTP:          true,
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
	}, nil)
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("kongd.NewServer: %v", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		srv.Shutdown()
		cancel()
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
		}
		_ = os.RemoveAll(dir)
	})

	var cli *kongrpc.Client
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		c, cErr := kongrpc.ConnectControl(runCtx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dir}})
		if cErr == nil {
			cli = c
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		t.Fatal("failed to connect to the isolated kongd")
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	for time.Now().Before(deadline) {
		status, err := cli.GetStatus(context.Background())
		if err != nil {
			t.Fatalf("GetStatus: %v", err)
		}
		if status.NodeCard != nil && status.NodeCard.DeviceKey() != "" && len(status.NodeCard.Channels.P2P.DirectAddrs) > 0 {
			return dir, *status.NodeCard
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Skip("no device link with a local address on this machine")
	return "", kongproto.NodeCard{}
}

func remoteExecRunCLI(t *testing.T, stateDir string, stdin io.Reader, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	var code int
	if stdin == nil {
		code = dispatchRemoteGroupWithIO(cliTarget{stateDir: stateDir}, args, &out, &errOut)
	} else {
		code = remoteExecCommand(cliTarget{stateDir: stateDir}, args[1:], stdin, &out, &errOut)
	}
	return code, out.String(), errOut.String()
}

func TestRemoteExecCLIRunsOnAnotherKongdDevice(t *testing.T) {
	dirA, cardA := remoteExecTestKongd(t)
	dirB, cardB := remoteExecTestKongd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cliA, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dirA}})
	if err != nil {
		t.Fatalf("connect to kongd A: %v", err)
	}
	defer cliA.Close(context.Background())
	cliB, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dirB}})
	if err != nil {
		t.Fatalf("connect to kongd B: %v", err)
	}
	defer cliB.Close(context.Background())
	statusA, err := cliA.GetStatus(ctx)
	if err != nil {
		t.Fatalf("status A: %v", err)
	}
	statusB, err := cliB.GetStatus(ctx)
	if err != nil {
		t.Fatalf("status B: %v", err)
	}
	// Pair the two devices the way the Kong mesh does: each holds a host
	// record and a token minted by the other device.
	pairDevices := func(local *kongrpc.Client, peerID, label, peerHostID string, peerCard kongproto.NodeCard, mintOn *kongrpc.Client) {
		t.Helper()
		token, _, err := mintOn.MintPairedClient(ctx, "Mesh Peer "+peerID)
		if err != nil {
			t.Fatalf("mint token on %s: %v", peerID, err)
		}
		put, err := local.PutHost(ctx, kongproto.HostRecord{
			ID:        peerID,
			HostID:    peerHostID,
			Label:     label,
			Endpoints: []string{kongproto.FormatIrohP2PEndpoint(peerCard.DeviceKey())},
			Card:      &peerCard,
			Token:     token,
		})
		if err != nil {
			t.Fatalf("put host %s: %v", peerID, err)
		}
		if put.Host.HostID != peerHostID || put.Host.Label != label {
			t.Fatalf("host record %s was not stored as sent: %+v", peerID, put.Host)
		}
	}
	pairDevices(cliA, "host:peer-b", "kong-b", statusB.HostID, cardB, cliB)
	pairDevices(cliB, "host:peer-a", "kong-a", statusA.HostID, cardA, cliA)
	for _, probe := range []struct {
		cli    *kongrpc.Client
		peerID string
	}{{cliA, "host:peer-b"}, {cliB, "host:peer-a"}} {
		online := false
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) && !online {
			var list kongrpc.MeshNodesListOutput
			if _, err := probe.cli.Call(ctx, "mesh.nodes.list", struct{}{}, &list); err == nil {
				for _, node := range list.Nodes {
					if node.ID == probe.peerID && node.Online {
						online = true
					}
				}
			}
			if !online {
				time.Sleep(30 * time.Millisecond)
			}
		}
		if !online {
			t.Fatalf("peer %s did not come online", probe.peerID)
		}
	}

	// No target: the command runs on the device this CLI talks to.
	code, out, errOut := remoteExecRunCLI(t, dirA, nil, "exec", "--", "/bin/sh", "-c", "echo local")
	if code != 0 || out != "local\n" {
		t.Fatalf("local exec: code=%d out=%q err=%q", code, out, errOut)
	}

	// By label, by host ID and by record ID; the remote exit code passes through.
	for _, target := range []string{"kong-b", statusB.HostID, "host:peer-b"} {
		code, out, errOut = remoteExecRunCLI(t, dirA, nil, "exec", "--server", target, "--", "/bin/sh", "-c", "echo hi; exit 7")
		if code != 7 || out != "hi\n" {
			t.Fatalf("exec on %s: code=%d out=%q err=%q", target, code, out, errOut)
		}
	}
	code, out, errOut = remoteExecRunCLI(t, dirA, nil, "exec", "--device", "kong-b", "--", "echo", "by-alias")
	if code != 0 || out != "by-alias\n" {
		t.Fatalf("exec with --device: code=%d out=%q err=%q", code, out, errOut)
	}

	// stdin, env, cwd and the default shell all reach the other device.
	cwd := t.TempDir()
	code, out, errOut = remoteExecRunCLI(t, dirA, strings.NewReader("ping\n"),
		"exec", "--server", "kong-b", "--cwd", cwd, "--env", "REMOTE_EXEC_TEST=from-env", "--shell", "--", `cat; echo " $REMOTE_EXEC_TEST"; pwd`)
	if code != 0 || !strings.HasPrefix(out, "ping\n from-env\n") {
		t.Fatalf("exec with stdin/env/cwd/shell: code=%d out=%q err=%q", code, out, errOut)
	}
	if physical, _ := filepath.EvalSymlinks(cwd); !strings.HasSuffix(out, cwd+"\n") && !strings.HasSuffix(out, physical+"\n") {
		t.Fatalf("the command did not run in %q: %q", cwd, out)
	}

	// JSON keeps the streams apart and reports the device that ran the command.
	code, out, errOut = remoteExecRunCLI(t, dirA, nil, "exec", "--server", "kong-b", "--json", "--", "/bin/sh", "-c", "echo json-out; echo json-err >&2")
	var decoded kongproto.RemoteExecOutput
	if err := json.Unmarshal([]byte(out), &decoded); err != nil || code != 0 {
		t.Fatalf("exec --json: code=%d out=%q err=%q (%v)", code, out, errOut, err)
	}
	if decoded.Stdout != "json-out\n" || decoded.Stderr != "json-err\n" || decoded.HostID != statusB.HostID {
		t.Fatalf("unexpected JSON result: %+v", decoded)
	}

	// The command's own time limit ends with the timeout(1) exit code.
	code, out, errOut = remoteExecRunCLI(t, dirA, nil, "exec", "--server", "kong-b", "--timeout", "1s", "--", "sleep", "30")
	if code != remoteExecCLITimeoutCode || !strings.Contains(errOut, "timed out") {
		t.Fatalf("timed-out exec: code=%d out=%q err=%q", code, out, errOut)
	}

	// An unknown device is a usage error with the reason on stderr.
	code, out, errOut = remoteExecRunCLI(t, dirA, nil, "exec", "--server", "no-such-device", "--", "true")
	if code != remoteExitUsage || !strings.Contains(errOut, "is not a known Kong device") {
		t.Fatalf("unknown device: code=%d out=%q err=%q", code, out, errOut)
	}

	// Trust is managed on the device that will run the commands.
	code, out, errOut = remoteExecRunCLI(t, dirB, nil, "trust", "--list")
	if code != 0 || !strings.Contains(out, "No device is trusted") {
		t.Fatalf("trust --list: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = remoteExecRunCLI(t, dirB, nil, "trust", "no-such-device")
	if code != remoteExitUsage || !strings.Contains(errOut, "is not a known Kong device") {
		t.Fatalf("trust unknown device: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = remoteExecRunCLI(t, dirB, nil, "trust", "kong-a")
	if code != 0 || !strings.Contains(out, "is now allowed to run commands on this device") {
		t.Fatalf("trust: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = remoteExecRunCLI(t, dirB, nil, "trust", "--json")
	var trusted remoteTrustCLIOutput
	if err := json.Unmarshal([]byte(out), &trusted); err != nil || code != 0 {
		t.Fatalf("trust --json: code=%d out=%q err=%q (%v)", code, out, errOut, err)
	}
	if len(trusted.TrustedHosts) != 1 || trusted.TrustedHosts[0] != statusA.HostID {
		t.Fatalf("expected device A to be trusted by its host ID, got %+v", trusted)
	}
	code, out, errOut = remoteExecRunCLI(t, dirB, nil, "untrust", "kong-a")
	if code != 0 || !strings.Contains(out, "is no longer allowed to run commands on this device") {
		t.Fatalf("untrust: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = remoteExecRunCLI(t, dirB, nil, "trust", "--list")
	if code != 0 || !strings.Contains(out, "No device is trusted") {
		t.Fatalf("trust --list after untrust: code=%d out=%q err=%q", code, out, errOut)
	}
	code, _, errOut = remoteExecRunCLI(t, dirB, nil, "untrust")
	if code != remoteExitUsage {
		t.Fatalf("untrust without a device: code=%d err=%q", code, errOut)
	}
}
