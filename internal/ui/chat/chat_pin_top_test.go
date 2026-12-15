package chat

import (
	"math"
	"slices"
	"testing"

	"kong/internal/agentproto"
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

func TestReturningPaneKeepsThePinnedMessage(t *testing.T) {
	pv := &PaneView{}
	pv.ScrollAnchor.PinnedTopStageKey = "u2"
	pv.ScrollAnchor.PinnedTopFollow = true
	pv.Scroll.Y = 300
	sv := &SessionView{}
	ApplyAgentPaneDraftToSession(sv, pv)
	if sv.SavedPane.SavedPinnedTopKey != "u2" {
		t.Fatalf("saved pin = %q, want u2", sv.SavedPane.SavedPinnedTopKey)
	}
	back := &PaneView{}
	restoreAgentPaneDraftFromSession(back, sv)
	if back.ScrollAnchor.RestoredPinKey != "u2" || back.Scroll.Y != 300 {
		t.Fatalf("restored pin = %q y=%v", back.ScrollAnchor.RestoredPinKey, back.Scroll.Y)
	}

	user := func(key string) AgentTurnSegment {
		return AgentTurnSegment{UserItem: &AgentRenderItem{ID: key, Kind: "user"}}
	}
	same := [][]AgentTurnSegment{{user("u1")}, {user("u2")}}
	settlePinForTurns(back, nil, agentproto.Session{}, same)
	if back.Creating.PinnedBottom || back.Scroll.Y != 300 || back.ScrollAnchor.RestoredPinKey != "" {
		t.Fatalf("nothing new arrived, so the pane should open where it was: bottom=%v y=%v", back.Creating.PinnedBottom, back.Scroll.Y)
	}
	restoreAgentPaneDraftFromSession(back, sv)
	settlePinForTurns(back, nil, agentproto.Session{}, append(same, []AgentTurnSegment{user("goal step")}))
	if !back.Creating.PinnedBottom || back.Scroll.Y != math.MaxFloat32 {
		t.Fatalf("a report that arrived while away should open at the bottom: bottom=%v y=%v", back.Creating.PinnedBottom, back.Scroll.Y)
	}

	pv.ScrollAnchor.PinnedTopFollow = false
	ApplyAgentPaneDraftToSession(sv, pv)
	if sv.SavedPane.SavedPinnedTopKey != "" {
		t.Fatalf("a pane scrolled away from its pin saved %q", sv.SavedPane.SavedPinnedTopKey)
	}
}
