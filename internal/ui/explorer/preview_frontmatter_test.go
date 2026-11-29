package explorer

import (
	"kong/internal/client/previewfs"
	"strings"
	"testing"
)

func parseMarkdownFrontMatter(path, text string) *markdownFrontMatter {
	return parseMarkdownFrontMatterFS(previewfs.NoopFS{}, path, text)
}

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
