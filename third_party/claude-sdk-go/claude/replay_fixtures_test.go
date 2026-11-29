package claude

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/replay"
	"github.com/kilingzhang/claude-sdk-go/transport"
)

func TestClaudeSDKReplayAllFixtures(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("testdata", "replay", "*", "claude_transcript.ndjson"))
	if err != nil {
		t.Fatalf("glob fixtures: %v", err)
	}
	sort.Strings(paths)
	if len(paths) < 40 {
		t.Fatalf("expected at least 40 replay fixtures, found %d", len(paths))
	}

	for _, path := range paths {
		scenario := filepath.Base(filepath.Dir(path))
		t.Run(scenario, func(t *testing.T) {
			runReplayTranscript(t, path)
		})
	}
}

func runReplayTranscript(t *testing.T, path string) {
	t.Helper()
	tr, err := replay.LoadTranscript(path)
	if err != nil {
		t.Fatalf("LoadTranscript(%s): %v", path, err)
	}
	plan := replay.BuildPlan(tr)
	if len(plan.Steps) == 0 {
		t.Fatalf("replay plan has 0 steps in %s", path)
	}

	expectedPerms := replay.CollectExpectedPermBehaviors(tr)
	var permMu sync.Mutex
	permIdx := 0

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	for stepIdx, step := range plan.Steps {
		switch step.Kind {
		case "fork":
			spec := transport.LaunchSpec{
				ExecutablePath: "claude-replay",
				Args:           []string{"--fork-session", "--resume", step.Fork.SourceSessionID},
			}
			forkedID, fErr := ForkSessionWithSpec(ctx, spec, SpecSessionOptions{
				StartTimeout:   5 * time.Second,
				ProcessFactory: replay.NewForkPeerFactory(step.Fork.ForkedSessionID),
			})
			if fErr != nil {
				t.Fatalf("step %d fork failed: %v", stepIdx, fErr)
			}
			if step.Fork.ForkedSessionID != "" && forkedID != step.Fork.ForkedSessionID {
				t.Fatalf("step %d forked session id = %q, want %q", stepIdx, forkedID, step.Fork.ForkedSessionID)
			}

		case "segment":
			seg := step.Segment
			peer := replay.NewSegmentPeer(seg, tr.Metadata.NativeSessionID)

			expectedInbound := 0
			for _, e := range seg.Entries {
				if e.Type == "emit_inbound" && replay.FrameType(e.Frame) != "subagent.found" {
					expectedInbound++
				}
			}

			var evMu sync.Mutex
			var onEvents []protocol.Event
			var unknownEvents []string

			spec := transport.LaunchSpec{
				ExecutablePath: "claude-replay",
				Args:           []string{"--output-format", "stream-json"},
			}
			permMode := replay.SegmentPermissionMode(seg, tr.Metadata)
			if permMode != "" {
				spec.Args = append(spec.Args, "--permission-mode", permMode)
			}

			sess, sErr := StartSessionWithSpec(ctx, SpecSessionOptions{
				Spec:           spec,
				SessionID:      replay.SegmentSessionID(seg, tr.Metadata.NativeSessionID),
				ControlTimeout: 5 * time.Second,
				StartTimeout:   5 * time.Second,
				ProcessFactory: peer.ProcessFactory(),
				Handlers: Handlers{
					OnEvent: func(ev protocol.Event) {
						evMu.Lock()
						onEvents = append(onEvents, ev)
						switch ev.(type) {
						case protocol.UnknownFrameEvent, protocol.UnknownSystemEvent:
							unknownEvents = append(unknownEvents, ev.EventType())
						}
						evMu.Unlock()
					},
					OnCanUseTool: func(_ context.Context, req protocol.CanUseToolRequest) map[string]any {
						permMu.Lock()
						action := "accept"
						if permIdx < len(expectedPerms) && expectedPerms[permIdx] == "deny" {
							action = "deny"
						}
						permIdx++
						permMu.Unlock()

						var in map[string]any
						_ = json.Unmarshal(req.Input, &in)
						return protocol.BuildPermissionResponse(
							req.ToolName,
							req.ToolUseID,
							in,
							req.EffectiveSuggestions(),
							protocol.PermissionDecision{Action: action},
						)
					},
				},
			})
			if sErr != nil {
				t.Fatalf("step %d StartSessionWithSpec failed: %v", stepIdx, sErr)
			}

			sub := sess.Subscribe(4096)
			actions := replay.SegmentActions(seg)
			for actIdx, act := range actions {
				if wErr := peer.WaitPromptBoundary(ctx); wErr != nil {
					_ = sess.Close()
					t.Fatalf("step %d act %d WaitPromptBoundary: %v", stepIdx, actIdx, wErr)
				}
				priority := ""
				if act.IsSteer {
					priority = "next"
				}
				if sendErr := sess.SendUserMessage(protocol.GenerateUUIDv4(), "", priority, act.Offer.PromptText); sendErr != nil {
					_ = sess.Close()
					t.Fatalf("step %d act %d SendUserMessage: %v", stepIdx, actIdx, sendErr)
				}
				if act.HasInterrupt {
					select {
					case <-peer.ReadyToInterrupt():
					case <-ctx.Done():
						_ = sess.Close()
						t.Fatalf("step %d act %d ReadyToInterrupt timeout: %v", stepIdx, actIdx, ctx.Err())
					}
					if intErr := sess.Interrupt(ctx); intErr != nil {
						_ = sess.Close()
						t.Fatalf("step %d act %d Interrupt: %v", stepIdx, actIdx, intErr)
					}
				}
			}

			if dErr := peer.WaitDrained(ctx); dErr != nil {
				_ = sess.Close()
				t.Fatalf("step %d WaitDrained: %v", stepIdx, dErr)
			}

			waitDeadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(waitDeadline) {
				evMu.Lock()
				gotCount := len(onEvents)
				evMu.Unlock()
				if gotCount >= expectedInbound {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}

			_ = sess.Close()

			var subEvents []protocol.Event
			drainDeadline := time.After(2 * time.Second)
		drainLoop:
			for {
				select {
				case ev, ok := <-sub.Events():
					if !ok {
						break drainLoop
					}
					subEvents = append(subEvents, ev)
				case <-drainDeadline:
					t.Fatalf("step %d timed out waiting for subscriber channel close", stepIdx)
				}
			}
			sub.Close()

			stats := peer.Stats()
			if stats.MismatchErr != nil {
				t.Fatalf("step %d replay peer mismatch: %v", stepIdx, stats.MismatchErr)
			}
			evMu.Lock()
			gotOnCount := len(onEvents)
			gotUnknown := append([]string(nil), unknownEvents...)
			evMu.Unlock()
			if len(gotUnknown) > 0 {
				t.Fatalf("step %d decoded unknown frame/system event types: %v", stepIdx, gotUnknown)
			}
			if gotOnCount != expectedInbound {
				t.Fatalf("step %d OnEvent count = %d, want %d", stepIdx, gotOnCount, expectedInbound)
			}
			if len(subEvents) != expectedInbound {
				t.Fatalf("step %d Subscribe count = %d, want %d", stepIdx, len(subEvents), expectedInbound)
			}
		}
	}
}
