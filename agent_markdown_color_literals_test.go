package main

import (
	chat "kong/internal/ui/chat"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestAgentMarkdownColorLiterals(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 2
	a.prefs.Interface.Material = 1
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.collapsed = true
	a.prefs.Notifications.Working.Enabled = false
	a.prefs.Notifications.Done.Enabled = false
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Markdown Rich Tokens", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	md := "要不要顺手把侧栏所有引擎的品牌色补齐？`codex` 你更偏好哪种颜色：\n\n" +
		"1. **OpenAI 翡翠绿**（`#10a37f` — 和 Antigravity 蓝、Claude 橙区分度最高）\n" +
		"2. **Codex 应用紫蓝**（`#6c63ff`/`#7c6df0` — 贴近 Codex App 图标）\n" +
		"3. **框架色 & 渐变**：`bg-emerald-500`、`ui.Hex(\"#e07a5f\")`、`linear-gradient(135deg, #10a37f, #6c63ff)`\n\n" +
		"- 快捷键：按 <kbd>⌘K</kbd> 或 <kbd>⌘</kbd>+<kbd>⇧</kbd>+<kbd>P</kbd>\n" +
		"- 接口：`GET /api/v1/sessions` → `200 OK`；`DELETE /api/v1/cache` → `503 Service Unavailable`\n" +
		"- 时间与 Cron：2026-11-23T01:40:40+08:00、`1795369240`、`*/5 * * * *`\n\n" +
		"```mermaid\nflowchart LR\n  User[用户输入] --> Kong[Kong Markdown]\n  Kong --> Color[色卡与语义渲染]\n```\n"

	now := time.Now()
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "a-1", TurnID: "t-1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: md},
	}
	sv.Disclosures.TurnCompletedAtMs["t-1"] = now.UnixMilli()
	sv.ContentSeq++

	tt := ui.NewTesterWith(a.view, 900, 760, ui.TesterOptions{Dark: true, Preferences: ui.Preferences{ReduceMotion: true}})
	tt.SetScale(2)
	tt.SetVibrancy(false)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	pv := a.chatCtrl().State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	pv.Creating.PinnedBottom = false
	pv.Scroll.Y = 0
	tt.Frame()
	tt.Frame()

	if pv.MdLayout.MdOptsDark == nil || !pv.MdLayout.MdOptsDark.ColorLiterals || !pv.MdLayout.MdOptsDark.RichTokens {
		t.Fatal("expected dark markdown options to enable ColorLiterals and RichTokens")
	}
	if pv.MdLayout.MdOptsDark.OnTokenClick == nil || pv.MdLayout.MdOptsDark.TokenPreview == nil || pv.MdLayout.MdOptsDark.TokenMenu == nil {
		t.Fatal("expected interactive token callbacks wired on dark markdown options")
	}
	if pv.MdLayout.MdOptsDark.Code == nil || pv.MdLayout.MdOptsDark.Code["mermaid"] == nil {
		t.Fatal("expected mermaid code block renderer wired in chat markdown options")
	}

	foundSwatch, foundMermaid := false, false
	for _, txt := range tt.Texts() {
		if strings.ContainsRune(txt, '\uFFFC') && strings.Contains(txt, "#10a37f") && utf8.ValidString(txt) {
			foundSwatch = true
		}
		if txt == "Mermaid" {
			foundMermaid = true
		}
	}
	if !foundSwatch {
		t.Fatalf("expected rendered markdown to contain inline color swatch before #10a37f, texts=%q", tt.Texts())
	}
	if !foundMermaid {
		t.Fatalf("expected chat markdown to render Mermaid diagram card, texts=%q", tt.Texts())
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "markdown_rich_tokens_dark.png", tt)
		a.prefs.Interface.Scheme = 1
		tt.SetDark(false)
		tt.Frame()
		tt.Frame()
		if pv.MdLayout.MdOptsLight == nil || !pv.MdLayout.MdOptsLight.ColorLiterals || !pv.MdLayout.MdOptsLight.RichTokens {
			t.Fatal("expected light markdown options to enable ColorLiterals and RichTokens")
		}
		writeRender(t, dir, "markdown_rich_tokens_light.png", tt)
	}
}
