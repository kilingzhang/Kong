package threaddetails

import (
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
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

func (ctrl *Controller) renderModals(args ctrlArgs) {
	st := live.Of(args.st)
	live.Show(func() bool { return st().Valid() }, func() {
		if live.Read(func() bool { return st().MenusB.ScriptModalOpen && args.hasProj() }) {
			ctrl.renderScriptModal(args)
		}
		if live.Read(func() bool { return st().Layout.CommitDialogOpen }) {
			ctrl.renderCommitModal(live.Read(func() commitModalArgs {
				return commitModalArgs{
					t: args.t, p: args.p, tones: args.tones, surf: args.surf, tx: args.tx,
					blk: args.blk(), st: st, sid: args.sid, root: args.root, sum: args.sum,
				}
			}))
		}
	})
}

func (ctrl *Controller) saveScript(args ctrlArgs, isEdit bool) {
	tx, blk, st, proj := args.tx, args.blk(), args.st(), args.proj()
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

func renderScriptIconPicker(args ctrlArgs) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text(tx.TdScriptIconLabel()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary))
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
			curIcon := live.Of(func() string { return agentproto.NormalizeProjectScriptIcon(st.MenusB.ScriptIcon) })
			ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				for _, ch := range iconChoices {
					choice := ch
					sel := live.Of(func() bool { return curIcon() == choice.id })
					icBtn := ui.ButtonBase().Key("td-scr-icon-"+blk().ID+"-"+choice.id).
						Style(s.Width(34), s.Height(34), s.Radius(8), s.Align(s.Center), s.Justify(s.Center)).Label(choice.label).Tooltip(choice.label).AccessSelected(sel)
					icBtn.Style(s.When(sel, s.Background(p.AccentContainer), s.BorderWidth(1), s.BorderColor(p.Accent)))
					icBtn.Style(s.When(live.Of(func() bool { return !sel() }), s.Background(surf.SegmentTrackBg), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder.Alpha(0.6))))
					icBtn.Style(s.When(live.Of(func() bool { return !sel() }), s.Hover(s.Background(surf.RowHover), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder))))
					fg := live.Of(func() s.Color {
						if sel() {
							return p.Accent
						}
						return tones.Secondary
					})
					icBtn.Children(func() {
						ProjectScriptIconRef(choice.id).StandardView(fg)
					})
					icBtn.OnClick(func() {
						st.MenusB.ScriptIcon = choice.id
					})
				}
			})
		})
	})
}

func (ctrl *Controller) renderScriptFields(args ctrlArgs, saveScript func()) {
	live.View(func() {
		t := args.t
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text(tx.WorkspaceScriptNameLabel()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary))
			nameBox := ui.Row().Key("ws-script-name-box-"+blk().ID).Style(s.Width(s.Fill), s.Padding(7, 10), s.Radius(8), s.Align(s.Center))
			kit.AgentTrayFieldSurface(nameBox, t.Dark, p, tones)
			nameBox.Children(func() {
				in := ui.TextInputBase(live.Field(func() *string { return &st.Branch.ScriptName }))
				in.
					Placeholder(tx.WorkspaceScriptNamePlaceholder()).Key("ws-script-name-in-"+blk().ID).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary)).Label(tx.WorkspaceScriptNameLabel())
				nameBox.Style(live.Style(func() s.Attr {
					if in.Focused() {
						return s.Of(s.BorderWidth(1), s.BorderColor(surf.ComposerFocusEdge))
					}
					return s.Of()
				}))
				in.OnSubmit(saveScript)
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text(tx.WorkspaceScriptCommandLabel()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary))
			cmdBox := ui.Row().Key("ws-script-cmd-box-"+blk().ID).Style(s.Width(s.Fill), s.Padding(7, 10), s.Radius(8), s.Align(s.Center))
			kit.AgentTrayFieldSurface(cmdBox, t.Dark, p, tones)
			cmdBox.Children(func() {
				in := kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &st.Branch.ScriptCmd })))
				in.
					Placeholder(tx.WorkspaceScriptCommandPlaceholder()).Key("ws-script-cmd-in-"+blk().ID).Style(s.Width(s.Fill), s.MinWidth(0), live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary)).
					Label(tx.WorkspaceScriptCommandLabel())
				cmdBox.Style(live.Style(func() s.Attr {
					if in.Focused() {
						return s.Of(s.BorderWidth(1), s.BorderColor(surf.ComposerFocusEdge))
					}
					return s.Of()
				}))
				in.OnSubmit(saveScript)
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			renderToggleRow := func(key, label string, checked bool, onToggle func()) {
				row := ui.ButtonBase().Key(key).Style(s.Width(s.Fill), s.Padding(5, 8), s.Radius(7), s.Gap(8), s.Align(s.Center)).Label(label).AccessSelected(checked)
				row.Style(s.Hover(s.Background(surf.RowHover)))
				row.Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
					trackCol := surf.SegmentTrackBg
					if checked {
						trackCol = p.Accent
					}
					ui.Box().Style(s.Width(28), s.Height(16), s.Radius(8), s.Background(trackCol), s.Padding(2), s.Align(s.Center)).Children(func() {
						knob := ui.Box().Style(s.Width(12), s.Height(12), s.Radius(6), s.Background(s.RGB(255, 255, 255)))
						if checked {
							knob.Style(s.Margin(0, 0, 0, 12))
						}
					})
				})
				row.OnClick(onToggle)
			}
			live.View(func() {
				renderToggleRow(live.Read(func() string { return "ws-script-wt-create-" + blk().ID }), tx.WtScriptRunOnCreate(), live.Read(func() bool { return st.MenusB.ScriptRunOnWorktreeCreate }), func() {
					st.MenusB.ScriptRunOnWorktreeCreate = !st.MenusB.ScriptRunOnWorktreeCreate
					if !st.MenusB.ScriptRunOnWorktreeCreate {
						st.MenusB.ScriptAsync = false
					}
				})
			})
			live.Show(func() bool { return st.MenusB.ScriptRunOnWorktreeCreate }, func() {
				live.View(func() {
					renderToggleRow(live.Read(func() string { return "ws-script-wt-async-" + blk().ID }), tx.WtScriptRunAsync(), live.Read(func() bool { return st.MenusB.ScriptAsync }), func() {
						st.MenusB.ScriptAsync = !st.MenusB.ScriptAsync
					})
				})
			})
		})

		live.Show(func() bool { return st.Branch.ScriptErr != "" }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(8), s.Gap(6), s.Align(s.Center), s.Background(p.DangerContainer.Alpha(0.75))).Children(func() {
				kit.StatusErrorIcon.StandardView(p.Danger).Style(s.NoShrink(true))
				ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(st.Branch.ScriptErr) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.DangerOnContainer), s.Grow(1), s.MinWidth(0)).Selectable()
			})
		})
	})
}

func (ctrl *Controller) renderScriptFooter(args ctrlArgs, isEdit, disableMotion bool, saveScript func()) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		proj := live.Of(args.proj)
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			if isEdit {
				delLbl := live.Of(func() string {
					if st.MenusB.ScriptDeleteConfirm {
						return tx.TdScriptDeleteConfirm(st.Branch.ScriptName)
					}
					return tx.WorkspaceDeleteScript()
				})
				delBtn := kit.AgentReqActionButton(kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: live.Read(func() string { return "ws-script-del-" + blk().ID }), Label: live.Read(delLbl),
					Danger: true, Disabled: live.Read(func() bool { return st.Branch.ScriptBusy }), OnClick: func() {
						if st.Branch.ScriptBusy {
							return
						}
						if !st.MenusB.ScriptDeleteConfirm {
							st.MenusB.ScriptDeleteConfirm = true
							return
						}
						next := make([]agentproto.ProjectScript, 0, len(proj().Scripts))
						for _, sc := range proj().Scripts {
							if sc.ID != st.Branch.ScriptEditID {
								next = append(next, sc)
							}
						}
						st.Branch.ScriptBusy = true
						st.Branch.ScriptErr = ""
						ctrl.host.SetProjectScripts(proj().ID, next, func(err error) {
							cur := ctrl.host.PaneState(blk().ID, false)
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
					kit.WSTrashIcon.StandardView(p.Danger)
					live.Show(func() bool { return st.MenusB.ScriptDeleteConfirm }, func() {
						ui.Text(delLbl).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Danger), s.SingleLine(true), s.MaxWidth(150), s.Ellipsis("…"))
					})
				})
			}
			ui.Box().Style(s.Grow(1))
			cancelBtn := kit.AgentReqGhostButton(kit.AgentReqButtonOpts{
				Palette: p, Surface: surf,
				Key: live.Read(func() string { return "ws-script-cancel-" + blk().ID }), Label: tx.AgentReqCancel(),
				Disabled: live.Read(func() bool { return st.Branch.ScriptBusy }), OnClick: func() {
					st.Branch.ScriptErr = ""
					st.MenusB.ScriptModalOpen = false
					st.MenusB.ScriptDeleteConfirm = false
				},
			})
			cancelBtn.Children(func() {
				ui.Text(tx.AgentReqCancel()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.SingleLine(true))
			})
			canSave := live.Of(func() bool {
				return strings.TrimSpace(st.Branch.ScriptName) != "" && strings.TrimSpace(st.Branch.ScriptCmd) != "" && !st.Branch.ScriptBusy
			})
			saveLbl := tx.ServerRelaySave()
			if isEdit {
				saveLbl = tx.TdScriptSave()
			}
			saveBtn := kit.AgentReqActionButton(live.Read(func() kit.AgentReqButtonOpts {
				return kit.AgentReqButtonOpts{
					Palette: p, Tones: tones, Surface: surf,
					Key: "ws-script-save-" + blk().ID, Label: saveLbl,
					Primary: true, Disabled: !canSave(), OnClick: saveScript,
				}
			}))
			saveBtn.Children(func() {
				label := ui.Text(saveLbl).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.AccentOnSolid), s.SingleLine(true))
				live.Show(func() bool { return st.Branch.ScriptBusy }, func() {
					kit.SpinnerOverLabel(label, 11, p, func() bool { return disableMotion })
				})
			})
		})
	})
}

func (ctrl *Controller) renderScriptModal(args ctrlArgs) {
	live.View(func() {
		p := args.p
		tones := args.tones
		surf := args.surf
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		disableMotion := kit.MotionContextDisabled()
		isEdit := live.Of(func() bool { return st.Branch.ScriptEditID != "" })
		title := live.Of(func() string {
			if isEdit() {
				return tx.WorkspaceEditScript()
			}
			return tx.WorkspaceAddProjectScript()
		})

		dismissScript := func() {
			if !st.Branch.ScriptBusy {
				st.MenusB.ScriptModalOpen = false
				st.MenusB.ScriptDeleteConfirm = false
				st.Branch.ScriptErr = ""
			}
		}
		ui.Shortcut(0, ui.KeyEscape, dismissScript)

		saveScript := func() {
			ctrl.saveScript(args, isEdit())
		}

		scrimAlpha := float32(0.36)
		kit.Dialog(live.Field(func() *bool { return &st.MenusB.ScriptModalOpen }), live.Read(func() kit.DialogOpts {
			return kit.DialogOpts{
				Key: "td-script-modal-" + blk().ID, Title: title(),
				Width: 388, Radius: 16, Top: 18, Side: 18, Bottom: 18, Gap: 12,
				Ground: surf.PopoverBg, Edge: surf.PopoverBorder, Shade: scrimAlpha, Shadow: kit.DialogShadow(0.32),
				Shut: dismissScript,
			}
		}), func(_ ui.Element, room kit.DialogRoom) {
			live.View(func() {
				renderCard := func() {
					live.View(func() {
						card := ui.Column().Key("td-script-modal-card-"+blk().ID).Style(s.Width(s.Fill), s.Gap(12))
						card.Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
								ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
								closeBtn := ui.ButtonBase().Key("td-script-modal-x-"+blk().ID).Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center)).
									Label(tx.AgentReqCancel())
								closeBtn.Style(s.Hover(s.Background(p.Hover)))
								closeBtn.Children(func() { kit.CloseIcon.ActionView(tones.Secondary) })
								closeBtn.OnClick(dismissScript)
							})

							renderScriptIconPicker(args)
							ctrl.renderScriptFields(args, saveScript)
							live.View(func() {
								ctrl.renderScriptFooter(args, live.Read(isEdit), disableMotion, saveScript)
							})
						})
					})
				}
				if room.Sheet {
					ui.ScrollView().Key("td-script-modal-scroll-"+blk().ID).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(renderCard)
				} else {
					renderCard()
				}
			})
		})

	})
}

func (ctrl *Controller) renderCommitModal(args commitModalArgs) {
	live.View(func() {
		p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
		blk := args.blk
		st := live.Read(args.st)
		sum := live.Of(args.sum)
		disableMotion := kit.MotionContextDisabled()
		mode := live.Of(func() string {
			st := args.st()
			mode := prefs.NormalizeDefaultGitAction(st.Commit.GitActionMode)
			if mode == "" {
				mode = "commit_push"
			}
			return mode
		})

		dismissCommit := func() {
			if !st.Commit.GitBusy {
				st.Layout.CommitDialogOpen = false
				st.Commit.GitErr = ""
			}
		}
		ui.Shortcut(0, ui.KeyEscape, dismissCommit)

		selectedFiles := live.Of(func() []string {
			st := args.st()
			var selectedFiles []string
			for _, f := range sum().Files {
				if st.Layout.CommitExcluded == nil || !st.Layout.CommitExcluded[f.Path] {
					selectedFiles = append(selectedFiles, f.Path)
				}
			}
			return selectedFiles
		})
		onDefaultBranch := live.Of(func() bool {
			return sum().Branch != "" && sum().DefaultBranch != "" && sum().Branch == sum().DefaultBranch
		})
		runCommitAction := live.Read(func() func(bool) { return ctrl.buildCommitRunner(args, mode(), selectedFiles()) })

		dialogTitle := live.Of(func() string {
			if mode() == "create_pr" {
				return tx.WorkspaceGitActionCreatePR(sum().CodeHost)
			}
			return tx.TdCommitDialogTitle()
		})
		scrimAlpha := float32(0.36)
		kit.Dialog(live.Field(func() *bool { return &st.Layout.CommitDialogOpen }), live.Read(func() kit.DialogOpts {
			return kit.DialogOpts{
				Key: "td-commit-modal-" + blk.ID, Title: dialogTitle(),
				Width: 432, Radius: 16, Top: 18, Side: 18, Bottom: 18, Gap: 12,
				Ground: surf.PopoverBg, Edge: surf.PopoverBorder, Shade: scrimAlpha, Shadow: kit.DialogShadow(0.32),
				Shut: dismissCommit,
			}
		}), func(_ ui.Element, room kit.DialogRoom) {
			renderCard := func() {
				live.View(func() {
					card := ui.Column().Key("td-commit-modal-card-"+blk.ID).Style(s.Width(s.Fill), s.Gap(12))
					card.Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
								ui.Text(dialogTitle).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
								closeBtn := ui.ButtonBase().Key("td-commit-x-"+blk.ID).Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center)).
									Label(tx.AgentReqCancel())
								closeBtn.Style(s.Hover(s.Background(p.Hover)))
								closeBtn.Children(func() { kit.CloseIcon.ActionView(tones.Secondary) })
								closeBtn.OnClick(dismissCommit)
							})
							ui.Text(tx.TdCommitDialogSubtitle()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary))
						})

						ui.Row().Key("td-commit-branch-"+blk.ID).Style(s.Width(s.Fill), s.Height(36), s.Padding(0, 10), s.Radius(9), s.Gap(8), s.Align(s.Center), s.Background(surf.SegmentTrackBg), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder.Alpha(0.65))).Children(func() {
							kit.AgentBranchIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
							brName := live.Of(func() string { return kit.FirstNonEmptyString(sum().Branch, "HEAD") })
							ui.Text(brName).Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
							live.Show(onDefaultBranch, func() {
								kit.AgentReqPillBadge(p.WarningContainer, s.Color{}, p.WarningOnContainer, tx.TdCommitDefaultBranchBadge(), false)
							})
						})

						ctrl.renderCommitFilesSection(args, live.Read(selectedFiles))
						ctrl.renderCommitMessageAndPR(args, mode, disableMotion)
						live.View(func() {
							ctrl.renderCommitFooter(args, live.Read(mode), live.Read(func() int { return len(selectedFiles()) }), runCommitAction)
						})
					})
				})
			}
			if room.Sheet {
				ui.ScrollView().Key("td-commit-modal-scroll-"+blk.ID).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(renderCard)
			} else {
				renderCard()
			}
		})

	})
}
