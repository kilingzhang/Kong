package chat

import (
	"slices"
	"testing"
	"time"

	"kong/internal/ui/kit"
	"kong/locales"
)

func TestMurmurs(t *testing.T) {
	tx, began := locales.In("en"), time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	m := newMurmurs(began)
	if line, next := m.at(tx, began.Add(time.Second)); line != "" || next != 1500*time.Millisecond {
		t.Fatalf("a second in it says %q, and the next in %v", line, next)
	}
	last, early, late := "", 0, 0
	for at := murmurFirst; at < 5*time.Minute; {
		line, next := m.at(tx, began.Add(at))
		if line == last || line == "" {
			t.Fatalf("at %v it says %q after %q", at, line, last)
		}
		if next < 3800*time.Millisecond || next > 7100*time.Millisecond {
			t.Fatalf("the next line comes in %v", next)
		}
		if isLate := slices.Contains(murmurLines(tx, true), line); isLate != (at > murmurLate) {
			t.Fatalf("at %v it says %q", at, line)
		} else if isLate {
			late++
		} else {
			early++
		}
		last = line
		at += next
	}
	if early < 2 || late < 30 {
		t.Errorf("%d early and %d late lines", early, late)
	}
}

// An answer on its way is not shown half written: the bot types.
func TestAnswerComesWhole(t *testing.T) {
	sv := &SessionView{ActiveTurnID: "t1", Items: []*AgentRenderItem{
		userSays("t1", "Are you there?"), {ID: "a1", TurnID: "t1", Kind: "assistant", Status: "running", Text: "I am he"},
	}}
	doing, _ := botPresence(locales.In("en"), "", sv)
	if word, _ := botWord(locales.In("en"), doing, true, false); doing != kit.BotWrites || word != locales.In("en").BotsPresenceTyping() {
		t.Fatalf("it says %q", word)
	}
}

func TestPatsAfter(t *testing.T) {
	pats := []int64{10, 20, 30}
	for ms, want := range map[int64]int{0: 0, 5: 3, 10: 2, 25: 1, 30: 0} {
		if got := patsAfter(pats, ms); len(got) != want {
			t.Errorf("after %d there are %v", ms, got)
		}
	}
}
