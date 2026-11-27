package main

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"

	"kong/internal/client/previewfs"
)

func TestParseMarkdownFrontMatterSkill(t *testing.T) {
	text := "---\n" +
		"name: app-experience-study\n" +
		"description: \"当用户要求让 agent 学习或拆解现有 App 的视觉、动效和手感时使用。\"\n" +
		"license: MIT\n" +
		"when_to_use: \"研究新 App 的交互与动效时。\"\n" +
		"allowed-tools: Read, Grep\n" +
		"metadata:\n" +
		"  version: \"1.2.0\"\n" +
		"  date: \"2026-11-10\"\n" +
		"  display_name: \"App 体验拆解与复刻研究\"\n" +
		"---\n" +
		"\n" +
		"# App 体验拆解与复刻研究\n\n目标\n"

	fm := parseMarkdownFrontMatter("/tmp/skills/app-experience-study/SKILL.md", text)
	if fm == nil {
		t.Fatal("expected front matter")
	}
	if !fm.IsSkill {
		t.Fatal("SKILL.md should be marked as a skill")
	}
	if fm.Name != "app-experience-study" {
		t.Fatalf("name = %q", fm.Name)
	}
	if fm.Title != "App 体验拆解与复刻研究" {
		t.Fatalf("title = %q", fm.Title)
	}
	if !strings.Contains(fm.Description, "学习或拆解") {
		t.Fatalf("description = %q", fm.Description)
	}
	if fm.License != "MIT" || !strings.Contains(fm.WhenToUse, "动效") {
		t.Fatalf("license/when = %q / %q", fm.License, fm.WhenToUse)
	}
	if fm.metadataField("version") != "1.2.0" || fm.metadataField("date") != "2026-11-10" {
		t.Fatalf("metadata = %+v", fm.Metadata)
	}
	if !strings.HasPrefix(fm.Body, "# App 体验拆解与复刻研究") {
		t.Fatalf("body = %q", fm.Body)
	}
	if got := fm.field("allowed-tools"); got != "Read, Grep" {
		t.Fatalf("allowed-tools = %q", got)
	}
}

func TestParseMarkdownFrontMatterForms(t *testing.T) {
	folded := parseMarkdownFrontMatter("notes.md", "---\ntitle: Notes\ndescription: >\n  first line\n  second line\n---\nbody\n")
	if folded == nil || folded.Description != "first line second line" || folded.Title != "Notes" {
		t.Fatalf("folded front matter = %+v", folded)
	}
	if folded.IsSkill || folded.Title != "Notes" {
		t.Fatalf("non-skill title/isSkill = %q/%v", folded.Title, folded.IsSkill)
	}

	single := parseMarkdownFrontMatter("x.md", "---\nname: 'quoted ''value'''\n---\nbody")
	if single == nil || single.Name != "quoted 'value'" {
		t.Fatalf("single quotes = %+v", single)
	}

	if got := parseMarkdownFrontMatter("x.md", "# no front matter\n"); got != nil {
		t.Fatalf("plain markdown parsed as front matter: %+v", got)
	}
	if got := parseMarkdownFrontMatter("x.md", "---\nname: broken\n\n# body\n"); got != nil {
		t.Fatalf("unterminated front matter parsed: %+v", got)
	}

	empty := parseMarkdownFrontMatter("README.md", "---\n---\n# Title\n")
	if empty == nil || empty.Title != "README" || !strings.HasPrefix(empty.Body, "# Title") {
		t.Fatalf("empty front matter = %+v", empty)
	}
}

func TestFilePreviewSkillCardHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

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

	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: skillPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	fp := a.paneMaps.filePreviews[blk.ID]
	if fp.kind != fileKindMarkdown || !fp.mdView.mdPreviewMode || fp.frontMatter == nil {
		t.Fatalf("skill preview state = kind %d, preview %v, fm %+v", fp.kind, fp.mdView.mdPreviewMode, fp.frontMatter)
	}
	if !fp.frontMatter.IsSkill || fp.frontMatter.Title != "app-experience-study" {
		t.Fatalf("skill front matter = %+v", fp.frontMatter)
	}
	if !tt.HasText("Skill") || !tt.HasText("When to use") || !tt.HasText("License") {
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
	if fp.edState.Buffer == nil || fp.edState.Buffer.Line(0) != "---" {
		t.Fatal("source mode should show the raw front matter")
	}
	if !strings.HasPrefix(fp.edState.Buffer.Line(1), "name:") {
		t.Fatalf("source line 2 = %q", fp.edState.Buffer.Line(1))
	}
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()
	if !fp.mdView.mdPreviewMode || !tt.HasText("Skill") {
		t.Fatal("rendered skill card did not return")
	}

	if icon := filePreviewIconForPath(skillPath); icon.symbol != "sparkles" {
		t.Fatalf("SKILL.md icon = %+v", icon)
	}
}

func TestFilePreviewSkillCardReferencedFileUpdatesPaneTitle(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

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

	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: skillPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	fp := a.paneMaps.filePreviews[blk.ID]
	if fp == nil || fp.path != skillPath {
		t.Fatalf("initial preview path = %+v", fp)
	}

	click(t, tt, "references/checklist.md")
	tt.Frame()
	if fp.path != refPath {
		t.Fatalf("preview path after opening the referenced file = %q, want %q", fp.path, refPath)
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
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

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
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: skillPath, Line: 1})
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if blk == nil || a.paneMaps.filePreviews[blk.ID] == nil || !a.paneMaps.filePreviews[blk.ID].mdView.mdPreviewMode {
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
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: agentsPath})
	tt.Frame()
	saveSnapshot("agent-context-light", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot("agent-context-dark", tt)
}

// parseMarkdownFrontMatter reads a leading YAML block and returns the
// Markdown after it. It accepts the subset agent skills and site pages
// use: top-level keys, quoted or folded values, and a metadata map.
func parseMarkdownFrontMatter(path, text string) *markdownFrontMatter {
	return parseMarkdownFrontMatterFS(previewfs.NoopFS{}, path, text)
}
