package room

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func TestPreviewEndsAtALineOrSentence(t *testing.T) {
	short := "One line."
	if head, hidden := preview(short, 5, 40); head != short || hidden != 0 {
		t.Fatalf("a short text previews as %q, %d hidden", head, hidden)
	}

	long := "The point first.\n\nSecond part.\n\n- one\n- two\n\nThird part.\n\nFourth part."
	head, hidden := preview(long, 3, 40)
	if head != "The point first.\n\nSecond part." || hidden != 3 {
		t.Fatalf("preview = %q, %d hidden", head, hidden)
	}

	// One long paragraph ends at its last sentence that fits.
	para := strings.Repeat("A sentence here. ", 20)
	head, hidden = preview(para, 2, 40)
	if !strings.HasSuffix(head, ".") || textWidth(head) > 80 || hidden != 1 {
		t.Fatalf("paragraph preview = %q (%v wide), %d hidden", head, textWidth(head), hidden)
	}

	// A dot inside a word or number ends no sentence.
	head, _ = preview("Ship plugin 2.0 with main.go today and more words after it to cut", 1, 20)
	if strings.HasSuffix(head, "2.") || strings.HasSuffix(head, "main.") {
		t.Fatalf("cut inside a word: %q", head)
	}

	// With no sentence end, the first line is cut with an ellipsis, and an
	// open code span is closed.
	head, _ = preview("`"+strings.Repeat("x", 400), 1, 20)
	if !strings.HasSuffix(head, "`…") {
		t.Fatalf("hard cut = %q", head)
	}

	// A code block cut short is closed.
	code := "Run this:\n```\n" + strings.Repeat("line\n", 20) + "```\nDone."
	head, _ = preview(code, 4, 40)
	if strings.Count(head, "```") != 2 {
		t.Fatalf("code preview leaves the block open: %q", head)
	}
}

func TestLinesThePersonBrokeStayApart(t *testing.T) {
	for _, tc := range []struct {
		name, text, want string
		all              bool
	}{
		{"the person's lines", "First\nSecond", "First  \nSecond", true},
		{"a member's wrapped English", "First\nSecond", "First\nSecond", false},
		{"a member's Chinese lines", "全部通过。\n我重跑了一遍", "全部通过。  \n我重跑了一遍", false},
		{"paragraphs and lists", "一段\n\n二段\n- 一\n- 二", "一段\n\n二段\n- 一\n- 二", false},
		{"code", "```\n甲\n乙\n```", "```\n甲\n乙\n```", true},
	} {
		if got := keepLines(tc.text, tc.all); got != tc.want {
			t.Errorf("%s: keepLines = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestNoGapAfterAChineseName(t *testing.T) {
	if got := closeUp("你 添加了 2 个任务", "你"); got != "你添加了 2 个任务" {
		t.Errorf("closeUp = %q", got)
	}
	if got := closeUp("Jade 添加了 2 个任务", "Jade"); got != "Jade 添加了 2 个任务" {
		t.Errorf("a Latin name lost its space: %q", got)
	}
}

func TestLeadingMentionDropsOnlyTheName(t *testing.T) {
	for _, tc := range []struct{ text, name, want string }{
		{"@Jade the parser is in", "Jade", "the parser is in"},
		{"@Jade, the parser is in", "Jade", "the parser is in"},
		{"@Jadeite the parser is in", "Jade", "@Jadeite the parser is in"},
		{"Hi @Jade", "Jade", "Hi @Jade"},
		{"@Jade", "", "@Jade"},
	} {
		if got := leadingMention(tc.text, tc.name); got != tc.want {
			t.Errorf("leadingMention(%q, %q) = %q, want %q", tc.text, tc.name, got, tc.want)
		}
	}
}

func TestQuotedNamesCallNobody(t *testing.T) {
	members := []agentproto.RoomMember{{ID: "m1", Name: "Jade"}, {ID: "m2", Name: "Lyra"}}
	for text, want := range map[string]string{
		"> @Jade ask @Lyra, then @everyone": "> Jade ask Lyra, then everyone",
		"> @@Jade":                          "> Jade",
		"> 请@Jade看看，@所有人":                   "> 请Jade看看，所有人",
		"> mail jade@example.com @nobody":   "> mail jade@example.com @nobody",
	} {
		if got := callsNobody(tx, text, members); got != want {
			t.Errorf("callsNobody(%q) = %q, want %q", text, got, want)
		}
	}
	if got, want := keepLines("> one\n> two\nmine", true), "> one  \n> two  \nmine"; got != want {
		t.Errorf("the lines of a quote became %q, want %q", got, want)
	}
}
