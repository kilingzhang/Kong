//go:build !ios && !android

package remote

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
)

type recordedRPCCall struct {
	Method string
	Params map[string]any
}

type fakeControlClient struct {
	mu      sync.Mutex
	calls   []recordedRPCCall
	subs    map[string]func(agentproto.SessionEvent)
	closed  bool
	respond chan map[string]any
}

func newFakeControlClient() *fakeControlClient {
	return &fakeControlClient{
		subs:    make(map[string]func(agentproto.SessionEvent)),
		respond: make(chan map[string]any, 4),
	}
}

func (f *fakeControlClient) Call(_ context.Context, method string, params any, result any) error {
	var paramMap map[string]any
	if params != nil {
		raw, _ := json.Marshal(params)
		_ = json.Unmarshal(raw, &paramMap)
	}
	f.mu.Lock()
	f.calls = append(f.calls, recordedRPCCall{Method: method, Params: paramMap})
	f.mu.Unlock()

	var resp any
	switch method {
	case "agent.project.add":
		resp = map[string]any{
			"project": agentproto.Project{ID: "rproj-1", Name: "repo", RootPath: "/srv/repo"},
		}
	case "agent.session.create":
		resp = map[string]any{
			"session": agentproto.Session{ID: "rsess-101", ProjectID: "rproj-1"},
		}
	case "agent.session.attach":
		resp = agentproto.HydrateResult{
			Session:  agentproto.Session{ID: "rsess-101"},
			TurnDiff: "--- a/init.go\n+++ b/init.go\n",
		}
	case "agent.session.fork":
		resp = map[string]any{
			"session": agentproto.Session{ID: "rsess-fork-202"},
		}
	case "agent.turn.start":
		resp = map[string]any{"turn_id": "rturn-1"}
	case "agent.turn.steer":
		resp = map[string]any{"turn_id": "rturn-1", "steered": true}
	case "agent.turn.interrupt", "agent.session.detach":
		resp = map[string]any{"ok": true}
	case "agent.request.respond":
		f.respond <- paramMap
		resp = map[string]any{"ok": true}
	case "provider.status":
		resp = agentproto.BuildCodexProviderStatusSnapshot(agentproto.DaemonStatus{
			Running: true,
			Models: []agentproto.ModelOption{
				{ID: "gpt-5.4", Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true},
			},
		})
	case "agent.skills.list":
		resp = map[string]any{
			"skills": []agentproto.SkillMeta{
				{Name: "deploy-check", Description: "Verify remote build", Path: "/srv/repo/.agents/skills/deploy-check/SKILL.md", Enabled: true},
			},
		}
	default:
		return errors.New("unexpected RPC method: " + method)
	}

	if result != nil && resp != nil {
		raw, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, result)
	}
	return nil
}

func (f *fakeControlClient) SubscribeSessionEvents(remoteSessionID string, handler func(agentproto.SessionEvent)) func() {
	f.mu.Lock()
	f.subs[remoteSessionID] = handler
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		delete(f.subs, remoteSessionID)
		f.mu.Unlock()
	}
}

func (f *fakeControlClient) emit(remoteSessionID string, ev agentproto.SessionEvent) {
	f.mu.Lock()
	h := f.subs[remoteSessionID]
	f.mu.Unlock()
	if h != nil {
		h(ev)
	}
}

func (f *fakeControlClient) Close(_ context.Context) error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func TestRemoteDriverSessionStreamingDiffsAndApprovals(t *testing.T) {
	fakeClient := newFakeControlClient()
	var dialedServer string

	drv := NewDriver(Options{
		DefaultServerID: "host:linux-gpu",
		Dial: func(_ context.Context, serverID string) (ControlClient, error) {
			dialedServer = serverID
			return fakeClient, nil
		},
	})
	defer drv.Close()

	// Reject local or empty ServerID.
	if _, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{ServerID: "local"}); err == nil {
		t.Fatal("expected error for local server_id")
	}

	var mu sync.Mutex
	var events []agentproto.SessionEvent
	var steps []agentsvc.StepEvent

	sess, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
		SessionID:          "local-sess-1",
		ProviderInstanceID: "codex:default",
		ServerID:           "host:linux-gpu",
		Cwd:                "/srv/repo",
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		Profile: agentproto.ExecutionProfile{
			Driver:   agentproto.DriverCodex,
			ServerID: "host:linux-gpu",
			Model:    "gpt-5.4",
			Effort:   "high",
		},
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		OnStep: func(st agentsvc.StepEvent) {
			mu.Lock()
			steps = append(steps, st)
			mu.Unlock()
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			return agentproto.RequestDecision{
				Action:  "allow",
				Answers: map[string][]string{"q1": {"confirmed"}},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	if dialedServer != "host:linux-gpu" {
		t.Fatalf("dialedServer = %q, want host:linux-gpu", dialedServer)
	}
	if sess.NativeThreadID() != "rsess-101" || sess.ServerID() != "host:linux-gpu" {
		t.Fatalf("session identity = (native=%q, server=%q)", sess.NativeThreadID(), sess.ServerID())
	}

	// Switch model in session without reconnecting, then start turn.
	if err := sess.SwitchModelInSession(context.Background(), "gpt-5.3-codex-spark", "low", "fast"); err != nil {
		t.Fatalf("SwitchModelInSession: %v", err)
	}
	turnID, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID:       "local-sess-1",
		ClientMessageID: "cmid-remote-turn",
		Prompt:          "Run remote GPU benchmarks",
	})
	if err != nil || turnID != "rturn-1" {
		t.Fatalf("StartTurn = (%q, %v), want (rturn-1, nil)", turnID, err)
	}
	fakeClient.mu.Lock()
	var remoteClientMessageID any
	for _, call := range fakeClient.calls {
		if call.Method == "agent.turn.start" {
			remoteClientMessageID = call.Params["client_message_id"]
			break
		}
	}
	fakeClient.mu.Unlock()
	if remoteClientMessageID != "cmid-remote-turn" {
		t.Fatalf("remote client_message_id = %v, want cmid-remote-turn", remoteClientMessageID)
	}

	// An authoritative empty model must switch to the provider default instead
	// of inheriting the live session's previous model.
	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{
		SessionID:  "local-sess-1",
		Prompt:     "Switch to the provider default",
		ForceModel: true,
	}); err != nil {
		t.Fatalf("StartTurn force default: %v", err)
	}
	fakeClient.mu.Lock()
	var forcedModel any
	var forcedFlag any
	for i := len(fakeClient.calls) - 1; i >= 0; i-- {
		if fakeClient.calls[i].Method == "agent.turn.start" {
			forcedModel = fakeClient.calls[i].Params["model"]
			forcedFlag = fakeClient.calls[i].Params["force_model"]
			break
		}
	}
	fakeClient.mu.Unlock()
	if forcedModel != "gpt-5.4" || forcedFlag != true {
		t.Fatalf("force-default payload = (model=%v, force_model=%v), want (gpt-5.4, true)", forcedModel, forcedFlag)
	}
	if got := sess.CurrentModel(); got != "gpt-5.4" {
		t.Fatalf("CurrentModel after force default = %q, want gpt-5.4", got)
	}

	// Stream structured timeline events, unified diff, file changes, token usage, and an interactive question!
	fakeClient.emit("rsess-101", agentproto.SessionEvent{
		Type:      "agent_delta",
		SessionID: "rsess-101",
		TurnID:    "rturn-1",
		Delta:     "Benchmarking...",
	})
	exitZero := int32(0)
	fakeClient.emit("rsess-101", agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: "rsess-101",
		TurnID:    "rturn-1",
		ItemID:    "cmd-1",
		Item: &agentproto.TurnItem{
			ID:       "cmd-1",
			Kind:     "command",
			Command:  "go test ./...",
			ExitCode: &exitZero,
			Output:   "PASS",
		},
	})
	fakeClient.emit("rsess-101", agentproto.SessionEvent{
		Type:      "turn_diff_updated",
		SessionID: "rsess-101",
		TurnID:    "rturn-1",
		Text:      "--- a/gpu.go\n+++ b/gpu.go\n@@ -1 +1 @@\n-old\n+new\n",
	})
	fakeClient.emit("rsess-101", agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: "rsess-101",
		TurnID:    "rturn-1",
		TokenUsage: &agentproto.TokenUsageSnapshot{
			TotalTokens:         420,
			LastTurnTotalTokens: 120,
		},
	})
	fakeClient.emit("rsess-101", agentproto.SessionEvent{
		Type:      "request_opened",
		SessionID: "rsess-101",
		TurnID:    "rturn-1",
		Request: &agentproto.PendingRequest{
			ID:       "req-remote-7",
			Kind:     agentproto.PendingRequestUserInput,
			ToolName: "AskUserQuestion",
		},
	})

	// Confirm remote approval round-trip sent `agent.request.respond` back to remote kongd.
	select {
	case respParams := <-fakeClient.respond:
		if respParams["session_id"] != "rsess-101" || respParams["request_id"] != "req-remote-7" {
			t.Fatalf("unexpected agent.request.respond payload: %+v", respParams)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for remote approval response")
	}

	remoteSess := sess.(*Session)
	if gotDiff := remoteSess.LatestTurnDiff(); gotDiff != "--- a/gpu.go\n+++ b/gpu.go\n@@ -1 +1 @@\n-old\n+new\n" {
		t.Fatalf("LatestTurnDiff = %q", gotDiff)
	}

	mu.Lock()
	if len(events) != 5 {
		mu.Unlock()
		t.Fatalf("events count = %d, want 5", len(events))
	}
	for _, ev := range events {
		if ev.SessionID != "local-sess-1" || ev.ThreadID != "rsess-101" {
			mu.Unlock()
			t.Fatalf("event session remapping wrong: %+v", ev)
		}
	}
	if len(steps) != 3 {
		mu.Unlock()
		t.Fatalf("expected 3 structured StepEvents (command, diff, token_usage), got %d: %+v", len(steps), steps)
	}
	mu.Unlock()

	// Exercise SteerTurn, InterruptTurn, ForkSession, ListModels, ListSkills, and Close.
	if _, steered, err := sess.SteerTurn(context.Background(), agentsvc.ProviderTurnRequest{
		Prompt:      "Also profile memory",
		Model:       "gpt-5.4-mini",
		Effort:      "high",
		ServiceTier: "priority",
		RuntimeMode: "read-only",
	}); err != nil || !steered {
		t.Fatalf("SteerTurn = (steered=%v, err=%v)", steered, err)
	}
	if got := sess.CurrentModel(); got != "gpt-5.4-mini" {
		t.Fatalf("CurrentModel after steer = %q, want gpt-5.4-mini", got)
	}
	if got := sess.CurrentEffort(); got != "high" {
		t.Fatalf("CurrentEffort after steer = %q, want high", got)
	}
	if got := sess.RuntimeMode(); got != "read-only" {
		t.Fatalf("RuntimeMode after steer = %q, want read-only", got)
	}
	if _, err := sess.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "Continue after steer"}); err != nil {
		t.Fatalf("StartTurn after steer: %v", err)
	}
	fakeClient.mu.Lock()
	var steeredModel, steeredEffort, steeredTier, steeredMode any
	for i := len(fakeClient.calls) - 1; i >= 0; i-- {
		if fakeClient.calls[i].Method == "agent.turn.start" {
			steeredModel = fakeClient.calls[i].Params["model"]
			steeredEffort = fakeClient.calls[i].Params["reasoning_effort"]
			steeredTier = fakeClient.calls[i].Params["service_tier"]
			steeredMode = fakeClient.calls[i].Params["runtime_mode"]
			break
		}
	}
	fakeClient.mu.Unlock()
	if steeredModel != "gpt-5.4-mini" || steeredEffort != "high" || steeredTier != "priority" || steeredMode != "read-only" {
		t.Fatalf("turn after steer lost settings: model=%v effort=%v tier=%v mode=%v", steeredModel, steeredEffort, steeredTier, steeredMode)
	}
	if err := sess.InterruptTurn(context.Background(), "rturn-1"); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	forkedID, err := sess.ForkSession(context.Background(), agentsvc.ProviderForkOptions{LastTurnID: "rturn-1"})
	if err != nil || forkedID != "rsess-fork-202" {
		t.Fatalf("ForkSession = (%q, %v), want rsess-fork-202", forkedID, err)
	}
	models, err := drv.ListModels(context.Background(), "remote:host:linux-gpu")
	if err != nil || len(models) != 1 || models[0].Model != "gpt-5.4" {
		t.Fatalf("ListModels = (%+v, %v)", models, err)
	}
	skills, err := drv.ListSkills(context.Background(), "/srv/repo")
	if err != nil || len(skills) != 1 || skills[0].Name != "deploy-check" {
		t.Fatalf("ListSkills = (%+v, %v)", skills, err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if sess.Alive() {
		t.Fatal("expected Alive() == false after Close")
	}
}

func TestRemoteUserInputSynthesizesArgumentsFromQuestions(t *testing.T) {
	raw := buildRemoteUserInputArguments([]agentproto.PendingQuestion{
		{
			ID:       "q1",
			Header:   "Target",
			Question: "Which DB?",
			IsOther:  true,
			Options:  []agentproto.PendingQuestionOption{{Label: "Postgres"}},
		},
		{
			ID:          "q2",
			Header:      "Confirm",
			Question:    "Proceed?",
			ChoicesOnly: true,
			Options:     []agentproto.PendingQuestionOption{{Label: "Yes"}, {Label: "No"}},
		},
	})
	var decoded struct {
		Questions []struct {
			ID          string `json:"id"`
			ChoicesOnly bool   `json:"choicesOnly"`
			Options     []struct {
				Label string `json:"label"`
			} `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil || len(decoded.Questions) != 2 {
		t.Fatalf("unexpected encoded questions: %s (%v)", string(raw), err)
	}
	if decoded.Questions[0].ChoicesOnly || len(decoded.Questions[0].Options) != 1 {
		t.Fatalf("q1 mismatch: %+v", decoded.Questions[0])
	}
	if !decoded.Questions[1].ChoicesOnly {
		t.Fatalf("q2 expected ChoicesOnly=true: %+v", decoded.Questions[1])
	}
}

// reviewedModeClient is another computer's Kong, which may be too old to know
// the mode a bot's work runs in.
type reviewedModeClient struct {
	*fakeControlClient
	knows bool
}

func (c reviewedModeClient) Call(ctx context.Context, method string, params, result any) error {
	if method != "agent.session.set_selection" {
		return c.fakeControlClient.Call(ctx, method, params, result)
	}
	mode := agentproto.RuntimeModeFullAccess
	if c.knows {
		mode = agentproto.RuntimeModeReviewed
	}
	raw, _ := json.Marshal(map[string]any{"session": agentproto.Session{ID: "rsess-101", RuntimeMode: mode}})
	return json.Unmarshal(raw, result)
}

func TestReviewedModeNeedsAKongThatKnowsIt(t *testing.T) {
	for _, knows := range []bool{true, false} {
		client := reviewedModeClient{newFakeControlClient(), knows}
		err := requireReviewedMode(context.Background(), client, "rsess-101")
		if (err == nil) != knows {
			t.Errorf("a Kong that knows the mode (%v) = %v", knows, err)
		}
	}
}
