package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"os"
	"strings"
	"time"
)

func (pv *agentPaneView) closeAllTDMenus() {
	if pv == nil {
		return
	}
	pv.tdMenusA.tdOpenMenu = ""
	pv.tdMenusA.tdEnvMenuOpen = false
	pv.tdMenusA.tdOpenInMenuOpen = false
	pv.tdMenusA.tdScriptsMenuOpen = false
	pv.tdMenusA.tdBranchMenuOpen = false
	pv.tdMenusA.tdGitActionsMenuOpen = false
	pv.tdMenusA.tdVisibilityMenuOpen = false
}

func (pv *agentPaneView) anyTDMenuOpen() bool {
	if pv == nil {
		return false
	}
	return pv.tdMenusA.tdEnvMenuOpen || pv.tdMenusA.tdOpenInMenuOpen || pv.tdMenusA.tdScriptsMenuOpen || pv.tdMenusA.tdBranchMenuOpen || pv.tdMenusA.tdGitActionsMenuOpen || pv.tdMenusA.tdVisibilityMenuOpen
}

func renderTDAnchoredPopover(c *ui.Context, key string, anchor ui.Element, open *bool, width float32, surf kit.AgentSurfaceSpec, build func()) {
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: key, Open: open, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(panel ui.Element, sheet bool) {
		if sheet {
			ui.Scroll(c.Key(key + "-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 0, 8, 0).Gap(4).Children(build)
			})
			return
		}
		panel.Margin(6, 0, 0, 0).Width(width).Padding(6).Gap(3).Radius(12).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.24)).Children(build)
	})
}

type workspaceEnvOption struct {
	ServerID string
	Label    string
	IsLocal  bool
}

func (a *app) workspaceEnvironmentOptions(tx locales.Messages) []workspaceEnvOption {
	localLabel := a.serverLabel(localServerID)
	if h, err := os.Hostname(); err == nil {
		h = strings.TrimSuffix(strings.TrimSpace(h), ".local")
		if h != "" && a.prefs.Interface.Language != "zh-Hans" {
			localLabel = h
		}
	}
	out := []workspaceEnvOption{
		{ServerID: localServerID, Label: localLabel, IsLocal: true},
	}
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		lbl := strings.TrimSpace(rec.Label)
		if lbl == "" {
			lbl = rec.ID
		}
		out = append(out, workspaceEnvOption{
			ServerID: rec.ID,
			Label:    lbl,
			IsLocal:  false,
		})
	}
	return out
}

func (a *app) openAgentWorkspacePopover(c *ui.Context, blockID, subView string) {
	if a == nil || blockID == "" {
		return
	}
	wl := a.ensureLayout()
	blk := wl.Blocks[blockID]
	if blk == nil {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	pv.pickerUI.modelPickerOpen = false
	pv.reqDeck.reviewPopoverOpen = false
	pv.reqDeck.contextPopoverOpen = false
	pv.reqDeck.creationPopoverOpen = false
	pv.wsGitB.wsGitErr = ""
	pv.wsGitA.wsBranchesErr = ""
	pv.wsGitA.wsScriptErr = ""

	sid, root, _, hasProj := a.agentBlockEffectiveServerAndRoot(blk)
	var sum kongrpc.FSGitSummaryOutput
	if hasProj && root != "" {
		sum, _, _ = a.agentGitSummaryForServer(sid, root, "HEAD", true)
	}

	if subView == "git_action" {
		if pv.wsGitB.wsGitActionMode == "" {
			pv.wsGitB.wsGitActionMode = prefs.NormalizeDefaultGitAction(a.prefs.Interface.DefaultGitAction)
		}
		a.openThreadDetailsCommitModal(blockID, pv, pv.wsGitB.wsGitActionMode, sid, root, sum)
		return
	}

	paneW := blk.lastBounds.W
	if paneW <= 0 && c != nil {
		paneW = a.estimatedCanvasWidth(c)
	}
	if _, inlineOK := a.resolveInlineThreadDetailsPlacement(c, blk, pv, paneW); inlineOK {
		if !a.prefs.Interface.ThreadDetailsOpen {
			a.prefs.Interface.ThreadDetailsOpen = true
			a.preferencesChanged()
		}
		pv.closeAllTDMenus()
		switch subView {
		case "branches":
			pv.tdMenusA.tdBranchMenuOpen = true
			if hasProj && root != "" {
				a.loadWorkspacePopoverBranches(blockID, pv, sid, root)
			}
		case "env":
			pv.tdMenusA.tdEnvMenuOpen = true
		case "open_in":
			pv.tdMenusA.tdOpenInMenuOpen = true
		case "git_menu":
			pv.tdMenusA.tdGitActionsMenuOpen = true
		}
		a.invalidateAllWindows()
		return
	}

	pv.wsGitA.workspacePopoverOpen = true
	if c != nil && !a.agentMotionDisabled(c) && !c.Instant() {
		pv.wsGitA.workspacePopoverOpenedAt = c.Now()
	} else {
		pv.wsGitA.workspacePopoverOpenedAt = time.Time{}
	}
	pv.closeAllTDMenus()
	if subView == "branches" {
		pv.tdMenusA.tdBranchMenuOpen = true
		if hasProj && root != "" {
			a.loadWorkspacePopoverBranches(blockID, pv, sid, root)
		}
	}
	a.invalidateAllWindows()
}

func (a *app) openAgentWorkspaceGitAction(c *ui.Context, blockID, mode string) {
	pv := a.agent.ensurePaneView(blockID)
	pv.wsGitB.wsGitActionMode = prefs.NormalizeDefaultGitAction(mode)
	a.openAgentWorkspacePopover(c, blockID, "git_action")
}

func (a *app) loadWorkspacePopoverBranches(blockID string, pv *agentPaneView, sid, root string) {
	if pv == nil || root == "" || pv.wsGitA.wsBranchesLoading {
		return
	}
	pv.wsGitA.wsBranchesLoading = true
	pv.wsGitA.wsBranchesErr = ""
	a.fetchGitBranchesForServer(sid, root, func(out kongrpc.FSGitBranchesOutput, err error) {
		cur := a.agent.panes[blockID]
		if cur == nil {
			return
		}
		cur.wsGitA.wsBranchesLoading = false
		if err != nil {
			cur.wsGitA.wsBranchesErr = err.Error()
		} else {
			cur.wsGitA.wsBranchesRoot = root
			cur.wsGitA.wsBranches = out.Branches
		}
		a.invalidateAllWindows()
	})
}

func (a *app) prepareWorkspaceGitActionForm(blockID string, pv *agentPaneView, sid, root string, sum kongrpc.FSGitSummaryOutput) {
	if pv == nil {
		return
	}
	genKey := sid + "::" + root
	if pv.wsGitB.wsGitMsgGenKey != genKey {
		pv.wsGitB.wsGitMsgGenKey = genKey
		pv.wsGitB.wsGitMsg = ""
		pv.wsGitB.wsGitMsgDirty = false
		pv.wsGitB.wsPRTitle = ""
		pv.wsGitB.wsPRBase = ""
	}
	pv.wsGitB.wsGitErr = ""
	pv.wsGitB.wsGitStageAll = len(sum.Files) > 0 && !sum.HasStaged
	if pv.wsGitB.wsGitActionMode == "create_pr" && strings.TrimSpace(pv.wsGitB.wsPRBase) == "" {
		if sum.DefaultBranch != "" && sum.DefaultBranch != sum.Branch {
			pv.wsGitB.wsPRBase = sum.DefaultBranch
		}
	}
}

func (a *app) requestWorkspaceCommitMessage(blockID string, pv *agentPaneView, sid, root string) {
	if pv == nil || root == "" || pv.wsGitB.wsGitMsgGenLoading {
		return
	}
	pv.wsGitB.wsGitMsgGenLoading = true
	a.execGitActionForServer(sid, kongrpc.FSGitActionInput{
		Path:   root,
		Action: "generate_message",
	}, func(out kongrpc.FSGitActionOutput, err error) {
		cur := a.agent.panes[blockID]
		if cur == nil {
			return
		}
		cur.wsGitB.wsGitMsgGenLoading = false
		if err == nil && strings.TrimSpace(out.GeneratedMessage) != "" && !cur.wsGitB.wsGitMsgDirty {
			cur.wsGitB.wsGitMsg = strings.TrimSpace(out.GeneratedMessage)
			if cur.wsGitB.wsGitActionMode == "create_pr" && strings.TrimSpace(cur.wsGitB.wsPRTitle) == "" {
				firstLine, _, _ := strings.Cut(cur.wsGitB.wsGitMsg, "\n")
				cur.wsGitB.wsPRTitle = strings.TrimSpace(firstLine)
			}
		}
		a.invalidateAllWindows()
	})
}

func (a *app) gitActionLabel(tx locales.Messages, mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "commit":
		return tx.WorkspaceGitActionCommit()
	case "push":
		return tx.TdGitActionPush()
	case "pull":
		return tx.WorkspaceGitActionPull()
	case "create_pr":
		return tx.WorkspaceGitActionCreatePR()
	default:
		return tx.WorkspaceGitActionCommitPush()
	}
}

func gitActionIcon(mode string) kit.IconRef {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "commit":
		return kit.WSCommitIcon
	case "create_pr":
		return kit.WSPullRequestIcon
	default:
		return kit.WSCloudUploadIcon
	}
}

func threadDetailsItemLabel(tx locales.Messages, id string) string {
	switch id {
	case "runContext":
		return tx.TdItemRunContext()
	case "openIn":
		return tx.TdItemOpenIn()
	case "scripts":
		return tx.TdItemScripts()
	case "branch":
		return tx.TdItemBranch()
	case "gitActions":
		return tx.TdItemGitActions()
	case "diff":
		return tx.TdItemDiff()
	case "servers":
		return tx.TdItemServers()
	case "automations":
		return tx.TdItemAutomations()
	case "lineage":
		return tx.TdItemLineage()
	case "sideChats":
		return tx.TdItemSideChats()
	case "usageLimits":
		return tx.TdItemUsageLimits()
	case "contextWindow":
		return tx.TdItemContextWindow()
	default:
		return id
	}
}

func (a *app) attachThreadDetailsVisibilityContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key string, tx locales.Messages) {
	items := []phoneActionSheetItem{
		{label: tx.TdShowInThreadDetails(), disabled: true},
		{separator: true},
	}
	for _, spec := range prefs.AllThreadDetailsItemSpecs {
		itemID := spec.ID
		vis := a.isThreadDetailsItemVisible(itemID)
		lbl := threadDetailsItemLabel(tx, itemID)
		desktopLbl := lbl
		if !kit.IsPhoneWorkspace(c) {
			if vis {
				desktopLbl = "✓ " + lbl
			} else {
				desktopLbl = "   " + lbl
			}
		}
		items = append(items, phoneActionSheetItem{
			label:   desktopLbl,
			checked: vis && kit.IsPhoneWorkspace(c),
			run:     func() { a.setThreadDetailsItemVisible(itemID, !vis) },
		})
	}
	items = append(items,
		phoneActionSheetItem{separator: true},
		phoneActionSheetItem{
			label:    tx.TdResetToDefault(),
			disabled: a.isDefaultThreadDetailsVisibility(),
			run:      func() { a.resetThreadDetailsVisibility() },
		},
	)
	a.attachAdaptiveContextMenu(c, p, el, key, tx.TdShowInThreadDetails(), items)
}

func (a *app) renderAgentWorkspaceHeaderActions(c *ui.Context, args workspaceHeaderActionsArgs) {
	t, p, tx, wl, win, blk, headerActionTone, actionGap, canClosePane, leafW :=
		args.t, args.p, args.tx, args.wl, args.win, args.blk, args.headerActionTone, args.actionGap, args.canClosePane, args.leafW
	pv := a.agent.ensurePaneView(blk.ID)
	disableMotion := a.agentMotionDisabled(c)
	termOpen := a.findOwnedTerminalBlock(win, blk) != nil
	rightPanelOpen := a.findOwnedRightPanelBlock(win, blk) != nil && (win == nil || win.ZoomedBlockID != blk.ID)

	paneW := leafW
	if paneW <= 0 {
		paneW = blk.lastBounds.W
	}
	if paneW <= 0 {
		paneW = a.estimatedCanvasWidth(c)
	}
	_, inlineMode := a.resolveInlineThreadDetailsPlacement(c, blk, pv, paneW)
	// Aligned with T3 Code's ThreadDetailsCard.tsx: leaving popover mode clears the
	// popover flag so returning to narrow width later never reopens it unasked.
	if inlineMode && pv.wsGitA.workspacePopoverOpen {
		pv.wsGitA.workspacePopoverOpen = false
	}
	detailsActive := (inlineMode && a.prefs.Interface.ThreadDetailsOpen) || (!inlineMode && pv.wsGitA.workspacePopoverOpen)

	var menuBtn ui.Element
	ui.Row(c.Key("leaf-hdr-actions-" + blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		renderHdrBtn := func(key string, icon kit.IconRef, label string, active bool, onClick func()) ui.Element {
			size := kit.WorkspaceControlSize(c, 24)
			r := float32(6)
			if kit.UsesTouchControls(c) {
				size = max(size, 38)
				r = 8
			}
			btn := ui.ButtonBase(c.Key(key)).Size(size, size).Center().Shrink(0).Radius(r).
				Label(label).Tooltip(label).AccessSelected(active)
			tone := headerActionTone
			if active {
				btn.Background(p.SurfaceSubtle)
				tone = p.Accent
			}
			if btn.Pressed() {
				btn.Background(p.Pressed)
				tone = p.Text
			} else if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
				tone = p.Text
			}
			kit.ApplyTouchPressScale(c, btn, 0.92, disableMotion)
			btn.Children(func() { icon.ActionView(c, tone) })
			btn.OnClick(func() {
				a.touchHapticSelection(c)
				if onClick != nil {
					onClick()
				}
			})
			return btn
		}

		if blk.SessionID != "" {
			sv := a.agent.sessions[blk.SessionID]
			refreshing := sv != nil && sv.hydration.forceRefreshing
			renderHdrBtn("ws-hdr-refresh-"+blk.ID, kit.RefreshIcon, tx.WorkspaceForceRefreshTooltip(), refreshing, func() {
				a.agentForceRefreshSession(blk.SessionID)
			})
		}

		menuBtn = renderHdrBtn("ws-hdr-menu-"+blk.ID, kit.WSMenuHeaderIcon, tx.WorkspaceMenuTooltip(), detailsActive, func() {
			if inlineMode {
				a.prefs.Interface.ThreadDetailsOpen = !a.prefs.Interface.ThreadDetailsOpen
				if !a.prefs.Interface.ThreadDetailsOpen {
					pv.closeAllTDMenus()
				} else {
					sid, root, _, hasProj := a.agentBlockEffectiveServerAndRoot(blk)
					if hasProj && root != "" {
						a.agentGitSummaryForServer(sid, root, "HEAD", true)
					}
				}
				a.preferencesChanged()
				return
			}
			if pv.wsGitA.workspacePopoverOpen {
				pv.wsGitA.workspacePopoverOpen = false
				pv.closeAllTDMenus()
				return
			}
			a.openAgentWorkspacePopover(c, blk.ID, "")
		})

		// T3 Code coordination: when RightPanel is open, [↗] [_] [|] move to the RightPanel top bar,
		// leaving ONLY [=] on the Chat header!
		if !rightPanelOpen {
			renderHdrBtn("ws-hdr-term-"+blk.ID, kit.WSTerminalDrawerIcon, tx.WorkspaceToggleTerminalTooltip(), termOpen, func() {
				a.toggleWorkspaceTerminalSplit(blk.ID)
			})

			hiddenTabs := a.hiddenRightPanelTabCount(win, blk)
			changesBtn := renderHdrBtn("ws-hdr-changes-"+blk.ID, kit.WSChangesPanelIcon, tx.WorkspaceToggleChangesTooltip(), false, func() {
				a.toggleWorkspaceRightPanel(blk.ID)
			})
			if hiddenTabs > 0 {
				changesBtn.Tooltip(tx.WorkspaceToggleChangesHiddenTooltip(hiddenTabs))
				changesBtn.DrawOver(func(pt *ui.Painter, r ui.Rect) {
					dotSz := float32(5)
					pt.Fill(ui.Rect{X: r.X + r.W - dotSz - 3, Y: r.Y + 3, W: dotSz, H: dotSz}, p.Accent, dotSz/2)
				})
			}

			if canClosePane {
				renderHdrBtn("ws-hdr-close-"+blk.ID, kit.CloseIcon, tx.LayoutClosePane(), false, func() {
					wl.closeBlock(blk.ID)
					a.syncAgentAttachments()
					a.recordWorkspaceNav()
				})
			}
		}
	})

	if !inlineMode && (pv.wsGitA.workspacePopoverOpen || kit.IsPhoneWorkspace(c)) {
		a.renderNarrowThreadDetailsPopover(c, threadDetailsCtrlArgs{t: t, p: p, tx: tx, blk: blk, pv: pv}, menuBtn)
	}
}

func (a *app) renderAgentWorkspacePopoverSheet(
	c *ui.Context, t *ui.Theme, p kit.Palette, _ kit.UIMetrics, tx locales.Messages,
	blk *UIBlock, anchor ui.Element,
) {
	pv := a.agent.panes[blk.ID]
	if pv == nil {
		return
	}
	a.renderNarrowThreadDetailsPopover(c, threadDetailsCtrlArgs{t: t, p: p, tx: tx, blk: blk, pv: pv}, anchor)
}

func (a *app) renderNarrowThreadDetailsPopover(c *ui.Context, args threadDetailsCtrlArgs, anchor ui.Element) {
	t, p, tx, blk, pv := args.t, args.p, args.tx, args.blk, args.pv
	if pv == nil {
		return
	}
	if !pv.wsGitA.workspacePopoverOpen && !kit.IsPhoneWorkspace(c) {
		return
	}
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)

	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: "ws-pop-sheet-" + blk.ID, Open: &pv.wsGitA.workspacePopoverOpen, Title: tx.WorkspaceMenuTooltip(),
		SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, OnOpenSheet: func() { pv.compFocus.composerFocused = false }}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			if pv.anyTDMenuOpen() {
				pv.closeAllTDMenus()
				return
			}
			pv.wsGitA.workspacePopoverOpen = false
		})
		if sheet {
			tones := a.agentChatTones(t, p)
			btnSz := a.touchControlSize(c, 28)
			ui.Row(c).FillWidth().Padding(0, 2, 6, 4).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, tx.TdTitle()).FontSize(15).FontWeight(600).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				visBtn := ui.ButtonBase(c.Key("ws-sheet-vis-"+blk.ID)).Size(btnSz, btnSz).Radius(btnSz / 2).Center().Shrink(0).
					Label(tx.TdShowInThreadDetails()).Tooltip(tx.TdShowInThreadDetails())
				kit.ApplyTouchPressScale(c, visBtn, 0.92, disableMotion)
				visBtn.Children(func() {
					pill := ui.Box(c).Size(36, 36).Radius(18).Center().Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
					if pv.tdMenusA.tdVisibilityMenuOpen {
						pill.Background(surf.RowSelected)
					} else if visBtn.Pressed() {
						pill.Background(p.Pressed)
					} else if kit.TouchHover(c, visBtn) {
						pill.Background(surf.RowHover)
					}
					pill.Children(func() { kit.TdSlidersIcon.StandardView(c, tones.Secondary) })
				})
				visBtn.OnClick(func() {
					a.touchHapticSelection(c)
					next := !pv.tdMenusA.tdVisibilityMenuOpen
					pv.closeAllTDMenus()
					pv.tdMenusA.tdVisibilityMenuOpen = next
				})
				if pv.tdMenusA.tdVisibilityMenuOpen || kit.IsPhoneWorkspace(c) {
					a.renderThreadDetailsVisibilityPopover(c, threadDetailsCtrlArgs{p: p, tones: tones, surf: surf, tx: tx, blk: blk, pv: pv}, visBtn)
				}
				closeBtn := ui.ButtonBase(c.Key("ws-sheet-close-"+blk.ID)).Size(btnSz, btnSz).Radius(btnSz / 2).Center().Shrink(0).
					Label(tx.LayoutClosePane())
				kit.ApplyTouchPressScale(c, closeBtn, 0.92, disableMotion)
				closeBtn.Children(func() {
					pill := ui.Box(c).Size(36, 36).Radius(18).Center().Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
					if closeBtn.Pressed() {
						pill.Background(p.Pressed)
					} else if kit.TouchHover(c, closeBtn) {
						pill.Background(surf.RowHover)
					}
					pill.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
				})
				closeBtn.OnClick(func() {
					a.touchHapticLight(c)
					pv.closeAllTDMenus()
					pv.wsGitA.workspacePopoverOpen = false
				})
			})
			ui.Scroll(c.Key("ws-pop-sheet-scroll-"+blk.ID)).FillWidth().Grow(1).MinHeight(0).
				TrackScroll(&pv.tdLayout.tdCardScroll).ScrollbarAxes(false, true).Children(func() {
				ui.Column(c).FillWidth().Padding(0, 0, max(float32(14), a.viewport.SafeBottom+8), 0).Children(func() {
					a.renderThreadDetailsCardBody(c, threadDetailsCardArgs{t: t, p: p, tx: tx, blk: blk, pv: pv, density: tdDensityFull, inSheet: true})
				})
			})
			return
		}
		winW, winH := c.Size()
		top, right, bottom, left := c.SafeArea()
		popW := threadDetailsCardWidth
		if winW > 0 {
			popW = min(threadDetailsCardWidth, max(240, winW-left-right-24))
		}
		popoverMaxH := float32(520)
		if winH > 0 {
			// Matches T3 Code's max-h-[min(calc(100dvh-6.5rem),calc(var(--available-height,100dvh)-1rem))]
			// while respecting iOS/iPadOS safe areas and on-screen keyboard insets.
			popoverMaxH = max(180, min(winH-104, winH-top-bottom-56))
		}
		density := resolveThreadDetailsCardDensity(popoverMaxH, pv.tdLayout.tdCardCoreFullH, pv.tdLayout.tdCardCoreCompactH)
		panel.Width(popW).MaxHeight(popoverMaxH).Radius(16).Padding(0).Clip().
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.24))
		a.attachThreadDetailsVisibilityContextMenu(c, p, panel, "td-vis-pop-"+blk.ID, tx)
		panel.Children(func() {
			if a.useTouchUI(c) {
				tones := a.agentChatTones(t, p)
				btnSz := a.touchControlSize(c, 28)
				ui.Row(c).FillWidth().Padding(6, 8, 2, 12).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, tx.TdTitle()).FontSize(13).FontWeight(600).TextColor(tones.Secondary).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					visBtn := ui.ButtonBase(c.Key("ws-pop-vis-"+blk.ID)).Size(btnSz, btnSz).Radius(8).Center().Shrink(0).
						Label(tx.TdShowInThreadDetails()).Tooltip(tx.TdShowInThreadDetails())
					if pv.tdMenusA.tdVisibilityMenuOpen {
						visBtn.Background(surf.RowSelected)
					} else if visBtn.Pressed() {
						visBtn.Background(p.Pressed)
					} else if visBtn.Hovered() {
						visBtn.Background(surf.RowHover)
					}
					visBtn.Children(func() { kit.TdSlidersIcon.StandardView(c, tones.Secondary) })
					visBtn.OnClick(func() {
						next := !pv.tdMenusA.tdVisibilityMenuOpen
						pv.closeAllTDMenus()
						pv.tdMenusA.tdVisibilityMenuOpen = next
					})
					if pv.tdMenusA.tdVisibilityMenuOpen {
						a.renderThreadDetailsVisibilityPopover(c, threadDetailsCtrlArgs{p: p, tones: tones, surf: surf, tx: tx, blk: blk, pv: pv}, visBtn)
					}
				})
			}
			ui.Scroll(c.Key("td-popover-scroll-"+blk.ID)).FillWidth().MaxHeight(popoverMaxH).
				TrackScroll(&pv.tdLayout.tdCardScroll).ScrollbarAxes(false, true).Children(func() {
				a.renderThreadDetailsCardBody(c, threadDetailsCardArgs{t: t, p: p, tx: tx, blk: blk, pv: pv, density: density, inSheet: false})
			})
		})
	})
}

// renderResidentThreadDetailsOverlay renders the resident T3 Code ThreadDetailsCard
// inside regular Agent Chat panes (plus any active script/commit modal dialogs).
func (a *app) renderResidentThreadDetailsOverlay(
	c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, paneW float32,
) {
	if !a.canShowThreadDetailsForBlock(blk) || pv == nil {
		return
	}
	sid, root, proj, hasProj := a.agentBlockEffectiveServerAndRoot(blk)

	surf := a.agentSurfaces(t, p)
	tones := a.agentChatTones(t, p)
	placement, inlineOK := a.resolveInlineThreadDetailsPlacement(c, blk, pv, paneW)
	if inlineOK && pv.wsGitA.workspacePopoverOpen {
		pv.wsGitA.workspacePopoverOpen = false
	}
	var sum kongrpc.FSGitSummaryOutput
	needSum := (inlineOK && a.prefs.Interface.ThreadDetailsOpen) || pv.tdLayout.tdCommitDialogOpen
	if needSum && hasProj && root != "" {
		sum, _, _ = a.agentGitSummaryForServer(sid, root, "HEAD", false)
	}

	if inlineOK && a.prefs.Interface.ThreadDetailsOpen {
		density := resolveThreadDetailsCardDensity(placement.Height, pv.tdLayout.tdCardCoreFullH, pv.tdLayout.tdCardCoreCompactH)
		card := ui.Column(c.Key("td-resident-card-"+blk.ID)).
			Absolute().Top(placement.Y).Right(placement.Right).ZIndex(20).
			Width(placement.Width).MaxHeight(placement.Height).
			Radius(16).Clip().
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 10, 30, 0, ui.RGBA(0, 0, 0, 0.16))
		// Resident card absorbs pointer events inside its bounds without ever closing on outside clicks.
		card.HandleInput(func(ev ui.InputEvent) bool {
			return false
		})
		a.attachThreadDetailsVisibilityContextMenu(c, p, card, "td-vis-card-"+blk.ID, tx)
		card.Children(func() {
			ui.Scroll(c.Key("td-resident-scroll-"+blk.ID)).FillWidth().MaxHeight(placement.Height).
				TrackScroll(&pv.tdLayout.tdCardScroll).ScrollbarAxes(false, true).Children(func() {
				a.renderThreadDetailsCardBody(c, threadDetailsCardArgs{t: t, p: p, tx: tx, blk: blk, pv: pv, density: density, inSheet: false})
			})
		})
	}

	if pv.tdMenusB.tdScriptModalOpen || pv.tdLayout.tdCommitDialogOpen {
		a.renderThreadDetailsModals(c, threadDetailsCtrlArgs{
			t: t, p: p, tones: tones, surf: surf, tx: tx, blk: blk, pv: pv,
			sid: sid, root: root, proj: proj, hasProj: hasProj, sum: sum,
		})
	}
}

func dismissTransientThreadDetails(pv *agentPaneView) {
	if pv == nil {
		return
	}
	pv.closeAllTDMenus()
	pv.wsGitA.workspacePopoverOpen = false
}

func (a *app) styleThreadDetailsRow(c *ui.Context, btn ui.Element, p kit.Palette, surf kit.AgentSurfaceSpec, active, disabled bool) {
	minH := a.touchControlSize(c, 34)
	if kit.UsesTouchControls(c) {
		minH = max(minH, 44)
	}
	btn.MinHeight(minH).Padding(6, 10).Radius(9).Gap(10).AlignItems(ui.Center)
	if disabled {
		btn.Disabled(true).Opacity(0.48)
		return
	}
	if active {
		btn.Background(surf.RowSelected)
	} else if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(surf.RowHover)
	}
	kit.ApplyTouchPressScale(c, btn, 0.985, a.agentMotionDisabled(c))
	if btn.Clicked() {
		a.touchHapticSelection(c)
	}
}
