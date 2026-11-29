//go:build !ios && !android

package claude

import (
	"context"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/replay"
	"github.com/kilingzhang/claude-sdk-go/transport"
	"kong/internal/agentsvc"
)

type replayRecordedPerm struct {
	toolName string
	behavior string
}

type replayHarnessResult struct {
	events            []agentproto.SessionEvent
	steps             []agentsvc.StepEvent
	approvalRequests  []agentsvc.ApprovalRequest
	approvalResponses []replayRecordedPerm
	completedTurns    int
	forkedIDs         []string
	interruptsSeen    int
	emittedInbound    int
	resultFrames      int
}

func segmentRuntimeMode(seg *replay.Segment, meta replay.Metadata) string {
	switch replay.SegmentPermissionMode(seg, meta) {
	case "plan":
		return agentproto.RuntimeModeReadOnly
	case "acceptEdits":
		return agentproto.RuntimeModeWorkspaceWrite
	case "auto":
		return agentproto.RuntimeModeAuto
	default:
		return agentproto.RuntimeModeFullAccess
	}
}

func runClaudeReplayScenario(t *testing.T, fixturePath string) replayHarnessResult {
	t.Helper()
	tr, err := replay.LoadTranscript(fixturePath)
	if err != nil {
		t.Fatalf("load replay transcript %s: %v", fixturePath, err)
	}
	plan := replay.BuildPlan(tr)

	var (
		mu              sync.Mutex
		res             replayHarnessResult
		nextFactory     transport.ProcessFactory
		turnDoneCh      = make(chan agentproto.SessionEvent, 64)
		expectedPerms   = replay.CollectExpectedPermBehaviors(tr)
		permCursor      int
		permMismatchErr error
	)

	factory := func(ctx context.Context, spec transport.LaunchSpec) (transport.ProcessPipes, error) {
		mu.Lock()
		fn := nextFactory
		nextFactory = nil
		mu.Unlock()
		if fn == nil {
			t.Fatalf("unexpected extra process spawn in %s", tr.Scenario)
		}
		return fn(ctx, spec)
	}

	drv := NewDriver(Options{
		ExecutablePath:   "/usr/local/bin/claude",
		DefaultConfigDir: t.TempDir(),
		BaseEnv:          []string{"PATH=/usr/bin:/bin"},
		ProcessFactory:   factory,
		BootTimeout:      5 * time.Second,
		InterruptGrace:   2 * time.Second,
		IdleTimeout:      5 * time.Minute,
	})
	defer drv.Close()

	workDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var curSess *Session
	closeCurrentSession := func() {
		if curSess != nil {
			_ = curSess.Close()
			curSess = nil
		}
	}
	defer closeCurrentSession()

	for stepIdx, st := range plan.Steps {
		switch st.Kind {
		case "fork":
			if curSess == nil {
				t.Fatalf("%s step %d: fork without active session", tr.Scenario, stepIdx)
			}
			mu.Lock()
			nextFactory = replay.NewForkPeerFactory(st.Fork.ForkedSessionID)
			mu.Unlock()
			forked, err := curSess.ForkSession(ctx, agentsvc.ProviderForkOptions{
				SourceNativeThreadID: st.Fork.SourceSessionID,
				LastTurnID:           st.Fork.UpToMessageID,
				Cwd:                  workDir,
			})
			if err != nil {
				t.Fatalf("%s step %d: ForkSession failed: %v", tr.Scenario, stepIdx, err)
			}
			if forked != st.Fork.ForkedSessionID {
				t.Fatalf("%s step %d: ForkSession ID = %q, want %q", tr.Scenario, stepIdx, forked, st.Fork.ForkedSessionID)
			}
			mu.Lock()
			res.forkedIDs = append(res.forkedIDs, forked)
			mu.Unlock()

		case "segment":
			closeCurrentSession()
			peer := replay.NewSegmentPeer(st.Segment, tr.Metadata.NativeSessionID)
			mu.Lock()
			nextFactory = peer.ProcessFactory()
			mu.Unlock()

			sess, err := drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
				SessionID:          "replay-" + tr.Scenario,
				ProviderInstanceID: "claude:default",
				Cwd:                workDir,
				Profile:            agentproto.ExecutionProfile{Model: tr.Metadata.Model},
				RuntimeMode:        segmentRuntimeMode(st.Segment, tr.Metadata),
				OnEvent: func(ev agentproto.SessionEvent) {
					mu.Lock()
					res.events = append(res.events, ev)
					if ev.Type == "turn_completed" {
						res.completedTurns++
					}
					mu.Unlock()
					if ev.Type == "turn_completed" {
						select {
						case turnDoneCh <- ev:
						default:
						}
					}
				},
				OnStep: func(st agentsvc.StepEvent) {
					mu.Lock()
					res.steps = append(res.steps, st)
					mu.Unlock()
				},
				OnApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
					mu.Lock()
					res.approvalRequests = append(res.approvalRequests, req)
					action := "accept"
					if permCursor < len(expectedPerms) {
						if expectedPerms[permCursor] == "deny" {
							action = "decline"
						}
						permCursor++
					}
					mu.Unlock()
					return agentproto.RequestDecision{Action: action}, nil
				},
			})
			if err != nil {
				t.Fatalf("%s step %d: OpenSession failed: %v", tr.Scenario, stepIdx, err)
			}
			curSess = sess.(*Session)
			executeReplaySegment(t, ctx, tr, st.Segment, peer, curSess, turnDoneCh)

			stats := peer.Stats()
			if stats.MismatchErr != nil && permMismatchErr == nil {
				permMismatchErr = stats.MismatchErr
			}
			mu.Lock()
			res.emittedInbound += stats.EmittedInbound
			res.resultFrames += stats.ResultFrames
			res.interruptsSeen += stats.InterruptsSeen
			for _, a := range stats.ApprovalResponses {
				res.approvalResponses = append(res.approvalResponses, replayRecordedPerm{
					toolName: a.ToolName,
					behavior: strings.ToLower(a.Behavior),
				})
			}
			mu.Unlock()
		}
	}

	if permMismatchErr != nil {
		t.Fatalf("%s: %v", tr.Scenario, permMismatchErr)
	}
	return res
}

func executeReplaySegment(
	t *testing.T,
	ctx context.Context,
	tr replay.Transcript,
	seg *replay.Segment,
	peer *replay.Peer,
	sess *Session,
	turnDoneCh chan agentproto.SessionEvent,
) {
	t.Helper()
	actions := replay.SegmentActions(seg)
	for idx, act := range actions {
		var turnID string
		if act.IsSteer {
			steeredTurnID, steered, err := sess.SteerTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: act.Offer.PromptText})
			if err != nil {
				t.Fatalf("%s: SteerTurn #%d failed: %v", tr.Scenario, idx+1, err)
			}
			if !steered && steeredTurnID == "" {
				t.Fatalf("%s: SteerTurn #%d returned empty turnID and steered=false", tr.Scenario, idx+1)
			}
			turnID = steeredTurnID
		} else {
			var err error
			turnID, err = sess.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: act.Offer.PromptText})
			if err != nil {
				t.Fatalf("%s: StartTurn #%d failed: %v", tr.Scenario, idx+1, err)
			}
		}

		if act.HasInterrupt {
			select {
			case <-peer.ReadyToInterrupt():
			case <-ctx.Done():
				t.Fatalf("%s: timed out waiting for interrupt trigger on prompt #%d", tr.Scenario, idx+1)
			}
			if err := sess.InterruptTurn(ctx, turnID); err != nil {
				t.Fatalf("%s: InterruptTurn failed: %v", tr.Scenario, idx+1)
			}
		}

		if idx+1 < len(actions) && actions[idx+1].IsSteer {
			if err := peer.WaitPromptBoundary(ctx); err != nil {
				t.Fatalf("%s: WaitPromptBoundary before steer #%d: %v", tr.Scenario, idx+2, err)
			}
			continue
		}

		expectedCompletions := act.ResultCount
		if act.IsSteer && expectedCompletions == 0 {
			expectedCompletions = 1
		}
		for c := 0; c < expectedCompletions; c++ {
			select {
			case <-turnDoneCh:
			case <-time.After(5 * time.Second):
				if isTurnWaitTimeoutIgnorable(act.IsSteer, c) {
					return
				}
				t.Fatalf("%s: timed out waiting for turn_completed (%d/%d) on prompt #%d", tr.Scenario, c+1, expectedCompletions, idx+1)
			case <-ctx.Done():
				t.Fatalf("%s: context cancelled waiting for turn_completed on prompt #%d", tr.Scenario, idx+1)
			}
		}
	}

	_ = peer.WaitDrained(ctx)
}

func isTurnWaitTimeoutIgnorable(isSteer bool, c int) bool {
	return isSteer || c > 0
}

func listAllClaudeReplayFixtures(t *testing.T) []string {
	t.Helper()
	pattern := filepath.Join("..", "..", "..", "third_party", "claude-sdk-go", "claude", "testdata", "replay", "*", "claude_transcript.ndjson")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatalf("glob replay fixtures: %v", err)
	}
	if len(matches) < 40 {
		t.Fatalf("expected >=40 Claude replay fixtures under third_party/claude-sdk-go/claude/testdata/replay, got %d", len(matches))
	}
	return matches
}
