package main

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

func (a *app) currentWorktreeSettings() agentsvc.WorktreeSettings {
	return a.currentWorktreeSettingsForServer(localServerID)
}

func (a *app) currentWorktreeSettingsForServer(serverID string) agentsvc.WorktreeSettings {
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	if a.agent.worktreeSettingsByServer != nil {
		if s := a.agent.worktreeSettingsByServer[target]; s != nil {
			return *s
		}
	}
	if target == localServerID && a.agent.worktreeSettings != nil {
		return *a.agent.worktreeSettings
	}
	return agentsvc.DefaultWorktreeSettings()
}

func (a *app) saveWorktreeSettingsChangeForServer(serverID string, next agentsvc.WorktreeSettings) {
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	cp := next
	if a.agent.worktreeSettingsByServer == nil {
		a.agent.worktreeSettingsByServer = make(map[string]*agentsvc.WorktreeSettings)
	}
	a.agent.worktreeSettingsByServer[target] = &cp
	if target == localServerID {
		localCopy := cp
		a.agent.worktreeSettings = &localCopy
	}
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onSettingsSaved != nil {
		a.agent.worktreeActionHooks.onSettingsSaved(cp)
		return
	}
	a.agentUpdateWorktreeSettingsForServer(target, cp, nil)
}

func (a *app) runWorktreeCleanupNowFromSettings(serverID, projectID string) {
	if a.agent.wtCleanupBusy {
		return
	}
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	_, rawPID := splitServerEntityID(strings.TrimSpace(projectID))
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onRunCleanupNow != nil {
		rep := a.agent.worktreeActionHooks.onRunCleanupNow(rawPID)
		a.agent.wtLastCleanupReport = &rep
		return
	}
	a.agent.wtCleanupBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var rep agentsvc.WorktreeCleanupReport
		_, _, err := a.callAgentRPCWithGeneration(ctx, target, "worktree.cleanup.run", map[string]any{
			"project_id": rawPID,
		}, &rep)
		mygo.RunOnMain(func() {
			a.agent.wtCleanupBusy = false
			if err != nil {
				a.queueErrorToast(err)
			} else {
				cp := rep
				a.agent.wtLastCleanupReport = &cp
			}
			a.invalidateAllWindows()
		})
	}()
}

// worktreeScopeProjects returns non-archived, non-Creation user projects belonging strictly
// to the currently selected Settings target machine, disambiguating duplicate folder basenames
// on that machine with parent/name.
func (a *app) worktreeScopeProjects(tx locales.Messages) []selectOption {
	target := a.effectiveSettingsTarget()
	if target == "" {
		target = localServerID
	}
	raw := a.agentUserProjects()
	projs := make([]agentsvc.Project, 0, len(raw))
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
	opts := make([]selectOption, 0, len(projs)+1)
	opts = append(opts, selectOption{Value: "", Label: tx.WtSetScopeAllProjects()})
	for _, proj := range projs {
		label := a.projectDisplayName(tx, proj)
		if nameCount[label] > 1 && strings.TrimSpace(proj.RootPath) != "" {
			parent := filepath.Base(filepath.Dir(filepath.Clean(proj.RootPath)))
			if parent != "" && parent != "." && parent != string(filepath.Separator) {
				label = parent + "/" + label
			}
		}
		opts = append(opts, selectOption{Value: proj.ID, Label: label})
	}
	return opts
}

func (a *app) worktreesSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()

	target := a.effectiveSettingsTarget()
	if target == "" {
		target = localServerID
	}
	if a.agent.wtSettingsTargetServerID != target {
		a.agent.wtSettingsTargetServerID = target
		a.agent.wtSettingsScopeProjectID = ""
		a.agent.wtLastCleanupReport = nil
		a.agent.wtSettingsHydrated = false
		a.agent.wtSettingsDirInited = false
		a.agent.wtSettingsPrefixInited = false
		a.agent.wtSettingsInstrInited = false
		a.agent.wtSettingsAfterDaysInited = false
		a.agent.wtSettingsSettledInited = false
	}

	// Hydrate persisted Worktree settings once per selected machine.
	if !a.agent.wtSettingsHydrated && !a.agent.wtSettingsLoading &&
		(a.agent.worktreeActionHooks == nil || a.agent.worktreeActionHooks.onSettingsSaved == nil) {
		a.agentFetchWorktreeSettingsForServer(target, nil)
	}

	cur := a.currentWorktreeSettingsForServer(target)
	saveSettings := func(next agentsvc.WorktreeSettings) {
		a.saveWorktreeSettingsChangeForServer(target, next)
	}
	scopeOpts := a.worktreeScopeProjects(tx)
	scopePID := a.agent.wtSettingsScopeProjectID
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
			a.agent.wtSettingsScopeProjectID = ""
		}
	}
	isProjectScope := scopePID != ""
	_, scopeRawPID := splitServerEntityID(scopePID)

	mutateProjectOverride := func(fn func(ov *agentsvc.ProjectWorktreeOverride)) {
		next := a.currentWorktreeSettingsForServer(target)
		if next.ProjectOverrides == nil {
			next.ProjectOverrides = make(map[string]agentsvc.ProjectWorktreeOverride)
		}
		ov := next.ProjectOverrides[scopeRawPID]
		fn(&ov)
		next.ProjectOverrides[scopeRawPID] = ov
		saveSettings(next)
	}

	// Collapsible Advanced footer inside a settingsCard (matches T3 Code AdvancedSettings.tsx).
	renderAdvancedDisclosure := func(key string, open *bool, content func()) {
		settingsRule(c, p)
		btn := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(36).Padding(6, 0).Gap(6).
			AlignItems(ui.Center).Label(tx.WtSetAdvanced())
		fg := p.Muted
		if btn.Hovered() || *open {
			fg = p.Text
		}
		btn.Children(func() {
			glyph := "▸"
			if *open {
				glyph = "▾"
			}
			ui.Text(c, glyph).FontSize(11).TextColor(fg).Shrink(0)
			ui.Text(c, tx.WtSetAdvanced()).FontSize(12).FontWeight(500).TextColor(fg).Grow(1).SingleLine()
		})
		btn.OnClick(func() { *open = !*open })
		if *open {
			settingsRule(c, p)
			ui.Column(c.Key(key + "-body")).FillWidth().Children(content)
		}
	}

	// T3 Code RetentionControl: Switch + "Off" when disabled; compact [- | N days | +] + Switch when enabled.
	renderRetentionControl := func(
		keyPrefix string,
		label string,
		curVal *int,
		minDays int,
		onChange func(next *int),
	) {
		enabled := curVal != nil
		days := 8
		if curVal != nil {
			days = *curVal
		}
		_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
		ui.Row(c.Key(keyPrefix+"-ctrl")).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
			if enabled {
				stepFill := segmentColor
				if t.Dark {
					stepFill = t.Background.Mix(ui.Hex("#ffffff"), .08)
				}
				ui.Row(c.Key(keyPrefix+"-stepper")).Height(workspaceControlSize(c, 26)).Radius(7).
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
			sw := settingsSwitchKeyed(c.Key(keyPrefix+"-sw"), &swVal).Label(label)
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

	ui.Column(c.Key("settings-worktrees-root")).FillWidth().Children(func() {
		// Top Scope Sentence (exact T3 Code SettingsScopeSentence pattern: single inline dropdown, never a pill wall).
		if len(scopeOpts) > 0 {
			selectedScope := scopePID
			ui.Row(c.Key("wt-set-scope-bar")).FillWidth().Gap(8).AlignItems(ui.Center).Margin(0, 0, 14, 0).Children(func() {
				ui.Text(c, tx.WtSetScopeApplying()).FontSize(12.5).TextColor(p.Muted).SingleLine()
				sel := settingsSelect(c.Key("wt-set-scope"), &selectedScope, scopeOpts).
					MinWidth(160).Label(tx.WtSetScopeLabel())
				if sel.Changed() {
					a.agent.wtSettingsScopeProjectID = selectedScope
					a.agent.wtLastCleanupReport = nil
					a.agent.wtSettingsPrefixInited = false
					a.agent.wtSettingsInstrInited = false
					a.agent.wtSettingsAfterDaysInited = false
					a.agent.wtSettingsSettledInited = false
				}
			})
		}

		// Effective resolved settings for current scope on the selected machine
		resolved := a.resolvedWorktreeSettingsForProject(scopePID)
		if !isProjectScope {
			resolved = agentsvc.ResolvedWorktreeSettings{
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

		// 1. Creation Section (matches T3 Code WorktreesSettings.tsx)
		settingsHeading(c, p, tx.WtSetSectionCreation(), true)
		settingsCard(c, card, func() {
			if !isProjectScope {
				if !a.agent.wtSettingsDirInited {
					a.agent.wtSettingsDirDraft = cur.WorktreesDirectory
					a.agent.wtSettingsDirInited = true
				}
				settingsRow(c, p, tx.WtSetDirLabel(), tx.WtSetDirDesc(), func() {
					in := settingsTextField(c, "wt-set-dir-in", &a.agent.wtSettingsDirDraft,
						tx.WtSetDirLabel(), tx.WtSetDirPlaceholder(), 210)
					in.OnSubmit(func() {
						next := a.currentWorktreeSettingsForServer(target)
						next.WorktreesDirectory = strings.TrimSpace(a.agent.wtSettingsDirDraft)
						saveSettings(next)
					})
				})
				settingsRule(c, p)
			}

			startRemote := resolved.NewWorktreesStartFromOrigin
			settingsRow(c, p, tx.WtSetStartRemoteLabel(), tx.WtSetStartRemoteDesc(), func() {
				sw := settingsSwitchKeyed(c.Key("wt-set-start-remote"), &startRemote).Label(tx.WtSetStartRemoteLabel())
				if sw.Changed() {
					nextVal := startRemote
					if isProjectScope {
						mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) {
							ov.NewWorktreesStartFromOrigin = &nextVal
						})
					} else {
						next := a.currentWorktreeSettingsForServer(target)
						next.NewWorktreesStartFromOrigin = nextVal
						saveSettings(next)
					}
				}
			})

			renderAdvancedDisclosure("wt-set-creation-adv", &a.agent.wtSettingsCreationAdvOpen, func() {
				submodVal := agentsvc.NormalizeWorktreeSubmodules(resolved.WorktreeSubmodules)
				submodOpts := []selectOption{
					{Value: agentsvc.WorktreeSubmodulesRecursive, Label: tx.WtSetSubmodulesRecursive()},
					{Value: agentsvc.WorktreeSubmodulesTopLevel, Label: tx.WtSetSubmodulesTopLevel()},
					{Value: agentsvc.WorktreeSubmodulesNone, Label: tx.WtSetSubmodulesNone()},
				}
				settingsRow(c, p, tx.WtSetSubmodulesLabel(), tx.WtSetSubmodulesDesc(), func() {
					sel := settingsSelect(c.Key("wt-set-submod"), &submodVal, submodOpts).
						MinWidth(148).Label(tx.WtSetSubmodulesLabel())
					if sel.Changed() {
						if isProjectScope {
							v := submodVal
							mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) {
								ov.WorktreeSubmodules = &v
							})
						} else {
							next := a.currentWorktreeSettingsForServer(target)
							next.WorktreeSubmodules = submodVal
							saveSettings(next)
						}
					}
				})
				if !isProjectScope {
					settingsRule(c, p)
					fastCow := cur.FastCheckout
					settingsRow(c, p, tx.WtSetFastCheckoutLabel(), tx.WtSetFastCheckoutDesc(), func() {
						sw := settingsSwitchKeyed(c.Key("wt-set-fast-cow"), &fastCow).Label(tx.WtSetFastCheckoutLabel())
						if sw.Changed() {
							next := a.currentWorktreeSettingsForServer(target)
							next.FastCheckout = fastCow
							saveSettings(next)
						}
					})
				}
			})
		})

		// 2. Branches Section (matches T3 Code BranchNamingSettings.tsx)
		settingsHeading(c, p, tx.WtSetSectionBranches())
		settingsCard(c, card, func() {
			brMode := agentsvc.NormalizeBranchNamingMode(resolved.BranchNamingMode)
			brDesc := tx.WtSetBranchModeDesc()
			if brMode == agentsvc.BranchNamingSemantic {
				brDesc = tx.WtSetBranchModeSemanticDesc()
			}
			brOpts := []selectOption{
				{Value: agentsvc.BranchNamingSemantic, Label: tx.WtSetBranchModeSemantic()},
				{Value: agentsvc.BranchNamingStatic, Label: tx.WtSetBranchModeStatic()},
				{Value: agentsvc.BranchNamingCustom, Label: tx.WtSetBranchModeCustom()},
			}
			settingsRow(c, p, tx.WtSetBranchModeLabel(), brDesc, func() {
				sel := settingsSelect(c.Key("wt-set-brmode"), &brMode, brOpts).
					MinWidth(156).Label(tx.WtSetBranchModeLabel())
				if sel.Changed() {
					if isProjectScope {
						v := brMode
						mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) {
							ov.BranchNamingMode = &v
						})
					} else {
						next := a.currentWorktreeSettingsForServer(target)
						next.BranchNamingMode = brMode
						saveSettings(next)
					}
				}
			})

			if brMode == agentsvc.BranchNamingStatic {
				if !a.agent.wtSettingsPrefixInited {
					a.agent.wtSettingsPrefixDraft = resolved.BranchNamePrefix
					a.agent.wtSettingsPrefixInited = true
				}
				settingsRule(c, p)
				settingsRow(c, p, tx.WtSetBranchPrefixLabel(), tx.WtSetBranchPrefixDesc(), func() {
					in := settingsTextField(c, "wt-set-prefix-in", &a.agent.wtSettingsPrefixDraft,
						tx.WtSetBranchPrefixLabel(), "kong/", 160)
					in.OnSubmit(func() {
						v := strings.TrimSpace(a.agent.wtSettingsPrefixDraft)
						if isProjectScope {
							mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) { ov.BranchNamePrefix = &v })
						} else {
							next := a.currentWorktreeSettingsForServer(target)
							next.BranchNamePrefix = v
							saveSettings(next)
						}
					})
				})
			}

			if brMode == agentsvc.BranchNamingCustom {
				if !a.agent.wtSettingsInstrInited {
					a.agent.wtSettingsInstrDraft = resolved.BranchNameInstructions
					a.agent.wtSettingsInstrInited = true
				}
				settingsRule(c, p)
				ui.Column(c).FillWidth().Padding(9, 0).Gap(8).Children(func() {
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						ui.Text(c, tx.WtSetBranchInstrLabel()).FontSize(13).TextColor(p.Text)
						ui.Text(c, tx.WtSetBranchInstrDesc()).FontSize(11.5).TextColor(p.Muted)
					})
					in := settingsTextField(c, "wt-set-instr-in", &a.agent.wtSettingsInstrDraft,
						tx.WtSetBranchInstrLabel(), "", 0).FillWidth()
					in.OnSubmit(func() {
						v := strings.TrimSpace(a.agent.wtSettingsInstrDraft)
						if isProjectScope {
							mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) { ov.BranchNameInstructions = &v })
						} else {
							next := a.currentWorktreeSettingsForServer(target)
							next.BranchNameInstructions = v
							saveSettings(next)
						}
					})
				})
			}
		})

		// 3. Cleanup Section (matches T3 Code StorageSettings.tsx WorktreeCleanupSection)
		settingsHeadingRow(c, p, tx.WtSetSectionCleanup(), func() {
			ui.Box(c).Grow(1)
			if a.agent.wtLastCleanupReport != nil {
				rep := a.agent.wtLastCleanupReport
				ui.Text(c, tx.WtSetCleanReportFmt(strconv.Itoa(len(rep.Removed)), strconv.Itoa(len(rep.Kept)))).
					FontSize(11.5).TextColor(p.Muted).SingleLine()
			}
			settingsButton(c, "wt-set-clean-now", p, tx.WtSetCleanNow()).
				Disabled(a.agent.wtCleanupBusy).OnClick(func() {
				a.runWorktreeCleanupNowFromSettings(target, scopePID)
			})
		})
		settingsCard(c, card, func() {
			cleanupEditable := true
			effectiveRules := cur.Cleanup
			if isProjectScope {
				ov := cur.ProjectOverrides[scopeRawPID]
				mode := ov.CleanupMode
				if mode == "" {
					mode = agentsvc.WorktreeCleanupModeInherit
				}
				modeDesc := tx.WtSetCleanupModeInheritDesc()
				switch mode {
				case agentsvc.WorktreeCleanupModeOff:
					modeDesc = tx.WtSetCleanupModeOffDesc()
				case agentsvc.WorktreeCleanupModeCustom:
					modeDesc = tx.WtSetCleanupModeCustomDesc()
				}
				modeOpts := []selectOption{
					{Value: agentsvc.WorktreeCleanupModeInherit, Label: tx.WtSetCleanupModeInherit()},
					{Value: agentsvc.WorktreeCleanupModeOff, Label: tx.WtSetCleanupModeOff()},
					{Value: agentsvc.WorktreeCleanupModeCustom, Label: tx.WtSetCleanupModeCustom()},
				}
				settingsRow(c, p, tx.WtSetCleanupModeLabel(), modeDesc, func() {
					sel := settingsSelect(c.Key("wt-set-cmode"), &mode, modeOpts).
						MinWidth(140).Label(tx.WtSetCleanupModeLabel())
					if sel.Changed() {
						mutateProjectOverride(func(o *agentsvc.ProjectWorktreeOverride) {
							o.CleanupMode = mode
							if mode == agentsvc.WorktreeCleanupModeCustom && o.Cleanup == nil {
								cCopy := cur.Cleanup
								o.Cleanup = &cCopy
							}
						})
					}
				})
				cleanupEditable = mode == agentsvc.WorktreeCleanupModeCustom
				if ov.Cleanup != nil {
					effectiveRules = *ov.Cleanup
				}
			}

			if cleanupEditable {
				if isProjectScope {
					settingsRule(c, p)
				}
				saveCleanup := func(fn func(r *agentsvc.WorktreeCleanupRules)) {
					if isProjectScope {
						mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) {
							if ov.Cleanup == nil {
								cCopy := cur.Cleanup
								ov.Cleanup = &cCopy
							}
							fn(ov.Cleanup)
						})
					} else {
						next := a.currentWorktreeSettingsForServer(target)
						fn(&next.Cleanup)
						saveSettings(next)
					}
				}

				onDel := effectiveRules.WorktreeOnDelete
				settingsRow(c, p, tx.WtSetRuleOnDelete(), tx.WtSetRuleOnDeleteDesc(), func() {
					sw := settingsSwitchKeyed(c.Key("wt-set-on-del"), &onDel).Label(tx.WtSetRuleOnDelete())
					if sw.Changed() {
						saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeOnDelete = onDel })
					}
				})
				settingsRule(c, p)

				onMerge := effectiveRules.WorktreeOnMerge
				settingsRow(c, p, tx.WtSetRuleOnMerge(), tx.WtSetRuleOnMergeDesc(), func() {
					sw := settingsSwitchKeyed(c.Key("wt-set-on-merge"), &onMerge).Label(tx.WtSetRuleOnMerge())
					if sw.Changed() {
						saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeOnMerge = onMerge })
					}
				})
				settingsRule(c, p)

				settingsRow(c, p, tx.WtSetRuleAfterDays(), tx.WtSetRuleAfterDaysDesc(), func() {
					renderRetentionControl("wt-set-after-days", tx.WtSetRuleAfterDays(), effectiveRules.WorktreeAfterDays, 1, func(next *int) {
						saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeAfterDays = next })
					})
				})

				renderAdvancedDisclosure("wt-set-cleanup-adv", &a.agent.wtSettingsCleanupAdvOpen, func() {
					settingsRow(c, p, tx.WtSetRuleSettledAfterDays(), tx.WtSetRuleSettledAfterDaysDesc(), func() {
						renderRetentionControl("wt-set-settled-days", tx.WtSetRuleSettledAfterDays(), effectiveRules.WorktreeSettledAfterDays, 0, func(next *int) {
							saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeSettledAfterDays = next })
						})
					})
					settingsRule(c, p)

					unchanged := effectiveRules.WorktreeUnchanged
					settingsRow(c, p, tx.WtSetRuleUnchanged(), tx.WtSetRuleUnchangedDesc(), func() {
						sw := settingsSwitchKeyed(c.Key("wt-set-unchanged"), &unchanged).Label(tx.WtSetRuleUnchanged())
						if sw.Changed() {
							saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeUnchanged = unchanged })
						}
					})
					settingsRule(c, p)

					keepVal := agentsvc.NormalizeWorktreeKeepWhen(effectiveRules.WorktreeKeepWhen)
					keepDesc := tx.WtSetKeepUncommittedDesc()
					switch keepVal {
					case agentsvc.WorktreeKeepAnyLocalFiles:
						keepDesc = tx.WtSetKeepAnyLocalDesc()
					case agentsvc.WorktreeKeepTrackedChanges:
						keepDesc = tx.WtSetKeepTrackedDesc()
					}
					keepOpts := []selectOption{
						{Value: agentsvc.WorktreeKeepAnyLocalFiles, Label: tx.WtSetKeepAnyLocal()},
						{Value: agentsvc.WorktreeKeepUncommittedChanges, Label: tx.WtSetKeepUncommitted()},
						{Value: agentsvc.WorktreeKeepTrackedChanges, Label: tx.WtSetKeepTracked()},
					}
					settingsRow(c, p, tx.WtSetKeepWhenLabel(), keepDesc, func() {
						sel := settingsSelect(c.Key("wt-set-keep"), &keepVal, keepOpts).
							MinWidth(156).Label(tx.WtSetKeepWhenLabel())
						if sel.Changed() {
							saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeKeepWhen = keepVal })
						}
					})
				})
			}
		})
	})
}
