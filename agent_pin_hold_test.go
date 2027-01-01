package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// pinHold plays an answer event by event, with the animations the app has, and
// checks on every frame where the message it belongs to stands.
type pinHold struct {
	*openLatestRig
	sid, turn string
	message   string // the message that has to stand still, empty while nothing is checked
	step      string
	at        float32
	placed    bool
	rises     int // frames left for a message just sent to come up to its place
	moves     []string
}

// keepsUp reports whether a pane stays with its newest turn: at the bottom, or
// with the turn's message held at the top.
func keepsUp(pv *chat.PaneView) bool {
	return pv.Creating.PinnedBottom || pv.ScrollAnchor.PinnedTopFollow
}

const pinFrame = 33 * time.Millisecond

func newPinHold(t *testing.T, phone bool) *pinHold {
	t.Helper()
	r := newOpenLatestRig(t, phone)
	r.a.motion = int(kit.MotionSnappy)
	r.a.prefs.Interface.Motion = int(kit.MotionSnappy)
	prefs := ui.Preferences{TextScale: 1}
	if phone {
		prefs.Pointer, prefs.NoHover = ui.PointerCoarse, true
	}
	r.tt.SetPreferences(prefs)
	r.open("Plan the trip")
	if !phone { // off the session's row, whose preview would cover the timeline
		vp := r.pane(r.one.ID).MdLayout.ChatViewportBounds
		r.tt.Move(vp.X+vp.W-6, vp.Y+vp.H/2)
		r.settle()
	}
	return &pinHold{openLatestRig: r, sid: r.one.ID, turn: "turn-live"}
}

func (p *pinHold) frames(n int) {
	for range n {
		p.tt.Advance(pinFrame)
		p.tt.Frame()
		if p.message == "" {
			continue
		}
		pv := p.pane(p.sid)
		at, ok := p.tt.Find(p.message)
		y := at.Y - pv.MdLayout.ChatViewportBounds.Y
		switch {
		case !ok:
			p.moves = append(p.moves, p.step+": gone")
		case !p.placed:
			p.placed, p.at = true, y
			if p.rises == 0 && !atTheTop(y) {
				p.moves = append(p.moves, fmt.Sprintf("%s: starts at %.0f", p.step, y))
			}
		case p.rises > 0:
			p.rises--
			if y > p.at+1 {
				p.moves = append(p.moves, fmt.Sprintf("%s: falls back from %.0f to %.0f", p.step, p.at, y))
			}
			if p.rises == 0 && !atTheTop(y) {
				p.moves = append(p.moves, fmt.Sprintf("%s: is only at %.0f", p.step, y))
			}
			p.at = y
		case y-p.at > 1 || p.at-y > 1:
			p.moves = append(p.moves, fmt.Sprintf("%s: %.0f to %.0f", p.step, p.at, y))
			p.at = y
		}
	}
}

// hold names the message that has to stand still from here on.
func (p *pinHold) hold(message string) {
	p.message, p.placed = message, false
}

// rise names a message about to be sent: it comes up from the message box to
// the top within a third of a second, and has to stand still from there on.
func (p *pinHold) rise(message string) {
	p.hold(message)
	p.rises = 10
}

func atTheTop(y float32) bool { return y >= 8 && y <= 48 }

func (p *pinHold) event(step, kind, id string, ev agentproto.SessionEvent) {
	p.step = step
	ev.SessionID, ev.TurnID, ev.Type, ev.ItemID = p.sid, p.turn, kind, id
	p.a.chatCtrl().ApplyAgentSessionEvent(ev)
	p.a.chatCtrl().State.EnsureSessionView(p.sid).ContentSeq++
	p.frames(2)
}

func (p *pinHold) say(id, text string) {
	p.event("starts "+id, "item_started", id, agentproto.SessionEvent{Item: &agentproto.TurnItem{ID: id, Kind: "assistant"}})
	words := strings.SplitAfter(text, " ")
	for i := 0; i < len(words); i += 40 {
		p.event("writes "+id, "agent_delta", id, agentproto.SessionEvent{Delta: strings.Join(words[i:min(len(words), i+40)], "")})
	}
	p.event("ends "+id, "item_completed", id, agentproto.SessionEvent{Text: text,
		Item: &agentproto.TurnItem{ID: id, Kind: "assistant", Text: text, Status: "completed"}})
	p.frames(8)
}

func (p *pinHold) run(id string) {
	p.event("runs "+id, "item_started", id, agentproto.SessionEvent{
		Item: &agentproto.TurnItem{ID: id, Kind: "command", Command: "curl hotels", Status: "running"}})
	p.frames(8)
	p.event("ran "+id, "item_completed", id, agentproto.SessionEvent{
		Item: &agentproto.TurnItem{ID: id, Kind: "command", Command: "curl hotels", Status: "completed", Output: strings.Repeat("a line\n", 20), DurationMs: 900}})
	p.frames(8)
}

func (p *pinHold) think(id string) {
	p.event("thinks "+id, "item_started", id, agentproto.SessionEvent{Item: &agentproto.TurnItem{ID: id, Kind: "reasoning"}})
	p.event("thinks "+id, "reasoning_summary_delta", id, agentproto.SessionEvent{Delta: strings.Repeat("Comparing the options one by one. ", 12)})
	p.event("thought "+id, "item_completed", id, agentproto.SessionEvent{Item: &agentproto.TurnItem{ID: id, Kind: "reasoning", Status: "completed"}})
}

func (p *pinHold) firstSteps() {
	p.think("r1")
	p.say("m1", "I will look at the hotels near the station first.")
	p.run("c1")
}

func (p *pinHold) lastSteps() {
	p.say("m2", "Three hotels fit. Now I compare their prices.")
	p.run("c2")
	p.think("r2")
	p.say("m3", strings.Repeat("The hotel by the river is the best choice for you. ", 60))
	p.event("turn ends", "turn_completed", "", agentproto.SessionEvent{Status: "completed"})
	p.frames(20)
}

func (p *pinHold) sendHere(text string) {
	p.rise(text)
	p.step = "sent"
	p.a.chatCtrl().AgentSubmitPrompt(p.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID, text, false)
	p.frames(6)
	if id := p.turnOf(p.sid, text); id != "" {
		p.turn = id
	}
	p.arrives("u-live", text, "")
}

func (p *pinHold) arrives(id, text, phase string) {
	p.event("arrives", "item_completed", id, agentproto.SessionEvent{Text: text, Phase: phase,
		Item: &agentproto.TurnItem{ID: id, Kind: "user", Text: text, Phase: phase, Status: "completed"}})
}

// The newest message stands still at the top while its answer comes in below.
func TestNewestMessageStaysAtTheTopWhileTheAnswerComesIn(t *testing.T) {
	const ask, more = "Book the hotel", "With a pool please"
	cases := []struct {
		name string
		run  func(p *pinHold)
	}{
		{"sent here", func(p *pinHold) {
			p.sendHere(ask)
			p.firstSteps()
			p.lastSteps()
		}},
		{"sent from another device", func(p *pinHold) {
			p.event("turn starts", "turn_started", "", agentproto.SessionEvent{})
			p.rise(ask)
			p.arrives("u-live", ask, "")
			p.firstSteps()
			p.lastSteps()
		}},
		{"left and came back", func(p *pinHold) {
			p.sendHere(ask)
			p.hold("")
			p.a.chatCtrl().BindActivePaneToSession(p.two.ID)
			p.settle()
			p.firstSteps()
			p.a.chatCtrl().BindActivePaneToSession(p.sid)
			p.settle()
			p.hold(ask)
			p.lastSteps()
		}},
		{"touched", func(p *pinHold) {
			p.sendHere(ask)
			p.firstSteps()
			vp := p.pane(p.sid).MdLayout.ChatViewportBounds
			p.step = "touched"
			x, y := vp.X+vp.W/2, vp.Y+vp.H*0.8
			if p.phone {
				p.tt.TouchDown(1, x, y)
				p.frames(4)
				p.tt.TouchUp(1, x, y)
			} else {
				p.tt.ClickAt(x, y)
			}
			p.frames(4)
			p.lastSteps()
		}},
		{"a second message from here", func(p *pinHold) {
			p.sendHere(ask)
			p.firstSteps()
			p.rise(more)
			p.step = "steered"
			p.a.chatCtrl().AgentSubmitOrSteerMode(p.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID, more, true)
			p.frames(6)
			p.lastSteps()
		}},
		{"a second message from another device", func(p *pinHold) {
			p.sendHere(ask)
			p.firstSteps()
			p.rise(more)
			p.arrives("s-live", more, "steer")
			p.lastSteps()
		}},
		{"opened a step", func(p *pinHold) {
			p.sendHere(ask)
			p.firstSteps()
			p.event("runs c3", "item_started", "c3", agentproto.SessionEvent{
				Item: &agentproto.TurnItem{ID: "c3", Kind: "command", Command: "curl prices", Status: "running"}})
			p.frames(8)
			p.step = "opened a step"
			click(p.t, p.tt, "Running curl prices")
			p.frames(12)
			p.lastSteps()
		}},
		{"view changes its height", func(p *pinHold) {
			p.sendHere(ask)
			p.firstSteps()
			for _, h := range []int{240, 336, 120, 34} {
				p.step = fmt.Sprintf("height %d", h)
				if p.phone {
					p.tt.SetInsets(47, 0, float32(h), 0)
				} else {
					p.tt.SetSize(1280, 834-h)
				}
				p.frames(2)
			}
			p.step = "queued"
			p.a.chatCtrl().AgentSubmitPrompt(p.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID, "And breakfast", false)
			p.frames(6)
			p.lastSteps()
		}},
	}
	for _, phone := range []bool{false, true} {
		for _, tc := range cases {
			name := "mac/" + tc.name
			if phone {
				name = "phone/" + tc.name
			}
			t.Run(name, func(t *testing.T) {
				p := newPinHold(t, phone)
				tc.run(p)
				savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pin-hold-"+strings.ReplaceAll(strings.ReplaceAll(name, "/", "-"), " ", "-"), p.tt.Tester)
				if len(p.moves) > 0 {
					t.Fatalf("the message moved %d times:\n%s", len(p.moves), strings.Join(p.moves, "\n"))
				}
			})
		}
	}
}

// Scrolling away lets go of the message, and nothing pulls the reader back.
// Back at the bottom the message is held again.
func TestScrollingAwayLetsGoOfTheNewestMessage(t *testing.T) {
	for _, phone := range []bool{false, true} {
		t.Run(fmt.Sprintf("phone=%v", phone), func(t *testing.T) {
			p := newPinHold(t, phone)
			p.sendHere("Book the hotel")
			p.firstSteps()
			p.hold("")
			pv := p.pane(p.sid)
			vp := pv.MdLayout.ChatViewportBounds
			x, y := vp.X+vp.W/2, vp.Y+vp.H/2
			p.tt.Wheel(x, y, 0, -500)
			p.frames(20)
			away := pv.Scroll.Y
			if pv.Scroll.MaxY-away < 200 {
				t.Fatalf("did not scroll up: at %.0f of %.0f", away, pv.Scroll.MaxY)
			}
			p.say("m2", "Three hotels fit. Now I compare their prices.")
			p.run("c2")
			if pv.Scroll.Y != away {
				t.Fatalf("the reader was pulled from %.0f to %.0f", away, pv.Scroll.Y)
			}
			p.tt.Wheel(x, y, 0, 2000)
			p.frames(20)
			p.step = "back"
			p.hold("Book the hotel")
			p.lastSteps()
			if len(p.moves) > 0 {
				t.Fatalf("the message moved after the reader came back:\n%s", strings.Join(p.moves, "\n"))
			}
		})
	}
}

// A session opened while its answer is being written stands at the newest words
// from its first frame on, and follows the ones that come after.
func TestOpeningASessionStillWritingLandsOnItsNewestWords(t *testing.T) {
	const ask = "Write it all down"
	written := strings.Repeat("A paragraph that is already written.\n\n", 60) + "Newest words so far."
	cases := []struct {
		name string
		open func(p *pinHold)
	}{
		{"opened again", func(p *pinHold) {
			p.event("turn starts", "turn_started", "", agentproto.SessionEvent{})
			p.arrives("u-live", ask, "")
			p.event("starts", "item_started", "m1", agentproto.SessionEvent{Item: &agentproto.TurnItem{ID: "m1", Kind: "assistant"}})
			p.event("writes", "agent_delta", "m1", agentproto.SessionEvent{Delta: written})
			p.a.chatCtrl().BindActivePaneToSession(p.sid)
		}},
		{"history loads after opening", func(p *pinHold) {
			sv := p.a.chatCtrl().State.EnsureSessionView(p.sid)
			sv.Items, sv.ContentSeq = nil, sv.ContentSeq+1
			p.a.chatCtrl().BindActivePaneToSession(p.sid)
			p.settle()
			sv.Hydration.Hydrated = false
			p.two.Status = "running"
			p.a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
				Session: p.two, ActiveTurnID: p.turn, LastSeq: sv.LastSeq + 1,
				Turns: []agentproto.HydrateTurn{{TurnID: p.turn, Status: "running", Items: []agentproto.TurnItem{
					{ID: "u-live", Kind: "user", Text: ask, Status: "completed"},
					{ID: "m1", Kind: "assistant", Text: written, Status: "running"},
				}}},
			})
		}},
	}
	for _, phone := range []bool{false, true} {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("phone=%v/%s", phone, tc.name), func(t *testing.T) {
				p := newPinHold(t, phone)
				p.sid = p.two.ID
				tc.open(p)
				p.frames(1)
				p.atLatest(p.sid, "Newest words so far.")
				for i := range 4 {
					p.event("writes on", "agent_delta", "m1", agentproto.SessionEvent{Delta: fmt.Sprintf("\n\nAnd then line %d.", i)})
					p.frames(40)
					p.atLatest(p.sid, fmt.Sprintf("And then line %d.", i))
				}
			})
		}
	}
}
