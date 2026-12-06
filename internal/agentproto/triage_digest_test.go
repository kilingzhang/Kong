package agentproto

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPreviewMarkdownSourceKeepsShortRepliesAndCutsLongOnes(t *testing.T) {
	t.Parallel()

	if got := PreviewMarkdownSource("  **先说明计算方式**：示例机网卡上的收发都会统计  "); got != "**先说明计算方式**：示例机网卡上的收发都会统计" {
		t.Fatalf("a short reply must keep its Markdown and lose surrounding space, got %q", got)
	}
	if got := PreviewMarkdownSource("a\r\nb\rc"); got != "a\nb\nc" {
		t.Fatalf("line endings must normalize, got %q", got)
	}
	paragraph := strings.Repeat("字", PreviewMarkdownBudget+80)
	got := PreviewMarkdownSource(paragraph)
	if n := utf8.RuneCountInString(got); n != PreviewMarkdownBudget+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("a long paragraph must cut at the budget with an ellipsis, got %d runes %q", n, got[len(got)-4:])
	}

	var lines strings.Builder
	for i := 0; i < 40; i++ {
		lines.WriteString("- item 001\n")
	}
	got = PreviewMarkdownSource(lines.String())
	// 29 whole list lines end right before the budget; the cut keeps them
	// rather than splitting the 30th item after its marker.
	if want := strings.Repeat("- item 001\n", 28) + "- item 001…"; got != want {
		t.Fatalf("a cut near a line end must keep whole lines, got %d lines %q", strings.Count(got, "\n")+1, got[len(got)-24:])
	}
}

func TestPlainDigestTextRemovesEmphasisMarkers(t *testing.T) {
	t.Parallel()

	got := PlainDigestText("**先说明计算方式**：`srv` 网卡 · （监控窗口）** · - 网卡")
	if want := "先说明计算方式：srv 网卡 · （监控窗口） · - 网卡"; got != want {
		t.Fatalf("plain digest must not show Markdown markers, got %q", got)
	}
}

func TestAssistantReplySelectionPrefersFinalReplyAndItsTurn(t *testing.T) {
	t.Parallel()

	items := []TurnItem{
		{ID: "c1", Kind: "commentary", Text: "先对账"},
		{ID: "a1", Kind: "assistant", Text: "first reply"},
		{ID: "cmd", Kind: "command", Command: "go test"},
		{ID: "a2", Kind: "assistant", Text: "**final** reply"},
	}
	if got := FinalAssistantReply(items); got != "**final** reply" {
		t.Fatalf("the final reply item must win, got %q", got)
	}
	if got := FinalAssistantReply(items[:1]); got != "" {
		t.Fatalf("commentary is not a reply, got %q", got)
	}

	turns := []HydrateTurn{
		{TurnID: "t1", Items: items},
		{TurnID: "t2", Items: []TurnItem{{ID: "c2", Kind: "commentary", Text: "newer commentary"}}},
	}
	if got := AssistantReplyInTurns(turns, "t1"); got != "**final** reply" {
		t.Fatalf("a digest for t1 must take t1's reply, got %q", got)
	}
	if got := AssistantReplyInTurns(turns, ""); got != "**final** reply" {
		t.Fatalf("without a turn the latest reply wins, got %q", got)
	}
	if got := AssistantReplyInTurns(turns, "t2"); got != "" {
		t.Fatalf("a turn without a reply has no digest source, got %q", got)
	}
}

func TestProjectTriageForWireKeepsSummaryMarkdown(t *testing.T) {
	t.Parallel()

	st := &SessionTriageState{Tier: TriageTierReview, Summary: "review", SummaryMarkdown: "**review**"}
	if got := ProjectTriageForWire(st); got.SummaryMarkdown != "**review**" {
		t.Fatalf("the wire projection must keep the Markdown digest, got %+v", got)
	}
	long := strings.Repeat("字", PreviewMarkdownBudget+1)
	st.SummaryMarkdown = long
	if got := ProjectTriageForWire(st); len(got.SummaryMarkdown) > previewMarkdownWireMaxBytes {
		t.Fatalf("the wire projection must bound the Markdown digest, got %d bytes", len(got.SummaryMarkdown))
	}
}
