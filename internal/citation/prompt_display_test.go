package citation

import (
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/promptref"
)

func sessionRef(title string) string {
	return `<session_reference>{"session_id":"s-1","thread_id":"t-1","agent_type":"codex","server_id":"local","title":"` + title + `"}</session_reference>`
}

// nestedSessionRef serializes a reference the way the composer does, so a
// stored title that already holds a reference is HTML-escaped by json.Marshal
// rather than concatenated raw.
func nestedSessionRef(title string) string {
	data, err := json.Marshal(map[string]string{
		"session_id": "s-2", "thread_id": "t-2", "agent_type": "codex", "server_id": "local", "title": title,
	})
	if err != nil {
		panic(err)
	}
	return promptref.SessionOpen + string(data) + promptref.SessionClose
}

func TestPromptDisplayTextResolvesReferenceNestedInStoredTitle(t *testing.T) {
	raw := "对比 " + nestedSessionRef(sessionRef("设备卡死")+" 的日志") + " 后续"
	want := "对比 设备卡死 的日志 后续"
	if got := PromptDisplayText(raw); got != want {
		t.Fatalf("PromptDisplayText() = %q, want %q", got, want)
	}
}

func TestPromptDisplayTextRemovesOrphanedClosingTag(t *testing.T) {
	raw := `前文 </session_reference> 后文`
	if got, want := PromptDisplayText(raw), "前文  后文"; got != want {
		t.Fatalf("PromptDisplayText() = %q, want %q", got, want)
	}
}

func TestPromptDisplayTextNeverLeaksReferencesNestedPastPassBudget(t *testing.T) {
	wire := sessionRef("最内层")
	for range maxPromptDisplayPasses + 2 {
		wire = nestedSessionRef(wire)
	}
	got := PromptDisplayText("对比 " + wire + " 后续")
	if strings.Contains(got, "session_") || !strings.HasPrefix(got, "对比") {
		t.Fatalf("PromptDisplayText() leaked wire markers past the pass budget: %q", got)
	}
}

func TestPromptDisplayTextReplacesSessionReferencesWithTitles(t *testing.T) {
	raw := "先看 " + sessionRef("排查设备卡死") + " 再对比 " + sessionRef("登录失败") + " 的日志"
	want := "先看 排查设备卡死 再对比 登录失败 的日志"
	if got := PromptDisplayText(raw); got != want {
		t.Fatalf("PromptDisplayText() = %q, want %q", got, want)
	}
}

func TestPromptDisplayTextDropsReferenceWithoutUsableTitle(t *testing.T) {
	raw := "- " + sessionRef("") + "\n- " + sessionRef("有效标题")
	want := "- \n- 有效标题"
	if got := PromptDisplayText(raw); got != want {
		t.Fatalf("PromptDisplayText() = %q, want %q", got, want)
	}
}

func TestPromptDisplayTextDropsMalformedReferenceAndKeepsTrailingText(t *testing.T) {
	raw := `前文 <session_reference>{"session_id":"s-1"}</session_reference> 后文`
	if got, want := PromptDisplayText(raw), "前文  后文"; got != want {
		t.Fatalf("PromptDisplayText() = %q, want %q", got, want)
	}
}

func TestPromptDisplayTextCutsTruncatedLegacyReference(t *testing.T) {
	raw := `标题 <session_reference>{"session_id":"s-1","thread_id":"t-1"`
	if got, want := PromptDisplayText(raw), "标题"; got != want {
		t.Fatalf("PromptDisplayText() = %q, want %q", got, want)
	}
}

func TestPromptDisplayTextReplacesCitationLinksWithLabels(t *testing.T) {
	quote := Serialize(Citation{
		Version: Version, EnvironmentID: "env", ThreadID: "thread", MessageID: "msg",
		Text: "一段很长的引用原文", Start: 0, End: 4,
	})
	attachment := Serialize(Citation{
		Version: Version, Path: "docs/specs/chat.md", StartLine: 3, EndLine: 9,
		Text: "attach", Start: 0, End: 3,
	})
	raw := "引用 " + quote + " 和附件 " + attachment
	want := "引用 一段很长的引用原文 和附件 chat.md:3-9"
	if got := PromptDisplayText(raw); got != want {
		t.Fatalf("PromptDisplayText() = %q, want %q", got, want)
	}
}

func TestPromptDisplayTextRemovesProviderCitationsBlock(t *testing.T) {
	raw := "正文 [0]\n\n<assistant_citations>\n[{\"id\":\"0\",\"citation\":{}}]\n</assistant_citations>"
	if got, want := PromptDisplayText(raw), "正文 [0]"; got != want {
		t.Fatalf("PromptDisplayText() = %q, want %q", got, want)
	}
}

func TestPromptDisplayTextLeavesPlainPromptUntouched(t *testing.T) {
	raw := "第一行\n\n第二行 **强调** `code`\n"
	if got, want := PromptDisplayText(raw), "第一行\n\n第二行 **强调** `code`"; got != want {
		t.Fatalf("PromptDisplayText() = %q, want %q", got, want)
	}
}

func TestPromptDisplayTextNeverLeaksWireMarkers(t *testing.T) {
	raw := strings.Join([]string{
		sessionRef("标题"),
		nestedSessionRef(sessionRef("嵌套标题")),
		`<session_reference>{"session_id":"s-1"}</session_reference>`,
		`前文 </session_reference> 后文`,
		`<session_reference>{"session_id":"s-1","thread_id":"t-1"`,
		"[Assistant quote](" + promptref.AssistantQuoteHrefPrefix + "env/t/m?text=x&start=0&end=1&prefix=&suffix=)",
	}, "\n")
	if got := PromptDisplayText(raw); strings.Contains(got, promptref.SessionOpen) ||
		strings.Contains(got, promptref.SessionClose) || strings.Contains(got, promptref.AssistantQuoteHrefPrefix) {
		t.Fatalf("PromptDisplayText() leaked wire markers: %q", got)
	}
}
