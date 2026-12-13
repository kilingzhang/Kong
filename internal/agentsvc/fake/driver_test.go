//go:build !ios && !android

package fake_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/fake"

	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
	"kong/internal/kongproto"
)

func TestFakeDriverTurnInterleavingApprovalSteerAndInterrupt(t *testing.T) {
	ctx := context.Background()
	client := fakeagent.NewClient(fakeagent.ClientConfig{
		Capabilities: fakeagent.DefaultCapabilities(),
	})

	reqOpened := make(chan agentproto.PendingRequest, 1)
	turn1Done := make(chan struct{})
	turn2Interrupted := make(chan struct{})

	var mu sync.Mutex
	var events []agentproto.SessionEvent

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			switch ev.Type {
			case "request_opened":
				if ev.Request != nil {
					select {
					case reqOpened <- *ev.Request:
					default:
					}
				}
			case "turn_completed":
				if ev.Status == "completed" {
					select {
					case <-turn1Done:
					default:
						close(turn1Done)
					}
				} else if ev.Status == "interrupted" {
					select {
					case <-turn2Interrupted:
					default:
						close(turn2Interrupted)
					}
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer svc.Close()

	svc.RegisterDriver(fake.NewDriver(client))

	proj, _, err := svc.AddProject("FakeProj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "fake test",
		Engine:      agentproto.EngineFake,
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	// Turn 1: thought #1 -> approval + command -> thought #2 -> assistant
	// A real model answers well after the turn start is acknowledged, which is
	// when the service records the user message.
	turn1Accepted := make(chan struct{})
	client.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		<-turn1Accepted
		ctrl.CompleteThought("th-1", "Check workspace", "Looking at repo files", 50)
		dec, err := ctrl.RequestInteraction(ctx, fakeagent.InteractionRequest{
			ID:      "fake-req-cmd-1",
			Kind:    fakeagent.InteractionCommandExecution,
			ItemID:  "cmd-1",
			Command: "ls -la",
			Cwd:     proj.RootPath,
		})
		if err != nil || dec.Action != "accept" {
			ctrl.Fail("approval failed")
			return
		}
		var zero int32
		ctrl.EmitCommand(fakeagent.CommandEvent{
			ItemID:   "cmd-1",
			Command:  "ls -la",
			Cwd:      proj.RootPath,
			Status:   "completed",
			ExitCode: &zero,
			Output:   "ok",
		})
		ctrl.CompleteThought("th-2", "Synthesize", "Command succeeded", 30)
		ctrl.CompleteText("asst-1", "", "Workspace looks clean.")
		ctrl.Complete()
	})

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "inspect", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions turn 1: %v", err)
	}
	close(turn1Accepted)

	req := <-reqOpened
	if req.Kind != agentproto.PendingRequestCommandExecution || req.Command != "ls -la" {
		t.Fatalf("unexpected pending request: %+v", req)
	}
	if err := svc.RespondRequest(ctx, sess.ID, req.ID, agentproto.RequestDecision{Action: "accept"}); err != nil {
		t.Fatalf("RespondRequest: %v", err)
	}
	<-turn1Done

	mu.Lock()
	var completedKinds []string
	for _, ev := range events {
		if ev.Type == "item_completed" && ev.Item != nil {
			completedKinds = append(completedKinds, ev.Item.Kind)
		}
	}
	mu.Unlock()
	// Turn 1 should preserve chronological order: user -> thought -> command -> thought -> assistant.
	wantOrder := []string{"user", "thought", "command", "thought", "assistant"}
	if len(completedKinds) != len(wantOrder) {
		t.Fatalf("completedKinds = %v, want %v", completedKinds, wantOrder)
	}
	for i := range wantOrder {
		if completedKinds[i] != wantOrder[i] {
			t.Fatalf("completedKinds[%d] = %q, want %q (all=%v)", i, completedKinds[i], wantOrder[i], completedKinds)
		}
	}

	// Turn 2: steer -> interrupt
	steerReady := make(chan struct{})
	gotSteer := make(chan struct{})
	var steeredText string
	client.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		close(steerReady)
		in, err := ctrl.AwaitSteer(ctx)
		if err != nil {
			return
		}
		steeredText = in.Prompt
		close(gotSteer)
		_ = ctrl.AwaitInterrupt(ctx)
	})

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "turn 2", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions turn 2: %v", err)
	}
	<-steerReady
	if _, _, err := svc.SteerTurn(ctx, agentproto.StartTurnOptions{
		SessionID: sess.ID,
		Prompt:    "change direction",
	}); err != nil {
		t.Fatalf("SteerTurn: %v", err)
	}
	<-gotSteer
	if err := svc.InterruptTurn(ctx, sess.ID); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	<-turn2Interrupted
	if steeredText != "change direction" {
		t.Fatalf("steeredText = %q, want %q", steeredText, "change direction")
	}
}

func TestFakeDriverBackgroundTaskStopAndMetadata(t *testing.T) {
	ctx := context.Background()
	client := fakeagent.NewClient(fakeagent.ClientConfig{
		Capabilities:          fakeagent.DefaultCapabilities(),
		SlashCommands:         []fakeagent.SlashCommand{{Name: "demo-bg", Description: "Background demo"}},
		SupportedRuntimeModes: []string{"read-only", "workspace-write", "full-access", "auto"},
	})
	drv := fake.NewDriver(client)

	status, err := drv.Status(ctx, agentproto.ProviderStatusOptions{})
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(status.SlashCommands) != 1 || status.SlashCommands[0].Name != "demo-bg" {
		t.Fatalf("SlashCommands = %+v, want demo-bg", status.SlashCommands)
	}
	if len(status.SupportedRuntimeModes) != 4 || status.SupportedRuntimeModes[3] != "auto" {
		t.Fatalf("SupportedRuntimeModes = %v, want 4 modes ending in auto", status.SupportedRuntimeModes)
	}

	var (
		mu         sync.Mutex
		evts       []agentproto.SessionEvent
		turnDoneCh = make(chan struct{})
	)
	sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID: "sess-bg",
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			evts = append(evts, ev)
			mu.Unlock()
			if ev.Type == "turn_completed" {
				close(turnDoneCh)
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	client.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		if err := ctrl.StartBackgroundCommand(fakeagent.BackgroundCommandSpec{
			TaskID:        "bg-dev",
			ItemID:        "cmd-bg",
			Command:       "npm run dev",
			InitialOutput: "VITE ready\n",
			StopOutput:    "Stopped from UI.",
		}); err != nil {
			ctrl.Fail(err.Error())
			return
		}
		ctrl.Complete()
	})
	if _, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: "sess-bg", Prompt: "/demo-bg"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	<-turnDoneCh

	fakeSess := sess.(*fake.Session)
	if got := fakeSess.RunningBackgroundTaskCount(); got != 1 {
		t.Fatalf("RunningBackgroundTaskCount = %d, want 1", got)
	}
	if err := drv.StopTask(ctx, "sess-bg", "bg-dev"); err != nil {
		t.Fatalf("StopTask: %v", err)
	}
	if got := fakeSess.RunningBackgroundTaskCount(); got != 0 {
		t.Fatalf("RunningBackgroundTaskCount after stop = %d, want 0", got)
	}

	mu.Lock()
	defer mu.Unlock()
	sawSettled := false
	for _, ev := range evts {
		if ev.Type == "item_completed" && ev.Item != nil && ev.Item.ID == "cmd-bg" && ev.Item.ProcessID == "bg-dev" && ev.Item.Status == "interrupted" {
			sawSettled = true
		}
	}
	if !sawSettled {
		t.Fatalf("expected settled interrupted background item_completed event, events=%#v", evts)
	}
}

func TestFakeDriverFullDemoLifecycleSubagentsMCPErrorURLAndPersist(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	wsDir := t.TempDir()
	assetsDir := filepath.Join(stateDir, "fake-demo-assets")

	var (
		mu             sync.Mutex
		statusUpdates  []agentproto.ProviderStatusSnapshot
		rateUpdates    int
		childIDsByTurn []string
		turnDone       = make(chan agentproto.SessionEvent, 16)
		reqOpened      = make(chan agentproto.PendingRequest, 16)
		promptSuggs    = make(chan string, 16)
	)
	waitParentTurnDone := func(parentSessionID string) agentproto.SessionEvent {
		t.Helper()
		for {
			ev := <-turnDone
			if ev.SessionID == parentSessionID {
				return ev
			}
		}
	}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		OnProviderStatusChanged: func(snap agentproto.ProviderStatusSnapshot) {
			mu.Lock()
			statusUpdates = append(statusUpdates, snap)
			mu.Unlock()
		},
		OnRateLimitsUpdated: func(_ kongproto.ProviderAccountLimits) {
			mu.Lock()
			rateUpdates++
			mu.Unlock()
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			switch ev.Type {
			case "request_opened":
				if ev.Request != nil {
					reqOpened <- *ev.Request
				}
			case "prompt_suggestion":
				if ev.Text != "" {
					promptSuggs <- ev.Text
				}
			case "turn_completed":
				turnDone <- ev
			}
		},
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer svc.Close()

	cli, demo := fakeagent.NewDemoSuite(fakeagent.DemoSuiteConfig{
		Locale:    "zh-Hans",
		Profile:   fakeagent.DemoProfileFull,
		AssetsDir: assetsDir,
	})
	drv := fake.NewDriverWithOptions(fake.Options{
		Client:        cli,
		Service:       svc,
		SetLocale:     demo.SetLocale,
		SetStreamTick: demo.SetStreamTick,
		CloseHook:     demo.Close,
	})
	svc.RegisterDriver(drv)

	proj, _, err := svc.AddProject("FakeProj", wsDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "demo full",
		Engine:      agentproto.EngineFake,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	// 1. /demo-mcp even under full-access must open ordered 4-field mcpElicitation via BypassOverride.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "/demo-mcp", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn(/demo-mcp): %v", err)
	}
	elicitReq := <-reqOpened
	if elicitReq.Kind != agentproto.PendingRequestMcpElicitation || elicitReq.ServerName != "linear" {
		t.Fatalf("unexpected elicitation request: %+v", elicitReq)
	}
	if len(elicitReq.ElicitationFields) != 4 ||
		elicitReq.ElicitationFields[0].Name != "team" ||
		elicitReq.ElicitationFields[1].Name != "environment" ||
		elicitReq.ElicitationFields[2].Name != "notify_watchers" ||
		elicitReq.ElicitationFields[3].Name != "scopes" {
		t.Fatalf("unexpected ordered elicitation fields: %+v", elicitReq.ElicitationFields)
	}
	if err := svc.RespondRequest(ctx, sess.ID, elicitReq.ID, agentproto.RequestDecision{
		Action: "accept",
		Answers: map[string][]string{
			"team":        {"KONG"},
			"environment": {"prod"},
		},
	}); err != nil {
		t.Fatalf("RespondRequest(elicit): %v", err)
	}
	evMCP := waitParentTurnDone(sess.ID)
	if evMCP.Status != "completed" {
		t.Fatalf("/demo-mcp status = %q", evMCP.Status)
	}
	if sugg := <-promptSuggs; sugg == "" {
		t.Fatal("expected prompt suggestion on EngineFake turn without global Experimental flag")
	}

	// 2. /demo-subagents spawns real persisted child subagent sessions that hydrate cleanly.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "/demo-subagents", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn(/demo-subagents): %v", err)
	}
	evSub := waitParentTurnDone(sess.ID)
	if evSub.Status != "completed" {
		t.Fatalf("/demo-subagents status = %q", evSub.Status)
	}
	for _, s := range svc.Index().Sessions {
		if s.IsSubagent() && s.Lineage.ParentSessionID == sess.ID {
			childIDsByTurn = append(childIDsByTurn, s.ID)
		}
	}
	if len(childIDsByTurn) < 2 {
		t.Fatalf("expected >= 2 persisted child subagent sessions, got %v", childIDsByTurn)
	}
	childHyd, err := svc.HydrateSession(ctx, childIDsByTurn[0])
	if err != nil {
		t.Fatalf("HydrateSession(child): %v", err)
	}
	if len(childHyd.Turns) == 0 || len(childHyd.Turns[0].Items) < 3 {
		t.Fatalf("expected hydrated child subagent transcript items, got %+v", childHyd.Turns)
	}

	// 3. /demo-media resolves citations through Service.ReadMemoryCitationSources (fake-demo-assets).
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "/demo-media", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn(/demo-media): %v", err)
	}
	waitParentTurnDone(sess.ID)
	cits := svc.ReadMemoryCitationSources(ctx, []agentproto.MemoryCitationEntryMeta{
		{Path: "docs/architecture.md", LineStart: 3, LineEnd: 6},
	})
	if len(cits) != 1 || !strings.Contains(cits[0].Excerpt, "agentchat.Port") {
		t.Fatalf("unexpected ReadMemoryCitationSources result: %+v", cits)
	}

	// 4. /demo-alerts sets LastErrorActionURL on failed turn + updates rate limit usage snapshot.
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "/demo-alerts", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn(/demo-alerts): %v", err)
	}
	evErr := waitParentTurnDone(sess.ID)
	if evErr.Status != "failed" {
		t.Fatalf("/demo-alerts status = %q, want failed", evErr.Status)
	}
	hydErr, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession after /demo-alerts: %v", err)
	}
	if hydErr.Session.LastErrorActionURL == "" || !strings.Contains(hydErr.Session.LastErrorActionURL, "accounts.google.com") {
		t.Fatalf("expected LastErrorActionURL populated after /demo-alerts, got %q", hydErr.Session.LastErrorActionURL)
	}
	lims := svc.CachedDriverUsageLimits()
	if len(lims) == 0 || len(lims[0].Windows) == 0 || lims[0].Windows[0].UsedPercent != 82 {
		t.Fatalf("expected updated 82%% CachedDriverUsageLimits after /demo-alerts, got %+v", lims)
	}

	// 5. Manual /compact persists compaction item & ForkSession duplicates turns.
	if err := svc.CompactSession(ctx, sess.ID); err != nil {
		t.Fatalf("CompactSession: %v", err)
	}
	forked, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: sess.ID})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	forkHyd, err := svc.HydrateSession(ctx, forked.ID)
	if err != nil || len(forkHyd.Turns) != len(hydErr.Turns) {
		t.Fatalf("HydrateSession(fork): len=%d want=%d err=%v", len(forkHyd.Turns), len(hydErr.Turns), err)
	}

	// 6. Configure locale/capabilities broadcasts OnProviderStatusChanged and RuntimeModeLimits follows.
	rawCfg, _ := json.Marshal(map[string]any{"locale": "en"})
	snapEn, err := drv.Configure(ctx, rawCfg)
	if err != nil || len(snapEn.SlashCommands) == 0 {
		t.Fatalf("Configure locale: snap=%+v err=%v", snapEn, err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "/demo-caps-basic", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurn(/demo-caps-basic): %v", err)
	}
	waitParentTurnDone(sess.ID)
	limBasic, err := drv.RuntimeModeLimits(ctx, "", wsDir)
	if err != nil || len(limBasic.SupportedModes) != 3 {
		t.Fatalf("expected 3 runtime modes in Basic profile, got %+v (err=%v)", limBasic, err)
	}
	mu.Lock()
	gotStatusCount := len(statusUpdates)
	gotRateUpdates := rateUpdates
	mu.Unlock()
	if gotStatusCount < 2 || gotRateUpdates < 2 {
		t.Fatalf("expected provider_status_changed (%d) and rate-limit (%d) callbacks", gotStatusCount, gotRateUpdates)
	}
}

func TestFakeDriverUserInputAnsweredItemChronologicalOrder(t *testing.T) {
	ctx := context.Background()
	client := fakeagent.NewClient(fakeagent.ClientConfig{
		Capabilities: fakeagent.DefaultCapabilities(),
	})

	reqOpened := make(chan agentproto.PendingRequest, 1)
	turnDone := make(chan struct{})

	var mu sync.Mutex
	var events []agentproto.SessionEvent

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			switch ev.Type {
			case "request_opened":
				if ev.Request != nil {
					select {
					case reqOpened <- *ev.Request:
					default:
					}
				}
			case "turn_completed":
				select {
				case <-turnDone:
				default:
					close(turnDone)
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer svc.Close()

	svc.RegisterDriver(fake.NewDriver(client))
	proj, _, err := svc.AddProject("FakeAskProj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   proj.ID,
		Title:       "fake user input order",
		Engine:      agentproto.EngineFake,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	client.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		ctrl.CompleteThought("th-ask-1", "Prepare question", "Preparing capability choices", 40)
		dec, err := ctrl.RequestInteraction(ctx, fakeagent.InteractionRequest{
			ID:     "fake-req-ask-1",
			Kind:   fakeagent.InteractionUserInput,
			ItemID: "ask-item-1",
			Questions: []fakeagent.Question{
				{
					ID:       "preset",
					Header:   "Preset",
					Question: "Choose capability preset:",
					Options: []fakeagent.QuestionOption{
						{Label: "Full capabilities"},
						{Label: "Basic capabilities"},
					},
				},
			},
		})
		if err != nil || dec.Action != "accept" {
			ctrl.Fail("question failed")
			return
		}
		ctrl.CompleteText("asst-ask-1", "", "Applied Full capabilities.")
		ctrl.Complete()
	})

	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Continue", agentproto.TurnOptions{}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}

	req := <-reqOpened
	if req.Kind != agentproto.PendingRequestUserInput || len(req.Questions) != 1 {
		t.Fatalf("unexpected pending user input request: %+v", req)
	}
	if err := svc.RespondRequest(ctx, sess.ID, req.ID, agentproto.RequestDecision{
		Action:  "accept",
		Answers: map[string][]string{"preset": {"Full capabilities"}},
	}); err != nil {
		t.Fatalf("RespondRequest: %v", err)
	}
	<-turnDone

	mu.Lock()
	var resolvedOutcome string
	var answeredIdx, resolvedIdx, assistantIdx = -1, -1, -1
	for idx, ev := range events {
		if ev.Type == "request_resolved" && ev.RequestID == req.ID {
			resolvedOutcome = ev.Outcome
			resolvedIdx = idx
		}
		if ev.Type == "item_completed" && ev.Item != nil {
			if ev.Item.Kind == agentproto.TurnItemKindAnsweredInput {
				answeredIdx = idx
			}
			if ev.Item.Kind == "assistant" {
				assistantIdx = idx
			}
		}
	}
	mu.Unlock()

	if resolvedOutcome != "answered" {
		t.Fatalf("request_resolved outcome = %q, want answered", resolvedOutcome)
	}
	if answeredIdx < 0 || resolvedIdx < 0 || assistantIdx < 0 || !(answeredIdx < resolvedIdx && resolvedIdx < assistantIdx) {
		t.Fatalf("expected item_completed(answered_input) < request_resolved < item_completed(assistant), got answered=%d resolved=%d assistant=%d",
			answeredIdx, resolvedIdx, assistantIdx)
	}
	// The user message is announced only after the provider accepts the turn,
	// so live events may report the first thought before it. Order is asserted
	// on the saved turn.
	hydrated, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil || len(hydrated.Turns) != 1 {
		t.Fatalf("HydrateSession: turns=%d err=%v", len(hydrated.Turns), err)
	}
	var kinds []string
	for _, item := range hydrated.Turns[0].Items {
		kinds = append(kinds, item.Kind)
	}
	wantOrder := []string{"user", "thought", agentproto.TurnItemKindAnsweredInput, "assistant"}
	if strings.Join(kinds, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("turn item kinds = %v, want %v", kinds, wantOrder)
	}

	recs := svc.AnsweredInputsForSession(sess.ID)
	if len(recs) != 1 || recs[0].ID != req.ID || len(recs[0].Answers["preset"]) != 1 || recs[0].Answers["preset"][0] != "Full capabilities" {
		t.Fatalf("unexpected AnsweredInputsForSession: %+v", recs)
	}

	hyd, err := svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 {
		t.Fatalf("expected 1 hydrated turn, got %d", len(hyd.Turns))
	}
	var hydKinds []string
	for _, it := range hyd.Turns[0].Items {
		hydKinds = append(hydKinds, it.Kind)
	}
	if strings.Join(hydKinds, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("hydrated item kinds = %v, want %v", hydKinds, wantOrder)
	}
}
