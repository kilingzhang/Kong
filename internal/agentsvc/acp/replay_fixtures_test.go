//go:build !ios && !android

package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kilingzhang/acp-sdk-go/replay"
	"kong/internal/agentsvc"
)

func TestACPDriverReplayAllFixtures(t *testing.T) {
	pattern := filepath.Join("..", "..", "..", "third_party", "acp-sdk-go", "acp", "testdata", "replay", "*", "acp_transcript.ndjson")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatalf("Glob(%q): %v", pattern, err)
	}
	slices.Sort(matches)
	if len(matches) < 10 {
		t.Fatalf("expected >= 10 ACP replay fixtures, got %d", len(matches))
	}

	for _, fixturePath := range matches {
		scenario := filepath.Base(filepath.Dir(fixturePath))
		t.Run(scenario, func(t *testing.T) {
			runACPDriverReplayFixture(t, scenario, fixturePath)
		})
	}
}

// refuseGrokExtensions answers the calls the recordings predate with "method not
// found", so they never reach the strict transcript.
func refuseGrokExtensions(next TransportFactory) TransportFactory {
	return func(ctx context.Context, spec SpawnSpec) (StdioPipes, error) {
		pipes, err := next(ctx, spec)
		if err != nil {
			return pipes, err
		}
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		var mu sync.Mutex
		write := func(line []byte) {
			mu.Lock()
			defer mu.Unlock()
			_, _ = outW.Write(append(slices.Clone(line), '\n'))
		}
		stdin, stdout := pipes.Stdin, pipes.Stdout
		go func() {
			defer stdin.Close()
			sc := bufio.NewScanner(inR)
			sc.Buffer(nil, 4*1024*1024)
			for sc.Scan() {
				var msg struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) == nil && strings.HasPrefix(msg.Method, "_x.ai/") {
					write([]byte(`{"jsonrpc":"2.0","id":` + string(msg.ID) + `,"error":{"code":-32601,"message":"Method not found"}}`))
					continue
				}
				if _, err := stdin.Write(append(slices.Clone(sc.Bytes()), '\n')); err != nil {
					return
				}
			}
		}()
		go func() {
			defer outW.Close()
			sc := bufio.NewScanner(stdout)
			sc.Buffer(nil, 4*1024*1024)
			for sc.Scan() {
				write(sc.Bytes())
			}
		}()
		pipes.Stdin, pipes.Stdout = inW, outR
		return pipes, nil
	}
}

func runACPDriverReplayFixture(t *testing.T, scenario, fixturePath string) {
	t.Helper()
	tr, err := replay.LoadTranscript(fixturePath)
	if err != nil {
		t.Fatalf("LoadTranscript(%s): %v", fixturePath, err)
	}
	segs := tr.Segments()
	if len(segs) != 1 {
		t.Fatalf("%s: expected 1 segment, got %d", scenario, len(segs))
	}

	peer := replay.NewSegmentPeer(segs[0], replay.PeerOptions{
		KeepAliveAfterSteps: true,
	})
	defer func() { _ = peer.Close() }()

	drv := NewDriver(Options{
		KongExecutable:   "/usr/local/bin/kong",
		TransportFactory: refuseGrokExtensions(peer.Factory()),
	})
	defer func() { _ = drv.Close() }()

	var (
		mu        sync.Mutex
		events    []agentproto.SessionEvent
		steps     []agentsvc.StepEvent
		approvals []agentsvc.ApprovalRequest
	)
	turnDone := make(chan agentproto.SessionEvent, 8)
	var live *Session

	cfg := agentsvc.ProviderSessionConfig{
		SessionID:          "sess-acp-replay-" + scenario,
		ProviderInstanceID: "acp:" + tr.Start.Backend,
		Cwd:                "/tmp/acp-replay-" + scenario,
		RuntimeMode:        agentproto.RuntimeModeFullAccess,
		OnEvent: func(ev agentproto.SessionEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			if ev.Type == "turn_completed" {
				// A queued message can be dispatched as soon as this arrives.
				live.mu.Lock()
				active := live.activeTurnID
				live.mu.Unlock()
				if active == ev.TurnID {
					t.Errorf("turn %s announced as completed while still active", ev.TurnID)
				}
				turnDone <- ev
			}
		},
		OnStep: func(st agentsvc.StepEvent) {
			mu.Lock()
			steps = append(steps, st)
			mu.Unlock()
		},
		OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			mu.Lock()
			approvals = append(approvals, req)
			mu.Unlock()
			if req.ToolName == "Elicitation" {
				return agentproto.RequestDecision{
					Action:  "accept",
					Answers: map[string][]string{"env": {"staging"}},
				}, nil
			}
			if req.IsUserInput {
				return agentproto.RequestDecision{
					Action:  "answered",
					Answers: map[string][]string{"target": {"staging"}},
				}, nil
			}
			return agentproto.RequestDecision{Action: "allow"}, nil
		},
	}
	if scenario == "session_resume_and_load_fallback" {
		cfg.ResumeNativeThreadID = "acp-resume-1"
	}
	if scenario == "hot_switch_model_and_config" {
		cfg.Profile.Model = "kimi-k2-thinking"
		cfg.Profile.Effort = "high"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := drv.OpenSession(ctx, cfg)
	if err != nil {
		t.Fatalf("OpenSession(%s): %v", scenario, err)
	}
	live = sess.(*Session)

	if scenario == "session_fork_and_dynamic_mcp" {
		if err := sess.(*Session).AttachMCP(ctx, "http://127.0.0.1:45555/mcp", "REDACT_TOKEN"); err != nil {
			t.Fatalf("AttachMCP: %v", err)
		}
	}

	prompts := promptsForScenario(segs[0])
	for _, prompt := range prompts {
		turnID, err := sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{
			SessionID: cfg.SessionID,
			Prompt:    prompt,
		})
		if err != nil {
			t.Fatalf("StartTurn(%s): %v", prompt, err)
		}
		if scenario == "turn_cancel_and_compaction" {
			select {
			case <-peer.ReadyForCancel():
			case <-ctx.Done():
				t.Fatalf("timed out waiting ReadyForCancel")
			}
			// The peer has written the compaction update; wait until it is read.
			for compacted := false; !compacted; time.Sleep(time.Millisecond) {
				if ctx.Err() != nil {
					t.Fatalf("timed out waiting for the compaction update")
				}
				live.mu.Lock()
				compacted = live.turnSawCompaction
				live.mu.Unlock()
			}
			if err := sess.InterruptTurn(ctx, turnID); err != nil {
				t.Fatalf("InterruptTurn: %v", err)
			}
		}
		select {
		case <-turnDone:
		case <-ctx.Done():
			t.Fatalf("timed out waiting turn_completed for %s", scenario)
		}
	}

	var forkedID string
	if scenario == "session_fork_and_dynamic_mcp" {
		forkedID, err = sess.ForkSession(ctx, agentsvc.ProviderForkOptions{})
		if err != nil {
			t.Fatalf("ForkSession: %v", err)
		}
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := peer.WaitDone(ctx); err != nil {
		t.Fatalf("peer.WaitDone(%s): %v", scenario, err)
	}

	mu.Lock()
	defer mu.Unlock()
	assertACPDriverScenario(t, scenario, drv, sess.(*Session), forkedID, events, steps, approvals)
}

func promptsForScenario(seg replay.Segment) []string {
	var out []string
	for _, st := range seg.Steps {
		if st.Type == replay.StepExpectOutbound && st.FrameMethod() == "session/prompt" {
			out = append(out, "Prompt")
		}
	}
	return out
}

func assertACPDriverScenario(t *testing.T, scenario string, drv *Driver, sess *Session, forkedID string, events []agentproto.SessionEvent, steps []agentsvc.StepEvent, approvals []agentsvc.ApprovalRequest) {
	t.Helper()
	switch scenario {
	case "simple":
		var kinds []string
		for _, ev := range events {
			if ev.Type == "item_completed" && ev.Item != nil {
				kinds = append(kinds, ev.Item.Kind)
			}
		}
		if !slices.Equal(kinds, []string{"thought", "assistant"}) {
			t.Fatalf("simple item kinds = %v, want [thought assistant]", kinds)
		}
	case "multi_turn":
		var completed int
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.Status == "completed" {
				completed++
			}
		}
		if completed != 2 {
			t.Fatalf("expected 2 completed turns, got %d", completed)
		}
	case "tool_call_command_and_file":
		var sawExecFail, sawEditOK bool
		for _, st := range steps {
			if st.ItemID == "tc-exec-1" && st.Kind == agentsvc.StepKindCommand && st.ExitCode != nil && *st.ExitCode == 2 {
				sawExecFail = true
			}
			if st.ItemID == "tc-edit-1" && st.Kind == agentsvc.StepKindFileChange && st.ToolName == "Edit README.md" {
				sawEditOK = true
			}
		}
		if !sawExecFail || !sawEditOK {
			t.Fatalf("missing tool steps: execFail=%v editOK=%v", sawExecFail, sawEditOK)
		}
	case "permission_allow_and_user_input":
		if len(approvals) != 2 || approvals[0].Kind != agentproto.PendingRequestCommandExecution || !approvals[1].IsUserInput {
			t.Fatalf("unexpected permissions captured: %+v", approvals)
		}
	case "elicitation_form":
		if len(approvals) != 1 || approvals[0].ToolName != "Elicitation" || approvals[0].Kind != agentproto.PendingRequestUserInput {
			t.Fatalf("unexpected elicitation approval: %+v", approvals)
		}
	case "plan_and_slash_commands":
		cmds := drv.ListSlashCommands("acp:antigravity")
		if len(cmds) != 2 || cmds[0].Name != "/review" || cmds[1].Name != "/compact" {
			t.Fatalf("cmds = %v", cmds)
		}
		var sawPlan bool
		for _, ev := range events {
			if ev.Type == "item_completed" && ev.Item != nil && ev.Item.Kind == "plan" && ev.Item.Source == "checklist" && strings.Contains(ev.Item.Text, "[x] Inspect files") {
				sawPlan = true
			}
		}
		if !sawPlan {
			t.Fatal("expected checklist plan item")
		}
	case "hot_switch_model_and_config":
		if sess.CurrentModel() != "kimi-k2-thinking" || sess.CurrentEffort() != "high" || sess.CurrentMode() != "yolo" {
			t.Fatalf("unexpected hot-switch state: model=%q effort=%q mode=%q", sess.CurrentModel(), sess.CurrentEffort(), sess.CurrentMode())
		}
	case "session_resume_and_load_fallback":
		if sess.NativeThreadID() != "acp-resume-1" {
			t.Fatalf("expected resumed native ID acp-resume-1, got %q", sess.NativeThreadID())
		}
	case "session_fork_and_dynamic_mcp":
		if forkedID != "acp-fork-2" {
			t.Fatalf("expected forked ID acp-fork-2, got %q", forkedID)
		}
	case "turn_cancel_and_compaction":
		var sawInterrupted bool
		for _, ev := range events {
			if ev.Type == "turn_completed" && ev.Status == "interrupted" {
				sawInterrupted = true
			}
		}
		sess.mu.Lock()
		lastUsed := sess.lastUsedTokens
		sess.mu.Unlock()
		if !sawInterrupted || lastUsed != 0 {
			t.Fatalf("expected interrupted turn and compacted lastUsedTokens=0, got interrupted=%v lastUsed=%d", sawInterrupted, lastUsed)
		}
	}
}
