package main

import (
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

func TestWorktreesSettingsPanelAndProjectInheritanceUI(t *testing.T) {
	a := newApp()
	a.motion = int(motionOff)
	tx := locales.In("en")

	proj := agentsvc.Project{ID: "proj-alpha", Name: "Alpha", RootPath: "/tmp/alpha"}
	a.agent.index.Projects = []agentsvc.Project{proj}
	def := agentsvc.DefaultWorktreeSettings()
	def.FastCheckout = true
	a.agent.worktreeSettings = &def

	var savedSettings []agentsvc.WorktreeSettings
	var cleanRanForProject string
	a.agent.worktreeActionHooks = &worktreeUIActionHooks{
		onSettingsSaved: func(next agentsvc.WorktreeSettings) {
			savedSettings = append(savedSettings, next)
		},
		onRunCleanupNow: func(projectID string) agentsvc.WorktreeCleanupReport {
			cleanRanForProject = projectID
			return agentsvc.WorktreeCleanupReport{
				Removed: []agentsvc.WorktreeCleanupEntry{{Path: "/tmp/wt/a", Reason: "unchanged"}},
				Kept:    []agentsvc.WorktreeCleanupEntry{{Path: "/tmp/wt/b", Reason: "dirty:uncommitted-changes"}},
			}
		},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.worktreesSettingsSection(c, p, p.SurfaceSubtle)
		})
	}, 760, 820)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})

	// 1. Verify global scope renders calm T3-aligned Creation, Branches, Cleanup sections
	//    (Advanced controls and static Branch prefix are hidden by default!).
	for _, want := range []string{
		tx.WtSetScopeGlobal(),
		tx.WtSetSectionCreation(),
		tx.WtSetStartRemoteLabel(),
		tx.WtSetSectionBranches(),
		tx.WtSetSectionCleanup(),
		tx.WtSetCleanNow(),
		tx.WtSetAdvanced(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in Settings -> Worktrees (texts=%v)", want, tt.Texts())
		}
	}
	if tt.HasText(tx.WtSetFastCheckoutLabel()) || tt.HasText(tx.WtSetBranchPrefixLabel()) || tt.HasText(tx.WtSetKeepAnyLocal()) {
		t.Fatalf("expected Advanced/static-only controls collapsed by default (texts=%v)", tt.Texts())
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "settings-worktrees-global.png", tt)
	}

	// 2. Open Creation Advanced disclosure -> toggle Fast Checkout off.
	a.agent.wtSettingsCreationAdvOpen = true
	tt.Frame()
	clickButtonLabel(t, tt, tx.WtSetFastCheckoutLabel())
	if len(savedSettings) == 0 || savedSettings[len(savedSettings)-1].FastCheckout {
		t.Fatalf("expected FastCheckout toggled off and saved, got %+v", savedSettings)
	}

	// 3. Switch Branch Naming mode to Static prefix -> Branch prefix input appears.
	clickButtonLabel(t, tt, tx.WtSetBranchModeStatic())
	if savedSettings[len(savedSettings)-1].BranchNamingMode != agentsvc.BranchNamingStatic {
		t.Fatalf("expected BranchNamingMode=static, got %q", savedSettings[len(savedSettings)-1].BranchNamingMode)
	}
	if !tt.HasText(tx.WtSetBranchPrefixLabel()) {
		t.Fatalf("expected Branch prefix input visible in static mode")
	}

	// 4. Collapse Creation Advanced, open Cleanup Advanced disclosure -> switch Keep When tier to Any local files.
	a.agent.wtSettingsCreationAdvOpen = false
	a.agent.wtSettingsCleanupAdvOpen = true
	tt.Frame()
	clickButtonLabel(t, tt, tx.WtSetKeepAnyLocal())
	if savedSettings[len(savedSettings)-1].Cleanup.WorktreeKeepWhen != agentsvc.WorktreeKeepAnyLocalFiles {
		t.Fatalf("expected WorktreeKeepWhen=any-local-files, got %q", savedSettings[len(savedSettings)-1].Cleanup.WorktreeKeepWhen)
	}

	// 5. Click Clean up now and verify report text renders.
	clickButtonLabel(t, tt, tx.WtSetCleanNow())
	if cleanRanForProject != "" {
		t.Fatalf("expected global cleanup run (projectID=''), got %q", cleanRanForProject)
	}
	wantReport := tx.WtSetCleanReportFmt("1", "1")
	if !tt.HasText(wantReport) {
		t.Fatalf("expected cleanup report %q (texts=%v)", wantReport, tt.Texts())
	}

	// 6. Switch to project scope ("Alpha") and toggle Cleanup policy Inherit -> Off -> Custom.
	clickButtonLabel(t, tt, "Alpha")
	if a.agent.wtSettingsScopeProjectID != proj.ID {
		t.Fatalf("expected scope project %q, got %q", proj.ID, a.agent.wtSettingsScopeProjectID)
	}
	if !tt.HasText(tx.WtSetCleanupModeLabel()) {
		t.Fatalf("expected project cleanup mode selector")
	}
	clickButtonLabel(t, tt, tx.WtSetCleanupModeOff())
	last := savedSettings[len(savedSettings)-1]
	if last.ProjectOverrides[proj.ID].CleanupMode != agentsvc.WorktreeCleanupModeOff {
		t.Fatalf("expected project cleanup mode=off, got %+v", last.ProjectOverrides[proj.ID])
	}
	clickButtonLabel(t, tt, tx.WtSetCleanupModeCustom())
	last = savedSettings[len(savedSettings)-1]
	if last.ProjectOverrides[proj.ID].CleanupMode != agentsvc.WorktreeCleanupModeCustom {
		t.Fatalf("expected project cleanup mode=custom, got %+v", last.ProjectOverrides[proj.ID])
	}
}
