package botownwork

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botinterests"
)

var noon = time.Date(2026, 12, 20, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))

func text(s string) *string { return &s }

func piece() *agentproto.OwnWork {
	return &agentproto.OwnWork{ID: "own-1", BotID: "bot1", InterestID: "care-1", For: "My shop", Title: "Returns", Goal: "A comparison of how five shops handle returns", State: agentproto.OwnWorkOpen, Next: "Look at five shops.", MadeMs: noon.UnixMilli()}
}

// step runs one step that says something with keep and ends.
func step(t *testing.T, w *agentproto.OwnWork, at time.Time, say *Keep, e Ended) {
	t.Helper()
	if !Due(*w, at) {
		t.Fatalf("no step is due at %s: %+v", at, w)
	}
	Begin(w, at)
	if Due(*w, at) {
		t.Fatal("a second step is due while one is under way")
	}
	if say != nil {
		if err := Say(w, *say, at); err != nil {
			t.Fatal(err)
		}
	}
	End(w, e, at)
	if w.StepMs != 0 || w.Kept != nil {
		t.Fatalf("the step is not over: %+v", w)
	}
}

// Work goes on from step to step, over days, until the user has something in
// hand.
func TestWorkGoesOnAndEnds(t *testing.T) {
	w := piece()
	step(t, w, noon, &Keep{Notes: text("Read shops A and B."), Brought: text("Two shops pay the return label."), Next: text("Read C, D, and E.")}, Ended{Well: true, SessionID: "s1", Subjects: []string{"session:x"}})
	if w.State != agentproto.OwnWorkOpen || w.Next != "Read C, D, and E." || w.Notes != "Read shops A and B." || len(w.Steps) != 1 || !Due(*w, noon) {
		t.Fatalf("after the first step: %+v", w)
	}
	tomorrow := noon.Add(20 * time.Hour)
	step(t, w, noon, &Keep{Brought: text("Shop C answers tomorrow."), Next: text("Read its answer."), Until: tomorrow}, Ended{Well: true})
	if w.State != agentproto.OwnWorkResting || Due(*w, noon.Add(time.Hour)) || !Due(*w, tomorrow) {
		t.Fatalf("it does not rest until tomorrow: %+v", w)
	}
	step(t, w, tomorrow, &Keep{End: text(agentproto.OwnWorkFinished), Brought: text("A table of five shops, and which way fits.")}, Ended{Well: true})
	if w.GoesOn() || w.State != agentproto.OwnWorkFinished || w.Result != "A table of five shops, and which way fits." || w.EndMs != tomorrow.UnixMilli() || w.Count != 3 {
		t.Fatalf("at the end: %+v", w)
	}
	if err := Say(w, Keep{Next: text("More.")}, tomorrow); err == nil {
		t.Fatal("work that is over took another word")
	}
	// The user wants more of it: it goes on with their word.
	Hear(w, "And which of them pay within a day?")
	if !Due(*w, tomorrow) || w.State != agentproto.OwnWorkOpen || w.EndMs != 0 || w.Count != 0 {
		t.Fatalf("after their word: %+v", w)
	}
	if first := FirstMessage(Step{Work: *w, Bot: "Scout", Now: tomorrow}); !strings.Contains(first, "> And which of them pay within a day?") || !strings.Contains(first, "A table of five shops") {
		t.Fatalf("the next step begins with:\n%s", first)
	}
	step(t, w, tomorrow, &Keep{Next: text("On."), Brought: text("One does.")}, Ended{Well: true})
	if len(w.Heard) != 0 {
		t.Fatal("the next step hears the same word again")
	}
}

func TestStepsThatBringNothing(t *testing.T) {
	w := piece()
	step(t, w, noon, &Keep{Next: text("Look elsewhere.")}, Ended{Well: true})
	Begin(w, noon)
	if err := Say(w, Keep{Next: text("Look again.")}, noon); err != errNothingNew {
		t.Fatalf("a second empty step may go on: %v", err)
	}
	if err := Say(w, Keep{Next: text("Look again."), Brought: text("One shop.")}, noon); err != nil {
		t.Fatalf("one that brought something may not go on: %v", err)
	}
	End(w, Ended{Well: true}, noon)
	if w.Dry != 0 || !w.GoesOn() {
		t.Fatalf("after something new: %+v", w)
	}
	// Two steps that end without a word end the work, and until then the last
	// message stands in for the notes.
	step(t, w, noon, nil, Ended{Well: true, Last: "I read three pages about labels."})
	if !w.GoesOn() || w.Next != "Look again." || !strings.Contains(w.Notes, "three pages about labels") {
		t.Fatalf("after a step without a word: %+v", w)
	}
	step(t, w, noon, nil, Ended{Well: true})
	if w.State != agentproto.OwnWorkGivenUp || w.Result == "" {
		t.Fatalf("after two: %+v", w)
	}
}

func TestStepsThatBreakOff(t *testing.T) {
	w, at := piece(), noon
	for i, wait := range retries {
		step(t, w, at, nil, Ended{Why: "usage limit"})
		if w.State != agentproto.OwnWorkResting || w.UntilMs != at.Add(wait).UnixMilli() || len(w.Steps) != 0 || w.Next != "Look at five shops." || w.Count != 0 {
			t.Fatalf("after break %d: %+v", i+1, w)
		}
		at = at.Add(wait)
	}
	step(t, w, at, nil, Ended{Why: "usage limit"})
	if w.State != agentproto.OwnWorkGivenUp || !strings.Contains(w.Result, "usage limit") {
		t.Fatalf("after the last try: %+v", w)
	}
	// One that had said how it goes on did what it was for.
	w = piece()
	step(t, w, noon, &Keep{Next: text("On."), Brought: text("Something.")}, Ended{Why: "gone"})
	if w.State != agentproto.OwnWorkOpen || w.Next != "On." || w.Failed != 0 {
		t.Fatalf("a step that broke off at its last word: %+v", w)
	}
	// One that somebody stopped is not started again.
	step(t, w, noon, &Keep{Next: text("On."), Brought: text("Something.")}, Ended{Stopped: true})
	if w.State != agentproto.OwnWorkGivenUp {
		t.Fatalf("after a stop: %+v", w)
	}
}

func TestKeepIsChecked(t *testing.T) {
	w := piece()
	if err := Say(w, Keep{Next: text("On.")}, noon); err == nil {
		t.Fatal("a word without a step was taken")
	}
	Begin(w, noon)
	for name, in := range map[string]Keep{
		"finished without a result": {End: text(agentproto.OwnWorkFinished)},
		"given up without a reason": {End: text(agentproto.OwnWorkGivenUp)},
		"another end":               {End: text("paused"), Reason: text("x")},
		"both":                      {End: text(agentproto.OwnWorkGivenUp), Reason: text("x"), Next: text("On.")},
		"a time without a step":     {Until: noon.Add(time.Hour)},
		"too far off":               {Next: text("On."), Until: noon.AddDate(0, 0, 40)},
	} {
		if err := Say(w, in, noon); err == nil || w.Kept != nil {
			t.Errorf("%s was taken: %+v", name, w.Kept)
		}
	}
	// The last word counts, and one that waits for a session does not wait forever.
	if err := Say(w, Keep{End: text(agentproto.OwnWorkGivenUp), Reason: text("They did it.")}, noon); err != nil {
		t.Fatal(err)
	}
	if err := Say(w, Keep{Next: text("On."), Brought: text("x"), Session: "s9"}, noon); err != nil {
		t.Fatal(err)
	}
	End(w, Ended{Well: true}, noon)
	if w.State != agentproto.OwnWorkResting || w.Session != "s9" || !Due(*w, noon.Add(sessionRest)) {
		t.Fatalf("it waits for a session: %+v", w)
	}
	w = piece()
	for range maxSteps - 1 {
		step(t, w, noon, &Keep{Next: text("On."), Brought: text("x")}, Ended{Well: true})
	}
	Begin(w, noon)
	if err := Say(w, Keep{Next: text("On."), Brought: text("x")}, noon); err != errTooLong {
		t.Fatalf("it never has to end: %v", err)
	}
}

// Whatever steps do, the work is always either over, waiting for a time that
// comes, or due.
func TestWorkNeverHangs(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w, at := piece(), noon
		for range rapid.IntRange(1, 60).Draw(t, "steps") {
			if !w.GoesOn() {
				if w.EndMs == 0 || w.Result == "" || w.UntilMs != 0 || Due(*w, at.AddDate(1, 0, 0)) {
					t.Fatalf("over, but not at rest: %+v", w)
				}
				if !rapid.Bool().Draw(t, "they want more") {
					return
				}
				Hear(w, "More.")
			}
			if !Due(*w, at) {
				at = time.UnixMilli(w.UntilMs).In(at.Location())
				if !Due(*w, at) || at.Sub(noon) > 80*longestRest {
					t.Fatalf("its time never comes: %+v", w)
				}
			}
			Begin(w, at)
			for range rapid.IntRange(0, 3).Draw(t, "words") {
				in := Keep{}
				if rapid.Bool().Draw(t, "brought") {
					in.Brought = text(rapid.SampledFrom([]string{"", "x"}).Draw(t, "what"))
				}
				if rapid.Bool().Draw(t, "next") {
					in.Next = text("On.")
				}
				if rapid.Bool().Draw(t, "end") {
					in.End, in.Reason = text(rapid.SampledFrom([]string{agentproto.OwnWorkFinished, agentproto.OwnWorkGivenUp}).Draw(t, "how")), text("y")
				}
				if rapid.Bool().Draw(t, "later") {
					in.Until = at.Add(time.Duration(rapid.IntRange(1, 800).Draw(t, "hours")) * time.Hour)
				}
				_ = Say(w, in, at)
			}
			End(w, Ended{Well: rapid.Bool().Draw(t, "well"), Stopped: rapid.IntRange(0, 9).Draw(t, "stop") == 0, Why: "z"}, at)
			if w.StepMs != 0 || len(w.Steps) > keptSteps || w.Count > maxSteps+1 {
				t.Fatalf("after a step: %+v", w)
			}
		}
	})
}

func TestQuestion(t *testing.T) {
	shop := agentproto.Interest{ID: "care-1", Subject: "My shop", About: "returns cost too much time", Kind: agentproto.InterestProject, State: agentproto.InterestActive,
		Quotes: []agentproto.InterestQuote{{Text: "returns again...", AtMs: noon.AddDate(0, 0, -1).UnixMilli()}}, Days: []string{"2026-12-18", "2026-12-19"},
		Work: []agentproto.InterestWork{{Title: "Labels", State: agentproto.OwnWorkFinished, Result: "Three printers compared", How: agentproto.BotTakenUseful, MadeMs: noon.AddDate(0, 0, -5).UnixMilli()}}}
	q := Question(Look{Name: "Scout", Label: "Researcher.", About: "Knows shops.", From: botinterests.List{shop, {ID: "care-2", Subject: "Trip", State: agentproto.InterestActive}},
		Others: []string{"- Garden: Plants for shade"}, Going: []string{"- 12-20 11:00 Fix the cart (shop), at work now"}, Lang: "English", Now: noon})
	for _, want := range []string{
		"1. My shop: returns cost too much time (project, came up on 2 days, last 2026-12-19)", `2026-12-19 they wrote: "returns again..."`,
		"Tried 2026-12-15: Labels: Three printers compared (they called it useful)", "2. Trip", "- Garden: Plants for shade", "- 12-20 11:00 Fix the cart (shop), at work now",
		"You are Scout, Researcher. Choose what fits you.", `Write "title" in English.`,
	} {
		if !strings.Contains(q, want) {
			t.Errorf("the question lacks %q:\n%s", want, q)
		}
	}
}

func TestParseChoice(t *testing.T) {
	c, ok := ParseChoice("Sure:\n```json\n{\"number\": 2, \"title\": \"Returns\", \"goal\": \"A table\", \"first_step\": \"Look\", \"why\": \"It costs time\"}\n```", 2)
	if !ok || c != (Choice{Number: 1, Title: "Returns", Goal: "A table", First: "Look", Why: "It costs time"}) {
		t.Errorf("choice = %+v, %v", c, ok)
	}
	if c, ok := ParseChoice(`{"nothing": "They are on all of it."}`, 2); !ok || c.Nothing != "They are on all of it." {
		t.Errorf("nothing = %+v, %v", c, ok)
	}
	for _, out := range []string{"", "I would take 2.", `{"number": 3, "goal": "x"}`, `{"number": 1}`, `{"nothing": ""}`} {
		if c, ok := ParseChoice(out, 2); ok {
			t.Errorf("%q was read as %+v", out, c)
		}
	}
	if c, ok := ParseChoice(fmt.Sprintf(`{"number": 1, "goal": %q}`, strings.Repeat("long ", 200)), 1); !ok || c.Title == "" || c.First == "" || len(c.Goal) > maxGoal+3 {
		t.Errorf("a choice with gaps = %+v, %v", c, ok)
	}
}
