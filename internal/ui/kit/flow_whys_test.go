package kit

import (
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/locales"
)

// Every sentence Kong writes into a run is said in the app's language, with
// what stands in it.
func TestTheSentencesOfARunAreSaidInTheAppsLanguage(t *testing.T) {
	zh, args := locales.In("zh-Hans"), []string{"alpha", "beta", "gamma"}
	n := 0
	for w := agentproto.FlowWhyOther + 1; ; w++ {
		say, ok := flowWhys[w]
		if !ok {
			break
		}
		n++
		text := w.Text(args...)
		got := FlowWhy(zh, text)
		if got != say(zh, args) || got == text || !strings.ContainsFunc(got, func(r rune) bool { return r > 0x2e80 }) {
			t.Errorf("%q is said as %q", text, got)
		}
		for _, a := range args {
			if strings.Contains(text, a) != strings.Contains(got, a) {
				t.Errorf("%q is said as %q: %s", text, got, a)
			}
		}
	}
	if n != len(flowWhys) || agentproto.FlowWhy(n) != agentproto.FlowWhyAllDone {
		t.Errorf("%d of %d sentences are in the table, up to the last one", n, len(flowWhys))
	}
	if own := "Which of the two do you want?"; FlowWhy(zh, own) != own {
		t.Errorf("a question of a script is shown as %q", FlowWhy(zh, own))
	}
}

// What a script may use is said whole, and the names Kong gave its nodes are
// said in the app's language inside a sentence.
func TestASentenceOfARunSaysItsNamesAndGrants(t *testing.T) {
	zh := locales.In("zh-Hans")
	grants := agentproto.FlowGrants{Commands: []string{"git push"}, Files: true, Sessions: []string{"dev-remote"}, Tell: true}
	for text, want := range map[string]string{
		agentproto.FlowWhyReaches.Text("Merge"):                                        zh.FlowWhyReaches(zh.FlowWordMerge()),
		agentproto.FlowWhyScript.Text("Count", (agentproto.FlowGrants{}).Words()):      zh.FlowWhyScript("Count", zh.FlowMayNothing()),
		agentproto.FlowWhyScript.Text("Count", grants.Words()):                         zh.FlowWhyScript("Count", zh.FlowMay("命令 git push、运行所在文件夹里的文件、在 dev-remote 上开会话、给你发消息")),
		agentproto.RoomWhyAsks.Text("Oak", "Which port?"):                              zh.RoomWhyAsks("Oak", "Which port?"),
		agentproto.RoomWhyTaskWaits.Text("Sign", agentproto.RoomWhyNobodyCould.Text()): zh.RoomWhyTaskWaits("Sign", zh.RoomWhyNobodyCould()),
		"Every item of the plan is done":                                               zh.FlowFactItemsDone(),
	} {
		if got := FlowWhy(zh, text); got != want {
			t.Errorf("%q is said as %q, not %q", text, got, want)
		}
	}
	odd := agentproto.FlowGrants{Commands: []string{"make a; make b"}}.Words()
	if got := FlowWhy(zh, agentproto.FlowWhyScript.Text("Count", odd)); !strings.Contains(got, odd) {
		t.Errorf("what cannot be read back is left out: %q", got)
	}
}

// Every reason of a hive that is written into its records is said.
func TestTheReasonsOfAHiveAreSaid(t *testing.T) {
	zh := locales.In("zh-Hans")
	left := []agentproto.RoomWhy{agentproto.RoomWhyRemoved} // a member's mark, which the app words by itself
	for w := agentproto.RoomWhyOther + 1; w <= agentproto.RoomWhyAnswer; w++ {
		text := w.Text("alpha", "beta")
		if got := RoomWhy(zh, text, nil); got == text && !slices.Contains(left, w) {
			t.Errorf("%q is not said", text)
		}
	}
	if got := RoomWhy(zh, agentproto.RoomWhyNoMerge.Text("t1", "conflict"), func(id string) string { return "task " + id }); !strings.Contains(got, "task t1") {
		t.Errorf("a task is named as %q", got)
	}
}
