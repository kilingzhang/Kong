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
}
