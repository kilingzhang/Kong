package agentproto

import (
	"strings"
	"testing"
)

// What a node can wait for is what can be noticed without a model, and a
// wait for anything else says what to use instead.
func TestAConditionSaysWhatItCannotListenFor(t *testing.T) {
	for name, tc := range map[string]struct {
		c   FlowCondition
		why string
	}{
		"nothing named":      {FlowCondition{}, "does not say what"},
		"a time":             {FlowCondition{Sense: &BotTrigger{Type: BotTriggerSchedule, EveryMinutes: 60}}, "kind time"},
		"a command":          {FlowCondition{Sense: &BotTrigger{Type: BotTriggerWatch, Command: "gh run list", EveryMinutes: 15}}, "kind command"},
		"a filter in words":  {FlowCondition{Sense: &BotTrigger{Type: BotTriggerWatch, URL: "https://example.com", Filter: "only good news", EveryMinutes: 15}}, "judged by nobody"},
		"an unknown event":   {FlowCondition{Sense: &BotTrigger{Type: BotTriggerKongEvent, Events: []string{"session_sings"}}}, "events: use"},
		"no page":            {FlowCondition{Sense: &BotTrigger{Type: BotTriggerWatch, EveryMinutes: 15}}, ""},
		"a broken shows":     {FlowCondition{Sense: &BotTrigger{Type: BotTriggerWebhook}, Shows: "("}, "missing"},
		"an unknown trigger": {FlowCondition{Sense: &BotTrigger{Type: "moon"}}, "type: use"},
	} {
		_, err := tc.c.Listens()
		if err == nil || !strings.Contains(err.Error(), tc.why) {
			t.Errorf("%s: %v, want a refusal that says %q", name, err, tc.why)
		} else if strings.Contains(err.Error(), "bot") {
			t.Errorf("%s speaks of a bot: %v", name, err)
		}
	}
	sense, err := FlowCondition{Sense: &BotTrigger{Type: BotTriggerWebhook}, Shows: `"state": *"ok"`}.Listens()
	if err != nil || !sense.Holds(`{"state": "ok"}`) || sense.Holds(`{"state": "failed"}`) {
		t.Fatalf("a call that shows ok: %+v, %v", sense, err)
	}
	if sense, err = (FlowCondition{Sense: &BotTrigger{Type: BotTriggerWebhook}}).Listens(); err != nil || !sense.Holds("anything") {
		t.Fatalf("any call: %+v, %v", sense, err)
	}
}

// A drawing says at which node it waits for what nobody can notice, and
// whether it needs an address for calls.
func TestADrawingKnowsItsWaits(t *testing.T) {
	d := line()
	wait := func(n int, c FlowCondition) FlowDrawing {
		out := d.Clone()
		out.Nodes[n].Holds = append(out.Nodes[n].Holds, c)
		return out
	}
	check := 0
	for i, n := range d.Nodes {
		if n.ID == "check" {
			check = i
		}
	}
	call := FlowCondition{Kind: FlowFactEvent, Sense: &BotTrigger{Type: BotTriggerWebhook}}
	if got := codes(wait(check, call)); len(got) != 0 || d.Calls() || !wait(check, call).Calls() {
		t.Fatalf("a wait for a call: marks %v, calls %v and %v", got, d.Calls(), wait(check, call).Calls())
	}
	if got := codes(wait(check, FlowCondition{Kind: FlowFactEvent})); len(got) != 1 || got[0] != FlowMarkSense+"@check" {
		t.Fatalf("a wait for nothing: %v", got)
	}
	page := wait(check, FlowCondition{Kind: FlowFactEvent, Sense: &BotTrigger{Type: BotTriggerWatch, URL: "https://example.com", EveryMinutes: 15}})
	if page.Calls() {
		t.Fatal("a wait for a page needs no address")
	}
	// A copy does not share what is waited for.
	other := page.Clone()
	last := len(other.Nodes[check].Holds) - 1
	other.Nodes[check].Holds[last].Sense.URL = "https://example.org"
	if page.Nodes[check].Holds[last].Sense.URL != "https://example.com" {
		t.Fatal("a changed copy changed the drawing")
	}
}
