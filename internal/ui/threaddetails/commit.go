package threaddetails

import (
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

type commitModalArgs struct {
	t     *ui.Theme
	p     kit.Palette
	tones kit.AgentTones
	surf  kit.AgentSurfaceSpec
	tx    locales.Messages
	blk   BlockRef
	st    PaneState
	sid   string
	root  string
	sum   kongrpc.FSGitSummaryOutput
}

func (ctrl *Controller) buildCommitRunner(
	args commitModalArgs,
	mode string,
	selectedFiles []string,
) func(bool) {
	st, blk, sid, root := args.st, args.blk, args.sid, args.root
	totalFiles := len(args.sum.Files)
	selCount := len(selectedFiles)
	return func(featureBranch bool) {
		if st.Commit.GitBusy {
			return
		}
		st.Commit.GitBusy = true
		st.Commit.GitErr = ""
		in := kongrpc.FSGitActionInput{
			Path:          root,
			Action:        mode,
			Message:       strings.TrimSpace(st.Commit.GitMsg),
			PRTitle:       strings.TrimSpace(st.Commit.PRTitle),
			PRBase:        strings.TrimSpace(st.Commit.PRBase),
			PRDraft:       st.Commit.PRDraft,
			FeatureBranch: featureBranch,
		}
		if totalFiles > 0 && selCount < totalFiles {
			in.Files = selectedFiles
		} else {
			in.StageAll = true
		}
		ctrl.host.ExecGitActionForServer(sid, in, func(out kongrpc.FSGitActionOutput, err error) {
			cur := ctrl.host.PaneState(blk.ID, false)
			if !cur.Valid() {
				return
			}
			cur.Commit.GitBusy = false
			if err != nil {
				cur.Commit.GitErr = err.Error()
			} else {
				cur.Commit.GitErr = ""
				cur.Commit.GitMsg = ""
				cur.Commit.GitMsgDirty = false
				cur.Commit.PRTitle = ""
				cur.Layout.CommitExcluded = nil
				cur.Layout.CommitEditFiles = false
				cur.Layout.CommitDialogOpen = false
				cur.Branch.WorkspacePopoverOpen = false
				ctrl.host.ToastGitActionSuccess(out, ctrl.host.Messages())
			}
			ctrl.host.InvalidateAllWindows()
		})
	}
}

func (ctrl *Controller) renderCommitFilesSection(
	c *ui.Context,
	args commitModalArgs,
	selectedFiles []string,
) {
	p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
	blk, st, sum := args.blk, args.st, args.sum
	totalFiles := len(sum.Files)
	selCount := len(selectedFiles)
	if totalFiles == 0 {
		return
	}
	ui.Column(c.Key("td-commit-files-sec-" + blk.ID)).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, tx.TdCommitFilesHeader(selCount, totalFiles)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
			if !st.Layout.CommitEditFiles && selCount == totalFiles {
				ui.Text(c, "· "+tx.TdCommitAllFilesIncluded()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine()
			}
			ui.Box(c).Grow(1)
			if st.Layout.CommitEditFiles {
				allBtn := ui.ButtonBase(c.Key("td-commit-selall-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().
					Label(tx.TdCommitSelectAll())
				if allBtn.Hovered() {
					allBtn.Background(surf.RowHover)
				}
				allBtn.Children(func() {
					ui.Text(c, tx.TdCommitSelectAll()).FontSize(kit.FontCaption).TextColor(p.Accent).SingleLine()
				})
				allBtn.OnClick(func() { st.Layout.CommitExcluded = nil })

				clrBtn := ui.ButtonBase(c.Key("td-commit-clr-"+blk.ID)).Height(22).Padding(0, 6).Radius(5).Center().
					Label(tx.TdCommitClearSelection())
				if clrBtn.Hovered() {
					clrBtn.Background(surf.RowHover)
				}
				clrBtn.Children(func() {
					ui.Text(c, tx.TdCommitClearSelection()).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine()
				})
				clrBtn.OnClick(func() {
					st.Layout.CommitExcluded = make(map[string]bool, totalFiles)
					for _, f := range sum.Files {
						st.Layout.CommitExcluded[f.Path] = true
					}
				})
			}
			editLbl := tx.TdCommitEditFiles()
			if st.Layout.CommitEditFiles {
				editLbl = tx.TdCommitDoneFiles()
			}
			editBtn := ui.ButtonBase(c.Key("td-commit-edit-files-"+blk.ID)).Height(22).Padding(0, 8).Radius(5).Center().
				Label(editLbl).Background(surf.SegmentTrackBg)
			editBtn.Children(func() {
				ui.Text(c, editLbl).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			})
			editBtn.OnClick(func() {
				st.Layout.CommitEditFiles = !st.Layout.CommitEditFiles
			})
		})

		if st.Layout.CommitEditFiles {
			ui.Scroll(c.Key("td-commit-files-list-"+blk.ID)).FillWidth().MaxHeight(156).
				TrackScroll(&st.Layout.CommitFilesScroll).ScrollbarAxes(false, true).
				Radius(8).Background(surf.SegmentTrackBg.Alpha(0.55)).Border(0.5, surf.PopoverBorder.Alpha(0.65)).
				Children(func() {
					ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
						for i, f := range sum.Files {
							fileItem := f
							included := st.Layout.CommitExcluded == nil || !st.Layout.CommitExcluded[fileItem.Path]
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
								ui.Text(c, fileItem.Path).Font(ctrl.host.MonoFontFamily()).FontSize(kit.FontLabel).TextColor(p.Text).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								if fileItem.Additions > 0 {
									ui.Text(c, "+"+kit.FormatGitStatCount(fileItem.Additions)).FontSize(kit.FontCaption).TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
								}
								if fileItem.Deletions > 0 {
									ui.Text(c, "-"+kit.FormatGitStatCount(fileItem.Deletions)).FontSize(kit.FontCaption).TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
								}
							})
							row.OnClick(func() {
								if st.Layout.CommitExcluded == nil {
									st.Layout.CommitExcluded = make(map[string]bool)
								}
								if st.Layout.CommitExcluded[fileItem.Path] {
									delete(st.Layout.CommitExcluded, fileItem.Path)
								} else {
									st.Layout.CommitExcluded[fileItem.Path] = true
								}
							})
						}
					})
				})
		}
	})
}

func (ctrl *Controller) renderCommitMessageAndPR(
	c *ui.Context,
	args commitModalArgs,
	mode string,
	disableMotion bool,
) {
	t, p, tones, surf, tx := args.t, args.p, args.tones, args.surf, args.tx
	blk, st, sum := args.blk, args.st, args.sum
	totalFiles := len(sum.Files)
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Children(func() {
			ui.Text(c, tx.WorkspaceGitMessageLabel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			ui.Text(c, tx.TdCommitOptionalBadge()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine()
			ui.Box(c).Grow(1)
			genBtn := ui.ButtonBase(c.Key("ws-git-gen-"+blk.ID)).Height(22).Padding(0, 7).Radius(5).Gap(4).
				AlignItems(ui.Center).Label(tx.WorkspaceGitGenerateMessage()).Disabled(st.Commit.GitMsgGenLoading || st.Commit.GitBusy || totalFiles == 0)
			if genBtn.Hovered() {
				genBtn.Background(surf.RowHover)
			}
			genBtn.Children(func() {
				if st.Commit.GitMsgGenLoading {
					kit.RenderPixelOrbitSpinner(c, 10, t.Dark, p, disableMotion)
				} else {
					ctrl.host.SparkIcon().StandardView(c, p.Accent)
				}
				ui.Text(c, tx.WorkspaceGitGenerateMessage()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
			})
			genBtn.OnClick(func() {
				st.Commit.GitMsgDirty = false
				ctrl.requestWorkspaceCommitMessage(blk.ID, st, args.sid, args.root)
			})
		})

		msgBox := ui.Box(c.Key("ws-git-msg-box-"+blk.ID)).FillWidth().Padding(7, 10).Radius(9)
		kit.AgentTrayFieldSurface(msgBox, t.Dark, p, tones, false, false)
		msgBox.Children(func() {
			in := ui.TextAreaBase(c.Key("ws-git-msg-in-"+blk.ID), &st.Commit.GitMsg).
				FillWidth().MinWidth(0).Lines(3, 5).
				FontSize(kit.FontBody).TextColor(p.Text).
				Placeholder(tx.TdCommitLeaveEmptyAuto()).PlaceholderColor(tones.Tertiary).
				Label(tx.WorkspaceGitMessageLabel())
			if in.Focused() {
				msgBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnChange(func() {
				st.Commit.GitMsgDirty = true
			})
		})
	})

	if mode != "create_pr" {
		return
	}
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, tx.WorkspaceGitPRTitleLabel(sum.CodeHost)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary)
		prTitleBox := ui.Row(c.Key("ws-pr-title-box-"+blk.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center)
		kit.AgentTrayFieldSurface(prTitleBox, t.Dark, p, tones, false, false)
		prTitleBox.Children(func() {
			in := ui.TextInputBase(c.Key("ws-pr-title-in-"+blk.ID), &st.Commit.PRTitle).FillWidth().MinWidth(0).
				FontSize(kit.FontBody).TextColor(p.Text).Placeholder(tx.WorkspaceGitPRTitlePlaceholder(sum.CodeHost)).
				PlaceholderColor(tones.Tertiary).Label(tx.WorkspaceGitPRTitleLabel(sum.CodeHost))
			if in.Focused() {
				prTitleBox.Border(1, surf.ComposerFocusEdge)
			}
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			prBaseBox := ui.Row(c.Key("ws-pr-base-box-"+blk.ID)).Grow(1).MinWidth(0).Padding(6, 9).Radius(8).AlignItems(ui.Center)
			kit.AgentTrayFieldSurface(prBaseBox, t.Dark, p, tones, false, false)
			prBaseBox.Children(func() {
				ui.TextInputBase(c.Key("ws-pr-base-in-"+blk.ID), &st.Commit.PRBase).FillWidth().MinWidth(0).
					FontSize(kit.FontLabel).TextColor(p.Text).Placeholder(sum.DefaultBranch).PlaceholderColor(tones.Tertiary).
					Label(tx.WorkspaceGitPRBaseLabel())
			})
			draftBtn := ui.ButtonBase(c.Key("ws-pr-draft-"+blk.ID)).Height(26).Padding(0, 8).Radius(6).Gap(5).
				AlignItems(ui.Center).Shrink(0).Label(tx.WorkspaceGitPRDraft()).AccessSelected(st.Commit.PRDraft)
			draftBtn.Children(func() {
				box := ui.Box(c).Size(14, 14).Radius(4).Center()
				if st.Commit.PRDraft {
					box.Background(p.Accent).Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
				} else {
					box.Border(1, surf.PopoverBorder)
				}
				ui.Text(c, tx.WorkspaceGitPRDraft()).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine()
			})
			draftBtn.OnClick(func() { st.Commit.PRDraft = !st.Commit.PRDraft })
		})
	})
}

func (ctrl *Controller) renderCommitFooter(
	c *ui.Context,
	args commitModalArgs,
	mode string,
	selCount int,
	runCommitAction func(bool),
) {
	t, p, tones, surf, tx := args.t, args.p, args.tones, args.surf, args.tx
	blk, st, sum := args.blk, args.st, args.sum
	disableMotion := ctrl.host.MotionDisabled(c)
	totalFiles := len(sum.Files)
	onDefaultBranch := sum.Branch != "" && sum.DefaultBranch != "" && sum.Branch == sum.DefaultBranch

	if st.Commit.GitErr != "" {
		ui.Row(c).FillWidth().Padding(6, 8).Radius(8).Gap(6).AlignItems(ui.Center).
			Background(p.DangerContainer.Alpha(0.75)).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, pathfmt.ShortenHomeInText(st.Commit.GitErr)).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
		})
	}

	canRun := !st.Commit.GitBusy
	switch mode {
	case "commit":
		canRun = canRun && selCount > 0
	case "commit_push":
		canRun = canRun && (selCount > 0 || (totalFiles == 0 && (sum.Ahead > 0 || sum.Upstream == "")))
	case "create_pr":
		canRun = canRun && sum.HasHostTool
	}

	ui.Row(c).FillWidth().Justify(ui.End).Gap(8).AlignItems(ui.Center).Children(func() {
		cancelBtn := kit.AgentReqGhostButton(c, kit.AgentReqButtonOpts{
			Palette: p, Surface: surf,
			Key: "ws-git-cancel-" + blk.ID, Label: tx.AgentReqCancel(),
			Disabled: st.Commit.GitBusy, DisableMotion: disableMotion,
			OnClick: func() {
				st.Commit.GitErr = ""
				st.Layout.CommitDialogOpen = false
			},
		})
		cancelBtn.Children(func() {
			ui.Text(c, tx.AgentReqCancel()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
		})

		if onDefaultBranch && (mode == "commit" || mode == "commit_push") && selCount > 0 {
			newBrBtn := kit.AgentReqGhostButton(c, kit.AgentReqButtonOpts{
				Palette: p, Surface: surf,
				Key: "td-commit-new-branch-" + blk.ID, Label: tx.TdCommitOnNewBranch(),
				Disabled: !canRun, DisableMotion: disableMotion,
				OnClick: func() { runCommitAction(true) },
			})
			newBrBtn.Background(surf.SegmentTrackBg).Padding(0, 10).Children(func() {
				ui.Text(c, tx.TdCommitOnNewBranch()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			})
		}

		submitLbl := GitActionLabel(tx, mode, sum.CodeHost)
		if st.Commit.GitBusy {
			submitLbl = tx.WorkspaceGitRunning()
		}
		submitBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
			Palette: p, Tones: tones, Surface: surf,
			Key: "ws-git-submit-" + blk.ID, Label: submitLbl,
			Primary: true, Disabled: !canRun, DisableMotion: disableMotion,
			OnClick: func() { runCommitAction(false) },
		})
		submitBtn.Children(func() {
			if st.Commit.GitBusy {
				kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
			}
			ui.Text(c, submitLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
		})
	})
}
