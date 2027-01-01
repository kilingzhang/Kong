package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"math"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// mostDrawn is far more than any of these views shows at once, and far less
// than there is.
const mostDrawn = 150

func (c *longChats) fill(t *testing.T, id string, turns ...agentproto.HydrateTurn) {
	t.Helper()
	sess, ok := c.a.chatCtrl().AgentFindSession(id)
	if !ok {
		t.Fatal("no session")
	}
	c.a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{Session: sess, LastSeq: 50, Turns: turns})
}

// textsWith counts the texts that are part of the window and contain part.
func (c *longChats) textsWith(part string) int {
	n := 0
	for _, s := range c.tt.Texts() {
		if strings.Contains(s, part) {
			n++
		}
	}
	return n
}

// manySteps is the work of one long answer: thinking and commands, with or
// without notes in between.
func manySteps(n int, notes bool) []agentproto.TurnItem {
	items := []agentproto.TurnItem{{ID: "q", Kind: "user", Text: "Go", Status: "completed"}}
	for i := range n {
		if notes && i%5 == 0 {
			items = append(items, agentproto.TurnItem{ID: fmt.Sprintf("m%d", i), Kind: "assistant", Phase: "commentary", Text: fmt.Sprintf("Note %d about the work", i), Status: "completed"})
		}
		items = append(items, agentproto.TurnItem{ID: fmt.Sprintf("th%d", i), Kind: "reasoning", Text: fmt.Sprintf("Thinking about %d", i), Status: "completed"})
		items = append(items, agentproto.TurnItem{ID: fmt.Sprintf("c%d", i), Kind: "command", Command: fmt.Sprintf("make step%d", i), Status: "completed"})
	}
	return append(items, agentproto.TurnItem{ID: "a", Kind: "assistant", Phase: "final_answer", Text: "Reply end", Status: "completed"})
}

// Opening the work of a long answer draws the steps in view, not all of them.
func TestOpeningManyStepsDrawsOnlyWhatIsInView(t *testing.T) {
	for _, notes := range []bool{false, true} {
		c := newLongChats(t)
		c.fill(t, c.short, agentproto.HydrateTurn{TurnID: "big", Status: "completed", Items: manySteps(600, notes)})
		c.show(c.short)
		c.settle()
		closed := len(c.tt.Texts())
		opened := false
		for _, s := range c.tt.Texts() {
			if strings.HasPrefix(s, "Worked") || strings.HasPrefix(s, "Ran ") {
				if err := c.tt.Click(s); err != nil {
					t.Fatal(err)
				}
				opened = true
				break
			}
		}
		if !opened {
			t.Fatalf("notes %v: nothing to open in %q", notes, c.tt.Texts())
		}
		for when := range 2 {
			if n := len(c.tt.Texts()); n <= closed || n > closed+mostDrawn {
				t.Errorf("notes %v, look %d: %d texts drawn, %d before opening", notes, when, n, closed)
			}
			c.settle()
		}
	}
}

// An older page draws what is around the view, and what the reader sees stays.
func TestAnOlderPageLeavesTheViewInPlace(t *testing.T) {
	c := newLongChats(t)
	c.show(c.many)
	c.settle()
	c.a.chatCtrl().State.Sessions[c.many].Truncated = true
	vp := messagesAt(c.pane())
	for range 6 {
		c.tt.Scroll(ui.Point{X: vp.X + vp.W/2, Y: vp.Y + vp.H/2}, 0, -90)
		c.tt.Frame()
	}
	c.settle()
	places := func() map[string]float32 {
		out := map[string]float32{}
		for i := range 200 {
			text := fmt.Sprintf("Reply m%03d says that all is well.", i)
			if r, ok := c.tt.Find(text); ok && r.Y > vp.Y && r.Y < vp.Y+vp.H {
				out[text] = r.Y
			}
		}
		return out
	}
	before := places()
	if len(before) == 0 {
		t.Fatal("no reply in view")
	}
	for page := range 3 {
		var turns []agentproto.HydrateTurn
		for i := range 40 {
			id := fmt.Sprintf("old%d-%d", page, i)
			turns = append(turns, agentproto.HydrateTurn{TurnID: id, Status: "completed", Items: []agentproto.TurnItem{
				{ID: id + "q", Kind: "user", Text: "Old question", Status: "completed"},
				{ID: id + "a", Kind: "assistant", Phase: "final_answer", Text: "Reply old" + strings.Repeat("\n\n- line", i%7), Status: "completed"}}})
		}
		c.a.chatCtrl().ApplyAgentOlderTurns(c.many, agentproto.OlderTurnsResult{Turns: turns, HasMore: true})
		c.tt.Frame()
		for when := range 2 {
			now := places()
			for text, was := range before {
				if is, ok := now[text]; !ok || math.Abs(float64(is-was)) > 1.5 {
					t.Errorf("page %d, look %d: %q was at %.1f and is at %.1f", page, when, text, was, is)
				}
			}
			if n := c.drawn(); n > 90 {
				t.Errorf("page %d, look %d: %d replies drawn", page, when, n)
			}
			c.settle()
		}
	}
}

// A Bot's chat is one long answer, and draws only the lines in view.
func TestALongBotChatDrawsOnlyWhatIsInView(t *testing.T) {
	c := newLongChats(t)
	snap := c.a.chatCtrl().State.Index
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == c.short {
			snap.Sessions[i].BotID = "b1"
			snap.Sessions[i].Lineage.Kind = agentproto.LineageKindBot
		}
	}
	snap.Revision++
	c.a.chatCtrl().ApplyAgentIndex(snap)
	var turns []agentproto.HydrateTurn
	for i := range 600 {
		id := fmt.Sprintf("b%d", i)
		turns = append(turns, agentproto.HydrateTurn{TurnID: id, Status: "completed", Items: []agentproto.TurnItem{
			{ID: id + "a", Kind: "assistant", Phase: "final_answer", Text: fmt.Sprintf("Reply bot %d", i) + strings.Repeat("\n\n- line", i%4), Status: "completed"}}})
	}
	c.fill(t, c.short, turns...)
	c.show(c.many)
	c.settle()
	c.show(c.short)
	for when := range 2 {
		if n := c.drawn(); n == 0 || n > 60 {
			t.Errorf("look %d: %d replies drawn", when, n)
		}
		if !c.tt.HasText("Reply bot 599") {
			t.Errorf("look %d: the newest reply does not show", when)
		}
		c.settle()
	}
}

// The overview draws the cards in view, also right after it opens.
func TestTheOverviewDrawsOnlyTheCardsInView(t *testing.T) {
	c := newLongChats(t)
	snap := c.a.chatCtrl().State.Index
	base := snap.Sessions[0]
	for i := range 200 {
		s := base
		s.ID, s.Title, s.MessageCount = fmt.Sprintf("ov%d", i), fmt.Sprintf("Overview %d", i), 4
		snap.Sessions = append(snap.Sessions, s)
	}
	c.a.chatCtrl().ApplyAgentIndex(snap)
	for i := range 200 {
		c.fill(t, fmt.Sprintf("ov%d", i), agentproto.HydrateTurn{TurnID: fmt.Sprintf("t%d", i), Status: "completed", Items: []agentproto.TurnItem{
			{ID: "q", Kind: "user", Text: "Go", Status: "completed"},
			{ID: "a", Kind: "assistant", Phase: "final_answer", Text: "Card reply", Status: "completed"}}})
	}
	c.settle()
	c.a.ToggleSessionOverview()
	c.tt.Frame()
	for when := range 2 {
		if n := c.textsWith("Card reply"); n == 0 || n > 60 {
			t.Errorf("look %d: %d of 200 cards drawn", when, n)
		}
		c.settle()
	}
}

// A long list opens and closes through the part of it that fits in the view.
// Moved through its whole height, it is there at once when it opens, and stands
// still when it closes until it is suddenly gone.
func TestManyStepsOpenAndCloseLikeAFew(t *testing.T) {
	c := newLongChats(t)
	c.a.motion, c.a.prefs.Interface.Motion = int(kit.MotionNatural), int(kit.MotionNatural)
	steps := manySteps(3000, true)
	c.fill(t, c.short, agentproto.HydrateTurn{TurnID: "big", Status: "running", Items: steps[:len(steps)-1]})
	c.a.chatCtrl().SetAgentSessionStatus(c.short, "running", "")
	c.a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: c.short, TurnID: "big", Type: "turn_started"})
	c.show(c.short)
	c.tt.Advance(time.Second)
	const list, below = "3,599 updates", "3,000 steps"
	view := messagesAt(c.pane())
	closed, ok := c.tt.Find(below)
	if !ok {
		t.Fatalf("no %q in %q", below, c.tt.Texts())
	}
	for _, what := range []string{"opens", "closes"} {
		if err := c.tt.Click(list); err != nil {
			t.Fatal(err)
		}
		places := map[int]bool{} // where the row below the list is seen on its way
		for range 120 {
			c.tt.Advance(4 * time.Millisecond)
			if r, ok := c.tt.Find(below); ok && r.Y > closed.Y+1 && r.Y < view.Y+view.H {
				places[int(r.Y)] = true
			}
		}
		if len(places) < 3 {
			t.Errorf("the list %s in a jump: the row below it was seen at %v", what, places)
		}
	}
	if r, ok := c.tt.Find(below); !ok || math.Abs(float64(r.Y-closed.Y)) > 1 {
		t.Errorf("the row below the closed list is at %.1f and was at %.1f", r.Y, closed.Y)
	}
}
