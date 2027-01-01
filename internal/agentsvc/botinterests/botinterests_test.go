package botinterests

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botrt"
)

var (
	zone = time.FixedZone("CST", 8*3600)
	noon = time.Date(2026, 12, 20, 12, 0, 0, 0, zone)
)

func (l List) find(id string) int {
	return slices.IndexFunc(l, func(it agentproto.Interest) bool { return it.ID == id })
}

func day(n int) time.Time { return noon.AddDate(0, 0, n) }

func word(at time.Time, text string) Word {
	return Word{Device: "mac", UserWord: agentproto.UserWord{AtMs: at.UnixMilli(), Text: text, SessionID: "s1", Title: "A chat"}}
}

func toBot(at time.Time, bot, text string) Word {
	w := word(at, text)
	w.BotID, w.SessionID = bot, "chat of "+bot
	return w
}

// answer is what a model says about messages, given to the rules as it would
// be in a night, and the list after that.
func answer(t *testing.T, l List, words []Word, now time.Time, ops ...map[string]any) List {
	t.Helper()
	raw, err := json.Marshal(ops)
	if err != nil {
		t.Fatal(err)
	}
	changes, ok := Parse("Here you are:\n```json\n"+string(raw)+"\n```", len(l), len(words))
	if !ok {
		t.Fatalf("the answer %s was not read", raw)
	}
	n := 0
	changed := Apply(l, changes, words, now, func() string { n++; return fmt.Sprintf("new%d-%d", len(l), n) })
	out := slices.Clone(l)
	for _, c := range changed {
		if i := out.find(c.ID); i >= 0 {
			if c.ChangedMs <= out[i].ChangedMs {
				t.Errorf("%q changed without a later time", c.Subject)
			}
			out[i] = c
		} else {
			out = append(out, c)
		}
	}
	return out
}

func said(quote string, messages ...int) []map[string]any {
	var out []map[string]any
	for _, m := range messages {
		out = append(out, map[string]any{"message": m, "quote": quote})
	}
	return out
}

// Kong keeps the user's words and nothing they passed on that could hurt them.
func TestKeep(t *testing.T) {
	for in, want := range map[string]string{
		"The  settings are\nburied too deep": "The settings are\nburied too deep",
		"ok":                                 "",
		"Why does this fail?\n```\npanic: nil map\n```\nIt fails again": "Why does this fail?\nIt fails again",
		"Use this please\npassword: hunter22\nand go on with it":        "Use this please\nand go on with it",
		"write to jo.doe@example.com about the plan":                    "write to (address) about the plan",
		"see https://example.com/a/b?token=abcdef&x=1#top for the list": "see https://example.com/a/b for the list",
		"call me at +86 138 1234 5678 when it is done":                  "call me at (number) when it is done",
		"it has been slow since 2026-12-30 21:14":                       "it has been slow since 2026-12-30 21:14",
	} {
		if got := Keep(in); got != want {
			t.Errorf("Keep(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	long := "I want this first. " + strings.Repeat("log line ", 400) + "And this last."
	got := Keep(long)
	if len([]rune(got)) > keptHead+keptTail+5 || !strings.HasPrefix(got, "I want this first.") || !strings.HasSuffix(got, "And this last.") {
		t.Errorf("a long message became %d runes: %.40q … %q", len([]rune(got)), got, got[len(got)-20:])
	}
}

// One mention is no interest. The second day makes it one, on the same day it
// stays unseen however often they said it.
func TestTwoDaysMakeAnInterest(t *testing.T) {
	words := []Word{word(day(0), "总觉得这颗头不像中国人"), word(day(0).Add(time.Hour), "这个头还是不像")}
	l := answer(t, nil, words, day(1), map[string]any{"op": "add", "subject": "游戏主角的脸", "about": "要像中国人", "kind": "worry", "said": said("不像中国人", 1, 2)})
	if len(l) != 1 || l[0].State != agentproto.InterestNoticed || l[0].Shown("b1") || len(l[0].Days) != 1 {
		t.Fatalf("after one day: %+v", l)
	}
	if q := l[0].Quotes; len(q) != 2 || q[0].Text != "不像中国人" || q[1].Text != "这个头还是不像" || q[0].Device != "mac" || q[0].SessionID != "s1" {
		t.Fatalf("quotes = %+v", q)
	}
	l = answer(t, l, []Word{word(day(3), "脸还是很糊的感觉啊")}, day(4), map[string]any{"op": "seen", "number": 1, "said": said("很糊的感觉", 1), "about": "要像中国人，也要清楚"})
	if l[0].State != agentproto.InterestActive || !l[0].Shown("b1") || len(l[0].Days) != 2 || l[0].About != "要像中国人，也要清楚" {
		t.Fatalf("after the second day: %+v", l[0])
	}
	// The same again says nothing new, and changes nothing.
	again := answer(t, l, []Word{word(day(3), "脸还是很糊的感觉啊")}, day(5), map[string]any{"op": "seen", "number": 1, "said": said("很糊的感觉", 1)})
	if !Same(again[0], l[0]) {
		t.Fatalf("read twice it became %+v", again[0])
	}
	// Two days in one night are enough, and an evening after midnight is one.
	late := time.Date(2026, 12, 20, 23, 0, 0, 0, zone)
	l = answer(t, nil, []Word{word(late, "the map is too small"), word(late.Add(3*time.Hour), "that map is too small")}, day(4),
		map[string]any{"op": "add", "subject": "The map", "said": said("", 1, 2)})
	if l[0].State != agentproto.InterestNoticed || l[0].Kind != agentproto.InterestTopic {
		t.Fatalf("one evening counted as %v", l[0].Days)
	}
	l = answer(t, nil, []Word{word(day(0), "the map is too small"), word(day(2), "that map is too small")}, day(4),
		map[string]any{"op": "add", "subject": "The map", "said": []int{1, 2}})
	if l[0].State != agentproto.InterestActive {
		t.Fatalf("two days did not count: %+v", l[0])
	}
}

// The user's word wins over whatever a model says.
func TestTheUserDecides(t *testing.T) {
	now := day(5)
	mine := func(state string) agentproto.Interest {
		return agentproto.Interest{ID: "a", Subject: "My words", About: "as I say", Kind: "plan", State: state, ByUser: true, Worded: true, MadeMs: 1, ChangedMs: day(2).UnixMilli(), UserMs: day(2).UnixMilli()}
	}
	seen := map[string]any{"op": "seen", "number": 1, "subject": "Other words", "about": "as the model says", "kind": "topic", "said": said("", 1)}
	rest := map[string]any{"op": "rest", "number": 1, "said": said("", 1)}
	later := []Word{word(day(3), "again about that plan of mine")}
	earlier := []Word{word(day(1), "the plan is done, thanks")}

	got := answer(t, List{mine(agentproto.InterestActive)}, later, now, seen)[0]
	if got.Subject != "My words" || got.About != "as I say" || got.Kind != "plan" || len(got.Quotes) != 1 {
		t.Errorf("a model reworded it: %+v", got)
	}
	if got := answer(t, List{mine(agentproto.InterestResting)}, later, now, seen)[0]; got.State != agentproto.InterestResting {
		t.Errorf("one they put to rest woke up")
	}
	if got := answer(t, List{mine(agentproto.InterestActive)}, earlier, now, rest)[0]; got.State != agentproto.InterestActive {
		t.Errorf("a message from before they chose rested it")
	}
	if got := answer(t, List{mine(agentproto.InterestActive)}, []Word{word(day(4), "the plan is done, thanks")}, now, rest)[0]; got.State != agentproto.InterestResting || got.ByUser {
		t.Errorf("their own later word did not rest it: %+v", got)
	}
	// What they removed stays away, called by its number or added again.
	gone := List{mine(agentproto.InterestRemoved)}
	got2 := answer(t, gone, later, now, seen, map[string]any{"op": "add", "subject": "my words.", "said": said("", 1)})
	if len(got2) != 1 || !Same(got2[0], gone[0]) {
		t.Errorf("a removed one came back: %+v", got2)
	}
}

// A finished thing rests, sleeps through what they wrote before, and wakes
// when they begin again.
func TestRestAndWake(t *testing.T) {
	words := []Word{word(day(0), "the build is slow"), word(day(1), "the build is slow again"), word(day(2), "the build is fast now, good")}
	l := answer(t, nil, words, day(3),
		map[string]any{"op": "add", "subject": "A fast build", "said": said("", 1, 2)})
	l = answer(t, l, words, day(3), map[string]any{"op": "rest", "number": 1, "said": said("fast now, good", 3)})
	if l[0].State != agentproto.InterestResting || !l[0].Shown("") || l[0].Quotes[len(l[0].Quotes)-1].Text != "fast now, good" {
		t.Fatalf("not at rest: %+v", l[0])
	}
	old := answer(t, l, []Word{word(day(1).Add(2*time.Hour), "that build takes ages")}, day(4), map[string]any{"op": "seen", "number": 1, "said": said("", 1)})
	if old[0].State != agentproto.InterestResting {
		t.Fatal("a message from before the end woke it")
	}
	l = answer(t, l, []Word{word(day(6), "the build is slow once more")}, day(7), map[string]any{"op": "seen", "number": 1, "said": said("", 1)})
	if l[0].State != agentproto.InterestActive {
		t.Fatal("it did not wake up")
	}
	// Nothing rests when they wrote about it after they called it done.
	both := []Word{word(day(8), "it is fine now"), word(day(9), "no, slow again")}
	l = answer(t, l, both, day(10), map[string]any{"op": "seen", "number": 1, "said": said("", 2)}, map[string]any{"op": "rest", "number": 1, "said": said("", 1)})
	if l[0].State != agentproto.InterestActive {
		t.Fatal("it rests although they went on about it")
	}
}

// What they tell a Bot about their health stays with that Bot, and what they
// tell nobody stays out.
func TestPersonalStaysWithItsBot(t *testing.T) {
	words := []Word{toBot(day(0), "b1", "I sleep badly these days"), toBot(day(1), "b1", "slept badly again"), word(day(1), "the doctor report, read it for me"), toBot(day(2), "b2", "my back hurts")}
	l := answer(t, nil, words, day(3),
		map[string]any{"op": "add", "subject": "Sleeping better", "personal": true, "said": said("", 1, 2, 3, 4)},
		map[string]any{"op": "add", "subject": "The report", "personal": true, "said": said("", 3)})
	if len(l) != 1 || l[0].BotID != "b1" || len(l[0].Days) != 2 || !l[0].Shown("b1") || l[0].Shown("b2") || l[0].Shown("") {
		t.Fatalf("list = %+v", l)
	}
	if Lines(l, "b2", 600) != "" || !strings.Contains(Lines(l, "b1", 600), "Sleeping better") {
		t.Fatal("another Bot reads it, or its own does not")
	}
	// Words from elsewhere never go into it.
	got := answer(t, l, []Word{word(day(4), "tired today")}, day(5), map[string]any{"op": "seen", "number": 1, "said": said("", 1)})
	if !Same(got[0], l[0]) {
		t.Fatalf("it took words from another chat: %+v", got[0])
	}
}

// Two entries about the same thing become one, and the user's own stays.
func TestSame(t *testing.T) {
	a := agentproto.Interest{ID: "a", Subject: "Menu", State: agentproto.InterestNoticed, Days: []string{"2026-12-18"}, MadeMs: 5, ChangedMs: 5, Quotes: []agentproto.InterestQuote{{Text: "x", AtMs: 5}}}
	b := agentproto.Interest{ID: "b", Subject: "The menus", State: agentproto.InterestNoticed, Days: []string{"2026-12-19"}, MadeMs: 6, ChangedMs: 6, Quotes: []agentproto.InterestQuote{{Text: "y", AtMs: 6}}}
	l := answer(t, List{a, b}, []Word{word(day(0), "menus again")}, day(1), map[string]any{"op": "same", "number": 1, "into": 2})
	if l[0].State != agentproto.InterestGone || l[1].State != agentproto.InterestActive || len(l[1].Quotes) != 2 || l[1].MadeMs != 5 {
		t.Fatalf("list = %+v", l)
	}
	a.UserMs, a.State, a.Worded = 9, agentproto.InterestActive, true
	l = answer(t, List{a, b}, []Word{word(day(0), "menus again")}, day(1), map[string]any{"op": "same", "number": 1, "into": 2})
	if l[0].State != agentproto.InterestActive || l[1].State != agentproto.InterestGone || len(l[0].Days) != 2 {
		t.Fatalf("the user's own went into the other: %+v", l)
	}

	// Two pieces of one bigger thing get its name, unless the user named what
	// stays.
	wider := map[string]any{"op": "same", "number": 1, "into": 2, "subject": "The app is easy to use", "about": "Menus that say what they do."}
	a.UserMs, a.State, a.Worded = 0, agentproto.InterestNoticed, false
	l = answer(t, List{a, b}, []Word{word(day(0), "menus again")}, day(1), wider)
	if l[1].Subject != "The app is easy to use" || l[1].About != "Menus that say what they do." || l[0].State != agentproto.InterestGone {
		t.Fatalf("list = %+v", l)
	}
	b.UserMs, b.State, b.Worded = 9, agentproto.InterestActive, true
	if l = answer(t, List{a, b}, []Word{word(day(0), "menus again")}, day(1), wider); l[1].Subject != "The menus" || l[1].About != "" {
		t.Fatalf("the user's words were changed: %+v", l[1])
	}
}

func TestAge(t *testing.T) {
	now := day(100)
	ago := func(days int) int64 { return now.AddDate(0, 0, -days).UnixMilli() }
	at := func(id, state string, days int, byUser bool) agentproto.Interest {
		return agentproto.Interest{ID: id, Subject: id, State: state, MadeMs: ago(days), ChangedMs: ago(days), UserMs: map[bool]int64{true: ago(days)}[byUser], ByUser: byUser}
	}
	l := List{
		at("active new", agentproto.InterestActive, 13, false), at("active old", agentproto.InterestActive, 15, false), at("active mine", agentproto.InterestActive, 80, true),
		at("noticed new", agentproto.InterestNoticed, 5, false), at("noticed old", agentproto.InterestNoticed, 15, false),
		at("resting new", agentproto.InterestResting, 50, false), at("resting old", agentproto.InterestResting, 91, false), at("resting mine", agentproto.InterestResting, 200, true),
		at("removed", agentproto.InterestRemoved, 300, true), at("gone new", agentproto.InterestGone, 10, false), at("gone old", agentproto.InterestGone, 61, false),
	}
	changed, drop := Age(l, now)
	got := map[string]string{}
	for _, it := range changed {
		got[it.ID] = it.State
	}
	want := map[string]string{"active old": agentproto.InterestResting, "noticed old": agentproto.InterestGone, "resting old": agentproto.InterestGone}
	if fmt.Sprint(got) != fmt.Sprint(want) || !slices.Equal(drop, []string{"gone old"}) {
		t.Fatalf("changed %v, dropped %v", got, drop)
	}
	many := List{}
	for i := range maxActive + 3 {
		many = append(many, at(fmt.Sprintf("a%03d", i), agentproto.InterestActive, 1, false))
	}
	if changed, _ := Age(many, now); len(changed) != 3 {
		t.Fatalf("%d of too many rest", len(changed))
	}
}

// Copies on two computers become the same, whoever gets the other's first, and
// a change of the user survives what Kong learned without knowing of it.
func TestMergeConverges(t *testing.T) {
	gen := rapid.Custom(func(t *rapid.T) agentproto.Interest {
		it := agentproto.Interest{
			ID: "a", Subject: rapid.SampledFrom([]string{"one", "two"}).Draw(t, "subject"), Kind: "topic",
			State:  rapid.SampledFrom([]string{agentproto.InterestNoticed, agentproto.InterestActive, agentproto.InterestResting, agentproto.InterestRemoved, agentproto.InterestGone}).Draw(t, "state"),
			MadeMs: rapid.Int64Range(1, 3).Draw(t, "made"), ChangedMs: rapid.Int64Range(3, 8).Draw(t, "changed"), UserMs: rapid.Int64Range(0, 3).Draw(t, "user"),
		}
		it.ByUser = it.UserMs > 0 && rapid.Bool().Draw(t, "by user")
		for range rapid.IntRange(0, 7).Draw(t, "quotes") {
			q := agentproto.InterestQuote{Text: rapid.SampledFrom([]string{"x", "y", "z"}).Draw(t, "text"), AtMs: rapid.Int64Range(1, 9).Draw(t, "at")}
			it.Quotes, it.Days = append(it.Quotes, q), append(it.Days, fmt.Sprintf("2026-12-%02d", q.AtMs))
		}
		for range rapid.IntRange(0, 9).Draw(t, "work") {
			made := rapid.Int64Range(1, 9).Draw(t, "work made")
			it.Work = mergeWork(it.Work, []agentproto.InterestWork{{ID: fmt.Sprint("w", made), MadeMs: made,
				State: rapid.SampledFrom([]string{agentproto.OwnWorkOpen, agentproto.OwnWorkFinished}).Draw(t, "work state"), ChangedMs: rapid.Int64Range(1, 4).Draw(t, "work changed")}})
		}
		it.Quotes, it.Days = trimQuotes(it.Quotes), trimDays(it.Days)
		if !lives(it) {
			it.Quotes, it.Days, it.Work = nil, nil, nil
		}
		return it
	})
	rapid.Check(t, func(t *rapid.T) {
		a, b, c := gen.Draw(t, "a"), gen.Draw(t, "b"), gen.Draw(t, "c")
		ab, ba := Merge(a, b), Merge(b, a)
		if !Same(ab, ba) {
			t.Fatalf("the order matters:\n%+v\n%+v", ab, ba)
		}
		if !Same(Merge(ab, a), ab) || !Same(Merge(ab, b), ab) || !Same(Merge(a, a), a) {
			t.Fatalf("a copy that is known already changed %+v", ab)
		}
		if a.UserMs > b.UserMs && (ab.State != a.State || ab.Subject != a.Subject || ab.ByUser != a.ByUser) {
			t.Fatalf("the user's choice got lost: %+v and %+v became %+v", a, b, ab)
		}
		// Three computers that give each other their copies end with the same.
		x, y, z := a, b, c
		for range 3 {
			x, y, z = Merge(x, y), Merge(y, z), Merge(z, x)
		}
		if !Same(x, y) || !Same(y, z) {
			t.Fatalf("they differ:\n%+v\n%+v\n%+v", x, y, z)
		}
	})
}

// Every interest is named before any is explained, and the budget holds.
func TestLines(t *testing.T) {
	var l List
	for i := range 14 {
		l = append(l, agentproto.Interest{ID: fmt.Sprint(i), Subject: fmt.Sprintf("要做好的第%d件事情", i), About: strings.Repeat("说明", 20), State: agentproto.InterestActive, MadeMs: int64(100 - i)})
	}
	l = append(l, agentproto.Interest{ID: "r", Subject: "at rest", State: agentproto.InterestResting, MadeMs: 500})
	got := Lines(l, "", 600)
	if n := botrt.Tokens(got); n > 600 {
		t.Fatalf("%d tokens", n)
	}
	lines := strings.Split(got, "\n")
	if len(lines) != 14 || !strings.HasPrefix(lines[0], "- 要做好的第0件事情: 说明") || strings.Contains(lines[13], "说明") || strings.Contains(got, "at rest") {
		t.Fatalf("lines:\n%s", got)
	}
	if Lines(nil, "", 600) != "" {
		t.Fatal("something about nothing")
	}
}

// The question holds the list, the messages, and what they removed, and
// nothing of what is gone.
func TestPrompt(t *testing.T) {
	l := List{
		{ID: "a", Subject: "Kong 简单好用", About: "别藏太深", Kind: "project", State: agentproto.InterestActive, MadeMs: day(-1).UnixMilli()},
		{ID: "b", Subject: "Merged away", State: agentproto.InterestGone},
		{ID: "c", Subject: "Chess", State: agentproto.InterestRemoved},
	}
	w := word(day(0), "这个设置藏得太深了，我根本找不到")
	w.Project = "Kong"
	p := Prompt(l, []Word{w, toBot(day(0), "b1", "今天有点累")}, "", day(1))
	for _, want := range []string{"1. Kong 简单好用: 别藏太深 (project, last 2026-12-19)", "3. Chess (not wanted)", "# A chat (project Kong)\n[1] 12-20 12:00: 这个设置", "# with their assistant\n[2] 12-20 12:00: 今天有点累", `in Chinese`} {
		if !strings.Contains(p, want) {
			t.Errorf("the question has no %q:\n%s", want, p[len(rules):])
		}
	}
	if strings.Contains(p, "Merged away") {
		t.Error("the question lists what is gone")
	}
	if p := Prompt(nil, []Word{word(day(0), "why is it slow every day")}, "", day(1)); !strings.Contains(p, "The list: empty.") || strings.Contains(p, "Write every \"subject\" and \"about\" in") {
		t.Errorf("an empty list in English: %s", p[len(rules):])
	}
}

// An answer that points nowhere, copies a secret, or is no list does no harm.
func TestParse(t *testing.T) {
	if _, ok := Parse("I could not find anything.", 1, 1); ok {
		t.Error("no list counts as an answer")
	}
	if c, ok := Parse("[]", 1, 1); !ok || len(c) != 0 {
		t.Error("an empty list is an answer")
	}
	c, ok := Parse(`[
		{"op":"seen","number":9,"said":[1]}, {"op":"seen","number":1,"said":[9]}, {"op":"add","subject":"no evidence"},
		{"op":"add","subject":"the api key is sk-abcdefghijklmnop","said":[1]}, {"op":"same","number":1,"into":5}, {"op":"dance"}, 7,
		{"op":"add","subject":" Good  one ","kind":"hobby","said":[{"message":1,"quote":"q"},{"message":0}]}
	]`, 1, 1)
	if !ok || len(c) != 1 || c[0].Subject != "Good one" || c[0].Kind != agentproto.InterestTopic || len(c[0].Said) != 1 {
		t.Errorf("read %+v", c)
	}
	// One broken change costs only itself.
	c, ok = Parse("Here it is:\n[\n"+`{"op":"add","subject":"One","said":[1]},
		{"op":"add","subject":"Two","said":[{"message":1,"quote":"they said "stop" twice"}]},
		{"op":"add","subject":"Three","said":[1]}
	]`+"\nDone.", 1, 1)
	if !ok || len(c) != 2 || c[0].Subject != "One" || c[1].Subject != "Three" {
		t.Errorf("read %+v from a broken answer", c)
	}
	if _, ok := Parse(`[{"op":"add","subject":"cut of`, 1, 1); ok {
		t.Error("an answer that breaks off at once counts")
	}
}

// A list that grew too long is asked to become shorter.
func TestPromptAsksForAShortList(t *testing.T) {
	l := make(List, roomyList+1)
	for i := range l {
		l[i] = agentproto.Interest{ID: string(rune('a' + i)), Subject: "Thing", State: agentproto.InterestActive}
	}
	long := "The list has 21 active entries now"
	if q := Prompt(l, []Word{word(day(0), "hello there")}, "", day(1)); !strings.Contains(q, long) {
		t.Errorf("a long list is not mentioned: %s", q[len(q)-400:])
	}
	l[0].State = agentproto.InterestResting
	if q := Prompt(l, []Word{word(day(0), "hello there")}, "", day(1)); strings.Contains(q, "active entries now") {
		t.Error("a list of the right length is asked to become shorter")
	}
}

func TestBatches(t *testing.T) {
	var words []Word
	for i := range 50 {
		words = append(words, word(day(0).Add(-time.Duration(i)*time.Minute), strings.Repeat("字", 500)))
	}
	bs := Batches(words, 5_000)
	n, last := 0, int64(0)
	for _, b := range bs {
		tokens := 0
		for _, w := range b {
			if w.AtMs < last {
				t.Fatal("not in order")
			}
			last = w.AtMs
			tokens += botrt.Tokens(clip(w.Text, maxReadRunes)) + wordHeadTokens
		}
		if tokens > 5_000 {
			t.Fatalf("a part has %d tokens", tokens)
		}
		n += len(b)
	}
	if n != 50 || len(bs) != 4 {
		t.Fatalf("%d messages in %d parts", n, len(bs))
	}
}
