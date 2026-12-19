package sidebar

import (
	"os"
	"path/filepath"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/locales"
)

func TestQuickPaletteTerminalBadgeSkipsDuplicateCwd(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	home = filepath.Clean(home)
	cwd := filepath.Join(home, "sample-corner-store")

	host := &testHost{}
	ctrl := New(host, &SearchState{}, &ShelfState{}, &PaletteState{}, new(string))
	tx := locales.In("en")
	entries := ctrl.collectQuickPaletteTerminals(paletteBuildCtx{
		tx: tx,
		ws: PaletteWorkspaceState{Terminals: []TerminalEntry{
			{BlockID: "t1", Title: "dev@host:~/sample-corner-store", LiveCwd: cwd},
			{BlockID: "t2", Title: "npm run dev", LiveCwd: cwd},
			{BlockID: "t3", Title: "dev@host:~/sample-corner-store", LiveCwd: cwd, Exited: true},
		}},
	})
	if len(entries) != 3 {
		t.Fatalf("expected 3 terminal entries, got %d", len(entries))
	}
	badges := make(map[string]string, len(entries))
	for _, entry := range entries {
		badges[entry.Key] = entry.badge
	}
	if got := badges["term-t1"]; got != "" {
		t.Fatalf("expected no cwd badge when the title already shows it, got %q", got)
	}
	if got, want := badges["term-t2"], pathfmt.ShortenHome(cwd); got != want {
		t.Fatalf("expected cwd badge %q for a command title, got %q", want, got)
	}
	if got, want := badges["term-t3"], tx.TerminalExitedBadge(); got != want {
		t.Fatalf("expected exited badge %q, got %q", want, got)
	}
}

// A project on another device is tagged with that device's name in the
// quick palette; one on this device has no tag.
func TestQuickPaletteProjectTagNamesItsDevice(t *testing.T) {
	host := &testHost{
		projects: []agentproto.Project{
			{ID: "proj-here", Name: "corner-store", RootPath: "/Users/sample/corner-store"},
			{ID: "@studio/proj-there", Name: "garden-planner", RootPath: "/Users/sample/garden-planner"},
		},
		serverLabels: map[string]string{"studio": "Mac Studio"},
	}
	ctrl := New(host, &SearchState{}, &ShelfState{}, &PaletteState{}, new(string))
	entries := ctrl.collectQuickPaletteProjects(paletteBuildCtx{tx: locales.In("en")})
	tags := make(map[string]string, len(entries))
	for _, entry := range entries {
		tags[entry.Key] = entry.tag
	}
	if got := tags["proj-proj-here"]; got != "" {
		t.Fatalf("a project on this device must have no tag, got %q", got)
	}
	if got := tags["proj-@studio/proj-there"]; got != "Mac Studio" {
		t.Fatalf("a project on another device must be tagged with its name, got %q (all %v)", got, tags)
	}
}
