package threaddetails

import (
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"strings"

	"github.com/egoist/mygo/ui"
)

func (ctrl *Controller) openScriptModal(st PaneState, editScript *agentproto.ProjectScript) {
	if !st.Valid() {
		return
	}
	st.CloseAllMenus()
	st.Branch.WorkspacePopoverOpen = false
	st.Branch.ScriptErr = ""
	st.MenusB.ScriptDeleteConfirm = false
	if editScript != nil {
		st.Branch.ScriptEditID = editScript.ID
		st.Branch.ScriptName = editScript.Name
		st.Branch.ScriptCmd = editScript.Command
		st.MenusB.ScriptIcon = agentproto.NormalizeProjectScriptIcon(editScript.Icon)
		st.MenusB.ScriptRunOnWorktreeCreate = editScript.RunOnWorktreeCreate
		st.MenusB.ScriptAsync = editScript.Async
	} else {
		st.Branch.ScriptEditID = ""
		st.Branch.ScriptName = ""
		st.Branch.ScriptCmd = ""
		st.MenusB.ScriptIcon = "play"
		st.MenusB.ScriptRunOnWorktreeCreate = false
		st.MenusB.ScriptAsync = false
	}
	st.MenusB.ScriptModalOpen = true
	ctrl.host.InvalidateAllWindows()
}

func (ctrl *Controller) openCommitModal(blockID string, st PaneState, mode, sid, root string, sum kongrpc.FSGitSummaryOutput) {
	if !st.Valid() {
		return
	}
	st.CloseAllMenus()
	st.Branch.WorkspacePopoverOpen = false
	st.Commit.GitActionMode = prefs.NormalizeDefaultGitAction(mode)
	st.Layout.CommitEditFiles = false
	st.Layout.CommitExcluded = nil
	ctrl.prepareWorkspaceGitActionForm(st, sid, root, sum)
	st.Layout.CommitDialogOpen = true
	ctrl.host.InvalidateAllWindows()
}

func (ctrl *Controller) renderModals(c *ui.Context, args ctrlArgs) {
	st := args.st
	if !st.Valid() {
		return
	}
	if st.MenusB.ScriptModalOpen && args.hasProj {
		ctrl.renderScriptModal(c, args)
	}
	if st.Layout.CommitDialogOpen {
		ctrl.renderCommitModal(c, commitModalArgs{
			t: args.t, p: args.p, tones: args.tones, surf: args.surf, tx: args.tx,
			blk: args.blk, st: st, sid: args.sid, root: args.root, sum: args.sum,
		})
	}
}

func (ctrl *Controller) saveScript(args ctrlArgs, isEdit bool) {
	tx, blk, st, proj := args.tx, args.blk, args.st, args.proj
	if st.Branch.ScriptBusy {
		return
	}
	name := strings.TrimSpace(st.Branch.ScriptName)
	cmd := strings.TrimSpace(st.Branch.ScriptCmd)
	if name == "" || cmd == "" {
		st.Branch.ScriptErr = tx.WorkspaceScriptValidationErr()
		return
	}
	icon := agentproto.NormalizeProjectScriptIcon(st.MenusB.ScriptIcon)
	next := append([]agentproto.ProjectScript(nil), proj.Scripts...)
	if isEdit {
		replaced := false
		for i := range next {
			if next[i].ID == st.Branch.ScriptEditID {
				next[i].Name = name
				next[i].Command = cmd
				next[i].Icon = icon
				next[i].RunOnWorktreeCreate = st.MenusB.ScriptRunOnWorktreeCreate
				next[i].Async = st.MenusB.ScriptRunOnWorktreeCreate && st.MenusB.ScriptAsync
				replaced = true
				break
			}
		}
		if !replaced {
			next = append(next, agentproto.ProjectScript{
				ID:                  st.Branch.ScriptEditID,
				Name:                name,
				Command:             cmd,
				Icon:                icon,
				RunOnWorktreeCreate: st.MenusB.ScriptRunOnWorktreeCreate,
				Async:               st.MenusB.ScriptRunOnWorktreeCreate && st.MenusB.ScriptAsync,
			})
		}
	} else {
		next = append(next, agentproto.ProjectScript{
			Name:                name,
			Command:             cmd,
			Icon:                icon,
			RunOnWorktreeCreate: st.MenusB.ScriptRunOnWorktreeCreate,
			Async:               st.MenusB.ScriptRunOnWorktreeCreate && st.MenusB.ScriptAsync,
		})
	}
	st.Branch.ScriptBusy = true
	st.Branch.ScriptErr = ""
	ctrl.host.SetProjectScripts(proj.ID, next, func(err error) {
		cur := ctrl.host.PaneState(blk.ID, false)
		if !cur.Valid() {
			return
		}
		cur.Branch.ScriptBusy = false
		if err != nil {
			cur.Branch.ScriptErr = err.Error()
		} else {
			cur.Branch.ScriptErr = ""
			cur.MenusB.ScriptModalOpen = false
			cur.MenusB.ScriptDeleteConfirm = false
		}
		ctrl.host.InvalidateAllWindows()
	})
}

func renderScriptIconPicker(c *ui.Context, args ctrlArgs) {
	p, tones, surf, tx, blk, st := args.p, args.tones, args.surf, args.tx, args.blk, args.st
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.TdScriptIconLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary)
		iconChoices := []struct {
			id    string
			label string
		}{
			{"play", tx.TdScriptIconPlay()},
			{"test", tx.TdScriptIconTest()},
			{"lint", tx.TdScriptIconLint()},
			{"configure", tx.TdScriptIconConfigure()},
			{"build", tx.TdScriptIconBuild()},
			{"debug", tx.TdScriptIconDebug()},
		}
		curIcon := agentproto.NormalizeProjectScriptIcon(st.MenusB.ScriptIcon)
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			for _, ch := range iconChoices {
				choice := ch
				sel := curIcon == choice.id
				icBtn := ui.ButtonBase(c.Key("td-scr-icon-"+blk.ID+"-"+choice.id)).
					Size(34, 34).Radius(8).Center().Label(choice.label).Tooltip(choice.label).AccessSelected(sel)
				if sel {
					icBtn.Background(p.AccentContainer).Border(1, p.Accent)
				} else if icBtn.Hovered() {
					icBtn.Background(surf.RowHover).Border(0.5, surf.PopoverBorder)
				} else {
					icBtn.Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder.Alpha(0.6))
				}
				fg := tones.Secondary
				if sel {
					fg = p.Accent
				}
				icBtn.Children(func() {
					ProjectScriptIconRef(choice.id).StandardView(c, fg)
				})
				icBtn.OnClick(func() {
					st.MenusB.ScriptIcon = choice.id
				})
			}
		})
	})
}

func (ctrl *Controller) renderScriptFields(c *ui.Context, args ctrlArgs, saveScript func()) {
	t, p, tones, surf, tx, blk, st := args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.st
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.WorkspaceScriptNameLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary)
		nameBox := ui.Row(c.Key("ws-script-name-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(8).AlignItems(ui.Center)
		kit.AgentTrayFieldSurface(nameBox, t.Dark, p, tones, false, false)
		nameBox.Children(func() {
			in := ui.TextInputBase(c.Key("ws-script-name-in-"+blk.ID), &st.Branch.ScriptName).FillWidth().MinWidth(0).
				FontSize(kit.FontBody).TextColor(p.Text).Placeholder(tx.WorkspaceScriptNamePlaceholder()).
				PlaceholderColor(tones.Tertiary).Label(tx.WorkspaceScriptNameLabel())
			if in.Focused() {
				nameBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnSubmit(saveScript)
		})
	})

	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.WorkspaceScriptCommandLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary)
		cmdBox := ui.Row(c.Key("ws-script-cmd-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(8).AlignItems(ui.Center)
		kit.AgentTrayFieldSurface(cmdBox, t.Dark, p, tones, false, false)
		cmdBox.Children(func() {
			in := ui.TextInputBase(c.Key("ws-script-cmd-in-"+blk.ID), &st.Branch.ScriptCmd).FillWidth().MinWidth(0).
				Font(ctrl.host.MonoFontFamily()).FontSize(kit.FontBody).TextColor(p.Text).
				Placeholder(tx.WorkspaceScriptCommandPlaceholder()).PlaceholderColor(tones.Tertiary).
				Label(tx.WorkspaceScriptCommandLabel())
			if in.Focused() {
				cmdBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnSubmit(saveScript)
		})
	})

	ui.Column(c).FillWidth().Gap(6).Children(func() {
		renderToggleRow := func(key, label string, checked bool, onToggle func()) {
			row := ui.ButtonBase(c.Key(key)).FillWidth().Padding(5, 8).Radius(7).Gap(8).
				AlignItems(ui.Center).Label(label).AccessSelected(checked)
			if row.Hovered() {
				row.Background(surf.RowHover)
			}
			row.Children(func() {
				ui.Text(c, label).FontSize(kit.FontBody).TextColor(p.Text).Grow(1).SingleLine()
				trackCol := surf.SegmentTrackBg
				if checked {
					trackCol = p.Accent
				}
				ui.Box(c).Size(28, 16).Radius(8).Background(trackCol).Padding(2).AlignItems(ui.Center).Children(func() {
					knob := ui.Box(c).Size(12, 12).Radius(6).Background(ui.RGB(255, 255, 255))
					if checked {
						knob.Margin(0, 0, 0, 12)
					}
				})
			})
			row.OnClick(onToggle)
		}
		renderToggleRow("ws-script-wt-create-"+blk.ID, tx.WtScriptRunOnCreate(), st.MenusB.ScriptRunOnWorktreeCreate, func() {
			st.MenusB.ScriptRunOnWorktreeCreate = !st.MenusB.ScriptRunOnWorktreeCreate
			if !st.MenusB.ScriptRunOnWorktreeCreate {
				st.MenusB.ScriptAsync = false
			}
		})
		if st.MenusB.ScriptRunOnWorktreeCreate {
			renderToggleRow("ws-script-wt-async-"+blk.ID, tx.WtScriptRunAsync(), st.MenusB.ScriptAsync, func() {
				st.MenusB.ScriptAsync = !st.MenusB.ScriptAsync
			})
		}
	})

	if st.Branch.ScriptErr != "" {
		ui.Row(c).FillWidth().Padding(6, 8).Radius(8).Gap(6).AlignItems(ui.Center).
			Background(p.DangerContainer.Alpha(0.75)).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, pathfmt.ShortenHomeInText(st.Branch.ScriptErr)).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
		})
	}
}

func (ctrl *Controller) renderScriptFooter(c *ui.Context, args ctrlArgs, isEdit, disableMotion bool, saveScript func()) {
	p, tones, surf, tx, blk, st, proj := args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.proj
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if isEdit {
			delLbl := tx.WorkspaceDeleteScript()
			if st.MenusB.ScriptDeleteConfirm {
				delLbl = tx.TdScriptDeleteConfirm(st.Branch.ScriptName)
			}
			delBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "ws-script-del-" + blk.ID, Label: delLbl,
				Danger: true, Disabled: st.Branch.ScriptBusy, DisableMotion: disableMotion,
				OnClick: func() {
					if st.Branch.ScriptBusy {
						return
					}
					if !st.MenusB.ScriptDeleteConfirm {
						st.MenusB.ScriptDeleteConfirm = true
						return
					}
					next := make([]agentproto.ProjectScript, 0, len(proj.Scripts))
					for _, sc := range proj.Scripts {
						if sc.ID != st.Branch.ScriptEditID {
							next = append(next, sc)
						}
					}
					st.Branch.ScriptBusy = true
					st.Branch.ScriptErr = ""
					ctrl.host.SetProjectScripts(proj.ID, next, func(err error) {
						cur := ctrl.host.PaneState(blk.ID, false)
						if !cur.Valid() {
							return
						}
						cur.Branch.ScriptBusy = false
						if err != nil {
							cur.Branch.ScriptErr = err.Error()
						} else {
							cur.MenusB.ScriptModalOpen = false
							cur.MenusB.ScriptDeleteConfirm = false
						}
						ctrl.host.InvalidateAllWindows()
					})
				},
			})
			delBtn.Children(func() {
				kit.WSTrashIcon.StandardView(c, p.Danger)
				if st.MenusB.ScriptDeleteConfirm {
					ui.Text(c, delLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Danger).SingleLine().MaxWidth(150).Ellipsis("…")
				}
			})
		}
		ui.Box(c).Grow(1)
		cancelBtn := kit.AgentReqGhostButton(c, kit.AgentReqButtonOpts{
			Palette: p, Surface: surf,
			Key: "ws-script-cancel-" + blk.ID, Label: tx.AgentReqCancel(),
			Disabled: st.Branch.ScriptBusy, DisableMotion: disableMotion,
			OnClick: func() {
				st.Branch.ScriptErr = ""
				st.MenusB.ScriptModalOpen = false
				st.MenusB.ScriptDeleteConfirm = false
			},
		})
		cancelBtn.Children(func() {
			ui.Text(c, tx.AgentReqCancel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
		})
		canSave := strings.TrimSpace(st.Branch.ScriptName) != "" && strings.TrimSpace(st.Branch.ScriptCmd) != "" && !st.Branch.ScriptBusy
		saveLbl := tx.ServerRelaySave()
		if isEdit {
			saveLbl = tx.TdScriptSave()
		}
		saveBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
			Palette: p, Tones: tones, Surface: surf,
			Key: "ws-script-save-" + blk.ID, Label: saveLbl,
			Primary: true, Disabled: !canSave, DisableMotion: disableMotion, OnClick: saveScript,
		})
		saveBtn.Children(func() {
			label := ui.Text(c, saveLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
			if st.Branch.ScriptBusy {
				kit.SpinnerOverLabel(c, label, 11, p, disableMotion)
			}
		})
	})
}

func (ctrl *Controller) renderScriptModal(c *ui.Context, args ctrlArgs) {
	p, tones, surf, tx, blk, st := args.p, args.tones, args.surf, args.tx, args.blk, args.st
	disableMotion := ctrl.host.MotionDisabled(c)
	isEdit := st.Branch.ScriptEditID != ""
	title := tx.WorkspaceAddProjectScript()
	if isEdit {
		title = tx.WorkspaceEditScript()
	}

	dismissScript := func() {
		if !st.Branch.ScriptBusy {
			st.MenusB.ScriptModalOpen = false
			st.MenusB.ScriptDeleteConfirm = false
			st.Branch.ScriptErr = ""
		}
	}
	c.OnWindowShortcut(0, ui.KeyEscape, dismissScript)

	saveScript := func() {
		ctrl.saveScript(args, isEdit)
	}

	kit.DialogBase(c.Key("td-script-modal-bg-"+blk.ID), &st.MenusB.ScriptModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(0.36)
		backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha))
		sheet, _ := ctrl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 388)
		panel.Column().Gap(12).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().Label(title)
		ctrl.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 16, TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if ctrl.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureArgs{
			Key: "td-script-modal-" + blk.ID, Sheet: sheet, Open: &st.MenusB.ScriptModalOpen,
			OnDismiss: dismissScript, BaseAlpha: scrimAlpha, BorderColor: surf.PopoverBorder,
		}) {
			return
		}
		panel.Children(func() {
			renderCard := func() {
				card := ui.Column(c.Key("td-script-modal-card-" + blk.ID)).FillWidth().Gap(12)
				card.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).SingleLine()
						closeBtn := ui.ButtonBase(c.Key("td-script-modal-x-"+blk.ID)).Size(24, 24).Radius(6).Center().
							Label(tx.AgentReqCancel())
						if closeBtn.Hovered() {
							closeBtn.Background(p.Hover)
						}
						closeBtn.Children(func() { kit.CloseIcon.ActionView(c, tones.Secondary) })
						closeBtn.OnClick(dismissScript)
					})

					renderScriptIconPicker(c, args)
					ctrl.renderScriptFields(c, args, saveScript)
					ctrl.renderScriptFooter(c, args, isEdit, disableMotion, saveScript)
				})
			}
			if sheet {
				ui.Scroll(c.Key("td-script-modal-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(renderCard)
			} else {
				renderCard()
			}
		})
	})
}

func (ctrl *Controller) renderCommitModal(c *ui.Context, args commitModalArgs) {
	p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
	blk, st, sum := args.blk, args.st, args.sum
	disableMotion := ctrl.host.MotionDisabled(c)
	mode := prefs.NormalizeDefaultGitAction(st.Commit.GitActionMode)
	if mode == "" {
		mode = "commit_push"
	}

	dismissCommit := func() {
		if !st.Commit.GitBusy {
			st.Layout.CommitDialogOpen = false
			st.Commit.GitErr = ""
		}
	}
	c.OnWindowShortcut(0, ui.KeyEscape, dismissCommit)

	var selectedFiles []string
	for _, f := range sum.Files {
		if st.Layout.CommitExcluded == nil || !st.Layout.CommitExcluded[f.Path] {
			selectedFiles = append(selectedFiles, f.Path)
		}
	}
	onDefaultBranch := sum.Branch != "" && sum.DefaultBranch != "" && sum.Branch == sum.DefaultBranch
	runCommitAction := ctrl.buildCommitRunner(args, mode, selectedFiles)

	kit.DialogBase(c.Key("td-commit-modal-bg-"+blk.ID), &st.Layout.CommitDialogOpen, func(backdrop, panel ui.Element) {
		dialogTitle := tx.TdCommitDialogTitle()
		if mode == "create_pr" {
			dialogTitle = tx.WorkspaceGitActionCreatePR(sum.CodeHost)
		}
		scrimAlpha := float32(0.36)
		backdrop.Background(ui.RGBA(0, 0, 0, scrimAlpha))
		sheet, _ := ctrl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 432)
		panel.Column().Gap(12).Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.32)).Clip().Label(dialogTitle)
		ctrl.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 16, TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if ctrl.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureArgs{
			Key: "td-commit-modal-" + blk.ID, Sheet: sheet, Open: &st.Layout.CommitDialogOpen,
			OnDismiss: dismissCommit, BaseAlpha: scrimAlpha, BorderColor: surf.PopoverBorder,
		}) {
			return
		}
		panel.Children(func() {
			renderCard := func() {
				card := ui.Column(c.Key("td-commit-modal-card-" + blk.ID)).FillWidth().Gap(12)
				card.Children(func() {
					ui.Column(c).FillWidth().Gap(3).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
							ui.Text(c, dialogTitle).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).SingleLine()
							closeBtn := ui.ButtonBase(c.Key("td-commit-x-"+blk.ID)).Size(24, 24).Radius(6).Center().
								Label(tx.AgentReqCancel())
							if closeBtn.Hovered() {
								closeBtn.Background(p.Hover)
							}
							closeBtn.Children(func() { kit.CloseIcon.ActionView(c, tones.Secondary) })
							closeBtn.OnClick(dismissCommit)
						})
						ui.Text(c, tx.TdCommitDialogSubtitle()).FontSize(kit.FontLabel).TextColor(tones.Secondary)
					})

					ui.Row(c.Key("td-commit-branch-"+blk.ID)).FillWidth().Height(36).Padding(0, 10).Radius(9).Gap(8).
						AlignItems(ui.Center).Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder.Alpha(0.65)).Children(func() {
						kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
						brName := kit.FirstNonEmptyString(sum.Branch, "HEAD")
						ui.Text(c, brName).Font(ctrl.host.MonoFontFamily()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if onDefaultBranch {
							kit.AgentReqPillBadge(c, p.WarningContainer, ui.Color{}, p.WarningOnContainer, tx.TdCommitDefaultBranchBadge(), false)
						}
					})

					ctrl.renderCommitFilesSection(c, args, selectedFiles)
					ctrl.renderCommitMessageAndPR(c, args, mode, disableMotion)
					ctrl.renderCommitFooter(c, args, mode, len(selectedFiles), runCommitAction)
				})
			}
			if sheet {
				ui.Scroll(c.Key("td-commit-modal-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(renderCard)
			} else {
				renderCard()
			}
		})
	})
}
