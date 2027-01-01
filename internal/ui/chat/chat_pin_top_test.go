package chat

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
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
		if got := heldIsOld(c.turns, c.key); got != c.want {
			t.Errorf("%s: old = %v, want %v", c.name, got, c.want)
		}
	}
}

// A message that was just sent goes to the top of the chat, and stands still
// there while the answer grows below it.
func TestSentMessageStandsAtTheTop(t *testing.T) {
	a := newChatWindow(t, 900, 700, ui.TesterOptions{}, longChat(6)...)
	a.works("t07")
	a.says(askedIn("t07", "The next question"))
	a.ctrl.armChatPanePinTop(a.blk.ID, chatWindowSession, "u-t07")
	a.settles()
	stands := a.top("The next question")
	if stands < 8 || stands > 48 {
		t.Fatalf("the message stands %v below the top", stands)
	}
	answer := answeredIn("t07", "First words.")
	answer.Completed, answer.Status = false, "running"
	a.says(answer)
	for range 30 {
		answer.Text += " More and more words of the answer come in."
		a.sv.ContentSeq++
		a.frames(4)
		if now := a.top("The next question"); now < stands-1 || now > stands+1 {
			t.Fatalf("the message moved from %v to %v as the answer grew", stands, now)
		}
	}
	// A turn that nobody wrote a message for, such as the next step of a goal,
	// takes its place.
	answer.Completed, answer.Status = true, "completed"
	a.works("t08")
	step := askedIn("t08", "The goal's next step")
	a.says(step, answeredIn("t08", "It goes on."))
	a.settles()
	if a.pv.Reading.Held == "u-t07" {
		t.Fatal("the message is still held, though a newer turn began")
	}
	if !a.HasText("It goes on.") {
		t.Fatalf("the pane does not follow the newest work; texts=%v", a.Texts())
	}
}

// A pane that the user scrolled away from stays where it is when the message it
// held gets old.
func TestScrolledPaneStaysAsAHeldMessageGetsOld(t *testing.T) {
	a := newChatWindow(t, 900, 700, ui.TesterOptions{}, longChat(6)...)
	a.works("t07")
	a.says(askedIn("t07", "The next question"), answeredIn("t07", "Some words."))
	a.ctrl.armChatPanePinTop(a.blk.ID, chatWindowSession, "u-t07")
	a.settles()
	a.Scroll(ui.Point{X: 450, Y: 300}, 0, -900)
	a.settles()
	was := a.top("Answer 6, paragraph 4.")
	a.works("t08")
	a.says(askedIn("t08", "The goal's next step"), answeredIn("t08", "It goes on."))
	a.settles()
	if now := a.top("Answer 6, paragraph 4."); now < was-1 || now > was+1 {
		t.Fatalf("what is read went from %v to %v under the reader", was, now)
	}
}
