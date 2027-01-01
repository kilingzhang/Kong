package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// longChats is a window with a short chat, a chat where the agent woke by
// itself hundreds of times after one message, and one of many messages.
type longChats struct {
	*frameTape
	a                  *app
	short, woken, many string
}

func newLongChats(t *testing.T) *longChats {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Long", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	c := &longChats{a: a}
	open := func(title string, turns []agentproto.HydrateTurn) string {
		sess, snap, err := h.svc.CreateSession(proj.ID, title, "", "")
		if err != nil {
			t.Fatal(err)
		}
		a.chatCtrl().ApplyAgentIndex(snap)
		a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{Session: sess, LastSeq: 1, Turns: turns})
		return sess.ID
	}
	turn := func(id string, asked bool, i int) agentproto.HydrateTurn {
		var items []agentproto.TurnItem
		if asked {
			items = append(items, agentproto.TurnItem{ID: id + "-q", Kind: "user", Text: "Question " + id, Status: "completed"})
		}
		// Replies of different heights, which no guess gets right.
		text := fmt.Sprintf("Reply %s says that all is well.", id) + strings.Repeat("\n\n- one more line", i%5)
		return agentproto.HydrateTurn{TurnID: id, Status: "completed", Items: append(items,
			agentproto.TurnItem{ID: id + "-c", Kind: "command", Command: "true", Status: "completed"},
			agentproto.TurnItem{ID: id + "-a", Kind: "assistant", Phase: "final_answer", Text: text, Status: "completed"})}
	}
	run := func(prefix string, n int, asked func(i int) bool) (turns []agentproto.HydrateTurn) {
		for i := range n {
			turns = append(turns, turn(fmt.Sprintf("%s%03d", prefix, i), asked(i), i))
		}
		return turns
	}
	always := func(int) bool { return true }
	c.short = open("Short", run("s", 3, always))
	c.woken = open("Woken", run("w", 400, func(i int) bool { return i == 0 }))
	c.many = open("Many", run("m", 200, always))
	c.frameTape = newFrameTape(t, a.inWindow(), 1180, 780)
	return c
}

func (c *longChats) show(id string) {
	c.a.chatCtrl().BindActivePaneToSession(id)
	c.tt.Frame()
}

func (c *longChats) settle() {
	for range 6 {
		c.tt.Advance(50 * time.Millisecond)
		c.tt.Frame()
	}
}

func (c *longChats) pane() *chat.PaneView {
	return c.a.chatCtrl().State.EnsurePaneView(c.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
}

// drawn counts the replies that are part of the window, in view or not.
func (c *longChats) drawn() int {
	n := 0
	for _, s := range c.tt.Texts() {
		if strings.HasPrefix(s, "Reply ") {
			n++
		}
	}
	return n
}

// Showing a chat draws what is in view and a little around it, however long
// the chat is and whichever chat was there before.
func TestSwitchingToALongChatDrawsOnlyWhatIsInView(t *testing.T) {
	c := newLongChats(t)
	c.show(c.short)
	c.settle()
	for round := range 2 {
		for _, tc := range []struct{ id, newest string }{{c.woken, "Reply w399"}, {c.many, "Reply m199"}} {
			c.show(c.short)
			c.settle()
			c.show(tc.id)
			if n := c.drawn(); n > 60 {
				t.Errorf("round %d: the switch to %s drew %d replies", round, tc.newest, n)
			}
			if !c.tt.HasText(tc.newest + " says that all is well.") {
				t.Errorf("round %d: %s does not show", round, tc.newest)
			}
			c.settle()
			if n := c.drawn(); n > 60 {
				t.Errorf("round %d: %d replies stay drawn at %s", round, n, tc.newest)
			}
		}
	}
}

// The first frame of a long chat is the one that stays: no gap where replies
// are not measured yet, and nothing that moves afterwards.
func TestSwitchingToALongChatShowsItAtOnce(t *testing.T) {
	c := newLongChats(t)
	c.show(c.short)
	c.settle()
	for _, id := range []string{c.woken, c.many, c.woken} {
		c.show(c.short)
		c.settle()
		frames := c.record(func() { c.show(id) })
		vp := messagesAt(c.pane())
		scale := float32(c.tt.Image().Rect.Dx()) / 1180
		area := frames[0].Rect
		area.Min.X, area.Max.X = int((vp.X+60)*scale), int((vp.X+vp.W-60)*scale)
		area.Min.Y, area.Max.Y = int(vp.Y*scale), int((vp.Y+vp.H)*scale)
		first, last := frames[0], frames[len(frames)-1]
		for i, f := range frames[1:] {
			if n := strayPixels(last, f, last, area); n > 60 && strayPixels(first, f, first, area) > 60 {
				t.Errorf("frame %d of %d shows something else: %d pixels", i+1, len(frames), n)
			}
		}
	}
}

// Scrolling up through replies that were never drawn moves the text by what
// was scrolled, also where a reply is not as tall as expected.
func TestScrollingUpALongChatDoesNotJump(t *testing.T) {
	c := newLongChats(t)
	for _, tc := range []struct{ id, prefix string }{{c.woken, "w"}, {c.many, "m"}} {
		c.show(c.short)
		c.settle()
		c.show(tc.id)
		c.settle()
		vp := messagesAt(c.pane())
		x, y := vp.X+vp.W/2, vp.Y+vp.H/2
		places := func() map[string]float32 {
			out := map[string]float32{}
			for i := range 400 {
				text := fmt.Sprintf("Reply %s%03d says that all is well.", tc.prefix, i)
				if r, ok := c.tt.Find(text); ok && r.Y > vp.Y && r.Y < vp.Y+vp.H {
					out[text] = r.Y
				}
			}
			return out
		}
		const step = 90
		before := places()
		for i := range 80 {
			c.tt.Scroll(ui.Point{X: x, Y: y}, 0, -step)
			c.tt.Frame()
			now, shared := places(), 0
			for text, was := range before {
				if is, ok := now[text]; ok {
					shared++
					if d := is - was - step; math.Abs(float64(d)) > 1.5 {
						t.Fatalf("%s step %d: %q moved %.1f points too far", tc.prefix, i, text, d)
					}
				}
			}
			if shared == 0 {
				t.Fatalf("%s step %d: nothing of the view before is left", tc.prefix, i)
			}
			before = now
		}
		if n := c.drawn(); n > 90 {
			t.Errorf("%s: %d replies are drawn in the middle", tc.prefix, n)
		}
	}
}
