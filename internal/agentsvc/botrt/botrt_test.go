package botrt

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
)

func TestTokensErrOnTheHighSide(t *testing.T) {
	if got := Tokens("abcdefgh"); got != 2 {
		t.Fatalf("eight Latin letters = %d tokens, want 2", got)
	}
	if got := Tokens("你好世界"); got != 4 {
		t.Fatalf("four Chinese characters = %d tokens, want 4", got)
	}
	if Tokens("") != 0 {
		t.Fatal("nothing takes tokens")
	}
}

func TestCutKeepsWholeLinesFromTheRightEnd(t *testing.T) {
	text := "one one one one\ntwo two two two\nthree three three"
	head, cut := Cut(text, 9, false)
	if !cut || head != "one one one one" {
		t.Fatalf("the start = %q, %v", head, cut)
	}
	tail, cut := Cut(text, 9, true)
	if !cut || tail != "three three three" {
		t.Fatalf("the end = %q, %v", tail, cut)
	}
	if same, cut := Cut(text, 1000, false); cut || same != text {
		t.Fatal("a text that fits was cut")
	}
	// One line longer than the room is cut inside the line.
	if got, cut := Cut(strings.Repeat("x", 400), 10, false); !cut || utf8.RuneCountInString(got) != 10 {
		t.Fatalf("one long line = %d characters, %v", utf8.RuneCountInString(got), cut)
	}
}

// Whatever the files hold, every group stays within its share, so a
// conversation begins within what it may cost.
func TestFitKeepsEveryGroupWithinItsBudget(t *testing.T) {
	long := strings.Repeat("A fact about the user that goes on for a while.\n", 2000)
	groups := []Group{
		{Name: "files", Budget: BudgetFiles, Parts: []Part{
			{Title: "You are Scout."},
			{Title: "## USER.md", Body: long},
			{Title: "## AGENTS.md", Body: long},
		}},
		{Name: "memory", Budget: BudgetMemory, Parts: []Part{{Title: "## MEMORY.md", Body: long}, {Title: "People", Body: long, Whole: true}}},
		{Name: "desk", Budget: BudgetDesk, Parts: []Part{{Title: "Your routines:", Body: "- Morning brief"}, {Title: "Nothing here:", Body: ""}}},
		{Name: "before", Budget: BudgetTalk, Parts: []Part{{Title: "The last messages:", Body: long + "the newest line", KeepEnd: true}}},
	}
	parts := Fit(groups)
	total := TokensOf(parts)
	if limit := BudgetFiles + BudgetMemory + BudgetDesk + BudgetTalk; total > limit {
		t.Fatalf("the parts take %d tokens, over the %d they may", total, limit)
	}
	all := strings.Join(parts, "\n\n")
	for _, want := range []string{"You are Scout.", "## USER.md", "Your routines:\n- Morning brief", "Nothing here:", "the newest line", "Cut here", "Left out for room"} {
		if !strings.Contains(all, want) {
			t.Fatalf("the parts miss %q", want)
		}
	}
	if strings.Contains(all, "\n\n\n") {
		t.Fatal("a part holds a blank line")
	}
	// What is short stays as it is, word for word.
	if got := Fit([]Group{{Budget: 100, Parts: []Part{{Title: "Now: Monday."}}}}); len(got) != 1 || got[0] != "Now: Monday." {
		t.Fatalf("a short part = %q", got)
	}
	if BudgetStart != 16_000 {
		t.Fatalf("a conversation begins with %d tokens, want 16,000", BudgetStart)
	}
}

func TestHeaderSaysWhatIsNewAndWhatIsOlder(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	yesterday := time.Date(2026, 12, 13, 18, 20, 0, 0, time.UTC)
	for _, c := range []struct {
		fresh, older int
		last         time.Time
		want         string
	}{
		{12, 340, yesterday, "12 messages new; 340 older, last read yesterday at 18:20."},
		{1, 0, now.Add(-10 * time.Minute), "1 message new; 0 older, last read 10 min ago."},
		{0, 340, yesterday, "Nothing new since you last read this, yesterday at 18:20. 340 older, which come when you ask for them."},
		{20, 980, time.Time{}, "You have not read this before: the newest 20 messages below; 980 older, which come when you ask for them."},
		{3, 0, time.Time{}, "You have not read this before: 3 messages."},
	} {
		if got := Header(c.fresh, c.older, c.last, now, "message"); got != c.want {
			t.Errorf("Header(%d, %d) = %q, want %q", c.fresh, c.older, got, c.want)
		}
	}
	if got := When(time.Date(2026, 12, 1, 9, 5, 0, 0, time.UTC), now); got != "on 2026-12-01 at 09:05" {
		t.Errorf("an old time = %q", got)
	}
	if got := When(now.Add(-3*time.Hour), now); got != "today at 07:00" {
		t.Errorf("this morning = %q", got)
	}
}

func TestWhatIsNewInTextAndInVersions(t *testing.T) {
	old := "build 41 passed\nbuild 42 passed\n\nbuild 42 passed"
	now := "build 42 passed\nbuild 42 passed\nbuild 43 failed\nbuild 42 passed"
	if got := strings.Join(NewLines(old, now), "|"); got != "build 43 failed|build 42 passed" {
		t.Fatalf("new lines = %q", got)
	}
	if got := NewLines(now, now); len(got) != 0 {
		t.Fatalf("an unchanged text has new lines: %q", got)
	}
	changed, gone := Changed(map[string]string{"a": "1", "b": "1", "c": "1"}, map[string]string{"a": "1", "b": "2", "d": "1"})
	if strings.Join(changed, ",") != "b,d" || strings.Join(gone, ",") != "c" {
		t.Fatalf("changed %v, gone %v", changed, gone)
	}
	if Reader("bot_1", "") != "bot:bot_1" || Reader("bot_1", "rt_9") != "bot:bot_1/routine:rt_9" {
		t.Fatal("a routine has its own place in everything")
	}
}

func TestSituationFollowsTheReports(t *testing.T) {
	start := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	var tr Tracker
	if sit := tr.Situation(start); sit.Known || sit.Away {
		t.Fatalf("without a report nothing is known, and that is not away: %+v", sit)
	}
	mac := func(at time.Time, idle time.Duration, pace int, subject, title string) {
		tr.Note(Report{
			ClientID: "mac", Device: "MacBook", Focused: true, Here: true, LastInput: at.Add(-idle), Pace: pace, Seen: at,
			Front: agentproto.UserFront{Subject: subject, Title: title},
		})
	}
	mac(start, 0, agentproto.UserPaceSteady, "session:s1", "Fix release script")
	sit := tr.Situation(start)
	if !sit.Known || sit.Away || sit.Break || sit.Device != "MacBook" || sit.On != "session:s1" {
		t.Fatalf("at work: %+v", sit)
	}
	text := sit.Text(start, nil)
	for _, want := range []string{"at MacBook", "Fix release script", "session:s1", "They type steadily"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the situation misses %q: %s", want, text)
		}
	}

	// Input rests for more than a minute: a pause.
	at := start.Add(30 * time.Second)
	mac(at, 90*time.Second, agentproto.UserPaceNone, "session:s1", "Fix release script")
	if sit := tr.Situation(at); !sit.Break || sit.Away {
		t.Fatalf("after 90 seconds without input: %+v", sit)
	}

	// Leaving something they were on for long is a break for two minutes.
	at = start.Add(25 * time.Minute)
	mac(at, 0, agentproto.UserPaceLight, "session:s2", "Docs")
	if sit := tr.Situation(at); !sit.Break || sit.On != "session:s2" {
		t.Fatalf("right after a long stretch: %+v", sit)
	}
	at = at.Add(BreakWindow + time.Second)
	mac(at, 0, agentproto.UserPaceLight, "session:s2", "Docs")
	if sit := tr.Situation(at); sit.Break {
		t.Fatalf("the break is over: %+v", sit)
	}

	// Five minutes without input: nobody is there, and a phone that shows
	// Kong is where they are.
	at = at.Add(time.Minute)
	mac(at, HereFor+time.Second, agentproto.UserPaceNone, "session:s2", "Docs")
	if sit := tr.Situation(at); !sit.Away || !sit.Known {
		t.Fatalf("after five idle minutes: %+v", sit)
	}
	tr.Note(Report{ClientID: "phone", Device: "iPhone", Phone: true, Focused: true, Seen: at, LastInput: at})
	if sit := tr.Situation(at); sit.Away || !sit.Phone || sit.Device != "iPhone" {
		t.Fatalf("with the phone in front: %+v", sit)
	}
	tr.Forget("phone")

	// An app that stopped reporting no longer counts.
	if sit := tr.Situation(at.Add(reportKept + time.Second)); sit.Known {
		t.Fatalf("long after the last report: %+v", sit)
	}
}

// The situation stays within 400 tokens whatever the user did.
func TestSituationTextIsShort(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	var traces []Trace
	for i := range 200 {
		traces = append(traces, Trace{AtMs: now.Add(-time.Duration(200-i) * time.Minute).UnixMilli(), Device: "MacBook", Kind: agentproto.UserTraceOpened, Subject: "session:sess_abcdefghijklmnop", Detail: strings.Repeat("A long title ", 8)})
	}
	sit := Situation{Known: true, Device: "MacBook", On: "session:s1", OnTitle: "Fix"}
	text := sit.Text(now, traces)
	if n := utf8.RuneCountInString(text); n > maxSituationRunes {
		t.Fatalf("the situation has %d characters", n)
	}
	if !strings.Contains(text, "looked at") {
		t.Fatalf("the situation misses what they did: %s", text)
	}
	if got := (Situation{}).Text(now, nil); !strings.Contains(got, "not known") {
		t.Fatalf("nothing known = %q", got)
	}
}
