package main

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func (a *app) currentWorktreeSettings() agentsvc.WorktreeSettings {
	if a != nil && a.agent.worktreeSettings != nil {
		cp := *a.agent.worktreeSettings
		if cp.ProjectOverrides != nil {
			ovCopy := make(map[string]agentsvc.ProjectWorktreeOverride, len(cp.ProjectOverrides))
			for k, v := range cp.ProjectOverrides {
				ovCopy[k] = v
			}
			cp.ProjectOverrides = ovCopy
		}
		return cp
	}
	return agentsvc.DefaultWorktreeSettings()
}

func (a *app) saveWorktreeSettingsChange(next agentsvc.WorktreeSettings) {
	cp := next
	a.agent.worktreeSettings = &cp
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onSettingsSaved != nil {
		a.agent.worktreeActionHooks.onSettingsSaved(cp)
		return
	}
	a.agentUpdateWorktreeSettings(cp, func(_ agentsvc.WorktreeSettings, err error) {
		if err != nil {
			a.queueErrorToast(err)
		}
	})
}

func (a *app) runWorktreeCleanupNowFromSettings(projectID string) {
	if a.agent.worktreeActionHooks != nil && a.agent.worktreeActionHooks.onRunCleanupNow != nil {
		rep := a.agent.worktreeActionHooks.onRunCleanupNow(projectID)
		a.agent.wtLastCleanupReport = &rep
		a.invalidateAllWindows()
		return
	}
	if a.agent.wtCleanupBusy {
		return
	}
	a.agent.wtCleanupBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var rep agentsvc.WorktreeCleanupReport
		_, _, err := a.callAgentRPCWithGeneration(ctx, localServerID, "worktree.cleanup.run", map[string]any{
			"project_id": strings.TrimSpace(projectID),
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

func (a *app) worktreesSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)

	// Hydrate persisted WorktreeSettings from daemon on first open so restarts never overwrite saved settings with defaults.
	if a.agent.worktreeSettings == nil && !a.agent.wtSettingsHydrated && !a.agent.wtSettingsLoading && a.agent.worktreeActionHooks == nil {
		a.agentFetchWorktreeSettings(nil)
	}
	cur := a.currentWorktreeSettings()
	scopePID := strings.TrimSpace(a.agent.wtSettingsScopeProjectID)
	isProjectScope := scopePID != ""

	renderSegPicker := func(keyPrefix string, current string, opts []struct{ val, label string }, onPick func(string)) {
		ui.Row(c.Key(keyPrefix)).Gap(4).Wrap().Children(func() {
			for _, o := range opts {
				opt := o
				sel := current == opt.val
				btn := ui.ButtonBase(c.Key(keyPrefix+"-"+opt.val)).
					Height(28).Padding(0, 10).Radius(7).AlignItems(ui.Center).
					Label(opt.label).AccessSelected(sel)
				if sel {
					btn.Background(p.AccentContainer).Border(1, p.Accent)
				} else if btn.Hovered() {
					btn.Background(surf.RowHover).Border(0.5, surf.PopoverBorder)
				} else {
					btn.Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder.Alpha(0.6))
				}
				fg := tones.Secondary
				if sel {
					fg = p.Accent
				}
				btn.Children(func() {
					ui.Text(c, opt.label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
				})
				btn.OnClick(func() { onPick(opt.val) })
			}
		})
	}

	renderToggle := func(key, label, desc string, checked bool, onToggle func()) {
		row := ui.ButtonBase(c.Key(key)).FillWidth().Padding(8, 10).Radius(8).Gap(10).
			AlignItems(ui.Center).Label(label).AccessSelected(checked)
		if row.Hovered() {
			row.Background(surf.RowHover)
		}
		row.Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
				if desc != "" {
					ui.Text(c, desc).FontSize(11.5).TextColor(tones.Tertiary)
				}
			})
			trackCol := surf.SegmentTrackBg
			if checked {
				trackCol = p.Accent
			}
			ui.Box(c).Size(32, 18).Radius(9).Background(trackCol).Padding(2).AlignItems(ui.Center).Shrink(0).Children(func() {
				knob := ui.Box(c).Size(14, 14).Radius(7).Background(ui.RGB(255, 255, 255))
				if checked {
					knob.Margin(0, 0, 0, 14)
				}
			})
		})
		row.OnClick(onToggle)
	}

	mutateProjectOverride := func(fn func(ov *agentsvc.ProjectWorktreeOverride)) {
		next := a.currentWorktreeSettings()
		if next.ProjectOverrides == nil {
			next.ProjectOverrides = make(map[string]agentsvc.ProjectWorktreeOverride)
		}
		ov := next.ProjectOverrides[scopePID]
		fn(&ov)
		next.ProjectOverrides[scopePID] = ov
		a.saveWorktreeSettingsChange(next)
	}

	renderDisclosure := func(key, label string, open *bool, content func()) {
		btn := ui.ButtonBase(c.Key(key)).FillWidth().Padding(4, 10).Radius(6).Gap(6).
			AlignItems(ui.Center).Label(label)
		if btn.Hovered() {
			btn.Background(surf.RowHover)
		}
		btn.Children(func() {
			glyph := "▸"
			if *open {
				glyph = "▾"
			}
			ui.Text(c, glyph).FontSize(11).TextColor(tones.Tertiary).Shrink(0)
			ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(tones.Secondary).Grow(1).SingleLine()
		})
		btn.OnClick(func() { *open = !*open })
		if *open {
			ui.Row(c.Key(key + "-body")).FillWidth().Padding(4, 0, 2, 6).Gap(10).Children(func() {
				ui.Box(c).Width(1).FillHeight().Background(surf.PopoverBorder.Alpha(0.7)).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(10).Children(content)
			})
		}
	}

	ui.Column(c.Key("settings-worktrees-root")).FillWidth().Gap(16).Children(func() {
		// Scope bar: only shown when the user has projects (keeps empty/global setup ultra-clean).
		userProjs := a.agentUserProjects()
		if len(userProjs) > 0 {
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				ui.Text(c, tx.WtSetScopeLabel()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)
				scopeOpts := []struct{ val, label string }{
					{"", tx.WtSetScopeGlobal()},
				}
				for _, proj := range userProjs {
					scopeOpts = append(scopeOpts, struct{ val, label string }{proj.ID, a.projectDisplayName(tx, proj)})
				}
				renderSegPicker("wt-set-scope", scopePID, scopeOpts, func(val string) {
					a.agent.wtSettingsScopeProjectID = val
					a.agent.wtLastCleanupReport = nil
					a.agent.wtSettingsPrefixInited = false
					a.agent.wtSettingsInstrInited = false
					a.agent.wtSettingsAfterDaysInited = false
					a.agent.wtSettingsSettledInited = false
				})
			})
		}

		// Effective values for display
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

		// 1. Creation Card (matches T3 Code WorktreesSettings: directory + start-from-remote; submodules & APFS CoW under Advanced)
		ui.Column(c.Key("wt-set-creation")).FillWidth().Padding(14).Radius(12).Gap(10).
			Background(card).Border(0.5, surf.PopoverBorder).Children(func() {
			ui.Text(c, tx.WtSetSectionCreation()).FontSize(13.5).FontWeight(600).TextColor(p.Text)

			if !isProjectScope {
				if !a.agent.wtSettingsDirInited {
					a.agent.wtSettingsDirDraft = cur.WorktreesDirectory
					a.agent.wtSettingsDirInited = true
				}
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, tx.WtSetDirLabel()).FontSize(12).TextColor(tones.Secondary)
					box := ui.Row(c).FillWidth().Padding(6, 10).Radius(8).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
					box.Children(func() {
						in := ui.TextInputBase(c.Key("wt-set-dir-in"), &a.agent.wtSettingsDirDraft).
							FillWidth().Font(a.monoFontFamily()).FontSize(12.5).TextColor(p.Text).
							Placeholder(tx.WtSetDirPlaceholder()).PlaceholderColor(tones.Tertiary).Label(tx.WtSetDirLabel())
						in.OnSubmit(func() {
							next := a.currentWorktreeSettings()
							next.WorktreesDirectory = strings.TrimSpace(a.agent.wtSettingsDirDraft)
							a.saveWorktreeSettingsChange(next)
						})
					})
				})
			}

			renderToggle("wt-set-start-remote", tx.WtSetStartRemoteLabel(), "", resolved.NewWorktreesStartFromOrigin, func() {
				nextVal := !resolved.NewWorktreesStartFromOrigin
				if isProjectScope {
					mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) {
						ov.NewWorktreesStartFromOrigin = &nextVal
					})
				} else {
					next := a.currentWorktreeSettings()
					next.NewWorktreesStartFromOrigin = nextVal
					a.saveWorktreeSettingsChange(next)
				}
			})

			renderDisclosure("wt-set-creation-adv", tx.WtSetAdvanced(), &a.agent.wtSettingsCreationAdvOpen, func() {
				ui.Column(c).FillWidth().Gap(5).Children(func() {
					ui.Text(c, tx.WtSetSubmodulesLabel()).FontSize(12).TextColor(tones.Secondary)
					renderSegPicker("wt-set-submod", agentsvc.NormalizeWorktreeSubmodules(resolved.WorktreeSubmodules), []struct{ val, label string }{
						{agentsvc.WorktreeSubmodulesRecursive, tx.WtSetSubmodulesRecursive()},
						{agentsvc.WorktreeSubmodulesTopLevel, tx.WtSetSubmodulesTopLevel()},
						{agentsvc.WorktreeSubmodulesNone, tx.WtSetSubmodulesNone()},
					}, func(val string) {
						if isProjectScope {
							v := val
							mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) {
								ov.WorktreeSubmodules = &v
							})
						} else {
							next := a.currentWorktreeSettings()
							next.WorktreeSubmodules = val
							a.saveWorktreeSettingsChange(next)
						}
					})
				})
				if !isProjectScope {
					renderToggle("wt-set-fast-cow", tx.WtSetFastCheckoutLabel(), tx.WtSetFastCheckoutDesc(), cur.FastCheckout, func() {
						next := a.currentWorktreeSettings()
						next.FastCheckout = !next.FastCheckout
						a.saveWorktreeSettingsChange(next)
					})
				}
			})
		})

		// 2. Branches Card (matches T3 Code BranchNamingSettings: prefix only in static mode, instructions only in custom mode)
		ui.Column(c.Key("wt-set-branches")).FillWidth().Padding(14).Radius(12).Gap(10).
			Background(card).Border(0.5, surf.PopoverBorder).Children(func() {
			ui.Text(c, tx.WtSetSectionBranches()).FontSize(13.5).FontWeight(600).TextColor(p.Text)
			brMode := agentsvc.NormalizeBranchNamingMode(resolved.BranchNamingMode)
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.WtSetBranchModeLabel()).FontSize(12).TextColor(tones.Secondary)
				renderSegPicker("wt-set-brmode", brMode, []struct{ val, label string }{
					{agentsvc.BranchNamingSemantic, tx.WtSetBranchModeSemantic()},
					{agentsvc.BranchNamingStatic, tx.WtSetBranchModeStatic()},
					{agentsvc.BranchNamingCustom, tx.WtSetBranchModeCustom()},
				}, func(val string) {
					if isProjectScope {
						v := val
						mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) {
							ov.BranchNamingMode = &v
						})
					} else {
						next := a.currentWorktreeSettings()
						next.BranchNamingMode = val
						a.saveWorktreeSettingsChange(next)
					}
				})
			})
			if brMode == agentsvc.BranchNamingStatic {
				if !a.agent.wtSettingsPrefixInited {
					a.agent.wtSettingsPrefixDraft = resolved.BranchNamePrefix
					a.agent.wtSettingsPrefixInited = true
				}
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, tx.WtSetBranchPrefixLabel()).FontSize(12).TextColor(tones.Secondary)
					pBox := ui.Row(c).FillWidth().Padding(6, 10).Radius(8).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
					pBox.Children(func() {
						in := ui.TextInputBase(c.Key("wt-set-prefix-in"), &a.agent.wtSettingsPrefixDraft).
							FillWidth().Font(a.monoFontFamily()).FontSize(12.5).TextColor(p.Text).
							Placeholder("kong/").PlaceholderColor(tones.Tertiary).Label(tx.WtSetBranchPrefixLabel())
						in.OnSubmit(func() {
							v := strings.TrimSpace(a.agent.wtSettingsPrefixDraft)
							if isProjectScope {
								mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) { ov.BranchNamePrefix = &v })
							} else {
								next := a.currentWorktreeSettings()
								next.BranchNamePrefix = v
								a.saveWorktreeSettingsChange(next)
							}
						})
					})
				})
			}
			if brMode == agentsvc.BranchNamingCustom {
				if !a.agent.wtSettingsInstrInited {
					a.agent.wtSettingsInstrDraft = resolved.BranchNameInstructions
					a.agent.wtSettingsInstrInited = true
				}
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Text(c, tx.WtSetBranchInstrLabel()).FontSize(12).TextColor(tones.Secondary)
					iBox := ui.Row(c).FillWidth().Padding(6, 10).Radius(8).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
					iBox.Children(func() {
						in := ui.TextInputBase(c.Key("wt-set-instr-in"), &a.agent.wtSettingsInstrDraft).
							FillWidth().FontSize(12.5).TextColor(p.Text).Label(tx.WtSetBranchInstrLabel())
						in.OnSubmit(func() {
							v := strings.TrimSpace(a.agent.wtSettingsInstrDraft)
							if isProjectScope {
								mutateProjectOverride(func(ov *agentsvc.ProjectWorktreeOverride) { ov.BranchNameInstructions = &v })
							} else {
								next := a.currentWorktreeSettings()
								next.BranchNameInstructions = v
								a.saveWorktreeSettingsChange(next)
							}
						})
					})
				})
			}
		})

		// 3. Storage Cleanup Card (matches T3 Code StorageSettings: 3 primary rules + Advanced disclosure for settled/unchanged/keep-when)
		ui.Column(c.Key("wt-set-cleanup")).FillWidth().Padding(14).Radius(12).Gap(10).
			Background(card).Border(0.5, surf.PopoverBorder).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, tx.WtSetSectionCleanup()).FontSize(13.5).FontWeight(600).TextColor(p.Text).Grow(1)
				if a.agent.wtLastCleanupReport != nil {
					rep := a.agent.wtLastCleanupReport
					ui.Text(c, tx.WtSetCleanReportFmt(strconv.Itoa(len(rep.Removed)), strconv.Itoa(len(rep.Kept)))).
						FontSize(11.5).TextColor(tones.Secondary).SingleLine()
				}
				renderWorktreeActionButton(c, p, tones, surf, "wt-set-clean-now", tx.WtSetCleanNow(), false, false, a.agent.wtCleanupBusy, disableMotion, func() {
					a.runWorktreeCleanupNowFromSettings(scopePID)
				})
			})

			cleanupEditable := true
			effectiveRules := cur.Cleanup
			if isProjectScope {
				ov := cur.ProjectOverrides[scopePID]
				mode := ov.CleanupMode
				if mode == "" {
					mode = agentsvc.WorktreeCleanupModeInherit
				}
				ui.Column(c).FillWidth().Gap(5).Children(func() {
					ui.Text(c, tx.WtSetCleanupModeLabel()).FontSize(12).TextColor(tones.Secondary)
					renderSegPicker("wt-set-cmode", mode, []struct{ val, label string }{
						{agentsvc.WorktreeCleanupModeInherit, tx.WtSetCleanupModeInherit()},
						{agentsvc.WorktreeCleanupModeOff, tx.WtSetCleanupModeOff()},
						{agentsvc.WorktreeCleanupModeCustom, tx.WtSetCleanupModeCustom()},
					}, func(val string) {
						mutateProjectOverride(func(o *agentsvc.ProjectWorktreeOverride) {
							o.CleanupMode = val
							if val == agentsvc.WorktreeCleanupModeCustom && o.Cleanup == nil {
								cCopy := cur.Cleanup
								o.Cleanup = &cCopy
							}
						})
					})
				})
				cleanupEditable = mode == agentsvc.WorktreeCleanupModeCustom
				if ov.Cleanup != nil {
					effectiveRules = *ov.Cleanup
				}
			}

			if cleanupEditable {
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
						next := a.currentWorktreeSettings()
						fn(&next.Cleanup)
						a.saveWorktreeSettingsChange(next)
					}
				}

				renderToggle("wt-set-on-del", tx.WtSetRuleOnDelete(), "", effectiveRules.WorktreeOnDelete, func() {
					saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeOnDelete = !r.WorktreeOnDelete })
				})
				renderToggle("wt-set-on-merge", tx.WtSetRuleOnMerge(), "", effectiveRules.WorktreeOnMerge, func() {
					saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeOnMerge = !r.WorktreeOnMerge })
				})

				if !a.agent.wtSettingsAfterDaysInited {
					if effectiveRules.WorktreeAfterDays != nil {
						a.agent.wtSettingsAfterDaysDraft = strconv.Itoa(*effectiveRules.WorktreeAfterDays)
					} else {
						a.agent.wtSettingsAfterDaysDraft = ""
					}
					a.agent.wtSettingsAfterDaysInited = true
				}
				ui.Row(c).FillWidth().Padding(4, 10).AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Text(c, tx.WtSetRuleAfterDays()).FontSize(12.5).FontWeight(500).TextColor(p.Text).Grow(1)
					aBox := ui.Row(c).Width(84).Padding(5, 9).Radius(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
					aBox.Children(func() {
						in := ui.TextInputBase(c.Key("wt-set-after-days-in"), &a.agent.wtSettingsAfterDaysDraft).
							FillWidth().Font(a.monoFontFamily()).FontSize(12).TextColor(p.Text).
							Placeholder("Off").PlaceholderColor(tones.Tertiary).Label(tx.WtSetRuleAfterDays())
						in.OnSubmit(func() {
							raw := strings.TrimSpace(a.agent.wtSettingsAfterDaysDraft)
							if raw == "" {
								saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeAfterDays = nil })
								return
							}
							if n, err := strconv.Atoi(raw); err == nil && n > 0 {
								v := n
								saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeAfterDays = &v })
							}
						})
					})
				})

				renderDisclosure("wt-set-cleanup-adv", tx.WtSetAdvanced(), &a.agent.wtSettingsCleanupAdvOpen, func() {
					if !a.agent.wtSettingsSettledInited {
						if effectiveRules.WorktreeSettledAfterDays != nil {
							a.agent.wtSettingsSettledDraft = strconv.Itoa(*effectiveRules.WorktreeSettledAfterDays)
						} else {
							a.agent.wtSettingsSettledDraft = ""
						}
						a.agent.wtSettingsSettledInited = true
					}
					ui.Row(c).FillWidth().Padding(4, 10).AlignItems(ui.Center).Gap(10).Children(func() {
						ui.Text(c, tx.WtSetRuleSettledAfterDays()).FontSize(12.5).FontWeight(500).TextColor(p.Text).Grow(1)
						sBox := ui.Row(c).Width(84).Padding(5, 9).Radius(7).Background(p.SurfaceSubtle).Border(0.5, surf.PopoverBorder)
						sBox.Children(func() {
							in := ui.TextInputBase(c.Key("wt-set-settled-days-in"), &a.agent.wtSettingsSettledDraft).
								FillWidth().Font(a.monoFontFamily()).FontSize(12).TextColor(p.Text).
								Placeholder("Off").PlaceholderColor(tones.Tertiary).Label(tx.WtSetRuleSettledAfterDays())
							in.OnSubmit(func() {
								raw := strings.TrimSpace(a.agent.wtSettingsSettledDraft)
								if raw == "" {
									saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeSettledAfterDays = nil })
									return
								}
								if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
									v := n
									saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeSettledAfterDays = &v })
								}
							})
						})
					})
					renderToggle("wt-set-unchanged", tx.WtSetRuleUnchanged(), "", effectiveRules.WorktreeUnchanged, func() {
						saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeUnchanged = !r.WorktreeUnchanged })
					})
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.WtSetKeepWhenLabel()).FontSize(12).TextColor(tones.Secondary)
						renderSegPicker("wt-set-keep", agentsvc.NormalizeWorktreeKeepWhen(effectiveRules.WorktreeKeepWhen), []struct{ val, label string }{
							{agentsvc.WorktreeKeepAnyLocalFiles, tx.WtSetKeepAnyLocal()},
							{agentsvc.WorktreeKeepUncommittedChanges, tx.WtSetKeepUncommitted()},
							{agentsvc.WorktreeKeepTrackedChanges, tx.WtSetKeepTracked()},
						}, func(val string) {
							saveCleanup(func(r *agentsvc.WorktreeCleanupRules) { r.WorktreeKeepWhen = val })
						})
					})
				})
			}
		})
	})
}
