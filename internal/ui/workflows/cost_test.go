//go:build !ios && !android

package workflows

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// spends counts turns for the rounds of a node, the first number for its
// first round.
func (h *fakeHome) spends(id, node string, tokens ...int64) {
	for _, v := range h.runs[id].Visits() {
		if v.Node != node || len(tokens) == 0 {
			continue
		}
		h.must(id, byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordSpent, Spent: &agentproto.FlowSpent{
			Visit: v.ID, WorkMs: tokens[0] / 16, Use: agentproto.ModelUse{Calls: 9, Tokens: tokens[0], Cached: tokens[0] * 4 / 5},
		}}}, nil)
		tokens = tokens[1:]
	}
}

// costly is a run whose check sent it back once, with what its turns used.
// It works at the second review.
func (a *fakeApp) costly(id string) *fakeHome {
	own, h := a.release(), a.homes[devRemote]
	sc := play("review")
	sc.fails = func(node string, cond, round int) string {
		if node == "check" && cond == 0 && round == 1 {
			return "--- FAIL: TestSignIn"
		}
		return ""
	}
	h.start(id, agentproto.FlowStart{
		Name: shipName, Wanted: "Ship version 2.1.", Template: own.ID, Version: own.Version, Drawing: own.Drawing.Clone(),
		Project: kongProject, Folder: "/work/kong-wf", Worktree: true, Branch: "kong/wf-1", Who: agentproto.FlowAgent{Agent: agentproto.EngineCodex},
	}, sc)
	h.spends(id, "plan", 312_400)
	h.spends(id, "build", 1_204_000, 486_000)
	h.spends(id, "review", 96_300)
	return h
}

// row is what the list says of a node.
func (s *screen) row(name string) string {
	for _, n := range s.AccessAll() {
		if n.Role == ui.RoleButton && n.Bounds.W > 0 && strings.HasPrefix(n.Name, name+tx.FlowListSep()) {
			return strings.TrimPrefix(n.Name, name+tx.FlowListSep())
		}
	}
	return ""
}

func TestWhatARunUsedIsListed(t *testing.T) {
	a := newFakeApp()
	h := a.costly("run-1")
	s := showPage(t, a, 1280, 800)
	b := func() *board { return s.ctl.board }
	chip := tx.FlowCostTitle() + tx.FlowListSep() + "2.1M tokens"
	s.has("2.1M tokens")
	s.hasNot(tx.FlowCostAsk())
	s.press(chip)
	s.has(tx.FlowCostTitle(), tx.FlowCostCached("1.7M"), tx.FlowCostRounds(2), tx.FlowChipRound(1), tx.FlowChipRound(2), "1.2M tokens · 1 分钟", "486k tokens · 30 秒", tx.FlowCostAsk(), tx.FlowCostAskHint())
	if got := s.row(tx.FlowWordBuild()); got != "1.7M tokens · 1 分钟" {
		t.Fatalf("Build used %q", got)
	}
	// A check costs no tokens, and its time shows.
	if got := s.row(tx.FlowWordCheck()); got == "" || strings.Contains(got, "tokens") {
		t.Fatalf("Check used %q", got)
	}
	s.shot("cost-list")

	// The list of what the run changed takes its place, and the other way
	// round; a second press shuts it.
	s.press(chip)
	if b().cost != nil {
		t.Fatal("a second press left the list open")
	}
	s.press(chip)

	// Where to ask: a number the run has not used yet.
	for text, says := range map[string]string{"soon": tx.FlowCostBad(), "2M": tx.FlowCostUsed("2.1M"), "-5": tx.FlowCostBad()} {
		s.write(tx.FlowCostAsk(), text)
		s.Key(0, ui.KeyEnter)
		s.settle()
		s.has(says)
		if calls := a.takeCalls(); len(calls) != 0 {
			t.Fatalf("%q was sent: %v", text, calls)
		}
	}
	s.shot("cost-limit-wrong")
	s.write(tx.FlowCostAsk(), "3m")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.sent(); got != `act {"flow":"run-1","do":"limit","tokens":3000000}` {
		t.Fatalf("the limit sent %s", got)
	}
	s.has(tx.FlowCostAskHint())
	s.hasNot(tx.FlowCostBad())
	// Leaving the field says the same number again, which is sent once.
	r := s.canvas()
	s.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + 30})
	s.settle()
	if calls := a.takeCalls(); len(calls) != 0 {
		t.Fatalf("leaving the field sent %v", calls)
	}
	if got := s.field(tx.FlowCostAsk()); got != "3.0M" {
		t.Fatalf("the field shows %q", got)
	}
	s.shot("cost-limit")
	// The strip shows how far it is.
	if !s.offered(tx.FlowCostTitle() + tx.FlowListSep() + "2.1M / 3.0M tokens") {
		t.Fatalf("the strip does not show the limit: %q", s.Texts())
	}
	s.write(tx.FlowCostAsk(), "")
	s.Key(0, ui.KeyEnter)
	s.settle()
	if got := s.sent(); got != `act {"flow":"run-1","do":"limit"}` {
		t.Fatalf("no limit sent %s", got)
	}

	// A press on a node brings it, with its rounds and what each used.
	s.press(tx.FlowWordBuild() + tx.FlowListSep() + "1.7M tokens · 1 分钟")
	for range 60 {
		s.Frame()
	}
	if b().sel != "build" {
		t.Fatalf("picked %q", b().sel)
	}
	s.has("1.2M tokens · ", "486k tokens · ")
	s.shot("cost-node")
	s.Key(0, ui.KeyEscape)
	s.settle()

	// At its limit it stands, and says why.
	h.must("run-1", byYou, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordLimit, Limit: &agentproto.FlowLimit{Tokens: 2_200_000}}}, nil)
	h.spends("run-1", "review", 110_000)
	h.must("run-1", byKong, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordPause, Pause: &agentproto.FlowPause{Why: agentproto.FlowWhySpent.Text("2208700", "2200000")}}}, nil)
	a.moved("run-1")
	b().cost, b().sel = nil, ""
	s.settle()
	s.has(tx.FlowWhySpent("2.2M", "2.2M"))
	s.shot("cost-reached")
}

func TestARunThatUsedNothingAndOneThatIsOver(t *testing.T) {
	a := newFakeApp()
	a.fitted("run-1")
	s := showPage(t, a, 1280, 800)
	s.hasNot("tokens")
	// Its menu has it all the same: a limit can be set before anything runs.
	a.pick(t, "flow-run-more", tx.FlowCostTitle())
	s.settle()
	s.has(tx.FlowCostNone(), tx.FlowCostAsk())
	s.press(tx.FlowFitsCount(3))
	s.has(tx.FlowFitsHint())
	s.hasNot(tx.FlowCostNone())
	if s.ctl.board.cost != nil {
		t.Fatal("both lists are open")
	}
	a.pick(t, "flow-run-more", tx.FlowCostTitle())
	s.settle()
	s.hasNot(tx.FlowFitsHint())

	h := a.homes[devRemote]
	h.spends("run-1", "plan", 5_000)
	h.must("run-1", byYou, []agentproto.FlowRecord{{Kind: agentproto.FlowRecordEnd, End: &agentproto.FlowEnd{How: agentproto.FlowStopped}}}, nil)
	a.moved("run-1")
	s.settle()
	s.has("5.0k tokens")
	s.hasNot(tx.FlowCostAsk(), tx.FlowCostNone())
}

func TestAPhoneListsWhatARunUsed(t *testing.T) {
	a := newFakeApp()
	a.costly("run-1")
	s := showPhone(t, a)
	s.press(shipName)
	s.shot("phone-cost-line")
	s.press(tx.FlowCostTitle() + tx.FlowListSep() + "2.1M tokens")
	s.has(tx.FlowCostCached("1.7M"), tx.FlowChipRound(2), tx.FlowCostAsk())
	s.shot("phone-cost")
	s.press(tx.FlowPanelClose())
	if s.ctl.board.cost != nil {
		t.Fatal("the sheet is still open")
	}
}
