package chat

import (
	"testing"

	"kong/internal/agentproto"
)

func TestAgentRestartContinueSubmitRequestUsesEffectiveSelection(t *testing.T) {
	pending := agentproto.ExecutionProfile{
		Driver:             agentproto.DriverClaude,
		ProviderInstanceID: "claude:default",
		Model:              "claude-new",
		Effort:             "high",
		ServiceTier:        "fast",
	}
	sess := agentproto.Session{
		ID:          "sess-1",
		Status:      "interrupted",
		RuntimeMode: "read-only",
		UserSelection: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverCodex,
			ProviderInstanceID: "codex:default",
			Model:              "gpt-old",
			Effort:             "low",
		},
		PendingSelection: &pending,
	}

	req := agentRestartContinueSubmitRequest(sess, "Continue")
	if req.SessionID != sess.ID || req.Prompt != "Continue" || !req.PreserveDraft {
		t.Fatalf("unexpected continuation request: %+v", req)
	}
	if req.Engine != agentproto.EngineClaude || req.Model != "claude-new" ||
		req.Effort != "high" || req.ServiceTier != "fast" {
		t.Fatalf("restart continuation did not use the newest selection: %+v", req)
	}
	if req.SandboxMode != "read-only" {
		t.Fatalf("restart continuation sandbox = %q, want read-only", req.SandboxMode)
	}
}
