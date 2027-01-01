package settings

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
		s.Worktrees.LastCleanupReport = &rep
	})
}

// worktreeScopes are the projects of target which may have worktree settings of
// their own, after the choice of all of them.
func (s *Controller) worktreeScopes(tx locales.Messages, target string) []kit.SelectOption {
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
		nameCount[kit.ProjectDisplayName(tx, proj)]++
	}
	if len(projs) == 0 {
		return nil
	}
	opts := make([]kit.SelectOption, 0, len(projs)+1)
	opts = append(opts, kit.SelectOption{Value: "", Label: tx.WtSetScopeAllProjects()})
	for _, proj := range projs {
		label := kit.ProjectDisplayName(tx, proj)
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

// worktreeSettings are the settings for worktrees on a page: those of its
// computer, or what the chosen project has of its own.
type worktreeSettings struct {
	*page
	p     kit.Palette
	tx    locales.Messages
	draft *WorktreesDraftState
	// project is the one they are for, empty for all of them.
	project func() string
	// resolved is what holds for it.
	resolved func() agentproto.ResolvedWorktreeSettings
}

func (w *worktreeSettings) current() agentproto.WorktreeSettings {
	return w.host.CurrentWorktreeSettingsForServer(w.target)
}

func (w *worktreeSettings) ofProject() bool { return w.project() != "" }

func (w *worktreeSettings) projectID() string {
	_, id := kit.SplitServerEntityID(w.project())
	return id
}

func (w *worktreeSettings) override() agentproto.ProjectWorktreeOverride {
	return w.current().ProjectOverrides[w.projectID()]
}

// change saves something new: with all for every project, or with own for the
// chosen one.
func (w *worktreeSettings) change(all func(*agentproto.WorktreeSettings), own func(*agentproto.ProjectWorktreeOverride)) {
	next := w.current()
	if w.ofProject() {
		next.ProjectOverrides = maps.Clone(next.ProjectOverrides)
		if next.ProjectOverrides == nil {
			next.ProjectOverrides = make(map[string]agentproto.ProjectWorktreeOverride)
		}
		override := next.ProjectOverrides[w.projectID()]
		own(&override)
		next.ProjectOverrides[w.projectID()] = override
	} else {
		all(&next)
	}
	w.host.SaveWorktreeSettingsChangeForServer(w.target, next)
}

func (s *page) worktreesAdvancedSection(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	st := &s.Worktrees
	scopes := live.Memo(func() []kit.SelectOption { return s.worktreeScopes(tx, s.target) })
	w := &worktreeSettings{page: s, p: p, tx: tx, draft: &st.Draft}
	w.project = live.Of(func() string {
		chosen := st.Draft.ScopeProjectID
		if !slices.ContainsFunc(scopes(), func(o kit.SelectOption) bool { return o.Value == chosen }) {
			return ""
		}
		return chosen
	})
	w.resolved = live.Memo(func() agentproto.ResolvedWorktreeSettings {
		if w.ofProject() {
			return s.host.ResolvedWorktreeSettingsForProject(w.project())
		}
		cur := w.current()
		return agentproto.ResolvedWorktreeSettings{
			WorktreesDirectory:          cur.WorktreesDirectory,
			FastCheckout:                cur.FastCheckout,
			NewWorktreesStartFromOrigin: cur.NewWorktreesStartFromOrigin,
			WorktreeSubmodules:          cur.WorktreeSubmodules,
			BranchNamingMode:            cur.BranchNamingMode,
			BranchNamePrefix:            cur.BranchNamePrefix,
			BranchNameInstructions:      cur.BranchNameInstructions,
			Cleanup:                     cur.Cleanup,
		}
	})
	live.Sync(w.follow)

	live.Show(func() bool { return st.FetchErr != "" }, func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(8, 12), style.Radius(8), style.Gap(8),
			style.Background(p.Danger.Alpha(.10)), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(.30))).Children(func() {
			ui.Text(live.Of(func() string { return st.FetchErr })).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.Grow(1), style.MinWidth(0))
			kit.SettingsButton("wt-settings-fetch-retry", p, tx.RemoteRetry()).OnClick(func() {
				st.FetchErr = ""
				s.host.FetchWorktreeSettingsForServer(s.target)
			})
		})
	})
	kit.SettingsHeadingRow(p, tx.SessionsWorktreesHeading(), func() {
		ui.Box().Style(style.Grow(1))
		kit.SomeText(func() string {
			if done := st.LastCleanupReport; done != nil {
				return tx.WtSetCleanReportFmt(strconv.Itoa(len(done.Removed)), strconv.Itoa(len(done.Kept)))
			}
			return ""
		}, style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
		kit.SettingsButton("wt-set-clean-now", p, tx.WtSetCleanNow()).Disabled(live.Of(func() bool { return st.CleanupBusy })).
			OnClick(func() { s.runWorktreeCleanupNow(s.target, w.project()) })
	}, true)
	ui.Show(func() bool { return len(scopes()) > 0 }, func() {
		ui.Row().Key("wt-set-scope-bar").Style(style.Width(style.Fill), style.Gap(8), style.Margin(0, 0, 10, 0)).Children(func() {
			ui.Text(tx.WtSetScopeApplying()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Muted), style.SingleLine(true))
			pick("wt-set-scope", tx.WtSetScopeLabel(), w.project, scopes, func(project string) {
				st.Draft.ScopeProjectID = project
				st.Draft.PrefixInited, st.Draft.InstrInited = false, false
				st.LastCleanupReport = nil
			}).Style(style.MinWidth(160))
		})
	})
	kit.SettingsCard(card, func() {
		w.branches()
		w.cleanup()
	})
	w.extraRoots(card)
}

// follow has the page start over for another computer, reads its settings once,
// and has them in the fields before the user writes there.
func (w *worktreeSettings) follow() {
	st, draft := &w.Worktrees, w.draft
	if draft.TargetServerID != w.target {
		*draft = WorktreesDraftState{TargetServerID: w.target, ExtraAliasDraft: draft.ExtraAliasDraft, ExtraPathDraft: draft.ExtraPathDraft}
		st.LastCleanupReport, st.Hydrated, st.FetchErr = nil, false, ""
	}
	draft.ScopeProjectID = w.project()
	if !st.Hydrated && !st.Loading && st.FetchErr == "" && !w.host.HasWorktreeSettingsSaveHook() {
		w.host.FetchWorktreeSettingsForServer(w.target)
	}
	resolved := w.resolved()
	for _, field := range []struct {
		filled *bool
		text   *string
		now    string
	}{
		{&draft.DirInited, &draft.DirDraft, w.current().WorktreesDirectory},
		{&draft.PrefixInited, &draft.PrefixDraft, resolved.BranchNamePrefix},
		{&draft.InstrInited, &draft.InstrDraft, resolved.BranchNameInstructions},
	} {
		if !*field.filled {
			*field.filled, *field.text = true, field.now
		}
	}
}

// branches are where worktrees go, and what their branches are called.
func (w *worktreeSettings) branches() {
	p, tx := w.p, w.tx
	live.Show(func() bool { return !w.ofProject() }, func() {
		kit.SettingsRow(p, tx.WtSetDirLabel(), tx.WtSetDirDesc(), func() {
			kit.SettingsTextField("wt-set-dir-in", live.Field(func() *string { return &w.draft.DirDraft }), tx.WtSetDirLabel(), tx.WtSetDirPlaceholder(), 210).OnSubmit(func() {
				w.change(func(all *agentproto.WorktreeSettings) { all.WorktreesDirectory = strings.TrimSpace(w.draft.DirDraft) }, nil)
			})
		})
		kit.SettingsRule(p)
	})
	toggleRow(p, "wt-set-start-remote", tx.WtSetStartRemoteLabel(), tx.WtSetStartRemoteDesc(), func() bool { return w.resolved().NewWorktreesStartFromOrigin }, func(on bool) {
		w.change(func(all *agentproto.WorktreeSettings) { all.NewWorktreesStartFromOrigin = on },
			func(own *agentproto.ProjectWorktreeOverride) { own.NewWorktreesStartFromOrigin = &on })
	})
	kit.SettingsRule(p)

	naming := live.Of(func() string { return agentproto.NormalizeBranchNamingMode(w.resolved().BranchNamingMode) })
	kit.SettingsRow(p, tx.WtSetBranchModeLabel(), func() string {
		if naming() == agentproto.BranchNamingSemantic {
			return tx.WtSetBranchModeSemanticDesc()
		}
		return tx.WtSetBranchModeDesc()
	}, func() {
		pick("wt-set-brmode", tx.WtSetBranchModeLabel(), naming, func() []kit.SelectOption {
			return []kit.SelectOption{
				{Value: agentproto.BranchNamingSemantic, Label: tx.WtSetBranchModeSemantic()},
				{Value: agentproto.BranchNamingStatic, Label: tx.WtSetBranchModeStatic()},
				{Value: agentproto.BranchNamingCustom, Label: tx.WtSetBranchModeCustom()},
			}
		}, func(mode string) {
			w.change(func(all *agentproto.WorktreeSettings) { all.BranchNamingMode = mode },
				func(own *agentproto.ProjectWorktreeOverride) { own.BranchNamingMode = &mode })
		}).Style(style.MinWidth(156))
	})
	ui.Show(func() bool { return naming() == agentproto.BranchNamingStatic }, func() {
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.WtSetBranchPrefixLabel(), tx.WtSetBranchPrefixDesc(), func() {
			kit.SettingsTextField("wt-set-prefix-in", live.Field(func() *string { return &w.draft.PrefixDraft }), tx.WtSetBranchPrefixLabel(), "kong/", 160).OnSubmit(func() {
				prefix := strings.TrimSpace(w.draft.PrefixDraft)
				w.change(func(all *agentproto.WorktreeSettings) { all.BranchNamePrefix = prefix },
					func(own *agentproto.ProjectWorktreeOverride) { own.BranchNamePrefix = &prefix })
			})
		})
	})
	ui.Show(func() bool { return naming() == agentproto.BranchNamingCustom }, func() {
		kit.SettingsRule(p)
		ui.Column().Style(style.Width(style.Fill), style.Padding(9, 0), style.Gap(8)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
				ui.Text(tx.WtSetBranchInstrLabel()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
				ui.Text(tx.WtSetBranchInstrDesc()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
			})
			kit.Sentences(kit.SettingsTextField("wt-set-instr-in", live.Field(func() *string { return &w.draft.InstrDraft }), tx.WtSetBranchInstrLabel(), "", 0)).OnSubmit(func() {
				asked := strings.TrimSpace(w.draft.InstrDraft)
				w.change(func(all *agentproto.WorktreeSettings) { all.BranchNameInstructions = asked },
					func(own *agentproto.ProjectWorktreeOverride) { own.BranchNameInstructions = &asked })
			}).Style(style.Width(style.Fill))
		})
	})
}

// cleanup is when worktrees are taken away again. A project does as the others
// do, never, or has rules of its own.
func (w *worktreeSettings) cleanup() {
	p, tx := w.p, w.tx
	mode := live.Of(func() string {
		if !w.ofProject() {
			return agentproto.WorktreeCleanupModeCustom
		}
		if mode := w.override().CleanupMode; mode != "" {
			return mode
		}
		return agentproto.WorktreeCleanupModeInherit
	})
	live.Show(w.ofProject, func() {
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.WtSetCleanupModeLabel(), func() string {
			switch mode() {
			case agentproto.WorktreeCleanupModeOff:
				return tx.WtSetCleanupModeOffDesc()
			case agentproto.WorktreeCleanupModeCustom:
				return tx.WtSetCleanupModeCustomDesc()
			}
			return tx.WtSetCleanupModeInheritDesc()
		}, func() {
			pick("wt-set-cmode", tx.WtSetCleanupModeLabel(), mode, func() []kit.SelectOption {
				return []kit.SelectOption{
					{Value: agentproto.WorktreeCleanupModeInherit, Label: tx.WtSetCleanupModeInherit()},
					{Value: agentproto.WorktreeCleanupModeOff, Label: tx.WtSetCleanupModeOff()},
					{Value: agentproto.WorktreeCleanupModeCustom, Label: tx.WtSetCleanupModeCustom()},
				}
			}, func(mode string) {
				w.change(nil, func(own *agentproto.ProjectWorktreeOverride) {
					own.CleanupMode = mode
					if mode == agentproto.WorktreeCleanupModeCustom && own.Cleanup == nil {
						rules := w.current().Cleanup
						own.Cleanup = &rules
					}
				})
			}).Style(style.MinWidth(140))
		})
	})
	ui.Show(func() bool { return mode() == agentproto.WorktreeCleanupModeCustom }, w.cleanupRules)
}

func (w *worktreeSettings) cleanupRules() {
	p, tx := w.p, w.tx
	rules := live.Of(func() agentproto.WorktreeCleanupRules {
		if own := w.override().Cleanup; w.ofProject() && own != nil {
			return *own
		}
		return w.current().Cleanup
	})
	change := func(fn func(r *agentproto.WorktreeCleanupRules)) {
		next := rules()
		fn(&next)
		w.change(func(all *agentproto.WorktreeSettings) { all.Cleanup = next }, func(own *agentproto.ProjectWorktreeOverride) { own.Cleanup = &next })
	}
	kit.SettingsRule(p)
	toggleRow(p, "wt-set-on-del", tx.WtSetRuleOnDelete(), tx.WtSetRuleOnDeleteDesc(), func() bool { return rules().WorktreeOnDelete },
		func(on bool) { change(func(r *agentproto.WorktreeCleanupRules) { r.WorktreeOnDelete = on }) })
	kit.SettingsRule(p)
	toggleRow(p, "wt-set-on-merge", tx.WtSetRuleOnMerge(), tx.WtSetRuleOnMergeDesc(), func() bool { return rules().WorktreeOnMerge },
		func(on bool) { change(func(r *agentproto.WorktreeCleanupRules) { r.WorktreeOnMerge = on }) })
	kit.SettingsRule(p)
	kit.SettingsRow(p, tx.WtSetRuleAfterDays(), tx.WtSetRuleAfterDaysDesc(), func() {
		w.days("wt-set-after-days", tx.WtSetRuleAfterDays(), func() int {
			if days := rules().WorktreeAfterDays; days != nil {
				return *days
			}
			return 0
		}, func(days int) {
			change(func(r *agentproto.WorktreeCleanupRules) {
				if r.WorktreeAfterDays = nil; days > 0 {
					r.WorktreeAfterDays = &days
				}
			})
		})
	})
	kit.SettingsRule(p)
	keep := live.Of(func() string { return agentproto.NormalizeWorktreeKeepWhen(rules().WorktreeKeepWhen) })
	kit.SettingsRow(p, tx.WtSetKeepWhenLabel(), func() string {
		switch keep() {
		case agentproto.WorktreeKeepAnyLocalFiles:
			return tx.WtSetKeepAnyLocalDesc()
		case agentproto.WorktreeKeepTrackedChanges:
			return tx.WtSetKeepTrackedDesc()
		}
		return tx.WtSetKeepUncommittedDesc()
	}, func() {
		pick("wt-set-keep", tx.WtSetKeepWhenLabel(), keep, func() []kit.SelectOption {
			return []kit.SelectOption{
				{Value: agentproto.WorktreeKeepAnyLocalFiles, Label: tx.WtSetKeepAnyLocal()},
				{Value: agentproto.WorktreeKeepUncommittedChanges, Label: tx.WtSetKeepUncommitted()},
				{Value: agentproto.WorktreeKeepTrackedChanges, Label: tx.WtSetKeepTracked()},
			}
		}, func(when string) { change(func(r *agentproto.WorktreeCleanupRules) { r.WorktreeKeepWhen = when }) }).Style(style.MinWidth(156))
	})
}

// days is a number of days that can be turned off, when now is 0.
func (w *worktreeSettings) days(key, label string, now func() int, set func(days int)) {
	const usual, most = 8, 3650
	p, tx, text := w.p, w.tx, style.Palette.Text
	on := live.Of(func() bool { return now() > 0 })
	step := func(key, sign string, by int, stop func() bool) {
		ui.ButtonBase().Key(key).Label(sign+" "+label).Disabled(live.Of(stop)).
			Style(style.Width(24), style.Height(24), style.FontSize(kit.FontBody), style.TextColor(p.Text), kit.Hovered(style.Background(text.Alpha(.06))), style.Disabled(style.TextColor(p.Muted.Alpha(.45)))).
			OnClick(func() { set(min(most, max(1, now()+by))) }).
			Children(func() { ui.Text(sign) })
	}
	ui.Row().Key(key+"-ctrl").Style(style.Gap(10), style.NoShrink(true)).Children(func() {
		ui.Show(on, func() {
			kit.SettingsControlFill(ui.Row()).Style(style.Height(kit.WorkspaceControlSize(26)), style.Radius(7), style.BorderWidth(1), style.BorderColor(text.Alpha(.12))).Children(func() {
				step(key+"-dec", "−", -1, func() bool { return now() <= 1 })
				ui.Row().Style(style.Padding(0, 6), style.Gap(3)).Children(func() {
					ui.Text(live.Of(func() string { return strconv.Itoa(now()) })).Style(style.Font(w.host.MonoFontFamily()), style.FontSize(kit.FontBody), style.TextColor(p.Text), style.SingleLine(true))
					ui.Text(tx.WtSetDaysUnit()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
				})
				step(key+"-inc", "+", 1, never)
			})
		}, func() {
			ui.Text(tx.WtSetOff()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
		})
		toggle(key+"-sw", label, on, func(on bool) { set(usual * int(kit.BoolToFloat(on))) })
	})
}
