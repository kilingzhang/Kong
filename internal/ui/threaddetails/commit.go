package threaddetails

import (
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

type commitModalArgs struct {
	t     *ui.Theme
	p     kit.Palette
	tones kit.AgentTones
	surf  kit.AgentSurfaceSpec
	tx    locales.Messages
	blk   BlockRef
	st    func() PaneState
	sid   string
	root  func() string
	sum   func() kongrpc.FSGitSummaryOutput
}

func (ctrl *Controller) buildCommitRunner(
	args commitModalArgs,
	mode string,
	selectedFiles []string,
) func(bool) {
	st, blk, sid, root := args.st(), args.blk, args.sid, args.root()
	totalFiles := len(args.sum().Files)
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
				ctrl.host.ToastGitActionSuccess(out, ctrl.host.Tx())
			}
			ctrl.host.InvalidateAllWindows()
		})
	}
}

func (ctrl *Controller) renderCommitFilesSection(

	args commitModalArgs,
	selectedFiles []string,
) {
	live.View(func() {
		p, tones, surf, tx := args.p, args.tones, args.surf, args.tx
		blk := args.blk
		st := live.Read(args.st)
		sum := live.Of(args.sum)
		totalFiles := live.Of(func() int { return len(sum().Files) })
		selCount := len(selectedFiles)
		live.Show(func() bool { return totalFiles() != 0 }, func() {
			ui.Column().Key("td-commit-files-sec-"+blk.ID).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(live.Of(func() string { return tx.TdCommitFilesHeader(selCount, totalFiles()) })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
					live.Show(func() bool { return !st.Layout.CommitEditFiles && selCount == totalFiles() }, func() {
						ui.Text("· "+tx.TdCommitAllFilesIncluded()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true))
					})
					ui.Box().Style(s.Grow(1))
					live.Show(func() bool { return st.Layout.CommitEditFiles }, func() {
						allBtn := ui.ButtonBase().Key("td-commit-selall-"+blk.ID).Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).
							Label(tx.TdCommitSelectAll())
						allBtn.Style(s.Hover(s.Background(surf.RowHover)))
						allBtn.Children(func() {
							ui.Text(tx.TdCommitSelectAll()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Accent), s.SingleLine(true))
						})
						allBtn.OnClick(func() { st.Layout.CommitExcluded = nil })

						clrBtn := ui.ButtonBase().Key("td-commit-clr-"+blk.ID).Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).
							Label(tx.TdCommitClearSelection())
						clrBtn.Style(s.Hover(s.Background(surf.RowHover)))
						clrBtn.Children(func() {
							ui.Text(tx.TdCommitClearSelection()).Style(s.FontSize(kit.FontCaption), s.TextColor(tones.Secondary), s.SingleLine(true))
						})
						clrBtn.OnClick(func() {
							st.Layout.CommitExcluded = make(map[string]bool, totalFiles())
							for _, f := range sum().Files {
								st.Layout.CommitExcluded[f.Path] = true
							}
						})
					})
					editLbl := live.Of(func() string {
						if st.Layout.CommitEditFiles {
							return tx.TdCommitDoneFiles()
						}
						return tx.TdCommitEditFiles()
					})
					editBtn := ui.ButtonBase().Key("td-commit-edit-files-"+blk.ID).Style(s.Height(22), s.Padding(0, 8), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Background(surf.SegmentTrackBg)).Label(editLbl)
					editBtn.Children(func() {
						ui.Text(editLbl).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
					})
					editBtn.OnClick(func() {
						st.Layout.CommitEditFiles = !st.Layout.CommitEditFiles
					})
				})

				live.Show(func() bool { return st.Layout.CommitEditFiles }, func() {
					ui.ScrollView().Key("td-commit-files-list-"+blk.ID).Style(s.Width(s.Fill), s.MaxHeight(156), s.Radius(8), s.Background(surf.SegmentTrackBg.Alpha(0.55)), s.BorderWidth(0.5), s.BorderColor(surf.PopoverBorder.Alpha(0.65))).TrackScroll(live.Read(func() *ui.ScrollState { return &st.Layout.CommitFilesScroll })).ScrollbarAxes(false, true).
						Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Padding(4), s.Gap(2)).Children(func() {
								live.View(func() {
									for i, f := range live.Read(func() []kongrpc.FSGitFileChange { return sum().Files }) {
										fileItem := f
										included := live.Of(func() bool { return st.Layout.CommitExcluded == nil || !st.Layout.CommitExcluded[fileItem.Path] })
										row := ui.ButtonBase().Key("td-commit-file-"+blk.ID+"-"+strconv.Itoa(i)).
											Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 8), s.Radius(6), s.Gap(7), s.Align(s.Center)).
											Label(fileItem.Path).AccessSelected(included)
										row.Style(s.Hover(s.Background(surf.RowHover)))
										row.Children(func() {
											chk := ui.Box().Style(s.Width(14), s.Height(14), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
											if live.Read(included) {
												chk.Style(s.Background(p.Accent)).Children(func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
											} else {
												chk.Style(s.BorderWidth(1), s.BorderColor(surf.PopoverBorder))
											}
											ui.Text(fileItem.Path).Style(live.Style(func() s.Attr { return s.Font(ctrl.host.MonoFontFamily()) }), s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
											if fileItem.Additions > 0 {
												ui.Text("+"+kit.FormatGitStatCount(fileItem.Additions)).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Success), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
											}
											if fileItem.Deletions > 0 {
												ui.Text("-"+kit.FormatGitStatCount(fileItem.Deletions)).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Danger), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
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
						})
				})
			})
		})
	})
}

func (ctrl *Controller) renderCommitMessageAndPR(

	args commitModalArgs,
	mode func() string,
	disableMotion bool,
) {
	live.View(func() {
		t, p, tones, surf, tx := args.t, args.p, args.tones, args.surf, args.tx
		blk := args.blk
		st := live.Read(args.st)
		sum := live.Of(args.sum)
		totalFiles := live.Of(func() int { return len(sum().Files) })
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
				ui.Text(tx.WorkspaceGitMessageLabel()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
				ui.Text(tx.TdCommitOptionalBadge()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Tertiary), s.SingleLine(true))
				ui.Box().Style(s.Grow(1))
				genBtn := ui.ButtonBase().Key("ws-git-gen-"+blk.ID).Style(s.Height(22), s.Padding(0, 7), s.Radius(5), s.Gap(4), s.Align(s.Center)).Label(tx.WorkspaceGitGenerateMessage()).Disabled(live.Of(func() bool { return st.Commit.GitMsgGenLoading || st.Commit.GitBusy || totalFiles() == 0 }))
				genBtn.Style(s.Hover(s.Background(surf.RowHover)))
				genBtn.Children(func() {
					live.Show(func() bool { return st.Commit.GitMsgGenLoading }, func() {
						kit.RenderPixelOrbitSpinner(10, t.Dark, p, disableMotion)
					}, func() {
						ctrl.host.SparkIcon().StandardView(p.Accent)
					})
					ui.Text(tx.WorkspaceGitGenerateMessage()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
				})
				genBtn.OnClick(func() {
					st.Commit.GitMsgDirty = false
					ctrl.requestWorkspaceCommitMessage(blk.ID, st, args.sid, args.root())
				})
			})

			msgBox := ui.Box().Key("ws-git-msg-box-"+blk.ID).Style(s.Width(s.Fill), s.Padding(7, 10), s.Radius(9))
			kit.AgentTrayFieldSurface(msgBox, t.Dark, p, tones)
			msgBox.Children(func() {
				in := ui.TextAreaBase(live.Field(func() *string { return &st.Commit.GitMsg })).
					Lines(3, 5).
					Placeholder(tx.TdCommitLeaveEmptyAuto()).Key("ws-git-msg-in-"+blk.ID).
					Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary)).
					Label(tx.WorkspaceGitMessageLabel())
				msgBox.Style(live.Style(func() s.Attr {
					if in.Focused() {
						return s.Of(s.BorderWidth(1), s.BorderColor(surf.ComposerFocusEdge))
					}
					return s.Of()
				}))
				in.OnChange(func() {
					st.Commit.GitMsgDirty = true
				})
			})
		})

		live.Show(func() bool { return mode() == "create_pr" }, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Text(live.Of(func() string { return tx.WorkspaceGitPRTitleLabel(sum().CodeHost) })).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary))
				prTitleBox := ui.Row().Key("ws-pr-title-box-"+blk.ID).Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(8), s.Align(s.Center))
				kit.AgentTrayFieldSurface(prTitleBox, t.Dark, p, tones)
				prTitleBox.Children(func() {
					in := ui.TextInputBase(live.Field(func() *string { return &st.Commit.PRTitle })).
						Placeholder(live.Of(func() string { return tx.WorkspaceGitPRTitlePlaceholder(sum().CodeHost) })).Key("ws-pr-title-in-"+blk.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary)).Label(live.Of(func() string { return tx.WorkspaceGitPRTitleLabel(sum().CodeHost) }))
					prTitleBox.Style(live.Style(func() s.Attr {
						if in.Focused() {
							return s.Of(s.BorderWidth(1), s.BorderColor(surf.ComposerFocusEdge))
						}
						return s.Of()
					}))
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					prBaseBox := ui.Row().Key("ws-pr-base-box-"+blk.ID).Style(s.Grow(1), s.MinWidth(0), s.Padding(6, 9), s.Radius(8), s.Align(s.Center))
					kit.AgentTrayFieldSurface(prBaseBox, t.Dark, p, tones)
					prBaseBox.Children(func() {
						kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &st.Commit.PRBase }))).
							Placeholder(live.Of(func() string { return sum().DefaultBranch })).Key("ws-pr-base-in-"+blk.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary)).
							Label(tx.WorkspaceGitPRBaseLabel())
					})
					draftBtn := ui.ButtonBase().Key("ws-pr-draft-"+blk.ID).Style(s.Height(26), s.Padding(0, 8), s.Radius(6), s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Label(tx.WorkspaceGitPRDraft()).AccessSelected(live.Of(func() bool { return st.Commit.PRDraft }))
					draftBtn.Children(func() {
						box := ui.Box().Style(s.Width(14), s.Height(14), s.Radius(4), s.Align(s.Center), s.Justify(s.Center))
						if live.Read(func() bool { return st.Commit.PRDraft }) {
							box.Style(s.Background(p.Accent)).Children(func() { kit.CheckIcon.StandardView(p.AccentOnSolid) })
						} else {
							box.Style(s.BorderWidth(1), s.BorderColor(surf.PopoverBorder))
						}
						ui.Text(tx.WorkspaceGitPRDraft()).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true))
					})
					draftBtn.OnClick(func() { st.Commit.PRDraft = !st.Commit.PRDraft })
				})
			})
		})
	})
}

func (ctrl *Controller) renderCommitFooter(

	args commitModalArgs,
	mode string,
	selCount int,
	runCommitAction func(bool),
) {
	live.View(func() {
		t, p, tones, surf, tx := args.t, args.p, args.tones, args.surf, args.tx
		blk := args.blk
		st := live.Read(args.st)
		sum := live.Of(args.sum)
		disableMotion := kit.MotionContextDisabled()
		totalFiles := live.Of(func() int { return len(sum().Files) })
		onDefaultBranch := live.Of(func() bool {
			return sum().Branch != "" && sum().DefaultBranch != "" && sum().Branch == sum().DefaultBranch
		})

		live.Show(func() bool { return st.Commit.GitErr != "" }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8), s.Radius(8), s.Gap(6), s.Align(s.Center), s.Background(p.DangerContainer.Alpha(0.75))).Children(func() {
				kit.StatusErrorIcon.StandardView(p.Danger).Style(s.NoShrink(true))
				ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(st.Commit.GitErr) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.DangerOnContainer), s.Grow(1), s.MinWidth(0)).Selectable()
			})
		})

		canRun := live.Of(func() bool {
			canRun := !st.Commit.GitBusy
			switch {
			case mode == "commit":
				canRun = canRun && selCount > 0
			case mode == "commit_push":
				canRun = canRun && (selCount > 0 || (totalFiles() == 0 && (sum().Ahead > 0 || sum().Upstream == "")))
			case mode == "create_pr":
				canRun = canRun && sum().HasHostTool
			}
			return canRun
		})

		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Align(s.Center)).Children(func() {
			cancelBtn := kit.AgentReqGhostButton(kit.AgentReqButtonOpts{
				Palette: p, Surface: surf,
				Key: "ws-git-cancel-" + blk.ID, Label: tx.AgentReqCancel(),
				Disabled: live.Read(func() bool { return st.Commit.GitBusy }), OnClick: func() {
					st.Commit.GitErr = ""
					st.Layout.CommitDialogOpen = false
				},
			})
			cancelBtn.Children(func() {
				ui.Text(tx.AgentReqCancel()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.SingleLine(true))
			})

			live.Show(func() bool { return onDefaultBranch() && (mode == "commit" || mode == "commit_push") && selCount > 0 }, func() {
				newBrBtn := kit.AgentReqGhostButton(kit.AgentReqButtonOpts{
					Palette: p, Surface: surf,
					Key: "td-commit-new-branch-" + blk.ID, Label: tx.TdCommitOnNewBranch(),
					Disabled: live.Read(func() bool { return !canRun() }), OnClick: func() { runCommitAction(true) },
				})
				newBrBtn.Style(s.Background(surf.SegmentTrackBg), s.Padding(0, 10)).Children(func() {
					ui.Text(tx.TdCommitOnNewBranch()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
				})
			})

			submitLbl := live.Of(func() string {
				if st.Commit.GitBusy {
					return tx.WorkspaceGitRunning()
				}
				return GitActionLabel(tx, mode, sum().CodeHost)
			})
			submitBtn := kit.AgentReqActionButton(kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key: "ws-git-submit-" + blk.ID, Label: live.Read(submitLbl),
				Primary: true, Disabled: live.Read(func() bool { return !canRun() }), OnClick: func() { runCommitAction(false) },
			})
			submitBtn.Children(func() {
				live.Show(func() bool { return st.Commit.GitBusy }, func() {
					kit.RenderPixelOrbitSpinner(11, t.Dark, p, disableMotion)
				})
				ui.Text(submitLbl).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.AccentOnSolid), s.SingleLine(true))
			})
		})
	})
}
