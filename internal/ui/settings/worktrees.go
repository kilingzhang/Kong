package settings

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type WorktreesDraftState struct {
	TargetServerID  string
	ScopeProjectID  string
	DirDraft        string
	PrefixDraft     string
	InstrDraft      string
	ExtraAliasDraft string
	ExtraPathDraft  string
	DirInited       bool
	PrefixInited    bool
	InstrInited     bool
}

type WorktreesUIState struct {
	Draft             WorktreesDraftState
	Hydrated          bool
	Loading           bool
	FetchErr          string
	CleanupBusy       bool
	LastCleanupReport *agentproto.WorktreeCleanupReport
}

func (s *Controller) runWorktreeCleanupNow(serverID, projectID string) {
	if s.Worktrees.CleanupBusy {
		return
	}
	target := kit.NormalizeServerID(serverID)
	s.Worktrees.CleanupBusy = true
	s.host.RunWorktreeCleanupNow(target, projectID, func(rep agentproto.WorktreeCleanupReport) {
		s.Worktrees.CleanupBusy = false
		cp := rep
		s.Worktrees.LastCleanupReport = &cp
	})
}

// WorktreeScopeProjects returns non-archived, non-Creation user projects belonging
// strictly to the currently selected Settings target machine.
func (s *Controller) WorktreeScopeProjects(tx locales.Messages) []kit.SelectOption {
	target := kit.NormalizeServerID(s.EffectiveSettingsTarget())
	raw := s.host.AgentUserProjects()
	projs := make([]agentproto.Project, 0, len(raw))
	nameCount := make(map[string]int, len(raw))
	for _, proj := range raw {
		if proj.IsSystem() || proj.ArchivedAt != nil {
			continue
		}
		sid, _ := kit.SplitServerEntityID(proj.ID)
		if sid != target {
			continue
		}
		projs = append(projs, proj)
		nameCount[s.host.ProjectDisplayName(tx, proj)]++
	}
	if len(projs) == 0 {
		return nil
	}
	opts := make([]kit.SelectOption, 0, len(projs)+1)
	opts = append(opts, kit.SelectOption{Value: "", Label: tx.WtSetScopeAllProjects()})
	for _, proj := range projs {
		label := s.host.ProjectDisplayName(tx, proj)
		if nameCount[label] > 1 && strings.TrimSpace(proj.RootPath) != "" {
			parent := kit.RemotePathBase(kit.RemotePathDir(proj.RootPath))
			if parent != "" && parent != "." && parent != "/" && parent != `\` {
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

func (s *Controller) mutateWorktreeProjectOverride(st worktreeSettingsViewCtx, fn func(ov *agentproto.ProjectWorktreeOverride)) {
	next := s.host.CurrentWorktreeSettingsForServer(st.target)
	if next.ProjectOverrides == nil {
		next.ProjectOverrides = make(map[string]agentproto.ProjectWorktreeOverride)
	}
	ov := next.ProjectOverrides[st.scopeRawPID]
	fn(&ov)
	next.ProjectOverrides[st.scopeRawPID] = ov
	s.host.SaveWorktreeSettingsChangeForServer(st.target, next)
}

func (s *Controller) renderWorktreeRetentionControl(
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
				dec.Children(func() { ui.Text(c, "−").FontSize(kit.FontBody).TextColor(decFg) })
				dec.OnClick(func() {
					nextVal := max(minDays, days-1)
					onChange(&nextVal)
				})

				ui.Row(c).Padding(0, 6).Gap(3).AlignItems(ui.Center).Children(func() {
					ui.Text(c, strconv.Itoa(days)).Font(s.host.MonoFontFamily()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.WtSetDaysUnit()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
				})

				inc := ui.ButtonBase(c.Key(keyPrefix+"-inc")).Size(24, 24).Center().
					Label("+ " + label)
				if inc.Hovered() {
					inc.Background(t.Text.Alpha(.06))
				}
				inc.Children(func() { ui.Text(c, "+").FontSize(kit.FontBody).TextColor(p.Text) })
				inc.OnClick(func() {
					nextVal := min(3650, days+1)
					onChange(&nextVal)
				})
			})
		} else {
			ui.Text(c, tx.WtSetOff()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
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

func (s *Controller) renderWorktreeBranchAndDirSection(c *ui.Context, st worktreeSettingsViewCtx) {
	p, tx, resolved := st.p, st.tx, st.resolved
	draft := &s.Worktrees.Draft
	if !st.isProjectScope {
		if !draft.DirInited {
			draft.DirDraft = st.cur.WorktreesDirectory
			draft.DirInited = true
		}
		kit.SettingsRow(c, p, tx.WtSetDirLabel(), tx.WtSetDirDesc(), func() {
			in := kit.SettingsTextField(c, "wt-set-dir-in", &draft.DirDraft,
				tx.WtSetDirLabel(), tx.WtSetDirPlaceholder(), 210)
			in.OnSubmit(func() {
				next := s.host.CurrentWorktreeSettingsForServer(st.target)
				next.WorktreesDirectory = strings.TrimSpace(draft.DirDraft)
				s.host.SaveWorktreeSettingsChangeForServer(st.target, next)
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
				s.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) {
					ov.NewWorktreesStartFromOrigin = &nextVal
				})
			} else {
				next := s.host.CurrentWorktreeSettingsForServer(st.target)
				next.NewWorktreesStartFromOrigin = nextVal
				s.host.SaveWorktreeSettingsChangeForServer(st.target, next)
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
				s.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) {
					ov.BranchNamingMode = &v
				})
			} else {
				next := s.host.CurrentWorktreeSettingsForServer(st.target)
				next.BranchNamingMode = brMode
				s.host.SaveWorktreeSettingsChangeForServer(st.target, next)
			}
		}
	})

	if brMode == agentproto.BranchNamingStatic {
		if !draft.PrefixInited {
			draft.PrefixDraft = resolved.BranchNamePrefix
			draft.PrefixInited = true
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.WtSetBranchPrefixLabel(), tx.WtSetBranchPrefixDesc(), func() {
			in := kit.SettingsTextField(c, "wt-set-prefix-in", &draft.PrefixDraft,
				tx.WtSetBranchPrefixLabel(), "kong/", 160)
			in.OnSubmit(func() {
				v := strings.TrimSpace(draft.PrefixDraft)
				if st.isProjectScope {
					s.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) { ov.BranchNamePrefix = &v })
				} else {
					next := s.host.CurrentWorktreeSettingsForServer(st.target)
					next.BranchNamePrefix = v
					s.host.SaveWorktreeSettingsChangeForServer(st.target, next)
				}
			})
		})
	}

	if brMode == agentproto.BranchNamingCustom {
		if !draft.InstrInited {
			draft.InstrDraft = resolved.BranchNameInstructions
			draft.InstrInited = true
		}
		kit.SettingsRule(c, p)
		ui.Column(c).FillWidth().Padding(9, 0).Gap(8).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Text(c, tx.WtSetBranchInstrLabel()).FontSize(kit.FontBody).TextColor(p.Text)
				ui.Text(c, tx.WtSetBranchInstrDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			in := kit.SettingsTextField(c, "wt-set-instr-in", &draft.InstrDraft,
				tx.WtSetBranchInstrLabel(), "", 0).FillWidth()
			in.OnSubmit(func() {
				v := strings.TrimSpace(draft.InstrDraft)
				if st.isProjectScope {
					s.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) { ov.BranchNameInstructions = &v })
				} else {
					next := s.host.CurrentWorktreeSettingsForServer(st.target)
					next.BranchNameInstructions = v
					s.host.SaveWorktreeSettingsChangeForServer(st.target, next)
				}
			})
		})
	}
}

func (s *Controller) renderWorktreeCleanupSection(c *ui.Context, st worktreeSettingsViewCtx) {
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
				s.mutateWorktreeProjectOverride(st, func(o *agentproto.ProjectWorktreeOverride) {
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
			s.mutateWorktreeProjectOverride(st, func(ov *agentproto.ProjectWorktreeOverride) {
				if ov.Cleanup == nil {
					cCopy := st.cur.Cleanup
					ov.Cleanup = &cCopy
				}
				fn(ov.Cleanup)
			})
		} else {
			next := s.host.CurrentWorktreeSettingsForServer(st.target)
			fn(&next.Cleanup)
			s.host.SaveWorktreeSettingsChangeForServer(st.target, next)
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
		s.renderWorktreeRetentionControl(c, st, "wt-set-after-days", tx.WtSetRuleAfterDays(), effectiveRules.WorktreeAfterDays, func(next *int) {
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

func (s *Controller) worktreesAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	t := c.Theme()

	target := kit.NormalizeServerID(s.EffectiveSettingsTarget())
	draft := &s.Worktrees.Draft
	if draft.TargetServerID != target {
		draft.TargetServerID = target
		draft.ScopeProjectID = ""
		s.Worktrees.LastCleanupReport = nil
		s.Worktrees.Hydrated = false
		s.Worktrees.FetchErr = ""
		draft.DirInited = false
		draft.PrefixInited = false
		draft.InstrInited = false
	}

	if !s.Worktrees.Hydrated && !s.Worktrees.Loading && s.Worktrees.FetchErr == "" && !s.host.HasWorktreeSettingsSaveHook() {
		s.host.FetchWorktreeSettingsForServer(target)
	}
	if s.Worktrees.FetchErr != "" {
		ui.Row(c.Key("wt-settings-fetch-err")).FillWidth().Padding(8, 12).Radius(8).Gap(8).AlignItems(ui.Center).
			Background(p.Danger.Alpha(0.10)).Border(1, p.Danger.Alpha(0.30)).Children(func() {
			ui.Text(c, s.Worktrees.FetchErr).FontSize(kit.FontLabel).TextColor(p.Danger).Grow(1).MinWidth(0)
			kit.SettingsButton(c, "wt-settings-fetch-retry", p, tx.RemoteRetry()).OnClick(func() {
				s.Worktrees.FetchErr = ""
				s.host.FetchWorktreeSettingsForServer(target)
			})
		})
	}

	cur := s.host.CurrentWorktreeSettingsForServer(target)
	scopeOpts := s.WorktreeScopeProjects(tx)
	scopePID := draft.ScopeProjectID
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
			draft.ScopeProjectID = ""
		}
	}
	isProjectScope := scopePID != ""
	_, scopeRawPID := kit.SplitServerEntityID(scopePID)

	resolved := s.host.ResolvedWorktreeSettingsForProject(scopePID)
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
			if s.Worktrees.LastCleanupReport != nil {
				rep := s.Worktrees.LastCleanupReport
				ui.Text(c, tx.WtSetCleanReportFmt(strconv.Itoa(len(rep.Removed)), strconv.Itoa(len(rep.Kept)))).
					FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
			}
			kit.SettingsButton(c, "wt-set-clean-now", p, tx.WtSetCleanNow()).
				Disabled(s.Worktrees.CleanupBusy).OnClick(func() {
				s.runWorktreeCleanupNow(target, scopePID)
			})
		}, true)

		if len(scopeOpts) > 0 {
			selectedScope := scopePID
			ui.Row(c.Key("wt-set-scope-bar")).FillWidth().Gap(8).AlignItems(ui.Center).Margin(0, 0, 10, 0).Children(func() {
				ui.Text(c, tx.WtSetScopeApplying()).FontSize(kit.FontBody).TextColor(p.Muted).SingleLine()
				sel := kit.SettingsSelect(c.Key("wt-set-scope"), &selectedScope, scopeOpts).
					MinWidth(160).Label(tx.WtSetScopeLabel())
				if sel.Changed() {
					draft.ScopeProjectID = selectedScope
					s.Worktrees.LastCleanupReport = nil
					draft.PrefixInited = false
					draft.InstrInited = false
				}
			})
		}

		kit.SettingsCard(c, card, func() {
			s.renderWorktreeBranchAndDirSection(c, st)
			s.renderWorktreeCleanupSection(c, st)
		})
		if st.isProjectScope {
			s.renderProjectExtraRootsCard(c, st, card)
		}
	})
}
