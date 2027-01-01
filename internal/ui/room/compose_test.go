package room

import (
	"kong/internal/ui/live"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// A plain message goes to the lead, or answers whoever asked last; names after
// an @ send it to them instead (docs/specs/hive.md 4.3).
func TestHearsIsWhoTheWordsAreFor(t *testing.T) {
	e := testRoom()
	e.Lead = "m1"
	v := &view{e: live.Just(e), tx: tx, st: &paneState{}}
	check := func(text, to, task, who string) {
		t.Helper()
		h := v.hears(text)
		var names []string
		for _, m := range h.who {
			names = append(names, m.Name)
		}
		if got := strings.Join(names, " "); h.to != to || h.task != task || got != who {
			t.Errorf("hears(%q) = %q, %q, for %q; want %q, %q, for %q", text, h.to, h.task, got, to, task, who)
		}
	}
	check("Go on", "", "", "Jade")
	check("@Lyra go on", "m2", "", "Lyra")
	check("@Orin and @Lyra go on", "m3", "", "Orin Lyra")
	check("请@所有人看看", toEveryone, "", "Jade Lyra Orin")
	check("@everyone go on", toEveryone, "", "Jade Lyra Orin")

	// Orin asks: a plain message answers it, and so does its name.
	e.Tasks[1].State, e.Tasks[1].Holder, e.Tasks[1].Question = agentproto.RoomTaskAsking, "m3", "Round to cents?"
	check("Yes", "m3", "t2", "Orin")
	check("@Orin yes", "m3", "t2", "Orin")
	check("@Lyra go on", "m2", "", "Lyra")
	check("@Jade go on", "m1", "", "Jade")
	check("@Orin @Lyra yes", "m3", "", "Orin Lyra")

	// While the lead is stuck its stand-in hears the plain messages, and the
	// lead still its own.
	e.Tasks[1].State, e.Tasks[1].Question, e.StandIn = agentproto.RoomTaskDoing, "", "m2"
	check("Go on", "m2", "", "Lyra")
	check("@Jade go on", "m1", "", "Jade")
}

func TestAtCaretReadsTheWordBeingTyped(t *testing.T) {
	// The bar is the caret.
	for text, want := range map[string]atWord{
		"@|":          {to: 1},
		"ask @ly|":    {q: "ly", from: 4, to: 7},
		"请@Ly|":       {q: "Ly", from: 1, to: 4},
		"请@|看看":       {from: 1, to: 2},
		"＠Ly|":        {q: "Ly", to: 3},
		"README@|":    {from: 6, to: 7, glued: true},
		"me@example|": {q: "example", from: 2, to: 10, glued: true},
	} {
		before, after, _ := strings.Cut(text, "|")
		if got, ok := atCaret(before+after, len([]rune(before))); !ok || got != want {
			t.Errorf("atCaret(%q) = %+v, %v; want %+v", text, got, ok, want)
		}
	}
	for _, text := range []string{"|", "@Lyra |", "hello|", "|@", "@\u3000|"} {
		before, after, _ := strings.Cut(text, "|")
		if got, ok := atCaret(before+after, len([]rune(before))); ok {
			t.Errorf("atCaret(%q) = %+v, want none", text, got)
		}
	}
}
