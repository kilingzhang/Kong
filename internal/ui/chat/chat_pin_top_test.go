package chat

import (
	"math"
	"slices"
	"testing"
)

func TestPinnedMessageGivesWayToANewerPromptedTurn(t *testing.T) {
	user := func(key string) AgentTurnSegment {
		return AgentTurnSegment{UserItem: &AgentRenderItem{ID: key, Kind: "user"}}
	}
	answer := AgentTurnSegment{AnswerItem: &AgentRenderItem{ID: "a", Kind: "assistant"}}
	mine := [][]AgentTurnSegment{{user("u1"), answer}, {user("u2"), answer}}
	routineAfter := slices.Concat(mine, [][]AgentTurnSegment{{user("goal step"), answer}})
	for _, c := range []struct {
		name  string
		turns [][]AgentTurnSegment
		key   string
		want  bool
	}{
		{"the pinned message starts the latest turn", mine, "u2", false},
		{"a goal's next step started a turn after the pinned message", routineAfter, "u2", true},
		{"a reply with no new prompt keeps the pin", slices.Concat(mine, [][]AgentTurnSegment{{answer}}), "u2", false},
		{"a message still in the outbox keeps the pin", routineAfter, "outbox-u3", false},
		{"no pin", routineAfter, "", false},
	} {
		if got := pinnedMessageIsOld(c.turns, c.key); got != c.want {
			t.Errorf("%s: old = %v, want %v", c.name, got, c.want)
		}
	}

	following := &PaneView{}
	following.ScrollAnchor.PinnedTopStageKey = "u2"
	following.ScrollAnchor.PinnedTopFollow = true
	releaseOldPinTop(following)
	if following.ScrollAnchor.PinnedTopStageKey != "" || !following.Creating.PinnedBottom || following.Scroll.Y != math.MaxFloat32 {
		t.Fatalf("a pane following the pin should follow the bottom, got key=%q bottom=%v y=%v",
			following.ScrollAnchor.PinnedTopStageKey, following.Creating.PinnedBottom, following.Scroll.Y)
	}
	scrolledAway := &PaneView{}
	scrolledAway.ScrollAnchor.PinnedTopStageKey = "u2"
	scrolledAway.Scroll.Y = 120
	releaseOldPinTop(scrolledAway)
	if scrolledAway.ScrollAnchor.PinnedTopStageKey != "" || scrolledAway.Creating.PinnedBottom || scrolledAway.Scroll.Y != 120 {
		t.Fatalf("a pane the user scrolled should stay put, got bottom=%v y=%v", scrolledAway.Creating.PinnedBottom, scrolledAway.Scroll.Y)
	}
}
