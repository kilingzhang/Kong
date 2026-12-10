package kongd

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/wsfs"
)

func TestWSFSAndWorkspaceRPCsOverMeshLink(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// Prepare a real temp git repo on Host A.
	repoDir := t.TempDir()
	extraDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello_wsfs repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "build.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extraDir, "Engine.ini"), []byte("UE=5.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitInit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGitInit("init", "-b", "main")
	runGitInit("config", "user.email", "test@example.com")
	runGitInit("config", "user.name", "Test")
	runGitInit("remote", "add", "origin", "https://tokenuser:supersecret@example.com/org/repo.git")
	runGitInit("add", ".")
	runGitInit("commit", "-m", "initial")

	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, _ := startLinkedTestServer(t, daemonctl.Config{})
	srvA.transports.wsfs.store.SetDisableSleepLock(true)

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
	if _, err := unixB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:node-a",
			Label:     "Host A",
			Endpoints: []string{deviceEndpoint(cardA)},
			Card:      &cardA,
			Token:     tokAforB,
		},
	}); err != nil {
		t.Fatalf("hosts.put A on B: %v", err)
	}

	var cliToA *kongrpc.Client
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if c, ok := srvB.transports.peerHub.PeerClient("host:node-a"); ok {
			cliToA = c
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if cliToA == nil {
		t.Fatal("peerHub B did not connect to Host A in time")
	}

	// Create a project & session on Host A so workspace.capability can reference it.
	projOut, err := unixA.CallRaw(ctx, "agent.project.add", map[string]any{"root_path": repoDir})
	if err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var addedProj struct {
		Project agentproto.Project `json:"project"`
	}
	_ = json.Unmarshal(projOut, &addedProj)

	sessOut, err := unixA.CallRaw(ctx, "agent.session.create", map[string]any{
		"project_id":   addedProj.Project.ID,
		"title":        "attached-session",
		"runtime_mode": agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	var createdSess struct {
		Session agentproto.Session `json:"session"`
	}
	_ = json.Unmarshal(sessOut, &createdSess)

	lease, err := srvA.CreateWorkspaceAttachmentLease(wsfs.CreateLeaseOptions{
		SessionID:   createdSess.Session.ID,
		RepoName:    "repo",
		RootPath:    repoDir,
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		ExtraRoots: []kongproto.ExtraRoot{
			{Alias: "ue", Scope: kongproto.ExtraRootScopeDir, ReadOnly: true, HostPath: extraDir},
		},
	})
	if err != nil {
		t.Fatalf("CreateWorkspaceAttachmentLease: %v", err)
	}
	auth := kongproto.WSFSAuth{
		AttachmentID:    lease.Attachment.AttachmentID,
		CapabilityToken: lease.Attachment.CapabilityToken,
	}

	// Subscribe to /api/wsfs/changes over PeerProxyTransport from Runner B to Host A.
	_, tr, ok := srvB.transports.peerHub.PeerProxyTransport("host:node-a")
	if !ok || tr == nil {
		t.Fatal("PeerProxyTransport unavailable")
	}
	changesURL := "http://localhost" + kongproto.WSFSChangesPath + "?attachment_id=" + auth.AttachmentID
	chgReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, changesURL, nil)
	chgReq.Header.Set("X-Kong-WSFS-Token", auth.CapabilityToken)
	cliToA.PrepareNodeHTTPRequest(chgReq)
	chgResp, err := (&http.Client{Transport: tr}).Do(chgReq)
	if err != nil {
		t.Fatalf("GET %s: %v", kongproto.WSFSChangesPath, err)
	}
	defer chgResp.Body.Close()
	if chgResp.StatusCode != http.StatusOK {
		t.Fatalf("changes stream status = %d", chgResp.StatusCode)
	}
	chgScanner := bufio.NewScanner(chgResp.Body)
	if !chgScanner.Scan() {
		t.Fatalf("expected initial ping frame, err=%v", chgScanner.Err())
	}

	// 1. Virtual .git config sanitization & read-only enforcement.
	var gitCfgOut kongproto.WSFSReadOutput
	if err := cliToA.Call(ctx, "wsfs.read", kongproto.WSFSReadInput{WSFSAuth: auth, Path: ".git/config"}, &gitCfgOut); err != nil {
		t.Fatalf("wsfs.read(.git/config): %v", err)
	}
	if strings.Contains(string(gitCfgOut.Data), "supersecret") {
		t.Fatalf(".git/config leaked token: %s", string(gitCfgOut.Data))
	}
	if err := cliToA.Call(ctx, "wsfs.write", kongproto.WSFSWriteInput{
		WSFSAuth: auth,
		Path:     ".git/HEAD",
		Data:     []byte("tamper"),
		Truncate: true,
	}, nil); err == nil {
		t.Fatal("expected 403 when writing .git/HEAD")
	}

	// 2. Write a file from Runner B over mesh and verify POSIX + causal barrier on workspace.exec.
	var wOut kongproto.WSFSWriteOutput
	if err := cliToA.Call(ctx, "wsfs.write", kongproto.WSFSWriteInput{
		WSFSAuth: auth,
		Path:     "hello_remote.txt",
		Data:     []byte("hello_wsfs from runner B\n"),
		Create:   true,
	}, &wOut); err != nil {
		t.Fatalf("wsfs.write(hello_remote.txt): %v", err)
	}
	if wOut.WriteSeq == 0 {
		t.Fatal("expected WriteSeq > 0")
	}

	// Changes stream must emit the mutation with OriginAttachmentID + OriginWriteSeq.
	if !chgScanner.Scan() {
		t.Fatalf("expected change event on stream: %v", chgScanner.Err())
	}
	var ev kongproto.WSFSChangeEvent
	if err := json.Unmarshal(chgScanner.Bytes(), &ev); err != nil || ev.Type != "changes" || ev.OriginAttachmentID != auth.AttachmentID || ev.OriginWriteSeq < wOut.WriteSeq {
		t.Fatalf("unexpected wsfs change frame: %+v (%v)", ev, err)
	}

	mountRoot := "/tmp/runner-mount/repo"
	var execOut kongproto.WorkspaceExecOutput
	if err := cliToA.Call(ctx, "workspace.exec", kongproto.WorkspaceExecInput{
		WSFSAuth:    auth,
		Command:     "pwd && cat " + mountRoot + "/hello_remote.txt",
		Cwd:         mountRoot,
		MountRoot:   mountRoot,
		MinWriteSeq: wOut.WriteSeq,
	}, &execOut); err != nil {
		t.Fatalf("workspace.exec: %v", err)
	}
	if execOut.ExitCode != 0 || !strings.Contains(execOut.Stdout, "hello_wsfs from runner B") || !strings.Contains(execOut.Stdout, mountRoot) {
		t.Fatalf("unexpected workspace.exec output: %+v", execOut)
	}

	// 3. workspace.search finds the newly written token + files, plus extra_root read works.
	var searchOut kongproto.WorkspaceSearchOutput
	if err := cliToA.Call(ctx, "workspace.search", kongproto.WorkspaceSearchInput{
		WSFSAuth:    auth,
		Kind:        "content",
		Query:       "hello_wsfs",
		MinWriteSeq: wOut.WriteSeq,
	}, &searchOut); err != nil {
		t.Fatalf("workspace.search: %v", err)
	}
	if len(searchOut.Matches) < 2 {
		t.Fatalf("expected >= 2 matches for hello_wsfs, got %+v", searchOut.Matches)
	}

	var extraRead kongproto.WSFSReadOutput
	if err := cliToA.Call(ctx, "wsfs.read", kongproto.WSFSReadInput{WSFSAuth: auth, RootAlias: "ue", Path: "Engine.ini"}, &extraRead); err != nil {
		t.Fatalf("wsfs.read extra_root: %v", err)
	}
	if !strings.Contains(string(extraRead.Data), "UE=5.5") {
		t.Fatalf("unexpected extra_root content: %q", string(extraRead.Data))
	}

	// 4. workspace.git status/branches + workspace.capability allowlist check.
	var gitOut kongproto.WorkspaceGitOutput
	if err := cliToA.Call(ctx, "workspace.git", kongproto.WorkspaceGitInput{
		WSFSAuth:    auth,
		Action:      "branches",
		MinWriteSeq: wOut.WriteSeq,
	}, &gitOut); err != nil {
		t.Fatalf("workspace.git branches: %v", err)
	}
	if err := cliToA.Call(ctx, "workspace.capability", kongproto.WorkspaceCapabilityInput{
		WSFSAuth: auth,
		Name:     "remote_exec",
		Args:     []byte(`{"command":"id"}`),
	}, nil); err == nil {
		t.Fatal("expected 403 for disallowed capability name on workspace.capability")
	}
	var capRes json.RawMessage
	if err := cliToA.Call(ctx, "workspace.capability", kongproto.WorkspaceCapabilityInput{
		WSFSAuth: auth,
		Name:     "service_list",
		Args:     []byte(`{}`),
	}, &capRes); err != nil {
		t.Fatalf("workspace.capability(service_list): %v", err)
	}

	// 5. Renew and release lease; release rejects subsequent access and closes stream.
	var renewOut kongproto.WSFSLeaseRenewOutput
	if err := cliToA.Call(ctx, "wsfs.lease.renew", kongproto.WSFSLeaseRenewInput{WSFSAuth: auth}, &renewOut); err != nil || renewOut.ExpiresAtUnixMs <= 0 {
		t.Fatalf("wsfs.lease.renew: %+v err=%v", renewOut, err)
	}
	var relOut kongproto.WSFSLeaseReleaseOutput
	if err := cliToA.Call(ctx, "wsfs.lease.release", kongproto.WSFSLeaseReleaseInput{WSFSAuth: auth}, &relOut); err != nil || !relOut.Released {
		t.Fatalf("wsfs.lease.release: %+v err=%v", relOut, err)
	}
	if err := cliToA.Call(ctx, "wsfs.stat", kongproto.WSFSStatInput{WSFSAuth: auth, Path: "README.md"}, nil); err == nil {
		t.Fatal("expected released lease stat to fail")
	}

	// 6. wsfs.open_settings reports availability without spawning UI under custom test mounter.
	srvA.transports.wsfsMounts = newRunnerMountManager(srvA, &testInMemMounter{mountDir: t.TempDir()})
	var openOut kongproto.WSFSOpenSettingsOutput
	if err := cliToA.Call(ctx, "wsfs.open_settings", nil, &openOut); err != nil {
		t.Fatalf("wsfs.open_settings: %v", err)
	}
	if !openOut.SupportsAttachedWorkspace || openOut.AttachedWorkspaceStatus != kongproto.AttachedWorkspaceStatusReady {
		t.Fatalf("unexpected wsfs.open_settings result: %+v", openOut)
	}
}
