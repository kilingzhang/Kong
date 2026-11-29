package main

import (
	"bytes"
	"image/png"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
)

func TestFilePreviewSkillCardHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	skillDir := filepath.Join(proj.RootPath, "skills", "app-experience-study")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	skillText := "---\n" +
		"name: app-experience-study\n" +
		"description: \"Study an app's visual, motion and interaction details.\"\n" +
		"license: MIT\n" +
		"when_to_use: \"When studying a reference app.\"\n" +
		"metadata:\n" +
		"  version: \"1.2.0\"\n" +
		"---\n\n# App Experience Study\n\nBody paragraph.\n"
	if err := os.WriteFile(skillPath, []byte(skillText), 0o644); err != nil {
		t.Fatal(err)
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: skillPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	snap, ok := a.explorer().PreviewSnapshot(blk.ID)
	if !ok || snap.KindName != "markdown" || !snap.MarkdownPreviewMode {
		t.Fatalf("skill preview state = snap %+v ok=%v", snap, ok)
	}
	if !tt.HasText("Skill") || !tt.HasText("app-experience-study") || !tt.HasText("When to use") || !tt.HasText("License") {
		t.Fatalf("skill card labels missing: %v", tt.Texts())
	}
	if !tt.HasText("Study an app's visual, motion and interaction details.") {
		t.Fatalf("skill description missing: %v", tt.Texts())
	}
	if !tt.HasText("App Experience Study") || tt.HasText("description:") {
		t.Fatalf("markdown body/front matter rendering wrong: %v", tt.Texts())
	}
	if footer := tt.Texts(); !containsText(footer, "Skill") {
		t.Fatalf("skill footer label missing: %v", footer)
	}

	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.MarkdownPreviewMode || snap.LineCount != 13 || tt.HasText("When to use") {
		t.Fatalf("source mode should show raw markdown editor, snap=%+v texts=%v", snap, tt.Texts())
	}
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if !snap.MarkdownPreviewMode || !tt.HasText("Skill") {
		t.Fatal("rendered skill card did not return")
	}

	if icon := kit.FilePreviewIconForPath(skillPath); icon.Symbol != "sparkles" {
		t.Fatalf("SKILL.md icon = %+v", icon)
	}
}

func TestFilePreviewSkillCardReferencedFileUpdatesPaneTitle(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	skillDir := filepath.Join(proj.RootPath, "skills", "app-experience-study")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	skillText := "---\n" +
		"name: app-experience-study\n" +
		"description: \"Study an app's visual, motion and interaction details.\"\n" +
		"---\n\n# App Experience Study\n\nRead references/checklist.md.\n"
	if err := os.WriteFile(skillPath, []byte(skillText), 0o644); err != nil {
		t.Fatal(err)
	}
	refPath := filepath.Join(skillDir, "references", "checklist.md")
	contextTestWrite(t, refPath, "# Checklist\n\n- Compare motion.\n")

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: skillPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	snap, ok := a.explorer().PreviewSnapshot(blk.ID)
	if !ok || snap.Path != skillPath {
		t.Fatalf("initial preview path = %+v (ok=%v)", snap, ok)
	}

	click(t, tt, "references/checklist.md")
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.Path != refPath {
		t.Fatalf("preview path after opening the referenced file = %q, want %q", snap.Path, refPath)
	}
	if blk.FilePath != refPath {
		t.Fatalf("pane title path = %q, want %q", blk.FilePath, refPath)
	}
	if !tt.HasText("checklist.md") {
		t.Fatalf("pane title did not follow the referenced file, texts=%v", tt.Texts())
	}
}

func containsText(texts []string, want string) bool {
	for _, text := range texts {
		if text == want {
			return true
		}
	}
	return false
}

func TestFilePreviewSkillHeadlessSnapshots(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	saveSnapshot := func(name string, tt *testpreview.Tester) {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := testpreview.NewTester(t, a.view, 1280, 820)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	skillDir := filepath.Join(proj.RootPath, "skills", "app-experience-study")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	skillText := "---\n" +
		"name: app-experience-study\n" +
		"description: \"当用户要求让 agent 学习或拆解现有 App 的视觉、动效、质感、手感，逐帧分析交互录屏时使用。适用于桌面、移动端和 Web App。\"\n" +
		"license: MIT\n" +
		"when_to_use: \"研究新 App 的交互与动效，或为高保真复刻建立参考规格时使用。\"\n" +
		"metadata:\n" +
		"  version: \"1.2.0\"\n" +
		"  date: \"2026-11-10\"\n" +
		"---\n\n# App 体验拆解与复刻研究\n\n## 目标\n\n把参考 App 的体验拆成可复用的规格，再按同一套规格实现。\n\n参考 references/checklist.md 与 scripts/capture.sh。缺失 references/missing.md。\n"
	if err := os.WriteFile(skillPath, []byte(skillText), 0o644); err != nil {
		t.Fatal(err)
	}
	contextTestWrite(t, filepath.Join(skillDir, "references", "checklist.md"), "# Checklist\n\n- Compare motion.\n")
	contextTestWrite(t, filepath.Join(skillDir, "scripts", "capture.sh"), "echo capture\n")
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: skillPath, Line: 1})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if snap, ok := a.explorer().PreviewSnapshot(blk.ID); blk == nil || !ok || !snap.MarkdownPreviewMode {
		t.Fatal("expected a line-linked SKILL.md to open in Rendered Preview")
	}
	saveSnapshot("skill-card-light", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot("skill-card-dark", tt)

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	contextTestWrite(t, filepath.Join(proj.RootPath, "AGENTS.md"), "# Root instructions\n\nRead @skills/app-experience-study/SKILL.md and @docs/RULES.md.\n\n## Rules\n\nUse the shared style.\n")
	contextTestWrite(t, filepath.Join(proj.RootPath, "docs", "RULES.md"), "# Rules\n\n## Rules\n\nUse tabs.\n")
	agentsPath := filepath.Join(proj.RootPath, "AGENTS.md")
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: agentsPath})
	tt.Frame()
	saveSnapshot("agent-context-light", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot("agent-context-dark", tt)
}
