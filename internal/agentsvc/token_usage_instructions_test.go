//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"strings"
	"testing"
)

func TestBuildTokenUsageStepEventAndContextWindow(t *testing.T) {
	u := &agentproto.TokenUsageSnapshot{TotalTokens: 1200, LastTurnTotalTokens: 400}

	for _, status := range []string{TokenUsageStatusStepStart, TokenUsageStatusStepSync} {
		if _, ok := BuildTokenUsageStepEvent(TokenUsageEmitInput{Status: status, Usage: u, TokensDelta: 400, TurnTotal: 400}); ok {
			t.Fatalf("expected status %q to skip step accounting", status)
		}
	}
	if _, ok := BuildTokenUsageStepEvent(TokenUsageEmitInput{SkipStep: true, Usage: u, TokensDelta: 400}); ok {
		t.Fatal("expected SkipStep=true to skip step accounting")
	}
	if _, ok := BuildTokenUsageStepEvent(TokenUsageEmitInput{Usage: nil, TokensDelta: 400}); ok {
		t.Fatal("expected nil Usage to skip step accounting")
	}
	if _, ok := BuildTokenUsageStepEvent(TokenUsageEmitInput{Status: TokenUsageStatusTurnSummary, Usage: &agentproto.TokenUsageSnapshot{TotalTokens: 5000}}); ok {
		t.Fatal("expected non-empty Status with 0 turn tokens not to fall back to session TotalTokens")
	}

	step, ok := BuildTokenUsageStepEvent(TokenUsageEmitInput{TurnID: "t1", Usage: &agentproto.TokenUsageSnapshot{TotalTokens: 700}})
	if !ok || step.Kind != StepKindTokenUsage || step.TotalTokens != 700 || step.TokensDelta != 0 || step.TurnID != "t1" {
		t.Fatalf("unexpected fallback step: ok=%v step=%+v", ok, step)
	}

	if got := ResolveContextWindowPtr(0, -1, 258400, 1000000); got == nil || *got != 258400 {
		t.Fatalf("ResolveContextWindowPtr = %v, want 258400", got)
	}
	if got := ResolveContextWindowPtr(0, -5); got != nil {
		t.Fatalf("ResolveContextWindowPtr zero candidates = %v, want nil", *got)
	}
	if got := DefaultModelContextWindow(agentproto.EngineAntigravity, "gemini-2.5-pro", ""); got != 1_000_000 {
		t.Fatalf("DefaultModelContextWindow(antigravity, gemini) = %d, want 1000000", got)
	}
	if got := DefaultModelContextWindow(agentproto.EngineClaude, "claude-opus-4-6", "1m"); got != 1_000_000 {
		t.Fatalf("DefaultModelContextWindow(claude, opus 1m) = %d, want 1000000", got)
	}
}

func TestDriverEmitTokenUsageDoesNotDoubleCountSchedulerTurn(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	const sessID = "sess-no-double-count"
	const turnID = "turn-ndc-1"
	svc.beginTurnTracking(sessID, "hi", agentproto.ExecutionProfile{}, false, false)
	svc.setTurnTrackingID(sessID, turnID)

	emitEvent := func(ev agentproto.SessionEvent) {
		svc.handleDriverSessionEvent(sessID, ev)
	}
	emitStep := func(st StepEvent) {
		svc.observeStep(context.Background(), sessID, st)
	}

	// Mid-turn StepFinal watermark at 600 tokens.
	EmitTokenUsage(emitEvent, emitStep, TokenUsageEmitInput{
		SessionID: sessID,
		NativeID:  "thr-1",
		TurnID:    turnID,
		Status:    TokenUsageStatusStepFinal,
		Usage: &agentproto.TokenUsageSnapshot{
			TotalTokens:         600,
			LastTurnTotalTokens: 600,
		},
		TurnTotal: 600,
	})
	// Repeated identical StepFinal watermark must be idempotent.
	EmitTokenUsage(emitEvent, emitStep, TokenUsageEmitInput{
		SessionID: sessID,
		NativeID:  "thr-1",
		TurnID:    turnID,
		Status:    TokenUsageStatusStepFinal,
		Usage: &agentproto.TokenUsageSnapshot{
			TotalTokens:         600,
			LastTurnTotalTokens: 600,
		},
		TurnTotal: 600,
	})
	// End-of-turn summary watermark reaches 1500 total turn tokens (never 600+1500 or 2x).
	EmitTokenUsage(emitEvent, emitStep, TokenUsageEmitInput{
		SessionID: sessID,
		NativeID:  "thr-1",
		TurnID:    turnID,
		Status:    TokenUsageStatusTurnSummary,
		Usage: &agentproto.TokenUsageSnapshot{
			TotalTokens:         1500,
			LastTurnTotalTokens: 1500,
		},
		TurnTotal: 1500,
	})

	svc.sched.schedMu.Lock()
	used := svc.sched.turnTrackBySess[sessID].tokensUsed
	svc.sched.schedMu.Unlock()
	if used != 1500 {
		t.Fatalf("tr.tokensUsed = %d, want exact watermark 1500 without double-counting", used)
	}
}

func TestPrependUniqueInstructionBlocksAndSessionBaseInstructions(t *testing.T) {
	blkA := "Paragraph A1\n\nParagraph A2"
	blkB := "Paragraph B"
	if got := PrependUniqueInstructionBlocks(blkB, blkA); got != blkA+"\n\n"+blkB {
		t.Fatalf("unexpected join: %q", got)
	}
	// Repeating blkA in prefix when existing already starts/contains/ends with blkA must dedup cleanly.
	alreadyMid := "Header\n\n" + blkA + "\n\nTail"
	if got := PrependUniqueInstructionBlocks(alreadyMid, blkA, blkB, blkB); got != blkB+"\n\n"+alreadyMid {
		t.Fatalf("dedup failed: %q", got)
	}

	sess := agentproto.Session{
		ID: "s-inst-1",
		AttachedWorkspace: &agentproto.AttachedWorkspaceState{
			Attachment: &kongproto.WorkspaceAttachment{
				HostOS: "darwin",
			},
		},
	}
	var nilSvc *Service
	attOnly := nilSvc.SessionBaseInstructions(sess, agentproto.Project{RootPath: "/tmp/main"})
	if !strings.Contains(attOnly, "workspace_exec") || !strings.Contains(attOnly, "Remote Attached Workspace Environment:") {
		t.Fatalf("nil-safe SessionBaseInstructions missed attached workspace guidance: %q", attOnly)
	}

	svc, err := New(Options{
		StateDir:            t.TempDir(),
		CreationModeEnabled: func() bool { return true },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	sess.Lineage.Role = agentproto.SessionRoleCreation
	proj := agentproto.Project{
		Meta:     map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation},
		RootPath: "/tmp/repo",
	}
	first := svc.ComposeSessionDeveloperInstructions(sess, proj, "Profile extra")
	second := svc.ComposeSessionDeveloperInstructions(sess, proj, first)
	if first != second {
		t.Fatalf("ComposeSessionDeveloperInstructions was not idempotent:\nfirst:\n%s\nsecond:\n%s", first, second)
	}
	if strings.Count(second, "You are Kong's Creation Mode engineering agent") != 1 || strings.Count(second, "workspace_exec") != 1 {
		t.Fatalf("expected creation + attached instructions included exactly once:\n%s", second)
	}
}
