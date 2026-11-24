package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func TestAgentMemoryCitationRendersMarkdownExcerpt(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	sourceDir := t.TempDir()
	related := filepath.Join(sourceDir, "related.md")
	if err := os.WriteFile(related, []byte("# Related"), 0600); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.themePalette(theme.Dark, uiColors(theme.Dark))
		surf := a.agentSurfaces(theme, p)
		tones := a.agentChatTones(theme, p)
		var card agentMemoryCitationCard
		a.renderAgentMemoryFile(c.Key("markdown-citation"), theme, p, surf, tones, a.tx(c), "", "", localServerID, &card,
			agentsvc.MemoryCitationEntryMeta{Path: "MEMORY.MD", LineStart: 1, LineEnd: 4},
			agentsvc.MemoryCitationSource{
				Path:      filepath.Join(sourceDir, "MEMORY.MD"),
				Excerpt:   "# Development\n\n- **Validate** on `remote`\n- [Checklist](https://example.com)\n- See `related.md`\n- Plain rollout_summaries/prior.md",
				Truncated: true,
			}, false, false)
		a.renderAgentMemoryFile(c.Key("plain-citation"), theme, p, surf, tones, a.tx(c), "", "", localServerID, &card,
			agentsvc.MemoryCitationEntryMeta{Path: "note.txt", LineStart: 1, LineEnd: 1},
			agentsvc.MemoryCitationSource{Path: "/memories/note.txt", Excerpt: "**literal text**"}, false, false)
	}, 430, 340)
	if _, ok := tt.AccessByRole(ui.RoleHeading, "Development"); !ok {
		t.Fatalf("missing Markdown heading; texts=%q", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleLink, "Checklist"); !ok {
		t.Fatalf("missing Markdown link; texts=%q", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleLink, "related.md"); !ok {
		t.Fatalf("missing shared inline-code file link; texts=%q", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleLink, "rollout_summaries/prior.md"); ok {
		t.Fatal("plain path was turned into a link")
	}
	for _, want := range []string{"Validate on remote", "Plain rollout_summaries/prior.md", "…", "**literal text**"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}
