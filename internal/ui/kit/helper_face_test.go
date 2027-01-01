package kit

import (
	"fmt"
	"testing"

	"kong/internal/agentproto"
)

func TestAHelperLooksTheSameEverywhere(t *testing.T) {
	sub := &agentproto.Session{
		ID: "@host:mac/sess-1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: "p"},
		ProviderSubagent: &agentproto.ProviderSubagentMeta{SubagentID: "codex:th-1"},
	}
	for name, got := range map[string]string{
		"by its session":        HelperSeed(sub),
		"by its ID":             SubagentSeed(agentproto.SubagentStateMeta{SubagentID: "codex:th-1"}),
		"by its thread alone":   SubagentSeed(agentproto.SubagentStateMeta{ThreadID: "th-1", SessionID: "sess-1"}),
		"by an ID of no engine": SubagentSeed(agentproto.SubagentStateMeta{SubagentID: "th-1"}),
	} {
		if got != "th-1" {
			t.Errorf("%s it is %q", name, got)
		}
	}
	if here, there := HelperSeed(&agentproto.Session{ID: "sess-2"}), HelperSeed(&agentproto.Session{ID: "@host:mac/sess-2"}); here != there {
		t.Errorf("on its own computer it is %q, on another one %q", here, there)
	}
	if got := SubagentSeed(agentproto.SubagentStateMeta{SessionID: "@host:mac/sess-3"}); got != "sess-3" {
		t.Errorf("known by its session alone it is %q", got)
	}
}

func TestHelpersLookDifferent(t *testing.T) {
	looks := map[agentproto.BotAvatar]int{}
	shapes := map[string]int{}
	const n = 1200
	for i := range n {
		look := HelperLook(fmt.Sprintf("019a-%04d", i))
		if look.Color == "red" {
			t.Fatal("a helper wears red, which says that something failed")
		}
		looks[look]++
		shapes[look.Shape]++
	}
	if all := len(agentproto.BotAvatarShapes) * (len(agentproto.BotAvatarColors) - 1); len(looks) < all {
		t.Errorf("only %d of %d looks come up", len(looks), all)
	}
	for shape, times := range shapes {
		if times > 2*n/len(agentproto.BotAvatarShapes) {
			t.Errorf("%s comes up %d times of %d", shape, times, n)
		}
	}
}
