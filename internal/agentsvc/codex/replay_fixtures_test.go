//go:build !ios && !android

package codex

import (
	"context"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/dominicnunez/codex-sdk-go/appserver/replay"

	"kong/internal/agentsvc"
)

func loadReplayTranscript(t *testing.T, scenario string) *replay.Transcript {
	t.Helper()
	p := filepath.Join("..", "..", "..", "third_party", "codex-sdk-go", "appserver", "testdata", "replay", scenario, "codex_transcript.ndjson")
	tr, err := replay.LoadTranscript(p)
	if err != nil {
		t.Fatalf("LoadTranscript(%s): %v", scenario, err)
	}
	return tr
}

type recordedDriverRun struct {
	mu          sync.Mutex
	events      []agentproto.SessionEvent
	steps       []agentsvc.StepEvent
	approvals   []agentsvc.ApprovalRequest
	turnDoneCh  chan agentproto.SessionEvent
	turnStartCh chan agentproto.SessionEvent
}

func newRecordedDriverRun() *recordedDriverRun {
	return &recordedDriverRun{
		turnDoneCh:  make(chan agentproto.SessionEvent, 16),
		turnStartCh: make(chan agentproto.SessionEvent, 16),
	}
}

func (r *recordedDriverRun) onEvent(ev agentproto.SessionEvent) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
	switch ev.Type {
	case "turn_started":
		select {
		case r.turnStartCh <- ev:
		default:
		}
	case "turn_completed":
		select {
		case r.turnDoneCh <- ev:
		default:
		}
	}
}

func (r *recordedDriverRun) onStep(st agentsvc.StepEvent) {
	r.mu.Lock()
	r.steps = append(r.steps, st)
	r.mu.Unlock()
}

func (r *recordedDriverRun) onApproval(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
	r.mu.Lock()
	r.approvals = append(r.approvals, req)
	r.mu.Unlock()
	if req.Kind == agentproto.PendingRequestUserInput || req.IsUserInput {
		return agentproto.RequestDecision{
			Action: "answered",
			Answers: map[string][]string{
				"schema_preference": {"Strict schemas (Recommended)"},
			},
		}, nil
	}
	return agentproto.RequestDecision{Action: "accept"}, nil
}

func (r *recordedDriverRun) waitTurnStart(ctx context.Context) (agentproto.SessionEvent, error) {
	select {
	case ev := <-r.turnStartCh:
		return ev, nil
	case <-ctx.Done():
		return agentproto.SessionEvent{}, ctx.Err()
	}
}

func (r *recordedDriverRun) waitTurnDone(ctx context.Context) (agentproto.SessionEvent, error) {
	select {
	case ev := <-r.turnDoneCh:
		return ev, nil
	case <-ctx.Done():
		return agentproto.SessionEvent{}, ctx.Err()
	}
}

func (r *recordedDriverRun) snapshot() ([]agentproto.SessionEvent, []agentsvc.StepEvent, []agentsvc.ApprovalRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	evs := append([]agentproto.SessionEvent(nil), r.events...)
	sts := append([]agentsvc.StepEvent(nil), r.steps...)
	aps := append([]agentsvc.ApprovalRequest(nil), r.approvals...)
	return evs, sts, aps
}

func assertPeerClean(t *testing.T, peer *replay.Peer) {
	t.Helper()
	if errs := peer.ProtocolErrors(); len(errs) > 0 {
		t.Fatalf("peer protocol errors: %v", errs)
	}
	if errs := peer.HandlerErrors(); len(errs) > 0 {
		t.Fatalf("peer handler errors: %v", errs)
	}
}

func TestCodexDriverReplayFixtures(t *testing.T) {
	scenarios := []string{
		"simple",
		"multi_turn",
		"command_output_streaming",
		"web_search",
		"proposed_plan",
		"todo_list",
		"tool_call_read_only_on_request",
		"plan_questions",
		"subagent",
		"subagent_v2_approval",
		"message_steering",
		"turn_interrupt",
		"codex_model_reroute",
		"provider_thread_resume",
		"thread_fork_native_prior_turn",
		"thread_rollback",
	}

	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			runStandaloneScenarioFixture(t, scenario)
		})
	}
}

func runStandaloneScenarioFixture(t *testing.T, scenario string) {
	t.Helper()
	runStandaloneTranscript(t, scenario, loadReplayTranscript(t, scenario))
}

// runStandaloneTranscript drives one recorded scenario through the driver on
// its own and returns what the driver reported.
func runStandaloneTranscript(t *testing.T, scenario string, tr *replay.Transcript) *recordedDriverRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	segments := tr.Segments()
	if len(segments) == 0 {
		t.Fatalf("no segments in %s", scenario)
	}

	var activePeer atomic.Pointer[replay.Peer]
	newPeerForSegment := func(idx int, keepAlive bool) *replay.Peer {
		p, err := replay.NewSegmentPeer(segments[idx], replay.PeerOptions{
			AllowSkipAuxiliaryOutbound:   true,
			AllowSkipTerminateBackground: true,
			KeepAliveAfterSteps:          keepAlive,
		})
		if err != nil {
			t.Fatalf("NewSegmentPeer(%s seg=%d): %v", scenario, idx, err)
		}
		activePeer.Store(p)
		return p
	}

	keepAlive := scenario == "simple" || scenario == "multi_turn" || scenario == "thread_fork_native_prior_turn"
	peer0 := newPeerForSegment(0, keepAlive)
	defer func() {
		if p := activePeer.Load(); p != nil {
			_ = p.Close()
		}
	}()

	drv := NewDriver(Options{
		ProcessProvider: func(context.Context) (*appserver.Process, int, error) {
			return activePeer.Load().Process(), 0, nil
		},
	})
	defer func() { _ = drv.Close() }()

	rec := newRecordedDriverRun()
	openCfg := agentsvc.ProviderSessionConfig{
		SessionID:          "sess-" + scenario,
		ProviderInstanceID: "codex:default",
		Cwd:                "/tmp/codex-replay-" + scenario,
		RuntimeMode:        agentproto.RuntimeModeWorkspaceWrite,
		Profile:            agentproto.ExecutionProfile{Driver: agentproto.DriverCodex, Model: "gpt-6-luna"},
		OnEvent:            rec.onEvent,
		OnStep:             rec.onStep,
		OnApproval:         rec.onApproval,
	}
	sess, err := drv.OpenSession(ctx, openCfg)
	if err != nil {
		t.Fatalf("OpenSession(%s): %v", scenario, err)
	}

	switch scenario {
	case "multi_turn", "codex_model_reroute":
		for i := 0; i < 2; i++ {
			if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: openCfg.SessionID, Prompt: "turn"}); err != nil {
				t.Fatalf("StartTurn[%d]: %v", i, err)
			}
			if _, err := rec.waitTurnDone(ctx); err != nil {
				t.Fatalf("waitTurnDone[%d]: %v", i, err)
			}
		}
	case "message_steering":
		turnID, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: openCfg.SessionID, Prompt: "initial"})
		if err != nil {
			t.Fatalf("StartTurn: %v", err)
		}
		if _, err := rec.waitTurnStart(ctx); err != nil {
			t.Fatalf("waitTurnStart: %v", err)
		}
		_, steered, err := sess.SteerTurn(ctx, agentsvc.ProviderTurnRequest{
			SessionID:  openCfg.SessionID,
			TurnIDHint: turnID,
			Prompt:     "steer",
		})
		if err != nil || !steered {
			t.Fatalf("SteerTurn: steered=%v err=%v", steered, err)
		}
		if _, err := rec.waitTurnDone(ctx); err != nil {
			t.Fatalf("waitTurnDone: %v", err)
		}
	case "turn_interrupt":
		turnID, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: openCfg.SessionID, Prompt: "sleep"})
		if err != nil {
			t.Fatalf("StartTurn: %v", err)
		}
		if _, err := rec.waitTurnStart(ctx); err != nil {
			t.Fatalf("waitTurnStart: %v", err)
		}
		if err := sess.InterruptTurn(ctx, turnID); err != nil {
			t.Fatalf("InterruptTurn: %v", err)
		}
		ev, err := rec.waitTurnDone(ctx)
		if err != nil {
			t.Fatalf("waitTurnDone: %v", err)
		}
		if ev.Status != "interrupted" {
			t.Fatalf("expected interrupted turn status, got %q", ev.Status)
		}
	case "provider_thread_resume":
		if len(segments) < 2 {
			t.Fatalf("expected 2 segments in provider_thread_resume")
		}
		if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: openCfg.SessionID, Prompt: "turn 1"}); err != nil {
			t.Fatalf("StartTurn seg0: %v", err)
		}
		if _, err := rec.waitTurnDone(ctx); err != nil {
			t.Fatalf("waitTurnDone seg0: %v", err)
		}
		if err := peer0.WaitDone(ctx); err != nil {
			t.Fatalf("peer0.WaitDone: %v", err)
		}
		assertPeerClean(t, peer0)
		threadID := sess.NativeThreadID()
		_ = sess.Close()
		_ = peer0.Close()

		peer0 = newPeerForSegment(1, false)
		resumedCfg := openCfg
		resumedCfg.SessionID = "sess-resumed"
		resumedCfg.ResumeNativeThreadID = threadID
		sess2, err := drv.OpenSession(ctx, resumedCfg)
		if err != nil {
			t.Fatalf("OpenSession resume: %v", err)
		}
		if sess2.NativeThreadID() != threadID {
			t.Fatalf("expected resumed thread %q, got %q", threadID, sess2.NativeThreadID())
		}
		if _, err := sess2.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: resumedCfg.SessionID, Prompt: "turn 2"}); err != nil {
			t.Fatalf("StartTurn seg1: %v", err)
		}
		if _, err := rec.waitTurnDone(ctx); err != nil {
			t.Fatalf("waitTurnDone seg1: %v", err)
		}
	case "thread_fork_native_prior_turn":
		for i := 0; i < 2; i++ {
			if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: openCfg.SessionID, Prompt: "source"}); err != nil {
				t.Fatalf("StartTurn source[%d]: %v", i, err)
			}
			if _, err := rec.waitTurnDone(ctx); err != nil {
				t.Fatalf("waitTurnDone source[%d]: %v", i, err)
			}
		}
		forkCfg := openCfg
		forkCfg.SessionID = "sess-fork"
		forkCfg.ForkFromNativeThreadID = sess.NativeThreadID()
		forkedSess, err := drv.OpenSession(ctx, forkCfg)
		if err != nil {
			t.Fatalf("OpenSession fork: %v", err)
		}
		if forkedSess.NativeThreadID() == "" || forkedSess.NativeThreadID() == sess.NativeThreadID() {
			t.Fatalf("expected new forked thread ID, got %q", forkedSess.NativeThreadID())
		}
		if _, err := forkedSess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: forkCfg.SessionID, Prompt: "repeat"}); err != nil {
			t.Fatalf("StartTurn fork: %v", err)
		}
		if _, err := rec.waitTurnDone(ctx); err != nil {
			t.Fatalf("waitTurnDone fork: %v", err)
		}
		hyd, err := drv.HydrateSession(ctx, agentproto.Session{ID: forkCfg.SessionID}, agentproto.Project{}, agentsvc.HydratePage{})
		if err != nil {
			t.Fatalf("HydrateSession fork: %v", err)
		}
		if len(hyd.Turns) == 0 {
			t.Fatalf("expected hydrated turns on forked session")
		}
	case "thread_rollback":
		for i := 0; i < 2; i++ {
			if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: openCfg.SessionID, Prompt: "pre-rollback"}); err != nil {
				t.Fatalf("StartTurn[%d]: %v", i, err)
			}
			if _, err := rec.waitTurnDone(ctx); err != nil {
				t.Fatalf("waitTurnDone[%d]: %v", i, err)
			}
		}
		rawSess := sess.(*Session)
		if err := rollbackFixtureTurns(ctx, peer0.Process(), rawSess.NativeThreadID(), 1); err != nil {
			t.Fatalf("rollbackFixtureTurns: %v", err)
		}
		if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: openCfg.SessionID, Prompt: "post-rollback"}); err != nil {
			t.Fatalf("StartTurn post-rollback: %v", err)
		}
		if _, err := rec.waitTurnDone(ctx); err != nil {
			t.Fatalf("waitTurnDone post-rollback: %v", err)
		}
	default:
		if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: openCfg.SessionID, Prompt: "run"}); err != nil {
			t.Fatalf("StartTurn: %v", err)
		}
		if _, err := rec.waitTurnDone(ctx); err != nil {
			t.Fatalf("waitTurnDone: %v", err)
		}
	}

	if err := peer0.WaitDone(ctx); err != nil {
		t.Fatalf("WaitDone: %v", err)
	}
	assertPeerClean(t, peer0)

	if scenario == "simple" || scenario == "multi_turn" {
		hyd, err := drv.HydrateSession(ctx, agentproto.Session{ID: openCfg.SessionID}, agentproto.Project{}, agentsvc.HydratePage{})
		if err != nil {
			t.Fatalf("HydrateSession: %v", err)
		}
		wantTurns := 1
		if scenario == "multi_turn" {
			wantTurns = 2
		}
		if len(hyd.Turns) != wantTurns {
			t.Fatalf("expected %d hydrated turns, got %d", wantTurns, len(hyd.Turns))
		}
	}

	evs, sts, aps := rec.snapshot()
	assertStandaloneScenarioInvariants(t, scenario, evs, sts, aps)
	return rec
}

func assertStandaloneScenarioInvariants(
	t *testing.T,
	scenario string,
	evs []agentproto.SessionEvent,
	sts []agentsvc.StepEvent,
	aps []agentsvc.ApprovalRequest,
) {
	t.Helper()
	hasEvent := func(typ string) bool {
		for _, ev := range evs {
			if ev.Type == typ {
				return true
			}
		}
		return false
	}
	countEvents := func(typ string) int {
		n := 0
		for _, ev := range evs {
			if ev.Type == typ {
				n++
			}
		}
		return n
	}

	switch scenario {
	case "simple":
		if !hasEvent("agent_delta") || !hasEvent("token_usage_updated") {
			t.Fatalf("simple missing expected events: %+v", evs)
		}
	case "multi_turn":
		if n := countEvents("turn_completed"); n != 2 {
			t.Fatalf("multi_turn expected 2 turn_completed, got %d", n)
		}
	case "command_output_streaming":
		if !hasEvent("command_output_delta") {
			t.Fatalf("expected command_output_delta")
		}
		foundCmd := false
		for _, st := range sts {
			if st.Kind == agentsvc.StepKindCommand {
				foundCmd = true
				break
			}
		}
		if !foundCmd {
			t.Fatalf("expected StepKindCommand")
		}
	case "web_search":
		found := false
		for _, ev := range evs {
			if ev.Type == "item_completed" && ev.Item != nil && ev.Item.Kind == "web_search" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected completed web_search item")
		}
	case "proposed_plan":
		if !hasEvent("plan_delta") {
			t.Fatalf("expected plan_delta")
		}
	case "todo_list":
		if !hasEvent("turn_plan_updated") {
			t.Fatalf("expected turn_plan_updated")
		}
	case "tool_call_read_only_on_request":
		// What the recorded model tried before the command is not fixed, so
		// the command approval is not always the first request of the turn.
		foundApproval := false
		for _, ap := range aps {
			if ap.Kind == agentproto.PendingRequestCommandExecution && ap.Command != "" {
				foundApproval = true
				break
			}
		}
		if !foundApproval {
			t.Fatalf("expected command approval request, got %+v", aps)
		}
		foundCmd := false
		for _, st := range sts {
			if st.Kind == agentsvc.StepKindCommand && st.ExitCode != nil && *st.ExitCode == 0 {
				foundCmd = true
				break
			}
		}
		if !foundCmd {
			t.Fatalf("expected completed StepKindCommand with ExitCode=0")
		}
	case "plan_questions":
		if len(aps) < 1 || aps[0].Kind != agentproto.PendingRequestUserInput || !aps[0].IsUserInput {
			t.Fatalf("expected user input approval request, got %+v", aps)
		}
	case "subagent":
		if !hasEvent("subagent_updated") {
			t.Fatalf("expected subagent_updated")
		}
		if n := countEvents("turn_completed"); n != 1 {
			t.Fatalf("expected exactly 1 parent turn_completed, got %d", n)
		}
	case "subagent_v2_approval":
		if len(aps) < 1 {
			t.Fatalf("expected child subagent approval to route through parent handler")
		}
		if !hasEvent("subagent_updated") {
			t.Fatalf("expected subagent_updated")
		}
	case "codex_model_reroute":
		if !hasEvent("model_rerouted") {
			t.Fatalf("expected model_rerouted")
		}
	case "thread_rollback":
		if !hasEvent("thread_reverted") {
			t.Fatalf("expected thread_reverted")
		}
	}
}

func rollbackFixtureTurns(ctx context.Context, proc *appserver.Process, threadID string, numTurns uint32) error {
	if _, err := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
		ThreadID:     threadID,
		IncludeTurns: protocol.Ptr(false),
	}); err != nil {
		return err
	}
	listResp, err := proc.Client.Thread.TurnsList(ctx, protocol.ThreadTurnsListParams{
		ThreadID:      threadID,
		ItemsView:     protocol.Ptr(protocol.TurnItemsViewSummary),
		Limit:         protocol.Ptr(numTurns),
		SortDirection: protocol.Ptr(protocol.SortDirectionDesc),
	})
	if err != nil {
		return err
	}
	beforeTurnID := listResp.Data[len(listResp.Data)-1].ID
	_, err = proc.Client.Thread.Revert(ctx, protocol.ThreadRevertParams{
		ThreadID:     threadID,
		BeforeTurnID: beforeTurnID,
	})
	return err
}

func TestCodexThinDriverWithServiceUnifiedLifecycle(t *testing.T) {
	scenarios := []string{"simple", "tool_call_read_only_on_request"}
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			runUnifiedLifecycle(t, scenario, loadReplayTranscript(t, scenario))
		})
	}
}

// runUnifiedLifecycle drives one recorded turn through the service the way
// the app does. It answers every approval the turn asks for and returns how
// many it answered.
func runUnifiedLifecycle(t *testing.T, scenario string, tr *replay.Transcript) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	segments := tr.Segments()
	peer, err := replay.NewSegmentPeer(segments[0], replay.PeerOptions{
		AllowSkipAuxiliaryOutbound:   true,
		AllowSkipTerminateBackground: true,
		KeepAliveAfterSteps:          true,
	})
	if err != nil {
		t.Fatalf("NewSegmentPeer(%s): %v", scenario, err)
	}
	defer func() { _ = peer.Close() }()

	drv := NewDriver(Options{
		ProcessProvider: func(context.Context) (*appserver.Process, int, error) {
			return peer.Process(), 0, nil
		},
	})
	defer func() { _ = drv.Close() }()

	var (
		reqCh  = make(chan agentproto.SessionEvent, 8)
		doneCh = make(chan agentproto.SessionEvent, 8)
	)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:     t.TempDir(),
		PurePATHOnly: true,
		Drivers:      map[string]agentsvc.ProviderDriver{agentproto.DriverCodex: drv},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			switch ev.Type {
			case "request_opened":
				reqCh <- ev
			case "turn_completed":
				if !ev.WillContinue {
					doneCh <- ev
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	projRoot := t.TempDir()
	proj, _, err := svc.AddProject("replay-proj", projRoot)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	runtimeMode := agentproto.RuntimeModeFullAccess
	if scenario == "tool_call_read_only_on_request" {
		runtimeMode = agentproto.RuntimeModeWorkspaceWrite
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "Unified " + scenario,
		Model:       "gpt-6-luna",
		RuntimeMode: runtimeMode,
		Engine:      agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	if _, _, err := svc.StartTurn(ctx, sess.ID, "run unified turn", "gpt-6-luna", ""); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	// What the recorded model tried before the command is not fixed,
	// so the turn may ask for more than one approval. A nil channel
	// never fires, which leaves only the turn to wait for.
	var approvals <-chan agentproto.SessionEvent
	if scenario == "tool_call_read_only_on_request" {
		approvals = reqCh
	}
	answered := 0
	for done := false; !done; {
		select {
		case reqEv := <-approvals:
			if err := svc.RespondRequest(ctx, sess.ID, reqEv.RequestID, agentproto.RequestDecision{Action: "accept"}); err != nil {
				t.Fatalf("RespondRequest: %v", err)
			}
			answered++
		case <-doneCh:
			done = true
		case <-ctx.Done():
			t.Fatalf("timed out waiting for unified turn_completed: %v", ctx.Err())
		}
	}
	if scenario == "tool_call_read_only_on_request" && answered == 0 {
		t.Fatalf("expected the turn to ask for an approval")
	}

	if err := peer.WaitDone(ctx); err != nil {
		t.Fatalf("peer.WaitDone: %v", err)
	}
	assertPeerClean(t, peer)

	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if hyd.Session.Status != "idle" {
		t.Fatalf("expected idle session after unified turn, got %q", hyd.Session.Status)
	}
	if len(hyd.Turns) == 0 {
		t.Fatalf("expected hydrated turns after unified turn")
	}
	var sawAssistant, sawCommand bool
	for _, it := range hyd.Turns[0].Items {
		if it.Kind == "assistant" && strings.TrimSpace(it.Text) != "" {
			sawAssistant = true
		}
		if it.Kind == "command" {
			sawCommand = true
		}
	}
	if !sawAssistant {
		t.Fatalf("expected assistant item in hydrated turn: %+v", hyd.Turns[0].Items)
	}
	if scenario == "tool_call_read_only_on_request" && !sawCommand {
		t.Fatalf("expected command item in hydrated turn: %+v", hyd.Turns[0].Items)
	}
	return answered
}
