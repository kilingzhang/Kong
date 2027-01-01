package workspace

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// newTask is the sheet that sets up the folder of a new session, on any of the
// user's computers. The agent and the first message are picked on its page.
type newTask struct {
	*phone
	draft *NewMobileTaskDraft
	st    *NewMobileTaskBranchState
	// card is the color of the sheet's cards, and field that of what is typed in.
	card, field s.Color
}

func (f *phone) renderNewTaskSheet() {
	surf := f.host.AgentSurfaces(f.t, f.p)
	anchor := ui.Box().Key("phone-new-task-anchor").Style(s.Position(s.Absolute), s.Right(20), s.Bottom(20), s.Width(1), s.Height(1)).IgnoreInput(true).AccessHidden(true)
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: "phone-new-task-sheet", Title: f.tx.MobileNewTaskTitle(), SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, DragHeaderHeight: 68,
		Open: live.Via(func() bool { return f.PhoneShell.ActiveModal == kit.PhoneModalNewTask }, func(open bool) {
			if !open && f.PhoneShell.ActiveModal == kit.PhoneModalNewTask {
				f.resetNewTaskTransientUI()
			}
		}),
	}, func(ui.Element, bool) {
		n := &newTask{phone: f, draft: &f.PhoneShell.NewTask, st: &f.PhoneShell.NewTaskBranches, card: f.p.SurfaceSubtle, field: f.p.SurfaceRaised}
		if n.card.A == 0 {
			n.card = f.p.Canvas
		}
		if f.t.Dark {
			n.field = f.p.Canvas.Mix(s.Hex("#ffffff"), 0.06)
		}
		n.render()
	})
}

func (n *newTask) render() {
	live.Sync(func() {
		n.syncNewTaskDraftDefaults(n.draft, n.host.MobileUserProjects())
		if proj, ok := n.project(); ok {
			n.ensureNewTaskBranches(proj, false)
		}
	})
	n.renderHead()
	ui.ScrollView().Key("phone-new-task-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).ScrollbarAxes(false, true).Children(func() {
		ui.Column().Key("phone-new-task-form").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(4, 2, 10, 2), s.Gap(14)).Children(func() {
			n.renderProject()
			n.renderWorktree()
		})
	})
	n.renderContinue()
}

// project is the one that is picked.
func (n *newTask) project() (agentproto.Project, bool) {
	return findProjectByID(n.host.MobileUserProjects(), n.draft.ProjectID)
}

// branch is the one the project's folder is on, "" when it is not known.
func (n *newTask) branch() string {
	proj, ok := n.project()
	branch, _ := n.resolveNewTaskProjectBranch(proj, ok)
	return branch
}

func (n *newTask) rule() ui.Element {
	return ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Background(n.p.Border.Alpha(0.75)))
}

// row is a line of a card that is pressed as a whole.
func (n *newTask) row(key, label string, high, padY float32, draw func()) ui.Element {
	btn := ui.ButtonBase().Key(key).Style(s.Width(s.Fill), s.MinHeight(high), s.Padding(padY, 12), s.Justify(s.Start), s.Pressed(s.Background(n.p.Pressed))).Label(label)
	kit.ApplyHoverColorTransition(btn)
	return btn.Children(func() {
		vis := ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10))
		kit.ApplyTouchPressScaleTarget(btn, vis, 0.985, n.still)
		vis.Children(draw)
	})
}

func (n *newTask) renderHead() {
	shut := n.tx.UsageClose()
	ui.Row().Key("phone-new-task-header").Style(s.Width(s.Fill), s.Padding(2, 2, 4, 2), s.NoShrink(true)).Children(func() {
		ui.Text(n.tx.MobileNewTaskTitle()).Style(s.FontSize(kit.FontTitle), s.FontWeight(kit.WeightStrong), s.TextColor(n.p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		kit.PhoneTopBarIconButton(kit.PhoneTopBarIconButtonOpts{Key: "phone-new-task-close", Label: shut, Icon: kit.CloseIcon, Size: 36, Palette: n.p, DisableMotion: n.still, OnClick: func() {
			kit.PlayTouchHapticLight()
			n.resetNewTaskTransientUI()
		}})
	})
}

// projectOption is a project to pick, by its name and the computer that has it.
type projectOption struct{ id, name, host string }

func (n *newTask) options() []projectOption {
	var out []projectOption
	for _, proj := range n.host.MobileUserProjects() {
		sid, _ := kit.SplitServerEntityID(proj.ID)
		out = append(out, projectOption{proj.ID, kit.ProjectDisplayName(n.tx, proj), kit.FirstDisplayHostLabelOr(n.tx.DevicesUnnamed(), n.host.MobileServerLabel(sid))})
	}
	return out
}

func (n *newTask) mark(name string) {
	kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: n.t.Dark, P: n.p, Name: name, Size: 24, Radius: 6})
}

func (n *newTask) hostTag(host string) {
	if host == "" {
		return
	}
	ui.Row().Style(s.Height(22), s.Padding(0, 7), s.Radius(7), s.Gap(4), s.NoShrink(true), s.Background(n.p.Text.Alpha(0.06))).Children(func() {
		kit.SidebarMachineIcon.DrawView(11.5, n.p.Muted, 0, true)
		ui.Text(host).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(n.p.Muted), s.SingleLine(true))
	})
}

func (n *newTask) renderProject() {
	p, tx := n.p, n.tx
	options := live.Memo(n.options)
	ui.Column().Key("new-task-proj-group").Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
		ui.Text(tx.MobileNewTaskProject()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted), s.Padding(0, 4))
		ui.Column().Key("new-task-proj-card").Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(13), s.Background(n.card), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.8)), s.Overflow(s.Clip)).Children(func() {
			live.From(func() int { return min(2, len(options())) }, func(count int) {
				if count == 0 {
					n.renderAddProject()
					return
				}
				if count > 1 {
					n.renderPicked(options)
				}
				live.Show(func() bool { return count == 1 || n.PhoneShell.NewTaskProjectExpanded }, func() {
					kit.ApplyCollapseTransition(ui.Column().Key("new-task-proj-list-wrap").Style(s.Width(s.Fill), s.MinWidth(0))).Children(func() {
						if count > 1 {
							n.rule()
						}
						ui.ScrollView().Key("new-task-proj-list-scroll").Style(s.Width(s.Fill), s.MaxHeight(208)).ScrollbarAxes(false, true).Children(func() {
							live.Each(options, func(o projectOption) string { return o.id }, func(id string, now func() projectOption) {
								live.Show(func() bool { all := options(); return len(all) > 0 && all[0].id != id }, func() { n.rule().Style(s.Margin(0, 12), s.Width(s.Auto)) })
								live.From(now, n.renderOption)
							})
						})
					})
				})
			})
		})
	})
}

func (n *newTask) renderAddProject() {
	label := n.tx.AgentAddProject()
	n.row("new-task-add-proj", label, 46, 8, func() {
		kit.AgentFolderPlusIcon.StandardView(n.p.Accent)
		ui.Text(label).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(n.p.Accent), s.SingleLine(true))
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		n.PhoneShell.ActiveModal = kit.PhoneModalNone
		n.host.OpenProjectPicker("")
	})
}

// renderPicked draws the project that is picked, which opens the list of all.
func (n *newTask) renderPicked(options func() []projectOption) {
	live.From(func() (at projectOption) {
		for i, o := range options() {
			if i == 0 || o.id == n.draft.ProjectID {
				at = o
			}
		}
		return at
	}, func(at projectOption) {
		n.row("new-task-proj-summary", at.name, 50, 8, func() {
			n.mark(at.name)
			kit.ApplyContentMorphTransition(ui.Text(at.name).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(n.p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true)))
			n.hostTag(at.host)
			kit.ChevronUpDown.StandardView(n.p.Muted).Style(s.NoShrink(true))
		}).AccessSelected(live.Of(func() bool { return n.PhoneShell.NewTaskProjectExpanded })).OnClick(func() {
			kit.PlayTouchHapticSelection()
			n.PhoneShell.NewTaskProjectExpanded = !n.PhoneShell.NewTaskProjectExpanded
		})
	})
}

// chosen is the ground of the line that is picked.
func (n *newTask) chosen() s.Color {
	if n.p.AccentContainer.A == 0 {
		return n.p.Accent.Alpha(0.12)
	}
	return n.p.AccentContainer
}

func (n *newTask) renderOption(o projectOption) {
	picked := live.Of(func() bool { return n.draft.ProjectID == o.id })
	n.row("new-task-proj-"+o.id, o.name, 46, 8, func() {
		n.mark(o.name)
		ui.Text(o.name).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(n.p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		n.hostTag(o.host)
		live.Show(picked, func() { kit.CheckIcon.StandardView(n.p.Accent).Style(s.NoShrink(true)) })
	}).Style(kit.Holds(picked, s.Background(n.chosen()))).AccessSelected(picked).OnClick(func() {
		kit.PlayTouchHapticSelection()
		if n.draft.ProjectID != o.id {
			n.draft.ProjectID, n.draft.Branch = o.id, ""
			n.st.ResetForProject(o.id)
		}
		n.PhoneShell.NewTaskProjectExpanded = false
		n.host.MobileEnsureEnginesForProject(o.id)
	})
}

// renderWorktree draws the switch that gives the session a copy of the folder of
// its own, and the branch that starts from.
func (n *newTask) renderWorktree() {
	p, tx := n.p, n.tx
	ui.Column().Key("new-task-wt-group").Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(13), s.Background(n.card), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.8)), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Key("new-task-wt-row").Style(s.Width(s.Fill), s.MinHeight(52), s.Padding(10, 12), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(tx.MobileNewTaskWorktree()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
				ui.Text(tx.MobileNewTaskWorktreeDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.MaxLines(2))
			})
			kit.SettingsSwitch(live.Via(func() bool { return n.draft.UseWorktree }, func(on bool) {
				if n.draft.UseWorktree = on; !on {
					n.st.Expanded, n.st.FilterActive = false, false
				}
			})).Key("new-task-worktree-switch").Label(tx.MobileNewTaskWorktree())
		})
		live.Show(func() bool { return n.draft.UseWorktree }, n.renderBase, func() {
			live.Show(func() bool { return n.branch() != "" }, n.renderCurrent)
		})
	})
}

func (n *newTask) renderCurrent() {
	p := n.p
	kit.ApplyCollapseTransition(ui.Column().Key("new-task-cur-branch-wrap").Style(s.Width(s.Fill), s.MinWidth(0))).Children(func() {
		n.rule().Style(s.Margin(0, 12), s.Width(s.Auto))
		ui.Row().Key("new-task-cur-branch-row").Style(s.Width(s.Fill), s.MinHeight(42), s.Padding(6, 12), s.Gap(8), s.Background(n.field)).Children(func() {
			kit.GitIcon.StandardView(p.Muted).Style(s.NoShrink(true))
			ui.Text(n.tx.MobileNewTaskCurrentBranch()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.NoShrink(true), s.SingleLine(true))
			ui.Box().Style(s.Grow(1), s.MinWidth(8))
			ui.Row().Key("new-task-cur-branch-pill").Style(s.Padding(3, 8), s.Radius(7), s.MinWidth(0), s.MaxWidth(210), s.Background(p.Text.Alpha(0.06))).Children(func() {
				kit.ApplyContentMorphTransition(ui.Text(live.Of(n.branch)).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true)))
			})
		})
	})
}

// renderBase draws the field of the branch to start from, and the list of those
// there are.
func (n *newTask) renderBase() {
	p, tx, st := n.p, n.tx, n.st
	hint := live.Of(func() string {
		if branch := n.branch(); branch != "" {
			return tx.MobileNewTaskBaseBranchCurrentFmt(branch)
		}
		return tx.WtReposBaseInputPlaceholder()
	})
	kit.ApplyCollapseTransition(ui.Column().Key("new-task-wt-branch-wrap").Style(s.Width(s.Fill), s.MinWidth(0))).Children(func() {
		n.rule().Style(s.Margin(0, 12), s.Width(s.Auto))
		ui.Row().Key("new-task-branch-row").Style(s.Width(s.Fill), s.Height(44), s.Padding(0, 8, 0, 12), s.Gap(6), s.Background(n.field)).Children(func() {
			kit.GitIcon.StandardView(p.Muted).Style(s.NoShrink(true))
			kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &n.draft.Branch }))).Placeholder(hint).OnChange(func() {
				st.LastPicked = ""
				st.FilterActive = strings.TrimSpace(n.draft.Branch) != ""
				if len(st.Branches) > 0 || st.Loading || st.FilterActive {
					st.Expanded = true
				}
			}).OnSubmit(func() {
				st.Expanded, st.FilterActive = false, false
				n.BlurFocusedInputs()
			}).OnFocus(func(in bool) {
				if in && (len(st.Branches) > 0 || st.Loading) {
					st.Expanded = true
				}
			}).Key("new-task-branch-in").Label(hint).Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.FontSize(kit.FontReading), s.TextColor(p.Text), s.PlaceholderColor(p.Muted))

			live.Show(func() bool { return strings.TrimSpace(n.draft.Branch) != "" }, func() {
				n.fieldButton("new-task-branch-clear", tx.MobileNewTaskBranchClear(), 28, 20, func(vis ui.Element) {
					vis.Style(s.Radius(10), s.Background(p.Text.Alpha(0.08)), s.GroupPressed(s.Background(p.Pressed))).Children(func() { kit.CloseIcon.DrawView(10, p.Muted, 0, true) })
				}).OnClick(func() {
					kit.PlayTouchHapticLight()
					n.draft.Branch, st.LastPicked, st.FilterActive = "", "", false
				})
			})
			open := live.Of(func() bool { return st.Expanded })
			n.fieldButton("new-task-branch-dropdown", tx.MobileNewTaskBranchPicker(), 32, 28, func(vis ui.Element) {
				if vis.Style(s.Radius(7), s.TextColor(p.Muted)); !kit.HasTouchPointer() {
					vis.Style(s.GroupHover(s.Background(p.Hover)))
				}
				vis.Style(s.When(open, s.Background(p.Accent.Alpha(0.12)), s.TextColor(p.Accent)), s.GroupPressed(s.Background(p.Pressed))).Children(func() { kit.ChevronUpDown.StandardView(s.Color{}) })
			}).AccessSelected(open).OnClick(func() {
				kit.PlayTouchHapticSelection()
				if st.Expanded = !st.Expanded; st.Expanded {
					st.FilterActive = false
					n.BlurFocusedInputs()
				}
			})
		})
		live.Show(func() bool { return st.Expanded }, n.renderBranches)
	})
}

// fieldButton is a small button at the end of the field.
func (n *newTask) fieldButton(key, label string, size, seen float32, draw func(vis ui.Element)) ui.Element {
	btn := ui.ButtonBase().Key(key).Group().Style(s.Width(size), s.Height(size), s.Radius(8), s.NoShrink(true)).Label(label)
	return btn.Children(func() {
		vis := ui.Box().Style(s.Width(seen), s.Height(seen), s.Align(s.Center), s.Justify(s.Center))
		kit.ApplyTouchPressScaleTarget(btn, vis, 0.88, n.still)
		draw(vis)
	})
}

// branchList is what the list of branches has to show.
type branchList struct {
	loading, failed bool
	// query is what the user typed to find one, and exact whether it names one.
	query string
	exact bool
	found []newTaskBranchOption
}

func (n *newTask) branches() branchList {
	st, current := n.st, n.branch()
	if len(st.Branches) == 0 {
		if st.Loading {
			return branchList{loading: true}
		}
		if st.Err != "" && current == "" {
			return branchList{failed: true}
		}
	}
	var l branchList
	if st.FilterActive {
		l.query = strings.TrimSpace(n.draft.Branch)
	}
	l.found, l.exact = collectNewTaskBranchOptions(st.Branches, current, l.query)
	if l.query != "" && !l.exact {
		l.found = append([]newTaskBranchOption{{Key: "custom", Name: l.query, Custom: true}}, l.found...)
	}
	return l
}

func (n *newTask) renderBranches() {
	p, tx := n.p, n.tx
	list := live.Memo(n.branches)
	kit.ApplyCollapseTransition(ui.Column().Key("new-task-branch-list-wrap").Style(s.Width(s.Fill), s.MinWidth(0))).Children(func() {
		n.rule()
		word := s.Of(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
		type shown struct{ loading, failed, none bool }
		live.From(func() shown { l := list(); return shown{l.loading, l.failed, len(l.found) == 0} }, func(at shown) {
			switch {
			case at.loading:
				ui.Row().Style(s.Width(s.Fill), s.Padding(12), s.Justify(s.Center), s.Gap(8)).Children(func() {
					kit.RenderPixelOrbitSpinner(13, n.t.Dark, p, n.still)
					ui.Text(tx.MobileNewTaskBranchesLoading()).Style(word)
				})
			case at.failed:
				ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8)).Children(func() {
					ui.Text(tx.WorkspaceBranchesEmpty()).Style(word, s.Grow(1), s.MinWidth(0), s.SingleLine(true))
					live.Show(func() bool { _, ok := n.project(); return ok }, func() {
						again := tx.MobileNewTaskBranchesRetry()
						ui.ButtonBase().Key("new-task-branch-retry").Style(s.Padding(5, 10), s.Radius(7), s.Background(p.AccentContainer)).Label(again).Children(func() {
							ui.Text(again).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true))
						}).OnClick(func() {
							kit.PlayTouchHapticSelection()
							if proj, ok := n.project(); ok {
								n.ensureNewTaskBranches(proj, true)
							}
						})
					})
				})
			case at.none:
				ui.Text(tx.WorkspaceBranchesEmpty()).Style(word, s.Padding(12))
			default:
				live.List(func() []newTaskBranchOption { return list().found }, func(o newTaskBranchOption) string { return o.Key }, n.renderBranch).
					EstimatedRowHeight(44).Style(s.MaxHeight(184)).Key("new-task-branch-list-scroll")
			}
		})
	})
}

func (n *newTask) renderBranch(o newTaskBranchOption, r ui.ListRow) {
	p, tx := n.p, n.tx
	ui.Show(func() bool { return r.Index() > 0 }, func() { n.rule().Style(s.Margin(0, 12), s.Width(s.Auto)) })
	pick := func() {
		kit.PlayTouchHapticSelection()
		n.draft.Branch, n.st.LastPicked = o.Name, o.Name
		n.st.FilterActive, n.st.Expanded = false, false
		n.BlurFocusedInputs()
	}
	if o.Custom {
		label := tx.MobileNewTaskBranchUseCustomFmt(o.Name)
		n.row("new-task-branch-use-custom", label, 44, 6, func() {
			kit.GitIcon.StandardView(p.Accent).Style(s.NoShrink(true))
			ui.Text(label).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		}).OnClick(pick)
		return
	}
	picked := live.Of(func() bool {
		name := strings.TrimSpace(n.draft.Branch)
		return name == o.Name || name == "" && o.IsCurrent
	})
	tag := func(text string, weight s.Weight, tone s.Color, ground func() s.Color) {
		ui.Row().Style(s.Padding(2, 6), s.Radius(5), s.Background(ground), s.NoShrink(true)).Children(func() {
			ui.Text(text).Style(s.FontSize(kit.FontCaption), s.FontWeight(weight), s.TextColor(tone), s.SingleLine(true))
		})
	}
	n.row("new-task-branch-opt-"+o.Key, o.Name, 44, 6, func() {
		icon, weight := p.Muted, s.Weight(kit.WeightMedium)
		if o.IsCurrent {
			icon = p.Accent
		}
		ui.Row().Style(s.TextColor(icon), s.NoShrink(true), s.When(picked, s.TextColor(p.Accent))).Children(func() { kit.GitIcon.StandardView(s.Color{}) })
		ui.Text(o.Name).Style(s.FontSize(kit.FontReading), s.FontWeight(weight), s.When(picked, s.FontWeight(kit.WeightStrong)), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		if o.IsCurrent {
			tag(tx.FilePreviewAgentContextCurrent(), kit.WeightStrong, p.Accent, func() s.Color {
				if picked() {
					return p.Accent.Alpha(0.15)
				}
				return n.chosen()
			})
		} else if o.Remote {
			tag(tx.MobileNewTaskBranchRemoteTag(), kit.WeightMedium, p.Muted, live.Just(p.Text.Alpha(0.06)))
		}
		live.Show(picked, func() { kit.CheckIcon.StandardView(p.Accent).Style(s.NoShrink(true)) })
	}).Style(kit.Holds(picked, s.Background(n.chosen()))).AccessSelected(picked).OnClick(pick)
}

func (n *newTask) renderContinue() {
	p, label := n.p, n.tx.AgentNewSession()
	word := p.AccentOnSolid
	if word.A == 0 {
		word = s.Hex("#ffffff")
	}
	btn := ui.ButtonBase().Key("new-task-continue-btn").Group().Style(s.Width(s.Fill), s.Height(46), s.Radius(14), s.NoShrink(true)).Label(label)
	btn.Children(func() {
		vis := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(14), s.Align(s.Center), s.Justify(s.Center))
		if !kit.ApplyMobileTintedOrbGlass(vis, btn, p.Accent, 14) {
			if vis.Style(s.Background(p.Accent)); !kit.HasTouchPointer() {
				vis.Style(s.GroupHover(s.Background(p.Accent.Mix(s.Hex("#ffffff"), 0.08))))
			}
			vis.Style(s.GroupPressed(s.Background(p.Accent.Mix(s.Hex("#000000"), 0.14))))
		}
		kit.ApplyTouchPressScaleTarget(btn, vis, 0.96, n.still)
		vis.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(word), s.SingleLine(true))
		})
	})
	kit.BindTouchClick(btn, func() {
		draft := *n.draft
		kit.PlayTouchHapticMedium()
		n.resetNewTaskTransientUI()
		if n.host.MobileCreateCrossDeviceSession(draft.ProjectID, strings.TrimSpace(draft.Branch), draft.UseWorktree) != "" {
			n.draft.Branch = ""
		}
	})
}

func findProjectByID(projects []agentproto.Project, id string) (agentproto.Project, bool) {
	for _, proj := range projects {
		if proj.ID == id {
			return proj, true
		}
	}
	return agentproto.Project{}, false
}

func (w *Controller) resetNewTaskTransientUI() {
	w.PhoneShell.ActiveModal = kit.PhoneModalNone
	w.PhoneShell.NewTaskProjectExpanded = false
	w.PhoneShell.NewTaskBranches.Expanded = false
	w.PhoneShell.NewTaskBranches.FilterActive = false
	w.PhoneShell.NewTaskBranches.Loaded = false
}

func (w *Controller) resolveNewTaskProjectBranch(proj agentproto.Project, ok bool) (string, bool) {
	if !ok || strings.TrimSpace(proj.RootPath) == "" {
		return "", false
	}
	branch, isRepo := w.host.MobileProjectBranch(proj)
	st := &w.PhoneShell.NewTaskBranches
	if st.ProjectID == proj.ID {
		if st.Loaded && strings.TrimSpace(st.Current) != "" {
			branch = st.Current
		} else if strings.TrimSpace(branch) == "" && strings.TrimSpace(st.Current) != "" {
			branch = st.Current
		}
		if strings.TrimSpace(branch) == "" {
			for _, br := range st.Branches {
				if br.Current && !br.Remote && strings.TrimSpace(br.Name) != "" {
					branch = br.Name
					break
				}
			}
		}
		isRepo = isRepo || st.IsRepo
	}
	return strings.TrimSpace(branch), isRepo
}

func (w *Controller) ensureNewTaskBranches(proj agentproto.Project, force bool) {
	if proj.ID == "" || strings.TrimSpace(proj.RootPath) == "" {
		return
	}
	st := &w.PhoneShell.NewTaskBranches
	if st.ProjectID != proj.ID {
		st.ResetForProject(proj.ID)
	}
	if !force && (st.Loaded || st.Loading) {
		return
	}
	st.ReqGen++
	gen := st.ReqGen
	st.Loading = true
	st.Err = ""
	w.host.MobileFetchProjectBranches(proj, func(out kongrpc.FSGitBranchesOutput, err error) {
		if st.ProjectID != proj.ID || st.ReqGen != gen {
			return
		}
		st.Loading = false
		st.Loaded = true
		if err != nil {
			st.Err = err.Error()
		} else {
			st.Err = ""
			st.IsRepo = out.IsRepo
			st.Current = strings.TrimSpace(out.Current)
			st.Branches = out.Branches
		}
		w.host.InvalidateAllWindows()
	})
}

func (w *Controller) syncNewTaskDraftDefaults(draft *NewMobileTaskDraft, projects []agentproto.Project) {
	if draft == nil {
		return
	}
	prevProjID := draft.ProjectID
	hasProj := false
	for _, proj := range projects {
		if proj.ID == draft.ProjectID {
			hasProj = true
			break
		}
	}
	if !hasProj && len(projects) > 0 {
		sel := w.host.SelectedProjectID()
		picked := ""
		for _, proj := range projects {
			if proj.ID == sel {
				picked = sel
				break
			}
		}
		if picked == "" {
			picked = projects[0].ID
		}
		draft.ProjectID = picked
	}
	if draft.ProjectID != "" && draft.ProjectID != prevProjID {
		if prevProjID != "" {
			draft.Branch = ""
		}
		w.PhoneShell.NewTaskBranches.ResetForProject(draft.ProjectID)
		w.host.MobileEnsureEnginesForProject(draft.ProjectID)
	}
}

type newTaskBranchOption struct {
	Key       string
	Name      string
	IsCurrent bool
	Remote    bool
	// Custom is what the user typed, which no branch is called.
	Custom bool
}

func collectNewTaskBranchOptions(branches []kongrpc.FSGitBranchItem, currentBranch, query string) (options []newTaskBranchOption, exactMatch bool) {
	qTrim := strings.TrimSpace(query)
	ql := strings.ToLower(qTrim)
	seenLocal := make(map[string]bool, len(branches))
	seenRemote := make(map[string]bool, len(branches))

	var locals []newTaskBranchOption
	var remotes []newTaskBranchOption

	if currentBranch != "" {
		if qTrim != "" && currentBranch == qTrim {
			exactMatch = true
		}
		if ql == "" || strings.Contains(strings.ToLower(currentBranch), ql) {
			locals = append(locals, newTaskBranchOption{
				Key:       "cur-" + currentBranch,
				Name:      currentBranch,
				IsCurrent: true,
			})
		}
		seenLocal[currentBranch] = true
	}

	for i, br := range branches {
		name := strings.TrimSpace(br.Name)
		if name == "" {
			continue
		}
		if qTrim != "" && name == qTrim {
			exactMatch = true
		}
		if !br.Remote {
			if seenLocal[name] {
				continue
			}
			seenLocal[name] = true
			if ql != "" && !strings.Contains(strings.ToLower(name), ql) {
				continue
			}
			locals = append(locals, newTaskBranchOption{
				Key:       fmt.Sprintf("l-%d-%s", i, name),
				Name:      name,
				IsCurrent: br.Current || name == currentBranch,
			})
		} else {
			if seenRemote[name] {
				continue
			}
			seenRemote[name] = true
			if ql != "" && !strings.Contains(strings.ToLower(name), ql) {
				continue
			}
			remotes = append(remotes, newTaskBranchOption{
				Key:    fmt.Sprintf("r-%d-%s", i, name),
				Name:   name,
				Remote: true,
			})
		}
	}

	options = make([]newTaskBranchOption, 0, len(locals)+len(remotes))
	options = append(options, locals...)
	options = append(options, remotes...)
	return options, exactMatch
}
