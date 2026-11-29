package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/locales"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type tdBranchListData struct {
	qTrim        string
	exactLocal   bool
	localList    []kongrpc.FSGitBranchItem
	remoteList   []kongrpc.FSGitBranchItem
	hasAnyRemote bool
}

func collectTDBranchLists(branches []kongrpc.FSGitBranchItem, query string) tdBranchListData {
	qTrim := strings.TrimSpace(query)
	ql := strings.ToLower(qTrim)
	out := tdBranchListData{qTrim: qTrim}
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

func (a *app) renderTDBranchPickerHeader(
	c *ui.Context, args threadDetailsCtrlArgs, lists tdBranchListData, doCheckout func(string, bool, string),
) {
	t, p, tones, surf, tx, blk, pv, sid, root, sum :=
		args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.pv, args.sid, args.root, args.sum
	inBox := ui.Row(c.Key("ws-branch-search-box-"+blk.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center).Gap(6)
	kit.AgentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
	inBox.Children(func() {
		kit.SearchIcon.StandardView(c, tones.Tertiary).Shrink(0)
		in := ui.TextInputBase(c.Key("ws-branch-search-in-"+blk.ID), &pv.wsGitA.wsBranchQuery).FillWidth().MinWidth(0).
			FontSize(12.5).TextColor(p.Text).Placeholder(tx.TdBranchSearchRefs()).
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
			for _, br := range pv.wsGitA.wsBranches {
				if !br.Remote && strings.EqualFold(br.Name, lists.qTrim) {
					doCheckout(br.Name, false, "")
					return
				}
			}
			// Prefer selecting the top filtered branch over creating a new branch from a partial query.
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
				if pv.tdMenusB.tdStartFromRemote && sum.DefaultBranch != "" {
					startPt = "origin/" + sum.DefaultBranch
				}
				doCheckout(lists.qTrim, true, startPt)
			}
		})
	})

	if pv.wsGitA.wsBranchesErr != "" {
		ui.Row(c).FillWidth().Padding(5, 8).Radius(7).Gap(6).AlignItems(ui.Center).
			Background(p.DangerContainer.Alpha(0.75)).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, pathfmt.ShortenHomeInText(pv.wsGitA.wsBranchesErr)).FontSize(11).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
		})
	}
	if lists.qTrim != "" {
		if prNum, ok := pathfmt.ParsePRReference(lists.qTrim); ok {
			prLbl := tx.WtBranchCheckoutPRFmt(strconv.Itoa(prNum))
			prBtn := ui.ButtonBase(c.Key("ws-branch-pr-"+blk.ID)).
				FillWidth().Height(30).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
				Label(prLbl).Disabled(pv.wsGitA.wsCheckoutBusy)
			if prBtn.Hovered() {
				prBtn.Background(surf.RowHover)
			}
			prBtn.Children(func() {
				kit.AgentBranchIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, prLbl).FontSize(12.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…").Grow(1)
			})
			prBtn.OnClick(func() {
				pv.closeAllTDMenus()
				a.agentCheckoutPRInWorktree(blk.ID, sid, root, blk.ProjectID, blk.SessionID, lists.qTrim)
			})
		}
	}
	if lists.qTrim != "" && !lists.exactLocal && !strings.Contains(lists.qTrim, " ") {
		createLbl := tx.WorkspaceCreateBranch(lists.qTrim)
		createBtn := ui.ButtonBase(c.Key("ws-branch-create-"+blk.ID)).
			FillWidth().Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
			Label(createLbl).Disabled(pv.wsGitA.wsCheckoutBusy)
		if createBtn.Hovered() {
			createBtn.Background(surf.RowHover)
		}
		createBtn.Children(func() {
			kit.NewTabIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, createLbl).FontSize(12.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…").Grow(1)
		})
		createBtn.OnClick(func() {
			startPt := ""
			if pv.tdMenusB.tdStartFromRemote && sum.DefaultBranch != "" {
				startPt = "origin/" + sum.DefaultBranch
			}
			doCheckout(lists.qTrim, true, startPt)
		})
	}
}

func (a *app) renderTDBranchLocalSection(
	c *ui.Context, args threadDetailsCtrlArgs, lists tdBranchListData, viewH, scrollY float32, doCheckout func(string, bool, string),
) float32 {
	p, tones, surf, tx, blk, pv, sid, root, sum :=
		args.p, args.tones, args.surf, args.tx, args.blk, args.pv, args.sid, args.root, args.sum
	const branchRowH, branchGap, branchHdrH = float32(28), float32(1), float32(20)
	yOff := float32(0)
	if len(lists.localList) == 0 {
		return yOff
	}
	ui.Text(c, tx.TdBranchLocalSection()).FontSize(10.5).FontWeight(600).TextColor(tones.Tertiary).Padding(3, 8, 1, 8)
	yOff += branchHdrH + branchGap
	first, last, topPad, botPad, _ := kit.VirtualRowRange(scrollY, viewH, yOff, branchRowH, branchGap, len(lists.localList), 120)
	if topPad > 0 {
		ui.Box(c.Key("ws-br-loc-top-" + blk.ID)).FillWidth().Height(topPad).Shrink(0)
	}
	for i := first; i < last; i++ {
		item := lists.localList[i]
		isCur := item.Current || item.Name == sum.Branch
		hasOtherWT := strings.TrimSpace(item.WorktreePath) != "" &&
			filepath.Clean(strings.TrimSpace(item.WorktreePath)) != filepath.Clean(strings.TrimSpace(root))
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
			ui.Text(c, item.Name).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if isCur {
				ui.Box(c).Padding(1, 5).Radius(4).Background(p.Accent.Alpha(0.14)).Children(func() {
					ui.Text(c, tx.WtBadgeCurrent()).FontSize(10).TextColor(p.Accent).SingleLine()
				})
			}
			if hasOtherWT {
				ui.Box(c).Padding(1, 5).Radius(4).Background(surf.SegmentTrackBg).Children(func() {
					ui.Text(c, tx.WtBadgeWorktree()).FontSize(10).TextColor(tones.Secondary).SingleLine()
				})
			}
			if item.IsDefault {
				ui.Box(c).Padding(1, 5).Radius(4).Background(surf.SegmentTrackBg).Children(func() {
					ui.Text(c, tx.WtBadgeDefault()).FontSize(10).TextColor(tones.Tertiary).SingleLine()
				})
			}
			if isCur {
				kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
			}
		})
		row.OnClick(func() {
			if isCur {
				pv.closeAllTDMenus()
				return
			}
			if hasOtherWT {
				if blk != nil && blk.SessionID != "" {
					if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.HasActiveWork() {
						a.shell().QueueToast("warning", tx.WtBranchReuseBusyToast(), "")
						return
					}
				}
				a.agentRebindSessionToWorktree(blk.ID, sid, blk.SessionID, item.WorktreePath, item.Name)
				return
			}
			pv.wsGitA.wsBranchHold = item.Name
			pv.wsGitA.wsBranchHoldUntil = time.Now().Add(4 * time.Second)
			doCheckout(item.Name, false, "")
		})
	}
	if botPad > 0 {
		ui.Box(c.Key("ws-br-loc-bot-" + blk.ID)).FillWidth().Height(botPad).Shrink(0)
	}
	return yOff + float32(len(lists.localList))*(branchRowH+branchGap)
}

func renderTDBranchRemoteSection(
	c *ui.Context, args threadDetailsCtrlArgs, lists tdBranchListData, yOff, viewH, scrollY float32, doCheckout func(string, bool, string),
) {
	tones, surf, tx, blk := args.tones, args.surf, args.tx, args.blk
	const branchRowH, branchGap, branchHdrH = float32(28), float32(1), float32(20)
	if len(lists.remoteList) == 0 {
		return
	}
	ui.Text(c, tx.TdBranchRemoteSection()).FontSize(10.5).FontWeight(600).TextColor(tones.Tertiary).Padding(5, 8, 1, 8)
	yOff += branchHdrH + 2 + branchGap
	first, last, topPad, botPad, _ := kit.VirtualRowRange(scrollY, viewH, yOff, branchRowH, branchGap, len(lists.remoteList), 120)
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
			ui.Text(c, item.Name).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Box(c).Padding(1, 5).Radius(4).Background(surf.SegmentTrackBg).Children(func() {
				ui.Text(c, tx.WtBadgeRemote()).FontSize(10).TextColor(tones.Tertiary).SingleLine()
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

func (a *app) renderThreadDetailsBranchPickerPopover(c *ui.Context, args threadDetailsCtrlArgs, anchor ui.Element) {
	t, p, tones, surf, tx, blk, pv, sid, root :=
		args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.pv, args.sid, args.root
	disableMotion := a.agentMotionDisabled(c)
	if !pv.wsGitA.wsBranchesLoading && pv.wsGitA.wsBranchesRoot != root {
		a.loadWorkspacePopoverBranches(blk.ID, pv, sid, root)
	}

	doCheckout := func(branchName string, create bool, startPoint string) {
		if pv.wsGitA.wsCheckoutBusy || strings.TrimSpace(branchName) == "" {
			return
		}
		pv.wsGitA.wsCheckoutBusy = true
		pv.wsGitA.wsBranchesErr = ""
		a.checkoutGitBranchForServer(sid, kongrpc.FSGitCheckoutInput{
			Path:       root,
			Branch:     strings.TrimSpace(branchName),
			Create:     create,
			StartPoint: strings.TrimSpace(startPoint),
		}, func(out kongrpc.FSGitCheckoutOutput, err error) {
			cur := a.agent.panes[blk.ID]
			if cur == nil {
				return
			}
			cur.wsGitA.wsCheckoutBusy = false
			if err != nil {
				cur.wsGitA.wsBranchesErr = err.Error()
			} else {
				cur.wsGitA.wsBranchesErr = ""
				cur.wsGitA.wsBranchQuery = ""
				cur.wsGitA.wsBranchesRoot = ""
				cur.closeAllTDMenus()
				a.shell().QueueToast("success", tx.WorkspaceBranchSwitchedTitle(), out.Branch)
			}
			a.invalidateAllWindows()
		})
	}

	renderTDAnchoredPopover(c, "td-branch-pop-"+blk.ID, anchor, &pv.tdMenusA.tdBranchMenuOpen, 288, surf, func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			lists := collectTDBranchLists(pv.wsGitA.wsBranches, pv.wsGitA.wsBranchQuery)
			a.renderTDBranchPickerHeader(c, args, lists, doCheckout)

			if pv.wsGitA.wsBranchesLoading || pv.wsGitA.wsCheckoutBusy {
				ui.Row(c).FillWidth().Padding(8).Center().Gap(6).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
					lbl := tx.GitChangesLoading()
					if pv.wsGitA.wsCheckoutBusy {
						lbl = tx.WorkspaceSwitchingBranch()
					}
					ui.Text(c, lbl).FontSize(12).TextColor(tones.Secondary)
				})
				return
			}

			branchScrollEl := ui.Scroll(c.Key("ws-branch-list-"+blk.ID)).FillWidth().MaxHeight(220).
				TrackScroll(&pv.tdLayout.tdBranchScroll).ScrollbarAxes(false, true)
			branchViewH := branchScrollEl.LayoutBounds().H
			if branchViewH <= 0 {
				branchViewH = 220
			}
			branchScrollEl.Children(func() {
				ui.Column(c).FillWidth().Gap(1).Children(func() {
					scrollY := pv.tdLayout.tdBranchScroll.Y
					yOff := a.renderTDBranchLocalSection(c, args, lists, branchViewH, scrollY, doCheckout)
					renderTDBranchRemoteSection(c, args, lists, yOff, branchViewH, scrollY, doCheckout)
					if len(lists.localList) == 0 && len(lists.remoteList) == 0 && lists.qTrim == "" {
						ui.Text(c, tx.WorkspaceBranchesEmpty()).FontSize(12).TextColor(tones.Tertiary).Padding(8)
					}
				})
			})

			if lists.hasAnyRemote {
				ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(surf.PopoverBorder)
				remToggle := ui.ButtonBase(c.Key("td-br-from-remote-"+blk.ID)).
					FillWidth().Height(28).Padding(0, 8).Radius(6).Gap(8).AlignItems(ui.Center).
					Label(tx.TdBranchStartFromRemote()).AccessSelected(pv.tdMenusB.tdStartFromRemote)
				if remToggle.Hovered() {
					remToggle.Background(surf.RowHover)
				}
				remToggle.Children(func() {
					chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
					if pv.tdMenusB.tdStartFromRemote {
						chk.Background(p.Accent).Children(func() { kit.CheckIcon.StandardView(c, p.AccentOnSolid) })
					} else {
						chk.Border(1, surf.PopoverBorder)
					}
					ui.Text(c, tx.TdBranchStartFromRemote()).FontSize(12).TextColor(tones.Secondary).SingleLine().Grow(1)
				})
				remToggle.OnClick(func() {
					pv.tdMenusB.tdStartFromRemote = !pv.tdMenusB.tdStartFromRemote
				})
			}
		})
	})
}

func (a *app) renderThreadDetailsGitActionsPopover(
	c *ui.Context, args threadDetailsCtrlArgs, splitWrap ui.Element, runDirectGitOp func(string),
) {
	p, tones, surf, tx, blk, pv, sid, root, sum :=
		args.p, args.tones, args.surf, args.tx, args.blk, args.pv, args.sid, args.root, args.sum
	renderTDAnchoredPopover(c, "td-git-actions-pop-"+blk.ID, splitWrap, &pv.tdMenusA.tdGitActionsMenuOpen, 232, surf, func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			addMenuAction := func(key string, icon kit.IconRef, label string, enabled bool, reason string, isDefault bool, run func()) {
				row := ui.ButtonBase(c.Key(key)).
					FillWidth().Height(29).Padding(0, 9).Radius(7).Gap(9).AlignItems(ui.Center).
					Label(label).Disabled(!enabled || pv.wsGitB.wsGitBusy)
				if !enabled && reason != "" {
					row.Tooltip(reason)
				}
				if enabled && !pv.wsGitB.wsGitBusy {
					if row.Hovered() {
						row.Background(surf.RowHover)
					}
				} else {
					row.Opacity(0.48)
				}
				row.Children(func() {
					icon.StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
					if isDefault {
						kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
					}
				})
				row.OnClick(func() {
					if enabled && !pv.wsGitB.wsGitBusy {
						run()
					}
				})
			}

			curDef := prefs.NormalizeDefaultGitAction(a.prefs.Interface.DefaultGitAction)
			hasDirty := sum.ChangedFiles > 0

			addMenuAction("ws-gm-commit-"+blk.ID, kit.WSCommitIcon, tx.WorkspaceGitActionCommit(),
				hasDirty, tx.TdGitReasonClean(), curDef == "commit", func() {
					a.prefs.Interface.DefaultGitAction = "commit"
					a.preferencesChanged()
					a.openThreadDetailsCommitModal(blk.ID, pv, "commit", sid, root, sum)
				})

			canCommitPush := sum.HasRemote && (hasDirty || sum.Ahead > 0 || sum.Upstream == "")
			cpReason := tx.TdGitReasonClean()
			if !sum.HasRemote {
				cpReason = tx.TdGitReasonNoRemote()
			}
			addMenuAction("ws-gm-cp-"+blk.ID, kit.WSCloudUploadIcon, tx.WorkspaceGitActionCommitPush(),
				canCommitPush, cpReason, curDef == "commit_push", func() {
					a.prefs.Interface.DefaultGitAction = "commit_push"
					a.preferencesChanged()
					a.openThreadDetailsCommitModal(blk.ID, pv, "commit_push", sid, root, sum)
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

			addMenuAction("ws-gm-pr-"+blk.ID, kit.WSPullRequestIcon, tx.WorkspaceGitActionCreatePR(),
				sum.HasRemote && sum.HasGH, tx.WorkspaceGitGHMissing(), curDef == "create_pr", func() {
					a.prefs.Interface.DefaultGitAction = "create_pr"
					a.preferencesChanged()
					a.openThreadDetailsCommitModal(blk.ID, pv, "create_pr", sid, root, sum)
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

func (a *app) renderThreadDetailsGitActionsRow(c *ui.Context, args threadDetailsCtrlArgs) {
	t, p, tones, surf, tx, blk, pv, sid, root, sum :=
		args.t, args.p, args.tones, args.surf, args.tx, args.blk, args.pv, args.sid, args.root, args.sum
	disableMotion := a.agentMotionDisabled(c)
	prefMode := prefs.NormalizeDefaultGitAction(a.prefs.Interface.DefaultGitAction)
	if prefMode == "commit_push" && !sum.HasRemote {
		prefMode = "commit"
	}

	// Smart primary action matching T3 Code GitActionsControl.logic.ts
	primaryMode := prefMode
	primaryEnabled := true
	disabledReason := ""
	switch {
	case sum.ChangedFiles > 0:
		primaryMode = prefMode
		if primaryMode == "create_pr" && !sum.HasGH {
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
		if pv.wsGitB.wsGitBusy {
			return
		}
		pv.wsGitB.wsGitBusy = true
		pv.wsGitB.wsGitErr = ""
		pv.closeAllTDMenus()
		a.execGitActionForServer(sid, kongrpc.FSGitActionInput{
			Path:   root,
			Action: op,
		}, func(out kongrpc.FSGitActionOutput, err error) {
			cur := a.agent.panes[blk.ID]
			if cur != nil {
				cur.wsGitB.wsGitBusy = false
			}
			if err != nil {
				a.shell().QueueErrorToast(err)
			} else {
				a.toastGitActionSuccess(out, a.msg())
			}
			a.invalidateAllWindows()
		})
	}

	actLbl := a.gitActionLabel(tx, primaryMode)
	actIcon := gitActionIcon(primaryMode)
	menuOpen := pv.tdMenusA.tdGitActionsMenuOpen

	rowH := a.touchControlSize(c, 32)
	moreW := a.touchControlSize(c, 28)
	splitWrap := ui.Row(c.Key("ws-row-git-wrap-" + blk.ID)).FillWidth().Height(rowH).Radius(8).AlignItems(ui.Center)
	splitWrap.Children(func() {
		mainBtn := ui.ButtonBase(c.Key("ws-row-git-main-"+blk.ID)).Grow(1).MinWidth(0).Height(rowH).
			Padding(0, 6, 0, 10).Radius(8).Gap(10).AlignItems(ui.Center).
			Label(actLbl).Disabled(!primaryEnabled || pv.wsGitB.wsGitBusy)
		if !primaryEnabled && disabledReason != "" {
			mainBtn.Tooltip(disabledReason)
		}
		if primaryEnabled && !pv.wsGitB.wsGitBusy {
			if mainBtn.Pressed() {
				mainBtn.Background(p.Pressed)
			} else if mainBtn.Hovered() {
				mainBtn.Background(surf.RowHover)
			}
		} else {
			mainBtn.Opacity(0.5)
		}
		mainBtn.Children(func() {
			if pv.wsGitB.wsGitBusy {
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
			} else {
				actIcon.StandardView(c, tones.Secondary).Shrink(0)
			}
			ui.Text(c, actLbl).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		mainBtn.OnClick(func() {
			if !primaryEnabled || pv.wsGitB.wsGitBusy {
				return
			}
			switch primaryMode {
			case "push", "pull":
				runDirectGitOp(primaryMode)
			default:
				a.openThreadDetailsCommitModal(blk.ID, pv, primaryMode, sid, root, sum)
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
			next := !pv.tdMenusA.tdGitActionsMenuOpen
			pv.closeAllTDMenus()
			pv.tdMenusA.tdGitActionsMenuOpen = next
		})
	})

	if menuOpen {
		a.renderThreadDetailsGitActionsPopover(c, args, splitWrap, runDirectGitOp)
	}
}

func (a *app) renderThreadDetailsDiffRow(
	c *ui.Context, p kit.Palette, tones agentTones, surf kit.AgentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, sum kongrpc.FSGitSummaryOutput,
) {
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
	a.styleThreadDetailsRow(c, changesBtn, p, surf, false, false)
	changesBtn.Children(func() {
		kit.RpDiffIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.GitChangesPaneTitle()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Shrink(0)
			ui.Text(c, tx.GitChangesBasePrefix(baseShort)).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
		})
		if sum.ChangedFiles == 0 && sum.TotalAdditions == 0 && sum.TotalDeletions == 0 {
			ui.Text(c, tx.GitChangesCleanShort()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		} else {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, "+"+kit.FormatGitStatCount(sum.TotalAdditions)).FontSize(12).FontWeight(500).TextColor(p.Success).FontFeatures("tnum").SingleLine()
				ui.Text(c, "-"+kit.FormatGitStatCount(sum.TotalDeletions)).FontSize(12).FontWeight(500).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
			})
		}
	})
	changesBtn.OnClick(func() {
		dismissTransientThreadDetails(a.agent.panes[blk.ID])
		a.openRightPanelSurface(blk.ID, rpKindDiff, effBase)
	})
}
