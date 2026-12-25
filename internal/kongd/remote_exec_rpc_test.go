//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// remoteExecRPC returns the API error of a failed call as a value so a test
// can assert on refusals without treating them as fatal.
func remoteExecRPC[T any](ctx context.Context, cli *kongrpc.Client, method string, params any, out *T) *kongproto.APIError {
	err := cli.Call(ctx, method, params, out)
	if err == nil {
		return nil
	}
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return kongproto.NewAPIError(kongproto.ErrCodeInternal, 0, err.Error())
}

func remoteExecCommandArgs(script string) kongproto.RemoteExecInput {
	return kongproto.RemoteExecInput{Command: []string{"/bin/sh", "-c", script}, TimeoutMs: 5000}
}

// Running commands is for the user's devices: a device that is not one of
// them is refused at the door, one of them runs commands with nothing more to
// switch on, and a removed one is refused again.
func TestRemoteExecRPCIsForYourDevices(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	endpoint := "unix://" + filepath.Join(dir, "s.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	owner, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: filepath.Join(dir, "s.sock"), Endpoint: endpoint},
		Endpoint:    endpoint,
		ClientLabel: "remote-exec-owner",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("owner connect: %v", err)
	}
	defer owner.Close(context.Background())

	key := testDeviceKey(0x73)
	link := deviceLinkServer(t, srv, key)
	connect := func() (*kongrpc.Client, error) {
		return kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:      daemonctl.Config{StateDir: t.TempDir()},
			Endpoint:    link.URL,
			ClientLabel: "kongd-peer:test",
			ClientKind:  "mesh_peer",
		})
	}
	invokeArgs := func(script string) json.RawMessage {
		raw, _ := json.Marshal(remoteExecCommandArgs(script))
		return raw
	}

	// 1. A device that is not one of yours cannot connect at all.
	if cli, err := connect(); err == nil {
		cli.Close(context.Background())
		t.Fatal("a device that is not one of yours connected")
	} else if !kongrpc.IsNotInDevices(err) {
		t.Fatalf("refusal = %v, want not in your devices", err)
	}

	// 2. Once it is one of your devices it runs commands, through the RPC
	// and through the tool, and may open or close this computer to bots.
	srv.devicesList().add(key, "caller-dev", "macos", kongproto.DeviceAddedNearby)
	deviceCli, err := connect()
	if err != nil {
		t.Fatalf("connect as one of your devices: %v", err)
	}
	defer deviceCli.Close(context.Background())
	var out kongproto.RemoteExecOutput
	if apiErr := remoteExecRPC(ctx, deviceCli, remoteExecMethod, remoteExecCommandArgs("echo from-device"), &out); apiErr != nil {
		t.Fatalf("remote.exec from one of your devices: %v", apiErr)
	}
	if out.ExitCode != 0 || out.Stdout != "from-device\n" || out.HostID != srv.hostID || out.HostLabel == "" {
		t.Fatalf("unexpected remote.exec result: %+v", out)
	}
	var invoked agentproto.CapabilityInvokeResult
	if apiErr := remoteExecRPC(ctx, deviceCli, "capability.invoke", agentproto.CapabilityInvokeRequest{
		Name: ctrlmcp.ToolRemoteExec, Args: invokeArgs("echo via-tool"),
	}, &invoked); apiErr != nil {
		t.Fatalf("remote_exec tool from one of your devices: %v", apiErr)
	}
	var toolOut kongproto.RemoteExecOutput
	if err := json.Unmarshal(invoked.Result, &toolOut); err != nil || toolOut.Stdout != "via-tool\n" {
		t.Fatalf("unexpected remote_exec tool result: %s (%v)", string(invoked.Result), err)
	}
	var bots agentproto.BotComputerAccess
	const botAccess = "agent.bots.computer.access"
	if apiErr := remoteExecRPC(ctx, deviceCli, botAccess, agentproto.BotComputerAccessInput{}, &bots); apiErr != nil || bots.Access != agentproto.BotsFree || bots.Home {
		t.Fatalf("a computer without bots answers %+v, %v", bots, apiErr)
	}
	if apiErr := remoteExecRPC(ctx, deviceCli, botAccess, agentproto.BotComputerAccessInput{Access: agentproto.BotsNever}, &bots); apiErr != nil || bots.Access != agentproto.BotsNever {
		t.Fatalf("one of your devices closing this computer to bots: %+v, %v", bots, apiErr)
	}

	// 3. Removing the device closes the door again.
	if _, err := srv.devicesList().remove(key); err != nil {
		t.Fatalf("remove: %v", err)
	}
	out = kongproto.RemoteExecOutput{}
	if apiErr := remoteExecRPC(ctx, deviceCli, remoteExecMethod, remoteExecCommandArgs("echo again"), &out); apiErr == nil {
		t.Fatalf("a removed device still runs commands: %+v", out)
	}
	if cli, err := connect(); err == nil {
		cli.Close(context.Background())
		t.Fatal("a removed device connected again")
	}

	// 4. Bad input is a client error, not a refusal.
	out = kongproto.RemoteExecOutput{}
	if apiErr := remoteExecRPC(ctx, owner, remoteExecMethod, kongproto.RemoteExecInput{}, &out); apiErr == nil || apiErr.Status != 400 {
		t.Fatalf("expected 400 for an empty command, got %+v", apiErr)
	}

	// 5. The local user runs commands.
	out = kongproto.RemoteExecOutput{}
	if apiErr := remoteExecRPC(ctx, owner, remoteExecMethod, remoteExecCommandArgs("echo local"), &out); apiErr != nil {
		t.Fatalf("owner remote.exec: %v", apiErr)
	}
	if out.Stdout != "local\n" {
		t.Fatalf("unexpected local result: %+v", out)
	}
}

func readRemoteExecAudit(t *testing.T, srv *Server) (string, []kongproto.RemoteHostAuditRecord) {
	t.Helper()
	srv.remoteHost.audit.writeOut()
	raw, err := os.ReadFile(filepath.Join(srv.cfg.StateDir, remoteHostAuditFileName))
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	var records []kongproto.RemoteHostAuditRecord
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec kongproto.RemoteHostAuditRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode audit line %q: %v", line, err)
		}
		if rec.Event == remoteExecAuditEvent {
			records = append(records, rec)
		}
	}
	return string(raw), records
}

func TestRemoteExecAuditRecords(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{
		ExtraListeners: []string{"tcp://127.0.0.1:0"},
	})
	endpoint := "unix://" + filepath.Join(dir, "s.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	owner, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: filepath.Join(dir, "s.sock"), Endpoint: endpoint},
		Endpoint:    endpoint,
		ClientLabel: "remote-exec-owner",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("owner connect: %v", err)
	}
	defer owner.Close(context.Background())

	deviceKey := testDeviceKey(0x74)
	srv.devicesList().add(deviceKey, "caller-dev", "macos", kongproto.DeviceAddedNearby)
	meshCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    deviceLinkServer(t, srv, deviceKey).URL,
		ClientLabel: "kongd-peer:test",
		ClientKind:  "mesh_peer",
	})
	if err != nil {
		t.Fatalf("device connect: %v", err)
	}
	defer meshCli.Close(context.Background())

	// 1. Environment values and stdin reach the command but never the audit log.
	const (
		envSecret   = "ENV-SECRET-MUST-STAY-OUT-OF-THE-AUDIT-LOG"
		stdinSecret = "STDIN-SECRET-MUST-STAY-OUT-OF-THE-AUDIT-LOG"
	)
	secretInput := kongproto.RemoteExecInput{
		Command:   []string{"/bin/sh", "-c", `cat; printf %s "$AUDIT_SECRET"`},
		Env:       map[string]string{"AUDIT_SECRET": envSecret},
		Stdin:     stdinSecret,
		TimeoutMs: 5000,
	}
	var out kongproto.RemoteExecOutput
	if apiErr := remoteExecRPC(ctx, meshCli, remoteExecMethod, secretInput, &out); apiErr != nil {
		t.Fatalf("remote.exec from one of your devices: %v", apiErr)
	}
	if out.Stdout != stdinSecret+envSecret {
		t.Fatalf("the command must receive stdin and env: %q", out.Stdout)
	}

	// 2. A failed run and a timed-out run are recorded with their own results.
	out = kongproto.RemoteExecOutput{}
	if apiErr := remoteExecRPC(ctx, owner, remoteExecMethod, remoteExecCommandArgs("exit 3"), &out); apiErr != nil {
		t.Fatalf("owner remote.exec with exit 3: %v", apiErr)
	}
	out = kongproto.RemoteExecOutput{}
	if apiErr := remoteExecRPC(ctx, owner, remoteExecMethod, kongproto.RemoteExecInput{
		Command: []string{"sleep", "30"}, TimeoutMs: 1000,
	}, &out); apiErr != nil || !out.TimedOut {
		t.Fatalf("expected a timed-out run, got %+v (%v)", out, apiErr)
	}

	raw, records := readRemoteExecAudit(t, srv)
	if strings.Contains(raw, envSecret) || strings.Contains(raw, stdinSecret) {
		t.Fatalf("audit log leaked an environment value or stdin: %s", raw)
	}
	if len(records) != 3 {
		t.Fatalf("expected 3 remote.exec audit records, got %d: %+v", len(records), records)
	}
	ran, failed, timedOut := records[0], records[1], records[2]

	wantCommand := fmt.Sprintf("command=%q", `/bin/sh -c cat; printf %s "$AUDIT_SECRET"`)
	if ran.Result != remoteExecAuditOK || ran.DeviceKey != deviceKey || ran.Target != "/bin/sh" || !strings.HasSuffix(ran.Detail, wantCommand) {
		t.Fatalf("the accepted run must record who ran which command: %+v", ran)
	}
	if strings.Contains(ran.Detail, envSecret) {
		t.Fatalf("the audit detail leaked the environment value: %+v", ran)
	}
	for _, local := range []kongproto.RemoteHostAuditRecord{failed, timedOut} {
		if local.DeviceKey != "" || local.PrincipalKind != "peer" {
			t.Fatalf("a local run must be recorded as a local user: %+v", local)
		}
	}
	if failed.Result != remoteExecAuditError || !strings.Contains(failed.Detail, "exit=3 ") {
		t.Fatalf("a non-zero exit is an error result: %+v", failed)
	}
	if timedOut.Result != remoteExecAuditTimeout || !strings.Contains(timedOut.Detail, "exit=-1 ") {
		t.Fatalf("a timed-out run is a timeout result: %+v", timedOut)
	}
}

func TestRemoteExecSessionBoundInvokeFollowsRuntimeMode(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	endpoint := "unix://" + filepath.Join(dir, "s.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	owner, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: filepath.Join(dir, "s.sock"), Endpoint: endpoint},
		Endpoint:    endpoint,
		ClientLabel: "remote-exec-owner",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("owner connect: %v", err)
	}
	defer owner.Close(context.Background())

	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if err := owner.Call(ctx, "agent.project.add", map[string]any{
		"name": "Remote exec", "root_path": t.TempDir(),
	}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	newSession := func(mode string) string {
		t.Helper()
		var resp struct {
			Session agentproto.Session `json:"session"`
		}
		if err := owner.Call(ctx, "agent.session.create", map[string]any{
			"project_id": projResp.Project.ID, "runtime_mode": mode,
		}, &resp); err != nil {
			t.Fatalf("agent.session.create %s: %v", mode, err)
		}
		return resp.Session.ID
	}
	readOnly := newSession(agentproto.RuntimeModeReadOnly)
	writable := newSession(agentproto.RuntimeModeWorkspaceWrite)

	marker := filepath.Join(t.TempDir(), "ran")
	script := fmt.Sprintf("printf ran > %q", marker)
	invoke := func(sessionID string) (*kongproto.APIError, kongproto.RemoteExecOutput) {
		t.Helper()
		args, err := json.Marshal(remoteExecCommandArgs(script))
		if err != nil {
			t.Fatalf("encode remote_exec args: %v", err)
		}
		var invoked agentproto.CapabilityInvokeResult
		apiErr := remoteExecRPC(ctx, owner, "capability.invoke", agentproto.CapabilityInvokeRequest{
			Name: ctrlmcp.ToolRemoteExec, SessionID: sessionID, Args: args,
		}, &invoked)
		if apiErr != nil {
			return apiErr, kongproto.RemoteExecOutput{}
		}
		var out kongproto.RemoteExecOutput
		if err := json.Unmarshal(invoked.Result, &out); err != nil {
			t.Fatalf("decode remote_exec result: %v", err)
		}
		return nil, out
	}

	// 1. A read-only session is refused before anything runs.
	if apiErr, _ := invoke(readOnly); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("a read-only session must be refused, got %+v", apiErr)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("a refused read-only session must not run the command")
	}
	if apiErr, _ := invoke("sess-does-not-exist"); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("an unknown session must be refused, got %+v", apiErr)
	}

	// 2. A workspace-write session runs on this device.
	apiErr, out := invoke(writable)
	if apiErr != nil {
		t.Fatalf("a workspace-write session must run the command: %v", apiErr)
	}
	if out.ExitCode != 0 || out.HostID != srv.hostID {
		t.Fatalf("unexpected result: %+v", out)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "ran" {
		t.Fatalf("the workspace-write session must run the command, got %q (%v)", string(data), err)
	}

	// 3. Both outcomes are in the audit log under their session.
	_, records := readRemoteExecAudit(t, srv)
	var sawDenied, sawRun bool
	for _, rec := range records {
		switch {
		case rec.SessionID == readOnly && rec.Result == remoteExecAuditDenied && strings.Contains(rec.Detail, "read-only"):
			sawDenied = true
		case rec.SessionID == writable && rec.Result == remoteExecAuditOK:
			sawRun = true
		}
	}
	if !sawDenied || !sawRun {
		t.Fatalf("expected a denied read-only record and an ok writable record, got %+v", records)
	}
}
