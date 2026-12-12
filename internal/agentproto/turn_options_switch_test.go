package agentproto

import "testing"

func TestTurnOptionsPreserveForceSelectionSwitch(t *testing.T) {
	start := StartTurnOptions{
		SessionID:            "sess-1",
		Prompt:               "Continue",
		Engine:               EngineCodex,
		Model:                "gpt-b",
		SkipTranslation:      true,
		ForceSelectionSwitch: true,
	}
	turn := start.ToTurnOptions()
	if !turn.ForceSelectionSwitch {
		t.Fatal("StartTurnOptions.ToTurnOptions dropped ForceSelectionSwitch")
	}
	back := turn.ToStartTurnOptions("sess-1", "Continue")
	if !back.ForceSelectionSwitch {
		t.Fatal("TurnOptions.ToStartTurnOptions dropped ForceSelectionSwitch")
	}
	if back.Engine != start.Engine || back.Model != start.Model || !back.SkipTranslation {
		t.Fatalf("round trip changed the turn options: %+v", back)
	}
}
