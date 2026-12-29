package chat

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// TestTasksAfterAnAt: an @ finds the user's tasks next to files, and picking one
// writes its name, which a sent message is read for.
func TestTasksAfterAnAt(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	pv := &PaneView{}
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go"} {
		pv.TriggerUI.fileHits = append(pv.TriggerUI.fileHits, agentproto.FuzzyFileHit{Path: name, FileName: name})
	}
	at := func(query string) (AgentComposerTriggerArgs, []string) {
		args := AgentComposerTriggerArgs{
			Blk: &kit.UIBlock{ID: "blk", Kind: kit.BlockKindAgentChat}, Pv: pv, Tx: locales.In("en"), HasProj: true, Proj: agentproto.Project{ID: "p"},
			Trig: AgentComposerTrigger{Kind: "@", Start: 0, End: 1 + len(query), Query: query},
		}
		var titles []string
		for _, it := range ctrl.BuildAgentComposerPopupItems(args) {
			titles = append(titles, it.Title)
			if it.task.ID != "" {
				args.Item = it
			}
		}
		return args, titles
	}
	if _, got := at("sign"); len(got) != 6 {
		t.Fatalf("without tasks: %q", got)
	}
	host.tasks = []TaskOffer{{ID: "i1", Name: "T-128 · dev-remote", Title: "Sign in fails"}}
	args, got := at("sign")
	if want := []string{"a.go", "b.go", "c.go", "d.go", "e.go", "Sign in fails", "f.go"}; !slices.Equal(got, want) {
		t.Fatalf("a word offers %q, want %q", got, want)
	}
	ui.NewTester(func(c *ui.Context) { ctrl.acceptAgentComposerPopupItem(c, args) }, 400, 400).Frame()
	if r := pv.TriggerUI.PendingTextReplace; r == nil || r.Text != "T-128 · dev-remote " || len(pv.Mentions) != 0 {
		t.Fatalf("replace = %+v, mentions = %+v", r, pv.Mentions)
	}
	host.tasks[0].ByNumber = true
	if _, got := at("128"); got[0] != "Sign in fails" || len(got) != 7 {
		t.Fatalf("a number offers %q", got)
	}
	for _, short := range []string{"", "s", "t-"} {
		if _, got := at(short); len(got) != 6 {
			t.Errorf("@%s offers tasks: %q", short, got)
		}
	}
}

// TestTasksAfterAHash: a # finds tasks and nothing else, from the first moment.
func TestTasksAfterAHash(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	host.tasks = []TaskOffer{{ID: "i1", Name: "T-128 · dev-remote", Title: "Sign in fails"}}
	pv := &PaneView{Draft: "Go on with #"}
	pv.TriggerUI.fileHits = []agentproto.FuzzyFileHit{{Path: "a.go", FileName: "a.go"}}
	args := AgentComposerTriggerArgs{
		Blk: &kit.UIBlock{ID: "blk", Kind: kit.BlockKindAgentChat}, Pv: pv, Tx: locales.In("en"),
		Trig: detectAgentComposerTrigger(pv.Draft, 12, 12),
	}
	items := ctrl.BuildAgentComposerPopupItems(args)
	if len(items) != 1 || items[0].Title != "Sign in fails" {
		t.Fatalf("a # offers %+v", items)
	}
	args.Item = items[0]
	ui.NewTester(func(c *ui.Context) { ctrl.acceptAgentComposerPopupItem(c, args) }, 400, 400).Frame()
	if r := pv.TriggerUI.PendingTextReplace; r == nil || r.Start != 11 || r.End != 12 || r.Text != "T-128 · dev-remote " {
		t.Fatalf("replace = %+v", r)
	}
}

// TestTaskNameIsACard: the full name of a task in the draft is one card, also
// right between Chinese words. A name that no task has stays text.
func TestTaskNameIsACard(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	host.tasks = []TaskOffer{{ID: "i1", Name: "T-128 · dev-remote", Title: "Sign in fails"}}
	for draft, want := range map[string]int{
		"T-128 · dev-remote ": 0, "继续做T-128 · dev-remote 的登录": 3, "see T-128 · dev-remote, then": 4,
		"T-9 · dev-remote ": -1, "T-128 ": -1, "T-128 · dev-remotes": -1,
	} {
		chips := ctrl.composerTaskChips(draft)
		if want < 0 {
			if len(chips) != 0 {
				t.Errorf("%q has cards: %+v", draft, chips)
			}
			continue
		}
		if len(chips) != 1 || chips[0].Start != want || chips[0].End != want+18 || chips[0].Text != "T-128 · dev-remote" || chips[0].Kind != composerChipTask {
			t.Errorf("%q has the cards %+v", draft, chips)
		}
	}
}

// TestWhereAHashStartsATask: at the start of a word, and right after Chinese or
// a bracket, but not inside a word or once a space follows, as in a heading.
func TestWhereAHashStartsATask(t *testing.T) {
	for draft, want := range map[string]AgentComposerTrigger{
		"#":           {Kind: "#", Start: 0, End: 1},
		"see #12":     {Kind: "#", Start: 4, End: 7, Query: "12"},
		"继续做#登录":      {Kind: "#", Start: 3, End: 6, Query: "登录"},
		"(#sign":      {Kind: "#", Start: 1, End: 6, Query: "sign"},
		"# Heading":   {},
		"see #12 ":    {},
		"C#":          {},
		"page.md#top": {},
		"@page.md#to": {Kind: "@", Start: 0, End: 11, Query: "page.md#to"},
	} {
		n := len([]rune(draft))
		if got := detectAgentComposerTrigger(draft, n, n); got != want {
			t.Errorf("%q starts %+v, want %+v", draft, got, want)
		}
	}
}
