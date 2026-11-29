package translate

import (
	"strings"
	"testing"
)

func TestAlignBilingualBlocksReportAndLists(t *testing.T) {
	en := strings.TrimSpace(`
The short answer:

**SampleApp has no team view. It has N individual task lists plus a few shared references.**

## Project group (owner + 4 helpers)

- Roles are assigned by team once, on join. Editors and reviewers lead; one editor also becomes backup, lead editor, and reviewer.
- The starter is normally the last editor or reviewer; if there is neither, any helper can become the starter.
- Sync is the focus mechanism: every non-lead member copies the lead's current task.
`)

	zh := strings.TrimSpace(`
简短回答：

**示例应用没有团队视图。它有的是 N 个独立的任务列表，外加一些共享引用。**

## 项目小组（本人 + 4 个助手）

- 角色在加入时按团队分配一次。编辑和审阅者带头；其中一名编辑还兼任后备、主编和审阅者。
- 启动者通常是最后一位编辑或审阅者；如果两者都没有，任何助手都可以成为启动者。
- 同步是聚焦机制：每个非负责人成员都会复制负责人的当前任务。
`)

	pairs := AlignBilingualBlocks(en, zh, false)
	if len(pairs) != 4 {
		t.Fatalf("expected 4 aligned bilingual blocks, got %d: %+v", len(pairs), pairs)
	}
	if pairs[0].Kind != BlockParagraph || !strings.Contains(pairs[0].Chinese, "简短回答") {
		t.Fatalf("expected pair 0 paragraph alignment, got %+v", pairs[0])
	}
	if pairs[1].Kind != BlockParagraph || !strings.Contains(pairs[1].Chinese, "示例应用没有团队视图") {
		t.Fatalf("expected pair 1 bold paragraph alignment, got %+v", pairs[1])
	}
	if pairs[2].Kind != BlockHeading || pairs[2].HeadingLevel != 2 || pairs[2].Chinese != "项目小组（本人 + 4 个助手）" {
		t.Fatalf("expected pair 2 heading with stripped # prefix, got %+v", pairs[2])
	}
	if pairs[3].Kind != BlockList || len(pairs[3].Items) != 3 {
		t.Fatalf("expected pair 3 interleaved 3-item list, got %+v", pairs[3])
	}
	for idx, it := range pairs[3].Items {
		if it.Marker != "•" || it.Ordered || it.English == "" || it.Chinese == "" {
			t.Fatalf("unexpected list item %d: %+v", idx, it)
		}
	}
}

func TestAlignBilingualBlocksDeduplicatesCodeAndRules(t *testing.T) {
	en := strings.TrimSpace(`
First paragraph.

` + "```go\nfunc main() { println(\"ok\") }\n```" + `

---

1. Check cache hit.
2. Return early.
`)

	zh := strings.TrimSpace(`
第一段。

` + "```go\nfunc main() { println(\"ok\") }\n```" + `

---

1. 检查缓存命中。
2. 提前返回。
`)

	// Both raw Translated (containing duplicate code/rule) and ReadingText (stripped code) must align cleanly.
	for _, tc := range []struct {
		name string
		zhIn string
	}{
		{name: "raw_translated", zhIn: zh},
		{name: "reading_text_stripped", zhIn: ReadingTranslation(en, zh)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pairs := AlignBilingualBlocks(en, tc.zhIn, false)
			if len(pairs) != 4 {
				t.Fatalf("expected 4 blocks (p, code, rule, ol), got %d: %+v", len(pairs), pairs)
			}
			if pairs[0].Kind != BlockParagraph || pairs[0].Chinese != "第一段。" {
				t.Fatalf("unexpected pair 0: %+v", pairs[0])
			}
			if pairs[1].Kind != BlockCode || pairs[1].Chinese != "" {
				t.Fatalf("expected single unpaired code block, got %+v", pairs[1])
			}
			if pairs[2].Kind != BlockRule || pairs[2].Chinese != "" {
				t.Fatalf("expected single unpaired horizontal rule, got %+v", pairs[2])
			}
			if pairs[3].Kind != BlockList || !pairs[3].Ordered || len(pairs[3].Items) != 2 {
				t.Fatalf("expected 2 ordered items, got %+v", pairs[3])
			}
			if pairs[3].Items[0].Marker != "1." || pairs[3].Items[1].Marker != "2." {
				t.Fatalf("expected 1. and 2. markers, got %+v", pairs[3].Items)
			}
		})
	}
}

func TestAlignBilingualBlocksStreamingPrefix(t *testing.T) {
	en := strings.TrimSpace(`
First paragraph.

- Alpha item
- Beta item

Last paragraph.
`)
	zhPartial := strings.TrimSpace(`
第一段。

- 第一项
`)

	pairs := AlignBilingualBlocks(en, zhPartial, true)
	if len(pairs) != 3 {
		t.Fatalf("expected 3 blocks, got %d", len(pairs))
	}
	if pairs[0].Chinese != "第一段。" || pairs[0].Streaming {
		t.Fatalf("expected block 0 settled, got %+v", pairs[0])
	}
	if len(pairs[1].Items) != 2 || pairs[1].Items[0].Chinese != "第一项" || !pairs[1].Items[0].Streaming {
		t.Fatalf("expected item 0 streaming in list, got %+v", pairs[1].Items)
	}
	if pairs[1].Items[1].Chinese != "" || pairs[1].Items[1].Streaming {
		t.Fatalf("expected item 1 still untranslated, got %+v", pairs[1].Items[1])
	}
	if pairs[2].Chinese != "" {
		t.Fatalf("expected trailing paragraph untranslated during partial stream, got %+v", pairs[2])
	}
}

func TestAlignBilingualBlocksUnequalAnchorFallbackAndSuppression(t *testing.T) {
	en := strings.TrimSpace(`
## Section A

Para one.

Para two.

## Section B

` + "`code_only_token`" + `

Final note.
`)
	zh := strings.TrimSpace(`
## 甲节

合并后的一段说明。

## 乙节

` + "`code_only_token`" + `

最后说明。
`)

	pairs := AlignBilingualBlocks(en, zh, false)
	var foundMerged, foundFinal bool
	for _, p := range pairs {
		if strings.Contains(p.English, "Para one.") && strings.Contains(p.English, "Para two.") && strings.Contains(p.Chinese, "合并后的一段说明") {
			foundMerged = true
		}
		if strings.Contains(p.English, "code_only_token") && p.Chinese != "" {
			t.Fatalf("expected non-Han line translation to be suppressed, got %+v", p)
		}
		if strings.Contains(p.English, "Final note.") && p.Chinese == "最后说明。" {
			foundFinal = true
		}
	}
	if !foundMerged || !foundFinal {
		t.Fatalf("expected localized unequal gap + anchored final section, pairs=%+v", pairs)
	}
}
