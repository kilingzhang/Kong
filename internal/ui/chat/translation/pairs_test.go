package translation

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// paired tells the pairs of source and translation by the words of the reply.
func paired(source, translation string, done bool) (map[string]string, bool) {
	d := parser.Parse(source)
	pairs := pairReply(d, parser.Parse(translation), done)
	out := map[string]string{}
	for i, text := range pairs.under {
		out[blockSource(d, i)] = text
	}
	return out, pairs.exact
}

func TestPairReply(t *testing.T) {
	const fence = "```go\nfunc main() { println(\"ok\") }\n```"
	cases := []struct {
		name, source, translation string
		exact                     bool
		want                      map[string]string
	}{
		{
			name:        "paragraphs, headings and lists",
			source:      "The short answer:\n\n## Project group\n\n- Roles are assigned once.\n- Sync is the focus:\n\n  1. It copies the task.",
			translation: "简短回答：\n\n## 项目小组\n\n- 角色分配一次。\n- 同步是重点：\n\n  1. 它复制任务。",
			exact:       true,
			want: map[string]string{
				"The short answer:": "简短回答：", "## Project group": "## 项目小组", "Roles are assigned once.": "角色分配一次。",
				"Sync is the focus:": "同步是重点：", "It copies the task.": "它复制任务。",
			},
		},
		{
			name:        "code and rules are not said again",
			source:      "First paragraph.\n\n" + fence + "\n\n---\n\n1. Check cache hit.\n2. Return early.",
			translation: "第一段。\n\n1. 检查缓存命中。\n2. 提前返回。",
			exact:       true,
			want:        map[string]string{"First paragraph.": "第一段。", "Check cache hit.": "检查缓存命中。", "Return early.": "提前返回。"},
		},
		{
			name:        "two paragraphs in one, and a name that stays",
			source:      "## Section A\n\nPara one says this.\n\nPara two says that.\n\n## Section B\n\nKong\n\nFinal note.",
			translation: "## 甲节\n\n合并后的说明，第一段说这个，第二段说那个。\n\n## 乙节\n\nKong\n\n最后说明。",
			exact:       true,
			want: map[string]string{
				"## Section A": "## 甲节", "Para two says that.": "合并后的说明，第一段说这个，第二段说那个。",
				"## Section B": "## 乙节", "Final note.": "最后说明。",
			},
		},
		{
			name:        "one paragraph in two",
			source:      "This is a fairly long paragraph that says one thing and then goes on to say another thing as well.\n\n- Item",
			translation: "这是一个相当长的段落，它先说了一件事。\n\n然后它又继续说了另外一件事情。\n\n- 条目",
			exact:       true,
			want: map[string]string{
				"This is a fairly long paragraph that says one thing and then goes on to say another thing as well.": "这是一个相当长的段落，它先说了一件事。\n\n然后它又继续说了另外一件事情。",
				"Item": "条目",
			},
		},
		{
			name:        "a list as a sentence",
			source:      "Two things:\n\n- one apple in the basket\n- one pear in the basket",
			translation: "两样东西：\n\n篮子里有一个苹果和一个梨。",
			want: map[string]string{
				"Two things:": "两样东西：", "one pear in the basket": "篮子里有一个苹果和一个梨。",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, exact := paired(tc.source, tc.translation, true)
			if !maps.Equal(got, tc.want) || exact != tc.exact {
				t.Fatalf("exact %v, want %v\ngot  %q\nwant %q", exact, tc.exact, got, tc.want)
			}
		})
	}
}

// While a translation is written, what it has finished is told, and what was
// told once is not taken back or put somewhere else by what follows.
func TestPairReplyKeepsWhatItToldAsTheTranslationIsWritten(t *testing.T) {
	source := `The report covers what changed this week and why the numbers moved.

## What changed

- The import job retries a failed file three times before it gives up.
- Reports are written once a day.

| Area | State |
| --- | --- |
| Import | Done |

The next step is to watch the queue for a week and compare it with last month.

Nothing else needs a decision today.`
	for name, translation := range map[string]string{
		"equal": `这份报告说明本周改了什么，以及数字为什么变化。

## 改了什么

- 导入任务在放弃之前会把失败的文件重试三次。
- 报告每天写一次。

| 区域 | 状态 |
| --- | --- |
| 导入 | 完成 |

下一步是观察队列一周，并与上个月进行比较。

今天没有其他事情需要决定。`,
		"split": `这份报告说明本周改了什么。

它也说明数字为什么变化。

## 改了什么

- 导入任务在放弃之前会把失败的文件重试三次。
- 报告每天写一次。

| 区域 | 状态 |
| --- | --- |
| 导入 | 完成 |

下一步是观察队列一周，并与上个月进行比较。

今天没有其他事情需要决定。`,
	} {
		t.Run(name, func(t *testing.T) {
			final, _ := paired(source, translation, true)
			told, early := map[string]string{}, 0
			for at, r := range translation {
				if r != '\n' {
					continue
				}
				got, _ := paired(source, translation[:at+1], false)
				for under, text := range got {
					if was, ok := told[under]; ok && was != text {
						t.Fatalf("under %q stood %q, then %q", under, was, text)
					} else if !ok {
						told[under] = text
						early++
					}
				}
			}
			for under, text := range told {
				if final[under] != text {
					t.Errorf("under %q stood %q, and at the end %q", under, text, final[under])
				}
			}
			if early < len(final)/2 {
				t.Errorf("%d of %d were told before the end: %s", early, len(final), fmt.Sprintf("%q", told))
			}
			if name == "equal" && strings.Contains(fmt.Sprint(told), "今天") {
				t.Error("a paragraph was told before it was finished")
			}
		})
	}
}

func TestBlockSourceStandsByItself(t *testing.T) {
	d := parser.Parse("> 1. One\n>    two\n\n2026\\. A year")
	for i := range d.Len() {
		if d.Block(i).Kind != parser.Paragraph {
			continue
		}
		alone := parser.Parse(blockSource(d, i))
		if alone.Len() != 2 || alone.Block(1).Kind != parser.Paragraph {
			t.Errorf("%q does not read as the paragraph it is", blockSource(d, i))
		}
	}
}
