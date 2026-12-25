package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// historyServer answers for a chat of short turns, a few at a time.
type historyServer struct {
	total, page int
	calls       int
	fail        bool
}

func (h *historyServer) turn(i int) agentproto.HydrateTurn {
	id := fmt.Sprintf("turn-%03d", i)
	return agentproto.HydrateTurn{TurnID: id, Status: "completed", Items: []agentproto.TurnItem{
		{ID: id + "-q", Kind: "user", Text: fmt.Sprintf("Question %03d", i), Status: "completed"},
		{ID: id + "-a", Kind: "assistant", Text: fmt.Sprintf("Answer %03d says that all is well.", i), Status: "completed"},
	}}
}

// turns are the ones from from to before to.
func (h *historyServer) turns(from, to int) []agentproto.HydrateTurn {
	var out []agentproto.HydrateTurn
	for i := max(0, from); i < to; i++ {
		out = append(out, h.turn(i))
	}
	return out
}

func (h *historyServer) older(_ context.Context, _ string, raw json.RawMessage) (any, error) {
	h.calls++
	if h.fail {
		return nil, errors.New("the road is down")
	}
	var in struct {
		BeforeTurnID string `json:"before_turn_id"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	before, err := strconv.Atoi(strings.TrimPrefix(in.BeforeTurnID, "turn-"))
	return h.pageBefore(before), err
}

func (h *historyServer) pageBefore(before int) agentproto.OlderTurnsResult {
	from := max(0, before-h.page)
	return agentproto.OlderTurnsResult{Turns: h.turns(from, before), HasMore: from > 0}
}

// openChat is a chat in a window recorded frame by frame.
type openChat struct {
	*frameTape
	a    *app
	gw   *FakeGateway
	sess agentproto.Session
	sv   *chat.SessionView
	pv   *chat.PaneView
}

func (c *openChat) wait() {
	for range 6 {
		c.tt.Frame()
		c.tt.Advance(50 * time.Millisecond)
	}
}

func (c *openChat) hydrate(turns []agentproto.HydrateTurn, earlier bool) {
	c.a.chatCtrl().ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session: c.sess, LastSeq: 1, Turns: turns, Truncated: earlier, HasEarlierTurns: &earlier,
	}, false, false)
}

// bottom is the lowest part of the chat, as an area of a frame.
func (c *openChat) bottom(height float32) image.Rectangle {
	vp := c.pv.MdLayout.ChatViewportBounds
	scale := float32(c.tt.Image().Rect.Dx()) / 1180
	return image.Rect(int(vp.X*scale), int((vp.Y+vp.H-height)*scale), int((vp.X+vp.W)*scale), int((vp.Y+vp.H)*scale))
}

func newOpenChat(t *testing.T) *openChat {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	gw := a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Ahead", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "A long chat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ctrl := a.chatCtrl()
	ctrl.ApplyAgentIndex(snap)
	c := &openChat{frameTape: newFrameTape(t, a.view, 1180, 780), a: a, gw: gw, sess: sess}
	ctrl.BindActivePaneToSession(sess.ID)
	c.wait()
	c.sv = ctrl.State.EnsureSessionView(sess.ID)
	c.pv = ctrl.State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	return c
}

// A chat opens with its newest turns, and the older ones follow by
// themselves. What it opened with stays where it is while they come in, also
// when it did not fill the window.
func TestOlderTurnsComeInAboveWithoutMovingWhatShows(t *testing.T) {
	for _, tc := range []struct {
		name               string
		total, shown, page int
	}{
		{"less than a window", 60, 2, 8},
		{"more than a window", 60, 8, 8},
		{"a chat that never fills the window", 3, 1, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &historyServer{total: tc.total, page: tc.page}
			c := newOpenChat(t)
			c.gw.Handle("agent.session.older_turns", srv.older)
			frames := c.record(func() {
				c.hydrate(srv.turns(tc.total-tc.shown, tc.total), true)
				// The page before them takes a while to arrive.
				c.sv.OlderPull.OlderBusy = true
				c.wait()
				c.a.chatCtrl().ApplyAgentOlderTurns(c.sess.ID, srv.pageBefore(tc.total-tc.shown))
				c.wait()
			})
			window, newest := c.bottom(c.pv.MdLayout.ChatViewportBounds.H), c.bottom(130)
			empty, last := frames[0], frames[len(frames)-1]
			opened := false
			for i, f := range frames {
				opened = opened || strayPixels(empty, f, empty, window) > 0
				if n := strayPixels(last, f, last, newest); opened && n > 0 {
					t.Errorf("frame %d of %d has the newest turns elsewhere: %d pixels", i, len(frames), n)
				}
			}
			if !opened {
				t.Fatal("the chat never showed")
			}
			if want := fmt.Sprintf("Answer %03d says that all is well.", tc.total-1); !c.tt.HasText(want) {
				t.Errorf("the newest answer does not show")
			}
			if ahead := c.pv.Scroll.Y; c.sv.Truncated && ahead < 3*c.pv.MdLayout.ChatViewportBounds.H {
				t.Errorf("only %.0f points of history are ahead", ahead)
			}
			if tc.total <= tc.page && len(c.sv.Items) != 2*tc.total {
				t.Errorf("%d rows of the whole chat loaded", len(c.sv.Items))
			}
			if srv.calls > 3 {
				t.Errorf("it asked for %d more pages", srv.calls)
			}
		})
	}
}

// A page nobody asked for that fails to load says nothing, and the row above
// the oldest turn still loads it.
func TestAPageThatFailsAheadStaysQuiet(t *testing.T) {
	srv := &historyServer{total: 60, page: 40, fail: true}
	c := newOpenChat(t)
	c.gw.Handle("agent.session.older_turns", srv.older)
	c.hydrate(srv.turns(58, 60), true)
	c.a.shell().Toasts.Pending = nil
	c.wait()
	if srv.calls != 1 {
		t.Fatalf("it asked %d times within a moment, want once", srv.calls)
	}
	if n := len(c.a.shell().Toasts.Pending); n > 0 || c.sv.OlderPull.OlderError {
		t.Errorf("a page nobody asked for showed %d notices, error %v", n, c.sv.OlderPull.OlderError)
	}
	srv.fail = false
	if err := c.tt.Click("Load earlier turns"); err != nil {
		t.Fatal(err)
	}
	c.wait()
	if len(c.sv.Items) != 2*42 {
		t.Errorf("%d rows after asking for the page, want %d", len(c.sv.Items), 2*42)
	}
}

// Steps arrive closed and load as they are opened. A refresh brings them
// closed again, and what was loaded stays.
func TestARefreshKeepsLoadedSteps(t *testing.T) {
	whole := agentproto.TurnItem{
		ID: "run", Kind: "command", Status: "completed", HasDetail: true,
		Command: "go test ./... " + strings.Repeat("-run X ", 60), Output: strings.Repeat("ok\n", 400),
		Actions: []agentproto.CommandActionMeta{{Kind: "unknown", Command: "go test ./... -run whole"}},
	}
	closed := agentproto.TurnItem{
		ID: "run", Kind: "command", Status: "completed", HasDetail: true, DetailTruncated: true,
		Command: whole.Command[:200], Actions: []agentproto.CommandActionMeta{{Kind: "unknown", Command: "go test"}},
	}
	turn := []agentproto.HydrateTurn{{TurnID: "t", Status: "completed", Items: []agentproto.TurnItem{
		{ID: "q", Kind: "user", Text: "Run the tests", Status: "completed"}, closed,
		{ID: "a", Kind: "assistant", Text: "They pass.", Status: "completed"},
	}}}
	c := newOpenChat(t)
	c.gw.Handle("agent.session.item_detail", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.ItemDetailResult{Item: whole}, nil
	})
	c.hydrate(turn, false)
	c.wait()
	c.a.chatCtrl().AgentPullItemDetail(c.sess.ID, "t", "run")
	for _, when := range []string{"once loaded", "after a refresh"} {
		it := c.sv.LookupRenderItem("t", "run")
		if it.DetailMeta.DetailTruncated || it.Output != whole.Output || it.Command != strings.TrimSpace(whole.Command) && it.Command != whole.Command ||
			len(it.Actions) != 1 || it.Actions[0].Command != whole.Actions[0].Command {
			t.Errorf("%s the step holds %d bytes of output, a command of %d, actions %v, closed %v",
				when, len(it.Output), len(it.Command), it.Actions, it.DetailMeta.DetailTruncated)
		}
		c.hydrate(turn, false)
		c.wait()
	}
}

// The steps an opened turn shows load what they hold together, so opening one
// of them waits for nothing.
func TestStepsOnScreenLoadBeforeTheyAreOpened(t *testing.T) {
	items := []agentproto.TurnItem{{ID: "q", Kind: "user", Text: "Run them all", Status: "completed"}}
	for i := range 6 {
		items = append(items, agentproto.TurnItem{
			ID: fmt.Sprintf("run-%d", i), Kind: "command", Status: "completed", Command: fmt.Sprintf("make part%d", i),
			HasDetail: true, DetailTruncated: true,
		})
	}
	items = append(items, agentproto.TurnItem{ID: "a", Kind: "assistant", Text: "Done.", Status: "completed"})
	c := newOpenChat(t)
	var asked [][]string
	c.gw.Handle("agent.session.item_detail", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			ItemIDs []string `json:"item_ids"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		asked = append(asked, in.ItemIDs)
		var res agentproto.ItemDetailResult
		for _, id := range in.ItemIDs {
			res.Items = append(res.Items, agentproto.TurnItem{ID: id, Kind: "command", Status: "completed", Command: "make", Output: "built by " + id})
		}
		return res, nil
	})
	c.hydrate([]agentproto.HydrateTurn{{TurnID: "t", Status: "completed", DurationMs: 9000, Items: items}}, false)
	c.wait()
	if len(asked) != 0 {
		t.Fatalf("a turn nobody opened asked for %v", asked)
	}
	c.sv.Disclosures.ExpandedThoughts = map[string]bool{"t": true}
	c.sv.ContentSeq++
	c.wait()
	if len(asked) != 1 || len(asked[0]) != 6 {
		t.Fatalf("the opened turn asked for %v, want its six steps at once", asked)
	}
	for _, id := range asked[0] {
		if it := c.sv.LookupRenderItem("t", id); it.Output != "built by "+id || it.DetailMeta.DetailTruncated {
			t.Errorf("%s holds %q, closed %v", id, it.Output, it.DetailMeta.DetailTruncated)
		}
	}
}
