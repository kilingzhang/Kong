package projectsetup

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestReadAtStartPicksWhatAgentsReadFirst(t *testing.T) {
	root := t.TempDir()
	put := func(rel, text string) {
		t.Helper()
		file := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"AGENTS.md", "README.md", "src/main.go", "docs/CLAUDE.md",
		".claude/rules/style.md", ".claude/agents/reviewer.md", ".claude/commands/go/test.md",
		".claude/skills/one/SKILL.md", ".claude/skills/one/references/long.md", ".claude/skills/one/run.py",
		".claude/settings.json", ".claude/hooks/check.sh",
		".agents/skills/two/SKILL.md", ".agents/plugins/x/README.md",
		".cursor/rules/a.mdc", ".gemini/commands/b.toml", ".opencode/node_modules/pkg/README.md", ".pi/npm/pkg/README.md",
		"elsewhere/three/SKILL.md",
	} {
		put(rel, "text")
	}
	put(".claude/rules/huge.md", strings.Repeat("x", maxStartText+1))
	put(".claude/commands/hooked.md", "---\nhooks:\n  Stop: []\n---\n")
	want := []string{
		".git/HEAD", ".git/config", "AGENTS.md",
		".agents/skills/two/SKILL.md",
		".claude/agents/reviewer.md", ".claude/commands/go/test.md", ".claude/rules/style.md", ".claude/skills/one/SKILL.md",
		".cursor/rules/a.mdc", ".gemini/commands/b.toml",
	}
	if runtime.GOOS != "windows" { // Links need a permission there.
		for link, target := range map[string]string{
			"CLAUDE.md":             "AGENTS.md",
			".claude/skills/two":    "../../.agents/skills/two",
			".claude/skills/three":  "../../elsewhere/three",
			".claude/skills/beyond": t.TempDir(),
		} {
			if err := os.Symlink(target, filepath.Join(root, filepath.FromSlash(link))); err != nil {
				t.Fatal(err)
			}
		}
		want = append(want, "elsewhere/three/SKILL.md")
	}
	got := ReadAtStart(root)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestReadAtStartIsBounded(t *testing.T) {
	root := t.TempDir()
	rules := filepath.Join(root, ".claude", "rules")
	if err := os.MkdirAll(rules, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if err := os.WriteFile(filepath.Join(rules, string(rune('A'+i))+".md"), make([]byte, 20<<10), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, most := len(ReadAtStart(root))-2, maxStartBytes/(20<<10); got != most {
		t.Errorf("%d files of 20 KB each, want %d", got, most)
	}
}
