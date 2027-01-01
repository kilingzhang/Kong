package botinterests

import (
	"testing"
	"time"

	"kong/internal/agentproto"
)

func cares(id string, last time.Time) agentproto.Interest {
	return agentproto.Interest{ID: id, Subject: "About " + id, Kind: agentproto.InterestProject, State: agentproto.InterestActive, MadeMs: day(-20).UnixMilli(),
		Quotes: []agentproto.InterestQuote{{Text: "x", AtMs: last.UnixMilli()}}, Days: []string{last.Format("2006-01-02")}}
}

func work(id, bot, state string, made time.Time) agentproto.InterestWork {
	w := agentproto.InterestWork{ID: id, BotID: bot, Title: "Work " + id, State: state, MadeMs: made.UnixMilli(), ChangedMs: made.UnixMilli()}
	if !agentproto.OwnWorkGoesOn(state) {
		w.EndMs = w.ChangedMs
	}
	return w
}

func ids(l List) (out string) {
	for _, it := range l {
		out += it.ID
	}
	return out
}

// An interest a bot works on belongs to nobody else, on whichever computer
// they live, until the work ends or its computer is gone for days.
func TestTakenInterests(t *testing.T) {
	a, b := cares("a", day(-1)), cares("b", day(-2))
	put := func(l List, id string, w agentproto.InterestWork) List {
		t.Helper()
		it, ok := PutWork(l, id, w)
		if !ok {
			t.Fatalf("no interest %s", id)
		}
		return List{it, l[1]}
	}
	first := work("w1", "bot1", agentproto.OwnWorkOpen, noon)
	l := put(List{a, b}, "a", first)
	if got := ids(ToTakeFurther(l, "bot2", noon)); got != "b" {
		t.Fatalf("another bot may take %q", got)
	}
	// Two computers took it at the same moment: both end with the one that began first.
	other, _ := PutWork(List{a, b}, "a", work("w0", "bot2", agentproto.OwnWorkOpen, noon.Add(time.Second)))
	for _, it := range []agentproto.Interest{Merge(l[0], other), Merge(other, l[0])} {
		if w, ok := Taken(it, noon.Add(time.Minute)); !ok || w.ID != "w1" {
			t.Fatalf("taken by %+v, %v", w, ok)
		}
	}
	// A computer that does not know of the work yet takes nothing of it away.
	if it := Merge(l[0], a); len(it.Work) != 1 {
		t.Fatalf("the work got lost: %+v", it)
	}
	// Work that rests until a day keeps it until then, and a while longer.
	rests := first
	rests.State, rests.UntilMs = agentproto.OwnWorkResting, day(9).UnixMilli()
	l = put(l, "a", rests)
	for at, want := range map[int]bool{8: true, 11: true, 13: false} {
		if _, ok := Taken(l[0], day(at)); ok != want {
			t.Errorf("on day %d taken = %v", at, ok)
		}
	}
	// The interest became part of another one: the work goes with it.
	l[0].Work[0].State = agentproto.OwnWorkOpen
	changes, ok := Parse(`[{"op":"same","number":1,"into":2}]`, 2, 0)
	if !ok {
		t.Fatal("not read")
	}
	merged := Apply(l, changes, nil, noon, nil)
	if i := merged.find("b"); i < 0 || len(merged[i].Work) != 1 {
		t.Fatalf("after joining: %+v", merged)
	}
	if it, ok := PutWork(merged, "a", work("w1", "bot1", agentproto.OwnWorkFinished, noon)); !ok || it.ID != "b" || it.Work[0].State != agentproto.OwnWorkFinished {
		t.Fatalf("the work's end went to %+v, %v", it, ok)
	}
}

// How the user took a result decides when its interest is taken further.
func TestAfterAResult(t *testing.T) {
	ended := day(-1)
	with := func(how string, change func(it *agentproto.Interest)) agentproto.Interest {
		it := cares("a", day(-3))
		w := work("w1", "bot1", agentproto.OwnWorkFinished, ended)
		w.How = how
		it.Work = []agentproto.InterestWork{w}
		if change != nil {
			change(&it)
		}
		return it
	}
	wrote := func(it *agentproto.Interest) { it.Quotes[0].AtMs = noon.Add(-time.Hour).UnixMilli() }
	for name, c := range map[string]struct {
		it          agentproto.Interest
		now, inWeek bool
		rests       bool
	}{
		"useful goes deeper":         {it: with(agentproto.BotTakenUseful, nil), now: true, inWeek: true},
		"answered":                   {it: with(agentproto.BotTakenAnswered, nil), now: true, inWeek: true},
		"opened":                     {it: with(agentproto.BotTakenOpened, nil), inWeek: true},
		"nothing known":              {it: with("", nil), inWeek: true},
		"left once":                  {it: with(agentproto.BotTakenLeft, nil), inWeek: true},
		"not needed":                 {it: with(agentproto.BotTakenUnneeded, nil), rests: true},
		"not needed, but they wrote": {it: with(agentproto.BotTakenUnneeded, wrote), now: true, inWeek: true},
		"left twice": {it: with(agentproto.BotTakenLeft, func(it *agentproto.Interest) {
			before := work("w0", "bot2", agentproto.OwnWorkFinished, day(-9))
			before.How = agentproto.BotTakenPutAway
			it.Work = append([]agentproto.InterestWork{before}, it.Work...)
		}), inWeek: true, rests: true},
		"not needed, on the list by them": {it: with(agentproto.BotTakenUnneeded, func(it *agentproto.Interest) { it.ByUser = true })},
	} {
		if got := len(ToTakeFurther(List{c.it}, "bot1", noon)) == 1; got != c.now {
			t.Errorf("%s: may be taken further now = %v", name, got)
		}
		if got := len(ToTakeFurther(List{c.it}, "bot1", day(7))) == 1; got != c.inWeek {
			t.Errorf("%s: may be taken further in a week = %v", name, got)
		}
		it, rests := RestAfter(c.it, noon)
		if rests != c.rests || rests != (it.State == agentproto.InterestResting) {
			t.Errorf("%s: rests = %v, %s", name, rests, it.State)
		}
		if rests { // and wakes when they write about it again
			wake(&it, day(1).UnixMilli())
			if it.State != agentproto.InterestActive {
				t.Errorf("%s: it does not wake", name)
			}
		}
	}
	// What only one bot knows is for no other.
	it := cares("a", noon)
	it.BotID = "bot1"
	if len(ToTakeFurther(List{it}, "bot2", noon)) != 0 || len(ToTakeFurther(List{it}, "bot1", noon)) != 1 {
		t.Error("something personal went to another bot")
	}
}

// The mark changes with what there is to choose from and how results were
// taken, and with nothing else.
func TestMark(t *testing.T) {
	it := cares("a", noon)
	it.Work = []agentproto.InterestWork{work("w1", "bot1", agentproto.OwnWorkFinished, noon)}
	was := Mark(List{it})
	same := it.Clone()
	same.ChangedMs, same.Work[0].ChangedMs = 7, 7
	if Mark(List{same}) != was {
		t.Error("a time of change alone changed the mark")
	}
	for name, change := range map[string]func(it *agentproto.Interest){
		"words":  func(it *agentproto.Interest) { it.About = "more" },
		"quotes": func(it *agentproto.Interest) { it.Quotes[0].AtMs++ },
		"taken":  func(it *agentproto.Interest) { it.Work[0].How = agentproto.BotTakenUseful },
	} {
		other := it.Clone()
		if change(&other); Mark(List{other}) == was {
			t.Errorf("%s did not change the mark", name)
		}
	}
	if Mark(List{it, cares("b", noon)}) == was {
		t.Error("another interest did not change the mark")
	}
}
