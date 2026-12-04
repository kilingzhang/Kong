package workspace

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

const phoneNewTaskSheetKey = "phone-new-task-sheet"

// RenderPhoneNewTaskSheet presents the bottom sheet for launching a new
// cross-device session with project, worktree, engine, and prompt fields.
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
	engines := w.syncNewTaskDraftDefaults(draft, projects, tx)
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
				w.renderNewTaskWorktreeGroup(c, t, p, tx, draft)
				w.renderNewTaskEngineGroup(c, p, tx, draft, engines, disableMotion)
				w.renderNewTaskPromptGroup(c, t, p, tx, draft)
			})
		})

		w.renderNewTaskSubmitFooter(c, p, tx, draft, &isOpen, disableMotion)
	})

	if wasOpen && !isOpen && w.PhoneShell.ActiveModal == kit.PhoneModalNewTask {
		w.PhoneShell.ActiveModal = kit.PhoneModalNone
		w.PhoneShell.NewTaskProjectExpanded = false
		kit.ClearPhoneModalUnderlayProgress(c, phoneNewTaskSheetKey)
	}
}

func (w *Controller) syncNewTaskDraftDefaults(draft *NewMobileTaskDraft, projects []agentproto.Project, tx locales.Messages) []kit.MobileEngineOption {
	if draft == nil {
		return nil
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
		w.host.MobileEnsureEnginesForProject(draft.ProjectID)
	}
	engines := w.host.MobileAvailableEngines(tx, draft.ProjectID)
	hasEngine := false
	for _, opt := range engines {
		if opt.ID == draft.Engine {
			hasEngine = true
			break
		}
	}
	if !hasEngine && len(engines) > 0 {
		draft.Engine = engines[0].ID
	}
	return engines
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
		ui.Text(c, tx.MobileNewTaskTitle()).FontSize(17).FontWeight(700).
			TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()

		closeBtn := ui.ButtonBase(c.Key("phone-new-task-close")).Size(36, 36).Radius(18).
			Center().Shrink(0).Label(tx.UsageClose()).Tooltip(tx.UsageClose())
		bg := p.Text.Alpha(0.07)
		if closeBtn.Pressed() {
			bg = p.Pressed
		} else if kit.TouchHover(c, closeBtn) {
			bg = p.Hover
		}
		closeBtn.Background(bg)
		kit.ApplyTouchPressScale(c, closeBtn, 0.92, disableMotion)
		closeBtn.Children(func() {
			kit.CloseIcon.StandardView(c, p.Muted)
		})
		kit.BindTouchClick(c, closeBtn, func() {
			w.TouchHapticLight(c)
			*isOpen = false
			w.PhoneShell.ActiveModal = kit.PhoneModalNone
			w.PhoneShell.NewTaskProjectExpanded = false
			kit.ClearPhoneModalUnderlayProgress(c, phoneNewTaskSheetKey)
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
		ui.Text(c, tx.MobileNewTaskProject()).FontSize(12.5).FontWeight(600).
			TextColor(p.Muted).Padding(0, 4)

		card := ui.Column(c.Key("new-task-proj-card")).FillWidth().MinWidth(0).Radius(13).
			Background(cardBg).Border(0.5, p.Border.Alpha(0.8)).Clip()
		card.Children(func() {
			if len(projects) == 0 {
				addBtn := ui.ButtonBase(c.Key("new-task-add-proj")).FillWidth().MinHeight(46).
					Padding(8, 12).Gap(10).AlignItems(ui.Center).Justify(ui.Start).Label(tx.AgentAddProject())
				addBtn.Children(func() {
					kit.AgentFolderPlusIcon.StandardView(c, p.Accent)
					ui.Text(c, tx.AgentAddProject()).FontSize(14).FontWeight(500).TextColor(p.Accent).SingleLine()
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
					ui.Text(c, hostLbl).FontSize(11).FontWeight(500).TextColor(p.Muted).SingleLine()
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
				curHost := kit.FirstDisplayHostLabel(w.host.MobileServerLabel(curSID), tx.DevicesPairedUnnamed())
				expanded := w.PhoneShell.NewTaskProjectExpanded
				summaryBtn := ui.ButtonBase(c.Key("new-task-proj-summary")).FillWidth().MinHeight(50).
					Padding(8, 12).Gap(10).AlignItems(ui.Center).Justify(ui.Start).
					AccessSelected(expanded).Label(curName)
				if summaryBtn.Pressed() {
					summaryBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, summaryBtn, 0.99, disableMotion)
				summaryBtn.Children(func() {
					kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{
						Dark: t.Dark, P: p, Name: curName, Size: 24, Radius: 6, FontSize: 10.5,
					})
					ui.Text(c, curName).FontSize(14).FontWeight(600).TextColor(p.Text).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					renderProjHostBadge(curHost)
					kit.ChevronUpDown.StandardView(c, p.Muted).Shrink(0)
				})
				summaryBtn.OnClick(func() {
					w.TouchHapticSelection(c)
					w.PhoneShell.NewTaskProjectExpanded = !w.PhoneShell.NewTaskProjectExpanded
				})
				if !expanded {
					return
				}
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
						hostLbl := kit.FirstDisplayHostLabel(w.host.MobileServerLabel(sid), tx.DevicesPairedUnnamed())

						row := ui.ButtonBase(c.Key("new-task-proj-"+projItem.ID)).FillWidth().MinHeight(46).
							Padding(8, 12).Gap(10).AlignItems(ui.Center).Justify(ui.Start).
							AccessSelected(selected).Label(projName)
						if selected {
							rowBg := p.AccentContainer
							if rowBg.A == 0 {
								rowBg = p.Accent.Alpha(0.12)
							}
							row.Background(rowBg)
						} else if row.Pressed() {
							row.Background(p.Pressed)
						}
						kit.ApplyTouchPressScale(c, row, 0.99, disableMotion)
						row.Children(func() {
							kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{
								Dark:     t.Dark,
								P:        p,
								Name:     projName,
								Size:     24,
								Radius:   6,
								FontSize: 10.5,
							})
							ui.Text(c, projName).FontSize(14).FontWeight(500).TextColor(p.Text).
								Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							renderProjHostBadge(hostLbl)
							if selected {
								kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
							}
						})
						row.OnClick(func() {
							w.TouchHapticSelection(c)
							draft.ProjectID = projItem.ID
							w.PhoneShell.NewTaskProjectExpanded = false
							w.host.MobileEnsureEnginesForProject(projItem.ID)
							w.syncNewTaskDraftDefaults(draft, projects, tx)
						})
					}
				})
			})
		})
	})
}

func (w *Controller) renderNewTaskWorktreeGroup(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	draft *NewMobileTaskDraft,
) {
	cardBg := p.SurfaceSubtle
	if cardBg.A == 0 {
		cardBg = p.Canvas
	}
	fieldBg := p.SurfaceRaised
	if t.Dark {
		fieldBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.06)
	}
	ui.Column(c.Key("new-task-wt-group")).FillWidth().MinWidth(0).Radius(13).
		Background(cardBg).Border(0.5, p.Border.Alpha(0.8)).Clip().Children(func() {
		ui.Row(c.Key("new-task-wt-row")).FillWidth().MinHeight(52).Padding(10, 12).
			Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.MobileNewTaskWorktree()).FontSize(14).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.MobileNewTaskWorktreeDesc()).FontSize(11.5).TextColor(p.Muted).MaxLines(2)
			})
			c.Key("new-task-worktree-switch")
			kit.SettingsSwitchKeyed(c, &draft.UseWorktree).Label(tx.MobileNewTaskWorktree())
		})

		ui.Box(c).FillWidth().Height(0.5).Margin(0, 12).Background(p.Border.Alpha(0.75))

		branchRow := ui.Row(c.Key("new-task-branch-row")).FillWidth().Height(42).
			Padding(0, 12).Gap(8).AlignItems(ui.Center).Background(fieldBg)
		branchRow.Children(func() {
			kit.GitIcon.StandardView(c, p.Muted).Shrink(0)
			ui.TextInputBase(c.Key("new-task-branch-in"), &draft.Branch).
				Grow(1).FillHeight().MinWidth(0).FontSize(13.5).TextColor(p.Text).
				Placeholder(tx.WtReposBaseInputPlaceholder()).PlaceholderColor(p.Muted).
				Label(tx.WtReposBaseInputPlaceholder())
		})
	})
}

func (w *Controller) renderNewTaskEngineGroup(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	draft *NewMobileTaskDraft,
	engines []kit.MobileEngineOption,
	disableMotion bool,
) {
	if len(engines) == 0 {
		return
	}
	ui.Column(c.Key("new-task-engine-group")).FillWidth().MinWidth(0).Gap(6).Children(func() {
		ui.Text(c, tx.MobileNewTaskEngine()).FontSize(12.5).FontWeight(600).
			TextColor(p.Muted).Padding(0, 4)
		ui.Row(c.Key("new-task-engines")).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			for _, opt := range engines {
				eng := opt
				active := draft.Engine == eng.ID
				pill := ui.ButtonBase(c.Key("new-task-engine-"+eng.ID)).MinHeight(40).
					Padding(0, 12).Radius(20).Gap(6).AlignItems(ui.Center).
					AccessSelected(active).Label(eng.Label)
				bg := p.SurfaceSubtle
				border := p.Border.Alpha(0.8)
				fg := p.Text
				weight := 500
				if active {
					bg = p.AccentContainer
					if bg.A == 0 {
						bg = p.Accent.Alpha(0.16)
					}
					border = p.Accent.Alpha(0.50)
					fg = p.Accent
					weight = 600
				} else if pill.Pressed() {
					bg = p.Pressed
				}
				pill.Background(bg).Border(0.75, border)
				kit.ApplyTouchPressScale(c, pill, 0.95, disableMotion)
				pill.Children(func() {
					kit.EngineBrandIcon(eng.ID).DrawView(c, 15, fg, 0, false)
					ui.Text(c, eng.Label).FontSize(13).FontWeight(weight).TextColor(fg).SingleLine()
				})
				pill.OnClick(func() {
					w.TouchHapticSelection(c)
					draft.Engine = eng.ID
				})
			}
		})
	})
}

func (w *Controller) renderNewTaskPromptGroup(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	draft *NewMobileTaskDraft,
) {
	fieldBg := p.SurfaceRaised
	if t.Dark {
		fieldBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.06)
	}
	fieldBorder := p.BorderStrong
	if fieldBorder.A == 0 {
		fieldBorder = p.Border
	}
	promptBox := ui.Box(c.Key("new-task-prompt-box")).FillWidth().MinWidth(0).
		Padding(10, 12).Radius(12).Background(fieldBg).Border(1, fieldBorder)
	promptBox.Children(func() {
		in := ui.TextAreaBase(c.Key("new-task-prompt-in"), &draft.Prompt).
			FillWidth().MinWidth(0).Lines(3, 6).
			FontSize(14).TextColor(p.Text).
			Placeholder(tx.MobileNewTaskPromptPlaceholder()).PlaceholderColor(p.Muted).
			Label(tx.MobileNewTaskPromptPlaceholder())
		if in.Focused() {
			promptBox.Border(1.25, p.Accent.Alpha(0.65))
		}
	})
}

func (w *Controller) renderNewTaskSubmitFooter(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	draft *NewMobileTaskDraft,
	isOpen *bool,
	disableMotion bool,
) {
	btn := ui.ButtonBase(c.Key("new-task-submit-btn")).FillWidth().Height(46).
		Radius(12).Center().Shrink(0).Label(tx.MobileNewTaskStart())
	bg := p.Accent
	if btn.Pressed() {
		bg = p.Accent.Mix(ui.Hex("#000000"), 0.14)
	} else if kit.TouchHover(c, btn) {
		bg = p.Accent.Mix(ui.Hex("#ffffff"), 0.08)
	}
	btn.Background(bg)
	kit.ApplyTouchPressScale(c, btn, 0.97, disableMotion)
	fg := p.AccentOnSolid
	if fg.A == 0 {
		fg = ui.Hex("#ffffff")
	}
	btn.Children(func() {
		ui.Text(c, tx.MobileNewTaskStart()).FontSize(15).FontWeight(600).TextColor(fg).SingleLine()
	})
	kit.BindTouchClick(c, btn, func() {
		projID := draft.ProjectID
		branch := strings.TrimSpace(draft.Branch)
		engine := draft.Engine
		prompt := strings.TrimSpace(draft.Prompt)
		useWT := draft.UseWorktree
		w.TouchHapticMedium(c)
		*isOpen = false
		w.PhoneShell.ActiveModal = kit.PhoneModalNone
		kit.ClearPhoneModalUnderlayProgress(c, phoneNewTaskSheetKey)
		if targetID := w.host.MobileCreateCrossDeviceSession(projID, branch, engine, prompt, useWT); targetID != "" {
			draft.Prompt = ""
			draft.Branch = ""
		}
	})
}
