package sessionsearch

import (
	"fmt"
	"strings"
	"testing"
)

func TestCutPromptKeepsHeadTailAndSignal(t *testing.T) {
	prompt := "请帮我排查这个部署问题，服务启动以后一直报错。" + strings.Repeat("背景信息", 30) +
		"\nError: dial tcp 127.0.0.1:5432: connect: connection refused\n" +
		"timeout while waiting for health check\n" + strings.Repeat("尾部", 20)
	got := CutPrompt(prompt)
	if !strings.Contains(got, "请帮我排查") {
		t.Fatalf("head missing: %q", got)
	}
	if !strings.Contains(got, "connection refused") {
		t.Fatalf("signal line missing: %q", got)
	}
	if !strings.HasSuffix(got, "尾部尾部") {
		t.Fatalf("tail missing: %q", got)
	}
}

func TestIsFiller(t *testing.T) {
	for _, text := range []string{"好", "好的，继续", "嗯嗯", "go on", "开始吧"} {
		if !IsFiller(text) {
			t.Fatalf("IsFiller(%q) = false", text)
		}
	}
	for _, text := range []string{"把部署脚本修一下", "look at the failing test", "不是"} {
		if IsFiller(text) {
			t.Fatalf("IsFiller(%q) = true", text)
		}
	}
}

func TestSelectTurnsDeduplicatesAndKeepsRecent(t *testing.T) {
	turns := make([]Turn, 0, 20)
	for i := 0; i < 20; i++ {
		user := "继续优化部署流程"
		switch i {
		case 6:
			user = "检查数据库迁移失败"
		case 7:
			user = "检查数据库迁移失败的原因"
		case 18:
			user = "最后确认回滚方案"
		case 19:
			user = "把回滚方案写进文档"
		}
		turns = append(turns, Turn{TurnID: string(rune('a' + i)), User: user})
	}
	got := SelectTurns(turns)
	if len(got) > MaxTurns {
		t.Fatalf("len = %d, want <= %d", len(got), MaxTurns)
	}
	if got[len(got)-1].User != "把回滚方案写进文档" {
		t.Fatalf("last turn = %q", got[len(got)-1].User)
	}
	if got[len(got)-2].User != "最后确认回滚方案" {
		t.Fatalf("second last turn = %q", got[len(got)-2].User)
	}
}

func TestSelectTurnsKeepsEarlyTopicAfterManyTurns(t *testing.T) {
	turns := []Turn{{TurnID: "t0", User: "Kubernetes 证书轮换方案"}}
	for i := 1; i < 30; i++ {
		turns = append(turns, Turn{
			TurnID: fmt.Sprintf("t%d", i),
			User:   fmt.Sprintf("topic%02d alpha%d beta%d gamma%d", i, i, i, i),
		})
	}
	got := SelectTurns(turns)
	if len(got) > MaxTurns {
		t.Fatalf("len = %d, want <= %d", len(got), MaxTurns)
	}
	if len(got) == 0 || got[0].User != "Kubernetes 证书轮换方案" {
		t.Fatalf("early topic missing: %+v", got)
	}
	if got[len(got)-1].User != "topic29 alpha29 beta29 gamma29" {
		t.Fatalf("latest topic missing: %+v", got)
	}
}

func TestMergeTurnAndReply(t *testing.T) {
	outline := MergeTurn(Outline{}, BuildTurn("t1", "修复启动报错", ""))
	outline = MergeReply(outline, "t1", "已修复并验证")
	if len(outline.Turns) != 1 || outline.Turns[0].Reply != "已修复并验证" {
		t.Fatalf("outline = %+v", outline)
	}
	outline = MergeTurn(outline, BuildTurn("t1", "修复启动报错", ""))
	if len(outline.Turns) != 1 {
		t.Fatalf("duplicate turn was not merged: %+v", outline.Turns)
	}
}

func TestCleanUserPromptStripsInjectedInstructions(t *testing.T) {
	raw := "# AGENTS.md instructions for /tmp/repo\n\n<INSTRUCTIONS>\nUse tabs.\n</INSTRUCTIONS>\n\n把搜索框改成语义搜索"
	got := CleanUserPrompt(raw)
	if got != "把搜索框改成语义搜索" {
		t.Fatalf("got %q", got)
	}
	if got := CleanUserPrompt("<environment_context><cwd>/tmp</cwd></environment_context>"); got != "" {
		t.Fatalf("environment-only prompt = %q", got)
	}
}
