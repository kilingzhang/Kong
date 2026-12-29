package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
)

type rpTabMatchKey struct {
	blockID string
}

type rightPanelRenderFlags struct {
	fadeContent         bool
	touch               bool
	showBackBtn         bool
	fullScreenPhonePage bool
	barLow              bool // the bar stands at the bottom, by the thumb
}

type rpTitleBarChrome struct {
	reserveLeft       bool
	reserveRight      bool
	showSidebarToggle bool
	titleRoom         float32
}

type rightPanelRenderCtx struct {
	t                *ui.Theme
	p                kit.Palette
	m                kit.UIMetrics
	tx               locales.Messages
	tones            kit.AgentTones
	surf             kit.AgentSurfaceSpec
	wl               *kit.WorkspaceLayout
	win              *kit.WorkspaceWindow
	blk              *kit.UIBlock
	ownerChat        *kit.UIBlock
	rp               *RightPanelPane
	options          []rpLauncherOption
	sid              string
	root             string
	backPrimaryID    string
	headerActionTone ui.Color
	hdrHeight        float32
	contentPaneW     float32
	topSafeInset     float32
	safeLeft         float32
	safeRight        float32
	bottomPad        float32
	titleBar         rpTitleBarChrome
	flags            rightPanelRenderFlags
}

func (w *Controller) bindRightPanelWindowShortcuts(c *ui.Context, rc *rightPanelRenderCtx) {
	win, blk, ownerChat, rp, options := rc.win, rc.blk, rc.ownerChat, rc.rp, rc.options
	// Single-key shortcuts (B/T/F/D/P/L/M/R/S/W) and ArrowUp/ArrowDown/Enter for "+" add-surface popover or empty launcher.
	typingActive, rpOverlaysBlocked := w.host.OverlaysBlockingShortcuts()
	if ownerChat != nil {
		if compFocused, _, tdBlock, rpBlock, _ := w.host.ChatPaneUIState(ownerChat.ID); compFocused || tdBlock {
			typingActive = true
			rpOverlaysBlocked = rpOverlaysBlocked || rpBlock
		} else if rpBlock {
			rpOverlaysBlocked = true
		}
	}
	if activeSC := w.ActiveRightPanelSideChatBlock(blk); activeSC != nil {
		if _, _, _, rpBlock, _ := w.host.ChatPaneUIState(activeSC.ID); rpBlock {
			rpOverlaysBlocked = true
		}
	}
	if rp.AddMenuOpen && !typingActive {
		var availIndices []int
		for i, opt := range options {
			if opt.available {
				availIndices = append(availIndices, i)
			}
		}
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			rp.AddMenuOpen = false
			rp.AddMenuHighlightIdx = -1
			c.Invalidate()
		})
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if len(availIndices) > 0 {
				rp.AddMenuHighlightIdx = (rp.AddMenuHighlightIdx + 1) % len(availIndices)
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if len(availIndices) > 0 {
				if rp.AddMenuHighlightIdx <= 0 {
					rp.AddMenuHighlightIdx = len(availIndices) - 1
				} else {
					rp.AddMenuHighlightIdx--
				}
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyEnter, func() {
			if rp.AddMenuHighlightIdx >= 0 && rp.AddMenuHighlightIdx < len(availIndices) {
				rp.AddMenuOpen = false
				chosen := options[availIndices[rp.AddMenuHighlightIdx]]
				rp.AddMenuHighlightIdx = -1
				chosen.run()
			}
		})
		for _, opt := range options {
			item := opt
			if item.available && len(item.shortcut) == 1 && item.shortcut[0] >= 'A' && item.shortcut[0] <= 'Z' {
				k := ui.KeyA + ui.Key(item.shortcut[0]-'A')
				c.OnWindowShortcut(0, k, func() {
					rp.AddMenuOpen = false
					rp.AddMenuHighlightIdx = -1
					item.run()
				})
			}
		}
	} else if rp.ActiveSurfaceID == "" && win != nil && win.FocusedBlockID == blk.ID && !typingActive {
		var availIndices []int
		for i, opt := range options {
			if opt.available {
				availIndices = append(availIndices, i)
			}
		}
		c.OnWindowShortcut(0, ui.KeyDown, func() {
			if len(availIndices) > 0 {
				rp.HighlightIdx = (rp.HighlightIdx + 1) % len(availIndices)
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyUp, func() {
			if len(availIndices) > 0 {
				if rp.HighlightIdx <= 0 {
					rp.HighlightIdx = len(availIndices) - 1
				} else {
					rp.HighlightIdx--
				}
				c.Invalidate()
			}
		})
		c.OnWindowShortcut(0, ui.KeyEnter, func() {
			if rp.HighlightIdx >= 0 && rp.HighlightIdx < len(availIndices) {
				options[availIndices[rp.HighlightIdx]].run()
			}
		})
		for _, opt := range options {
			item := opt
			if item.available && len(item.shortcut) == 1 && item.shortcut[0] >= 'A' && item.shortcut[0] <= 'Z' {
				k := ui.KeyA + ui.Key(item.shortcut[0]-'A')
				c.OnWindowShortcut(0, k, func() {
					item.run()
				})
			}
		}
	} else if win != nil && win.FocusedBlockID == blk.ID && len(rp.Surfaces) >= 2 && !rpOverlaysBlocked {
		c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() {
			w.CycleRightPanelSurface(blk.ID, -1)
		})
		c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() {
			w.CycleRightPanelSurface(blk.ID, 1)
		})
		for idx := 0; idx < 9; idx++ {
			targetIdx := idx
			c.OnWindowShortcut(ui.Cmd, ui.Key1+ui.Key(targetIdx), func() {
				w.SelectRightPanelSurfaceAt(blk.ID, targetIdx)
			})
		}
	}
	// Cmd+L is a command shortcut, not a single-key launcher shortcut: it keeps
	// working while a text input elsewhere still holds focus, like in a browser.
	if !rp.AddMenuOpen && win != nil && win.FocusedBlockID == blk.ID && !rpOverlaysBlocked {
		if page := w.ActiveRightPanelBrowserPage(blk); page != nil {
			c.OnWindowShortcut(ui.Cmd, ui.KeyL, func() { w.host.BrowserFocusAddress(page) })
			c.OnWindowShortcut(ui.Cmd, ui.KeyR, func() { w.host.BrowserReloadPage(page) })
			if w.host.BrowserFindOpen(page) {
				c.OnWindowShortcut(0, ui.KeyEscape, func() { w.host.BrowserHandleFindShortcut(page, "close") })
			}
		}
	}
}

func (w *Controller) renderRightPanelTopBar(c *ui.Context, rc *rightPanelRenderCtx) {
	p, win, blk := rc.p, rc.win, rc.blk
	hdrHeight, backPrimaryID := rc.hdrHeight, rc.backPrimaryID
	reserveTitleBarRight, showBackBtn, fullPhone := rc.titleBar.reserveRight, rc.flags.showBackBtn, rc.flags.fullScreenPhonePage

	barPadL := float32(8)
	if rc.titleBar.reserveLeft {
		barPadL = max(barPadL, 16+rc.titleBar.titleRoom)
		if rc.titleBar.showSidebarToggle {
			barPadL = 4
			if w.IsDesktopPlatform() && c.TitleBar().Left > 0 {
				barPadL = float32(c.TitleBar().Left) + 8
			}
		}
	}
	if showBackBtn {
		barPadL = 4
	}
	barPadR := float32(7)
	if reserveTitleBarRight && w.IsDesktopPlatform() {
		if barR := float32(c.TitleBar().Right); barR > 0 {
			barPadR = max(barPadR, barR+8)
		}
	}
	barPadTop := float32(0)
	totalHdrH := hdrHeight
	if fullPhone {
		if !rc.flags.barLow {
			barPadTop = rc.topSafeInset
			totalHdrH += rc.topSafeInset
		}
		barPadL = max(float32(8), rc.safeLeft+6)
		barPadR = max(float32(10), rc.safeRight+8)
		if w.IsDesktopPlatform() {
			if barL := float32(c.TitleBar().Left); barL > 0 {
				barPadL = max(barPadL, barL+6)
			}
			if barR := float32(c.TitleBar().Right); barR > 0 {
				barPadR = max(barPadR, barR+8)
			}
		}
	}
	topBar := ui.Row(c.Key("rp-topbar-"+blk.ID)).FillWidth().Height(totalHdrH).Shrink(0).
		Padding(barPadTop, barPadR, 0, barPadL).Gap(4).AlignItems(ui.Center)
	if w.IsDesktopPlatform() {
		topBar.DragWindow()
	}
	topBar.Children(func() {
		if (len(rc.rp.Surfaces) > 0 || showBackBtn) && rc.surf.HeaderHairline.A > 0 {
			line := ui.Box(c.Key("rp-topbar-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Height(0.5).
				Background(rc.surf.HeaderHairline).IgnoreInput(true)
			if rc.flags.barLow {
				line.Top(0)
			} else {
				line.Bottom(0)
			}
		}
		if rc.titleBar.showSidebarToggle && !showBackBtn && !fullPhone {
			w.CompactSidebarToggle(c, p, false)
		}
		if showBackBtn {
			w.renderPhonePaneBack(c, p, win, backPrimaryID, blk.ID)
		}
		if fullPhone && len(rc.rp.Surfaces) == 0 {
			ui.Text(c, rc.tx.MobileWorkspacePill()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).
				Padding(0, 4).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		} else {
			ui.Row(c.Key("rp-tabbar-left-" + blk.ID)).FillHeight().Grow(1).Shrink(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				if kit.IsStandaloneWorkbenchBlock(blk) && !rc.flags.touch {
					w.renderWorkbenchTopBarBadge(c, rc)
				}
				w.renderRightPanelTabStrip(c, rc)
				w.renderRightPanelAddSurfaceControl(c, rc)
			})
		}
		w.renderRightPanelTopBarRight(c, rc)
	})
}

func (w *Controller) renderRightPanelTabStrip(c *ui.Context, rc *rightPanelRenderCtx) {
	p := rc.p
	blk, rp := rc.blk, rc.rp
	contentPaneW := rc.contentPaneW
	touch := rc.flags.touch
	tabH, tabSelH, tabCloseSz := float32(26), float32(24), float32(16)
	if touch {
		tabH, tabSelH, tabCloseSz = 38, 36, 30
	}
	if len(rp.Surfaces) > 0 {
		_, activeSurface, _, _ := w.host.MainSurfaces(rc.t, p)
		fadeCol := activeSurface
		if fadeCol.A < 255 {
			fadeCol = p.Canvas
		}
		fadeCol.A = 255
		tabsWrap := ui.Box(c.Key("rp-tabs-wrap-" + blk.ID)).FillHeight().Shrink(1).MinWidth(0)
		tabsWrap.Children(func() {
			canReorder := len(rp.Surfaces) > 1 && !touch
			narrowTouchTabs := touch && ((contentPaneW > 0 && contentPaneW < 450) || w.host.Viewport().IsCompact())
			var dragMoveID, dragTargetID string
			var dragMoveBefore bool
			renderTabs := func(compress bool) {
				for i, s := range rp.Surfaces {
					drop := w.renderRightPanelTab(c, rightPanelTabRenderOpts{
						rc: rc, surface: s, index: i,
						tabH: tabH, tabSelH: tabSelH, tabCloseSz: tabCloseSz,
						narrowTouchTabs: narrowTouchTabs, canReorder: canReorder,
						compress: compress, shrinks: len(rp.Surfaces) <= 2,
					})
					if drop.moveID != "" {
						dragMoveID, dragTargetID, dragMoveBefore = drop.moveID, drop.targetID, drop.before
					}
				}
				if dragMoveID != "" {
					w.MoveRightPanelSurface(blk.ID, rp, dragMoveID, dragTargetID, dragMoveBefore)
				}
			}
			// One tab or two share the strip width and truncate their titles
			// instead of scrolling a tab's tail into view; a single one keeps
			// its icon. Three or more keep the horizontal scroll so every tab
			// stays reachable.
			if len(rp.Surfaces) <= 2 {
				ui.Row(c.Key("rp-tabs-fit-"+blk.ID)).Fill().Padding(0, 6).Gap(4).AlignItems(ui.Center).
					MinWidth(0).Children(func() { renderTabs(len(rp.Surfaces) == 2) })
				return
			}
			tabsScroll := ui.ScrollHorizontal(c.Key("rp-tabs-scroll-"+blk.ID)).
				Fill().Padding(0, 6).Gap(4).AlignItems(ui.Center).
				TrackScroll(&rp.TabScroll).
				ScrollbarAxes(true, false).
				ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 4, ThumbWidth: 2, MinLength: 20})
			kit.ApplyHorizontalScrollFadeMask(tabsScroll, &rp.TabScroll)
			bindRightPanelTabScrollInput(c, tabsScroll, rp)
			tabsScroll.Children(func() { renderTabs(false) })
			if rp.TabScroll.X > 2 {
				ui.Box(c.Key("rp-tabs-fade-l-" + blk.ID)).Absolute().Left(0).Top(0).Bottom(0).Width(14).
					LinearGradient(ui.LinearGradient{Angle: 90, From: fadeCol, To: fadeCol.Alpha(0)}).IgnoreInput(true)
			}
			if rp.TabScroll.MaxX-rp.TabScroll.X > 2 {
				ui.Box(c.Key("rp-tabs-fade-r-" + blk.ID)).Absolute().Right(0).Top(0).Bottom(0).Width(14).
					LinearGradient(ui.LinearGradient{Angle: 90, From: fadeCol.Alpha(0), To: fadeCol}).IgnoreInput(true)
			}
		})
	}
}

type rightPanelTabRenderOpts struct {
	rc              *rightPanelRenderCtx
	surface         *RightPanelSurface
	index           int
	tabH            float32
	tabSelH         float32
	tabCloseSz      float32
	narrowTouchTabs bool
	canReorder      bool
	// compress leaves the icon out; shrinks lets the title give way.
	compress bool
	shrinks  bool
}

type rightPanelTabDrop struct {
	moveID   string
	targetID string
	before   bool
}

func (w *Controller) renderRightPanelTab(c *ui.Context, opts rightPanelTabRenderOpts) rightPanelTabDrop {
	rc, surfItem := opts.rc, opts.surface
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, rp := rc.blk, rc.rp
	touch := rc.flags.touch
	idx := opts.index
	isActive := surfItem.ID == rp.ActiveSurfaceID
	showTabClose := !opts.narrowTouchTabs || isActive || len(rp.Surfaces) <= 1
	if opts.compress && len(rp.Surfaces) > 1 {
		showTabClose = isActive
	}
	tabTitle, tabAgentTitle := w.resolveRightPanelTabTitle(rc, surfItem)
	tabTitleLabel := tabTitle
	if tabAgentTitle {
		tabTitleLabel = cleanAgentLabel(tabTitle)
	}
	tabWeight := kit.WeightMedium
	if isActive {
		tabWeight = kit.WeightStrong
	}
	padRight := float32(6)
	if !showTabClose {
		padRight = 10
	}
	tabRow := ui.Row(c.Key("rp-tab-"+surfItem.ID)).Height(opts.tabH).Padding(0, padRight, 0, 10).Radius(8).Gap(5).
		AlignItems(ui.Center).Shrink(0)
	if opts.shrinks {
		tabRow.Shrink(1).MinWidth(0)
	}
	if rp.RevealSurfaceID == surfItem.ID {
		tabRow.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollNearest})
		rp.RevealSurfaceID = ""
	}
	if !isActive && tabRow.Hovered() {
		tabRow.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, tabRow)
	tabRow.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Button != 2 {
			return false
		}
		switch ev.Kind {
		case ui.InputPointerDown:
			return true
		case ui.InputPointerUp:
			if !ev.Canceled {
				w.CloseRightPanelSurface(blk.ID, rp, surfItem.ID)
			}
			return true
		}
		return false
	})
	var drop rightPanelTabDrop
	if opts.canReorder {
		drag, dropped := ui.Drop[rightPanelTabDrag](tabRow)
		if !dropped {
			drag, _ = ui.DragOver[rightPanelTabDrag](tabRow)
		}
		if drag.rpID == blk.ID && drag.surfID != "" && drag.surfID != surfItem.ID {
			from := slices.IndexFunc(rp.Surfaces, func(x *RightPanelSurface) bool { return x.ID == drag.surfID })
			if from >= 0 {
				before := from > idx
				if dropped {
					drop = rightPanelTabDrop{moveID: drag.surfID, targetID: surfItem.ID, before: before}
				} else {
					tabRow.DrawOver(func(pt *ui.Painter, r ui.Rect) {
						x := r.X
						if !before {
							x += r.W - 2
						}
						pt.Fill(ui.Rect{X: x, Y: r.Y + 4, W: 2, H: max(0, r.H-8)}, p.Accent, 1)
					})
				}
			}
		}
	}
	tabIcon := RightPanelSurfaceIcon(surfItem.Kind, surfItem.FilePath)
	tabFg := tones.Secondary
	if isActive {
		tabFg = p.Text
	}
	disableTabMotion := kit.MotionDisabled(w.host.Motion(), c)
	kit.HoldSelection(c, tabRow, func() {
		if isActive {
			glide := ui.Box(c.Key("rp-tab-glide-" + surfItem.ID)).
				Absolute().Fill().ZIndex(-1).Radius(8).Background(surf.RowSelected).IgnoreInput(true)
			kit.ApplySharedSelectionMatch(c, glide, rpTabMatchKey{blockID: blk.ID})
		}
		selBtn := ui.ButtonBase(c.Key("rp-tab-sel-" + surfItem.ID)).Height(opts.tabSelH).Gap(5).
			AlignItems(ui.Center).Label(tabTitleLabel).AccessSelected(isActive)
		if opts.shrinks {
			selBtn.Shrink(1).MinWidth(0)
		}
		selBtn.Tooltip(tabTitleLabel)
		if opts.canReorder {
			selBtn.Drag(rightPanelTabDrag{rpID: blk.ID, surfID: surfItem.ID})
			if selBtn.Dragging() {
				tabRow.Opacity(0.42)
			}
		}
		if selBtn.Pressed() && !isActive {
			tabRow.Background(p.Pressed)
		}
		kit.ApplyTouchPressScale(c, tabRow, 0.96, disableTabMotion)
		selBtn.Children(func() {
			if !opts.compress {
				if engine := w.chatTabEngine(rc, surfItem); engine != "" {
					kit.EngineBrandIcon(engine).DrawView(c, 14, kit.EngineBrandColor(engine, rc.t.Dark, tabFg, isActive, false), 0, false).Shrink(0)
				} else {
					tabIcon.StandardView(c, tabFg).Shrink(0)
				}
			}
			tabMaxW := float32(140)
			if opts.narrowTouchTabs {
				if isActive {
					tabMaxW = 156
				} else {
					tabMaxW = 104
				}
			}
			if tabAgentTitle {
				if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
					Source: tabTitle, Title: true, FontSize: kit.FontBody,
					FontWeight: tabWeight, MaxLines: 1,
					Tone: tabFg, ToneOverride: true,
				}); ok {
					md.MaxWidth(tabMaxW)
					if opts.shrinks {
						md.Shrink(1).MinWidth(0)
					}
				} else {
					ui.Text(c, tabTitleLabel).FontSize(kit.FontBody).FontWeight(tabWeight).
						TextColor(tabFg).SingleLine().MaxWidth(tabMaxW).Ellipsis("…").
						Shrink(1).MinWidth(0)
				}
			} else {
				ui.Text(c, tabTitle).FontSize(kit.FontBody).FontWeight(tabWeight).
					TextColor(tabFg).SingleLine().MaxWidth(tabMaxW).Ellipsis("…").
					Shrink(1).MinWidth(0)
			}
			w.drawChatTabState(c, rc, surfItem, disableTabMotion)
		})
		selBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			w.ActivateRightPanelSurface(blk.ID, rp, surfItem.ID)
		})

		if showTabClose {
			closeBtn := ui.ButtonBase(c.Key("rp-tab-close-"+surfItem.ID)).Size(opts.tabCloseSz, opts.tabCloseSz).Radius(6).Center().Shrink(0).
				Label(tx.RpTabClose() + " " + tabTitleLabel).Tooltip(tx.RpTabClose())
			if closeBtn.Pressed() {
				closeBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, closeBtn) {
				closeBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, closeBtn, 0.90, disableTabMotion)
			showCloseGlyph := isActive || kit.TouchHover(c, tabRow) || kit.TouchHover(c, closeBtn) || touch
			closeTone := tones.Tertiary
			if !showCloseGlyph {
				closeTone = closeTone.Alpha(0.35)
			}
			closeBtn.Children(func() {
				kit.CloseIcon.StandardView(c, closeTone)
			})
			closeBtn.OnClick(func() {
				w.TouchHapticLight(c)
				w.CloseRightPanelSurface(blk.ID, rp, surfItem.ID)
			})
		}
	})
	w.attachRightPanelTabContextMenu(c, tabRow, rc, surfItem, tabTitleLabel, idx)
	return drop
}

func bindRightPanelTabScrollInput(c *ui.Context, tabsScroll ui.Element, rp *RightPanelPane) {
	svcs := c.Services()
	tabsScroll.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputScroll || ev.Mods&ui.Shift != 0 || rp.TabScroll.MaxX <= 0.5 {
			return false
		}
		ax, ay := kit.AbsF(ev.DX), kit.AbsF(ev.DY)
		if ay > ax && ev.DY != 0 {
			next := rp.TabScroll.X + ev.DY
			if next < 0 {
				next = 0
			} else if next > rp.TabScroll.MaxX {
				next = rp.TabScroll.MaxX
			}
			if next != rp.TabScroll.X {
				rp.TabScroll.X = next
				svcs.Invalidate()
				return true
			}
		}
		return false
	})
}

// drawChatTabState marks the tab of a chat that works or waits for the user.
func (w *Controller) drawChatTabState(c *ui.Context, rc *rightPanelRenderCtx, surfItem *RightPanelSurface, still bool) {
	if surfItem.Kind != RPKindSideChat && surfItem.Kind != RPKindChat || surfItem.SubBlockID == "" {
		return
	}
	sub := rc.wl.Blocks[surfItem.SubBlockID]
	if sub == nil || sub.SessionID == "" {
		return
	}
	attention := w.host.SideChatAttentionKind(sub.SessionID)
	col := rc.p.Info
	switch attention {
	case "approval":
		col = rc.p.Warning
	case "input", "running":
	default:
		return
	}
	kit.RenderPixelStateDot(c, 6, col, col.Mix(ui.RGB(255, 255, 255), 0.30), attention == "running", still).Shrink(0)
}

func (w *Controller) resolveRightPanelTabTitle(rc *rightPanelRenderCtx, surfItem *RightPanelSurface) (string, bool) {
	tx, wl, blk := rc.tx, rc.wl, rc.blk
	tabTitle := surfItem.Title
	agentTitle := false
	if (surfItem.Kind == RPKindSideChat || surfItem.Kind == RPKindChat) && surfItem.SubBlockID != "" {
		if subBlk := wl.Blocks[surfItem.SubBlockID]; subBlk != nil && subBlk.SessionID != "" {
			if sess, ok := w.host.FindSession(subBlk.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
				tabTitle = citation.PromptDisplayText(sess.Title)
				agentTitle = true
			}
		} else if subBlk != nil && surfItem.Follows {
			tabTitle = tx.FlowTalk()
		} else if subBlk != nil && surfItem.Kind == RPKindChat {
			tabTitle = tx.SidebarNewChat()
		}
	} else if surfItem.Kind == RPKindTask {
		if name := w.host.TaskName(surfItem.IssueID); name != "" {
			tabTitle = name
		}
	} else if surfItem.Kind == RPKindLinkTasks {
		tabTitle = tx.IssueLinkAutomatically()
	} else if surfItem.Kind == RPKindWire {
		tabTitle = tx.RpSurfaceWireInspector()
	} else if surfItem.Kind == RPKindRemoteDesktop {
		if lbl, ok := w.host.RDEmbeddedTitle(blk.ID, surfItem.ID); ok {
			tabTitle = lbl
		} else if strings.TrimSpace(tabTitle) == "" {
			tabTitle = tx.RpSurfaceRemoteDesktop()
		}
	} else if surfItem.Kind == RPKindTerminal {
		tabTitle = w.terminalTabTitle(rc, surfItem)
	} else if surfItem.Kind == RPKindBrowser && surfItem.Page != nil {
		if title := w.host.BrowserPageTitle(surfItem.Page); title != "" {
			tabTitle = title
		}
	}
	return tabTitle, agentTitle
}

func (w *Controller) attachRightPanelTabContextMenu(
	c *ui.Context, tabRow ui.Element, rc *rightPanelRenderCtx,
	surfItem *RightPanelSurface, tabTitle string, idx int,
) {
	p, tx, win, blk, rp := rc.p, rc.tx, rc.win, rc.blk, rc.rp
	var tabItems []kit.ActionSheetItem
	if surfItem.Kind == RPKindRemoteDesktop && w.IsDesktopPlatform() {
		if w.host.RDIsEmbeddedAt(blk.ID, surfItem.ID) {
			tabItems = append(tabItems,
				kit.ActionSheetItem{
					Label: tx.RemoteDesktopPopOutWindow(),
					Run:   func() { w.host.RDPopOutToWindow() },
				},
				kit.ActionSheetItem{Separator: true},
			)
		}
	}
	if surfItem.Kind == RPKindFile && surfItem.FilePath != "" {
		filePath := surfItem.FilePath
		copyIc := kit.CopyIcon
		tabItems = append(tabItems,
			kit.ActionSheetItem{
				Label: tx.RpTabCopyPath(),
				Icon:  &copyIc,
				Run: func() {
					c.Services().WriteClipboard(filePath)
					w.host.QueueToast("success", tx.ServerCopied(), "")
				},
			},
			kit.ActionSheetItem{Separator: true},
		)
	}
	if surfItem.Kind == RPKindBrowser && surfItem.Page != nil {
		page := surfItem.Page
		pageURL := strings.TrimSpace(w.host.BrowserPageURL(page))
		if pageURL != "" {
			copyIc := kit.CopyIcon
			tabItems = append(tabItems, kit.ActionSheetItem{
				Label: tx.RpBrowserCopyURL(),
				Icon:  &copyIc,
				Run: func() {
					c.Services().WriteClipboard(pageURL)
					w.host.QueueToast("success", tx.ServerCopied(), "")
				},
			})
			reloadIc := kit.RefreshIcon
			tabItems = append(tabItems, kit.ActionSheetItem{
				Label: tx.RpBrowserReload(),
				Icon:  &reloadIc,
				Run:   func() { w.host.BrowserReloadPage(page) },
			})
			searchIc := kit.SearchIcon
			tabItems = append(tabItems, kit.ActionSheetItem{
				Label: tx.RpBrowserFindInPage(),
				Icon:  &searchIc,
				Run: func() {
					w.ActivateRightPanelSurface(blk.ID, rp, surfItem.ID)
					w.host.BrowserHandleFindShortcut(page, "open")
				},
			})
			extIc := kit.ExternalOpenIcon
			if opener, ok := page.(interface{ OpensElsewhere() bool }); !ok || opener.OpensElsewhere() {
				tabItems = append(tabItems, kit.ActionSheetItem{
					Label: tx.RpBrowserOpenExternal(),
					Icon:  &extIc,
					Run:   func() { c.Services().OpenURL(pageURL) },
				})
			}
		}
		tabItems = append(tabItems, kit.ActionSheetItem{Separator: true})
	}
	surfID := surfItem.ID
	closeIc := kit.CloseIcon
	tabItems = append(tabItems, kit.ActionSheetItem{
		Label: tx.RpTabClose(),
		Icon:  &closeIc,
		Run:   func() { w.CloseRightPanelSurface(blk.ID, rp, surfID) },
	})
	if len(rp.Surfaces) > 1 {
		tabItems = append(tabItems, kit.ActionSheetItem{
			Label: tx.RpTabCloseOthers(),
			Run:   func() { w.closeOtherRightPanelSurfaces(blk.ID, rp, surfID) },
		})
	}
	if idx+1 < len(rp.Surfaces) {
		tabItems = append(tabItems, kit.ActionSheetItem{
			Label: tx.RpTabCloseToRight(),
			Run:   func() { w.closeRightOfRightPanelSurface(blk.ID, rp, surfID) },
		})
	}
	if w.HasClosedRightPanelTabs(win, blk) {
		tabItems = append(tabItems,
			kit.ActionSheetItem{Separator: true},
			kit.ActionSheetItem{
				Label: tx.RpTabReopenClosed(),
				Run:   func() { w.ReopenLastClosedRightPanelTab(blk.ID) },
			},
		)
	}
	if len(rp.Surfaces) > 1 {
		tabItems = append(tabItems,
			kit.ActionSheetItem{Separator: true},
			kit.ActionSheetItem{
				Label:       tx.RpTabCloseAll(),
				Destructive: true,
				Run:         func() { w.CloseAllRightPanelSurfaces(blk.ID, rp) },
			},
		)
	}
	w.AttachAdaptiveContextMenu(c, p, tabRow, "rp-tab-actions-"+blk.ID+"-"+surfItem.ID, tabTitle, tabItems)
}

func (w *Controller) renderRightPanelAddSurfaceControl(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, rp, options := rc.blk, rc.rp, rc.options
	headerActionTone := rc.headerActionTone
	touch := rc.flags.touch
	addBtnSize := w.TouchControlSize(c, 24)
	addRadius := float32(6)
	if touch {
		addRadius = 10
	}
	addBtn := ui.ButtonBase(c.Key("rp-add-"+blk.ID)).Size(addBtnSize, addBtnSize).Radius(addRadius).Center().Shrink(0).
		Label(tx.RpAddSurfaceTooltip()).Tooltip(tx.RpAddSurfaceTooltip())
	if rp.AddMenuOpen {
		addBtn.Background(p.AccentContainer)
	} else if addBtn.Pressed() {
		addBtn.Background(p.Pressed)
	} else if addBtn.Hovered() {
		addBtn.Background(p.Hover)
	}
	if touch {
		kit.ApplyTouchPressScale(c, addBtn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
	}
	addFg := headerActionTone
	if rp.AddMenuOpen {
		addFg = p.Accent
	} else if addBtn.Hovered() {
		addFg = p.Text
	}
	addBtn.Children(func() {
		kit.NewTabIcon.ActionView(c, addFg)
	})
	addBtn.OnClick(func() {
		w.TouchHapticSelection(c)
		nextOpen := !rp.AddMenuOpen
		if nextOpen {
			w.BlurFocusedInputs(c)
		}
		rp.AddMenuOpen = nextOpen
		rp.AddMenuHighlightIdx = -1
		c.Services().Invalidate()
	})
	if rp.AddMenuOpen || kit.IsPhoneWorkspace(c) {
		kit.PhonePopoverOrSheet(c, addBtn, kit.PhonePopoverSheetOpts{Key: "rp-add-pop-" + blk.ID, Open: &rp.AddMenuOpen, Title: tx.RpOpenASurface(),
			SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, DragHeaderHeight: 56}, func(panel ui.Element, sheet bool) {
			renderMenuRows := func() {
				if sheet {
					ui.Box(c).FillWidth().Padding(2, 4, 8, 4).Children(func() {
						ui.Text(c, tx.RpOpenASurface()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
					})
				}
				rowH, rowRadius, rowPadX := float32(30), float32(8), float32(10)
				if sheet {
					rowH, rowRadius, rowPadX = 48, 12, 14
				} else if touch {
					rowH = 44
				}
				hasAnyAvailable := false
				for _, opt := range options {
					if opt.available {
						hasAnyAvailable = true
						break
					}
				}
				availRank := 0
				for _, opt := range options {
					if sheet && hasAnyAvailable && !opt.available {
						continue
					}
					item := opt
					myRank := -1
					if item.available {
						myRank = availRank
						availRank++
					}
					isAddHighlighted := item.available && rp.AddMenuHighlightIdx == myRank
					row := ui.ButtonBase(c.Key("rp-add-opt-"+blk.ID+"-"+item.kind)).
						FillWidth().Height(rowH).Padding(0, rowPadX).Radius(rowRadius).Gap(12).AlignItems(ui.Center).
						Label(item.label).Disabled(!item.available)
					if sheet {
						row.Background(p.SurfaceSubtle).Border(0.5, p.Border)
					}
					if !item.available && item.disabledReason != "" {
						row.Tooltip(item.disabledReason)
					} else if !touch {
						tip := item.label
						if item.tooltip != "" {
							tip = item.tooltip
						}
						if item.shortcut != "" {
							row.Tooltip(tip + " (" + item.shortcut + ")")
						} else {
							row.Tooltip(tip)
						}
					}
					if item.available {
						if row.Pressed() {
							row.Background(p.Pressed)
						} else if row.Hovered() || isAddHighlighted {
							row.Background(surf.RowHover)
						}
						if sheet {
							kit.ApplyTouchPressScale(c, row, 0.98, kit.MotionDisabled(w.host.Motion(), c))
						}
					}
					fg := p.Text
					icTone := tones.Secondary
					if !item.available {
						fg = tones.Tertiary.Alpha(0.55)
						icTone = tones.Tertiary.Alpha(0.45)
					}
					var targetSlot ui.Element
					row.Children(func() {
						if sheet {
							ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
								Background(p.Accent.Alpha(0.11)).Children(func() {
								item.icon.StandardView(c, p.Accent)
							})
							ui.Text(c, item.label).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						} else {
							// A fixed icon box keeps every label on one edge,
							// whatever each glyph's own width.
							ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
								item.icon.StandardView(c, icTone)
							})
							ui.Text(c, item.label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						}
						targetSlot = w.launcherTargetSlot(c, rc, item)
						if sheet {
							w.renderRightPanelOptionTrailing(c, rc, item, true)
						} else if !touch && item.shortcut != "" {
							renderRightPanelKbdBadge(c, surf, tones, item.shortcut, item.available)
						}
					})
					row.OnClick(func() {
						if !item.available {
							return
						}
						w.TouchHapticSelection(c)
						rp.AddMenuOpen = false
						rp.AddMenuHighlightIdx = -1
						item.run()
					})
					w.renderLauncherTarget(c, rc, item, targetSlot, func() {
						rp.AddMenuOpen = false
						rp.AddMenuHighlightIdx = -1
					})
				}
			}
			if sheet {
				ui.Scroll(c.Key("rp-add-sheet-scroll-" + blk.ID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Gap(6).Padding(0, 0, 10, 0).Children(func() {
						renderMenuRows()
						w.renderRightPanelExistingSideChatsSection(c, rc, true)
						w.renderRightPanelReopenClosedButton(c, rc, true)
					})
				})
				return
			}
			menuW := float32(232)
			if slices.ContainsFunc(options, func(o rpLauncherOption) bool { return len(o.targets) > 0 }) {
				menuW = 300
			}
			panel.Margin(4, 0, 0, 0).Width(menuW).Padding(5).Gap(2).Radius(11).
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
				Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.24)).Children(renderMenuRows)
		})
	}
}

func (w *Controller) renderRightPanelTopBarRight(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx := rc.p, rc.tx
	wl, win, blk, ownerChat := rc.wl, rc.win, rc.blk, rc.ownerChat
	headerActionTone, contentPaneW := rc.headerActionTone, rc.contentPaneW
	touch := rc.flags.touch
	// Right: [Maximize ↗/↙] [Terminal _] [RightPanel |]
	rightGap := float32(4)
	hdrBtnSize := w.TouchControlSize(c, 24)
	if touch && (w.host.Viewport().SlideOverInspector || (contentPaneW > 0 && contentPaneW < 460)) {
		rightGap = 2
		hdrBtnSize = 38
	}
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	ui.Row(c.Key("rp-topbar-right-" + blk.ID)).Shrink(0).Gap(rightGap).AlignItems(ui.Center).Children(func() {
		renderHdrBtn := func(key string, icon kit.IconRef, label string, active bool, run func()) {
			btn := ui.ButtonBase(c.Key(key)).Size(hdrBtnSize, hdrBtnSize).Radius(8).Center().Shrink(0).
				Label(label).Tooltip(label)
			if active {
				btn.Background(p.AccentContainer)
			} else if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, btn, 0.92, disableMotion)
			fg := headerActionTone
			if active {
				fg = p.Accent
			} else if kit.TouchHover(c, btn) || btn.Pressed() {
				fg = p.Text
			}
			btn.Children(func() {
				icon.ActionView(c, fg)
			})
			btn.OnClick(func() {
				w.TouchHapticSelection(c)
				if run != nil {
					run()
				}
			})
		}

		isStandaloneWB := kit.IsStandaloneWorkbenchBlock(blk)
		if !w.NavA.PhoneWorkspace && !rc.flags.fullScreenPhonePage {
			isZoomed := win != nil && win.ZoomedBlockID == blk.ID
			maxIcon := kit.RpMaximizeIcon
			maxTip := tx.RpMaximizeTooltip()
			if isZoomed {
				maxIcon = kit.RpMinimizeIcon
				maxTip = tx.RpRestoreTooltip()
			}
			renderHdrBtn("rp-max-"+blk.ID, maxIcon, maxTip, isZoomed, func() {
				wl.ToggleZoom(blk.ID)
				c.Services().Invalidate()
			})

			anchorID := blk.ID
			if ownerChat != nil {
				anchorID = ownerChat.ID
			}
			termOpen := false
			if isStandaloneWB {
				if rp := w.RightPanels[blk.ID]; rp != nil {
					for _, s := range rp.Surfaces {
						if s != nil && s.Kind == RPKindTerminal {
							termOpen = true
							break
						}
					}
				}
			} else {
				termOpen = w.FindOwnedTerminalBlock(win, ownerChat) != nil
			}
			if win.HasSessions() {
				renderHdrBtn("rp-term-"+blk.ID, kit.WSTerminalDrawerIcon, tx.WorkspaceToggleTerminalTooltip(), termOpen, func() {
					if isStandaloneWB {
						w.OpenRightPanelSurface(blk.ID, RPKindTerminal, "")
						return
					}
					w.ToggleWorkspaceTerminalSplit(anchorID)
				})
			}
		}

		if isStandaloneWB {
			w.renderWorkbenchAIChatToggleButton(c, rc, hdrBtnSize, disableMotion)
			if !rc.flags.fullScreenPhonePage {
				renderHdrBtn("rp-wb-close-"+blk.ID, kit.CloseIcon, tx.WorkbenchClose(), false, func() {
					w.CloseWorkbench(blk.WorkbenchKey)
				})
			}
		} else if !rc.flags.fullScreenPhonePage {
			renderHdrBtn("rp-close-panel-"+blk.ID, kit.WSChangesPanelIcon, tx.WorkspaceToggleChangesTooltip(), true, func() {
				w.ToggleWorkspaceRightPanel(blk.ID)
			})
		}
	})
}
