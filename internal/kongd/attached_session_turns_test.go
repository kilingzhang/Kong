package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/fake"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// recordingDriver is the fake agent under the name of any agent, keeping what
// it was started with and asked.
type recordingDriver struct {
	*fake.Driver
	name  string
	mu    sync.Mutex
	cwds  []string
	turns []agentsvc.ProviderTurnRequest
	// hold makes turns run until endHeldTurn.
	hold bool
	emit func(agentproto.SessionEvent)
}

const heldTurnID = "held-turn"

func (d *recordingDriver) setHold(hold bool) {
	d.mu.Lock()
	d.hold = hold
	d.mu.Unlock()
}

func (d *recordingDriver) endHeldTurn(status string) {
	d.mu.Lock()
	emit := d.emit
	d.mu.Unlock()
	emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: heldTurnID, Status: status})
}

func (d *recordingDriver) Name() string { return d.name }

type recordingSession struct {
	agentsvc.ProviderSession
	driver *recordingDriver
}

func (d *recordingDriver) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	ps, err := d.Driver.OpenSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.cwds = append(d.cwds, cfg.Cwd)
	d.emit = cfg.OnEvent
	d.mu.Unlock()
	return &recordingSession{ProviderSession: ps, driver: d}, nil
}

func (s *recordingSession) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	s.driver.mu.Lock()
	s.driver.turns = append(s.driver.turns, req)
	hold := s.driver.hold
	s.driver.mu.Unlock()
	if hold {
		return heldTurnID, nil
	}
	return s.ProviderSession.StartTurn(ctx, req)
}

func (s *recordingSession) InterruptTurn(ctx context.Context, turnID string) error {
	if turnID == heldTurnID {
		s.driver.endHeldTurn("interrupted")
		return nil
	}
	return s.ProviderSession.InterruptTurn(ctx, turnID)
}

// attachedPair is a workspace host linked to an agent runner whose mounts are
// plain directories.
type attachedPair struct {
	host, runner *Server
	hostRPC      *kongrpc.Client
	// runnerAgent answers every turn on the runner at once.
	runnerAgent    *recordingDriver
	runnerServerID string
	projectID      string
	engine         string
	// unlink makes the host forget the runner, and link pairs them anew.
	unlink, link func()
}

func newAttachedPair(t *testing.T, ctx context.Context) attachedPair {
	t.Helper()
	return newAttachedPairRunning(t, ctx, agentproto.EngineFake)
}

func newAttachedPairRunning(t *testing.T, ctx context.Context, engine string) attachedPair {
	t.Helper()
	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "main.txt"), []byte("host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	host, hostDir, hostCard := startLinkedTestServer(t, daemonctl.Config{})
	runner, runnerDir, runnerCard := startLinkedTestServer(t, daemonctl.Config{})
	host.transports.wsfs.store.SetDisableSleepLock(true)
	runner.transports.wsfsMounts = newRunnerMountManager(runner, &testInMemMounter{mountDir: t.TempDir()})

	runnerAgent := &recordingDriver{name: engine, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: runner.agent})}
	runner.agent.RegisterDriver(runnerAgent)

	connect := func(dir string) *kongrpc.Client {
		sock := filepath.Join(dir, "s.sock")
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config:   daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: "unix://" + sock},
			Endpoint: "unix://" + sock,
		})
		if err != nil {
			t.Fatalf("connect %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	hostRPC, runnerRPC := connect(hostDir), connect(runnerDir)
	link := func(from, to *kongrpc.Client, card kongproto.NodeCard) {
		token, _, err := to.MintPairedClient(ctx, card.HostID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := from.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
			Host: kongproto.HostRecord{ID: card.HostID, Label: card.HostID, Endpoints: []string{deviceEndpoint(card)}, Card: &card, Token: token},
		}); err != nil {
			t.Fatal(err)
		}
	}
	link(hostRPC, runnerRPC, runnerCard)
	link(runnerRPC, hostRPC, hostCard)
	eventually(t, "the two servers to link", func() bool {
		_, there := host.transports.peerHub.PeerClient(runnerCard.HostID)
		_, back := runner.transports.peerHub.PeerClient(hostCard.HostID)
		return there && back
	})

	var added struct {
		Project agentproto.Project `json:"project"`
	}
	callInto(t, ctx, hostRPC, "agent.project.add", map[string]any{"name": "Game", "root_path": repoDir}, &added)
	return attachedPair{host: host, runner: runner, hostRPC: hostRPC, runnerAgent: runnerAgent, runnerServerID: runnerCard.HostID, projectID: added.Project.ID, engine: engine,
		unlink: func() {
			var known kongproto.HostsListOutput
			callInto(t, ctx, hostRPC, "hosts.list", nil, &known)
			for _, h := range known.Hosts {
				callInto(t, ctx, hostRPC, "hosts.remove", kongproto.HostsRemoveInput{ID: h.ID}, nil)
			}
		},
		link: func() { link(hostRPC, runnerRPC, runnerCard) },
	}
}

func callInto(t *testing.T, ctx context.Context, cli *kongrpc.Client, method string, params, out any) {
	t.Helper()
	raw, err := cli.CallRaw(ctx, method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s reply: %v", method, err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// runnerSession returns the session the runner opened for the host's session.
func (p attachedPair) runnerSession(t *testing.T, hostSessionID string) agentproto.Session {
	t.Helper()
	sess, _, ok := p.host.agent.FindSession(hostSessionID)
	if !ok {
		t.Fatalf("host session %s is gone", hostSessionID)
	}
	remote, _, ok := p.runner.agent.FindSessionAny(sess.ActiveNativeThreadID())
	if !ok {
		t.Fatalf("runner has no session %q", sess.ActiveNativeThreadID())
	}
	return remote
}

func (p attachedPair) waitIdle(t *testing.T, sessionID string) {
	t.Helper()
	eventually(t, "the turn to settle", func() bool {
		sess, _, ok := p.host.agent.FindSession(sessionID)
		return ok && sess.Status != "running" && !p.host.agent.HasActiveTurn(sessionID)
	})
}

// lastRunnerTurn is the newest turn the runner's agent was given.
func (p attachedPair) lastRunnerTurn(t *testing.T) agentsvc.ProviderTurnRequest {
	t.Helper()
	p.runnerAgent.mu.Lock()
	defer p.runnerAgent.mu.Unlock()
	if len(p.runnerAgent.turns) == 0 {
		t.Fatal("the runner's agent got no turn")
	}
	return p.runnerAgent.turns[len(p.runnerAgent.turns)-1]
}

// create starts a session of the host's project on the runner and waits for
// its first turn.
func (p attachedPair) create(t *testing.T, ctx context.Context, params map[string]any) agentproto.Session {
	t.Helper()
	params["project_id"] = p.projectID
	params["engine"] = p.engine
	params["workspace_attach_mode"] = kongproto.WorkspaceAttachModeAttach
	params["user_selection"] = map[string]any{
		"server_id":             p.runnerServerID,
		"workspace_attach_mode": kongproto.WorkspaceAttachModeAttach,
	}
	params["initial_turn"] = map[string]any{"prompt": "first", "skip_translation": true}
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, ctx, p.hostRPC, "agent.session.create", params, &created)
	p.waitIdle(t, created.Session.ID)
	return created.Session
}

func (p attachedPair) send(t *testing.T, ctx context.Context, sessionID, prompt string, extra map[string]any) {
	t.Helper()
	params := map[string]any{"session_id": sessionID, "prompt": prompt, "skip_translation": true}
	for key, value := range extra {
		params[key] = value
	}
	callInto(t, ctx, p.hostRPC, "agent.turn.start", params, nil)
	p.waitIdle(t, sessionID)
}

// requireMounted checks that the runner still works on the host's files, and
// returns the mode the host lets it work in.
func (p attachedPair) requireMounted(t *testing.T, sessionID string) string {
	t.Helper()
	att := p.runnerSession(t, sessionID).AttachedWorkspace.Attachment
	lease, err := p.host.transports.wsfs.store.Authorize(att.AttachmentID, att.CapabilityToken)
	if err != nil {
		t.Fatalf("the runner's lease is gone: %v", err)
	}
	if p.runner.runnerWSFSClient(att.AttachmentID) == nil {
		t.Fatal("the runner's workspace is no longer mounted")
	}
	return lease.Wire().RuntimeMode
}

func TestAttachedSessionRunsTheChosenAgentAndModel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)

	sess := pair.create(t, ctx, map[string]any{
		"model": "fake-gpt-5", "reasoning_effort": "high", "service_tier": "fast",
		"context_window": "1m", "always_thinking": true, "ultracode": true,
	})
	sel := sess.UserSelection
	if got := agentproto.EngineForProfile(sel); got != agentproto.EngineFake {
		t.Fatalf("the host session runs %q, want the chosen agent", got)
	}
	if sel.ServerID != pair.runnerServerID || sel.Model != "fake-gpt-5" || sel.Effort != "high" {
		t.Fatalf("the host session lost the choice: %+v", sel)
	}
	if got := agentproto.EngineForProfile(pair.runnerSession(t, sess.ID).UserSelection); got != agentproto.EngineFake {
		t.Fatalf("the runner session runs %q, want the chosen agent", got)
	}
	turn := pair.lastRunnerTurn(t)
	if turn.Model != "fake-gpt-5" || turn.Effort != "high" || turn.ServiceTier != "fast" ||
		turn.ContextWindow != "1m" || turn.AlwaysThinking == nil || !*turn.AlwaysThinking || !turn.Ultracode {
		t.Fatalf("the runner's agent got %+v", turn)
	}
}

func TestAttachedSessionKeepsItsMountAcrossTurns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	sess := pair.create(t, ctx, map[string]any{"runtime_mode": agentproto.RuntimeModeReadOnly})
	first := pair.runnerSession(t, sess.ID)
	if mode := pair.requireMounted(t, sess.ID); mode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("the lease allows %q", mode)
	}

	pair.send(t, ctx, sess.ID, "second", nil)
	pair.requireMounted(t, sess.ID)
	if got := pair.lastRunnerTurn(t).Prompt; got != "second" {
		t.Fatalf("a follow-up carried more than its own text: %q", got)
	}

	pair.send(t, ctx, sess.ID, "third", map[string]any{"runtime_mode": agentproto.RuntimeModeWorkspaceWrite})
	if mode := pair.requireMounted(t, sess.ID); mode != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("the lease allows %q after the access changed", mode)
	}
	if now := pair.runnerSession(t, sess.ID); now.ID != first.ID {
		t.Fatalf("the runner session changed from %s to %s", first.ID, now.ID)
	}
}

func TestAttachedSessionRemountsAfterTheHostForgotItsLease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	sess := pair.create(t, ctx, map[string]any{})
	old := pair.runnerSession(t, sess.ID).AttachedWorkspace.Attachment.AttachmentID

	// What a restart of the host leaves: no lease and no live session.
	pair.host.transports.wsfs.store.CloseAll()
	pair.host.agent.CloseLiveProviderSession(sess.ID)
	eventually(t, "the runner to unmount", func() bool { return pair.runner.runnerWSFSClient(old) == nil })

	pair.send(t, ctx, sess.ID, "second", nil)
	pair.requireMounted(t, sess.ID)
	if got := pair.lastRunnerTurn(t).Prompt; !strings.Contains(got, "first") || !strings.HasSuffix(got, "second") {
		t.Fatalf("the new runner session was not told what came before: %q", got)
	}
}

func TestAttachedSessionGoesOnAfterTheRunnerRestarted(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	sess := pair.create(t, ctx, map[string]any{})
	first := pair.runnerSession(t, sess.ID)

	// What a restart of the runner leaves: no session and no mount.
	if _, err := pair.runner.agent.DeleteSession(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if pair.runner.runnerWSFSClient(first.AttachedWorkspace.Attachment.AttachmentID) != nil {
		t.Fatal("the mount outlived its session")
	}

	pair.send(t, ctx, sess.ID, "second", nil)
	pair.requireMounted(t, sess.ID)
	if got := pair.lastRunnerTurn(t).Prompt; !strings.Contains(got, "first") || !strings.HasSuffix(got, "second") {
		t.Fatalf("the new runner session was not told what came before: %q", got)
	}

	// The session that is gone is forgotten, so the one after it is reused.
	now := pair.runnerSession(t, sess.ID)
	pair.send(t, ctx, sess.ID, "third", nil)
	if got := pair.lastRunnerTurn(t).Prompt; got != "third" {
		t.Fatalf("a follow-up carried more than its own text: %q", got)
	}
	if again := pair.runnerSession(t, sess.ID); again.ID != now.ID {
		t.Fatalf("the runner session changed from %s to %s", now.ID, again.ID)
	}
}

// holdTurn starts a turn that runs on the runner until something ends it.
func (p attachedPair) holdTurn(t *testing.T, ctx context.Context, sessionID string) {
	t.Helper()
	p.runnerAgent.setHold(true)
	callInto(t, ctx, p.hostRPC, "agent.turn.start", map[string]any{"session_id": sessionID, "prompt": "long", "skip_translation": true}, nil)
}

func (p attachedPair) waitLinked(t *testing.T, linked bool) {
	t.Helper()
	eventually(t, "the link to the runner to change", func() bool {
		_, ok := p.host.transports.peerHub.PeerClient(p.runnerServerID)
		return ok == linked
	})
}

// reconnect replaces the host's connection to the runner.
func (p attachedPair) reconnect(t *testing.T) {
	t.Helper()
	p.unlink()
	p.waitLinked(t, false)
	p.link()
	p.waitLinked(t, true)
}

func TestAttachedSessionTurnEndsWhenTheRunnerLostIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	sess := pair.create(t, ctx, map[string]any{})
	pair.holdTurn(t, ctx, sess.ID)

	if _, err := pair.runner.agent.DeleteSession(ctx, pair.runnerSession(t, sess.ID).ID); err != nil {
		t.Fatal(err)
	}
	pair.reconnect(t)
	pair.waitIdle(t, sess.ID)
	if now, _, _ := pair.host.agent.FindSession(sess.ID); now.Status != "error" || !strings.Contains(now.LastError, "this turn ended") {
		t.Fatalf("status %q, error %q", now.Status, now.LastError)
	}

	// The next message runs over the new connection.
	pair.runnerAgent.setHold(false)
	pair.send(t, ctx, sess.ID, "second", nil)
	pair.requireMounted(t, sess.ID)
}

func TestAttachedSessionTurnOutlivesAReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	sess := pair.create(t, ctx, map[string]any{})
	pair.holdTurn(t, ctx, sess.ID)
	pair.reconnect(t)
	if !pair.host.agent.HasActiveTurn(sess.ID) {
		t.Fatal("a reconnect ended the turn")
	}
	pair.runnerAgent.endHeldTurn("completed")
	pair.waitIdle(t, sess.ID)
	if now, _, _ := pair.host.agent.FindSession(sess.ID); now.Status != "idle" {
		t.Fatalf("status %q, error %q", now.Status, now.LastError)
	}
}

func TestAttachedSessionStopsWhileTheRunnerIsAway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	sess := pair.create(t, ctx, map[string]any{})
	remote := pair.runnerSession(t, sess.ID)
	pair.holdTurn(t, ctx, sess.ID)
	pair.unlink()
	pair.waitLinked(t, false)

	callInto(t, ctx, pair.hostRPC, "agent.turn.interrupt", map[string]any{"session_id": sess.ID}, nil)
	pair.waitIdle(t, sess.ID)
	if now, _, _ := pair.host.agent.FindSession(sess.ID); now.Status != "interrupted" {
		t.Fatalf("status %q, error %q", now.Status, now.LastError)
	}
	if !pair.runner.agent.HasActiveTurn(remote.ID) {
		t.Fatal("the runner cannot know about the stop yet")
	}

	pair.link()
	eventually(t, "the runner to stop the agent", func() bool { return !pair.runner.agent.HasActiveTurn(remote.ID) })
}

// The runner keeps nothing of an attached session, so the host has to keep the
// conversation, also of agents that store their own here.
func TestAttachedSessionKeepsTheConversationOnTheHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pair := newAttachedPairRunning(t, ctx, agentproto.EngineCodex)
	sess := pair.create(t, ctx, map[string]any{})
	pair.send(t, ctx, sess.ID, "second", nil)

	prompts := func() []string {
		var res agentproto.HydrateResult
		callInto(t, ctx, pair.hostRPC, "agent.session.attach", map[string]any{"session_id": sess.ID, "hydrate": true}, &res)
		var out []string
		for _, turn := range res.Turns {
			replied := false
			for _, item := range turn.Items {
				if item.Kind == "user" {
					out = append(out, item.Text)
				}
				replied = replied || item.Kind == "assistant"
			}
			if !replied {
				t.Fatalf("a turn lost its reply: %+v", turn.Items)
			}
		}
		return out
	}
	if got := prompts(); strings.Join(got, ",") != "first,second" {
		t.Fatalf("the host shows %q", got)
	}

	callInto(t, ctx, pair.hostRPC, "agent.session.rollback", map[string]any{"session_id": sess.ID, "num_turns": 1}, nil)
	if got := prompts(); strings.Join(got, ",") != "first" {
		t.Fatalf("after taking one turn back the host shows %q", got)
	}
	pair.send(t, ctx, sess.ID, "again", nil)
	if got := pair.lastRunnerTurn(t).Prompt; !strings.Contains(got, "first") || strings.Contains(got, "second") {
		t.Fatalf("the agent was told %q", got)
	}
}

func TestAttachedSessionFailsWhenTheHostCannotShareTheProject(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	callInto(t, ctx, pair.hostRPC, "agent.project.extra_roots.set", map[string]any{
		"project_id":  pair.projectID,
		"extra_roots": []kongproto.ExtraRoot{{Alias: "sdk", Scope: kongproto.ExtraRootScopeDir, HostPath: filepath.Join(t.TempDir(), "gone")}},
	}, nil)

	_, err := pair.hostRPC.CallRaw(ctx, "agent.session.create", map[string]any{
		"project_id": pair.projectID, "engine": agentproto.EngineFake,
		"user_selection": map[string]any{"server_id": pair.runnerServerID},
		"initial_turn":   map[string]any{"prompt": "first", "skip_translation": true},
	})
	if err == nil || !strings.Contains(err.Error(), "sdk") {
		t.Fatalf("want an error that names the missing folder, got %v", err)
	}
	if projects := pair.runner.agent.Index().Projects; len(projects) != 0 {
		t.Fatalf("the runner worked on a folder of its own: %+v", projects)
	}
}

func TestAttachedSessionNamesFilesAndSkillsTheRunnerHas(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	sess := pair.create(t, ctx, map[string]any{})
	_, proj, _ := pair.host.agent.FindSession(sess.ID)
	_, mount, _ := pair.runner.agent.FindSessionAny(pair.runnerSession(t, sess.ID).ID)

	pair.send(t, ctx, sess.ID, "$deploy @main.txt", map[string]any{
		"skills": []agentproto.SkillInput{{Name: "deploy", Path: filepath.Join(proj.RootPath, ".agents", "skills", "deploy", "SKILL.md")}},
		"mentions": []agentproto.MentionInput{
			{Name: "main.txt", Path: filepath.Join(proj.RootPath, "main.txt")},
			{Name: "elsewhere.txt", Path: filepath.Join(t.TempDir(), "elsewhere.txt")},
			{Name: "Calendar", Path: "app://calendar"},
		},
	})
	turn := pair.lastRunnerTurn(t)
	if len(turn.Skills) != 1 || turn.Skills[0].Name != "deploy" || turn.Skills[0].Path != "" {
		t.Fatalf("the runner's agent got the skills %+v", turn.Skills)
	}
	want := []agentproto.MentionInput{
		{Name: "main.txt", Path: filepath.Join(mount.RootPath, "main.txt")},
		{Name: "Calendar", Path: "app://calendar"},
	}
	if mount.RootPath == proj.RootPath || !slices.Equal(turn.Mentions, want) {
		t.Fatalf("the runner's agent got the files %+v, want %+v", turn.Mentions, want)
	}
}

func TestAttachedSessionKeepsTheHostAwakeOnlyDuringATurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	sess := pair.create(t, ctx, map[string]any{})
	awake := func() bool {
		lease, ok := pair.host.transports.wsfs.store.LookupBySession(sess.ID)
		if !ok {
			t.Fatal("the session has no lease")
		}
		return lease.KeepsAwake()
	}
	eventually(t, "the host to be free to sleep after the first turn", func() bool { return !awake() })

	pair.holdTurn(t, ctx, sess.ID)
	if !awake() {
		t.Fatal("the host may sleep while the agent works on its files")
	}
	pair.runnerAgent.endHeldTurn("completed")
	pair.waitIdle(t, sess.ID)
	eventually(t, "the host to be free to sleep after the turn", func() bool { return !awake() })
	pair.requireMounted(t, sess.ID)
}

func TestAttachedSessionReceivesTheFilesOfAMessage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pair := newAttachedPair(t, ctx)
	sess := pair.create(t, ctx, map[string]any{})
	_, proj, _ := pair.host.agent.FindSession(sess.ID)
	runnerSess := pair.runnerSession(t, sess.ID)
	_, mount, _ := pair.runner.agent.FindSessionAny(runnerSess.ID)

	outside := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(outside, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// Larger than one message on the link may be, so it has to travel in parts.
	report := bytes.Repeat([]byte("report\n"), 9<<20/7)
	pair.send(t, ctx, sess.ID, "look", map[string]any{"media": []agentproto.MediaInput{
		{Kind: agentproto.MediaKindFile, Path: write("report.pdf", report)},
		{Kind: agentproto.MediaKindLocalImage, Path: write("shot.png", []byte("not really a picture"))},
		{Kind: agentproto.MediaKindFile, Path: filepath.Join(proj.RootPath, "main.txt")},
	}})
	got := pair.lastRunnerTurn(t).Media
	if len(got) != 3 {
		t.Fatalf("the runner's agent got the files %+v", got)
	}
	for i, want := range []struct {
		kind, name string
		data       []byte
	}{
		{agentproto.MediaKindFile, "report.pdf", report},
		{agentproto.MediaKindLocalImage, "shot.png", []byte("not really a picture")},
	} {
		data, err := os.ReadFile(got[i].Path)
		if err != nil || got[i].Kind != want.kind || got[i].URL != "" || filepath.Base(got[i].Path) != want.name || !bytes.Equal(data, want.data) {
			t.Fatalf("file %d arrived as %q %q (%d bytes, %v)", i, got[i].Kind, got[i].Path, len(data), err)
		}
		if strings.HasPrefix(got[i].Path, outside) || strings.HasPrefix(got[i].Path, mount.RootPath) {
			t.Fatalf("file %d is not the runner's own copy: %s", i, got[i].Path)
		}
	}
	if got[2].Path != filepath.Join(mount.RootPath, "main.txt") {
		t.Fatalf("a file of the project arrived as %q", got[2].Path)
	}

	_, err := pair.hostRPC.CallRaw(ctx, "agent.turn.start", map[string]any{
		"session_id": sess.ID, "prompt": "look", "skip_translation": true,
		"media": []agentproto.MediaInput{{Kind: agentproto.MediaKindFile, Path: write("video.mov", make([]byte, 12<<20))}},
	})
	if now, _, _ := pair.host.agent.FindSession(sess.ID); err == nil || !strings.Contains(err.Error()+now.LastError, "too large") {
		t.Fatalf("a file that cannot travel gave %v, session error %q", err, now.LastError)
	}

	if _, err := pair.runner.agent.DeleteSession(ctx, runnerSess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(got[0].Path); !os.IsNotExist(err) {
		t.Fatalf("the closed session left %s behind: %v", got[0].Path, err)
	}
}
