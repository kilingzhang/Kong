package main

import (
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

func clickControlRole(t *testing.T, tt *ui.Tester, role ui.Role, label string) {
	t.Helper()
	info, ok := tt.AccessByRole(role, label)
	if !ok {
		t.Fatalf("missing control role=%v label=%q (texts=%v)", role, label, tt.Texts())
	}
	tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	tt.Frame()
}

func selectOptionInSettingsSelect(t *testing.T, tt *ui.Tester, triggerLabel, optionLabel string) {
	t.Helper()
	clickControlRole(t, tt, ui.RolePopUpButton, triggerLabel)
	// Pop-up menu options render as menu items / options.
	for _, role := range []ui.Role{ui.RoleMenuItem, ui.RoleOption, ui.RoleButton} {
		if info, ok := tt.AccessByRole(role, optionLabel); ok {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			return
		}
	}
	t.Fatalf("missing option %q after opening select %q (texts=%v)", optionLabel, triggerLabel, tt.Texts())
}

func TestWorktreesSettingsPanelAndProjectInheritanceUI(t *testing.T) {
	a := newApp()
	a.motion = int(motionOff)
	tx := locales.In("en")

	// Include duplicate folder names, a Creation Mode project, AND a remote-machine project
	// to verify machine filtering, Creation exclusion, and duplicate-name disambiguation!
	projA := agentsvc.Project{ID: "proj-alpha", Name: "Alpha", RootPath: "/tmp/work/Alpha"}
	projDup1 := agentsvc.Project{ID: "proj-dup-1", Name: "07", RootPath: "/tmp/team-a/07"}
	projDup2 := agentsvc.Project{ID: "proj-dup-2", Name: "07", RootPath: "/tmp/team-b/07"}
	projRemote := agentsvc.Project{ID: "@srv-remote-1/proj-rem-1", Name: "07", RootPath: "/Users/dev/07"}
	projCreation := agentsvc.Project{
		ID:       "proj-creation",
		Name:     "CreationModeProj",
		RootPath: "/tmp/kong",
		Meta:     map[string]string{agentsvc.ProjectMetaSystemKey: agentsvc.SessionRoleCreation},
	}
	a.agent.index.Projects = []agentsvc.Project{projA, projDup1, projDup2, projRemote, projCreation}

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

	// Verify scope dropdown excludes remote-machine projects AND Creation Mode, and disambiguates
	// duplicate names on the selected machine ("team-a/07", "team-b/07").
	scopeOpts := a.worktreeScopeProjects(tx)
	if len(scopeOpts) != 4 {
		t.Fatalf("expected 4 scope options (All + 3 local user projects, excluding remote & Creation), got %+v", scopeOpts)
	}
	if scopeOpts[2].Label != "team-a/07" || scopeOpts[3].Label != "team-b/07" {
		t.Fatalf("expected disambiguated duplicate folder labels, got %+v", scopeOpts)
	}
	for _, opt := range scopeOpts {
		if opt.Value == projRemote.ID {
			t.Fatalf("remote-machine project %q must not appear when local machine is selected", projRemote.ID)
		}
	}

	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		_, _, cardColor, _, _, _, _, _ := settingsSurfacesFor(theme)
		ui.Column(c).Fill().Background(p.Canvas).Padding(20).Children(func() {
			a.worktreesSettingsSection(c, p, cardColor)
		})
	}, 760, 860)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})

	// 1. Default view: single scope dropdown (NOT a pill wall!), Creation, Branches, Cleanup, collapsed Advanced.
	for _, want := range []string{
		tx.WtSetScopeApplying(),
		tx.WtSetScopeAllProjects(),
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
	if tt.HasText("team-a/07") || tt.HasText("Alpha") || tt.HasText("CreationModeProj") {
		t.Fatalf("expected projects hidden inside scope dropdown, not rendered as a pill wall (texts=%v)", tt.Texts())
	}
	if tt.HasText(tx.WtSetFastCheckoutLabel()) || tt.HasText(tx.WtSetBranchPrefixLabel()) || tt.HasText(tx.WtSetKeepWhenLabel()) {
		t.Fatalf("expected Advanced/static-only controls collapsed by default (texts=%v)", tt.Texts())
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "settings-worktrees-global.png", tt)
	}

	// 2. Toggle RetentionControl Switch ON for Delete after days -> defaults to 8 days + shows stepper; click '+' -> 9 days!
	clickControlRole(t, tt, ui.RoleSwitch, tx.WtSetRuleAfterDays())
	if len(savedSettings) == 0 || savedSettings[len(savedSettings)-1].Cleanup.WorktreeAfterDays == nil || *savedSettings[len(savedSettings)-1].Cleanup.WorktreeAfterDays != 8 {
		t.Fatalf("expected WorktreeAfterDays=8 on switch enable, got %+v", savedSettings)
	}
	clickButtonLabel(t, tt, "+ "+tx.WtSetRuleAfterDays())
	if savedSettings[len(savedSettings)-1].Cleanup.WorktreeAfterDays == nil || *savedSettings[len(savedSettings)-1].Cleanup.WorktreeAfterDays != 9 {
		t.Fatalf("expected WorktreeAfterDays=9 after increment, got %+v", savedSettings[len(savedSettings)-1].Cleanup.WorktreeAfterDays)
	}

	// 3. Expand Creation Advanced -> toggle Fast Checkout off via native Switch.
	a.agent.wtSettingsCreationAdvOpen = true
	tt.Frame()
	clickControlRole(t, tt, ui.RoleSwitch, tx.WtSetFastCheckoutLabel())
	if savedSettings[len(savedSettings)-1].FastCheckout {
		t.Fatalf("expected FastCheckout=false after toggle")
	}
	a.agent.wtSettingsCreationAdvOpen = false
	tt.Frame()

	// 4. Switch Branch Naming mode via native Select to Static prefix -> Branch prefix field appears.
	selectOptionInSettingsSelect(t, tt, tx.WtSetBranchModeLabel(), tx.WtSetBranchModeStatic())
	if savedSettings[len(savedSettings)-1].BranchNamingMode != agentsvc.BranchNamingStatic {
		t.Fatalf("expected BranchNamingMode=static, got %q", savedSettings[len(savedSettings)-1].BranchNamingMode)
	}
	if !tt.HasText(tx.WtSetBranchPrefixLabel()) {
		t.Fatalf("expected Branch prefix field visible in static mode")
	}

	// 5. Click Clean up now and verify report renders.
	clickButtonLabel(t, tt, tx.WtSetCleanNow())
	if cleanRanForProject != "" {
		t.Fatalf("expected global cleanup run (projectID=''), got %q", cleanRanForProject)
	}
	if !tt.HasText(tx.WtSetCleanReportFmt("1", "1")) {
		t.Fatalf("expected cleanup report visible (texts=%v)", tt.Texts())
	}

	// 6. Switch scope via single Scope Select dropdown to "Alpha" -> project cleanup policy select appears!
	selectOptionInSettingsSelect(t, tt, tx.WtSetScopeLabel(), "Alpha")
	if a.agent.wtSettingsScopeProjectID != projA.ID {
		t.Fatalf("expected scope project %q, got %q", projA.ID, a.agent.wtSettingsScopeProjectID)
	}
	if !tt.HasText(tx.WtSetCleanupModeLabel()) {
		t.Fatalf("expected project cleanup policy row")
	}
	selectOptionInSettingsSelect(t, tt, tx.WtSetCleanupModeLabel(), tx.WtSetCleanupModeOff())
	if savedSettings[len(savedSettings)-1].ProjectOverrides[projA.ID].CleanupMode != agentsvc.WorktreeCleanupModeOff {
		t.Fatalf("expected project cleanup mode=off, got %+v", savedSettings[len(savedSettings)-1].ProjectOverrides[projA.ID])
	}
	selectOptionInSettingsSelect(t, tt, tx.WtSetCleanupModeLabel(), tx.WtSetCleanupModeCustom())
	if savedSettings[len(savedSettings)-1].ProjectOverrides[projA.ID].CleanupMode != agentsvc.WorktreeCleanupModeCustom {
		t.Fatalf("expected project cleanup mode=custom, got %+v", savedSettings[len(savedSettings)-1].ProjectOverrides[projA.ID])
	}
}
