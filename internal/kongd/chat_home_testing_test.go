package kongd

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/fake"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// homeServer is a test server that can be stopped and started again with the
// data it had.
type homeServer struct {
	*Server
	dir, mounts string
	engine      *recordingDriver
	rpc         *kongrpc.Client
	card        kongproto.NodeCard
	stop        func()
	// before are what was done to the server before it ran.
	before []func(*homeServer)
}

// chatHomePair is a computer with a project, and one with the chats that work
// on it.
type chatHomePair struct {
	project, chat *homeServer
	repo          string
	projectID     string
}

func startHomeServer(t *testing.T, ctx context.Context, dir, mounts string, before ...func(*homeServer)) *homeServer {
	t.Helper()
	cfg := linkedTestConfig(daemonctl.Config{DisableMCPHTTP: true, StateDir: dir, SocketPath: filepath.Join(dir, "s.sock")})
	cfg.Endpoint = "unix://" + cfg.SocketPath
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	srv.transports.wsfs.store.SetDisableSleepLock(true)
	srv.transports.wsfsMounts = newRunnerMountManager(srv, &testInMemMounter{mountDir: mounts})
	hs := &homeServer{Server: srv, dir: dir, mounts: mounts, before: before}
	hs.engine = &recordingDriver{name: agentproto.EngineFake, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: srv.agent})}
	srv.agent.RegisterDriver(hs.engine)
	for _, do := range before {
		do(hs)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Run(runCtx)
	}()
	hs.stop = func() {
		if hs.rpc != nil {
			hs.rpc.Close(context.Background())
			hs.rpc = nil
		}
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the server did not stop")
		}
	}
	t.Cleanup(func() { hs.stop() })

	eventually(t, "the server to start", func() bool {
		st, err := daemonctl.Status(ctx, cfg)
		return err == nil && st.Running
	})
	hs.card = waitLinkedCard(t, srv)
	if hs.rpc, err = kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, Endpoint: cfg.Endpoint}); err != nil {
		t.Fatal(err)
	}
	return hs
}

// shortDir is a temporary folder whose path is short enough for a socket.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "kong-ch-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func newChatHomePair(t *testing.T, ctx context.Context, before ...func(*homeServer)) *chatHomePair {
	t.Helper()
	// Both report that they can open each other's files, whatever this Mac allows.
	t.Setenv("KONG_FSKIT_TEST_SOCKET", "on")
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &chatHomePair{repo: repo}
	if err := os.WriteFile(filepath.Join(p.repo, "main.txt"), []byte("project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.com"},
		{"add", "."},
		{"commit", "-q", "-m", "first"},
	} {
		runGitTest(t, p.repo, args...)
	}
	p.project = startHomeServer(t, ctx, shortDir(t), t.TempDir(), before...)
	p.chat = startHomeServer(t, ctx, shortDir(t), t.TempDir(), before...)
	makeTestDevices(t, p.project.Server, p.chat.Server)
	p.linkUp(t, ctx)
	var added struct {
		Project agentproto.Project `json:"project"`
	}
	callInto(t, ctx, p.project.rpc, "agent.project.add", map[string]any{"name": "Game", "root_path": p.repo}, &added)
	p.projectID = added.Project.ID
	return p
}

// linkUp connects the two servers. A server that was started again listens on
// other addresses.
func (p *chatHomePair) linkUp(t *testing.T, ctx context.Context) {
	t.Helper()
	put := func(from, to *homeServer) {
		callInto(t, ctx, from.rpc, "hosts.put", kongproto.HostsPutInput{
			Host: kongproto.HostRecord{ID: to.card.HostID, Label: to.card.HostID, Endpoints: []string{deviceEndpoint(to.card)}, Card: &to.card},
		}, nil)
	}
	put(p.project, p.chat)
	put(p.chat, p.project)
	deadline := time.Now().Add(25 * time.Second)
	for !p.chat.sees(p.project) || !p.project.sees(p.chat) {
		if time.Now().After(deadline) {
			t.Fatal("the two servers did not link")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (hs *homeServer) sees(other *homeServer) bool {
	_, ok := hs.transports.peerHub.PeerClient(other.hostID)
	return ok
}

// restart stops a server and starts it again on the same data.
func (p *chatHomePair) restart(t *testing.T, ctx context.Context, which **homeServer) {
	t.Helper()
	old := *which
	old.stop()
	*which = startHomeServer(t, ctx, old.dir, old.mounts, old.before...)
	p.linkUp(t, ctx)
}

// create starts a chat on the chat's computer in the project of the other.
func (p *chatHomePair) create(t *testing.T, ctx context.Context, extra map[string]any) agentproto.Session {
	t.Helper()
	params := map[string]any{"project_id": p.projectID, "project_host": p.project.hostID, "engine": agentproto.EngineFake, "title": "Chat"}
	for k, v := range extra {
		params[k] = v
	}
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, ctx, p.chat.rpc, "agent.session.create", params, &created)
	return created.Session
}

func (p *chatHomePair) send(t *testing.T, ctx context.Context, sessionID, prompt string) {
	t.Helper()
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sessionID, "prompt": prompt, "skip_translation": true}, nil)
	eventually(t, "the turn to settle", func() bool {
		sess, _, ok := p.chat.agent.FindSession(sessionID)
		return ok && sess.Status != "running" && !p.chat.agent.HasActiveTurn(sessionID)
	})
}

func (p *chatHomePair) settle(t *testing.T, ctx context.Context, sessionID string) {
	t.Helper()
	callInto(t, ctx, p.chat.rpc, "agent.session.settle", map[string]any{"session_id": sessionID, "settled": true}, nil)
}

// session is the chat as the chat's computer has it.
func (p *chatHomePair) session(t *testing.T, sessionID string) agentproto.Session {
	t.Helper()
	sess, _, ok := p.chat.agent.FindSession(sessionID)
	if !ok {
		t.Fatalf("session %s is gone", sessionID)
	}
	return sess
}

// loan is the chat as the project's computer knows it.
func (p *chatHomePair) loan(sessionID string) (agentproto.Session, bool) {
	sess, _, ok := p.project.agent.LentSession(sessionID)
	return sess, ok
}

// mounted reports whether the project's folder is mounted for a chat.
func (p *chatHomePair) mounted(sessionID string) bool {
	return p.chat.transports.wsfsMounts.clientForSession(sessionID) != nil
}

// tool calls a tool the way the agent of a chat does.
func (p *chatHomePair) tool(t *testing.T, ctx context.Context, sessionID, name string, args map[string]any) (string, error) {
	t.Helper()
	sess := p.session(t, sessionID)
	if _, _, err := p.chat.sched.Gateway.AttachSession(&sess); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(args)
	out, err := p.chat.sched.Gateway.CallTool(ctx, sessionID, name, raw)
	return string(out), err
}

// exec runs a command with the tool the agent of a chat has for it.
func (p *chatHomePair) exec(t *testing.T, ctx context.Context, sessionID, command string) string {
	t.Helper()
	out, err := p.tool(t, ctx, sessionID, ctrlmcp.ToolWorkspaceExec, map[string]any{"command": command})
	if err != nil {
		t.Fatalf("workspace_exec %q: %v", command, err)
	}
	return out
}

// setupScript gives the project a script that runs in every new worktree.
func (p *chatHomePair) setupScript(t *testing.T, ctx context.Context, command string) {
	t.Helper()
	callInto(t, ctx, p.project.rpc, "agent.project.scripts.set", map[string]any{
		"project_id": p.projectID,
		"scripts":    []agentproto.ProjectScript{{ID: "setup", Name: "Setup", Command: command, RunOnWorktreeCreate: true}},
	}, nil)
}

// waitSetup waits until the worktree setup of a chat ends, and returns it.
func (p *chatHomePair) waitSetup(t *testing.T, sessionID, phase string) agentproto.WorktreeSetupSnapshot {
	t.Helper()
	var last agentproto.WorktreeSetupSnapshot
	eventually(t, "the worktree setup to end", func() bool {
		if snap := p.chat.agent.WorktreeSetupSnapshot(sessionID); snap != nil {
			last = *snap
		}
		return last.EndedAtMs != 0
	})
	if last.Phase != phase {
		t.Fatalf("setup = %+v, want phase %s", last, phase)
	}
	return last
}

func runningOf(services []agentproto.SessionService) int {
	n := 0
	for _, s := range services {
		if s.State == agentproto.SessionServiceRunning {
			n++
		}
	}
	return n
}

// opened is everything the app gets when it opens a chat.
func (p *chatHomePair) opened(t *testing.T, ctx context.Context, sessionID string) string {
	t.Helper()
	var opened map[string]json.RawMessage
	callInto(t, ctx, p.chat.rpc, "agent.session.attach", map[string]any{"session_id": sessionID, "hydrate": true}, &opened)
	// The session names its mount, for the app to know.
	delete(opened, "session")
	text, _ := json.Marshal(opened)
	return string(text)
}
