package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/wsfs"
	"kong/internal/wsfsclient"
	"kong/internal/wsfsmount"
)

type testInMemMounter struct {
	mountDir string
}

func (m *testInMemMounter) CheckAvailable() (bool, string) {
	return true, kongproto.AttachedWorkspaceStatusReady
}

func (m *testInMemMounter) Mount(_ context.Context, client *wsfsclient.Client, repoName string) (*wsfsmount.MountHandle, error) {
	att := client.Attachment()
	mp := filepath.Join(m.mountDir, att.AttachmentID, repoName)
	_ = os.MkdirAll(mp, 0o755)
	return &wsfsmount.MountHandle{
		AttachmentID: att.AttachmentID,
		MountRoot:    mp,
		Client:       client,
	}, nil
}

func TestAttachedWorkspaceEndToEndExtraRootsSwarmAndZeroPersistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// Project with .uproject and an external SDK dir on Host A.
	repoDir := t.TempDir()
	sdkDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "MyGame.uproject"), []byte(`{"EngineAssociation":"5.5"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.txt"), []byte("host-initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdkDir, "SDK.txt"), []byte("ue-sdk-5.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if found, _ := agentsvc.DetectUnrealProjectExtraRoot(repoDir); !found {
		t.Fatal("expected DetectUnrealProjectExtraRoot to detect MyGame.uproject")
	}

	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	srvA.transports.wsfs.store.SetDisableSleepLock(true)
	srvB.transports.wsfsMounts = newRunnerMountManager(srvB, &testInMemMounter{mountDir: t.TempDir()})

	connectUnix := func(dir string) *kongrpc.Client {
		sock := filepath.Join(dir, "s.sock")
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:   daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
			Endpoint: "unix://" + sock,
		})
		if err != nil {
			t.Fatalf("connect unix %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	unixA := connectUnix(dirA)
	unixB := connectUnix(dirB)

	tokAforB, _, err := unixA.MintPairedClient(ctx, "Runner B")
	if err != nil {
		t.Fatal(err)
	}
	tokBforA, _, err := unixB.MintPairedClient(ctx, "Host A")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unixA.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: "host:runner-b", Label: "Runner B", Endpoints: []string{deviceEndpoint(cardB)}, Card: &cardB, Token: tokBforA},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := unixB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{ID: cardA.HostID, Label: "Host A", Endpoints: []string{deviceEndpoint(cardA)}, Card: &cardA, Token: tokAforB},
	}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		_, okAB := srvA.transports.peerHub.PeerClient("host:runner-b")
		_, okBA := srvB.transports.peerHub.PeerClient(cardA.HostID)
		if okAB && okBA {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if _, ok := srvA.transports.peerHub.PeerClient("host:runner-b"); !ok {
		t.Fatal("A->B link did not establish")
	}
	if _, ok := srvB.transports.peerHub.PeerClient(cardA.HostID); !ok {
		t.Fatal("B->A link did not establish")
	}

	// Register project on Host A and configure extra_roots via RPC.
	projRaw, err := unixA.CallRaw(ctx, "agent.project.add", map[string]any{"name": "MyGame", "root_path": repoDir})
	if err != nil {
		t.Fatal(err)
	}
	var addedProj struct {
		Project agentproto.Project `json:"project"`
	}
	_ = json.Unmarshal(projRaw, &addedProj)

	extraOut, err := unixA.CallRaw(ctx, "agent.project.extra_roots.set", map[string]any{
		"project_id": addedProj.Project.ID,
		"extra_roots": []kongproto.ExtraRoot{
			{Alias: "ue-sdk", Scope: kongproto.ExtraRootScopeDir, ReadOnly: true, HostPath: sdkDir},
		},
	})
	if err != nil {
		t.Fatalf("agent.project.extra_roots.set: %v", err)
	}
	var updatedProj struct {
		Project agentproto.Project `json:"project"`
	}
	_ = json.Unmarshal(extraOut, &updatedProj)
	if len(updatedProj.Project.ExtraRoots) != 1 || updatedProj.Project.ExtraRoots[0].Alias != "ue-sdk" {
		t.Fatalf("unexpected ExtraRoots after RPC: %+v", updatedProj.Project.ExtraRoots)
	}

	// Host A creates a session placed on Runner B in attached mode.
	hostSess, _, err := srvA.agent.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID:           addedProj.Project.ID,
		Title:               "remote-attach-e2e",
		RuntimeMode:         agentproto.RuntimeModeWorkspaceWrite,
		WorkspaceAttachMode: kongproto.WorkspaceAttachModeAttach,
		UserSelection: &agentproto.ExecutionProfile{
			Driver:              agentproto.EngineFake,
			ServerID:            "host:runner-b",
			WorkspaceAttachMode: kongproto.WorkspaceAttachModeAttach,
		},
	})
	if err != nil {
		t.Fatalf("CreateSessionWithContext on A: %v", err)
	}

	// Host A acquires wsfs lease for this session and invokes Runner B via remote.Driver.
	remoteDrv, ok := srvA.agent.Driver(agentproto.DriverRemote)
	if !ok || remoteDrv == nil {
		t.Fatal("remote driver not registered")
	}
	// Trigger OpenSession exactly as AcquireManagedProviderSession does: create Host A lease first.
	lease, err := srvA.SessionWorkspaceLease(wsfs.CreateLeaseOptions{
		HostDeviceKey: srvA.hostID,
		SessionID:     hostSess.ID,
		RepoName:      "MyGame",
		RootPath:      repoDir,
		RuntimeMode:   agentproto.RuntimeModeWorkspaceWrite,
		ExtraRoots:    updatedProj.Project.ExtraRoots,
	})
	if err != nil {
		t.Fatalf("SessionWorkspaceLease: %v", err)
	}

	ps, err := remoteDrv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:          hostSess.ID,
		ProviderInstanceID: "remote:host:runner-b",
		ServerID:           "host:runner-b",
		RuntimeMode:        agentproto.RuntimeModeWorkspaceWrite,
		Profile: agentproto.ExecutionProfile{
			Driver:   agentproto.EngineFake,
			ServerID: "host:runner-b",
		},
		AttachedWorkspace: lease.Attachment.Clone(),
		Ephemeral:         true,
	})
	if err != nil {
		t.Fatalf("remote.Driver OpenSession with AttachedWorkspace: %v", err)
	}

	remoteSessID := ps.NativeThreadID()
	runnerSess, runnerProj, found := srvB.agent.FindSessionAny(remoteSessID)
	if !found || !runnerSess.IsEphemeral() || !runnerSess.HasAttachedWorkspace() {
		t.Fatalf("expected ephemeral attached session on Runner B, got found=%v sess=%+v", found, runnerSess)
	}
	if !agentproto.IsEphemeralProjectID(runnerProj.ID) {
		t.Fatalf("expected ephemeral project ID on Runner B, got %q", runnerProj.ID)
	}

	for _, listed := range agentproto.ProjectIndexForWire(srvB.agent.Index()).Sessions {
		if listed.ID == remoteSessID {
			t.Fatal("Runner B lists its copy of the session next to the session itself")
		}
	}

	// Runner B's kong.db must have ZERO persisted projects or sessions for this attached run.
	dbB, err := kongdb.OpenStateDir(dirB)
	if err != nil {
		t.Fatal(err)
	}
	storedState, err := dbB.LoadAgentStore()
	_ = dbB.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(storedState.Projects) != 0 || len(storedState.Sessions) != 0 {
		t.Fatalf("expected zero disk DB persistence on Runner B, got %d projects / %d sessions", len(storedState.Projects), len(storedState.Sessions))
	}

	// Runner B writes through wsfsclient & calls workspace_exec / workspace_search back on Host A via ctrlmcp Gateway!
	vc := srvB.runnerWSFSClient(lease.Attachment.AttachmentID)
	if vc == nil {
		t.Fatal("expected live wsfsclient on Runner B")
	}
	wb := vc.NewWriteBuffer("runner_out.txt", true, true, false, nil)
	if err := vc.StageWrite(ctx, wb, 0, []byte("written_via_runner_b\n")); err != nil {
		t.Fatal(err)
	}
	if err := vc.FlushWriteBuffer(ctx, wb); err != nil {
		t.Fatal(err)
	}

	if _, _, err := srvB.sched.Gateway.AttachSession(&runnerSess); err != nil {
		t.Fatal(err)
	}
	searchRes, err := srvB.sched.Gateway.CallTool(ctx, remoteSessID, ctrlmcp.ToolWorkspaceSearch, json.RawMessage(`{"kind":"content","query":"ue-sdk-5.5","root_alias":"ue-sdk"}`))
	if err != nil {
		t.Fatalf("CallTool(workspace_search): %v", err)
	}
	if !strings.Contains(string(searchRes), "SDK.txt") {
		t.Fatalf("workspace_search extra_root missed SDK.txt: %s", string(searchRes))
	}

	execRes, err := srvB.sched.Gateway.CallTool(ctx, remoteSessID, ctrlmcp.ToolWorkspaceExec, json.RawMessage(`{"command":"cat runner_out.txt"}`))
	if err != nil {
		t.Fatalf("CallTool(workspace_exec): %v", err)
	}
	if !strings.Contains(string(execRes), "written_via_runner_b") {
		t.Fatalf("workspace_exec missed runner_out.txt: %s", string(execRes))
	}

	// Deleting session on Runner B and archiving on Host A tears down mount & lease cleanly.
	_ = ps.Close()
	if _, err := srvB.agent.DeleteSession(ctx, remoteSessID); err != nil {
		t.Fatalf("DeleteSession on B: %v", err)
	}
	if _, err := srvA.agent.ArchiveSession(ctx, hostSess.ID); err != nil {
		t.Fatalf("ArchiveSession on A: %v", err)
	}
	if srvB.runnerWSFSClient(lease.Attachment.AttachmentID) != nil {
		t.Fatal("expected Runner B wsfsclient torn down after session deletion")
	}
	if _, err := srvA.transports.wsfs.store.Authorize(lease.Attachment.AttachmentID, lease.Attachment.CapabilityToken); err == nil {
		t.Fatal("expected Host A lease revoked after ArchiveSession")
	}
}
