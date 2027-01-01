package toolcards

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

func eventItem(kind, title, detail string) Item {
	return Item{ID: "event", Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{EventKind: kind, Title: title, Detail: detail}}
}

func TestEventCardReadsMarkdown(t *testing.T) {
	const title = "**Ship** `v2` release"
	for detail, more := range map[string][]string{"": nil, "Checked **lint** and `tests`\nand more": {"lint", "tests"}} {
		w := showCard(t, eventItem("stall_timeout", title, detail))
		if detail != "" {
			w.click("Ship v2 release")
			w.settle()
		}
		showsWords(t, w.Tester, append([]string{"Ship", "v2"}, more...), []string{title, "**", "`"})
		if _, ok := w.button("Ship v2 release"); ok != (detail != "") {
			t.Errorf("with the detail %q the title is a button: %v", detail, ok)
		}
	}
}

func TestEventCardOpensForTheRestOfItsText(t *testing.T) {
	w := showCard(t, eventItem("goal_paused", "Paused", "Waiting for a review\nof the second part"))
	w.shows("Waiting for a review")
	w.hides("of the second part")
	w.click("Goal paused")
	w.settle()
	w.shows("of the second part")
	if info, _ := w.button("Goal paused"); !info.Expanded {
		t.Errorf("the title does not say that it is open: %+v", info)
	}
	w.click("Goal paused")
	w.settle()
	w.hides("of the second part")
}

func TestEventCardOfACompletedGoal(t *testing.T) {
	w := showCard(t, eventItem("goal_completed", "Done", "Summary: All pages load\nEvidence: 12 tests"))
	w.shows("All pages load")
	w.hides("Evidence", "12 tests")
	w.click("Goal completed")
	w.settle()
	w.shows("All pages load", "12 tests")

	w.change(func() { w.session.merged = true })
	w.hides("All pages load")
}

func TestSuppressedEventHasNoCard(t *testing.T) {
	w := showCard(t, eventItem("goal_set", "Goal", "Make it fast"))
	if texts := w.Texts(); len(texts) != 0 {
		t.Fatalf("a goal that was set shows %q", texts)
	}
}

func TestParseGoalCompletedDetail(t *testing.T) {
	for raw, want := range map[string][2]string{
		"Summary: a\nEvidence: b": {"a", "b"},
		" Summary: a\nb\n":        {"a\nb", ""},
		"Evidence: b":             {"", ""},
		"Summary: ":               {"", ""},
	} {
		summary, evidence, ok := ParseGoalCompletedDetail(raw)
		if summary != want[0] || evidence != want[1] || ok != (want != [2]string{}) {
			t.Errorf("%q reads as %q, %q, %v", raw, summary, evidence, ok)
		}
	}
}

func TestLongModelStaysWithinItsCard(t *testing.T) {
	const model = "google-ai-ultra/gemini-4-hydra-very-long-model-name-that-goes-on-and-on-for-longer-than-any-card-is-wide"
	item := eventItem(agentproto.EventKindProviderSwitch, "Switched from Antigravity to Pi", "")
	item.SchedulerEvent.ToPhase, item.SchedulerEvent.ToSlot = agentproto.EnginePi, model
	w := showCard(t, item)
	pill := w.place(model)
	if pill.X+pill.W > 480-10+1 {
		t.Fatalf("the model ends at %v in a card of 480", pill.X+pill.W)
	}
	for _, info := range w.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "Switched") {
			t.Fatal("an event with nothing to open is a button")
		}
	}
}
