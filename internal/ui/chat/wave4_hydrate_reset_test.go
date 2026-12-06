package chat

import (
	"testing"

	"kong/internal/agentproto"
)

func TestHydratePreservesSessionAndTurnErrorResetAt(t *testing.T) {
	a, _, _ := newHistoryTestController(t)
	const sid = "sess-rl-hydrate"
	resetAt := "2026-12-06T12:15:00Z"

	// 1. Session-level LastErrorResetAt must survive cold hydrate.
	a.ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: agentproto.Session{
			ID:        sid,
			ProjectID: "proj-1",
			Status:    "error",
			SessionErrorState: agentproto.SessionErrorState{
				LastError:          "Claude API rate limit reached.",
				LastErrorClass:     "usage_limit",
				LastErrorResetAt:   resetAt,
				LastErrorActionURL: "https://example.invalid/quota",
			},
		},
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:       "turn-1",
				Status:       "failed",
				ErrorMessage: "Claude API rate limit reached.",
			},
		},
	})

	sv := a.State.Sessions[sid]
	if sv == nil || sv.TurnErrorResetAt != resetAt || sv.TurnErrorActionURL != "https://example.invalid/quota" {
		t.Fatalf("cold hydrate wiped resetAt: got resetAt=%q url=%q", sv.TurnErrorResetAt, sv.TurnErrorActionURL)
	}

	// 2. Fallback to latest failed turn ErrorResetAt if Session.LastErrorResetAt is empty.
	sv.ClearTurnError()
	turnResetAt := "2026-12-06T12:25:00Z"
	a.ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: agentproto.Session{
			ID:        sid,
			ProjectID: "proj-1",
			Status:    "error",
			SessionErrorState: agentproto.SessionErrorState{
				LastError: "429 rate limit",
			},
		},
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:       "turn-2",
				Status:       "failed",
				ErrorMessage: "429 rate limit",
				ErrorResetAt: turnResetAt,
			},
		},
	})
	if sv.TurnErrorResetAt != turnResetAt {
		t.Fatalf("expected fallback to Turn.ErrorResetAt %q, got %q", turnResetAt, sv.TurnErrorResetAt)
	}
}
