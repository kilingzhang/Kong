package workspace

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

const phoneNewTaskSheetKey = "phone-new-task-sheet"

type mobileNewTaskProjectMatchKey struct{}

// RenderPhoneNewTaskSheet presents the workspace setup sheet for a new
// cross-device session. Engine and prompt selection happen on the session page.
func (w *Controller) RenderPhoneNewTaskSheet(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	wasOpen := w.PhoneShell.ActiveModal == kit.PhoneModalNewTask
	isOpen := wasOpen
	if !isOpen && !kit.PhoneSheetShown(c, phoneNewTaskSheetKey) {
		kit.ClearPhoneModalUnderlayProgress(c, phoneNewTaskSheetKey)
		return
	}

	tx := w.host.Tx(c)
	surf := w.host.AgentSurfaces(t, p)
	projects := w.host.MobileUserProjects()
	draft := &w.PhoneShell.NewTask
	w.syncNewTaskDraftDefaults(draft, projects)
	curProj, hasCurProj := findProjectByID(projects, draft.ProjectID)
	currentBranch, _ := w.resolveNewTaskProjectBranch(curProj, hasCurProj)
	if hasCurProj {
		w.ensureNewTaskBranches(curProj, false)
	}
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)

	anchor := ui.Box(c.Key("phone-new-task-anchor")).Absolute().Right(20).Bottom(20).
		Size(1, 1).IgnoreInput(true).AccessHidden(true)

	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key:              phoneNewTaskSheetKey,
		Open:             &isOpen,
		Title:            tx.MobileNewTaskTitle(),
		SheetBg:          surf.PopoverBg,
		BorderCol:        surf.PopoverBorder,
		DragHeaderHeight: 68,
	}, func(_ ui.Element, _ bool) {
		w.renderNewTaskSheetHeader(c, p, tx, &isOpen, disableMotion)

		ui.Scroll(c.Key("phone-new-task-scroll")).FillWidth().Grow(1).MinHeight(0).
			ScrollbarAxes(false, true).Children(func() {
			ui.Column(c.Key("phone-new-task-form")).FillWidth().MinWidth(0).
				Padding(4, 2, 10, 2).Gap(14).Children(func() {
				w.renderNewTaskProjectGroup(c, t, p, tx, draft, projects, disableMotion)
				w.renderNewTaskWorktreeGroup(c, newTaskWorktreeArgs{
					T: t, P: p, Tx: tx, Draft: draft,
					CurProj: curProj, HasCurProj: hasCurProj,
					CurrentBranch: currentBranch, DisableMotion: disableMotion,
				})
			})
		})

		w.renderNewTaskContinueFooter(c, p, tx, draft, &isOpen, disableMotion)
	})

	if wasOpen && !isOpen && w.PhoneShell.ActiveModal == kit.PhoneModalNewTask {
		w.resetNewTaskTransientUI(c)
	}
}

func findProjectByID(projects []agentproto.Project, id string) (agentproto.Project, bool) {
	for _, proj := range projects {
		if proj.ID == id {
			return proj, true
		}
	}
	return agentproto.Project{}, false
}

func (w *Controller) resetNewTaskTransientUI(c *ui.Context) {
	w.PhoneShell.ActiveModal = kit.PhoneModalNone
	w.PhoneShell.NewTaskProjectExpanded = false
	w.PhoneShell.NewTaskBranches.Expanded = false
	w.PhoneShell.NewTaskBranches.FilterActive = false
	w.PhoneShell.NewTaskBranches.Loaded = false
	w.PhoneShell.NewTaskBranches.InputWasFocused = false
	kit.ClearPhoneModalUnderlayProgress(c, phoneNewTaskSheetKey)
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

func (w *Controller) renderNewTaskSheetHeader(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	isOpen *bool,
	disableMotion bool,
) {
	ui.Row(c.Key("phone-new-task-header")).FillWidth().Padding(2, 2, 4, 2).
		AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, tx.MobileNewTaskTitle()).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).
			TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()

		closeBtn := ui.ButtonBase(c.Key("phone-new-task-close")).Size(36, 36).Radius(18).
			Center().Shrink(0).Label(tx.UsageClose()).Tooltip(tx.UsageClose())
		closeBtn.Children(func() {
			vis := ui.Box(c).Fill().Radius(18).Center()
			if !kit.ApplyMobileControlGlass(c, vis, p, kit.MobileControlGlassOpts{Radius: 18, Interactive: true, Pressed: closeBtn.Pressed(), IsDesktop: w.IsDesktopPlatform(), GlassMaterial: kit.MobileGlassContextActive(c)}) {
				bg := p.Text.Alpha(0.07)
				if closeBtn.Pressed() {
					bg = p.Pressed
				} else if kit.TouchHover(c, closeBtn) {
					bg = p.Hover
				}
				vis.Background(bg)
			}
			kit.ApplyTouchPressScaleTarget(c, closeBtn, vis, 0.88, disableMotion)
			vis.Children(func() {
				kit.CloseIcon.StandardView(c, p.Muted)
			})
		})
		kit.BindTouchClick(c, closeBtn, func() {
			w.TouchHapticLight(c)
			*isOpen = false
			w.resetNewTaskTransientUI(c)
		})
	})
}

func (w *Controller) renderNewTaskProjectGroup(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	draft *NewMobileTaskDraft,
	projects []agentproto.Project,
	disableMotion bool,
) {
	cardBg := p.SurfaceSubtle
	if cardBg.A == 0 {
		cardBg = p.Canvas
	}
	ui.Column(c.Key("new-task-proj-group")).FillWidth().MinWidth(0).Gap(6).Children(func() {
		ui.Text(c, tx.MobileNewTaskProject()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
			TextColor(p.Muted).Padding(0, 4)

		card := ui.Column(c.Key("new-task-proj-card")).FillWidth().MinWidth(0).Radius(13).
			Background(cardBg).Border(0.5, p.Border.Alpha(0.8)).Clip()
		card.Children(func() {
			if len(projects) == 0 {
				addBtn := ui.ButtonBase(c.Key("new-task-add-proj")).FillWidth().MinHeight(46).
					Padding(8, 12).Gap(10).AlignItems(ui.Center).Justify(ui.Start).Label(tx.AgentAddProject())
				addBtn.Children(func() {
					kit.AgentFolderPlusIcon.StandardView(c, p.Accent)
					ui.Text(c, tx.AgentAddProject()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
				})
				addBtn.OnClick(func() {
					w.TouchHapticSelection(c)
					w.PhoneShell.ActiveModal = kit.PhoneModalNone
					w.host.OpenProjectPicker("")
				})
				return
			}

			renderProjHostBadge := func(hostLbl string) {
				if hostLbl == "" {
					return
				}
				ui.Row(c).Height(22).Padding(0, 7).Radius(7).Gap(4).AlignItems(ui.Center).
					Shrink(0).Background(p.Text.Alpha(0.06)).Children(func() {
					kit.SidebarMachineIcon.DrawView(c, 11.5, p.Muted, 0, true)
					ui.Text(c, hostLbl).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
				})
			}

			if len(projects) > 1 {
				curProj := projects[0]
				for _, projItem := range projects {
					if projItem.ID == draft.ProjectID {
						curProj = projItem
						break
					}
				}
				curName := kit.ProjectDisplayName(tx, curProj)
				curSID, _ := kit.SplitServerEntityID(curProj.ID)
				curHost := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), w.host.MobileServerLabel(curSID))
				expanded := w.PhoneShell.NewTaskProjectExpanded
				summaryBtn := ui.ButtonBase(c.Key("new-task-proj-summary")).FillWidth().MinHeight(50).
					Padding(8, 12).AlignItems(ui.Center).Justify(ui.Start).
					AccessSelected(expanded).Label(curName)
				if summaryBtn.Pressed() {
					summaryBtn.Background(p.Pressed)
				}
				summaryBtn.Children(func() {
					vis := ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Center)
					kit.ApplyTouchPressScaleTarget(c, summaryBtn, vis, 0.985, disableMotion)
					vis.Children(func() {
						kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{
							Dark: t.Dark, P: p, Name: curName, Size: 24, Radius: 6, FontSize: 10.5,
						})
						kit.ApplyContentMorphTransition(c, ui.Text(c, curName).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).
							Grow(1).MinWidth(0).SingleLine().Ellipsis("…"))
						renderProjHostBadge(curHost)
						kit.ChevronUpDown.StandardView(c, p.Muted).Shrink(0)
					})
				})
				summaryBtn.OnClick(func() {
					w.TouchHapticSelection(c)
					w.PhoneShell.NewTaskProjectExpanded = !w.PhoneShell.NewTaskProjectExpanded
				})
				if !expanded {
					return
				}
			}

			listWrap := kit.ApplyCollapseTransition(c, ui.Column(c.Key("new-task-proj-list-wrap")).FillWidth().MinWidth(0))
			listWrap.Children(func() {
				if len(projects) > 1 {
					ui.Box(c).FillWidth().Height(0.5).Background(p.Border.Alpha(0.75))
				}
				ui.Scroll(c.Key("new-task-proj-list-scroll")).FillWidth().MaxHeight(208).ScrollbarAxes(false, true).Children(func() {
					ui.Column(c).FillWidth().MinWidth(0).Children(func() {
						for i, proj := range projects {
							projItem := proj
							if i > 0 {
								ui.Box(c).FillWidth().Height(0.5).Margin(0, 12).Background(p.Border.Alpha(0.75))
							}
							selected := draft.ProjectID == projItem.ID
							projName := kit.ProjectDisplayName(tx, projItem)
							sid, _ := kit.SplitServerEntityID(projItem.ID)
							hostLbl := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), w.host.MobileServerLabel(sid))

							row := ui.ButtonBase(c.Key("new-task-proj-"+projItem.ID)).FillWidth().MinHeight(46).
								Padding(8, 12).AlignItems(ui.Center).Justify(ui.Start).
								AccessSelected(selected).Label(projName)
							rowBg := p.AccentContainer
							if rowBg.A == 0 {
								rowBg = p.Accent.Alpha(0.12)
							}
							if !selected && row.Pressed() {
								row.Background(p.Pressed)
							}
							kit.ApplyHoverColorTransition(c, row)
							kit.HoldSelection(c, row, func() {
								if selected {
									glide := ui.Box(c.Key("new-task-proj-glide-" + projItem.ID)).
										Absolute().Fill().ZIndex(-1).Background(rowBg).IgnoreInput(true)
									kit.ApplySharedSelectionMatch(c, glide, mobileNewTaskProjectMatchKey{})
								}
								vis := ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Center)
								kit.ApplyTouchPressScaleTarget(c, row, vis, 0.985, disableMotion)
								vis.Children(func() {
									kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{
										Dark:     t.Dark,
										P:        p,
										Name:     projName,
										Size:     24,
										Radius:   6,
										FontSize: 10.5,
									})
									ui.Text(c, projName).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).
										Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
									renderProjHostBadge(hostLbl)
									if selected {
										kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
									}
								})
							})
							row.OnClick(func() {
								w.TouchHapticSelection(c)
								if draft.ProjectID != projItem.ID {
									draft.ProjectID = projItem.ID
									draft.Branch = ""
									w.PhoneShell.NewTaskBranches.ResetForProject(projItem.ID)
								}
								w.PhoneShell.NewTaskProjectExpanded = false
								w.host.MobileEnsureEnginesForProject(projItem.ID)
								w.syncNewTaskDraftDefaults(draft, projects)
							})
						}
					})
				})
			})
		})
	})
}

type newTaskWorktreeArgs struct {
	T             *ui.Theme
	P             kit.Palette
	Tx            locales.Messages
	Draft         *NewMobileTaskDraft
	CurProj       agentproto.Project
	HasCurProj    bool
	CurrentBranch string
	DisableMotion bool
}

func (w *Controller) renderNewTaskWorktreeGroup(c *ui.Context, args newTaskWorktreeArgs) {
	t, p, tx, draft := args.T, args.P, args.Tx, args.Draft
	curProj, hasCurProj, currentBranch, disableMotion := args.CurProj, args.HasCurProj, args.CurrentBranch, args.DisableMotion
	cardBg := p.SurfaceSubtle
	if cardBg.A == 0 {
		cardBg = p.Canvas
	}
	fieldBg := p.SurfaceRaised
	if t.Dark {
		fieldBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.06)
	}
	st := &w.PhoneShell.NewTaskBranches

	ui.Column(c.Key("new-task-wt-group")).FillWidth().MinWidth(0).Radius(13).
		Background(cardBg).Border(0.5, p.Border.Alpha(0.8)).Clip().Children(func() {
		ui.Row(c.Key("new-task-wt-row")).FillWidth().MinHeight(52).Padding(10, 12).
			Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.MobileNewTaskWorktree()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.MobileNewTaskWorktreeDesc()).FontSize(kit.FontLabel).TextColor(p.Muted).MaxLines(2)
			})
			c.Key("new-task-worktree-switch")
			kit.SettingsSwitchKeyed(c, &draft.UseWorktree).Label(tx.MobileNewTaskWorktree())
		})

		if !draft.UseWorktree {
			st.Expanded = false
			st.FilterActive = false
			st.InputWasFocused = false
			if currentBranch == "" {
				return
			}
			curWrap := kit.ApplyCollapseTransition(c, ui.Column(c.Key("new-task-cur-branch-wrap")).FillWidth().MinWidth(0))
			curWrap.Children(func() {
				ui.Box(c).FillWidth().Height(0.5).Margin(0, 12).Background(p.Border.Alpha(0.75))
				ui.Row(c.Key("new-task-cur-branch-row")).FillWidth().MinHeight(42).
					Padding(6, 12).Gap(8).AlignItems(ui.Center).Background(fieldBg).Children(func() {
					kit.GitIcon.StandardView(c, p.Muted).Shrink(0)
					ui.Text(c, tx.MobileNewTaskCurrentBranch()).FontSize(kit.FontBody).TextColor(p.Muted).Shrink(0).SingleLine()
					ui.Box(c).Grow(1).MinWidth(8)
					ui.Row(c.Key("new-task-cur-branch-pill")).Padding(3, 8).Radius(7).
						Background(p.Text.Alpha(0.06)).MaxWidth(210).AlignItems(ui.Center).Children(func() {
						kit.ApplyContentMorphTransition(c, ui.Text(c, currentBranch).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).
							TextColor(p.Text).SingleLine().Ellipsis("…"))
					})
				})
			})
			return
		}

		wtWrap := kit.ApplyCollapseTransition(c, ui.Column(c.Key("new-task-wt-branch-wrap")).FillWidth().MinWidth(0))
		wtWrap.Children(func() {
			ui.Box(c).FillWidth().Height(0.5).Margin(0, 12).Background(p.Border.Alpha(0.75))

			placeholder := tx.WtReposBaseInputPlaceholder()
			if currentBranch != "" {
				placeholder = tx.MobileNewTaskBaseBranchCurrentFmt(currentBranch)
			}

			branchRow := ui.Row(c.Key("new-task-branch-row")).FillWidth().Height(44).
				Padding(0, 8, 0, 12).Gap(6).AlignItems(ui.Center).Background(fieldBg)
			branchRow.Children(func() {
				kit.GitIcon.StandardView(c, p.Muted).Shrink(0)
				in := ui.TextInputBase(c.Key("new-task-branch-in"), &draft.Branch).
					Grow(1).FillHeight().MinWidth(0).FontSize(kit.FontReading).TextColor(p.Text).
					Placeholder(placeholder).PlaceholderColor(p.Muted).
					Label(placeholder)
				focused := in.Focused()
				if focused && !st.InputWasFocused && (len(st.Branches) > 0 || st.Loading) {
					st.Expanded = true
				}
				st.InputWasFocused = focused
				in.OnChange(func() {
					st.LastPicked = ""
					st.FilterActive = strings.TrimSpace(draft.Branch) != ""
					if len(st.Branches) > 0 || st.Loading || st.FilterActive {
						st.Expanded = true
					}
				})
				in.OnSubmit(func() {
					st.Expanded = false
					st.FilterActive = false
					w.BlurFocusedInputs(c)
				})

				if strings.TrimSpace(draft.Branch) != "" {
					clearBtn := ui.ButtonBase(c.Key("new-task-branch-clear")).Size(28, 28).Radius(14).
						Center().Shrink(0).Label(tx.MobileNewTaskBranchClear())
					clearBtn.Children(func() {
						vis := ui.Box(c).Size(20, 20).Radius(10).Center()
						if clearBtn.Pressed() {
							vis.Background(p.Pressed)
						} else {
							vis.Background(p.Text.Alpha(0.08))
						}
						kit.ApplyTouchPressScaleTarget(c, clearBtn, vis, 0.88, disableMotion)
						vis.Children(func() {
							kit.CloseIcon.DrawView(c, 10, p.Muted, 0, true)
						})
					})
					clearBtn.OnClick(func() {
						w.TouchHapticLight(c)
						draft.Branch = ""
						st.LastPicked = ""
						st.FilterActive = false
					})
				}

				dropBtn := ui.ButtonBase(c.Key("new-task-branch-dropdown")).Size(32, 32).Radius(8).
					Center().Shrink(0).AccessSelected(st.Expanded).Label(tx.MobileNewTaskBranchPicker())
				dropBtn.Children(func() {
					vis := ui.Box(c).Size(28, 28).Radius(7).Center()
					if dropBtn.Pressed() {
						vis.Background(p.Pressed)
					} else if st.Expanded {
						vis.Background(p.Accent.Alpha(0.12))
					} else if kit.TouchHover(c, dropBtn) {
						vis.Background(p.Hover)
					}
					kit.ApplyTouchPressScaleTarget(c, dropBtn, vis, 0.90, disableMotion)
					chevCol := p.Muted
					if st.Expanded {
						chevCol = p.Accent
					}
					vis.Children(func() {
						kit.ChevronUpDown.StandardView(c, chevCol)
					})
				})
				dropBtn.OnClick(func() {
					w.TouchHapticSelection(c)
					st.Expanded = !st.Expanded
					if st.Expanded {
						st.FilterActive = false
						w.BlurFocusedInputs(c)
						if hasCurProj {
							w.ensureNewTaskBranches(curProj, false)
						}
					}
				})
			})

			w.renderNewTaskBranchDropdown(c, args)
		})
	})
}

type newTaskBranchOption struct {
	Key       string
	Name      string
	IsCurrent bool
	Remote    bool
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

func (w *Controller) renderNewTaskBranchDropdown(c *ui.Context, args newTaskWorktreeArgs) {
	t, p, tx, draft := args.T, args.P, args.Tx, args.Draft
	curProj, hasCurProj, currentBranch, disableMotion := args.CurProj, args.HasCurProj, args.CurrentBranch, args.DisableMotion
	st := &w.PhoneShell.NewTaskBranches
	if !st.Expanded {
		return
	}
	listWrap := kit.ApplyCollapseTransition(c, ui.Column(c.Key("new-task-branch-list-wrap")).FillWidth().MinWidth(0))
	listWrap.Children(func() {
		ui.Box(c).FillWidth().Height(0.5).Background(p.Border.Alpha(0.75))

		if st.Loading && len(st.Branches) == 0 {
			ui.Row(c).FillWidth().Padding(12).Center().Gap(8).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
				ui.Text(c, tx.MobileNewTaskBranchesLoading()).FontSize(kit.FontBody).TextColor(p.Muted)
			})
			return
		}

		if st.Err != "" && len(st.Branches) == 0 && currentBranch == "" {
			ui.Row(c).FillWidth().Padding(10, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.WorkspaceBranchesEmpty()).FontSize(kit.FontBody).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine()
				if hasCurProj {
					retryBtn := ui.ButtonBase(c.Key("new-task-branch-retry")).Padding(5, 10).Radius(7).
						Background(p.AccentContainer).Label(tx.MobileNewTaskBranchesRetry())
					retryBtn.Children(func() {
						ui.Text(c, tx.MobileNewTaskBranchesRetry()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
					})
					retryBtn.OnClick(func() {
						w.TouchHapticSelection(c)
						w.ensureNewTaskBranches(curProj, true)
					})
				}
			})
			return
		}

		query := ""
		if st.FilterActive {
			query = strings.TrimSpace(draft.Branch)
		}
		options, exactMatch := collectNewTaskBranchOptions(st.Branches, currentBranch, query)
		selectedBranch := strings.TrimSpace(draft.Branch)

		if len(options) == 0 && query == "" {
			ui.Text(c, tx.WorkspaceBranchesEmpty()).FontSize(kit.FontBody).TextColor(p.Muted).Padding(12)
			return
		}

		rowBg := p.AccentContainer
		if rowBg.A == 0 {
			rowBg = p.Accent.Alpha(0.12)
		}
		badgeBg := p.AccentContainer
		if badgeBg.A == 0 {
			badgeBg = p.Accent.Alpha(0.12)
		}

		pickBranch := func(name string) {
			w.TouchHapticSelection(c)
			draft.Branch = name
			st.LastPicked = name
			st.FilterActive = false
			st.Expanded = false
			w.BlurFocusedInputs(c)
		}

		ui.Scroll(c.Key("new-task-branch-list-scroll")).FillWidth().MaxHeight(184).ScrollbarAxes(false, true).Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Children(func() {
				rowIdx := 0
				if query != "" && !exactMatch {
					customLbl := tx.MobileNewTaskBranchUseCustomFmt(query)
					customBtn := ui.ButtonBase(c.Key("new-task-branch-use-custom")).FillWidth().MinHeight(44).
						Padding(6, 12).AlignItems(ui.Center).Justify(ui.Start).Label(customLbl)
					if customBtn.Pressed() {
						customBtn.Background(p.Pressed)
					}
					kit.ApplyHoverColorTransition(c, customBtn)
					customBtn.Children(func() {
						vis := ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center)
						kit.ApplyTouchPressScaleTarget(c, customBtn, vis, 0.985, disableMotion)
						vis.Children(func() {
							kit.GitIcon.StandardView(c, p.Accent).Shrink(0)
							ui.Text(c, customLbl).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Accent).
								Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						})
					})
					customBtn.OnClick(func() {
						pickBranch(query)
					})
					rowIdx++
				}

				for _, opt := range options {
					item := opt
					if rowIdx > 0 {
						ui.Box(c).FillWidth().Height(0.5).Margin(0, 12).Background(p.Border.Alpha(0.75))
					}
					rowIdx++

					selected := selectedBranch == item.Name || (selectedBranch == "" && item.IsCurrent)
					row := ui.ButtonBase(c.Key("new-task-branch-opt-"+item.Key)).FillWidth().MinHeight(44).
						Padding(6, 12).AlignItems(ui.Center).Justify(ui.Start).
						AccessSelected(selected).Label(item.Name)
					if selected {
						row.Background(rowBg)
					} else if row.Pressed() {
						row.Background(p.Pressed)
					}
					kit.ApplyHoverColorTransition(c, row)
					row.Children(func() {
						vis := ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center)
						kit.ApplyTouchPressScaleTarget(c, row, vis, 0.985, disableMotion)
						vis.Children(func() {
							iconCol := p.Muted
							if selected || item.IsCurrent {
								iconCol = p.Accent
							}
							kit.GitIcon.StandardView(c, iconCol).Shrink(0)
							fw := kit.WeightMedium
							if selected {
								fw = kit.WeightStrong
							}
							ui.Text(c, item.Name).FontSize(kit.FontReading).FontWeight(fw).TextColor(p.Text).
								Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if item.IsCurrent {
								curBadgeBg := badgeBg
								if selected {
									curBadgeBg = p.Accent.Alpha(0.15)
								}
								ui.Row(c).Padding(2, 6).Radius(5).Background(curBadgeBg).Shrink(0).Children(func() {
									ui.Text(c, tx.FilePreviewAgentContextCurrent()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
										TextColor(p.Accent).SingleLine()
								})
							} else if item.Remote {
								ui.Row(c).Padding(2, 6).Radius(5).Background(p.Text.Alpha(0.06)).Shrink(0).Children(func() {
									ui.Text(c, tx.MobileNewTaskBranchRemoteTag()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
										TextColor(p.Muted).SingleLine()
								})
							}
							if selected {
								kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
							}
						})
					})
					row.OnClick(func() {
						pickBranch(item.Name)
					})
				}
			})
		})
	})
}

func (w *Controller) renderNewTaskContinueFooter(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	draft *NewMobileTaskDraft,
	isOpen *bool,
	disableMotion bool,
) {
	btn := ui.ButtonBase(c.Key("new-task-continue-btn")).FillWidth().Height(46).
		Radius(14).Center().Shrink(0).Label(tx.AgentNewSession())
	fg := p.AccentOnSolid
	if fg.A == 0 {
		fg = ui.Hex("#ffffff")
	}
	btn.Children(func() {
		vis := ui.Box(c).Fill().Radius(14).Center()
		if !kit.ApplyMobileTintedOrbGlass(c, vis, p.Accent, 14, btn.Pressed(), w.IsDesktopPlatform(), kit.MobileGlassContextActive(c)) {
			bg := p.Accent
			if btn.Pressed() {
				bg = p.Accent.Mix(ui.Hex("#000000"), 0.14)
			} else if kit.TouchHover(c, btn) {
				bg = p.Accent.Mix(ui.Hex("#ffffff"), 0.08)
			}
			vis.Background(bg)
		}
		kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.96, disableMotion)
		vis.Children(func() {
			ui.Text(c, tx.AgentNewSession()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
		})
	})
	kit.BindTouchClick(c, btn, func() {
		projID := draft.ProjectID
		branch := strings.TrimSpace(draft.Branch)
		useWT := draft.UseWorktree
		w.TouchHapticMedium(c)
		*isOpen = false
		w.resetNewTaskTransientUI(c)
		if targetID := w.host.MobileCreateCrossDeviceSession(projID, branch, useWT); targetID != "" {
			draft.Branch = ""
		}
	})
}
