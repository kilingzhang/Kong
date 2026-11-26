package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
)


func (pv *agentPaneView) closeAllTDMenus() {
	if pv == nil {
		return
	}
	pv.tdOpenMenu = ""
	pv.tdEnvMenuOpen = false
	pv.tdOpenInMenuOpen = false
	pv.tdScriptsMenuOpen = false
	pv.tdBranchMenuOpen = false
	pv.tdGitActionsMenuOpen = false
	pv.tdVisibilityMenuOpen = false
}

func (pv *agentPaneView) anyTDMenuOpen() bool {
	if pv == nil {
		return false
	}
	return pv.tdEnvMenuOpen || pv.tdOpenInMenuOpen || pv.tdScriptsMenuOpen || pv.tdBranchMenuOpen || pv.tdGitActionsMenuOpen || pv.tdVisibilityMenuOpen
}

func renderTDAnchoredPopover(c *ui.Context, key string, anchor ui.Element, open *bool, width float32, surf agentSurfaceSpec, build func()) {
	phonePopoverOrSheet(c, key, anchor, open, "", surf.PopoverBg, surf.PopoverBorder, nil, func(panel ui.Element, sheet bool) {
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

func (a *app) useInlineThreadDetails(paneW float32) bool {
	if a == nil || a.compactWorkspace {
		return false
	}
	_, ok := resolveThreadDetailsCardLayout(paneW, 0, threadDetailsChatLanePadding, threadDetailsMinChatWidth, 0)
	return ok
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
	pv.modelPickerOpen = false
	pv.reviewPopoverOpen = false
	pv.contextPopoverOpen = false
	pv.creationPopoverOpen = false
	pv.wsGitErr = ""
	pv.wsBranchesErr = ""
	pv.wsScriptErr = ""

	sid, root, _, hasProj := a.agentBlockEffectiveServerAndRoot(blk)
	var sum kongd.FSGitSummaryOutput
	if hasProj && root != "" {
		sum, _, _ = a.agentGitSummaryForServer(sid, root, "HEAD", true)
	}

	if subView == "git_action" {
		if pv.wsGitActionMode == "" {
			pv.wsGitActionMode = normalizeDefaultGitAction(a.prefs.Interface.DefaultGitAction)
		}
		a.openThreadDetailsCommitModal(blockID, pv, pv.wsGitActionMode, sid, root, sum)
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
			pv.tdBranchMenuOpen = true
			if hasProj && root != "" {
				a.loadWorkspacePopoverBranches(blockID, pv, sid, root)
			}
		case "env":
			pv.tdEnvMenuOpen = true
		case "open_in":
			pv.tdOpenInMenuOpen = true
		case "git_menu":
			pv.tdGitActionsMenuOpen = true
		}
		a.invalidateAllWindows()
		return
	}

	pv.workspacePopoverOpen = true
	if c != nil && !a.agentMotionDisabled(c) && !c.Instant() {
		pv.workspacePopoverOpenedAt = c.Now()
	} else {
		pv.workspacePopoverOpenedAt = time.Time{}
	}
	pv.closeAllTDMenus()
	if subView == "branches" {
		pv.tdBranchMenuOpen = true
		if hasProj && root != "" {
			a.loadWorkspacePopoverBranches(blockID, pv, sid, root)
		}
	}
	a.invalidateAllWindows()
}

func (a *app) openAgentWorkspaceGitAction(c *ui.Context, blockID, mode string) {
	pv := a.agent.ensurePaneView(blockID)
	pv.wsGitActionMode = normalizeDefaultGitAction(mode)
	a.openAgentWorkspacePopover(c, blockID, "git_action")
}

func (a *app) loadWorkspacePopoverBranches(blockID string, pv *agentPaneView, sid, root string) {
	if pv == nil || root == "" || pv.wsBranchesLoading {
		return
	}
	pv.wsBranchesLoading = true
	pv.wsBranchesErr = ""
	a.fetchGitBranchesForServer(sid, root, func(out kongd.FSGitBranchesOutput, err error) {
		cur := a.agent.panes[blockID]
		if cur == nil {
			return
		}
		cur.wsBranchesLoading = false
		if err != nil {
			cur.wsBranchesErr = err.Error()
		} else {
			cur.wsBranchesRoot = root
			cur.wsBranches = out.Branches
		}
		a.invalidateAllWindows()
	})
}

func (a *app) prepareWorkspaceGitActionForm(blockID string, pv *agentPaneView, sid, root string, sum kongd.FSGitSummaryOutput) {
	if pv == nil {
		return
	}
	genKey := sid + "::" + root
	if pv.wsGitMsgGenKey != genKey {
		pv.wsGitMsgGenKey = genKey
		pv.wsGitMsg = ""
		pv.wsGitMsgDirty = false
		pv.wsPRTitle = ""
		pv.wsPRBase = ""
	}
	pv.wsGitErr = ""
	pv.wsGitStageAll = len(sum.Files) > 0 && !sum.HasStaged
	if pv.wsGitActionMode == "create_pr" && strings.TrimSpace(pv.wsPRBase) == "" {
		if sum.DefaultBranch != "" && sum.DefaultBranch != sum.Branch {
			pv.wsPRBase = sum.DefaultBranch
		}
	}
}

func (a *app) requestWorkspaceCommitMessage(blockID string, pv *agentPaneView, sid, root string) {
	if pv == nil || root == "" || pv.wsGitMsgGenLoading {
		return
	}
	pv.wsGitMsgGenLoading = true
	a.execGitActionForServer(sid, kongd.FSGitActionInput{
		Path:   root,
		Action: "generate_message",
	}, func(out kongd.FSGitActionOutput, err error) {
		cur := a.agent.panes[blockID]
		if cur == nil {
			return
		}
		cur.wsGitMsgGenLoading = false
		if err == nil && strings.TrimSpace(out.GeneratedMessage) != "" && !cur.wsGitMsgDirty {
			cur.wsGitMsg = strings.TrimSpace(out.GeneratedMessage)
			if cur.wsGitActionMode == "create_pr" && strings.TrimSpace(cur.wsPRTitle) == "" {
				firstLine, _, _ := strings.Cut(cur.wsGitMsg, "\n")
				cur.wsPRTitle = strings.TrimSpace(firstLine)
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

func gitActionIcon(mode string) iconRef {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "commit":
		return wsCommitIcon
	case "create_pr":
		return wsPullRequestIcon
	default:
		return wsCloudUploadIcon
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

func (a *app) attachThreadDetailsVisibilityContextMenu(c *ui.Context, p uiPalette, el ui.Element, key string, tx locales.Messages) {
	items := []phoneActionSheetItem{
		{label: tx.TdShowInThreadDetails(), disabled: true},
		{separator: true},
	}
	for _, spec := range allThreadDetailsItemSpecs {
		itemID := spec.ID
		vis := a.isThreadDetailsItemVisible(itemID)
		lbl := threadDetailsItemLabel(tx, itemID)
		desktopLbl := lbl
		if !isPhoneWorkspace(c) {
			if vis {
				desktopLbl = "✓ " + lbl
			} else {
				desktopLbl = "   " + lbl
			}
		}
		items = append(items, phoneActionSheetItem{
			label:   desktopLbl,
			checked: vis && isPhoneWorkspace(c),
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

func (a *app) renderAgentWorkspaceHeaderActions(
	c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, tx locales.Messages,
	wl *workspaceLayout, win *WorkspaceWindow, blk *UIBlock,
	headerActionTone ui.Color, actionGap float32, canClosePane bool, leafW float32,
) {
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
	if inlineMode && pv.workspacePopoverOpen {
		pv.workspacePopoverOpen = false
	}
	detailsActive := (inlineMode && a.prefs.Interface.ThreadDetailsOpen) || (!inlineMode && pv.workspacePopoverOpen)

	var menuBtn ui.Element
	ui.Row(c.Key("leaf-hdr-actions-" + blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		renderHdrBtn := func(key string, icon iconRef, label string, active bool, onClick func()) ui.Element {
			size := workspaceControlSize(c, 24)
			r := float32(6)
			if usesTouchControls(c) {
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
			} else if touchHover(c, btn) {
				btn.Background(p.Hover)
				tone = p.Text
			}
			applyTouchPressScale(c, btn, 0.92, disableMotion)
			btn.Children(func() { icon.actionView(c, tone) })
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
			refreshing := sv != nil && sv.forceRefreshing
			renderHdrBtn("ws-hdr-refresh-"+blk.ID, refreshIcon, tx.WorkspaceForceRefreshTooltip(), refreshing, func() {
				a.agentForceRefreshSession(blk.SessionID)
			})
		}

		menuBtn = renderHdrBtn("ws-hdr-menu-"+blk.ID, wsMenuHeaderIcon, tx.WorkspaceMenuTooltip(), detailsActive, func() {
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
			if pv.workspacePopoverOpen {
				pv.workspacePopoverOpen = false
				pv.closeAllTDMenus()
				return
			}
			a.openAgentWorkspacePopover(c, blk.ID, "")
		})

		// T3 Code coordination: when RightPanel is open, [↗] [_] [|] move to the RightPanel top bar,
		// leaving ONLY [=] on the Chat header!
		if !rightPanelOpen {
			renderHdrBtn("ws-hdr-term-"+blk.ID, wsTerminalDrawerIcon, tx.WorkspaceToggleTerminalTooltip(), termOpen, func() {
				a.toggleWorkspaceTerminalSplit(blk.ID)
			})

			hiddenTabs := a.hiddenRightPanelTabCount(win, blk)
			changesBtn := renderHdrBtn("ws-hdr-changes-"+blk.ID, wsChangesPanelIcon, tx.WorkspaceToggleChangesTooltip(), false, func() {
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
				renderHdrBtn("ws-hdr-close-"+blk.ID, closeIcon, tx.LayoutClosePane(), false, func() {
					wl.closeBlock(blk.ID)
					a.syncAgentAttachments()
					a.recordWorkspaceNav()
				})
			}
		}
	})

	if !inlineMode && (pv.workspacePopoverOpen || isPhoneWorkspace(c)) {
		a.renderNarrowThreadDetailsPopover(c, t, p, m, tx, blk, pv, menuBtn)
	}
}

func (a *app) renderAgentWorkspacePopoverSheet(
	c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, tx locales.Messages,
	blk *UIBlock, anchor ui.Element,
) {
	pv := a.agent.panes[blk.ID]
	if pv == nil {
		return
	}
	a.renderNarrowThreadDetailsPopover(c, t, p, m, tx, blk, pv, anchor)
}

func (a *app) renderNarrowThreadDetailsPopover(
	c *ui.Context, t *ui.Theme, p uiPalette, _ UIMetrics, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, anchor ui.Element,
) {
	if pv == nil {
		return
	}
	if !pv.workspacePopoverOpen && !isPhoneWorkspace(c) {
		return
	}
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)

	phonePopoverOrSheet(c, "ws-pop-sheet-"+blk.ID, anchor, &pv.workspacePopoverOpen, tx.WorkspaceMenuTooltip(),
		surf.PopoverBg, surf.PopoverBorder, func() { pv.composerFocused = false }, func(panel ui.Element, sheet bool) {
			c.OnWindowShortcut(0, ui.KeyEscape, func() {
				if pv.anyTDMenuOpen() {
					pv.closeAllTDMenus()
					return
				}
				pv.workspacePopoverOpen = false
			})
			if sheet {
				tones := a.agentChatTones(t, p)
				btnSz := a.touchControlSize(c, 28)
				ui.Row(c).FillWidth().Padding(0, 2, 4, 4).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, tx.TdTitle()).FontSize(15).FontWeight(600).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					visBtn := ui.ButtonBase(c.Key("ws-sheet-vis-"+blk.ID)).Size(btnSz, btnSz).Radius(8).Center().Shrink(0).
						Label(tx.TdShowInThreadDetails()).Tooltip(tx.TdShowInThreadDetails())
					if pv.tdVisibilityMenuOpen {
						visBtn.Background(surf.RowSelected)
					} else if visBtn.Pressed() {
						visBtn.Background(p.Pressed)
					} else if touchHover(c, visBtn) {
						visBtn.Background(surf.RowHover)
					}
					applyTouchPressScale(c, visBtn, 0.92, disableMotion)
					visBtn.Children(func() { tdSlidersIcon.standardView(c, tones.Secondary) })
					visBtn.OnClick(func() {
						a.touchHapticSelection(c)
						next := !pv.tdVisibilityMenuOpen
						pv.closeAllTDMenus()
						pv.tdVisibilityMenuOpen = next
					})
					if pv.tdVisibilityMenuOpen || isPhoneWorkspace(c) {
						a.renderThreadDetailsVisibilityPopover(c, p, tones, surf, tx, blk, pv, visBtn)
					}
					closeBtn := ui.ButtonBase(c.Key("ws-sheet-close-"+blk.ID)).Size(btnSz, btnSz).Radius(8).Center().Shrink(0).
						Label(tx.LayoutClosePane())
					if closeBtn.Pressed() {
						closeBtn.Background(p.Pressed)
					} else if touchHover(c, closeBtn) {
						closeBtn.Background(surf.RowHover)
					}
					applyTouchPressScale(c, closeBtn, 0.92, disableMotion)
					closeBtn.Children(func() { closeIcon.standardView(c, tones.Secondary) })
					closeBtn.OnClick(func() {
						a.touchHapticLight(c)
						pv.closeAllTDMenus()
						pv.workspacePopoverOpen = false
					})
				})
				ui.Scroll(c.Key("ws-pop-sheet-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).
					TrackScroll(&pv.tdCardScroll).ScrollbarAxes(false, true).Children(func() {
					ui.Column(c).FillWidth().Padding(0, 0, 10, 0).Children(func() {
						a.renderThreadDetailsCardBody(c, t, p, tx, blk, pv, tdDensityFull, true)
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
			density := resolveThreadDetailsCardDensity(popoverMaxH, pv.tdCardCoreFullH, pv.tdCardCoreCompactH)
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
						if pv.tdVisibilityMenuOpen {
							visBtn.Background(surf.RowSelected)
						} else if visBtn.Pressed() {
							visBtn.Background(p.Pressed)
						} else if visBtn.Hovered() {
							visBtn.Background(surf.RowHover)
						}
						visBtn.Children(func() { tdSlidersIcon.standardView(c, tones.Secondary) })
						visBtn.OnClick(func() {
							next := !pv.tdVisibilityMenuOpen
							pv.closeAllTDMenus()
							pv.tdVisibilityMenuOpen = next
						})
						if pv.tdVisibilityMenuOpen {
							a.renderThreadDetailsVisibilityPopover(c, p, tones, surf, tx, blk, pv, visBtn)
						}
					})
				}
				ui.Scroll(c.Key("td-popover-scroll-" + blk.ID)).FillWidth().MaxHeight(popoverMaxH).
					TrackScroll(&pv.tdCardScroll).ScrollbarAxes(false, true).Children(func() {
					a.renderThreadDetailsCardBody(c, t, p, tx, blk, pv, density, false)
				})
			})
		})
}

// renderResidentThreadDetailsOverlay renders the resident T3 Code ThreadDetailsCard
// inside regular Agent Chat panes (plus any active script/commit modal dialogs).
func (a *app) renderResidentThreadDetailsOverlay(
	c *ui.Context, t *ui.Theme, p uiPalette, _ UIMetrics, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, paneW float32,
) {
	if !a.canShowThreadDetailsForBlock(blk) || pv == nil {
		return
	}
	sid, root, proj, hasProj := a.agentBlockEffectiveServerAndRoot(blk)

	surf := a.agentSurfaces(t, p)
	tones := a.agentChatTones(t, p)
	placement, inlineOK := a.resolveInlineThreadDetailsPlacement(c, blk, pv, paneW)
	if inlineOK && pv.workspacePopoverOpen {
		pv.workspacePopoverOpen = false
	}
	var sum kongd.FSGitSummaryOutput
	needSum := (inlineOK && a.prefs.Interface.ThreadDetailsOpen) || pv.tdCommitDialogOpen
	if needSum && hasProj && root != "" {
		sum, _, _ = a.agentGitSummaryForServer(sid, root, "HEAD", false)
	}

	if inlineOK && a.prefs.Interface.ThreadDetailsOpen {
		density := resolveThreadDetailsCardDensity(placement.Height, pv.tdCardCoreFullH, pv.tdCardCoreCompactH)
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
			ui.Scroll(c.Key("td-resident-scroll-" + blk.ID)).FillWidth().MaxHeight(placement.Height).
				TrackScroll(&pv.tdCardScroll).ScrollbarAxes(false, true).Children(func() {
				a.renderThreadDetailsCardBody(c, t, p, tx, blk, pv, density, false)
			})
		})
	}

	if pv.tdScriptModalOpen || pv.tdCommitDialogOpen {
		a.renderThreadDetailsModals(c, t, p, tones, surf, tx, blk, pv, sid, root, proj, hasProj, sum)
	}
}

func dismissTransientThreadDetails(pv *agentPaneView) {
	if pv == nil {
		return
	}
	pv.closeAllTDMenus()
	pv.workspacePopoverOpen = false
}

func (a *app) styleThreadDetailsRow(c *ui.Context, btn ui.Element, p uiPalette, surf agentSurfaceSpec, active, disabled bool) {
	minH := a.touchControlSize(c, 34)
	if usesTouchControls(c) {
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
	} else if touchHover(c, btn) {
		btn.Background(surf.RowHover)
	}
	applyTouchPressScale(c, btn, 0.985, a.agentMotionDisabled(c))
	if btn.Clicked() {
		a.touchHapticSelection(c)
	}
}

func formatCompactTokenCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%dk", (n+500)/1000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func (a *app) renderThreadDetailsCardBody(
	c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, density threadDetailsDensity, inSheet bool,
) {
	surf := a.agentSurfaces(t, p)
	tones := a.agentChatTones(t, p)
	sid, root, proj, hasProj := a.agentBlockEffectiveServerAndRoot(blk)
	canOpenShell := a.canOpenInLocalHostShell(sid)

	var sum kongd.FSGitSummaryOutput
	var sumLoading bool
	if hasProj && root != "" {
		sum, sumLoading, _ = a.agentGitSummaryForServer(sid, root, "HEAD", false)
	}

	sess, hasSession := a.agentFindSession(blk.SessionID)
	var sv *agentSessionView
	if hasSession {
		sv = a.agent.sessions[sess.ID]
	}

	if pv.tdLineageSessionID != sess.ID {
		pv.tdLineageSessionID = sess.ID
		pv.tdPrevAgentsExpanded = false
		pv.tdActiveVisibleCount = threadLineageInitialCount
		pv.tdPrevVisibleCount = threadLineageInitialCount
		pv.tdSideChatsVisibleCount = threadLineageInitialCount
		pv.tdActiveScroll.Y = 0
		pv.tdPrevScroll.Y = 0
		pv.tdSideChatsScroll.Y = 0
	}

	rawRunContext := a.isThreadDetailsItemVisible("runContext")
	rawOpenIn := a.isThreadDetailsItemVisible("openIn") && hasProj && root != "" && canOpenShell
	rawScripts := a.isThreadDetailsItemVisible("scripts") && hasProj && root != ""
	rawBranch := a.isThreadDetailsItemVisible("branch") && hasProj && root != ""
	rawGitActions := a.isThreadDetailsItemVisible("gitActions") && hasProj && root != "" && sum.IsRepo
	rawDiff := a.isThreadDetailsItemVisible("diff") && hasProj && root != "" && sum.IsRepo

	visRunContext := density == tdDensityFull && rawRunContext
	visOpenIn := density != tdDensityEssential && rawOpenIn
	visScripts := rawScripts
	visBranch := rawBranch
	visGitActions := rawGitActions
	visDiff := rawDiff

	var servers []localDevServerEntry
	if density == tdDensityFull && a.isThreadDetailsItemVisible("servers") && hasProj && root != "" {
		servers = a.cachedLocalDevServers(blk)
	}
	visServers := density == tdDensityFull && a.isThreadDetailsItemVisible("servers") && len(servers) > 0

	var orcState *agentsvc.OrchestratorState
	var goalState *agentsvc.GoalState
	var schedSrvID string
	var boundSchedTasks []agentsvc.ScheduledTask
	var schedTZ string
	if density == tdDensityFull && hasSession {
		if sv != nil && sv.orchestrator != nil && sv.orchestrator.Enabled {
			orcState = sv.orchestrator
		} else if sess.Schedulers.Orchestrator != nil && sess.Schedulers.Orchestrator.Enabled {
			orcState = sess.Schedulers.Orchestrator
		}
		if sess.Schedulers.Goal != nil && sess.Schedulers.Goal.Status == "active" {
			goalState = sess.Schedulers.Goal
		}
		if a.isThreadDetailsItemVisible("automations") {
			schedSrvID, boundSchedTasks, schedTZ = a.scheduledTasksForSession(sess.ID)
		}
	}
	visAutomations := density == tdDensityFull && a.isThreadDetailsItemVisible("automations") && (orcState != nil || goalState != nil || len(boundSchedTasks) > 0)

	var parentSess agentsvc.Session
	hasParentSess := false
	var childSubagents []agentsvc.Session
	if density == tdDensityFull && hasSession {
		if sess.Lineage.ParentSessionID != "" {
			parentSess, hasParentSess = a.agentFindSession(sess.Lineage.ParentSessionID)
		}
		childSubagents = a.agentSubagentsFor(sess.ID)
	}
	visLineage := density == tdDensityFull && a.isThreadDetailsItemVisible("lineage") && (hasParentSess || len(childSubagents) > 0)

	var sideChats []agentsvc.Session
	canCreateSideChat := false
	if density == tdDensityFull && hasSession {
		sideChats = a.agentSideChatsFor(sess.ID)
		canCreateSideChat = a.agentSideChatDisabledReason(tx, blk) == ""
	}
	visSideChats := density == tdDensityFull && a.isThreadDetailsItemVisible("sideChats") && hasSession && (len(sideChats) > 0 || canCreateSideChat)

	visUsageLimits := a.isThreadDetailsItemVisible("usageLimits")
	if visUsageLimits {
		a.fetchUsageLimits(false)
	}
	visContextWindow := a.isThreadDetailsItemVisible("contextWindow")

	// Reset cached core density heights when the visible static item set changes.
	coreKey := fmt.Sprintf("%s:%t%t%t%t%t%t%t%t", sess.ID, rawRunContext, rawOpenIn, rawScripts, rawBranch, rawGitActions, rawDiff, visUsageLimits, visContextWindow)
	if pv.tdCardCoreKey != coreKey {
		pv.tdCardCoreKey = coreKey
		pv.tdCardCoreFullH = 0
		pv.tdCardCoreCompactH = 0
	}

	sec1Visible := visRunContext || visOpenIn || visScripts
	sec2Visible := visBranch || visGitActions || visDiff
	anyVisible := sec1Visible || sec2Visible || visServers || visAutomations || visLineage || visSideChats || visUsageLimits || visContextWindow

	var totalCardH float32
	var dynamicListsH float32
	trackDynamic := func(el ui.Element) {
		el.Draw(func(_ *ui.Painter, r ui.Rect) {
			dynamicListsH += r.H
		})
	}

	rootCol := ui.Column(c.Key("td-card-sections-" + blk.ID)).FillWidth()
	rootCol.DrawOver(func(_ *ui.Painter, r ui.Rect) {
		totalCardH = r.H
		// Exclude dynamic scrollable sections (servers, automations, lineage, side chats)
		// from density fitting height, mirroring T3 Code's ThreadDetailsCard.tsx.
		fittingH := max(0, totalCardH-dynamicListsH)
		if density == tdDensityFull {
			if math.Abs(float64(pv.tdCardCoreFullH-fittingH)) > 1 {
				pv.tdCardCoreFullH = fittingH
			}
		} else if density == tdDensityCompact {
			if math.Abs(float64(pv.tdCardCoreCompactH-fittingH)) > 1 {
				pv.tdCardCoreCompactH = fittingH
			}
		}
	})
	rootCol.Children(func() {
		sectionIndex := 0
		beginSectionWithSep := func(key string, separated bool) ui.Element {
			if sectionIndex > 0 && separated {
				ui.Box(c).FillWidth().Height(0.5).Background(surf.PopoverBorder.Alpha(0.6))
			}
			sectionIndex++
			return ui.Column(c.Key(key)).FillWidth().Padding(8, 8, 10, 8).Gap(2)
		}
		beginSection := func(key string) ui.Element {
			return beginSectionWithSep(key, true)
		}

		if !anyVisible {
			sec := beginSection("td-sec-empty-" + blk.ID)
			sec.Children(func() {
				chooseBtn := ui.ButtonBase(c.Key("td-choose-vis-"+blk.ID)).FillWidth().Label(tx.TdChooseWhatToShow())
				a.styleThreadDetailsRow(c, chooseBtn, p, surf, pv.tdVisibilityMenuOpen, false)
				chooseBtn.Children(func() {
					tdSlidersIcon.standardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.TdChooseWhatToShow()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
					wsChevronDownIcon.standardView(c, tones.Tertiary).Shrink(0)
				})
				chooseBtn.OnClick(func() {
					next := !pv.tdVisibilityMenuOpen
					pv.closeAllTDMenus()
					pv.tdVisibilityMenuOpen = next
				})
				if pv.tdVisibilityMenuOpen {
					a.renderThreadDetailsVisibilityPopover(c, p, tones, surf, tx, blk, pv, chooseBtn)
				}
			})
			return
		}

		// Section 1: WorkspaceControlsSection (runContext, openIn, scripts)
		if sec1Visible {
			sec := beginSection("td-sec-workspace-" + blk.ID)
			sec.Children(func() {
				if visRunContext {
					a.renderThreadDetailsRunContextRow(c, t, p, tones, surf, tx, blk, pv, sid, root, proj, hasProj)
				}
				if visOpenIn {
					a.renderThreadDetailsOpenInRow(c, p, tones, surf, tx, blk, pv, root)
				}
				if visScripts {
					a.renderThreadDetailsScriptsRow(c, p, tones, surf, tx, blk, pv, proj, sum.FileScripts)
				}
			})
		}

		// Section 2: GitControlsSection (branch, gitActions, diff)
		if sec2Visible {
			sec := beginSectionWithSep("td-sec-git-"+blk.ID, density == tdDensityFull)
			sec.Children(func() {
				if visBranch {
					a.renderThreadDetailsBranchRow(c, t, p, tones, surf, tx, blk, pv, sid, root, sum, sumLoading)
				}
				if visGitActions {
					a.renderThreadDetailsGitActionsRow(c, t, p, tones, surf, tx, blk, pv, sid, root, sum)
				}
				if visDiff {
					a.renderThreadDetailsDiffRow(c, p, tones, surf, tx, blk, sum)
				}
			})
		}

		// Dynamic Section: Servers
		if visServers {
			sec := beginSection("td-sec-servers-" + blk.ID)
			trackDynamic(sec)
			sec.Children(func() {
				ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.TdItemServers()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Grow(1)
				})
				for _, srv := range servers {
					entry := srv
					urlStr := fmt.Sprintf("http://localhost:%d", entry.Port)
					label := fmt.Sprintf(":%d", entry.Port)
					if entry.Command != "" {
						label += " · " + entry.Command
					}
					ui.Row(c.Key(fmt.Sprintf("td-srv-row-%s-%d", blk.ID, entry.Port))).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
						openBtn := ui.ButtonBase(c.Key(fmt.Sprintf("td-srv-open-%s-%d", blk.ID, entry.Port))).
							Grow(1).MinWidth(0).Label(urlStr).Tooltip(urlStr)
						a.styleThreadDetailsRow(c, openBtn, p, surf, false, false)
						openBtn.Children(func() {
							ui.Box(c).Size(7, 7).Radius(3.5).Background(p.Success).Shrink(0)
							ui.Text(c, label).Font(a.monoFontFamily()).FontSize(12.5).FontWeight(500).TextColor(p.Text).
								SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						openBtn.OnClick(func() {
							dismissTransientThreadDetails(pv)
							a.openRightPanelSurface(blk.ID, rpKindBrowser, urlStr)
						})

						stopSz := a.touchControlSize(c, 28)
						stopBtn := ui.ButtonBase(c.Key(fmt.Sprintf("td-srv-stop-%s-%d", blk.ID, entry.Port))).
							Size(stopSz, stopSz).Radius(7).Center().Shrink(0).Label(tx.TdServerStop()).Tooltip(tx.TdServerStop())
						if stopBtn.Hovered() {
							stopBtn.Background(surf.RowHover)
						}
						stopBtn.Children(func() {
							tdStopIcon.standardView(c, p.Danger)
						})
						stopBtn.OnClick(func() {
							a.stopWorkspaceDevServer(blk, entry.PID)
							a.localServersCache.checkedAt = time.Time{}
							c.Services().Invalidate()
						})
					})
				}
			})
		}

		// Dynamic Section: Automations (aligned with T3 Code's ThreadAutomationsPanel.tsx)
		if visAutomations {
			sec := beginSection("td-sec-automations-" + blk.ID)
			trackDynamic(sec)
			sec.Children(func() {
				ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, tx.TdItemAutomations()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Grow(1)
					if len(boundSchedTasks) > 0 {
						mgrBtn := ui.ButtonBase(c.Key("td-auto-manage-"+blk.ID)).
							Size(22, 22).Radius(5).Center().Shrink(0).
							Label(tx.SchedTaskManageAction()).Tooltip(tx.SchedTaskManageAction())
						if mgrBtn.Hovered() {
							mgrBtn.Background(surf.RowHover)
						}
						mgrBtn.Children(func() {
							tdAutomateIcon.standardView(c, tones.Secondary)
						})
						targetSrv := schedSrvID
						mgrBtn.OnClick(func() {
							dismissTransientThreadDetails(pv)
							a.openScheduledTasksSettings(targetSrv, "")
						})
					}
				})
				if orcState != nil {
					orcRow := ui.ButtonBase(c.Key("td-auto-orc-"+blk.ID)).FillWidth().Label(tx.SchedOrcPaneTitle())
					a.styleThreadDetailsRow(c, orcRow, p, surf, false, false)
					orcRow.Children(func() {
						tdAutomateIcon.standardView(c, p.Accent).Shrink(0)
						ui.Text(c, tx.SchedOrcPaneTitle()+" · "+orchestratorSessionStatusLabel(tx, sv, sess, orcState)).
							FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						wsChevronRightIcon.standardView(c, tones.Tertiary).Shrink(0)
					})
					orcRow.OnClick(func() {
						dismissTransientThreadDetails(pv)
						a.ensureOrchestratorSplitOpen(blk.ID, sess.ID)
					})
				}
				if goalState != nil {
					goalRow := ui.Row(c.Key("td-auto-goal-"+blk.ID)).FillWidth().Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center)
					goalRow.Children(func() {
						tdAutomateIcon.standardView(c, p.Success).Shrink(0)
						ui.Text(c, tx.TdAutomationActiveGoal()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
					})
				}
				if len(boundSchedTasks) > 0 {
					now := c.Now()
					st := &a.settings.schedTasks
					if st.busyTaskKeys == nil {
						st.busyTaskKeys = make(map[string]bool)
					}
					for _, task := range boundSchedTasks {
						task := task
						taskKey := schedSrvID + ":" + task.ID
						busy := st.busyTaskKeys[taskKey]
						dotCol := tones.Tertiary.Alpha(0.55)
						switch task.LastRunStatus {
						case agentsvc.ScheduledRunStatusRunning:
							dotCol = p.Accent
						case agentsvc.ScheduledRunStatusSucceeded:
							dotCol = p.Success
						case agentsvc.ScheduledRunStatusFailed:
							dotCol = p.Danger
						}
						subLine := formatScheduledTaskScheduleLabel(tx, task.Schedule, schedTZ)
						switch {
						case !task.Enabled:
							subLine += " · " + tx.SchedTaskStatusPaused()
						case task.Schedule.Type == agentsvc.ScheduleTypeWebhook:
							subLine += " · " + tx.SchedTaskStatusListening()
						case task.NextRunAt != "":
							subLine += " · " + tx.SchedTaskNextRunFmt(formatScheduledRelativeTime(tx, task.NextRunAt, now))
						}
						ui.Row(c.Key("td-auto-sched-"+blk.ID+"-"+task.ID)).FillWidth().Padding(4, 8).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(7, 7).Radius(3.5).Background(dotCol).Shrink(0)
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(c, task.Title).FontSize(12).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
								ui.Text(c, subLine).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
							})
							editBtn := ui.ButtonBase(c.Key("td-auto-sched-edit-"+blk.ID+"-"+task.ID)).
								Size(24, 24).Radius(6).Center().Shrink(0).
								Label(tx.SchedTaskEditAction()).Tooltip(tx.SchedTaskEditAction()).Disabled(busy)
							if editBtn.Hovered() {
								editBtn.Background(surf.RowHover)
							}
							editBtn.Children(func() {
								wsEditIcon.standardView(c, tones.Secondary)
							})
							targetSrv := schedSrvID
							editBtn.OnClick(func() {
								dismissTransientThreadDetails(pv)
								a.openScheduledTasksSettings(targetSrv, task.ID)
							})
							if task.Schedule.Type != agentsvc.ScheduleTypeWebhook {
								runDisabled := busy || task.LastRunStatus == agentsvc.ScheduledRunStatusRunning
								runBtn := ui.ButtonBase(c.Key("td-auto-sched-run-"+blk.ID+"-"+task.ID)).
									Size(24, 24).Radius(6).Center().Shrink(0).
									Label(tx.SchedTaskRunNowAction()).Tooltip(tx.SchedTaskRunNowAction()).Disabled(runDisabled)
								if !runDisabled && runBtn.Hovered() {
									runBtn.Background(surf.RowHover)
								}
								runBtn.Children(func() {
									wsPlayOutlineIcon.standardView(c, tones.Secondary)
								})
								runBtn.OnClick(func() {
									st.busyTaskKeys[taskKey] = true
									a.runScheduledTaskNowAsync(targetSrv, task.ID, func(_ agentsvc.ScheduledTaskRunNowResult, err error) {
										delete(st.busyTaskKeys, taskKey)
										if err != nil {
											a.queueErrorToast(err)
										} else {
											a.queueToast("info", tx.SchedTaskRunNowStartedFmt(task.Title), "")
										}
									})
								})
							}
							enabledVal := task.Enabled
							sw := settingsSwitchKeyed(c.Key("td-auto-sched-sw-"+blk.ID+"-"+task.ID), &enabledVal).
								Label(tx.SchedTaskEnableLabelFmt(task.Title)).Disabled(busy)
							sw.OnChange(func() {
								next := enabledVal
								st.busyTaskKeys[taskKey] = true
								a.setScheduledTaskEnabledAsync(targetSrv, task.ID, next, func(_ agentsvc.ScheduledTask, err error) {
									delete(st.busyTaskKeys, taskKey)
									if err != nil {
										a.queueErrorToast(err)
									}
								})
							})
						})
					}
				}
			})
		}

		// Dynamic Section: Lineage (aligned with T3 Code's ThreadRelationshipsControl.tsx:
		// active subagents stay expanded at top; finished subagents collapse into "Previous agents";
		// each list caps height at 216px with local TrackScroll and paginates 6 + 12 more).
		if visLineage {
			var activeSubagents, prevSubagents []agentsvc.Session
			runningCount, prevFailedCount := 0, 0
			for _, sub := range childSubagents {
				subSt := ""
				if sub.ProviderSubagent != nil {
					subSt = sub.ProviderSubagent.Status
				}
				subStatus := firstNonEmptyString(subSt, agentsvc.SubagentStatusCompleted)
				if isFinishedThreadSubagentStatus(subStatus) {
					prevSubagents = append(prevSubagents, sub)
					if subStatus == agentsvc.SubagentStatusFailed || strings.EqualFold(subStatus, "error") {
						prevFailedCount++
					}
				} else {
					activeSubagents = append(activeSubagents, sub)
					if agentsvc.IsSubagentActiveStatus(subStatus) {
						runningCount++
					}
				}
			}

			renderListBox := func(scrollKey string, scrollState *ui.ScrollState, body func()) {
				// On mobile bottom sheets, avoid nested vertical scroll containers so
				// touch drag-to-scroll and drag-to-dismiss stay unified and fluid.
				if inSheet {
					ui.Column(c).FillWidth().Gap(2).Children(body)
					return
				}
				ui.Scroll(c.Key(scrollKey)).FillWidth().
					MaxHeight(threadLineageMaxListHeight).
					TrackScroll(scrollState).ScrollbarAxes(false, true).Children(func() {
					ui.Column(c).FillWidth().Gap(2).Children(body)
				})
			}

			renderSubagentListRow := func(sub agentsvc.Session) {
				subSess := sub
				subPath, subRole, subSt := "", "", ""
				if subSess.ProviderSubagent != nil {
					subPath = subSess.ProviderSubagent.AgentPath
					subRole = subSess.ProviderSubagent.Role
					subSt = subSess.ProviderSubagent.Status
				}
				subTitle := agentsvc.FormatSubagentDisplayTitle(subPath, subRole, subSess.Title, subSess.ActiveNativeThreadID())
				subStatus := firstNonEmptyString(subSt, agentsvc.SubagentStatusCompleted)
				subBtn := ui.ButtonBase(c.Key("td-lineage-sub-"+blk.ID+"-"+subSess.ID)).
					FillWidth().Label(subTitle).
					Tooltip(tx.AgentSubagentOpenHint() + " · " + agentSubagentStatusLabel(tx, subStatus))
				a.styleThreadDetailsRow(c, subBtn, p, surf, false, false)
				subBtn.Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(agentSubagentStatusTone(p, tones, subStatus)).Shrink(0)
					ui.Text(c, subTitle).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					wsChevronRightIcon.standardView(c, tones.Tertiary).Shrink(0)
				})
				subBtn.OnClick(func() {
					dismissTransientThreadDetails(pv)
					a.agentOpenSubagentPane(subSess.ID, blk.ID)
					c.Services().Invalidate()
				})
			}

			renderShowMoreBtn := func(key string, hidden int, onMore func()) {
				if hidden <= 0 {
					return
				}
				step := min(hidden, threadLineagePageCount)
				lbl := tx.TdLineageShowMore(step)
				moreBtn := ui.ButtonBase(c.Key(key)).FillWidth().Label(lbl)
				a.styleThreadDetailsRow(c, moreBtn, p, surf, false, false)
				moreBtn.Children(func() {
					newTabIcon.standardView(c, tones.Tertiary).Shrink(0)
					ui.Text(c, lbl).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				})
				moreBtn.OnClick(func() {
					onMore()
					c.Services().Invalidate()
				})
			}

			sec := beginSection("td-sec-lineage-" + blk.ID)
			trackDynamic(sec)
			sec.Children(func() {
				// Mirrors T3 Code: a lone "Previous agents" row names itself; show heading when
				// there is a parent, active subagents, or running count.
				showLineageHeading := runningCount > 0 || hasParentSess || len(activeSubagents) > 0
				if showLineageHeading {
					headingText := tx.TdItemLineage()
					if runningCount > 0 {
						headingText = tx.TdLineageRunning(runningCount)
					}
					ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, headingText).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
					})
				}
				if hasParentSess {
					pTitle := strings.TrimSpace(parentSess.Title)
					if pTitle == "" {
						pTitle = tx.TdParentSession()
					}
					pBtn := ui.ButtonBase(c.Key("td-lineage-parent-"+blk.ID)).FillWidth().Label(pTitle)
					a.styleThreadDetailsRow(c, pBtn, p, surf, false, false)
					pBtn.Children(func() {
						agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, pTitle).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					targetSessID := parentSess.ID
					pBtn.OnClick(func() {
						dismissTransientThreadDetails(pv)
						a.switchBlockSession(blk, targetSessID)
					})
				}
				if len(activeSubagents) > 0 {
					shown, hidden := resolveThreadLineageWindow(len(activeSubagents), pv.tdActiveVisibleCount)
					renderListBox("td-lineage-active-scroll-"+blk.ID, &pv.tdActiveScroll, func() {
						for i := 0; i < shown; i++ {
							renderSubagentListRow(activeSubagents[i])
						}
					})
					renderShowMoreBtn("td-lineage-active-more-"+blk.ID, hidden, func() {
						if pv.tdActiveVisibleCount <= 0 {
							pv.tdActiveVisibleCount = threadLineageInitialCount
						}
						pv.tdActiveVisibleCount += threadLineagePageCount
					})
				}
				if len(prevSubagents) > 0 {
					prevHdr := ui.ButtonBase(c.Key("td-lineage-prev-toggle-" + blk.ID)).
						FillWidth().Label(tx.TdLineagePreviousAgents())
					a.styleThreadDetailsRow(c, prevHdr, p, surf, false, false)
					prevHdr.Children(func() {
						agentCollabIcon.standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, tx.TdLineagePreviousAgents()).FontSize(12.5).FontWeight(500).TextColor(p.Text).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if prevFailedCount > 0 {
							badge := ui.Box(c).Padding(1, 5).Radius(99).
								Background(p.Danger.Alpha(0.12)).Shrink(0)
							badge.Children(func() {
								ui.Text(c, tx.TdLineageFailedCount(prevFailedCount)).FontSize(10.5).FontWeight(500).
									TextColor(p.Danger).FontFeatures("tnum").SingleLine()
							})
						}
						if !pv.tdPrevAgentsExpanded {
							ui.Text(c, strconv.Itoa(len(prevSubagents))).FontSize(11.5).TextColor(tones.Tertiary).
								FontFeatures("tnum").SingleLine().Shrink(0)
						}
						chevAngle := float32(0)
						if pv.tdPrevAgentsExpanded {
							chevAngle = 90
						}
						ui.Box(c).Size(12, 12).Center().Rotate(chevAngle).Shrink(0).Children(func() {
							wsChevronRightIcon.standardView(c, tones.Tertiary)
						})
					})
					prevHdr.OnClick(func() {
						pv.tdPrevAgentsExpanded = !pv.tdPrevAgentsExpanded
						c.Services().Invalidate()
					})

					if pv.tdPrevAgentsExpanded {
						shown, hidden := resolveThreadLineageWindow(len(prevSubagents), pv.tdPrevVisibleCount)
						renderListBox("td-lineage-prev-scroll-"+blk.ID, &pv.tdPrevScroll, func() {
							for i := 0; i < shown; i++ {
								renderSubagentListRow(prevSubagents[i])
							}
						})
						renderShowMoreBtn("td-lineage-prev-more-"+blk.ID, hidden, func() {
							if pv.tdPrevVisibleCount <= 0 {
								pv.tdPrevVisibleCount = threadLineageInitialCount
							}
							pv.tdPrevVisibleCount += threadLineagePageCount
						})
					}
				}
			})
		}

		// Dynamic Section: Side chats
		if visSideChats {
			runningSideChats := 0
			for _, sc := range sideChats {
				if sc.HasActiveWork() {
					runningSideChats++
				}
			}
			sec := beginSection("td-sec-sidechats-" + blk.ID)
			trackDynamic(sec)
			sec.Children(func() {
				scHeading := tx.TdItemSideChats()
				if runningSideChats > 0 {
					scHeading = tx.TdSideChatsRunning(runningSideChats)
				}
				addBtnSz := a.touchControlSize(c, 22)
				ui.Row(c).FillWidth().Padding(2, 6, 2, 8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, scHeading).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Grow(1)
					if canCreateSideChat {
						addSC := ui.ButtonBase(c.Key("td-sc-add-"+blk.ID)).Size(addBtnSz, addBtnSz).Radius(6).Center().
							Label(tx.TdOpenSideChat()).Tooltip(tx.TdOpenSideChat())
						if addSC.Hovered() {
							addSC.Background(surf.RowHover)
						}
						addSC.Children(func() { newTabIcon.standardView(c, tones.Secondary) })
						addSC.OnClick(func() {
							dismissTransientThreadDetails(pv)
							a.openRightPanelSurface(blk.ID, rpKindSideChat, "")
						})
					}
				})
				if len(sideChats) > 0 {
					shown, hidden := resolveThreadLineageWindow(len(sideChats), pv.tdSideChatsVisibleCount)
					renderSideChatRows := func() {
						for i := 0; i < shown; i++ {
							scSess := sideChats[i]
							scTitle := strings.TrimSpace(scSess.Title)
							if scTitle == "" {
								scTitle = tx.AgentSideChatFleeting()
							}
							scBtn := ui.ButtonBase(c.Key("td-sc-row-"+blk.ID+"-"+scSess.ID)).FillWidth().Label(scTitle)
							a.styleThreadDetailsRow(c, scBtn, p, surf, false, false)
							scBtn.Children(func() {
								rpSideChatIcon.standardView(c, tones.Secondary).Shrink(0)
								ui.Text(c, scTitle).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							})
							scBtn.OnClick(func() {
								dismissTransientThreadDetails(pv)
								a.openRightPanelSurface(blk.ID, rpKindSideChat, scSess.ID)
							})
						}
					}
					if inSheet {
						ui.Column(c).FillWidth().Gap(2).Children(renderSideChatRows)
					} else {
						ui.Scroll(c.Key("td-sc-scroll-" + blk.ID)).FillWidth().
							MaxHeight(threadLineageMaxListHeight).
							TrackScroll(&pv.tdSideChatsScroll).ScrollbarAxes(false, true).Children(func() {
							ui.Column(c).FillWidth().Gap(2).Children(renderSideChatRows)
						})
					}
					if hidden > 0 {
						step := min(hidden, threadLineagePageCount)
						lbl := tx.TdLineageShowMore(step)
						moreBtn := ui.ButtonBase(c.Key("td-sc-more-" + blk.ID)).FillWidth().Label(lbl)
						a.styleThreadDetailsRow(c, moreBtn, p, surf, false, false)
						moreBtn.Children(func() {
							newTabIcon.standardView(c, tones.Tertiary).Shrink(0)
							ui.Text(c, lbl).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						moreBtn.OnClick(func() {
							if pv.tdSideChatsVisibleCount <= 0 {
								pv.tdSideChatsVisibleCount = threadLineageInitialCount
							}
							pv.tdSideChatsVisibleCount += threadLineagePageCount
							c.Services().Invalidate()
						})
					}
				}
			})
		}

		// Dynamic Section: Usage limits (defaultVisible: false)
		if visUsageLimits {
			sec := beginSection("td-sec-usage-" + blk.ID)
			sec.Children(func() {
				ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.TdItemUsageLimits()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
				})
				snap := a.usage.limits[sid]
				shownAny := false
				for _, acct := range snap.Accounts {
					for _, w := range acct.Windows {
						shownAny = true
						pct := max(0.0, min(100.0, w.UsedPercent))
						wLabel := w.Label
						if wLabel == "" {
							wLabel = string(w.Kind)
						}
						if acct.Driver != "" {
							wLabel = string(acct.Driver) + " · " + wLabel
						}
						ui.Column(c).FillWidth().Padding(3, 8).Gap(4).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
								ui.Text(c, wLabel).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								ui.Text(c, fmt.Sprintf("%.0f%%", math.Round(pct))).FontSize(11.5).FontWeight(600).
									TextColor(p.Text).FontFeatures("tnum").SingleLine()
							})
							ui.Box(c).FillWidth().Height(4).Radius(2).Background(surf.SegmentTrackBg).Clip().Children(func() {
								barColor := p.Accent
								if pct >= 90 {
									barColor = p.Danger
								} else if pct >= 75 {
									barColor = p.Warning
								}
								ui.Box(c).WidthPercent(float32(pct)).FillHeight().Radius(2).Background(barColor)
							})
						})
						if shownAny {
							break
						}
					}
				}
				if !shownAny {
					ui.Text(c, tx.TdUsageNoLimits()).FontSize(12).TextColor(tones.Tertiary).Padding(4, 8)
				}
			})
		}

		// Dynamic Section: Context window (defaultVisible: false)
		if visContextWindow {
			sec := beginSection("td-sec-context-" + blk.ID)
			sec.Children(func() {
				ui.Row(c).FillWidth().Padding(2, 8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.TdItemContextWindow()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
				})
				var usedTok int64
				limitTok := int64(200_000)
				if sv != nil && sv.tokenUsage != nil {
					usedTok = sv.tokenUsage.LastTurnTotalTokens
					if usedTok <= 0 {
						usedTok = sv.tokenUsage.TotalTokens
					}
					if sv.tokenUsage.ModelContextWindow != nil && *sv.tokenUsage.ModelContextWindow > 0 {
						limitTok = *sv.tokenUsage.ModelContextWindow
					}
				}
				pct := float32(0)
				if limitTok > 0 && usedTok > 0 {
					pct = min(float32(100), float32(usedTok)*100/float32(limitTok))
				}
				ui.Column(c).FillWidth().Padding(3, 8).Gap(5).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.TdContextTokensFormat(formatCompactTokenCount(usedTok), formatCompactTokenCount(limitTok))).
							FontSize(12).FontWeight(500).TextColor(p.Text).FontFeatures("tnum").SingleLine().Grow(1)
						ui.Text(c, fmt.Sprintf("%.0f%%", math.Round(float64(pct)))).
							FontSize(11.5).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine()
					})
					ui.Box(c).FillWidth().Height(4).Radius(2).Background(surf.SegmentTrackBg).Clip().Children(func() {
						ui.Box(c).WidthPercent(pct).FillHeight().Radius(2).Background(p.Accent)
					})
				})
			})
		}
	})
}

func (a *app) renderThreadDetailsVisibilityPopover(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, anchor ui.Element,
) {
	renderTDAnchoredPopover(c, "td-vis-pop-"+blk.ID, anchor, &pv.tdVisibilityMenuOpen, 240, surf, func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Text(c, tx.TdShowInThreadDetails()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(4, 8)
				for _, spec := range allThreadDetailsItemSpecs {
					itemID := spec.ID
					vis := a.isThreadDetailsItemVisible(itemID)
					lbl := threadDetailsItemLabel(tx, itemID)
					row := ui.ButtonBase(c.Key("td-vis-chk-"+blk.ID+"-"+itemID)).
						FillWidth().Height(28).Padding(0, 8).Radius(6).Gap(8).AlignItems(ui.Center).
						Label(lbl).AccessSelected(vis)
					if row.Hovered() {
						row.Background(surf.RowHover)
					}
					row.Children(func() {
						chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
						if vis {
							chk.Background(p.Accent).Children(func() { checkIcon.standardView(c, p.AccentOnSolid) })
						} else {
							chk.Border(1, surf.PopoverBorder)
						}
						ui.Text(c, lbl).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
					})
					row.OnClick(func() {
						a.setThreadDetailsItemVisible(itemID, !vis)
					})
				}
				ui.Box(c).FillWidth().Height(0.5).Margin(4, 0).Background(surf.PopoverBorder)
				resetBtn := ui.ButtonBase(c.Key("td-vis-reset-"+blk.ID)).
					FillWidth().Height(28).Padding(0, 8).Radius(6).AlignItems(ui.Center).
					Label(tx.TdResetToDefault()).Disabled(a.isDefaultThreadDetailsVisibility())
				if resetBtn.Hovered() {
					resetBtn.Background(surf.RowHover)
				}
				resetBtn.Children(func() {
					ui.Text(c, tx.TdResetToDefault()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
				resetBtn.OnClick(func() {
					a.resetThreadDetailsVisibility()
				})
			})
		})
}

func (a *app) renderThreadDetailsRunContextRow(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sid, root string, proj agentsvc.Project, hasProj bool,
) {
	envLabel := a.serverLabel(localServerID)
	if sid == localServerID {
		if opts := a.workspaceEnvironmentOptions(tx); len(opts) > 0 {
			envLabel = opts[0].Label
		}
	} else {
		envLabel = a.serverLabel(sid)
	}
	menuOpen := pv.tdEnvMenuOpen
	envBtn := ui.ButtonBase(c.Key("ws-row-env-" + blk.ID)).FillWidth().Label(envLabel)
	if hasProj && root != "" {
		envBtn.Tooltip(displayHomePath(root))
	}
	a.styleThreadDetailsRow(c, envBtn, p, surf, menuOpen, false)
	envBtn.Children(func() {
		wsDeviceIcon.standardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, envLabel).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		agentFolderIcon.standardView(c, tones.Tertiary).Shrink(0)
		wsChevronDownIcon.standardView(c, tones.Tertiary).Shrink(0)
	})
	envBtn.OnClick(func() {
		next := !pv.tdEnvMenuOpen
		pv.closeAllTDMenus()
		pv.tdEnvMenuOpen = next
	})
	if root != "" {
		services := c.Services()
		copyIc := copyIcon
		a.attachAdaptiveContextMenu(c, p, envBtn, "td-env-actions-"+blk.ID, tx.TdRunOnLabel(), []phoneActionSheetItem{{
			label: tx.TdCopyFullPath(),
			icon:  &copyIc,
			run: func() {
				services.WriteClipboard(root)
				a.queueToast("success", tx.TdPathCopied(), "")
			},
		}})
	}

	if menuOpen {
		renderTDAnchoredPopover(c, "td-env-pop-"+blk.ID, envBtn, &pv.tdEnvMenuOpen, 284, surf, func() {
				ui.Column(c).FillWidth().Gap(3).Children(func() {
					ui.Text(c, tx.TdRunOnLabel()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(4, 8, 2, 8)
					userProjs := a.agentUserProjects()
					if len(userProjs) > 6 {
						inBox := ui.Row(c.Key("ws-env-search-box-"+blk.ID)).FillWidth().Padding(5, 8).Radius(8).
							Margin(0, 4, 4, 4).AlignItems(ui.Center)
						agentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
						inBox.Children(func() {
							ui.TextInputBase(c.Key("ws-env-search-"+blk.ID), &pv.wsEnvQuery).FillWidth().MinWidth(0).
								FontSize(12).TextColor(p.Text).Placeholder(tx.SidebarSearchPlaceholder()).PlaceholderColor(tones.Tertiary)
						})
					}
					multiHost := a.hasRemoteHosts()
					ql := strings.ToLower(strings.TrimSpace(pv.wsEnvQuery))
					ui.Scroll(c.Key("ws-env-list-"+blk.ID)).FillWidth().MaxHeight(200).ScrollbarAxes(false, true).Children(func() {
						ui.Column(c).FillWidth().Gap(1).Children(func() {
							for _, pItem := range userProjs {
								pSID, _ := splitServerEntityID(pItem.ID)
								itemLabel := a.projectDisplayName(tx, pItem)
								if multiHost {
									itemLabel = a.serverLabel(pSID) + " · " + itemLabel
								}
								if ql != "" && !strings.Contains(strings.ToLower(itemLabel), ql) && !strings.Contains(strings.ToLower(pItem.RootPath), ql) {
									continue
								}
								isActive := pItem.ID == proj.ID
								row := ui.ButtonBase(c.Key("ws-env-proj-"+blk.ID+"-"+pItem.ID)).
									FillWidth().Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
									Label(itemLabel).Tooltip(displayHomePath(pItem.RootPath))
								if isActive {
									row.Background(surf.RowSelected)
								} else if row.Hovered() {
									row.Background(surf.RowHover)
								}
								row.Children(func() {
									renderProjectMonogram(c, t.Dark, p, pItem.Name, 17, 4, 9.5, false)
									ui.Text(c, itemLabel).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
									if isActive {
										checkIcon.standardView(c, p.Accent).Shrink(0)
									}
								})
								targetID := pItem.ID
								row.OnClick(func() {
									a.agentSelectProjectForPane(blk.ID, targetID)
									pv.closeAllTDMenus()
								})
							}
						})
					})

					addBtn := ui.ButtonBase(c.Key("ws-env-add-"+blk.ID)).
						FillWidth().Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
						Label(tx.AgentAddProject())
					if addBtn.Hovered() {
						addBtn.Background(surf.RowHover)
					}
					addBtn.Children(func() {
						newTabIcon.standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, tx.AgentAddProject()).FontSize(12.5).TextColor(p.Text).SingleLine().Grow(1)
					})
					addBtn.OnClick(func() {
						pv.closeAllTDMenus()
						a.agentOpenProjectPicker(blk.ID)
					})

					if root != "" {
						ui.Box(c).FillWidth().Height(0.5).Margin(4, 0).Background(surf.PopoverBorder)
						ui.Text(c, tx.TdWorkspaceLabel()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).Padding(2, 8)
						ui.Row(c).FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
							Background(surf.RowSelected).Children(func() {
							agentFolderIcon.standardView(c, tones.Secondary).Shrink(0)
							ui.Text(c, tx.TdCurrentCheckout()).FontSize(12.5).TextColor(p.Text).SingleLine().Grow(1)
							checkIcon.standardView(c, p.Accent).Shrink(0)
						})

						services := c.Services()
						copyBtn := ui.ButtonBase(c.Key("td-env-copy-path-"+blk.ID)).
							FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
							Label(tx.TdCopyFullPath())
						if copyBtn.Hovered() {
							copyBtn.Background(surf.RowHover)
						}
						copyBtn.Children(func() {
							copyIcon.standardView(c, tones.Secondary).Shrink(0)
							ui.Text(c, tx.TdCopyFullPath()).FontSize(12.5).TextColor(p.Text).SingleLine().Grow(1)
						})
						copyBtn.OnClick(func() {
							services.WriteClipboard(root)
							a.queueToast("success", tx.TdPathCopied(), "")
							pv.closeAllTDMenus()
						})
					}
				})
			})
	}
}

func (a *app) renderThreadDetailsOpenInRow(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, root string,
) {
	defApp := a.selectedOpenInApp()
	openLbl := tx.WorkspaceOpenInApp(defApp.Name)
	menuOpen := pv.tdOpenInMenuOpen

	rowH := a.touchControlSize(c, 32)
	moreW := a.touchControlSize(c, 28)
	splitWrap := ui.Row(c.Key("ws-row-openin-wrap-" + blk.ID)).FillWidth().Height(rowH).Radius(8).AlignItems(ui.Center)
	var moreBtn ui.Element
	splitWrap.Children(func() {
		openBtn := ui.ButtonBase(c.Key("ws-row-openin-"+blk.ID)).Grow(1).MinWidth(0).Height(rowH).
			Padding(0, 6, 0, 10).Radius(8).Gap(10).AlignItems(ui.Center).Label(openLbl)
		if openBtn.Pressed() {
			openBtn.Background(p.Pressed)
		} else if openBtn.Hovered() {
			openBtn.Background(surf.RowHover)
		}
		openBtn.Children(func() {
			defApp.Icon.standardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, openLbl).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		openBtn.OnClick(func() {
			if err := a.launchOpenInApp(defApp.ID, root); err != nil {
				a.queueErrorToast(err)
			}
		})

		moreBtn = ui.ButtonBase(c.Key("ws-row-openin-more-"+blk.ID)).Size(moreW, rowH).Radius(8).Center().Shrink(0).
			Label(tx.WorkspaceChooseOpenInApp()).Tooltip(tx.WorkspaceChooseOpenInApp())
		if menuOpen {
			moreBtn.Background(surf.RowSelected)
		} else if moreBtn.Pressed() {
			moreBtn.Background(p.Pressed)
		} else if moreBtn.Hovered() {
			moreBtn.Background(surf.RowHover)
		}
		moreBtn.Children(func() {
			wsChevronDownIcon.standardView(c, tones.Tertiary)
		})
		moreBtn.OnClick(func() {
			next := !pv.tdOpenInMenuOpen
			pv.closeAllTDMenus()
			pv.tdOpenInMenuOpen = next
		})
	})

	if menuOpen {
		renderTDAnchoredPopover(c, "td-openin-pop-"+blk.ID, splitWrap, &pv.tdOpenInMenuOpen, 228, surf, func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					curDefault := a.selectedOpenInApp().ID
					for _, appOpt := range a.resolvedOpenInApps() {
						opt := appOpt
						isSel := opt.ID == curDefault
						row := ui.ButtonBase(c.Key("ws-openin-opt-"+blk.ID+"-"+opt.ID)).
							FillWidth().Height(29).Padding(0, 9).Radius(7).Gap(9).AlignItems(ui.Center).
							Label(opt.Name)
						if isSel {
							row.Background(surf.RowSelected)
						} else if row.Hovered() {
							row.Background(surf.RowHover)
						}
						row.Children(func() {
							opt.Icon.standardView(c, tones.Secondary).Shrink(0)
							ui.Text(c, opt.Name).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
							if isSel {
								checkIcon.standardView(c, p.Accent).Shrink(0)
							}
						})
						row.OnClick(func() {
							a.prefs.Interface.DefaultOpenInApp = opt.ID
							a.preferencesChanged()
							pv.closeAllTDMenus()
							if err := a.launchOpenInApp(opt.ID, root); err != nil {
								a.queueErrorToast(err)
							}
						})
					}
					ui.Box(c).FillWidth().Height(0.5).Margin(3, 0).Background(surf.PopoverBorder)
					filesRow := ui.ButtonBase(c.Key("ws-openin-files-"+blk.ID)).
						FillWidth().Height(29).Padding(0, 9).Radius(7).Gap(9).AlignItems(ui.Center).
						Label(tx.WorkspaceOpenInExplorer())
					if filesRow.Hovered() {
						filesRow.Background(surf.RowHover)
					}
					filesRow.Children(func() {
						rpFilesIcon.standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, tx.WorkspaceOpenInExplorer()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Grow(1)
					})
					filesRow.OnClick(func() {
						dismissTransientThreadDetails(pv)
						a.openRightPanelSurface(blk.ID, rpKindFiles, "")
					})
				})
			})
	}
}

type resolvedScriptChoice struct {
	ID         string
	Name       string
	Command    string
	Icon       string
	Source     string // "" for saved project scripts, "t3.json" / "package.json" for file-discovered
	Configured *agentsvc.ProjectScript
}

func (a *app) renderThreadDetailsScriptsRow(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, fileScripts []kongd.FSFileScriptItem,
) {
	var allScripts []resolvedScriptChoice
	seenNames := make(map[string]bool)
	for i := range proj.Scripts {
		sc := proj.Scripts[i]
		scCopy := sc
		seenNames[strings.ToLower(sc.Name)] = true
		allScripts = append(allScripts, resolvedScriptChoice{
			ID:         sc.ID,
			Name:       sc.Name,
			Command:    sc.Command,
			Icon:       agentsvc.NormalizeProjectScriptIcon(sc.Icon),
			Configured: &scCopy,
		})
	}
	for _, fs := range fileScripts {
		if seenNames[strings.ToLower(fs.Name)] {
			continue
		}
		allScripts = append(allScripts, resolvedScriptChoice{
			ID:      "file:" + fs.Source + ":" + fs.Name,
			Name:    fs.Name,
			Command: fs.Command,
			Icon:    agentsvc.NormalizeProjectScriptIcon(fs.Icon),
			Source:  fs.Source,
		})
	}

	if len(allScripts) == 0 {
		addBtn := ui.ButtonBase(c.Key("ws-row-add-script-" + blk.ID)).FillWidth().Label(tx.WorkspaceAddProjectScript())
		a.styleThreadDetailsRow(c, addBtn, p, surf, false, false)
		addBtn.Children(func() {
			newTabIcon.standardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, tx.WorkspaceAddProjectScript()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
		})
		addBtn.OnClick(func() {
			a.openThreadDetailsScriptModal(pv, nil)
		})
		return
	}

	// Resolve primary script (preferred if still present, else first).
	primary := allScripts[0]
	prefID := a.preferredProjectScriptID(proj.ID)
	if prefID != "" {
		for _, cand := range allScripts {
			if cand.ID == prefID {
				primary = cand
				break
			}
		}
	}

	menuOpen := pv.tdScriptsMenuOpen
	rowH := a.touchControlSize(c, 32)
	moreW := a.touchControlSize(c, 28)
	splitWrap := ui.Row(c.Key("ws-row-scripts-wrap-" + blk.ID)).FillWidth().Height(rowH).Radius(8).AlignItems(ui.Center)
	splitWrap.Children(func() {
		runBtn := ui.ButtonBase(c.Key("ws-script-primary-"+blk.ID)).Grow(1).MinWidth(0).Height(rowH).
			Padding(0, 6, 0, 10).Radius(8).Gap(10).AlignItems(ui.Center).
			Label(primary.Name).Tooltip(primary.Command)
		if runBtn.Pressed() {
			runBtn.Background(p.Pressed)
		} else if runBtn.Hovered() {
			runBtn.Background(surf.RowHover)
		}
		runBtn.Children(func() {
			projectScriptIconRef(primary.Icon).standardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, primary.Name).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		runBtn.OnClick(func() {
			dismissTransientThreadDetails(pv)
			a.setPreferredProjectScriptID(proj.ID, primary.ID)
			a.runProjectScriptInWorkspaceTerminal(blk.ID, agentsvc.ProjectScript{
				ID:      primary.ID,
				Name:    primary.Name,
				Command: primary.Command,
				Icon:    primary.Icon,
			})
		})

		moreBtn := ui.ButtonBase(c.Key("ws-script-more-"+blk.ID)).Size(moreW, rowH).Radius(8).Center().Shrink(0).
			Label(tx.TdItemScripts()).Tooltip(tx.TdItemScripts())
		if menuOpen {
			moreBtn.Background(surf.RowSelected)
		} else if moreBtn.Pressed() {
			moreBtn.Background(p.Pressed)
		} else if moreBtn.Hovered() {
			moreBtn.Background(surf.RowHover)
		}
		moreBtn.Children(func() {
			wsChevronDownIcon.standardView(c, tones.Tertiary)
		})
		moreBtn.OnClick(func() {
			next := !pv.tdScriptsMenuOpen
			pv.closeAllTDMenus()
			pv.tdScriptsMenuOpen = next
		})
	})

	if menuOpen {
		renderTDAnchoredPopover(c, "td-scripts-pop-"+blk.ID, splitWrap, &pv.tdScriptsMenuOpen, 256, surf, func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					var lastSource string
					for _, item := range allScripts {
						sc := item
						if sc.Source != lastSource {
							lastSource = sc.Source
							if sc.Source != "" {
								if len(proj.Scripts) > 0 {
									ui.Box(c).FillWidth().Height(0.5).Margin(3, 0).Background(surf.PopoverBorder)
								}
								ui.Text(c, tx.TdScriptFromSource(sc.Source)).FontSize(10.5).FontWeight(600).
									TextColor(tones.Tertiary).Padding(3, 8, 1, 8)
							}
						}
						ui.Row(c.Key("td-scr-menu-row-" + blk.ID + "-" + sc.ID)).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
							playRow := ui.ButtonBase(c.Key("ws-script-run-"+blk.ID+"-"+sc.ID)).
								Grow(1).MinWidth(0).Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
								Label(sc.Name).Tooltip(sc.Command)
							if playRow.Hovered() {
								playRow.Background(surf.RowHover)
							}
							playRow.Children(func() {
								projectScriptIconRef(sc.Icon).standardView(c, tones.Secondary).Shrink(0)
								ui.Text(c, sc.Name).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							})
							playRow.OnClick(func() {
								pv.closeAllTDMenus()
								a.setPreferredProjectScriptID(proj.ID, sc.ID)
								a.runProjectScriptInWorkspaceTerminal(blk.ID, agentsvc.ProjectScript{
									ID:      sc.ID,
									Name:    sc.Name,
									Command: sc.Command,
									Icon:    sc.Icon,
								})
							})

							if sc.Configured != nil {
								cfgCopy := *sc.Configured
								editBtn := ui.ButtonBase(c.Key("ws-script-edit-"+blk.ID+"-"+sc.ID)).
									Size(26, 26).Radius(6).Center().Shrink(0).
									Label(tx.WorkspaceEditScript() + ": " + sc.Name).Tooltip(tx.WorkspaceEditScript())
								if editBtn.Hovered() {
									editBtn.Background(surf.RowHover)
								}
								editBtn.Children(func() {
									wsEditIcon.standardView(c, tones.Secondary)
								})
								editBtn.OnClick(func() {
									a.openThreadDetailsScriptModal(pv, &cfgCopy)
								})
							}
						})
					}

					ui.Box(c).FillWidth().Height(0.5).Margin(3, 0).Background(surf.PopoverBorder)
					addRow := ui.ButtonBase(c.Key("td-scr-menu-add-"+blk.ID)).
						FillWidth().Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
						Label(tx.WorkspaceAddProjectScript())
					if addRow.Hovered() {
						addRow.Background(surf.RowHover)
					}
					addRow.Children(func() {
						newTabIcon.standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, tx.WorkspaceAddProjectScript()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Grow(1)
					})
					addRow.OnClick(func() {
						a.openThreadDetailsScriptModal(pv, nil)
					})
				})
			})
	}
}

func (a *app) renderThreadDetailsBranchRow(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sid, root string, sum kongd.FSGitSummaryOutput, sumLoading bool,
) {
	if !sum.IsRepo {
		if sumLoading {
			ui.Row(c).FillWidth().Height(32).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
				renderPixelOrbitSpinner(c, 13, t.Dark, p, a.agentMotionDisabled(c))
				ui.Text(c, tx.GitChangesLoading()).FontSize(12.5).TextColor(tones.Secondary).SingleLine()
			})
			return
		}
		ui.Row(c).FillWidth().Height(32).Padding(0, 10).Gap(10).AlignItems(ui.Center).Children(func() {
			agentBranchIcon.standardView(c, tones.Tertiary).Shrink(0)
			ui.Text(c, tx.WorkspaceNotGitRepo()).FontSize(12.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
		})
		return
	}

	branchText := sum.Branch
	if pv != nil && strings.TrimSpace(pv.wsBranchHold) != "" && time.Now().Before(pv.wsBranchHoldUntil) {
		branchText = strings.TrimSpace(pv.wsBranchHold)
	}
	if branchText == "" {
		branchText = "HEAD"
	}
	if blk != nil && blk.ProjectID != "" {
		if proj, ok := a.agentFindProject(blk.ProjectID); ok && len(proj.TrackedRepos) >= 2 {
			a.renderWorktreeRepoSwitcher(c, t, p, tones, surf, tx, blk, pv, proj.TrackedRepos)
		}
	}
	menuOpen := pv.tdBranchMenuOpen
	branchBtn := ui.ButtonBase(c.Key("ws-row-branch-" + blk.ID)).FillWidth().Label(branchText)
	a.styleThreadDetailsRow(c, branchBtn, p, surf, menuOpen, false)
	branchBtn.Children(func() {
		agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, branchText).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if sum.Ahead > 0 {
			ui.Text(c, "↑"+strconv.Itoa(sum.Ahead)).FontSize(11.5).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
		}
		if sum.Behind > 0 {
			ui.Text(c, "↓"+strconv.Itoa(sum.Behind)).FontSize(11.5).TextColor(tones.Secondary).FontFeatures("tnum").SingleLine().Shrink(0)
		}
		wsChevronDownIcon.standardView(c, tones.Tertiary).Shrink(0)
	})
	branchBtn.OnClick(func() {
		next := !pv.tdBranchMenuOpen
		pv.closeAllTDMenus()
		pv.tdBranchMenuOpen = next
		if next {
			a.loadWorkspacePopoverBranches(blk.ID, pv, sid, root)
		}
	})

	if menuOpen {
		a.renderThreadDetailsBranchPickerPopover(c, t, p, tones, surf, tx, blk, pv, sid, root, sum, branchBtn)
	}
}

func (a *app) renderThreadDetailsBranchPickerPopover(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sid, root string, sum kongd.FSGitSummaryOutput, anchor ui.Element,
) {
	disableMotion := a.agentMotionDisabled(c)
	if !pv.wsBranchesLoading && pv.wsBranchesRoot != root {
		a.loadWorkspacePopoverBranches(blk.ID, pv, sid, root)
	}

	doCheckout := func(branchName string, create bool, startPoint string) {
		if pv.wsCheckoutBusy || strings.TrimSpace(branchName) == "" {
			return
		}
		pv.wsCheckoutBusy = true
		pv.wsBranchesErr = ""
		a.checkoutGitBranchForServer(sid, kongd.FSGitCheckoutInput{
			Path:       root,
			Branch:     strings.TrimSpace(branchName),
			Create:     create,
			StartPoint: strings.TrimSpace(startPoint),
		}, func(out kongd.FSGitCheckoutOutput, err error) {
			cur := a.agent.panes[blk.ID]
			if cur == nil {
				return
			}
			cur.wsCheckoutBusy = false
			if err != nil {
				cur.wsBranchesErr = err.Error()
			} else {
				cur.wsBranchesErr = ""
				cur.wsBranchQuery = ""
				cur.wsBranchesRoot = ""
				cur.closeAllTDMenus()
				a.queueToast("success", tx.WorkspaceBranchSwitchedTitle(), out.Branch)
			}
			a.invalidateAllWindows()
		})
	}

	renderTDAnchoredPopover(c, "td-branch-pop-"+blk.ID, anchor, &pv.tdBranchMenuOpen, 288, surf, func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				qTrim := strings.TrimSpace(pv.wsBranchQuery)
				ql := strings.ToLower(qTrim)

				exactLocal := false
				var localList, remoteList []kongd.FSGitBranchItem
				hasAnyRemote := false
				for _, br := range pv.wsBranches {
					if br.Remote {
						hasAnyRemote = true
					}
					if !br.Remote && strings.EqualFold(br.Name, qTrim) {
						exactLocal = true
					}
					if ql != "" && !strings.Contains(strings.ToLower(br.Name), ql) {
						continue
					}
					if br.Remote {
						remoteList = append(remoteList, br)
					} else {
						localList = append(localList, br)
					}
				}

				inBox := ui.Row(c.Key("ws-branch-search-box-"+blk.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center).Gap(6)
				agentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
				inBox.Children(func() {
					searchIcon.standardView(c, tones.Tertiary).Shrink(0)
					in := ui.TextInputBase(c.Key("ws-branch-search-in-"+blk.ID), &pv.wsBranchQuery).FillWidth().MinWidth(0).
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
						if qTrim == "" {
							return
						}
						for _, br := range pv.wsBranches {
							if !br.Remote && strings.EqualFold(br.Name, qTrim) {
								doCheckout(br.Name, false, "")
								return
							}
						}
						// Prefer selecting the top filtered branch over creating a new branch from a partial query.
						if len(localList) > 0 {
							doCheckout(localList[0].Name, false, "")
							return
						}
						if len(remoteList) > 0 {
							br := remoteList[0]
							localName := strings.TrimPrefix(br.Name, "origin/")
							doCheckout(localName, true, br.Name)
							return
						}
						if !strings.Contains(qTrim, " ") {
							startPt := ""
							if pv.tdStartFromRemote && sum.DefaultBranch != "" {
								startPt = "origin/" + sum.DefaultBranch
							}
							doCheckout(qTrim, true, startPt)
						}
					})
				})

				if pv.wsBranchesErr != "" {
					ui.Row(c).FillWidth().Padding(5, 8).Radius(7).Gap(6).AlignItems(ui.Center).
						Background(p.DangerContainer.Alpha(0.75)).Children(func() {
						statusErrorIcon.standardView(c, p.Danger).Shrink(0)
						ui.Text(c, displayHomeText(pv.wsBranchesErr)).FontSize(11).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
					})
				}

				if qTrim != "" {
					if prNum, ok := kongd.ParsePRReference(qTrim); ok {
						prLbl := tx.WtBranchCheckoutPRFmt(strconv.Itoa(prNum))
						prBtn := ui.ButtonBase(c.Key("ws-branch-pr-"+blk.ID)).
							FillWidth().Height(30).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
							Label(prLbl).Disabled(pv.wsCheckoutBusy)
						if prBtn.Hovered() {
							prBtn.Background(surf.RowHover)
						}
						prBtn.Children(func() {
							agentBranchIcon.standardView(c, p.Accent).Shrink(0)
							ui.Text(c, prLbl).FontSize(12.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…").Grow(1)
						})
						prBtn.OnClick(func() {
							pv.closeAllTDMenus()
							a.agentCheckoutPRInWorktree(blk.ID, sid, root, blk.ProjectID, blk.SessionID, qTrim)
						})
					}
				}

				if qTrim != "" && !exactLocal && !strings.Contains(qTrim, " ") {
					createLbl := tx.WorkspaceCreateBranch(qTrim)
					createBtn := ui.ButtonBase(c.Key("ws-branch-create-"+blk.ID)).
						FillWidth().Height(29).Padding(0, 8).Radius(7).Gap(8).AlignItems(ui.Center).
						Label(createLbl).Disabled(pv.wsCheckoutBusy)
					if createBtn.Hovered() {
						createBtn.Background(surf.RowHover)
					}
					createBtn.Children(func() {
						newTabIcon.standardView(c, p.Accent).Shrink(0)
						ui.Text(c, createLbl).FontSize(12.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…").Grow(1)
					})
					createBtn.OnClick(func() {
						startPt := ""
						if pv.tdStartFromRemote && sum.DefaultBranch != "" {
							startPt = "origin/" + sum.DefaultBranch
						}
						doCheckout(qTrim, true, startPt)
					})
				}

				if pv.wsBranchesLoading || pv.wsCheckoutBusy {
					ui.Row(c).FillWidth().Padding(8).Center().Gap(6).Children(func() {
						renderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
						lbl := tx.GitChangesLoading()
						if pv.wsCheckoutBusy {
							lbl = tx.WorkspaceSwitchingBranch()
						}
						ui.Text(c, lbl).FontSize(12).TextColor(tones.Secondary)
					})
					return
				}

				branchScrollEl := ui.Scroll(c.Key("ws-branch-list-"+blk.ID)).FillWidth().MaxHeight(220).
					TrackScroll(&pv.tdBranchScroll).ScrollbarAxes(false, true)
				branchViewH := branchScrollEl.LayoutBounds().H
				if branchViewH <= 0 {
					branchViewH = 220
				}
				branchScrollEl.Children(func() {
					ui.Column(c).FillWidth().Gap(1).Children(func() {
						const branchRowH = float32(28)
						const branchGap = float32(1)
						const branchHdrH = float32(20)
						viewH := branchViewH
						scrollY := pv.tdBranchScroll.Y
						yOff := float32(0)
						if len(localList) > 0 {
							ui.Text(c, tx.TdBranchLocalSection()).FontSize(10.5).FontWeight(600).TextColor(tones.Tertiary).Padding(3, 8, 1, 8)
							yOff += branchHdrH + branchGap
							first, last, topPad, botPad, _ := virtualRowRange(scrollY, viewH, yOff, branchRowH, branchGap, len(localList), 120)
							if topPad > 0 {
								ui.Box(c.Key("ws-br-loc-top-"+blk.ID)).FillWidth().Height(topPad).Shrink(0)
							}
							for i := first; i < last; i++ {
								item := localList[i]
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
									agentBranchIcon.standardView(c, tones.Secondary).Shrink(0)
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
										checkIcon.standardView(c, p.Accent).Shrink(0)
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
												a.queueToast("warning", tx.WtBranchReuseBusyToast(), "")
												return
											}
										}
										a.agentRebindSessionToWorktree(blk.ID, sid, blk.SessionID, item.WorktreePath, item.Name)
										return
									}
									pv.wsBranchHold = item.Name
									pv.wsBranchHoldUntil = time.Now().Add(4 * time.Second)
									doCheckout(item.Name, false, "")
								})
							}
							if botPad > 0 {
								ui.Box(c.Key("ws-br-loc-bot-"+blk.ID)).FillWidth().Height(botPad).Shrink(0)
							}
							yOff += float32(len(localList))*(branchRowH+branchGap)
						}
						if len(remoteList) > 0 {
							ui.Text(c, tx.TdBranchRemoteSection()).FontSize(10.5).FontWeight(600).TextColor(tones.Tertiary).Padding(5, 8, 1, 8)
							yOff += branchHdrH + 2 + branchGap
							first, last, topPad, botPad, _ := virtualRowRange(scrollY, viewH, yOff, branchRowH, branchGap, len(remoteList), 120)
							if topPad > 0 {
								ui.Box(c.Key("ws-br-rem-top-"+blk.ID)).FillWidth().Height(topPad).Shrink(0)
							}
							for i := first; i < last; i++ {
								item := remoteList[i]
								row := ui.ButtonBase(c.Key("ws-br-rem-"+blk.ID+"-"+strconv.Itoa(i))).
									FillWidth().Height(branchRowH).Padding(0, 8).Radius(6).Gap(8).AlignItems(ui.Center).
									Label(item.Name)
								if row.Hovered() {
									row.Background(surf.RowHover)
								}
								row.Children(func() {
									agentBranchIcon.standardView(c, tones.Tertiary).Shrink(0)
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
								ui.Box(c.Key("ws-br-rem-bot-"+blk.ID)).FillWidth().Height(botPad).Shrink(0)
							}
						}
						if len(localList) == 0 && len(remoteList) == 0 && qTrim == "" {
							ui.Text(c, tx.WorkspaceBranchesEmpty()).FontSize(12).TextColor(tones.Tertiary).Padding(8)
						}
					})
				})

				if hasAnyRemote {
					ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(surf.PopoverBorder)
					remToggle := ui.ButtonBase(c.Key("td-br-from-remote-"+blk.ID)).
						FillWidth().Height(28).Padding(0, 8).Radius(6).Gap(8).AlignItems(ui.Center).
						Label(tx.TdBranchStartFromRemote()).AccessSelected(pv.tdStartFromRemote)
					if remToggle.Hovered() {
						remToggle.Background(surf.RowHover)
					}
					remToggle.Children(func() {
						chk := ui.Box(c).Size(14, 14).Radius(4).Center().Shrink(0)
						if pv.tdStartFromRemote {
							chk.Background(p.Accent).Children(func() { checkIcon.standardView(c, p.AccentOnSolid) })
						} else {
							chk.Border(1, surf.PopoverBorder)
						}
						ui.Text(c, tx.TdBranchStartFromRemote()).FontSize(12).TextColor(tones.Secondary).SingleLine().Grow(1)
					})
					remToggle.OnClick(func() {
						pv.tdStartFromRemote = !pv.tdStartFromRemote
					})
				}
			})
		})
}

func (a *app) renderThreadDetailsGitActionsRow(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sid, root string, sum kongd.FSGitSummaryOutput,
) {
	disableMotion := a.agentMotionDisabled(c)
	prefMode := normalizeDefaultGitAction(a.prefs.Interface.DefaultGitAction)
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
		if pv.wsGitBusy {
			return
		}
		pv.wsGitBusy = true
		pv.wsGitErr = ""
		pv.closeAllTDMenus()
		a.execGitActionForServer(sid, kongd.FSGitActionInput{
			Path:   root,
			Action: op,
		}, func(out kongd.FSGitActionOutput, err error) {
			cur := a.agent.panes[blk.ID]
			if cur != nil {
				cur.wsGitBusy = false
			}
			if err != nil {
				a.queueErrorToast(err)
			} else {
				a.toastGitActionSuccess(out, a.msg())
			}
			a.invalidateAllWindows()
		})
	}

	actLbl := a.gitActionLabel(tx, primaryMode)
	actIcon := gitActionIcon(primaryMode)
	menuOpen := pv.tdGitActionsMenuOpen

	rowH := a.touchControlSize(c, 32)
	moreW := a.touchControlSize(c, 28)
	splitWrap := ui.Row(c.Key("ws-row-git-wrap-" + blk.ID)).FillWidth().Height(rowH).Radius(8).AlignItems(ui.Center)
	splitWrap.Children(func() {
		mainBtn := ui.ButtonBase(c.Key("ws-row-git-main-"+blk.ID)).Grow(1).MinWidth(0).Height(rowH).
			Padding(0, 6, 0, 10).Radius(8).Gap(10).AlignItems(ui.Center).
			Label(actLbl).Disabled(!primaryEnabled || pv.wsGitBusy)
		if !primaryEnabled && disabledReason != "" {
			mainBtn.Tooltip(disabledReason)
		}
		if primaryEnabled && !pv.wsGitBusy {
			if mainBtn.Pressed() {
				mainBtn.Background(p.Pressed)
			} else if mainBtn.Hovered() {
				mainBtn.Background(surf.RowHover)
			}
		} else {
			mainBtn.Opacity(0.5)
		}
		mainBtn.Children(func() {
			if pv.wsGitBusy {
				renderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
			} else {
				actIcon.standardView(c, tones.Secondary).Shrink(0)
			}
			ui.Text(c, actLbl).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		mainBtn.OnClick(func() {
			if !primaryEnabled || pv.wsGitBusy {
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
			wsChevronDownIcon.standardView(c, tones.Tertiary)
		})
		moreBtn.OnClick(func() {
			next := !pv.tdGitActionsMenuOpen
			pv.closeAllTDMenus()
			pv.tdGitActionsMenuOpen = next
		})
	})

	if menuOpen {
		renderTDAnchoredPopover(c, "td-git-actions-pop-"+blk.ID, splitWrap, &pv.tdGitActionsMenuOpen, 232, surf, func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					addMenuAction := func(key string, icon iconRef, label string, enabled bool, reason string, isDefault bool, run func()) {
						row := ui.ButtonBase(c.Key(key)).
							FillWidth().Height(29).Padding(0, 9).Radius(7).Gap(9).AlignItems(ui.Center).
							Label(label).Disabled(!enabled || pv.wsGitBusy)
						if !enabled && reason != "" {
							row.Tooltip(reason)
						}
						if enabled && !pv.wsGitBusy {
							if row.Hovered() {
								row.Background(surf.RowHover)
							}
						} else {
							row.Opacity(0.48)
						}
						row.Children(func() {
							icon.standardView(c, tones.Secondary).Shrink(0)
							ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1)
							if isDefault {
								checkIcon.standardView(c, p.Accent).Shrink(0)
							}
						})
						row.OnClick(func() {
							if enabled && !pv.wsGitBusy {
								run()
							}
						})
					}

					curDef := normalizeDefaultGitAction(a.prefs.Interface.DefaultGitAction)
					hasDirty := sum.ChangedFiles > 0

					addMenuAction("ws-gm-commit-"+blk.ID, wsCommitIcon, tx.WorkspaceGitActionCommit(),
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
					addMenuAction("ws-gm-cp-"+blk.ID, wsCloudUploadIcon, tx.WorkspaceGitActionCommitPush(),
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
					addMenuAction("ws-gm-push-"+blk.ID, wsCloudUploadIcon, tx.TdGitActionPush(),
						canPush, pushReason, false, func() {
							runDirectGitOp("push")
						})

					addMenuAction("ws-gm-pr-"+blk.ID, wsPullRequestIcon, tx.WorkspaceGitActionCreatePR(),
						sum.HasRemote && sum.HasGH, tx.WorkspaceGitGHMissing(), curDef == "create_pr", func() {
							a.prefs.Interface.DefaultGitAction = "create_pr"
							a.preferencesChanged()
							a.openThreadDetailsCommitModal(blk.ID, pv, "create_pr", sid, root, sum)
						})

					ui.Box(c).FillWidth().Height(0.5).Margin(3, 0).Background(surf.PopoverBorder)

					addMenuAction("ws-gm-pull-"+blk.ID, refreshIcon, tx.WorkspaceGitActionPull(),
						sum.Upstream != "", tx.TdGitReasonNoUpstream(), false, func() {
							runDirectGitOp("pull")
						})

					addMenuAction("ws-gm-fetch-"+blk.ID, refreshIcon, tx.WorkspaceGitActionFetch(),
						sum.HasRemote, tx.TdGitReasonNoRemote(), false, func() {
							runDirectGitOp("fetch")
						})
				})
			})
	}
}

func (a *app) renderThreadDetailsDiffRow(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, sum kongd.FSGitSummaryOutput,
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
		rpDiffIcon.standardView(c, tones.Secondary).Shrink(0)
		ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.GitChangesPaneTitle()).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Shrink(0)
			ui.Text(c, tx.GitChangesBasePrefix(baseShort)).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MinWidth(0)
		})
		if sum.ChangedFiles == 0 && sum.TotalAdditions == 0 && sum.TotalDeletions == 0 {
			ui.Text(c, tx.GitChangesCleanShort()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
		} else {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, "+"+formatGitStatCount(sum.TotalAdditions)).FontSize(12).FontWeight(500).TextColor(p.Success).FontFeatures("tnum").SingleLine()
				ui.Text(c, "-"+formatGitStatCount(sum.TotalDeletions)).FontSize(12).FontWeight(500).TextColor(p.Danger).FontFeatures("tnum").SingleLine()
			})
		}
	})
	changesBtn.OnClick(func() {
		dismissTransientThreadDetails(a.agent.panes[blk.ID])
		a.openRightPanelSurface(blk.ID, rpKindDiff, effBase)
	})
}
