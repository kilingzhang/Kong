package main

import (
	worktreeui "kong/internal/ui/chat/worktree"
	"fmt"
	"kong/internal/agentproto"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

func TestComposerWorktreeReposControlUI(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionOff)
	tx := locales.In("en")

	repos := make([]string, 0, 10)
	for i := 1; i <= 10; i++ {
		repos = append(repos, fmt.Sprintf("/tmp/ws/repo-%02d", i))
	}
	proj := agentproto.Project{
		ID:           "proj-multi",
		Name:         "Workspace",
		RootPath:     "/tmp/ws",
		TrackedRepos: repos,
	}
	a.agent.index.Projects = []agentproto.Project{proj}

	blk := &UIBlock{ID: "blk-multi", ProjectID: proj.ID}
	pv := a.agent.ensurePaneView(blk.ID)
	pv.wtPicker.Mode = agentproto.WorkspaceStrategyWorktree

	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Gap(10).Children(func() {
			a.worktreeUI().RenderComposerReposControl(c, worktreeui.PopoverCtrlArgs{Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx, BlockID: blk.ID, Picker: &pv.wtPicker, Project: proj, MetaCtrlH: 26})
			a.worktreeUI().RenderRepoSwitcher(c, worktreeui.PopoverCtrlArgs{Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx, BlockID: blk.ID, Picker: &pv.wtPicker, RepoPaths: repos[:3]})
		})
	}, 720, 480)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})

	// 1. Default selects all 10 repos -> chip shows "All repos"
	if !tt.HasText(tx.WtReposAllSelected()) {
		t.Fatalf("expected %q chip (texts=%v)", tx.WtReposAllSelected(), tt.Texts())
	}

	// 2. Open checklist popover: >8 repos shows search filter input + repo rows
	clickButtonLabel(t, tt, tx.WtReposAllSelected())
	if !pv.wtPicker.ReposMenuOpen {
		t.Fatalf("expected wtReposMenuOpen=true")
	}
	if !tt.HasText("repo-01") {
		t.Fatalf("expected repo-01 listed in checklist")
	}

	// 3. Uncheck repo-05 inside the floating checklist popover -> selection drops to 9 repos and is remembered per project!
	clickButtonLabel(t, tt, "repo-05")
	if len(pv.wtPicker.SelectedRepos) != 9 {
		t.Fatalf("expected 9 selected repos after unchecking repo-05, got %d", len(pv.wtPicker.SelectedRepos))
	}
	if len(a.agent.wtPrefsB.selectedReposByProject[proj.ID]) != 9 {
		t.Fatalf("expected selection remembered per project, got %d", len(a.agent.wtPrefsB.selectedReposByProject[proj.ID]))
	}

	// 4. Close checklist and verify Thread Details / Diff repo switcher selects active repo path.
	pv.wtPicker.ReposMenuOpen = false
	tt.Frame()
	clickButtonLabel(t, tt, "repo-02")
	if pv.wtPicker.ActiveRepoPath != "/tmp/ws/repo-02" {
		t.Fatalf("expected wtActiveRepoPath=/tmp/ws/repo-02, got %q", pv.wtPicker.ActiveRepoPath)
	}
}
