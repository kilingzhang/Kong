//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func remoteExecTestResolved(t *testing.T, mutate func(in *kongproto.RemoteExecInput)) kongproto.ResolvedRemoteExec {
	t.Helper()
	in := kongproto.RemoteExecInput{Command: []string{"true"}, TimeoutMs: 5000, MaxOutputBytes: 65536}
	mutate(&in)
	resolved, err := in.Resolve(65536)
	if err != nil {
		t.Fatalf("resolve test input: %v", err)
	}
	return resolved
}

func remoteExecTestEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=en_US.UTF-8"}
}

func TestRunRemoteExecCapturesExitAndStreams(t *testing.T) {
	resolved := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"/bin/sh", "-c", "echo out; echo err >&2; exit 7"}
	})
	out, err := runRemoteExec(context.Background(), resolved, remoteExecTestEnv())
	if err != nil {
		t.Fatalf("runRemoteExec: %v", err)
	}
	if out.ExitCode != 7 || out.Stdout != "out\n" || out.Stderr != "err\n" {
		t.Fatalf("unexpected result: %+v", out)
	}
	if out.TimedOut || out.Signaled || out.Truncated {
		t.Fatalf("unexpected flags: %+v", out)
	}
}

func TestRunRemoteExecPassesStdinEnvAndCwd(t *testing.T) {
	cwd := t.TempDir()
	resolved := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"/bin/sh", "-c", `cat; echo " $REMOTE_EXEC_TEST_VALUE"; pwd`}
		in.Cwd = cwd
		in.Env = map[string]string{"REMOTE_EXEC_TEST_VALUE": "from-env"}
		in.Stdin = "from-stdin\n"
	})
	out, err := runRemoteExec(context.Background(), resolved, remoteExecTestEnv())
	if err != nil {
		t.Fatalf("runRemoteExec: %v", err)
	}
	prefix := "from-stdin\n from-env\n"
	physical, _ := filepath.EvalSymlinks(cwd)
	if out.ExitCode != 0 || !strings.HasPrefix(out.Stdout, prefix) {
		t.Fatalf("exit=%d stdout=%q stderr=%q", out.ExitCode, out.Stdout, out.Stderr)
	}
	switch strings.TrimSpace(strings.TrimPrefix(out.Stdout, prefix)) {
	case cwd, physical:
	default:
		t.Fatalf("expected the command to run in %q, got %q", cwd, out.Stdout)
	}
}

func TestRunRemoteExecShellModeUsesDefaultShell(t *testing.T) {
	resolved := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"echo $((1 + 1)); pwd"}
		in.Shell = kongproto.RemoteExecDefaultShell
	})
	out, err := runRemoteExec(context.Background(), resolved, remoteExecTestEnv())
	if err != nil {
		t.Fatalf("runRemoteExec: %v", err)
	}
	lines := strings.Split(out.Stdout, "\n")
	if out.ExitCode != 0 || len(lines) < 2 || lines[0] != "2" || strings.TrimSpace(lines[1]) == "" {
		t.Fatalf("unexpected shell result: %+v", out)
	}
}

func TestRunRemoteExecResolvesProgramFromChildPath(t *testing.T) {
	resolved := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"sh", "-c", "echo resolved"}
	})
	out, err := runRemoteExec(context.Background(), resolved, []string{"PATH=/nonexistent"})
	if err == nil || !strings.Contains(err.Error(), `"sh" was not found in PATH`) {
		t.Fatalf("expected PATH lookup failure, got err=%v out=%+v", err, out)
	}
	out, err = runRemoteExec(context.Background(), resolved, remoteExecTestEnv())
	if err != nil || out.Stdout != "resolved\n" {
		t.Fatalf("expected resolved program to run, err=%v out=%+v", err, out)
	}
}

func TestRunRemoteExecTimeoutKillsProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	resolved := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"/bin/sh", "-c", fmt.Sprintf("sleep 30 & echo $! > %s; wait", pidFile)}
		in.TimeoutMs = 1000
	})
	started := time.Now()
	out, err := runRemoteExec(context.Background(), resolved, remoteExecTestEnv())
	if err != nil {
		t.Fatalf("a timed-out run must not be an error: %v", err)
	}
	if !out.TimedOut || time.Since(started) > 10*time.Second {
		t.Fatalf("expected a prompt timeout, got %+v after %s", out, time.Since(started))
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("child did not write its background pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid background pid %q", string(data))
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("background child %d survived the timeout", pid)
	}
}

func TestRunRemoteExecParentCancelStopsTheCommand(t *testing.T) {
	resolved := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"sleep", "30"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	_, err := runRemoteExec(ctx, resolved, remoteExecTestEnv())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected the caller's cancellation, got %v", err)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("cancellation took too long: %s", time.Since(started))
	}
}

func TestRunRemoteExecTruncatesAndSanitizesOutput(t *testing.T) {
	truncated := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"/bin/sh", "-c", `head -c 5000 /dev/zero | tr "\0" a`}
		in.MaxOutputBytes = 1024
	})
	out, err := runRemoteExec(context.Background(), truncated, remoteExecTestEnv())
	if err != nil {
		t.Fatalf("runRemoteExec: %v", err)
	}
	if len(out.Stdout) != 1024 || !out.Truncated {
		t.Fatalf("expected 1024 kept bytes and the truncation flag, got len=%d truncated=%t", len(out.Stdout), out.Truncated)
	}

	invalidUTF8 := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"/bin/sh", "-c", `printf 'a\377b'`}
	})
	out, err = runRemoteExec(context.Background(), invalidUTF8, remoteExecTestEnv())
	if err != nil {
		t.Fatalf("runRemoteExec: %v", err)
	}
	if out.Stdout != "a\uFFFDb" {
		t.Fatalf("expected invalid UTF-8 to be replaced, got %q", out.Stdout)
	}
}

func TestRunRemoteExecReportsSignalExit(t *testing.T) {
	resolved := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"/bin/sh", "-c", "kill -TERM $$"}
	})
	out, err := runRemoteExec(context.Background(), resolved, remoteExecTestEnv())
	if err != nil {
		t.Fatalf("runRemoteExec: %v", err)
	}
	if !out.Signaled || out.ExitCode != 143 {
		t.Fatalf("expected signal exit 143, got %+v", out)
	}
}

func TestRunRemoteExecStartFailures(t *testing.T) {
	missing := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Command = []string{"kong-remote-exec-missing-program"}
	})
	if _, err := runRemoteExec(context.Background(), missing, remoteExecTestEnv()); err == nil {
		t.Fatal("expected an error for a program that is not in PATH")
	}
	badCwd := remoteExecTestResolved(t, func(in *kongproto.RemoteExecInput) {
		in.Cwd = filepath.Join(t.TempDir(), "missing")
	})
	if _, err := runRemoteExec(context.Background(), badCwd, remoteExecTestEnv()); err == nil {
		t.Fatal("expected an error for a working directory that does not exist")
	}
}

func TestRemoteExecShellFlag(t *testing.T) {
	cases := map[string]string{
		"/bin/zsh":                       "-c",
		"sh":                             "-c",
		"/bin/bash":                      "-c",
		"cmd.exe":                        "/C",
		"C:\\Windows\\cmd.exe":           "/C",
		"powershell":                     "-Command",
		"pwsh.exe":                       "-Command",
		kongproto.RemoteExecDefaultShell: "-c",
	}
	for shell, want := range cases {
		if got := remoteExecShellFlag(shell); got != want {
			t.Errorf("remoteExecShellFlag(%q) = %q, want %q", shell, got, want)
		}
	}
}

func TestDecideRemoteExecAccess(t *testing.T) {
	cases := []struct {
		name    string
		facts   remoteExecCallerFacts
		allowed bool
	}{
		{name: "local user", facts: remoteExecCallerFacts{Local: true}, allowed: true},
		{name: "manual pairing", facts: remoteExecCallerFacts{HasCredential: true, CredentialKind: "paired"}, allowed: true},
		{name: "same iCloud", facts: remoteExecCallerFacts{HasCredential: true, CredentialKind: "icloud"}, allowed: true},
		{name: "tailscale mesh untrusted", facts: remoteExecCallerFacts{HasCredential: true, CredentialKind: "tailscale"}},
		{name: "tailscale mesh trusted", facts: remoteExecCallerFacts{HasCredential: true, CredentialKind: "tailscale", PeerTrusted: true}, allowed: true},
		{name: "forwarded request without credential", facts: remoteExecCallerFacts{}},
		{name: "unknown credential kind", facts: remoteExecCallerFacts{HasCredential: true, CredentialKind: "other", PeerTrusted: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := decideRemoteExecAccess(tc.facts)
			if tc.allowed {
				if apiErr != nil {
					t.Fatalf("expected access, got %+v", apiErr)
				}
				return
			}
			if apiErr == nil || apiErr.Status != 403 || apiErr.Code != kongproto.ErrCodeRefused {
				t.Fatalf("expected a 403 refusal, got %+v", apiErr)
			}
			if !strings.Contains(apiErr.Message, "kong remote trust <device>") {
				t.Fatalf("refusal must tell the user how to allow the device: %q", apiErr.Message)
			}
		})
	}
}

func TestResolveRemoteExecDevice(t *testing.T) {
	devices := []remoteExecDevice{
		{ID: "hostid:self", HostID: "hostid:self", Label: "This Mac", Self: true},
		{ID: "host:peer-b", HostID: "hostid:bbb", Label: "Studio Mac"},
		{ID: "host:peer-b", HostID: "hostid:bbb", Label: "Studio Mac"},
		{ID: "cred-1", HostID: "hostid:ccc", Label: "Laptop"},
		{ID: "host:peer-d", HostID: "hostid:ddd", Label: "Laptop"},
	}
	cases := []struct {
		host    string
		wantID  string
		wantErr error
	}{
		{host: "HOST:PEER-B", wantID: "host:peer-b"},
		{host: " hostid:BBB ", wantID: "host:peer-b"},
		{host: "studio mac", wantID: "host:peer-b"},
		{host: "hostid:self", wantID: "hostid:self"},
		{host: "Laptop", wantErr: errRemoteExecDeviceAmbiguous},
		{host: "nobody", wantErr: errRemoteExecDeviceNotFound},
		{host: "   ", wantErr: errRemoteExecDeviceRequired},
	}
	for _, tc := range cases {
		device, err := resolveRemoteExecDevice(devices, tc.host)
		if tc.wantErr != nil {
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("resolve %q: got err %v, want %v", tc.host, err, tc.wantErr)
			}
			continue
		}
		if err != nil || device.ID != tc.wantID {
			t.Errorf("resolve %q: got %+v, %v; want id %q", tc.host, device, err, tc.wantID)
		}
	}
}

func TestRemoteExecDeviceErrorStatuses(t *testing.T) {
	notFound := remoteExecDeviceError(errRemoteExecDeviceNotFound, "x")
	if notFound.Status != 404 || notFound.Code != kongproto.ErrCodeNotFound {
		t.Fatalf("unknown device must be a 404: %+v", notFound)
	}
	ambiguous := remoteExecDeviceError(errRemoteExecDeviceAmbiguous, "x")
	if ambiguous.Status != 400 || !strings.Contains(ambiguous.Message, "more than one") {
		t.Fatalf("ambiguous device must be a 400 with a hint: %+v", ambiguous)
	}
	if required := remoteExecDeviceError(errRemoteExecDeviceRequired, ""); required.Status != 400 {
		t.Fatalf("missing device must be a 400: %+v", required)
	}
}

func TestRemoteExecPlannerResolve(t *testing.T) {
	devices := []remoteExecDevice{
		{ID: "hostid:self", HostID: "hostid:self", Label: "This Mac", Self: true},
		{ID: "host:peer-b", HostID: "hostid:bbb", Label: "Studio Mac"},
	}
	peers := map[string]bool{"host:peer-b": true, "hostid:bbb": true}
	plan := remoteExecPlanner{
		selfID:  "hostid:self",
		devices: func() []remoteExecDevice { return devices },
		peerFor: func(nodeID string) (*kongrpc.Client, bool) {
			return &kongrpc.Client{}, peers[nodeID]
		},
	}
	for _, host := range []string{"", "self", "LOCAL", "hostid:self", "This Mac"} {
		device, local, err := plan.resolve(host)
		if err != nil || !local || !device.Self {
			t.Errorf("host %q must run locally, got %+v local=%t err=%v", host, device, local, err)
		}
	}
	device, local, err := plan.resolve("studio mac")
	if err != nil || local || device.HostID != "hostid:bbb" {
		t.Fatalf("expected the peer device, got %+v local=%t err=%v", device, local, err)
	}
	if _, ok := plan.peer(device); !ok {
		t.Fatal("expected a live peer connection for the peer device")
	}
	plan.peerFor = nil
	if _, ok := plan.peer(device); ok {
		t.Fatal("a server without a peer hub must report no peer connection")
	}
	if _, _, err := plan.resolve("nobody"); !errors.Is(err, errRemoteExecDeviceNotFound) {
		t.Fatalf("unknown host must be reported, got %v", err)
	}
	plan.devices = nil
	if _, _, err := plan.resolve("host:peer-b"); !errors.Is(err, errRemoteExecDeviceNotFound) {
		t.Fatalf("missing device list must be reported, got %v", err)
	}
}

func TestRemoteExecPeerErrorMapping(t *testing.T) {
	older := kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "method not found")
	mapped := remoteExecPeerError("Studio Mac", older)
	apiErr, ok := mapped.(*kongproto.APIError)
	if !ok || apiErr.Status != 501 || apiErr.Code != kongproto.ErrCodeNotSupported || !strings.Contains(apiErr.Message, "update Kong") {
		t.Fatalf("an older peer must map to a 501 upgrade hint, got %v", mapped)
	}
	refused := remoteExecPeerError("Studio Mac", kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "not allowed"))
	apiErr, ok = refused.(*kongproto.APIError)
	if !ok || apiErr.Code != kongproto.ErrCodeRefused || apiErr.Status != 403 || !strings.HasPrefix(apiErr.Message, "device \"Studio Mac\": ") {
		t.Fatalf("a peer refusal must keep its code and name the device, got %v", refused)
	}
	timedOut := remoteExecPeerError("Studio Mac", context.DeadlineExceeded)
	apiErr, ok = timedOut.(*kongproto.APIError)
	if !ok || apiErr.Code != kongproto.ErrCodeTimeout {
		t.Fatalf("a deadline must map to a timeout, got %v", timedOut)
	}
	unavailable := remoteExecPeerError("Studio Mac", errors.New("connection reset"))
	apiErr, ok = unavailable.(*kongproto.APIError)
	if !ok || apiErr.Code != kongproto.ErrCodeClientUnavailable || apiErr.Status != 503 {
		t.Fatalf("a transport failure must map to 503, got %v", unavailable)
	}
}

func TestIsRemoteExecInvoke(t *testing.T) {
	cases := []struct {
		req  agentproto.CapabilityInvokeRequest
		want bool
	}{
		{req: agentproto.CapabilityInvokeRequest{Name: ctrlmcp.ToolRemoteExec}, want: true},
		{req: agentproto.CapabilityInvokeRequest{Domain: "Remote", Action: "EXEC"}, want: true},
		{req: agentproto.CapabilityInvokeRequest{Name: ctrlmcp.ToolSessionList}, want: false},
		{req: agentproto.CapabilityInvokeRequest{Domain: "device", Action: "open"}, want: false},
		{req: agentproto.CapabilityInvokeRequest{Name: "remote_exec_other"}, want: false},
	}
	for _, tc := range cases {
		if got := isRemoteExecInvoke(tc.req); got != tc.want {
			t.Errorf("isRemoteExecInvoke(%+v) = %t, want %t", tc.req, got, tc.want)
		}
	}
}

func TestRemoteExecTrustPersistsInStateDir(t *testing.T) {
	dir := t.TempDir()
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatalf("open state dir: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	first := (&Server{db: db, hostID: "hostid:test"}).remoteExecState()
	if first.trustedHosts() != nil && len(first.trustedHosts()) != 0 {
		t.Fatalf("a fresh device must trust nobody, got %v", first.trustedHosts())
	}
	if first.isTrusted("hostid:peer-a") {
		t.Fatal("a fresh device must not trust an arbitrary peer")
	}
	first.setTrusted(" HostID:Peer-A ", true)
	if got := first.trustedHosts(); len(got) != 1 || got[0] != "hostid:peer-a" {
		t.Fatalf("trust must be stored as a normalized host id, got %v", got)
	}

	reloaded := (&Server{db: db, hostID: "hostid:test"}).remoteExecState()
	if !reloaded.isTrusted("HOSTID:PEER-A") {
		t.Fatal("trust must survive a restart and ignore case")
	}
	reloaded.setTrusted("hostid:peer-a", false)
	if reloaded.isTrusted("hostid:peer-a") {
		t.Fatal("untrust must take effect immediately")
	}
	final := (&Server{db: db, hostID: "hostid:test"}).remoteExecState()
	if got := final.trustedHosts(); len(got) != 0 {
		t.Fatalf("an empty trust list must not come back after a restart, got %v", got)
	}
}
