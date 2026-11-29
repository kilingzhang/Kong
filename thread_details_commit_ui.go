package main

import (
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"strconv"
	"strings"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type threadDetailsCommitModalArgs struct {
	t     *ui.Theme
	p     kit.Palette
	tones agentTones
	surf  kit.AgentSurfaceSpec
	tx    locales.Messages
	blk   *UIBlock
	pv    *agentPaneView
	sid   string
	root  string
	sum   kongrpc.FSGitSummaryOutput
}

func (a *app) buildThreadDetailsCommitRunner(
	args threadDetailsCommitModalArgs,
	mode string,
	selectedFiles []string,
) func(bool) {
	pv, blk, sid, root := args.pv, args.blk, args.sid, args.root
	totalFiles := len(args.sum.Files)
	selCount := len(selectedFiles)
	return func(featureBranch bool) {
		if pv.wsGitB.wsGitBusy {
			return
		}
		pv.wsGitB.wsGitBusy = true
		pv.wsGitB.wsGitErr = ""
		in := kongrpc.FSGitActionInput{
			Path:          root,
			Action:        mode,
			Message:       strings.TrimSpace(pv.wsGitB.wsGitMsg),
			PRTitle:       strings.TrimSpace(pv.wsGitB.wsPRTitle),
			PRBase:        strings.TrimSpace(pv.wsGitB.wsPRBase),
			PRDraft:       pv.wsGitB.wsPRDraft,
			FeatureBranch: featureBranch,
		}
		if totalFiles > 0 && selCount < totalFiles {
			in.Files = selectedFiles
		} else {
			in.StageAll = true
		}
		a.execGitActionForServer(sid, in, func(out kongrpc.FSGitActionOutput, err error) {
			cur := a.agent.panes[blk.ID]
			if cur == nil {
				return
			}
			cur.wsGitB.wsGitBusy = false
			if err != nil {
				cur.wsGitB.wsGitErr = err.Error()
			} else {
				cur.wsGitB.wsGitErr = ""
				cur.wsGitB.wsGitMsg = ""
				cur.wsGitB.wsGitMsgDirty = false
				cur.wsGitB.wsPRTitle = ""
				cur.tdLayout.tdCommitExcluded = nil
				cur.tdLayout.tdCommitEditFiles = false
				cur.tdLayout.tdCommitDialogOpen = false
				cur.wsGitA.workspacePopoverOpen = false
				a.toastGitActionSuccess(out, a.msg())
			}
			a.invalidateAllWindows()
		})
	}
}

func (a *app) renderThreadDetailsCommitFilesSection(
	c *ui.Context,
	args threadDetailsCommitModalArgs,
	selectedFiles []string,
) {
	p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
	blk, pv, sum := args.blk, args.pv, args.sum
	totalFiles := len(sum.Files)
	selCount := len(selectedFiles)
	if totalFiles == 0 {
		return
	}
	ui.Column(c.Key("td-commit-files-sec-" + blk.ID)).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, tx.TdCommitFilesHeader(selCount, totalFiles)).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine()
			if !pv.tdLayout.tdCommitEditFiles && selCount == totalFiles {
				ui.Text(c, "· "+tx.TdCommitAllFilesIncluded()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
			}
			ui.Box(c).Grow(1)
			if pv.tdLayout.tdCommitEditFiles {
				allBtn := ui.ButtonBase(c.Key("td-commit-selall-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().
					Label(tx.TdCommitSelectAll())
				if allBtn.Hovered() {
					allBtn.Background(surf.RowHover)
				}
				allBtn.Children(func() {
					ui.Text(c, tx.TdCommitSelectAll()).FontSize(11).TextColor(p.Accent).SingleLine()
				})
				allBtn.OnClick(func() { pv.tdLayout.tdCommitExcluded = nil })

				clrBtn := ui.ButtonBase(c.Key("td-commit-clr-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().
					Label(tx.TdCommitClearSelection())
				if clrBtn.Hovered() {
					clrBtn.Background(surf.RowHover)
				}
				clrBtn.Children(func() {
					ui.Text(c, tx.TdCommitClearSelection()).FontSize(11).TextColor(tones.Secondary).SingleLine()
				})
				clrBtn.OnClick(func() {
					pv.tdLayout.tdCommitExcluded = make(map[string]bool, totalFiles)
					for _, f := range sum.Files {
						pv.tdLayout.tdCommitExcluded[f.Path] = true
					}
				})
			}
			editLbl := tx.TdCommitEditFiles()
			if pv.tdLayout.tdCommitEditFiles {
				editLbl = tx.TdCommitDoneFiles()
			}
			editBtn := ui.ButtonBase(c.Key("td-commit-edit-files-"+blk.ID)).Height(22).Padding(0, 8).Radius(5).Center().
				Label(editLbl).Background(surf.SegmentTrackBg)
			editBtn.Children(func() {
				ui.Text(c, editLbl).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			editBtn.OnClick(func() {
				pv.tdLayout.tdCommitEditFiles = !pv.tdLayout.tdCommitEditFiles
			})
		})

		if pv.tdLayout.tdCommitEditFiles {
			ui.Scroll(c.Key("td-commit-files-list-"+blk.ID)).FillWidth().MaxHeight(156).
				TrackScroll(&pv.tdLayout.tdCommitFilesScroll).ScrollbarAxes(false, true).
				Radius(8).Background(surf.SegmentTrackBg.Alpha(0.55)).Border(0.5, surf.PopoverBorder.Alpha(0.65)).
				Children(func() {
					ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
						for i, f := range sum.Files {
							fileItem := f
							included := pv.tdLayout.tdCommitExcluded == nil || !pv.tdLayout.tdCommitExcluded[fileItem.Path]
							row := ui.ButtonBase(c.Key("td-commit-file-"+blk.ID+"-"+strconv.Itoa(i))).
								FillWidth().Height(26).Padding(0, 8).Radius(6).Gap(7).AlignItems(ui.Center).
								Label(fileItem.Path).AccessSelected(included)
							if row.Hovered() {
								row.Background(surf.RowHover)
							}
							row.Children(func() {
								chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
								if included {
									chk.Background(p.Accent).Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
								} else {
									chk.Border(1, surf.PopoverBorder)
								}
								ui.Text(c, fileItem.Path).Font(a.monoFontFamily()).FontSize(11.5).TextColor(p.Text).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								if fileItem.Additions > 0 {
									ui.Text(c, "+"+kit.FormatGitStatCount(fileItem.Additions)).FontSize(10.5).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
								}
								if fileItem.Deletions > 0 {
									ui.Text(c, "-"+kit.FormatGitStatCount(fileItem.Deletions)).FontSize(10.5).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
								}
							})
							row.OnClick(func() {
								if pv.tdLayout.tdCommitExcluded == nil {
									pv.tdLayout.tdCommitExcluded = make(map[string]bool)
								}
								if pv.tdLayout.tdCommitExcluded[fileItem.Path] {
									delete(pv.tdLayout.tdCommitExcluded, fileItem.Path)
								} else {
									pv.tdLayout.tdCommitExcluded[fileItem.Path] = true
								}
							})
						}
					})
				})
		}
	})
}

func (a *app) renderThreadDetailsCommitMessageAndPR(
	c *ui.Context,
	args threadDetailsCommitModalArgs,
	mode string,
	disableMotion bool,
) {
	t, p, tones, surf, tx := args.t, args.p, args.tones, args.surf, args.tx
	blk, pv, sum := args.blk, args.pv, args.sum
	totalFiles := len(sum.Files)
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Children(func() {
			ui.Text(c, tx.WorkspaceGitMessageLabel()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
			ui.Text(c, tx.TdCommitOptionalBadge()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
			ui.Box(c).Grow(1)
			genBtn := ui.ButtonBase(c.Key("ws-git-gen-"+blk.ID)).Height(22).Padding(0, 7).Radius(5).Gap(4).
				AlignItems(ui.Center).Label(tx.WorkspaceGitGenerateMessage()).Disabled(pv.wsGitB.wsGitMsgGenLoading || pv.wsGitB.wsGitBusy || totalFiles == 0)
			if genBtn.Hovered() {
				genBtn.Background(surf.RowHover)
			}
			genBtn.Children(func() {
				if pv.wsGitB.wsGitMsgGenLoading {
					kit.RenderPixelOrbitSpinner(c, 10, t.Dark, p, disableMotion)
				} else {
					agentSparkIcon.StandardView(c, p.Accent)
				}
				ui.Text(c, tx.WorkspaceGitGenerateMessage()).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
			})
			genBtn.OnClick(func() {
				pv.wsGitB.wsGitMsgDirty = false
				a.requestWorkspaceCommitMessage(blk.ID, pv, args.sid, args.root)
			})
		})

		msgBox := ui.Box(c.Key("ws-git-msg-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(9)
		kit.AgentTrayFieldSurface(msgBox, t.Dark, p, tones, false, false)
		msgBox.Children(func() {
			in := ui.TextAreaBase(c.Key("ws-git-msg-in-"+blk.ID), &pv.wsGitB.wsGitMsg).
				FillWidth().MinWidth(0).Lines(3, 5).
				FontSize(12.5).TextColor(p.Text).
				Placeholder(tx.TdCommitLeaveEmptyAuto()).PlaceholderColor(tones.Tertiary).
				Label(tx.WorkspaceGitMessageLabel())
			if in.Focused() {
				msgBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnChange(func() {
				pv.wsGitB.wsGitMsgDirty = true
			})
		})
	})

	if mode != "create_pr" {
		return
	}
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, tx.WorkspaceGitPRTitleLabel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
		prTitleBox := ui.Row(c.Key("ws-pr-title-box-"+blk.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center)
		kit.AgentTrayFieldSurface(prTitleBox, t.Dark, p, tones, false, false)
		prTitleBox.Children(func() {
			in := ui.TextInputBase(c.Key("ws-pr-title-in-"+blk.ID), &pv.wsGitB.wsPRTitle).FillWidth().MinWidth(0).
				FontSize(12.5).TextColor(p.Text).Placeholder(tx.WorkspaceGitPRTitlePlaceholder()).
				PlaceholderColor(tones.Tertiary).Label(tx.WorkspaceGitPRTitleLabel())
			if in.Focused() {
				prTitleBox.Border(1, surf.ComposerFocusEdge)
			}
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			prBaseBox := ui.Row(c.Key("ws-pr-base-box-"+blk.ID)).Grow(1).MinWidth(0).Padding(6, 9).Radius(8).AlignItems(ui.Center)
			kit.AgentTrayFieldSurface(prBaseBox, t.Dark, p, tones, false, false)
			prBaseBox.Children(func() {
				ui.TextInputBase(c.Key("ws-pr-base-in-"+blk.ID), &pv.wsGitB.wsPRBase).FillWidth().MinWidth(0).
					FontSize(12).TextColor(p.Text).Placeholder(sum.DefaultBranch).PlaceholderColor(tones.Tertiary).
					Label(tx.WorkspaceGitPRBaseLabel())
			})
			draftBtn := ui.ButtonBase(c.Key("ws-pr-draft-"+blk.ID)).Height(26).Padding(0, 8).Radius(6).Gap(5).
				AlignItems(ui.Center).Shrink(0).Label(tx.WorkspaceGitPRDraft()).AccessSelected(pv.wsGitB.wsPRDraft)
			draftBtn.Children(func() {
				box := ui.Box(c).Size(14, 14).Radius(4).Center()
				if pv.wsGitB.wsPRDraft {
					box.Background(p.Accent).Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
				} else {
					box.Border(1, surf.PopoverBorder)
				}
				ui.Text(c, tx.WorkspaceGitPRDraft()).FontSize(12).TextColor(tones.Secondary).SingleLine()
			})
			draftBtn.OnClick(func() { pv.wsGitB.wsPRDraft = !pv.wsGitB.wsPRDraft })
		})
	})
}

func (a *app) renderThreadDetailsCommitFooter(
	c *ui.Context,
	args threadDetailsCommitModalArgs,
	mode string,
	selCount int,
	runCommitAction func(bool),
) {
	t, p, tones, surf, tx := args.t, args.p, args.tones, args.surf, args.tx
	blk, pv, sum := args.blk, args.pv, args.sum
	disableMotion := a.agentMotionDisabled(c)
	totalFiles := len(sum.Files)
	onDefaultBranch := sum.Branch != "" && sum.DefaultBranch != "" && sum.Branch == sum.DefaultBranch

	if pv.wsGitB.wsGitErr != "" {
		ui.Row(c).FillWidth().Padding(6, 8).Radius(8).Gap(6).AlignItems(ui.Center).
			Background(p.DangerContainer.Alpha(0.75)).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, pathfmt.ShortenHomeInText(pv.wsGitB.wsGitErr)).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
		})
	}

	canRun := !pv.wsGitB.wsGitBusy
	switch mode {
	case "commit":
		canRun = canRun && selCount > 0
	case "commit_push":
		canRun = canRun && (selCount > 0 || (totalFiles == 0 && (sum.Ahead > 0 || sum.Upstream == "")))
	case "create_pr":
		canRun = canRun && sum.HasGH
	}

	ui.Row(c).FillWidth().Justify(ui.End).Gap(8).AlignItems(ui.Center).Children(func() {
		cancelBtn := kit.AgentReqGhostButton(c, kit.AgentReqButtonOpts{
			Palette: p, Surface: surf,
			Key: "ws-git-cancel-" + blk.ID, Label: tx.AgentReqCancel(),
			Disabled: pv.wsGitB.wsGitBusy, DisableMotion: disableMotion,
			OnClick: func() {
				pv.wsGitB.wsGitErr = ""
				pv.tdLayout.tdCommitDialogOpen = false
			},
		})
		cancelBtn.Children(func() {
			ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})

		if onDefaultBranch && (mode == "commit" || mode == "commit_push") && selCount > 0 {
			newBrBtn := kit.AgentReqGhostButton(c, kit.AgentReqButtonOpts{
				Palette: p, Surface: surf,
				Key: "td-commit-new-branch-" + blk.ID, Label: tx.TdCommitOnNewBranch(),
				Disabled: !canRun, DisableMotion: disableMotion,
				OnClick: func() { runCommitAction(true) },
			})
			newBrBtn.Background(surf.SegmentTrackBg).Padding(0, 10).Children(func() {
				ui.Text(c, tx.TdCommitOnNewBranch()).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine()
			})
		}

		submitLbl := a.gitActionLabel(tx, mode)
		if pv.wsGitB.wsGitBusy {
			submitLbl = tx.WorkspaceGitRunning()
		}
		submitBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
			Palette: p, Tones: tones, Surface: surf,
			Key: "ws-git-submit-" + blk.ID, Label: submitLbl,
			Primary: true, Disabled: !canRun, DisableMotion: disableMotion,
			OnClick: func() { runCommitAction(false) },
		})
		submitBtn.Children(func() {
			if pv.wsGitB.wsGitBusy {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
			}
			ui.Text(c, submitLbl).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
		})
	})
}
