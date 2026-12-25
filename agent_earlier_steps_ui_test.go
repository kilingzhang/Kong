package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func zzStep(i int) agentproto.TurnItem {
	if i%2 == 0 {
		return agentproto.TurnItem{ID: fmt.Sprintf("s-%03d", i), Kind: "commentary", Text: fmt.Sprintf("Step %03d: checked module %d and moved on.", i, i), Status: "completed"}
	}
	return agentproto.TurnItem{ID: fmt.Sprintf("s-%03d", i), Kind: "command", Command: fmt.Sprintf("go test ./mod%03d", i), Output: "ok", Status: "completed"}
}

// A turn too large for one page shows its newest steps, and the page before
// them follows by itself. The rest load only when the person scrolls up to
// them with the turn open.
func TestEarlierStepsLoadAsThePersonScrollsUp(t *testing.T) {
	const total, batch = 120, 40
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	gw := a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Steps", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Huge turn", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	for range 3 {
		tt.Frame()
	}

	turn := func(from int) []agentproto.TurnItem {
		items := []agentproto.TurnItem{{ID: "prompt", Kind: "user", Text: "Check every module and report what breaks.", Status: "completed"}}
		for i := from; i < total; i++ {
			items = append(items, zzStep(i))
		}
		return append(items, agentproto.TurnItem{ID: "answer", Kind: "assistant", Text: "All modules pass. Nothing is broken.", Status: "completed"})
	}
	hydrate := agentproto.HydrateResult{
		Session: sess,
		Turns:   []agentproto.HydrateTurn{{TurnID: "t1", Status: "completed", DurationMs: 540000, Items: turn(total - batch), EarlierStepsBefore: fmt.Sprintf("s-%03d", total-batch)}},
		LastSeq: 1,
	}
	var calls atomic.Int32
	gw.Handle("agent.session.older_turns", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		calls.Add(1)
		var in struct {
			BeforeTurnID string `json:"before_turn_id"`
			BeforeItemID string `json:"before_item_id"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		end, _ := strconv.Atoi(strings.TrimPrefix(in.BeforeItemID, "s-"))
		from := max(0, end-batch)
		var items []agentproto.TurnItem
		for i := from; i < end; i++ {
			items = append(items, zzStep(i))
		}
		page := agentproto.HydrateTurn{TurnID: "t1", Status: "completed", Items: items}
		if from > 0 {
			page.EarlierStepsBefore = fmt.Sprintf("s-%03d", from)
		}
		return agentproto.OlderTurnsResult{Turns: []agentproto.HydrateTurn{page}, BeforeItemID: in.BeforeItemID}, nil
	})
	a.chatCtrl().ApplyAgentHydrateResultWithOptions(hydrate, false, false)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	settle := func() {
		for range 6 {
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
		}
	}
	settle()
	if calls.Load() != 1 {
		t.Fatalf("a closed turn loaded %d more pages, want the one before it", calls.Load())
	}

	sv.Disclosures.WorkedFor = map[string]bool{"t1": true}
	sv.Disclosures.DisclosureExpandSeq++
	sv.ContentSeq++
	settle()
	if calls.Load() != 1 {
		t.Fatalf("opening the steps loaded %d times before scrolling", calls.Load()-1)
	}
	vp := pv.MdLayout.ChatViewportBounds
	cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45
	pv.Creating.PinnedBottom, pv.Scroll.Y = true, 1e9
	settle()
	if calls.Load() != 1 {
		t.Fatalf("at the bottom it loaded %d times", calls.Load()-1)
	}

	// A refresh carries the newest batch again; what was loaded stays, and
	// what was not still waits.
	before := len(sv.Items)
	a.chatCtrl().ApplyAgentHydrateResultWithOptions(hydrate, false, false)
	settle()
	if len(sv.Items) != before || calls.Load() != 1 {
		t.Fatalf("a refresh changed %d rows into %d and loaded %d times", before, len(sv.Items), calls.Load()-1)
	}

	for i := 0; i < 160 && calls.Load() == 1; i++ {
		tt.Wheel(cx, cy, 0, -200)
		settle()
	}
	if calls.Load() != 2 {
		t.Fatalf("scrolling up to the row loaded %d times, want 1", calls.Load()-1)
	}
	settle()
	if pv.Scroll.Y < 200 {
		t.Errorf("the view did not hold its place: y=%.0f", pv.Scroll.Y)
	}

	for i := 0; i < 400 && sv.OlderPull.EarlierSteps["t1"] != nil; i++ {
		tt.Wheel(cx, cy, 0, -200)
		settle()
	}
	for range 30 {
		tt.Wheel(cx, cy, 0, -2000)
		settle()
	}
	var got []string
	for _, it := range sv.Items {
		got = append(got, it.ID)
	}
	want := []string{"prompt"}
	for i := range total {
		want = append(want, fmt.Sprintf("s-%03d", i))
	}
	want = append(want, "answer")
	if !slices.Equal(got, want) {
		t.Fatalf("rows out of order or missing: %d rows, calls=%d, first %v", len(got), calls.Load(), got[:min(6, len(got))])
	}
	if calls.Load() != 2 {
		t.Fatalf("loaded %d batches, want 2", calls.Load())
	}
}
