package main

import (
	"context"
	"kong/internal/agentproto"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *app) currentWorktreeSettingsForServer(serverID string) agentproto.WorktreeSettings {
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	if a.agent.wtPrefsA.worktreeSettingsByServer != nil {
		if s := a.agent.wtPrefsA.worktreeSettingsByServer[target]; s != nil {
			return *s
		}
	}
	if target == localServerID && a.agent.wtPrefsA.worktreeSettings != nil {
		return *a.agent.wtPrefsA.worktreeSettings
	}
	return agentproto.DefaultWorktreeSettings()
}

func (a *app) saveWorktreeSettingsChangeForServer(serverID string, next agentproto.WorktreeSettings) {
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	cp := next
	if a.agent.wtPrefsA.worktreeSettingsByServer == nil {
		a.agent.wtPrefsA.worktreeSettingsByServer = make(map[string]*agentproto.WorktreeSettings)
	}
	a.agent.wtPrefsA.worktreeSettingsByServer[target] = &cp
	if target == localServerID {
		localCopy := cp
		a.agent.wtPrefsA.worktreeSettings = &localCopy
	}
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onSettingsSaved != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onSettingsSaved(cp)
		return
	}
	a.agentUpdateWorktreeSettingsForServer(target, cp, nil)
}

func (a *app) runWorktreeCleanupNowFromSettings(serverID, projectID string) {
	if a.agent.wtPrefsB.wtCleanupBusy {
		return
	}
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	_, rawPID := splitServerEntityID(strings.TrimSpace(projectID))
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onRunCleanupNow != nil {
		rep := a.agent.wtPrefsA.worktreeActionHooks.onRunCleanupNow(rawPID)
		a.agent.wtPrefsB.wtLastCleanupReport = &rep
		return
	}
	a.agent.wtPrefsB.wtCleanupBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var rep agentproto.WorktreeCleanupReport
		_, _, err := a.callAgentRPCWithGeneration(ctx, target, "worktree.cleanup.run", map[string]any{
			"project_id": rawPID,
		}, &rep)
		mygo.RunOnMain(func() {
			a.agent.wtPrefsB.wtCleanupBusy = false
			if err != nil {
				a.queueErrorToast(err)
			} else {
				cp := rep
				a.agent.wtPrefsB.wtLastCleanupReport = &cp
			}
			a.invalidateAllWindows()
		})
	}()
}

// worktreeScopeProjects returns non-archived, non-Creation user projects belonging strictly
// to the currently selected Settings target machine, disambiguating duplicate folder basenames
// on that machine with parent/name.
func (a *app) worktreeScopeProjects(tx locales.Messages) []kit.SelectOption {
	target := a.effectiveSettingsTarget()
	if target == "" {
		target = localServerID
	}
	raw := a.agentUserProjects()
	projs := make([]agentproto.Project, 0, len(raw))
	nameCount := make(map[string]int, len(raw))
	for _, proj := range raw {
		if proj.IsCreation() || proj.ArchivedAt != nil {
			continue
		}
		sid, _ := splitServerEntityID(proj.ID)
		if sid != target {
			continue
		}
		projs = append(projs, proj)
		nameCount[a.projectDisplayName(tx, proj)]++
	}
	if len(projs) == 0 {
		return nil
	}
	opts := make([]kit.SelectOption, 0, len(projs)+1)
	opts = append(opts, kit.SelectOption{Value: "", Label: tx.WtSetScopeAllProjects()})
	for _, proj := range projs {
		label := a.projectDisplayName(tx, proj)
		if nameCount[label] > 1 && strings.TrimSpace(proj.RootPath) != "" {
			parent := filepath.Base(filepath.Dir(filepath.Clean(proj.RootPath)))
			if parent != "" && parent != "." && parent != string(filepath.Separator) {
				label = parent + "/" + label
			}
		}
		opts = append(opts, kit.SelectOption{Value: proj.ID, Label: label})
	}
	return opts
}

type worktreeSettingsViewCtx struct {
	t              *ui.Theme
	p              kit.Palette
	tx             locales.Messages
	target         string
	scopePID       string
	scopeRawPID    string
	isProjectScope bool
	cur            agentproto.WorktreeSettings
	resolved       agentproto.ResolvedWorktreeSettings
}

func (a *app) mutateWorktreeProjectOverride(st worktreeSettingsViewCtx, fn func(ov *agentproto.ProjectWorktreeOverride)) {
	next := a.currentWorktreeSettingsForServer(st.target)
	if next.ProjectOverrides == nil {
		next.ProjectOverrides = make(map[string]agentproto.ProjectWorktreeOverride)
	}
	ov := next.ProjectOverrides[st.scopeRawPID]
	fn(&ov)
	next.ProjectOverrides[st.scopeRawPID] = ov
	a.saveWorktreeSettingsChangeForServer(st.target, next)
}

func (a *app) renderWorktreeRetentionControl(
	c *ui.Context,
	st worktreeSettingsViewCtx,
	keyPrefix string,
	label string,
	curVal *int,
	onChange func(next *int),
) {
	t, p, tx := st.t, st.p, st.tx
	const minDays = 1
	enabled := curVal != nil
	days := 8
	if curVal != nil {
		days = *curVal
	}
	_, _, _, _, _, _, segmentColor, _ := kit.SettingsSurfacesFor(t)
	ui.Row(c.Key(keyPrefix + "-ctrl")).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
		if enabled {
			stepFill := segmentColor
			if t.Dark {
				stepFill = t.Background.Mix(ui.Hex("#ffffff"), .08)
			}
			ui.Row(c.Key(keyPrefix+"-stepper")).Height(kit.WorkspaceControlSize(c, 26)).Radius(7).
				Background(stepFill).Border(1, t.Text.Alpha(.12)).AlignItems(ui.Center).Children(func() {
				decDisabled := days <= minDays
				dec := ui.ButtonBase(c.Key(keyPrefix+"-dec")).Size(24, 24).Center().
					Label("- " + label).Disabled(decDisabled)
				if !decDisabled && dec.Hovered() {
					dec.Background(t.Text.Alpha(.06))
				}
				decFg := p.Text
				if decDisabled {
					decFg = p.Muted.Alpha(.45)
				}
				dec.Children(func() { ui.Text(c, "−").FontSize(13).TextColor(decFg) })
				dec.OnClick(func() {
					nextVal := max(minDays, days-1)
					onChange(&nextVal)
				})

				ui.Row(c).Padding(0, 6).Gap(3).AlignItems(ui.Center).Children(func() {
					ui.Text(c, strconv.Itoa(days)).Font(a.monoFontFamily()).FontSize(12.5).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.WtSetDaysUnit()).FontSize(11.5).TextColor(p.Muted).SingleLine()
				})

				inc := ui.ButtonBase(c.Key(keyPrefix+"-inc")).Size(24, 24).Center().
					Label("+ " + label)
				if inc.Hovered() {
					inc.Background(t.Text.Alpha(.06))
				}
				inc.Children(func() { ui.Text(c, "+").FontSize(13).TextColor(p.Text) })
				inc.OnClick(func() {
					nextVal := min(3650, days+1)
					onChange(&nextVal)
				})
			})
		} else {
			ui.Text(c, tx.WtSetOff()).FontSize(12).TextColor(p.Muted).SingleLine()
		}
		swVal := enabled
		sw := kit.SettingsSwitchKeyed(c.Key(keyPrefix+"-sw"), &swVal).Label(label)
		if sw.Changed() {
			if swVal {
				defDays := 8
				onChange(&defDays)
			} else {
				onChange(nil)
			}
		}
	})
}

func (a *app) renderWorktreeBranchAndDirSection(c *ui.Context, st worktreeSettingsViewCtx) {
	p, tx, resolved := st.p, st.tx, st.resolved
	if !st.isProjectScope {
		if !a.agent.wtPrefsA.wtSettingsDirInited {
			a.agent.wtPrefsA.wtSettingsDirDraft = st.cur.WorktreesDirectory
			a.agent.wtPrefsA.wtSettingsDirInited = true
		}
		kit.SettingsRow(c, p, tx.WtSetDirLabel(), tx.WtSetDirDesc(), func() {
			in := kit.SettingsTextField(c, "wt-set-dir-in", &a.agent.wtPrefsA.wtSettingsDirDraft,
				tx.WtSetDirLabel(), tx.WtSetDirPlaceholder(), 210)
			in.OnSubmit(func() {
				next := a.currentWorktreeSettingsForServer(st.target)
				next.WorktreesDirectory = strings.TrimSpace(a.agent.wtPrefsA.wtSettingsDirDraft)
				a.saveWorktreeSettingsChangeForServer(st.target, next)
			})
		})
		kit.SettingsRule(c, p)
	}

	startRemote := resolved.NewWorktreesStartFromOrigin
	kit.SettingsRow(c, p, tx.WtSetStartRemoteLabel(), tx.WtSetStartRemoteDesc(), func() {
		sw := kit.SettingsSwitchKeyed(c.Key("wt-set-start-remote"), &startRemote).Label(tx.WtSetStartRemoteLabel())
		if sw.Changed() {
			nextVal := startRemote
			if st.isProjectScope {
				a.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) {
					ov.NewWorktreesStartFromOrigin = &nextVal
				})
			} else {
				next := a.currentWorktreeSettingsForServer(st.target)
				next.NewWorktreesStartFromOrigin = nextVal
				a.saveWorktreeSettingsChangeForServer(st.target, next)
			}
		}
	})

	kit.SettingsRule(c, p)
	brMode := agentproto.NormalizeBranchNamingMode(resolved.BranchNamingMode)
	brDesc := tx.WtSetBranchModeDesc()
	if brMode == agentproto.BranchNamingSemantic {
		brDesc = tx.WtSetBranchModeSemanticDesc()
	}
	brOpts := []kit.SelectOption{
		{Value: agentproto.BranchNamingSemantic, Label: tx.WtSetBranchModeSemantic()},
		{Value: agentproto.BranchNamingStatic, Label: tx.WtSetBranchModeStatic()},
		{Value: agentproto.BranchNamingCustom, Label: tx.WtSetBranchModeCustom()},
	}
	kit.SettingsRow(c, p, tx.WtSetBranchModeLabel(), brDesc, func() {
		sel := kit.SettingsSelect(c.Key("wt-set-brmode"), &brMode, brOpts).
			MinWidth(156).Label(tx.WtSetBranchModeLabel())
		if sel.Changed() {
			if st.isProjectScope {
				v := brMode
				a.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) {
					ov.BranchNamingMode = &v
				})
			} else {
				next := a.currentWorktreeSettingsForServer(st.target)
				next.BranchNamingMode = brMode
				a.saveWorktreeSettingsChangeForServer(st.target, next)
			}
		}
	})

	if brMode == agentproto.BranchNamingStatic {
		if !a.agent.wtPrefsA.wtSettingsPrefixInited {
			a.agent.wtPrefsA.wtSettingsPrefixDraft = resolved.BranchNamePrefix
			a.agent.wtPrefsA.wtSettingsPrefixInited = true
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.WtSetBranchPrefixLabel(), tx.WtSetBranchPrefixDesc(), func() {
			in := kit.SettingsTextField(c, "wt-set-prefix-in", &a.agent.wtPrefsA.wtSettingsPrefixDraft,
				tx.WtSetBranchPrefixLabel(), "kong/", 160)
			in.OnSubmit(func() {
				v := strings.TrimSpace(a.agent.wtPrefsA.wtSettingsPrefixDraft)
				if st.isProjectScope {
					a.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) { ov.BranchNamePrefix = &v })
				} else {
					next := a.currentWorktreeSettingsForServer(st.target)
					next.BranchNamePrefix = v
					a.saveWorktreeSettingsChangeForServer(st.target, next)
				}
			})
		})
	}

	if brMode == agentproto.BranchNamingCustom {
		if !a.agent.wtPrefsA.wtSettingsInstrInited {
			a.agent.wtPrefsA.wtSettingsInstrDraft = resolved.BranchNameInstructions
			a.agent.wtPrefsA.wtSettingsInstrInited = true
		}
		kit.SettingsRule(c, p)
		ui.Column(c).FillWidth().Padding(9, 0).Gap(8).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Text(c, tx.WtSetBranchInstrLabel()).FontSize(13).TextColor(p.Text)
				ui.Text(c, tx.WtSetBranchInstrDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			in := kit.SettingsTextField(c, "wt-set-instr-in", &a.agent.wtPrefsA.wtSettingsInstrDraft,
				tx.WtSetBranchInstrLabel(), "", 0).FillWidth()
			in.OnSubmit(func() {
				v := strings.TrimSpace(a.agent.wtPrefsA.wtSettingsInstrDraft)
				if st.isProjectScope {
					a.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) { ov.BranchNameInstructions = &v })
				} else {
					next := a.currentWorktreeSettingsForServer(st.target)
					next.BranchNameInstructions = v
					a.saveWorktreeSettingsChangeForServer(st.target, next)
				}
			})
		})
	}
}

func (a *app) renderWorktreeCleanupSection(c *ui.Context, st worktreeSettingsViewCtx) {
	p, tx := st.p, st.tx
	kit.SettingsRule(c, p)
	cleanupEditable := true
	effectiveRules := st.cur.Cleanup
	if st.isProjectScope {
		ov := st.cur.ProjectOverrides[st.scopeRawPID]
		mode := ov.CleanupMode
		if mode == "" {
			mode = agentproto.WorktreeCleanupModeInherit
		}
		modeDesc := tx.WtSetCleanupModeInheritDesc()
		switch mode {
		case agentproto.WorktreeCleanupModeOff:
			modeDesc = tx.WtSetCleanupModeOffDesc()
		case agentproto.WorktreeCleanupModeCustom:
			modeDesc = tx.WtSetCleanupModeCustomDesc()
		}
		modeOpts := []kit.SelectOption{
			{Value: agentproto.WorktreeCleanupModeInherit, Label: tx.WtSetCleanupModeInherit()},
			{Value: agentproto.WorktreeCleanupModeOff, Label: tx.WtSetCleanupModeOff()},
			{Value: agentproto.WorktreeCleanupModeCustom, Label: tx.WtSetCleanupModeCustom()},
		}
		kit.SettingsRow(c, p, tx.WtSetCleanupModeLabel(), modeDesc, func() {
			sel := kit.SettingsSelect(c.Key("wt-set-cmode"), &mode, modeOpts).
				MinWidth(140).Label(tx.WtSetCleanupModeLabel())
			if sel.Changed() {
				a.mutateWorktreeProjectOverride(st, func(o *agentproto.ProjectWorktreeOverride) {
					o.CleanupMode = mode
					if mode == agentproto.WorktreeCleanupModeCustom && o.Cleanup == nil {
						cCopy := st.cur.Cleanup
						o.Cleanup = &cCopy
					}
				})
			}
		})
		cleanupEditable = mode == agentproto.WorktreeCleanupModeCustom
		if ov.Cleanup != nil {
			effectiveRules = *ov.Cleanup
		}
		if cleanupEditable {
			kit.SettingsRule(c, p)
		}
	}

	if !cleanupEditable {
		return
	}
	saveCleanup := func(fn func(r *agentproto.WorktreeCleanupRules)) {
		if st.isProjectScope {
			a.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) {
				if ov.Cleanup == nil {
					cCopy := st.cur.Cleanup
					ov.Cleanup = &cCopy
				}
				fn(ov.Cleanup)
			})
		} else {
			next := a.currentWorktreeSettingsForServer(st.target)
			fn(&next.Cleanup)
			a.saveWorktreeSettingsChangeForServer(st.target, next)
		}
	}

	onDel := effectiveRules.WorktreeOnDelete
	kit.SettingsRow(c, p, tx.WtSetRuleOnDelete(), tx.WtSetRuleOnDeleteDesc(), func() {
		sw := kit.SettingsSwitchKeyed(c.Key("wt-set-on-del"), &onDel).Label(tx.WtSetRuleOnDelete())
		if sw.Changed() {
			saveCleanup(func(r *agentproto.WorktreeCleanupRules) { r.WorktreeOnDelete = onDel })
		}
	})
	kit.SettingsRule(c, p)

	onMerge := effectiveRules.WorktreeOnMerge
	kit.SettingsRow(c, p, tx.WtSetRuleOnMerge(), tx.WtSetRuleOnMergeDesc(), func() {
		sw := kit.SettingsSwitchKeyed(c.Key("wt-set-on-merge"), &onMerge).Label(tx.WtSetRuleOnMerge())
		if sw.Changed() {
			saveCleanup(func(r *agentproto.WorktreeCleanupRules) { r.WorktreeOnMerge = onMerge })
		}
	})
	kit.SettingsRule(c, p)

	kit.SettingsRow(c, p, tx.WtSetRuleAfterDays(), tx.WtSetRuleAfterDaysDesc(), func() {
		a.renderWorktreeRetentionControl(c, st, "wt-set-after-days", tx.WtSetRuleAfterDays(), effectiveRules.WorktreeAfterDays, func(next *int) {
			saveCleanup(func(r *agentproto.WorktreeCleanupRules) { r.WorktreeAfterDays = next })
		})
	})
	kit.SettingsRule(c, p)

	keepVal := agentproto.NormalizeWorktreeKeepWhen(effectiveRules.WorktreeKeepWhen)
	keepDesc := tx.WtSetKeepUncommittedDesc()
	switch keepVal {
	case agentproto.WorktreeKeepAnyLocalFiles:
		keepDesc = tx.WtSetKeepAnyLocalDesc()
	case agentproto.WorktreeKeepTrackedChanges:
		keepDesc = tx.WtSetKeepTrackedDesc()
	}
	keepOpts := []kit.SelectOption{
		{Value: agentproto.WorktreeKeepAnyLocalFiles, Label: tx.WtSetKeepAnyLocal()},
		{Value: agentproto.WorktreeKeepUncommittedChanges, Label: tx.WtSetKeepUncommitted()},
		{Value: agentproto.WorktreeKeepTrackedChanges, Label: tx.WtSetKeepTracked()},
	}
	kit.SettingsRow(c, p, tx.WtSetKeepWhenLabel(), keepDesc, func() {
		sel := kit.SettingsSelect(c.Key("wt-set-keep"), &keepVal, keepOpts).
			MinWidth(156).Label(tx.WtSetKeepWhenLabel())
		if sel.Changed() {
			saveCleanup(func(r *agentproto.WorktreeCleanupRules) { r.WorktreeKeepWhen = keepVal })
		}
	})
}

// worktreesAdvancedSection renders the streamlined Worktrees configuration inside
// Sessions -> Advanced without double-nested Advanced disclosures.
func (a *app) worktreesAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()

	target := a.effectiveSettingsTarget()
	if target == "" {
		target = localServerID
	}
	if a.agent.wtPrefsA.wtSettingsTargetServerID != target {
		a.agent.wtPrefsA.wtSettingsTargetServerID = target
		a.agent.wtPrefsA.wtSettingsScopeProjectID = ""
		a.agent.wtPrefsB.wtLastCleanupReport = nil
		a.agent.wtPrefsB.wtSettingsHydrated = false
		a.agent.wtPrefsA.wtSettingsDirInited = false
		a.agent.wtPrefsA.wtSettingsPrefixInited = false
		a.agent.wtPrefsA.wtSettingsInstrInited = false
		a.agent.wtPrefsA.wtSettingsAfterDaysInited = false
		a.agent.wtPrefsA.wtSettingsSettledInited = false
	}

	if !a.agent.wtPrefsB.wtSettingsHydrated && !a.agent.wtPrefsB.wtSettingsLoading &&
		(a.agent.wtPrefsA.worktreeActionHooks == nil || a.agent.wtPrefsA.worktreeActionHooks.onSettingsSaved == nil) {
		a.agentFetchWorktreeSettingsForServer(target, nil)
	}

	cur := a.currentWorktreeSettingsForServer(target)
	scopeOpts := a.worktreeScopeProjects(tx)
	scopePID := a.agent.wtPrefsA.wtSettingsScopeProjectID
	if scopePID != "" {
		found := false
		for _, opt := range scopeOpts {
			if opt.Value == scopePID {
				found = true
				break
			}
		}
		if !found {
			scopePID = ""
			a.agent.wtPrefsA.wtSettingsScopeProjectID = ""
		}
	}
	isProjectScope := scopePID != ""
	_, scopeRawPID := splitServerEntityID(scopePID)

	resolved := a.resolvedWorktreeSettingsForProject(scopePID)
	if !isProjectScope {
		resolved = agentproto.ResolvedWorktreeSettings{
			WorktreesDirectory:          cur.WorktreesDirectory,
			FastCheckout:                cur.FastCheckout,
			NewWorktreesStartFromOrigin: cur.NewWorktreesStartFromOrigin,
			WorktreeSubmodules:          cur.WorktreeSubmodules,
			BranchNamingMode:            cur.BranchNamingMode,
			BranchNamePrefix:            cur.BranchNamePrefix,
			BranchNameInstructions:      cur.BranchNameInstructions,
			Cleanup:                     cur.Cleanup,
		}
	}
	st := worktreeSettingsViewCtx{
		t: t, p: p, tx: tx, target: target, scopePID: scopePID,
		scopeRawPID: scopeRawPID, isProjectScope: isProjectScope, cur: cur, resolved: resolved,
	}

	ui.Column(c.Key("settings-worktrees-root")).FillWidth().Children(func() {
		kit.SettingsHeadingRow(c, p, tx.SessionsWorktreesHeading(), func() {
			ui.Box(c).Grow(1)
			if a.agent.wtPrefsB.wtLastCleanupReport != nil {
				rep := a.agent.wtPrefsB.wtLastCleanupReport
				ui.Text(c, tx.WtSetCleanReportFmt(strconv.Itoa(len(rep.Removed)), strconv.Itoa(len(rep.Kept)))).
					FontSize(11.5).TextColor(p.Muted).SingleLine()
			}
			kit.SettingsButton(c, "wt-set-clean-now", p, tx.WtSetCleanNow()).
				Disabled(a.agent.wtPrefsB.wtCleanupBusy).OnClick(func() {
				a.runWorktreeCleanupNowFromSettings(target, scopePID)
			})
		}, true)

		if len(scopeOpts) > 0 {
			selectedScope := scopePID
			ui.Row(c.Key("wt-set-scope-bar")).FillWidth().Gap(8).AlignItems(ui.Center).Margin(0, 0, 10, 0).Children(func() {
				ui.Text(c, tx.WtSetScopeApplying()).FontSize(12.5).TextColor(p.Muted).SingleLine()
				sel := kit.SettingsSelect(c.Key("wt-set-scope"), &selectedScope, scopeOpts).
					MinWidth(160).Label(tx.WtSetScopeLabel())
				if sel.Changed() {
					a.agent.wtPrefsA.wtSettingsScopeProjectID = selectedScope
					a.agent.wtPrefsB.wtLastCleanupReport = nil
					a.agent.wtPrefsA.wtSettingsPrefixInited = false
					a.agent.wtPrefsA.wtSettingsInstrInited = false
					a.agent.wtPrefsA.wtSettingsAfterDaysInited = false
					a.agent.wtPrefsA.wtSettingsSettledInited = false
				}
			})
		}

		kit.SettingsCard(c, card, func() {
			a.renderWorktreeBranchAndDirSection(c, st)
			a.renderWorktreeCleanupSection(c, st)
		})
	})
}
