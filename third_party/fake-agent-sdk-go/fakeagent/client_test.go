package fakeagent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestScriptedTurnEventsAndBlockingInteraction(t *testing.T) {
	client := NewClient(ClientConfig{
		Capabilities:  DefaultCapabilities(),
		SlashCommands: []SlashCommand{{Name: "demo-bg", Description: "Background task demo"}},
	})
	if got := client.SlashCommands(); len(got) != 1 || got[0].Name != "demo-bg" {
		t.Fatalf("unexpected initial SlashCommands: %+v", got)
	}
	client.SetSlashCommands([]SlashCommand{
		{Name: "demo-bg", Description: "Updated"},
		{Name: "demo-slow", Description: "Slow stream", ArgumentHint: "[text]"},
	})
	if got := client.SlashCommands(); len(got) != 2 || got[1].ArgumentHint != "[text]" {
		t.Fatalf("unexpected updated SlashCommands: %+v", got)
	}

	var mu sync.Mutex
	var events []Event
	reqCh := make(chan InteractionRequest, 1)
	decCh := make(chan InteractionDecision, 1)

	client.EnqueueTurn(func(ctx context.Context, ctrl *TurnController) {
		ctrl.EmitThoughtDelta("t1", "Planning", "Inspect workspace ")
		ctrl.CompleteThought("t1", "Planning", "Inspect workspace first", 150)

		dec, err := ctrl.RequestInteraction(ctx, InteractionRequest{
			ID:      "req-1",
			Kind:    InteractionCommandExecution,
			ItemID:  "cmd-1",
			Command: "go test ./...",
			Cwd:     "/repo",
		})
		if err != nil {
			ctrl.Fail(err.Error())
			return
		}
		if dec.Action != "accept" {
			ctrl.Fail("declined")
			return
		}
		var zero int32
		ctrl.EmitCommandOutputDelta("cmd-1", "=== RUN TestExample\n")
		ctrl.EmitCommand(CommandEvent{
			ItemID:   "cmd-1",
			Command:  "go test ./...",
			Status:   "completed",
			ExitCode: &zero,
			Output:   "ok",
		})
		ctrl.EmitProposedPlan("plan-prop", "# Proposed\n- step 1", "completed")
		ctrl.EmitImageView("img-1", "assets/preview.png", "completed")
		ctrl.EmitMCPAuthRequired("linear")
		ctrl.EmitTextDelta("msg-1", "", "All green.")
		ctrl.CompleteTextWithCitations("msg-1", "", "All green.", []CitationEntry{{Path: "README.md", LineStart: 1, LineEnd: 3, Note: "Overview"}})
		ctrl.Complete()
	})

	sess := client.OpenSession(SessionConfig{
		SessionID: "s1",
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		OnInteraction: func(ctx context.Context, req InteractionRequest) (InteractionDecision, error) {
			reqCh <- req
			select {
			case dec := <-decCh:
				return dec, nil
			case <-ctx.Done():
				return InteractionDecision{}, ctx.Err()
			}
		},
	})
	defer sess.Close()

	turnID, err := sess.StartTurn(context.Background(), TurnInput{Prompt: "run tests"})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	if turnID == "" {
		t.Fatal("expected non-empty turnID")
	}

	req := <-reqCh
	if req.Kind != InteractionCommandExecution || req.Command != "go test ./..." {
		t.Fatalf("unexpected interaction request: %+v", req)
	}
	decCh <- InteractionDecision{Action: "accept"}

	if err := sess.WaitIdle(context.Background()); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	mu.Lock()
	if len(events) < 6 {
		mu.Unlock()
		t.Fatalf("expected >= 6 events before post-turn emit, got %d: %#v", len(events), events)
	}
	last, ok := events[len(events)-1].(TurnCompletedEvent)
	mu.Unlock()
	if !ok || last.Status != "completed" {
		t.Fatalf("expected final turn event TurnCompletedEvent completed, got %#v", last)
	}
	if !sess.EmitCommandOutputDelta(turnID, "cmd-bg", "background log line\n") {
		t.Fatal("expected post-turn EmitCommandOutputDelta on live session to succeed")
	}

	mu.Lock()
	defer mu.Unlock()
	sawTurnDelta := false
	sawPostTurnDelta := false
	sawProposedPlan := false
	sawImageView := false
	sawMCPAuth := false
	sawCitations := false
	for _, ev := range events {
		if d, ok := ev.(CommandOutputDeltaEvent); ok {
			if d.ItemID == "cmd-1" && d.Delta == "=== RUN TestExample\n" {
				sawTurnDelta = true
			}
			if d.ItemID == "cmd-bg" && d.Delta == "background log line\n" {
				sawPostTurnDelta = true
			}
		}
		if p, ok := ev.(PlanEvent); ok && p.Source == "proposed" {
			sawProposedPlan = true
		}
		if iv, ok := ev.(ImageViewEvent); ok && iv.Path == "assets/preview.png" {
			sawImageView = true
		}
		if ma, ok := ev.(MCPAuthRequiredEvent); ok && ma.ServerName == "linear" {
			sawMCPAuth = true
		}
		if tc, ok := ev.(TextCompletedEvent); ok && len(tc.Citations) == 1 && tc.Citations[0].Path == "README.md" {
			sawCitations = true
		}
	}
	if !sawTurnDelta || !sawPostTurnDelta || !sawProposedPlan || !sawImageView || !sawMCPAuth || !sawCitations {
		t.Fatalf("expected extended fakeagent events, turn=%v postTurn=%v plan=%v img=%v auth=%v cit=%v",
			sawTurnDelta, sawPostTurnDelta, sawProposedPlan, sawImageView, sawMCPAuth, sawCitations)
	}
}

func TestSteerAndInterruptDeterministicGates(t *testing.T) {
	client := NewClient(ClientConfig{
		Capabilities: DefaultCapabilities(),
	})

	var steeredPrompt string
	client.EnqueueTurn(func(ctx context.Context, ctrl *TurnController) {
		in, err := ctrl.AwaitSteer(ctx)
		if err != nil {
			return
		}
		steeredPrompt = in.Prompt
		ctrl.CompleteText("msg-steer", "", "Steered: "+in.Prompt)
		_ = ctrl.AwaitInterrupt(ctx)
	})

	var completed TurnCompletedEvent
	sess := client.OpenSession(SessionConfig{
		SessionID: "s2",
		OnEvent: func(ev Event) {
			if tc, ok := ev.(TurnCompletedEvent); ok {
				completed = tc
			}
		},
	})
	defer sess.Close()

	if _, err := sess.StartTurn(context.Background(), TurnInput{Prompt: "start"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitSteerReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := sess.SteerTurn(context.Background(), TurnInput{Prompt: "pivot"}); err != nil || !ok {
		t.Fatalf("SteerTurn = (%v, %v), want (true, nil)", ok, err)
	}
	if err := sess.WaitInterruptReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := sess.InterruptTurn(""); err != nil {
		t.Fatal(err)
	}

	if steeredPrompt != "pivot" {
		t.Fatalf("steeredPrompt = %q, want %q", steeredPrompt, "pivot")
	}
	if completed.Status != "interrupted" {
		t.Fatalf("expected interrupted completion event, got %+v", completed)
	}
}

func TestTurnControllerStepDelayAndTrySteer(t *testing.T) {
	client := NewClient(ClientConfig{
		Capabilities: DefaultCapabilities(),
	})

	readyCh := make(chan struct{})
	proceedCh := make(chan struct{})
	resumedSteer := make(chan string, 1)

	client.EnqueueTurn(func(ctx context.Context, ctrl *TurnController) {
		if _, ok := ctrl.TrySteer(); ok {
			t.Errorf("expected no steer before SteerTurn")
		}
		if in, err := ctrl.StepDelay(ctx, 0); err != nil || in != nil {
			t.Errorf("expected zero-delay StepDelay to return (nil, nil), got (%+v, %v)", in, err)
		}
		close(readyCh)
		<-proceedCh
		in, err := ctrl.StepDelay(ctx, 0)
		if err != nil || in == nil {
			t.Errorf("expected StepDelay(0) to surface queued steer, got (%+v, %v)", in, err)
			ctrl.CompleteInterrupted()
			return
		}
		resumedSteer <- in.Prompt
		_ = ctrl.AwaitInterrupt(ctx)
		if _, err := ctrl.StepDelay(ctx, 0); err == nil {
			t.Errorf("expected StepDelay(0) after cancel to return ctx error")
		}
		ctrl.CompleteInterrupted()
	})

	var completed TurnCompletedEvent
	sess := client.OpenSession(SessionConfig{
		SessionID: "s-step",
		OnEvent: func(ev Event) {
			if tc, ok := ev.(TurnCompletedEvent); ok {
				completed = tc
			}
		},
	})
	defer sess.Close()

	if _, err := sess.StartTurn(context.Background(), TurnInput{Prompt: "initial"}); err != nil {
		t.Fatal(err)
	}
	<-readyCh
	if err := sess.WaitSteerReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := sess.SteerTurn(context.Background(), TurnInput{Prompt: "reroute"}); err != nil || !ok {
		t.Fatalf("SteerTurn = (%v, %v), want (true, nil)", ok, err)
	}
	close(proceedCh)
	if got := <-resumedSteer; got != "reroute" {
		t.Fatalf("got steered %q, want %q", got, "reroute")
	}
	if err := sess.WaitInterruptReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := sess.InterruptTurn(""); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if completed.Status != "interrupted" {
		t.Fatalf("expected interrupted completion event, got %+v", completed)
	}
}

func TestOpenItemAutoSettlementAndSteerDuringInteraction(t *testing.T) {
	cli := NewClient(ClientConfig{Capabilities: DefaultCapabilities()})
	cli.EnqueueTurn(func(ctx context.Context, ctrl *TurnController) {
		ctrl.EmitThoughtDelta("th-open", "Analyzing", "streaming thought...")
		ctrl.EmitTextDelta("msg-open", "", "partial text before interrupt")
		ctrl.EmitCommand(CommandEvent{ItemID: "cmd-open", Command: "echo working", Status: "running"})
		dec, err := ctrl.RequestInteraction(ctx, InteractionRequest{
			ID:      "req-open",
			ItemID:  "cmd-open",
			Kind:    InteractionCommandExecution,
			Command: "echo working",
		})
		if err != nil || dec.SteerInput == nil {
			ctrl.Fail("expected steer interrupt inside RequestInteraction")
			return
		}
		ctrl.CompleteText("msg-after", "", "Steered to: "+dec.SteerInput.Prompt)
		ctrl.Complete()
	})

	var (
		mu     sync.Mutex
		events []Event
	)
	reqOpened := make(chan struct{}, 1)
	sess := cli.OpenSession(SessionConfig{
		SessionID: "s-settle",
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
		OnInteraction: func(ctx context.Context, req InteractionRequest) (InteractionDecision, error) {
			select {
			case reqOpened <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return InteractionDecision{}, ctx.Err()
		},
	})
	defer sess.Close()

	if _, err := sess.StartTurn(context.Background(), TurnInput{Prompt: "run"}); err != nil {
		t.Fatal(err)
	}
	<-reqOpened
	if err := sess.WaitSteerReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := sess.SteerTurn(context.Background(), TurnInput{Prompt: "pivot now"}); err != nil || !ok {
		t.Fatalf("SteerTurn = (%v, %v), want (true, nil)", ok, err)
	}
	if err := sess.WaitIdle(context.Background()); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	var (
		cancelledReqIdx  = -1
		settledThought   = -1
		settledCmd       = -1
		steerReceivedIdx = -1
		completedIdx     = -1
	)
	for i, raw := range events {
		switch ev := raw.(type) {
		case InteractionCancelledEvent:
			if ev.RequestID == "req-open" && ev.Reason == "steered" {
				cancelledReqIdx = i
			}
		case ThoughtCompletedEvent:
			if ev.ItemID == "th-open" {
				settledThought = i
			}
		case CommandEvent:
			if ev.ItemID == "cmd-open" && ev.Status == "interrupted" {
				settledCmd = i
			}
		case SteerReceivedEvent:
			if ev.Input.Prompt == "pivot now" {
				steerReceivedIdx = i
			}
		case TurnCompletedEvent:
			completedIdx = i
		}
	}
	if cancelledReqIdx < 0 || settledThought < 0 || settledCmd < 0 || steerReceivedIdx < 0 || completedIdx < 0 {
		t.Fatalf("missing expected closed-loop events: cancel=%d thought=%d cmd=%d steer=%d complete=%d events=%#v",
			cancelledReqIdx, settledThought, settledCmd, steerReceivedIdx, completedIdx, events)
	}
	if !(cancelledReqIdx < settledThought && settledThought < steerReceivedIdx && cancelledReqIdx < settledCmd && settledCmd < steerReceivedIdx && steerReceivedIdx < completedIdx) {
		t.Fatalf("expected chronological event order cancel < settle < steerReceived < complete; got cancel=%d th=%d cmd=%d steer=%d done=%d",
			cancelledReqIdx, settledThought, settledCmd, steerReceivedIdx, completedIdx)
	}
}

func TestDemoSuiteBackgroundTaskStopAndMidTurnSteer(t *testing.T) {
	cli, suite := NewDemoSuite(DemoSuiteConfig{
		Locale:     "zh-Hans",
		Profile:    DemoProfileFull,
		StreamTick: 2 * time.Millisecond,
	})

	var (
		mu         sync.Mutex
		events     []Event
		childSeen  = make(map[string]bool)
		childCount int
	)
	cli.SetOnChildSessionEvent(func(_ ParentSubagentMeta, s *Session, ev Event) {
		if _, ok := ev.(TurnStartedEvent); ok && s != nil {
			mu.Lock()
			if !childSeen[s.SessionID()] {
				childSeen[s.SessionID()] = true
				childCount++
			}
			mu.Unlock()
		}
	})

	sess := cli.OpenSession(SessionConfig{
		SessionID: "demo-root",
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})
	defer sess.Close()

	// 1. Run /demo-bg -> leaves background command active while turn completes.
	if _, err := sess.StartTurn(context.Background(), TurnInput{Prompt: "/demo-bg"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sess.RunningBackgroundCount(); got != 1 {
		t.Fatalf("RunningBackgroundCount() = %d, want 1", got)
	}
	if err := cli.StopTask("demo-root", "bg-dev-server", ""); err != nil {
		t.Fatalf("StopTask failed: %v", err)
	}
	if got := sess.RunningBackgroundCount(); got != 0 {
		t.Fatalf("RunningBackgroundCount() after StopTask = %d, want 0", got)
	}

	// 2. Run /demo-slow and steer inline to /demo-subagents -> spawns child sessions inside same turn.
	if _, err := sess.StartTurn(context.Background(), TurnInput{Prompt: "/demo-slow"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitSteerReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, steered, err := sess.SteerTurn(context.Background(), TurnInput{Prompt: "/demo-subagents"}); err != nil || !steered {
		t.Fatalf("SteerTurn(/demo-subagents) = (%v, %v), want (true, nil)", steered, err)
	}
	if err := sess.WaitIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if suite.Profile() != DemoProfileFull {
		t.Fatalf("unexpected profile %q", suite.Profile())
	}

	mu.Lock()
	defer mu.Unlock()
	if childCount < 2 {
		t.Fatalf("expected >= 2 real child sessions created during /demo-subagents, got %d", childCount)
	}
	var (
		sawBgStopped   bool
		sawSteer       bool
		sawSubComplete bool
	)
	for _, raw := range events {
		switch ev := raw.(type) {
		case CommandEvent:
			if ev.ProcessID == "bg-dev-server" && ev.Status == "interrupted" && strings.Contains(ev.Output, "VITE v6.2.0") && strings.Contains(ev.Output, "Stopped from UI.") {
				sawBgStopped = true
			}
		case SteerReceivedEvent:
			if ev.Input.Prompt == "/demo-subagents" {
				sawSteer = true
			}
		case SubagentEvent:
			if ev.Status == "completed" && ev.ChildSessionID != "" {
				sawSubComplete = true
			}
		}
	}
	if !sawBgStopped || !sawSteer || !sawSubComplete {
		t.Fatalf("missing expected lifecycle markers: bgStopped=%v steer=%v subComplete=%v", sawBgStopped, sawSteer, sawSubComplete)
	}
}

func TestDemoSuiteAssetsIsolationChildEventsAndMCPOAuth(t *testing.T) {
	wsDir := t.TempDir()
	cli, suite := NewDemoSuite(DemoSuiteConfig{
		Locale:     "en",
		Profile:    DemoProfileFull,
		StreamTick: time.Millisecond,
	})
	defer suite.Close()

	var (
		mu          sync.Mutex
		parentEvs   []Event
		childEvents []Event
		imgPath     string
	)
	cli.SetOnChildSessionEvent(func(parent ParentSubagentMeta, sess *Session, ev Event) {
		if parent.ParentSessionID != "demo-root-2" || sess == nil || sess.Parent() == nil {
			t.Errorf("unexpected child meta/session: parent=%+v sess=%v", parent, sess)
		}
		mu.Lock()
		childEvents = append(childEvents, ev)
		mu.Unlock()
	})

	sess := cli.OpenSession(SessionConfig{
		SessionID: "demo-root-2",
		Cwd:       wsDir,
		OnEvent: func(ev Event) {
			mu.Lock()
			parentEvs = append(parentEvs, ev)
			if iv, ok := ev.(ImageViewEvent); ok && iv.Status == "completed" {
				imgPath = iv.Path
			}
			mu.Unlock()
		},
	})
	defer sess.Close()

	// 1. /demo-subagents routes child events to OnChildSessionEvent without leaking into parent OnEvent.
	if _, err := sess.StartTurn(context.Background(), TurnInput{Prompt: "/demo-subagents"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(context.Background()); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	for _, ev := range parentEvs {
		if sid := EventSessionID(ev); sid != "" && sid != "demo-root-2" {
			mu.Unlock()
			t.Fatalf("child event %T leaked into parent OnEvent (session=%q)", ev, sid)
		}
	}
	sawChildThought, sawChildCmd, sawChildReply, sawChildDone := false, false, false, false
	for _, ev := range childEvents {
		switch ev.(type) {
		case ThoughtCompletedEvent:
			sawChildThought = true
		case CommandEvent:
			sawChildCmd = true
		case TextCompletedEvent:
			sawChildReply = true
		case TurnCompletedEvent:
			sawChildDone = true
		}
	}
	mu.Unlock()
	if !sawChildThought || !sawChildCmd || !sawChildReply || !sawChildDone {
		t.Fatalf("missing child session lifecycle events: thought=%v cmd=%v reply=%v done=%v",
			sawChildThought, sawChildCmd, sawChildReply, sawChildDone)
	}

	// 2. /demo-media writes PNG and citation samples strictly to isolated AssetsDir, leaving wsDir untouched.
	if _, err := sess.StartTurn(context.Background(), TurnInput{Prompt: "/demo-media"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	wsEntries, err := os.ReadDir(wsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(wsEntries) != 0 {
		t.Fatalf("expected WorkspaceDir untouched by DemoSuite, found %d entries", len(wsEntries))
	}
	mu.Lock()
	gotImg := imgPath
	mu.Unlock()
	assetsDir := suite.AssetsDir()
	if assetsDir == "" || !strings.HasPrefix(gotImg, assetsDir+string(filepath.Separator)) {
		t.Fatalf("expected image_view inside AssetsDir %q, got %q", assetsDir, gotImg)
	}
	for _, rel := range []string{"assets/ui-preview.png", "docs/architecture.md", "src/chat_view.go"} {
		if _, err := os.Stat(filepath.Join(assetsDir, rel)); err != nil {
			t.Fatalf("expected demo asset %s: %v", rel, err)
		}
	}

	// 3. MCP OAuth & reconnect helpers follow Capabilities.SupportsMCPOAuth.
	if err := cli.ReconnectMCPServer("demo-root-2", "linear"); err != nil {
		t.Fatalf("ReconnectMCPServer: %v", err)
	}
	authURL, err := cli.AuthenticateMCPServer("demo-root-2", "linear")
	if err != nil || !strings.Contains(authURL, "server=linear") {
		t.Fatalf("AuthenticateMCPServer = (%q, %v)", authURL, err)
	}
	if err := cli.SubmitMCPOAuthCallback("demo-root-2", "linear", "kong://oauth/callback?code=ok"); err != nil {
		t.Fatalf("SubmitMCPOAuthCallback: %v", err)
	}
	suite.SetProfile(DemoProfileBasic)
	if _, err := cli.AuthenticateMCPServer("demo-root-2", "linear"); err != ErrUnsupported {
		t.Fatalf("expected ErrUnsupported in Basic profile, got %v", err)
	}
	if err := suite.Close(); err != nil {
		t.Fatalf("suite.Close: %v", err)
	}
	if _, err := os.Stat(assetsDir); !os.IsNotExist(err) {
		t.Fatalf("expected suite.Close to remove owned temp assetsDir %q, stat err=%v", assetsDir, err)
	}
}

func TestStartTurnPropagatesCallerCancellation(t *testing.T) {
	client := NewClient(ClientConfig{Capabilities: DefaultCapabilities()})
	started := make(chan struct{})
	client.EnqueueTurn(func(ctx context.Context, ctrl *TurnController) {
		close(started)
		<-ctx.Done()
		ctrl.CompleteInterrupted()
	})

	var completed TurnCompletedEvent
	sess := client.OpenSession(SessionConfig{
		SessionID: "s-cancel",
		OnEvent: func(ev Event) {
			if tc, ok := ev.(TurnCompletedEvent); ok {
				completed = tc
			}
		},
	})
	defer sess.Close()

	ctx, cancel := context.WithCancel(context.Background())
	if _, err := sess.StartTurn(ctx, TurnInput{Prompt: "cancel me"}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	<-started
	cancel()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer waitCancel()
	if err := sess.WaitIdle(waitCtx); err != nil {
		t.Fatalf("turn did not observe caller cancellation: %v", err)
	}
	if completed.Status != "interrupted" {
		t.Fatalf("expected interrupted completion event, got %+v", completed)
	}
}
