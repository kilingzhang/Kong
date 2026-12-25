//go:build !ios && !android

package botactivity

import (
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

var noon = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func session(id string, ago, long time.Duration, sense agentproto.ActivitySense) agentproto.ActivitySession {
	start := noon.Add(-ago)
	if sense.Status == "" {
		sense.Status = agentproto.ActivityAnalyzed
	}
	return agentproto.ActivitySession{ActivitySpan: agentproto.ActivitySpan{
		ID: id, DeviceName: "Desk", StartMs: start.UnixMilli(), EndMs: start.Add(long).UnixMilli(),
		Apps: []agentproto.ActivityApp{{ID: "x", Name: "Xcode", Ms: long.Milliseconds()}},
	}, ActivitySense: sense}
}

func TestParse(t *testing.T) {
	sense, facts, ok := Parse("Here:\n```json\n" + `{"worth":true,"title":" Review  PR #9 ","description":"d","project":null,"topics":["a","a",""],
		"entities":{"prs":[{"label":"PR #9","ref":"9","url":"javascript:x"}],"people":[{"handle":""},{"handle":"@mina"}],"urls":["ftp://x","https://e.com"]},
		"memoryCandidates":[{"type":"Project","content":"The app ships weekly."},{"type":"gossip","content":"x"}],"isMeeting":true}` + "\n```")
	if !ok || sense.Status != agentproto.ActivityAnalyzed || sense.Title != "Review PR #9" || len(sense.Topics) != 1 || !sense.Meeting {
		t.Fatalf("%+v", sense)
	}
	if e := sense.Entities; len(e.PRs) != 1 || e.PRs[0].URL != "" || len(e.People) != 1 || len(e.URLs) != 1 {
		t.Errorf("entities %+v", e)
	}
	if len(facts) != 1 || facts[0].Type != "project" {
		t.Errorf("facts %+v", facts)
	}
	if s, facts, ok := Parse(`{"worth":false,"title":"Idle","entities":"none","memoryCandidates":[{"type":"user","content":"x"}]}`); !ok || s.Status != agentproto.ActivityNotWorth || facts != nil {
		t.Errorf("not worth: %+v, %v", s, facts)
	}
	if _, _, ok := Parse("I cannot"); ok {
		t.Error("no JSON was read as an answer")
	}
	if left := NewFacts([]Candidate{{Content: "The app ships every week"}, {Content: "Mina leads design"}}, []string{"The app ships every single week"}); len(left) != 1 {
		t.Errorf("new facts %+v", left)
	}
}

func TestMergeAndPrompt(t *testing.T) {
	a := session("a", time.Hour, 10*time.Minute, agentproto.ActivitySense{}).ActivitySpan
	b := session("b", 48*time.Minute, 10*time.Minute, agentproto.ActivitySense{}).ActivitySpan
	if !Merges(a, b) || Merges(b, a) {
		t.Fatal("two minutes apart in the same app")
	}
	other := b
	other.Device = "laptop"
	if Merges(a, other) {
		t.Error("spans of two Macs merged")
	}
	a.Words = []agentproto.ActivityLine{{Text: "one two three"}, {Text: "one two, three"}}
	b.Words = []agentproto.ActivityLine{{Text: "something else"}}
	m := Merge(a, b)
	if m.EndMs != b.EndMs || m.Apps[0].Ms != (20*time.Minute).Milliseconds() || a.Apps[0].Ms != (10*time.Minute).Milliseconds() {
		t.Errorf("merged %+v", m)
	}
	p := Prompt(m, time.UTC)
	if strings.Count(p, "one two") != 1 || !strings.Contains(p, "something else") || !strings.Contains(p, "Started: 2026-12-25 11:00 UTC") {
		t.Errorf("prompt ends %q", p[len(p)-300:])
	}
}

func TestContext(t *testing.T) {
	list := []agentproto.ActivitySession{
		session("now", 20*time.Minute, 10*time.Minute, agentproto.ActivitySense{Title: "Fix the login screen", Project: "shop", Description: "Keyboard covered the button."}),
		session("skip", 2*time.Hour, time.Minute, agentproto.ActivitySense{Status: agentproto.ActivityNotWorth, Title: "Login page idle"}),
		session("old", 30*time.Hour, time.Hour, agentproto.ActivitySense{Title: "Login research"}),
	}
	got := Relevant("is the login screen fixed?", list, noon)
	if !strings.Contains(got, "20m ago, for 10m: Fix the login screen [shop]") || strings.Contains(got, "research") || strings.Contains(got, "idle") {
		t.Errorf("relevant %q", got)
	}
	for _, none := range []string{"ok", "what is the capital of Peru?"} {
		if got := Relevant(none, list, noon); got != "" {
			t.Errorf("%q found %q", none, got)
		}
	}
	for text, want := range map[string]bool{"hey!": true, "Good morning": true, "\u4f60\u597d\uff01": true, "hi, fix the login": false, "": false} {
		if IsGreeting(text) != want {
			t.Errorf("greeting %q", text)
		}
	}
	if g := Greeting(list, noon, time.UTC); !strings.Contains(g, "Fix the login screen") || !strings.Contains(g, "Never say") {
		t.Errorf("greeting %q", g)
	}
	if d := Digest(list, noon, time.UTC, time.Hour, 9); !strings.Contains(d, "now (Fri 11:40, for 10m, on Desk)") || strings.Contains(d, "research") {
		t.Errorf("digest %q", d)
	}
	if d := Digest(nil, noon, time.UTC, time.Hour, 9); d != "Nothing was recorded lately." {
		t.Errorf("empty digest %q", d)
	}
	list[0].Words = []agentproto.ActivityLine{{App: "Mail", Text: "The invoice from Acme is due"}}
	if f := Find("ACME invoice", list[0], 3); len(f) != 1 || f[0].Line.App != "Mail" {
		t.Errorf("found %+v", f)
	}
}

func TestOutline(t *testing.T) {
	pr := agentproto.ActivityEntities{PRs: []agentproto.ActivityRef{{Label: "PR #9", URL: "https://e.com/9"}}}
	list := []agentproto.ActivitySession{
		session("1", 3*time.Hour, time.Hour, agentproto.ActivitySense{Title: "Write docs", Project: "Website"}),
		session("2", 2*time.Hour, 20*time.Minute, agentproto.ActivitySense{Title: "Review PR #9", Project: "shop", Entities: pr, Highlights: []string{"Merged it"}}),
		session("3", time.Hour, 20*time.Minute, agentproto.ActivitySense{Title: "More review", Project: "Shop", Entities: pr}),
		session("4", 30*time.Minute, time.Minute, agentproto.ActivitySense{Title: "Weather"}),
		session("5", 20*time.Minute, time.Minute, agentproto.ActivitySense{Title: "Music"}),
	}
	got := Outline("2026-12-25", list, time.UTC)
	shop, web, odd := strings.Index(got, "## shop"), strings.Index(got, "## Website"), strings.Index(got, "## "+oddBits)
	if shop < 0 || web < shop || odd < web || strings.Count(got, "[PR #9](https://e.com/9)") != 1 || !strings.Contains(got, "- Merged it") {
		t.Errorf("outline:\n%s", got)
	}
	if Outline("2026-12-25", nil, time.UTC) != "" {
		t.Error("an empty day has an outline")
	}
	if p := ReportPrompt(got, "Chinese"); !strings.Contains(p, "Write in Chinese.") || !strings.Contains(p, "## shop") {
		t.Error("report prompt")
	}
}
