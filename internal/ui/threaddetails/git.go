package threaddetails

import (
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type branchListData struct {
	qTrim        string
	exactLocal   bool
	localList    []kongrpc.FSGitBranchItem
	remoteList   []kongrpc.FSGitBranchItem
	hasAnyRemote bool
}

type branchScrollView struct {
	yOff    float32
	viewH   float32
	scrollY float32
}

func collectBranchLists(branches []kongrpc.FSGitBranchItem, query string) branchListData {
	qTrim := strings.TrimSpace(query)
	ql := strings.ToLower(qTrim)
	out := branchListData{qTrim: qTrim}
	for _, br := range branches {
		if br.Remote {
			out.hasAnyRemote = true
		}
		if !br.Remote && strings.EqualFold(br.Name, qTrim) {
			out.exactLocal = true
		}
		if ql != "" && !strings.Contains(strings.ToLower(br.Name), ql) {
			continue
		}
		if br.Remote {
			out.remoteList = append(out.remoteList, br)
		} else {
			out.localList = append(out.localList, br)
		}
	}
	return out
}

func (ctrl *Controller) renderBranchPickerHeader(
	c *ui.Context, args ctrlArgs, lists branchListData, doCheckout func(string, bool, string),
) {
	t, p, tones, surf, tx, blk, st, sid, root, sum :=
		args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.sid, args.root, args.sum
	inBox := ui.Row(c.Key("ws-branch-search-box-"+blk.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center).Gap(6)
	kit.AgentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
	inBox.Children(func() {
		kit.SearchIcon.StandardView(c, tones.Tertiary).Shrink(0)
		in := ui.TextInputBase(c.Key("ws-branch-search-in-"+blk.ID), &st.Branch.BranchQuery).FillWidth().MinWidth(0).
			FontSize(kit.FontBody).TextColor(p.Text).Placeholder(tx.TdBranchSearchRefs()).
			PlaceholderColor(tones.Tertiary).Label(tx.WorkspaceBranchesTitle())
		if autoFocus := ui.Local(in, "branch-search-autofocus", func() bool { return false }); !*autoFocus {
			*autoFocus = true
			in.Focus()
		}
		if in.Focused() {
			inBox.Border(1, surf.ComposerFocusEdge)
		}
		in.OnSubmit(func() {
			if lists.qTrim == "" {
				return
			}
			for _, br := range st.Branch.Branches {
				if !br.Remote && strings.EqualFold(br.Name, lists.qTrim) {
					doCheckout(br.Name, false, "")
					return
				}
			}
			if len(lists.localList) > 0 {
				doCheckout(lists.localList[0].Name, false, "")
				return
			}
			if len(lists.remoteList) > 0 {
				br := lists.remoteList[0]
				doCheckout(strings.TrimPrefix(br.Name, "origin/"), true, br.Name)
				return
			}
			if !strings.Contains(lists.qTrim, " ") {
				startPt := ""
				if st.MenusB.StartFromRemote && sum.DefaultBranch != "" {
					startPt = "origin/" + sum.DefaultBranch
				}
				doCheckout(lists.qTrim, true, startPt)
			}
		})
	})

	if st.Branch.BranchesErr != "" {
		ui.Row(c).FillWidth().Padding(5, 8).Radius(7).Gap(6).AlignItems(ui.Center).
			Background(p.DangerContainer.Alpha(0.75)).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, pathfmt.ShortenHomeInText(st.Branch.BranchesErr)).FontSize(kit.FontCaption).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
		})
	}
	if lists.qTrim != "" {
		if prNum, ok := pathfmt.ParsePRReference(lists.qTrim); ok {
			prLbl := tx.WtBranchCheckoutPRFmt(strconv.Itoa(prNum))
			prBtn := ui.ButtonBase(c.Key("ws-branch-pr-"+blk.ID)).
				FillWidth().Height(30).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
				Label(prLbl).Disabled(st.Branch.CheckoutBusy)
			if prBtn.Hovered() {
				prBtn.Background(surf.RowHover)
			}
			prBtn.Children(func() {
				kit.AgentBranchIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, prLbl).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine().Ellipsis("…").Grow(1)
			})
			prBtn.OnClick(func() {
				st.CloseAllMenus()
				ctrl.host.CheckoutPRInWorktree(blk.ID, sid, root, blk.ProjectID, blk.SessionID, lists.qTrim)
			})
		}
	}
	if lists.qTrim != "" && !lists.exactLocal && !strings.Contains(lists.qTrim, " ") {
		createLbl := tx.WorkspaceCreateBranch(lists.qTrim)
		createBtn := ui.ButtonBase(c.Key("ws-branch-create-"+blk.ID)).
			FillWidth().Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
			Label(createLbl).Disabled(st.Branch.CheckoutBusy)
		if createBtn.Hovered() {
			createBtn.Background(surf.RowHover)
		}
		createBtn.Children(func() {
			kit.NewTabIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, createLbl).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine().Ellipsis("…").Grow(1)
		})
		createBtn.OnClick(func() {
			startPt := ""
			if st.MenusB.StartFromRemote && sum.DefaultBranch != "" {
				startPt = "origin/" + sum.DefaultBranch
			}
			doCheckout(lists.qTrim, true, startPt)
		})
	}
}

func (ctrl *Controller) renderBranchLocalSection(
	c *ui.Context, args ctrlArgs, lists branchListData, sv branchScrollView, doCheckout func(string, bool, string),
) float32 {
	p, tones, surf, tx, blk, st, root, sum :=
		args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.root, args.sum
	const branchRowH, branchGap, branchHdrH = float32(28), float32(1), float32(20)
	yOff := float32(0)
	if len(lists.localList) == 0 {
		return yOff
	}
	ui.Text(c, tx.TdBranchLocalSection()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).Padding(3, 8, 1, 8)
	yOff += branchHdrH + branchGap
	first, last, topPad, botPad, _ := kit.VirtualRowRange(sv.scrollY, sv.viewH, yOff, branchRowH, branchGap, len(lists.localList), 120)
	if topPad > 0 {
		ui.Box(c.Key("ws-br-loc-top-" + blk.ID)).FillWidth().Height(topPad).Shrink(0)
	}
	for i := first; i < last; i++ {
		item := lists.localList[i]
		isCur := item.Current || item.Name == sum.Branch
		hasOtherWT := strings.TrimSpace(item.WorktreePath) != "" &&
			kit.CleanRemoteOrLocalPath(item.WorktreePath) != kit.CleanRemoteOrLocalPath(root)
		row := ui.ButtonBase(c.Key("ws-br-loc-"+blk.ID+"-"+strconv.Itoa(i))).
			FillWidth().Height(branchRowH).Padding(0, 8).Radius(6).Gap(6).AlignItems(ui.Center).
			Label(item.Name)
		if isCur {
			row.Background(surf.RowSelected)
		} else if row.Hovered() {
			row.Background(surf.RowHover)
		}
		row.Children(func() {
			kit.AgentBranchIcon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, item.Name).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if isCur {
				ui.Box(c).Padding(1, 5).Radius(4).Background(p.Accent.Alpha(0.14)).Children(func() {
					ui.Text(c, tx.WtBadgeCurrent()).FontSize(kit.FontMicro).TextColor(p.Accent).SingleLine()
				})
			}
			if hasOtherWT {
				ui.Box(c).Padding(1, 5).Radius(4).Background(surf.SegmentTrackBg).Children(func() {
					ui.Text(c, tx.WtBadgeWorktree()).FontSize(kit.FontMicro).TextColor(tones.Secondary).SingleLine()
				})
			}
			if item.IsDefault {
				ui.Box(c).Padding(1, 5).Radius(4).Background(surf.SegmentTrackBg).Children(func() {
					ui.Text(c, tx.WtBadgeDefault()).FontSize(kit.FontMicro).TextColor(tones.Tertiary).SingleLine()
				})
			}
			if isCur {
				kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
			}
		})
		row.OnClick(func() {
			if isCur {
				st.CloseAllMenus()
				return
			}
			if hasOtherWT {
				if blk.SessionID != "" {
					if sess, ok := ctrl.host.FindSession(blk.SessionID); ok && sess.HasActiveWork() {
						ctrl.host.QueueToast("warning", tx.WtBranchReuseBusyToast(), "")
						return
					}
				}
				ctrl.host.RebindSessionToWorktree(blk.ID, blk.SessionID, item.WorktreePath, item.Name)
				return
			}
			st.Branch.BranchHold = item.Name
			st.Branch.BranchHoldUntil = time.Now().Add(4 * time.Second)
			doCheckout(item.Name, false, "")
		})
	}
	if botPad > 0 {
		ui.Box(c.Key("ws-br-loc-bot-" + blk.ID)).FillWidth().Height(botPad).Shrink(0)
	}
	return yOff + float32(len(lists.localList))*(branchRowH+branchGap)
}

func renderBranchRemoteSection(
	c *ui.Context, args ctrlArgs, lists branchListData, sv branchScrollView, doCheckout func(string, bool, string),
) {
	tones, surf, tx, blk := args.tones, args.surf, args.tx, args.blk
	const branchRowH, branchGap, branchHdrH = float32(28), float32(1), float32(20)
	if len(lists.remoteList) == 0 {
		return
	}
	ui.Text(c, tx.TdBranchRemoteSection()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).Padding(5, 8, 1, 8)
	yOff := sv.yOff + branchHdrH + 2 + branchGap
	first, last, topPad, botPad, _ := kit.VirtualRowRange(sv.scrollY, sv.viewH, yOff, branchRowH, branchGap, len(lists.remoteList), 120)
	if topPad > 0 {
		ui.Box(c.Key("ws-br-rem-top-" + blk.ID)).FillWidth().Height(topPad).Shrink(0)
	}
	for i := first; i < last; i++ {
		item := lists.remoteList[i]
		row := ui.ButtonBase(c.Key("ws-br-rem-"+blk.ID+"-"+strconv.Itoa(i))).
			FillWidth().Height(branchRowH).Padding(0, 8).Radius(6).Gap(8).AlignItems(ui.Center).
			Label(item.Name)
		if row.Hovered() {
			row.Background(surf.RowHover)
		}
		row.Children(func() {
			kit.AgentBranchIcon.StandardView(c, tones.Tertiary).Shrink(0)
			ui.Text(c, item.Name).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Box(c).Padding(1, 5).Radius(4).Background(surf.SegmentTrackBg).Children(func() {
				ui.Text(c, tx.WtBadgeRemote()).FontSize(kit.FontMicro).TextColor(tones.Tertiary).SingleLine()
			})
		})
		row.OnClick(func() {
			localTarget := item.Name
			if _, after, ok := strings.Cut(item.Name, "/"); ok && after != "" {
				localTarget = after
			}
			doCheckout(localTarget, true, item.Name)
		})
	}
	if botPad > 0 {
		ui.Box(c.Key("ws-br-rem-bot-" + blk.ID)).FillWidth().Height(botPad).Shrink(0)
	}
}

// RenderBranchPickerPopover renders the branch picker popover anchored to anchor.
func (ctrl *Controller) RenderBranchPickerPopover(c *ui.Context, args BranchPickerArgs, anchor ui.Element) {
	if ctrl == nil || ctrl.host == nil || !args.State.Valid() {
		return
	}
	ctrl.renderBranchPickerPopover(c, ctrlArgs{
		t: args.Theme, p: args.Palette, tones: args.Tones, surf: args.Surface,
		tx: args.Tx, blk: args.Block, st: args.State, sid: args.SID, root: args.Root, sum: args.Summary,
	}, anchor)
}

func (ctrl *Controller) renderBranchPickerPopover(c *ui.Context, args ctrlArgs, anchor ui.Element) {
	t, p, tones, surf, tx, blk, st, sid, root :=
		args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.sid, args.root
	disableMotion := ctrl.host.MotionDisabled(c)
	// What went wrong stays to be read; opening the picker again asks again.
	if !st.Branch.BranchesLoading && st.Branch.BranchesErr == "" && st.Branch.BranchesRoot != root {
		ctrl.LoadWorkspacePopoverBranches(blk.ID, st, sid, root)
	}

	doCheckout := func(branchName string, create bool, startPoint string) {
		if st.Branch.CheckoutBusy || strings.TrimSpace(branchName) == "" {
			return
		}
		st.Branch.CheckoutBusy = true
		st.Branch.BranchesErr = ""
		ctrl.host.CheckoutGitBranchForServer(sid, kongrpc.FSGitCheckoutInput{
			Path:       root,
			Branch:     strings.TrimSpace(branchName),
			Create:     create,
			StartPoint: strings.TrimSpace(startPoint),
		}, func(out kongrpc.FSGitCheckoutOutput, err error) {
			cur := ctrl.host.PaneState(blk.ID, false)
			if cur.Branch == nil {
				return
			}
			cur.Branch.CheckoutBusy = false
			if err != nil {
				cur.Branch.BranchesErr = err.Error()
			} else {
				cur.Branch.BranchesErr = ""
				cur.Branch.BranchQuery = ""
				cur.Branch.BranchesRoot = ""
				cur.CloseAllMenus()
				ctrl.host.QueueToast("success", tx.WorkspaceBranchSwitchedTitle(), out.Branch)
			}
			ctrl.host.InvalidateAllWindows()
		})
	}

	kit.AnchoredPopover(c, "td-branch-pop-"+blk.ID, anchor, &st.MenusA.BranchMenuOpen, 288, surf, func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			lists := collectBranchLists(st.Branch.Branches, st.Branch.BranchQuery)
			ctrl.renderBranchPickerHeader(c, args, lists, doCheckout)

			waiting := ""
			switch {
			case st.Branch.CheckoutBusy:
				waiting = tx.WorkspaceSwitchingBranch()
			case st.Branch.BranchesLoading:
				waiting = tx.GitChangesLoading()
			}
			// Branches of the folder already listed stay in place, with the
			// notice over them, so that the popover keeps its height.
			listed := len(lists.localList)+len(lists.remoteList) > 0 &&
				(st.Branch.BranchesRoot == root || st.Branch.BranchesRoot == "")
			if waiting != "" && !listed {
				ui.Row(c).FillWidth().Padding(8).Center().Gap(6).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
					ui.Text(c, waiting).FontSize(kit.FontLabel).TextColor(tones.Secondary)
				})
				return
			}
			ui.Box(c.Key("ws-branch-body-" + blk.ID)).FillWidth().Children(func() {
				body := ui.Column(c.Key("ws-branch-choices")).FillWidth().Gap(4).IgnoreInput(waiting != "")
				if kit.LoadingLasts(c, body, waiting != "") {
					body.Opacity(0.45)
				}
				body.Children(func() {
					ctrl.renderBranchChoices(c, args, lists, doCheckout)
				})
				if waiting != "" {
					kit.RenderWaitingOver(c, "ws-branch-waiting", waiting)
				}
			})
		})
	})
}

// renderBranchChoices lists the branches to switch to, and where a new one
// starts from.
func (ctrl *Controller) renderBranchChoices(
	c *ui.Context, args ctrlArgs, lists branchListData, doCheckout func(string, bool, string),
) {
	p, tones, surf, tx, blk, st := args.p, args.tones, args.surf, args.tx, args.blk, args.st
	branchScrollEl := ui.Scroll(c.Key("ws-branch-list-"+blk.ID)).FillWidth().MaxHeight(220).
		TrackScroll(&st.Layout.BranchScroll).ScrollbarAxes(false, true)
	branchViewH := branchScrollEl.LayoutBounds().H
	if branchViewH <= 0 {
		branchViewH = 220
	}
	branchScrollEl.Children(func() {
		ui.Column(c).FillWidth().Gap(1).Children(func() {
			scrollY := st.Layout.BranchScroll.Y
			yOff := ctrl.renderBranchLocalSection(c, args, lists, branchScrollView{viewH: branchViewH, scrollY: scrollY}, doCheckout)
			renderBranchRemoteSection(c, args, lists, branchScrollView{yOff: yOff, viewH: branchViewH, scrollY: scrollY}, doCheckout)
			if len(lists.localList) == 0 && len(lists.remoteList) == 0 && lists.qTrim == "" {
				ui.Text(c, tx.WorkspaceBranchesEmpty()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).Padding(8)
			}
		})
	})

	if lists.hasAnyRemote {
		ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(surf.PopoverBorder)
		remToggle := ui.ButtonBase(c.Key("td-br-from-remote-"+blk.ID)).
			FillWidth().Height(28).Padding(0, 8).Radius(6).Gap(8).AlignItems(ui.Center).
			Label(tx.TdBranchStartFromRemote()).AccessSelected(st.MenusB.StartFromRemote)
		if remToggle.Hovered() {
			remToggle.Background(surf.RowHover)
		}
		remToggle.Children(func() {
			chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
			if st.MenusB.StartFromRemote {
				chk.Background(p.Accent).Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
			} else {
				chk.Border(1, surf.PopoverBorder)
			}
			ui.Text(c, tx.TdBranchStartFromRemote()).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Grow(1)
		})
		remToggle.OnClick(func() {
			st.MenusB.StartFromRemote = !st.MenusB.StartFromRemote
		})
	}
}

func (ctrl *Controller) renderGitActionsPopover(
	c *ui.Context, args ctrlArgs, splitWrap ui.Element, runDirectGitOp func(string),
) {
	p, tones, surf, tx, blk, st, sid, root, sum :=
		args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.sid, args.root, args.sum
	kit.AnchoredPopover(c, "td-git-actions-pop-"+blk.ID, splitWrap, &st.MenusA.GitActionsMenuOpen, 232, surf, func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			addMenuAction := func(key string, icon kit.IconRef, label string, enabled bool, reason string, isDefault bool, run func()) {
				row := ui.ButtonBase(c.Key(key)).
					FillWidth().Height(29).Padding(0, 9).Radius(7).Gap(9).AlignItems(ui.Center).
					Label(label).Disabled(!enabled || st.Commit.GitBusy)
				if !enabled && reason != "" {
					row.Tooltip(reason)
				}
				if enabled && !st.Commit.GitBusy {
					if row.Hovered() {
						row.Background(surf.RowHover)
					}
				} else {
					row.Opacity(0.48)
				}
				row.Children(func() {
					icon.StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
					if isDefault {
						kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
					}
				})
				row.OnClick(func() {
					if enabled && !st.Commit.GitBusy {
						run()
					}
				})
			}

			curDef := prefs.NormalizeDefaultGitAction(ctrl.host.DefaultGitAction())
			hasDirty := sum.ChangedFiles > 0

			addMenuAction("ws-gm-commit-"+blk.ID, kit.WSCommitIcon, tx.WorkspaceGitActionCommit(),
				hasDirty, tx.TdGitReasonClean(), curDef == "commit", func() {
					ctrl.host.SetDefaultGitAction("commit")
					ctrl.openCommitModal(blk.ID, st, "commit", sid, root, sum)
				})

			canCommitPush := sum.HasRemote && (hasDirty || sum.Ahead > 0 || sum.Upstream == "")
			cpReason := tx.TdGitReasonClean()
			if !sum.HasRemote {
				cpReason = tx.TdGitReasonNoRemote()
			}
			addMenuAction("ws-gm-cp-"+blk.ID, kit.WSCloudUploadIcon, tx.WorkspaceGitActionCommitPush(),
				canCommitPush, cpReason, curDef == "commit_push", func() {
					ctrl.host.SetDefaultGitAction("commit_push")
					ctrl.openCommitModal(blk.ID, st, "commit_push", sid, root, sum)
				})

			canPush := sum.HasRemote && (sum.Ahead > 0 || sum.Upstream == "")
			pushReason := tx.TdGitReasonUpToDate()
			if !sum.HasRemote {
				pushReason = tx.TdGitReasonNoRemote()
			}
			addMenuAction("ws-gm-push-"+blk.ID, kit.WSCloudUploadIcon, tx.TdGitActionPush(),
				canPush, pushReason, false, func() {
					runDirectGitOp("push")
				})

			addMenuAction("ws-gm-pr-"+blk.ID, kit.WSPullRequestIcon, tx.WorkspaceGitActionCreatePR(sum.CodeHost),
				sum.HasRemote && sum.HasHostTool, tx.WorkspaceGitHostToolMissing(sum.CodeHost), curDef == "create_pr", func() {
					ctrl.host.SetDefaultGitAction("create_pr")
					ctrl.openCommitModal(blk.ID, st, "create_pr", sid, root, sum)
				})

			ui.Box(c).FillWidth().Height(0.5).Margin(3, 0).Background(surf.PopoverBorder)

			addMenuAction("ws-gm-pull-"+blk.ID, kit.RefreshIcon, tx.WorkspaceGitActionPull(),
				sum.Upstream != "", tx.TdGitReasonNoUpstream(), false, func() {
					runDirectGitOp("pull")
				})

			addMenuAction("ws-gm-fetch-"+blk.ID, kit.RefreshIcon, tx.WorkspaceGitActionFetch(),
				sum.HasRemote, tx.TdGitReasonNoRemote(), false, func() {
					runDirectGitOp("fetch")
				})
		})
	})
}

func (ctrl *Controller) renderGitActionsRow(c *ui.Context, args ctrlArgs) {
	t, p, tones, surf, tx, blk, st, sid, root, sum :=
		args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.st, args.sid, args.root, args.sum
	disableMotion := ctrl.host.MotionDisabled(c)
	prefMode := prefs.NormalizeDefaultGitAction(ctrl.host.DefaultGitAction())
	if prefMode == "commit_push" && !sum.HasRemote {
		prefMode = "commit"
	}

	primaryMode := prefMode
	primaryEnabled := true
	disabledReason := ""
	switch {
	case sum.ChangedFiles > 0:
		primaryMode = prefMode
		if primaryMode == "create_pr" && !sum.HasHostTool {
			primaryMode = "commit"
		}
	case sum.Ahead > 0 && sum.HasRemote:
		primaryMode = "push"
	case sum.Behind > 0 && sum.Upstream != "":
		primaryMode = "pull"
	default:
		primaryEnabled = false
		disabledReason = tx.TdGitReasonClean()
	}

	runDirectGitOp := func(op string) {
		if st.Commit.GitBusy {
			return
		}
		st.Commit.GitBusy = true
		st.Commit.GitErr = ""
		st.CloseAllMenus()
		ctrl.host.ExecGitActionForServer(sid, kongrpc.FSGitActionInput{
			Path:   root,
			Action: op,
		}, func(out kongrpc.FSGitActionOutput, err error) {
			cur := ctrl.host.PaneState(blk.ID, false)
			if cur.Commit != nil {
				cur.Commit.GitBusy = false
			}
			if err != nil {
				ctrl.host.QueueErrorToast(err)
			} else {
				ctrl.host.ToastGitActionSuccess(out, ctrl.host.Messages())
			}
			ctrl.host.InvalidateAllWindows()
		})
	}

	actLbl := GitActionLabel(tx, primaryMode, sum.CodeHost)
	actIcon := GitActionIcon(primaryMode)
	menuOpen := st.MenusA.GitActionsMenuOpen

	rowH := ctrl.host.TouchControlSize(c, 32)
	moreW := ctrl.host.TouchControlSize(c, 28)
	splitWrap := ui.Row(c.Key("ws-row-git-wrap-" + blk.ID)).FillWidth().Height(rowH).Radius(8).AlignItems(ui.Center)
	splitWrap.Children(func() {
		mainBtn := ui.ButtonBase(c.Key("ws-row-git-main-"+blk.ID)).Grow(1).MinWidth(0).Height(rowH).
			Padding(0, 6, 0, 10).Radius(8).Gap(10).AlignItems(ui.Center).
			Label(actLbl).Disabled(!primaryEnabled || st.Commit.GitBusy)
		if !primaryEnabled && disabledReason != "" {
			mainBtn.Tooltip(disabledReason)
		}
		if primaryEnabled && !st.Commit.GitBusy {
			if mainBtn.Pressed() {
				mainBtn.Background(p.Pressed)
			} else if mainBtn.Hovered() {
				mainBtn.Background(surf.RowHover)
			}
		} else {
			mainBtn.Opacity(0.5)
		}
		mainBtn.Children(func() {
			if st.Commit.GitBusy {
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
			} else {
				actIcon.StandardView(c, tones.Secondary).Shrink(0)
			}
			ui.Text(c, actLbl).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		mainBtn.OnClick(func() {
			if !primaryEnabled || st.Commit.GitBusy {
				return
			}
			switch primaryMode {
			case "push", "pull":
				runDirectGitOp(primaryMode)
			default:
				ctrl.openCommitModal(blk.ID, st, primaryMode, sid, root, sum)
			}
		})

		moreBtn := ui.ButtonBase(c.Key("ws-row-git-more-"+blk.ID)).Size(moreW, rowH).Radius(8).Center().Shrink(0).
			Label(tx.WorkspaceGitMenuMore()).Tooltip(tx.WorkspaceGitMenuMore())
		if menuOpen {
			moreBtn.Background(surf.RowSelected)
		} else if moreBtn.Pressed() {
			moreBtn.Background(p.Pressed)
		} else if moreBtn.Hovered() {
			moreBtn.Background(surf.RowHover)
		}
		moreBtn.Children(func() {
			kit.WSChevronDownIcon.StandardView(c, tones.Tertiary)
		})
		moreBtn.OnClick(func() {
			next := !st.MenusA.GitActionsMenuOpen
			st.CloseAllMenus()
			st.MenusA.GitActionsMenuOpen = next
		})
	})

	if menuOpen || kit.PhoneSheetShown(c, "td-git-actions-pop-"+blk.ID) {
		ctrl.renderGitActionsPopover(c, args, splitWrap, runDirectGitOp)
	}
}

func (ctrl *Controller) renderDiffRow(c *ui.Context, args ctrlArgs) {
	p, tones, surf, tx, blk, sum := args.p, args.tones, args.surf, args.tx, args.blk, args.sum
	effBase := sum.EffectiveBase
	if effBase == "" {
		effBase = sum.DefaultBranch
	}
	if effBase == "" {
		effBase = "HEAD"
	}
	baseShort := effBase
	if effBase == "HEAD" {
		baseShort = tx.GitChangesBaseHead()
	}

	changesBtn := ui.ButtonBase(c.Key("ws-row-changes-" + blk.ID)).FillWidth().Label(tx.GitChangesPaneTitle())
	ctrl.styleRow(c, changesBtn, p, surf, false, false)
	changesBtn.Children(func() {
		kit.RpDiffIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.GitChangesPaneTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Shrink(0)
			ui.Text(c, tx.GitChangesBasePrefix(baseShort)).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
		})
		if sum.ChangedFiles == 0 && sum.TotalAdditions == 0 && sum.TotalDeletions == 0 {
			ui.Text(c, tx.GitChangesCleanShort()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		} else {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, "+"+kit.FormatGitStatCount(sum.TotalAdditions)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Success).FontFeatures("tnum").SingleLine()
				ui.Text(c, "-"+kit.FormatGitStatCount(sum.TotalDeletions)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
			})
		}
	})
	changesBtn.OnClick(func() {
		ctrl.host.PaneState(blk.ID, false).DismissTransient()
		ctrl.host.OpenRightPanelSurface(blk.ID, rpKindDiff, effBase)
	})
}
