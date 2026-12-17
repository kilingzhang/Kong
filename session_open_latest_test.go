package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/testpreview"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// openLatestRig is the app with two long sessions, on a Mac window or a phone.
type openLatestRig struct {
	t     *testing.T
	a     *app
	tt    *testpreview.Tester
	phone bool
	one   agentproto.Session
	two   agentproto.Session
	dir   string
}

func newOpenLatestRig(t *testing.T, phone bool) *openLatestRig {
	t.Helper()
	a, svc, proj, one, _, _ := newMobileAdaptiveTestApp(t, !phone)
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	if _, _, err := svc.RenameSession(t.Context(), one.ID, "Plan the trip"); err != nil {
		t.Fatal(err)
	}
	two, _, err := svc.CreateSession(proj.ID, "Fix the login page", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(svc.Index())
	r := &openLatestRig{t: t, a: a, phone: phone, one: one, two: two, dir: t.TempDir()}
	seedLongScrollSession(t, a, one.ID, r.dir, 8)
	seedLongScrollSession(t, a, two.ID, r.dir, 8)
	r.tt = newTester(t, a)
	if phone {
		r.tt.SetSize(390, 844)
		r.tt.SetInsets(47, 0, 34, 0)
		r.tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true, TextScale: 1})
	} else {
		r.tt.SetSize(1280, 800)
		r.tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	}
	r.settle()
	return r
}

func (r *openLatestRig) settle() {
	for range 5 {
		r.tt.Advance(100 * time.Millisecond)
		r.tt.Frame()
	}
}

// open taps a session's row, on the phone from the session list.
func (r *openLatestRig) open(title string) {
	r.t.Helper()
	if r.phone {
		r.a.wsCtrl().ReturnToPhoneSessionList(nil)
		r.settle()
	}
	click(r.t, r.tt, title)
	r.settle()
}

func (r *openLatestRig) pane(sessionID string) *chat.PaneView {
	r.t.Helper()
	wl := r.a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	if blk == nil || blk.SessionID != sessionID {
		r.t.Fatalf("the session in front is %+v, want %s", blk, sessionID)
	}
	return r.a.chatCtrl().State.EnsurePaneView(blk.ID)
}

// atLatest checks that the last words of the newest turn are in view.
func (r *openLatestRig) atLatest(sessionID, lastWords string) {
	r.t.Helper()
	pv := r.pane(sessionID)
	savePhoneSnapshotPNG(r.t, os.Getenv("KONG_RENDER_DIR"), "open-latest-"+strings.ReplaceAll(r.t.Name(), "/", "-"), r.tt.Tester)
	vp := pv.MdLayout.ChatViewportBounds
	at, ok := r.tt.Find(lastWords)
	if !ok || at.Y < vp.Y || at.Y+at.H > vp.Y+vp.H {
		r.t.Fatalf("the session opened at %.0f of %.0f, its newest words are at %+v (drawn=%v) in %+v",
			pv.Scroll.Y, pv.Scroll.MaxY, at, ok, vp)
	}
	if !pv.Creating.PinnedBottom {
		r.t.Fatalf("the session does not follow its newest turn (at %.0f of %.0f)", pv.Scroll.Y, pv.Scroll.MaxY)
	}
}

func (r *openLatestRig) scrollUp(sessionID string) {
	r.t.Helper()
	pv := r.pane(sessionID)
	vp := pv.MdLayout.ChatViewportBounds
	r.tt.Move(vp.X+vp.W/2, vp.Y+vp.H/2)
	r.tt.Wheel(vp.X+vp.W/2, vp.Y+vp.H/2, 0, -900)
	r.settle()
	if pv.Creating.PinnedBottom || pv.Scroll.MaxY-pv.Scroll.Y < 400 {
		r.t.Fatalf("did not scroll up: at %.0f of %.0f", pv.Scroll.Y, pv.Scroll.MaxY)
	}
}

// finishTurn adds a finished turn with a long answer to a session.
func (r *openLatestRig) finishTurn(sessionID, turnID, lastWords string) {
	sv := r.a.chatCtrl().State.EnsureSessionView(sessionID)
	asked := false
	for _, it := range sv.Items {
		if it.TurnID == turnID && it.Kind == "user" {
			asked = true
		}
	}
	if !asked {
		sv.Items = append(sv.Items, &chat.AgentRenderItem{ID: "u-" + turnID, TurnID: turnID, Kind: "user",
			Completed: true, Status: "completed", Text: "And the next step?"})
	}
	sv.Items = append(sv.Items, &chat.AgentRenderItem{ID: "a-" + turnID, TurnID: turnID, Kind: "assistant",
		Phase: "final_answer", Completed: true, Status: "completed",
		Text: strings.Repeat("One more paragraph of a long answer.\n\n", 40) + lastWords})
	for _, it := range sv.Items[len(sv.Items)-2:] {
		sv.IndexRenderItem(it)
	}
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.ContentSeq++
	r.a.chatCtrl().SetAgentSessionStatus(sessionID, "idle", "")
	r.settle()
}

// Opening a session lands on its newest turn, wherever the user left it.
func TestOpeningASessionLandsOnItsLatestTurn(t *testing.T) {
	const one, two = "Plan the trip", "Fix the login page"
	const last = "Turn 07 answer referencing sample.go and docs."
	cases := []struct {
		name string
		run  func(r *openLatestRig)
	}{
		{"first time", func(r *openLatestRig) {
			r.open(two)
			r.atLatest(r.two.ID, last)
		}},
		{"with a stored draft", func(r *openLatestRig) {
			r.a.chatCtrl().SetPersistedComposerDraft(agentchat.SessionDraftKey(r.two.ID), agentchat.PersistedDraft{
				Key: agentchat.SessionDraftKey(r.two.ID), SessionID: r.two.ID, Draft: "half a thought", UpdatedAtMs: time.Now().UnixMilli(),
			}, true)
			r.open(two)
			if pv := r.pane(r.two.ID); pv.Draft != "half a thought" {
				r.t.Fatalf("the draft did not come back: %q", pv.Draft)
			}
			r.atLatest(r.two.ID, last)
		}},
		{"scrolled up and left", func(r *openLatestRig) {
			r.open(one)
			r.scrollUp(r.one.ID)
			r.open(two)
			r.open(one)
			r.atLatest(r.one.ID, last)
		}},
		{"new turn while away", func(r *openLatestRig) {
			r.open(one)
			r.scrollUp(r.one.ID)
			r.open(two)
			r.finishTurn(r.one.ID, "turn-new", "These are the newest words.")
			r.open(one)
			r.atLatest(r.one.ID, "These are the newest words.")
		}},
		{"answer while away", func(r *openLatestRig) {
			r.open(one)
			r.send(r.one.ID, "Book the hotel")
			r.open(two)
			r.finishTurn(r.one.ID, r.turnOf(r.one.ID, "Book the hotel"), "The hotel is booked.")
			r.open(one)
			r.atLatest(r.one.ID, "The hotel is booked.")
		}},
		{"same session again", func(r *openLatestRig) {
			r.open(one)
			r.scrollUp(r.one.ID)
			r.open(one)
			r.atLatest(r.one.ID, last)
		}},
		{"same session again after an answer", func(r *openLatestRig) {
			r.open(one)
			r.send(r.one.ID, "Book the hotel")
			r.finishTurn(r.one.ID, r.turnOf(r.one.ID, "Book the hotel"), "The hotel is booked.")
			r.settle()
			r.open(one)
			r.atLatest(r.one.ID, "The hotel is booked.")
		}},
		{"history loads after opening", func(r *openLatestRig) {
			sv := r.a.chatCtrl().State.EnsureSessionView(r.two.ID)
			items := sv.Items
			sv.Items, sv.ContentSeq = nil, sv.ContentSeq+1
			r.open(two)
			sv.Items, sv.ContentSeq = items, sv.ContentSeq+1
			r.settle()
			r.atLatest(r.two.ID, last)
		}},
		{"very long session", func(r *openLatestRig) {
			seedLongScrollSession(r.t, r.a, r.one.ID, r.dir, 90)
			r.open(one)
			r.scrollUp(r.one.ID)
			r.open(two)
			r.finishTurn(r.one.ID, "turn-new", "These are the newest words.")
			r.open(one)
			r.atLatest(r.one.ID, "These are the newest words.")
		}},
		{"still working", func(r *openLatestRig) {
			r.open(one)
			r.send(r.one.ID, "Book the hotel")
			r.workOn(r.one.ID, r.turnOf(r.one.ID, "Book the hotel"), "Looking at the third hotel now.")
			r.scrollUp(r.one.ID)
			r.a.chatCtrl().BindActivePaneToSession(r.two.ID)
			r.settle()
			r.workOn(r.one.ID, r.turnOf(r.one.ID, "Book the hotel"), "Comparing prices now.")
			r.a.chatCtrl().BindActivePaneToSession(r.one.ID)
			r.settle()
			r.atLatest(r.one.ID, "Comparing prices now.")
		}},
	}
	for _, phone := range []bool{false, true} {
		for _, tc := range cases {
			name := fmt.Sprintf("mac/%s", tc.name)
			if phone {
				name = fmt.Sprintf("phone/%s", tc.name)
			}
			t.Run(name, func(t *testing.T) { tc.run(newOpenLatestRig(t, phone)) })
		}
	}
}

func (r *openLatestRig) send(sessionID, text string) {
	r.t.Helper()
	wl := r.a.wsCtrl().EnsureLayout()
	r.a.chatCtrl().SubmitAgentTurn(chat.AgentTurnSubmitRequest{
		SessionID: sessionID, BlockID: wl.ActiveWindow().FocusedBlockID, Prompt: text,
	})
	r.settle()
}

func (r *openLatestRig) turnOf(sessionID, text string) string {
	r.t.Helper()
	for _, it := range r.a.chatCtrl().State.EnsureSessionView(sessionID).Items {
		if it.Kind == "user" && it.Text == text {
			return it.TurnID
		}
	}
	r.t.Fatalf("no message %q", text)
	return ""
}

// workOn adds words to the answer a session is still writing.
func (r *openLatestRig) workOn(sessionID, turnID, words string) {
	sv := r.a.chatCtrl().State.EnsureSessionView(sessionID)
	it := &chat.AgentRenderItem{ID: "work-" + words, TurnID: turnID, Kind: "assistant", Status: "completed", Completed: true,
		Text: strings.Repeat("One more paragraph of the work.\n\n", 25) + words}
	sv.Items = append(sv.Items, it)
	sv.IndexRenderItem(it)
	sv.Status, sv.ActiveTurnID = "running", turnID
	sv.ContentSeq++
	r.a.chatCtrl().SetAgentSessionStatus(sessionID, "running", "")
	r.settle()
}
