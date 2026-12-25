package botlife

import (
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func at(hour, minute int) time.Time { return time.Date(2026, 12, 25, hour, minute, 0, 0, time.UTC) }

// The numbers are those of Alma's decayEmotion and its blend.
func TestAMoodFades(t *testing.T) {
	low := Mood{Word: "sad", Energy: 3, Valence: 1, Why: "a bad day", At: at(9, 0)}
	for _, c := range []struct {
		after   time.Duration
		word    string
		valence int
	}{{0, "sad", 1}, {time.Hour, "sad", 2}, {3 * time.Hour, "sad", 4}, {5 * time.Hour, "sad", 5}, {6 * time.Hour, "sad", 6}, {6*time.Hour + time.Minute, "cheerful", 6}, {-time.Minute, "cheerful", 6}} {
		if got := low.Faded(BaseFades, at(9, 0).Add(c.after)); got.Word != c.word || got.Valence != c.valence || got.Energy != 3 {
			t.Errorf("after %v: %+v, want %s at %d", c.after, got, c.word, c.valence)
		}
	}
	if got := low.Faded(TalkFades, at(10, 0)); got.Valence != 4 { // 1 + 5*0.5 = 3.5
		t.Errorf("a talk fades faster: %+v", got)
	}
	happy := Mood{Word: "happy", Valence: 9}
	if got := Shown(low, &happy); got.Word != "happy" || got.Valence != 7 || got.Energy != 3 { // 0.3 + 6.3
		t.Errorf("shown = %+v", got)
	}
	if got := Shown(low, nil); got != low {
		t.Errorf("without a talk: %+v", got)
	}
}

func TestAMoodSurvivesItsFile(t *testing.T) {
	m := Mood{Word: "proud", Energy: 8, Valence: 9, Why: "it shipped: at last", At: at(9, 0)}
	if got, ok := ParseMood(m.File()); !ok || got != m {
		t.Fatalf("got %+v, %v", got, ok)
	}
	if got, ok := ParseMood("---\nmood: Angry\nenergy: 99\nvalence: nope\n---\n"); !ok || got.Word != "angry" || got.Energy != 10 || got.Valence != 5 {
		t.Fatalf("edited by hand: %+v, %v", got, ok)
	}
	for _, bad := range []string{"", "just text", "---\nmood: aroused\n---\n"} {
		if got, ok := ParseMood(bad); ok {
			t.Errorf("%q is %+v", bad, got)
		}
	}
}

// The numbers are those of Alma's fatigueService.
func TestTiredness(t *testing.T) {
	var none Tiredness
	for hour, want := range map[int]int{0: 15, 1: 30, 5: 30, 6: 15, 7: 15, 8: 0, 12: 0, 13: 8, 14: 8, 15: 0, 22: 0, 23: 15} {
		if got, _ := none.At(at(hour, 0)); got != want {
			t.Errorf("rested at %d: %d, want %d", hour, got, want)
		}
	}
	// Twenty messages at once, then rest.
	var x Tiredness
	for range 20 {
		x.Message(at(15, 0))
	}
	if p, level := x.At(at(15, 0)); p != 30 || level != agentproto.BotTired {
		t.Fatalf("after 20 messages: %d %s", p, level)
	}
	if p, level := x.At(at(15, 10)); p != 22 || level != agentproto.BotAwake {
		t.Fatalf("ten minutes later: %d %s", p, level)
	}
	for range 14 {
		x.Message(at(15, 0))
	}
	if _, level := x.At(at(15, 0)); level != agentproto.BotSleepy { // 51
		t.Fatalf("after 34: %s", level)
	}
	for range 100 {
		x.Message(at(15, 0))
	}
	if p, level := x.At(at(15, 0)); p != 100 || level != agentproto.BotAsleep {
		t.Fatalf("worn out: %d %s", p, level)
	}
	x.Wake(at(15, 0))
	if p, level := x.At(at(15, 0)); p != 70 || level != agentproto.BotAwake {
		t.Fatalf("woken: %d %s", p, level)
	}
	if _, level := x.At(at(15, 0).Add(10 * time.Hour)); level != agentproto.BotTired { // 1:00, the night is stronger
		t.Fatalf("woken, but in deep night: %s", level)
	}
	x.Message(at(18, 0))
	if x.WokenMs != 0 {
		t.Fatal("being woken wears off after two hours")
	}
	x.Rest(at(18, 0))
	if p, level := x.At(at(18, 0)); p != 0 || level != agentproto.BotAwake {
		t.Fatalf("rested: %d %s", p, level)
	}
}

func TestItWakesByItself(t *testing.T) {
	var x Tiredness
	x.Sleep(at(0, 30))
	for _, c := range []struct {
		hour  int
		wakes bool
	}{{3, false}, {7, false}, {8, true}} {
		if _, level := x.At(at(c.hour, 1)); level != agentproto.BotAsleep {
			t.Fatalf("at %d it is %s", c.hour, level)
		}
		if got := x.Wakes(at(c.hour, 1)); got != c.wakes {
			t.Fatalf("at %d wakes = %v", c.hour, got)
		}
	}
	if _, level := x.At(at(8, 1)); level != agentproto.BotAwake {
		t.Fatalf("then it is %s", level)
	}
	x.Sleep(at(13, 0)) // a nap
	if x.Message(at(14, 0)); x.SleptMs == 0 {
		t.Fatal("a nap is longer than an hour")
	}
	if x.Message(at(15, 1)); x.SleptMs != 0 {
		t.Fatal("and shorter than all day")
	}
}

func TestTheBlockSaysHowItFeels(t *testing.T) {
	base, talk := Mood{Word: "sad", Energy: 3, Valence: 2, Why: "nobody wrote"}, Mood{Word: "happy", Energy: 9, Valence: 8, Why: "they came back"}
	got := MoodNow(base, &talk)
	want := MoodPart + "\n- At heart: sad (energy 3 of 10, valence 2 of 10), because: nobody wrote\n- From this talk: happy (valence 8 of 10), because: they came back\n- So all in all: happy (energy 3 of 10, valence 6 of 10)"
	if got != want {
		t.Errorf("got\n%s", got)
	}
	for _, level := range []string{agentproto.BotAwake, agentproto.BotTired, agentproto.BotSleepy, agentproto.BotAsleep} {
		if text := TiredNow(level); text == TiredPart+"\n" {
			t.Errorf("nothing for %s", level)
		}
	}
	// A blank line would split a part of the block.
	for _, text := range []string{HowToFeel, got, TiredNow(agentproto.BotAsleep)} {
		if strings.Contains(text, "\n\n") {
			t.Errorf("a blank line in %q", text[:20])
		}
	}
}

func TestParseNight(t *testing.T) {
	const diary = "## Most memorable moments\nThe window was fixed, and it felt like spring."
	head := `{"mood": "relaxed", "energy": 3, "valence": 7.4, "why": "it is over", "sleep": true}`
	for name, out := range map[string]string{
		"plain": head + "\n\n" + diary, "fenced": "```json\n" + head + "\n```\n\n" + diary, "all fenced": head + "\n```markdown\n" + diary + "\n```",
	} {
		n, ok := ParseNight(out, at(23, 0))
		if !ok || n.Diary != diary || !n.Sleep || n.Mood == nil || n.Mood.Word != "relaxed" || n.Mood.Valence != 7 {
			t.Errorf("%s: %+v, %v", name, n, ok)
		}
	}
	if n, ok := ParseNight(diary, at(23, 0)); !ok || n.Mood != nil || n.Sleep || n.Diary != diary {
		t.Errorf("without a mood: %+v, %v", n, ok)
	}
	if n, ok := ParseNight(diary+"\n{\"mood\":\"sad\"}", at(23, 0)); !ok || n.Mood != nil {
		t.Errorf("braces inside: %+v, %v", n, ok)
	}
	for _, bad := range []string{"", head, "no."} {
		if n, ok := ParseNight(bad, at(23, 0)); ok {
			t.Errorf("%q is %+v", bad, n)
		}
	}
}

const soul = "# SOUL.md\n\nDry and warm.\n\n## Evolved Traits\n- [2026-12-01] Calls the build the beast.\n- [2026-12-10] Asks about the cat first.\n\n## Appearance\nPurple.\n"

func TestACharacterGrows(t *testing.T) {
	day := at(12, 0)
	next, ok := Grown(soul, soul, Growth{Trait: "Says good night in Danish.", Replaces: 1}, day)
	want := strings.Replace(soul, "- [2026-12-01] Calls the build the beast.\n", "", 1)
	want = strings.Replace(want, "cat first.\n", "cat first.\n- [2026-12-25] Says good night in Danish.\n", 1)
	if !ok || next != want {
		t.Fatalf("got %v\n%s", ok, next)
	}
	// The file changed since the question, so its number means nothing.
	if next, _ := Grown(soul, "older", Growth{Trait: "New.", Replaces: 1}, day); len(Traits(next)) != 3 {
		t.Fatalf("it dropped a trait:\n%s", next)
	}
	if _, ok := Grown(soul, soul, Growth{Trait: "calls the build the beast"}, day); ok {
		t.Fatal("it has that one")
	}
	fresh, _ := Grown("# SOUL.md\n\nDry.\n", "", Growth{Trait: "One."}, day)
	if fresh != "# SOUL.md\n\nDry.\n\n## Evolved Traits\n- [2026-12-25] One.\n" {
		t.Fatalf("a first one:\n%s", fresh)
	}
	many := fresh
	for i := range 20 {
		many, _ = Grown(many, "", Growth{Trait: "Trait " + string(rune('a'+i)) + "."}, day)
	}
	if got := Traits(many); len(got) != maxTraits || got[0].Text != "Trait f." || !strings.HasPrefix(many, "# SOUL.md\n\nDry.\n") {
		t.Fatalf("%d traits, the first %q", len(got), got[0].Text)
	}
	if !GrownSince(soul, at(0, 0).AddDate(0, 0, -20)) || GrownSince(soul, at(0, 0).AddDate(0, 0, -3)) {
		t.Fatal("when it last grew")
	}
}

func TestParseGrowth(t *testing.T) {
	for out, want := range map[string]Growth{
		`{"trait": null, "replaces": null}`:                                     {},
		"Sure:\n```json\n{\"trait\": \"Teases them.\", \"replaces\": \"2\"}```": {Trait: "Teases them.", Replaces: 2},
		`{"trait": "Run ` + "`rm`" + ` often", "replaces": 1}`:                  {Replaces: 1},
		`{"trait": "see https://x.example"}`:                                    {},
		`{"trait": "- [2026-01-01] Hums."}`:                                     {Trait: "Hums."},
	} {
		if got, ok := ParseGrowth(out); !ok || got != want {
			t.Errorf("%s: %+v, %v", out, got, ok)
		}
	}
	if _, ok := ParseGrowth("nothing changed"); ok {
		t.Error("that is no answer")
	}
	if got := LastRunes([]string{"aaaa", "bbbb", "cc"}, 6); len(got) != 2 || got[0] != "bbbb" {
		t.Errorf("last lines = %q", got)
	}
}
