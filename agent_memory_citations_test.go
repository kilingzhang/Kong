package main

import (
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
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
		p := a.themePalette(theme.Dark, kit.Colors(theme.Dark))
		surf := a.agentSurfaces(theme, p)
		tones := a.agentChatTones(theme, p)
		var card agentMemoryCitationCard
		a.renderAgentMemoryFile(c.Key("markdown-citation"), agentMemoryFileArgs{
			t: theme, p: p, surf: surf, tones: tones, tx: a.tx(c), serverID: localServerID, card: &card,
			entry: agentproto.MemoryCitationEntryMeta{Path: "MEMORY.MD", LineStart: 1, LineEnd: 4},
			source: agentproto.MemoryCitationSource{
				Path:      filepath.Join(sourceDir, "MEMORY.MD"),
				Excerpt:   "# Development\n\n- **Validate** on `remote`\n- [Checklist](https://example.com)\n- See `related.md`\n- Plain rollout_summaries/prior.md",
				Truncated: true,
			},
		})
		a.renderAgentMemoryFile(c.Key("plain-citation"), agentMemoryFileArgs{
			t: theme, p: p, surf: surf, tones: tones, tx: a.tx(c), serverID: localServerID, card: &card,
			entry:  agentproto.MemoryCitationEntryMeta{Path: "note.txt", LineStart: 1, LineEnd: 1},
			source: agentproto.MemoryCitationSource{Path: "/memories/note.txt", Excerpt: "**literal text**"},
		})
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
