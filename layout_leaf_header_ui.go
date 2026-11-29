package main

import (
	sidebarui "kong/internal/ui/chat/sidebar"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"kong/internal/pathfmt"
	companionui "kong/internal/ui/chat/companion"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
	terminalui "kong/internal/ui/terminal"
	threaddetails "kong/internal/ui/threaddetails"
)

type leafHeaderGeoFlags struct {
	isTiled         bool
	isTopLeft       bool
	isTopRight      bool
	isTopRow        bool
	isSingleInLayer bool
	isActivePane    bool
}

type leafHeaderVisFlags struct {
	fadeContent       bool
	hovered           bool
	noHover           bool
	showHeaderActions bool
	isCreationPane    bool
	isSideChatPane    bool
}

type leafHeaderModeFlags struct {
	includesSidebarToggle bool
	isRegularAgentChat    bool
	wsPopoverOpen         bool
}

type leafHeaderCtx struct {
	t                *ui.Theme
	p                kit.Palette
	m                kit.UIMetrics
	tx               locales.Messages
	wl               *workspaceLayout
	win              *WorkspaceWindow
	layer            *WindowLayer
	blk              *UIBlock
	companionSess    agentproto.Session
	creationPV       *agentPaneView
	creationHdr      creationui.HeaderLayout
	hdrIconColor     ui.Color
	hdrTextColor     ui.Color
	headerActionTone ui.Color
	h                float32
	shown            float32
	availW           float32
	leafW            float32
	creationW        float32
	hdrHeight        float32
	geo              leafHeaderGeoFlags
	vis              leafHeaderVisFlags
	mode             leafHeaderModeFlags
}

type paneOverflowAction struct {
	label string
	run   func()
}

func (a *app) renderLeafHeaderArea(c *ui.Context, hc *leafHeaderCtx) {
	t, p, m, tx := hc.t, hc.p, hc.m, hc.tx
	wl, win, layer, blk := hc.wl, hc.win, hc.layer, hc.blk
	isTiled, isTopLeft, isTopRight := hc.geo.isTiled, hc.geo.isTopLeft, hc.geo.isTopRight
	isTopRow, isSingleInLayer, isActivePane := hc.geo.isTopRow, hc.geo.isSingleInLayer, hc.geo.isActivePane
	fadeContent, hovered, noHover := hc.vis.fadeContent, hc.vis.hovered, hc.vis.noHover
	showHeaderActions, isCreationPane, isSideChatPane := hc.vis.showHeaderActions, hc.vis.isCreationPane, hc.vis.isSideChatPane
	companionSess, creationPV := hc.companionSess, hc.creationPV
	h, shown, availW, leafW := hc.h, hc.shown, hc.availW, hc.leafW

	includesSidebarToggle := blk.ID == a.compactNavA.compactTogglePane
	bar := c.TitleBar()
	controlInset := float32(116)
	if !a.isDesktopPlatform() {
		controlInset = a.touchControlSize(c, 28) + 8
	} else if a.winLifecycle.fullScreen {
		controlInset = 40
	} else if bar.Left > 0 {
		controlInset = max(controlInset, max(float32(bar.Left)+8, 84)+36)
	} else if bar.Right > 0 {
		controlInset = 88
	}
	left := float32(14)
	if !isTiled {
		left = 10
	}
	if isTiled && isTopLeft {
		left = 16 + max(float32(0), 1-shown)*controlInset
	}
	if includesSidebarToggle {
		left = 4
		if a.isDesktopPlatform() && bar.Left > 0 {
			left = float32(bar.Left) + 8
		}
	}
	right := float32(7)
	if leafW > 0 && leafW < 180 {
		left = min(left, 8)
		right = 5
	}
	if isTiled && isTopRow && isTopRight && a.isDesktopPlatform() && bar.Right > 0 {
		right = max(right, float32(bar.Right)+8)
	}
	hdrHeight := m.PaneHeaderHeight
	if isTiled && isTopRow && (a.compactNavA.compactWorkspace || a.prefs.Interface.Layout != 0) {
		hdrHeight = max(h, m.PaneHeaderHeight)
	}
	creationW := leafW
	if isTiled && availW > 0 && win.canvasHandle.Bounds(c).W > 0 {
		creationW = availW
	}
	if isCreationPane {
		hc.creationHdr = creationui.ComputeHeaderLayout(creationW, showHeaderActions, isSingleInLayer, a.creation.EffectiveStatus().PendingReady)
	}
	isRegularAgentChat := blk.Kind == blockKindAgentChat && !isSideChatPane && !isCreationPane
	wsPopoverOpen := false
	if isRegularAgentChat {
		if chatPV := a.agent.panes[blk.ID]; chatPV != nil && chatPV.wsGitA.WorkspacePopoverOpen {
			wsPopoverOpen = true
		}
		if a.prefs.Interface.ThreadDetailsOpen || a.findOwnedRightPanelBlock(win, blk) != nil {
			wsPopoverOpen = true
		}
	}
	hc.creationW = creationW
	hc.hdrHeight = hdrHeight
	hc.mode = leafHeaderModeFlags{
		includesSidebarToggle: includesSidebarToggle,
		isRegularAgentChat:    isRegularAgentChat,
		wsPopoverOpen:         wsPopoverOpen,
	}
	headerVisible := blk.Kind != blockKindRightPanel && (isSideChatPane || isCreationPane || wsPopoverOpen || a.prefs.Interface.HeaderBehavior == "Always show" || (a.prefs.Interface.HeaderBehavior == "Show on hover" && (noHover || hovered || (creationPV != nil && creationPV.reqDeck.creationPopoverOpen))))
	if !headerVisible {
		if isTiled {
			ui.Box(c).Height(10).Shrink(0).DragWindow()
		}
		return
	}

	hdrIconColor := p.Muted
	hdrTextColor := p.Text
	headerActionTone := p.Muted
	if a.material == 0 && a.prefs.Interface.GlassPanes {
		hdrIconColor = p.Text
		hdrTextColor = p.Text
		headerActionTone = p.Text.Alpha(kit.ChromeFaintAlpha)
	}
	if !isSingleInLayer {
		if isActivePane {
			if a.material != 0 {
				hdrIconColor = p.Accent
			}
		} else if fadeContent {
			hdrTextColor = p.Muted
			hdrIconColor = p.Tertiary
		}
	}
	hc.hdrIconColor = hdrIconColor
	hc.hdrTextColor = hdrTextColor
	hc.headerActionTone = headerActionTone

	a.reconcilePaneProjectPicker(blk)
	surf := a.agentSurfaces(t, p)
	hdr := ui.Row(c.Key("leaf-hdr-"+blk.ID)).Height(hdrHeight).Shrink(0).Padding(0, right, 0, left).Gap(6).AlignItems(ui.Center).Clip()
	if isRegularAgentChat {
		a.attachAgentHeaderContextMenu(c, hdr, agentHeaderContextMenuArgs{p: p, tx: tx, wl: wl, win: win, layer: layer, blk: blk, isTiled: isTiled, isSingleInLayer: isSingleInLayer})
	}
	if isTiled && a.isDesktopPlatform() {
		hdr.DragWindow()
	} else if a.compactNavA.phoneWorkspace && a.useTouchUI(c) && isTiled && !isSingleInLayer && layer != nil && layer.Layout != nil {
		a.bindPhoneLeafHeaderSwipe(c, hdr, hc)
	}
	if fadeContent {
		hdr.Opacity(0.75)
	}
	hdr.Children(func() {
		phonePrimaryID := ""
		var tiledPaneIDs []string
		if isTiled && !isSingleInLayer && layer.Layout != nil {
			collectLeafBlockIDs(layer.Layout, &tiledPaneIDs)
			phonePrimaryID = a.phonePrimaryBlockID(win, layer)
		}
		inSlideInspector := a.viewport.SlideOverInspector && isTiled && len(tiledPaneIDs) > 1 && win.ZoomedBlockID == "" && phonePrimaryID != "" && blk.ID != phonePrimaryID
		if includesSidebarToggle {
			if a.compactNavA.phoneWorkspace && phonePrimaryID != "" && phonePrimaryID != blk.ID {
				a.renderPhonePaneBack(c, p, win, phonePrimaryID, blk.ID)
			} else if a.usesPhoneSessionRoot() {
				a.renderPhoneSessionListBack(c, p, blk.ID)
			} else {
				a.compactSidebarToggle(c, p, false)
			}
		} else if inSlideInspector && phonePrimaryID != "" {
			a.renderPhonePaneBack(c, p, win, phonePrimaryID, blk.ID)
		}
		proj, hasProj := a.agentPaneProject(blk)
		if !(isSideChatPane && len(blk.SideChatTabs) > 1) {
			if blk.Kind == blockKindAgentChat && (hasProj || blk.SessionID != "") && surf.HeaderHairline.A > 0 {
				ui.Box(c.Key("leaf-hdr-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(surf.HeaderHairline)
			} else if blk.Kind == blockKindTerminal && surf.HeaderHairline.A > 0 {
				ui.Box(c.Key("leaf-hdr-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(surf.HeaderHairline)
			} else if blk.Kind == blockKindExplorer || blk.Kind == blockKindGitChanges {
				ui.Box(c.Key("leaf-hdr-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(p.Border.Alpha(0.85))
			}
		}
		if isSideChatPane {
			tones := a.agentChatTones(t, p)
			showClose := isTiled || !isSingleInLayer
			showUnzoom := win.ZoomedBlockID == blk.ID && (leafW <= 0 || leafW >= 110)
			hdrArgs := companionui.HeaderArgs{
				Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
				BlockID: blk.ID, Session: companionSess, LeafW: leafW,
				HeaderActionTone: headerActionTone, ShowUnzoom: showUnzoom, ShowClose: showClose,
			}
			if companionSess.IsSubagent() {
				a.companion().RenderSubagentHeader(c, hdrArgs)
			} else {
				a.companion().RenderSideChatHeader(c, hdrArgs)
			}
			return
		}
		a.renderLeafHeaderTitleRow(c, hc, proj, hasProj)
		a.renderLeafHeaderRightChrome(c, hdr, hc, tiledPaneIDs, phonePrimaryID)
	})
}

func (a *app) bindPhoneLeafHeaderSwipe(c *ui.Context, hdr ui.Element, hc *leafHeaderCtx) {
	win, layer, blk := hc.win, hc.layer, hc.blk
	var hdrTiledIDs []string
	collectLeafBlockIDs(layer.Layout, &hdrTiledIDs)
	if len(hdrTiledIDs) > 1 {
		hdr.Draggable(&a.compactNavB.compactHeaderSwipeOffset, ui.DraggableOptions{
			Axis:   ui.Horizontal,
			Bounds: &ui.Rect{X: -96, W: 192},
			Snap: func(pt ui.Point) ui.Point {
				curIdx := max(0, slices.Index(hdrTiledIDs, blk.ID))
				if pt.X <= -kit.GestureHeaderSwipeStep {
					nextID := hdrTiledIDs[(curIdx+1)%len(hdrTiledIDs)]
					win.FocusedBlockID = nextID
					if win.ZoomedBlockID != "" && win.ZoomedBlockID != nextID {
						win.ZoomedBlockID = ""
					}
					a.recordWorkspaceNav()
					a.touchHapticSelection(c)
					c.Invalidate()
				} else if pt.X >= kit.GestureHeaderSwipeStep {
					prevID := hdrTiledIDs[(curIdx-1+len(hdrTiledIDs))%len(hdrTiledIDs)]
					win.FocusedBlockID = prevID
					if win.ZoomedBlockID != "" && win.ZoomedBlockID != prevID {
						win.ZoomedBlockID = ""
					}
					a.recordWorkspaceNav()
					a.touchHapticSelection(c)
					c.Invalidate()
				}
				return ui.Point{}
			},
			Animation: a.gestureDragAnim(c),
		})
		hdr.Translate(-hdr.DragOffset().X*0.85, 0)
	}
}

func (a *app) renderLeafHeaderTitleRow(c *ui.Context, hc *leafHeaderCtx, proj agentproto.Project, hasProj bool) {
	t, p, m, tx := hc.t, hc.p, hc.m, hc.tx
	blk := hc.blk
	leafW, creationW := hc.leafW, hc.creationW
	hdrIconColor, hdrTextColor := hc.hdrIconColor, hc.hdrTextColor
	isActivePane := hc.geo.isActivePane
	showHeaderActions, isCreationPane := hc.vis.showHeaderActions, hc.vis.isCreationPane
	creationPV, creationHdr := hc.creationPV, hc.creationHdr
	ui.Row(c.Key("leaf-hdr-title-" + blk.ID)).Grow(1).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Clip().Children(func() {
		if blk.Kind == blockKindTerminal {
			v := a.term.View(blk.ID)
			termIconColor := hdrIconColor
			if a.prefs.Interface.TabColor == "Always" || (a.prefs.Interface.TabColor == "When active" && isActivePane && c.WindowActive()) {
				termIconColor = p.Accent
			}
			ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
				kit.TerminalIcon.StandardView(c, termIconColor)
			})
			ui.Text(c, a.term.BlockTitle(tx, a.terminalBlockMeta(blk))).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			liveCwd := a.term.LiveCwd(blk.ID, a.terminalBlockCwd(blk))
			if cwdShort := pathfmt.ShortenHome(liveCwd); cwdShort != "" && (leafW <= 0 || leafW >= 240) {
				shownCwd := cwdShort
				if a.compactNavA.phoneWorkspace {
					if base := filepath.Base(liveCwd); base != "" && base != "." && base != "/" {
						shownCwd = base
					}
				}
				cwdBg := p.SurfaceSubtle
				if a.material == 0 {
					cwdBg = p.Text.Alpha(0.08)
				}
				ui.Box(c.Key("term-cwd-"+blk.ID)).Height(18).Padding(0, 6).Radius(5).Center().Shrink(0).
					Background(cwdBg).Children(func() {
					ui.Text(c, shownCwd).FontSize(10.5).TextColor(p.Muted).SingleLine().MaxWidth(150).Ellipsis("…")
				})
			}
			if v != nil && v.UnreadBell {
				ui.Box(c.Key("term-bell-dot-" + blk.ID)).Center().Shrink(0).Children(func() {
					kit.RenderPixelPendingBeacon(c, 8, t.Dark, p)
				})
			}
		} else if blk.Kind == blockKindAgentChat && hasProj {
			showBadge := leafW <= 0 || leafW >= 95
			showName := !(a.compactNavA.phoneWorkspace || (leafW > 0 && (leafW < 180 || (showHeaderActions && leafW < 280) || (isCreationPane && creationW > 0 && creationW < 460))))
			if showBadge || showName {
				crumbChildren := func() {
					if showBadge {
						badgeBg, badgeFg := kit.ProjectBadgeColors(t.Dark, p, proj.Name)
						badge := ui.Box(c.Key("hdr-proj-badge-"+blk.ID)).Size(20, 20).Radius(5).Center().Shrink(0).
							Background(badgeBg)
						if a.material == 0 {
							badge.Border(0.5, p.Border)
						}
						badge.Children(func() {
							ui.Text(c, kit.ProjectMonogram(proj.Name)).FontSize(10.5).FontWeight(700).TextColor(badgeFg).SingleLine()
						})
					}
					if showName {
						name := proj.Name
						if isCreationPane {
							// Creation Mode is the fixed leading crumb; keep it
							// whole and let the session title take the truncation.
							name = tx.CreationSessionTitle()
						}
						ui.Text(c, name).FontSize(m.FontSize).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
				}
				if isCreationPane {
					crumb := ui.ButtonBase(c.Key("hdr-mode-crumb-"+blk.ID)).Height(kit.WorkspaceControlSize(c, 22)).Padding(0, 4).Radius(6).Gap(5).
						AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(tx.CreationSessionTitle()).
						Tooltip(tx.CreationOpenWorkshop())
					if crumb.Pressed() {
						crumb.Background(p.Pressed)
					} else if kit.TouchHover(c, crumb) {
						crumb.Background(p.Hover)
					}
					kit.ApplyTouchPressScale(c, crumb, 0.96, a.agentMotionDisabled(c))
					crumb.Children(crumbChildren)
					crumb.OnClick(func() {
						a.touchHapticSelection(c)
						a.creation.OpenWorkshop()
					})
				} else {
					pv := a.agent.ensurePaneView(blk.ID)
					open := ui.Local(c.Root(), agentBottomSheetOpenKey{"hdr-project-sheet", &pv.projectPickerVal}, func() bool { return false })
					crumb := ui.ButtonBase(c.Key("hdr-proj-crumb-"+blk.ID)).
						Height(kit.WorkspaceControlSize(c, 22)).Padding(0, 4).Radius(6).Gap(5).
						AlignItems(ui.Center).Shrink(1).MinWidth(0).
						Role(ui.RolePopUpButton).
						Label(tx.AgentHeaderProjectCrumb(kit.ProjectDisplayName(tx, proj))).
						Tooltip(pathfmt.ShortenHome(proj.RootPath))
					if crumb.Pressed() {
						crumb.Background(p.Pressed)
					} else if *open || kit.TouchHover(c, crumb) {
						crumb.Background(p.Hover)
					}
					kit.ApplyTouchPressScale(c, crumb, 0.96, a.agentMotionDisabled(c))
					crumb.Children(crumbChildren)
					crumb.OnClick(func() {
						a.touchHapticSelection(c)
						*open = !*open
					})
					a.sidebarUI().RenderProjectPickerPopover(c, t, p, a.agentChatTones(t, p), tx, crumb, sidebarui.ProjectPickerProps{
						KeyID:         "hdr-proj-sheet-" + blk.ID,
						SheetTitle:    tx.PaletteSectionProjects(),
						Selected:      &pv.projectPickerVal,
						Open:          open,
						CurrentProjID: proj.ID,
						AttachFrom:    ui.AnchorBottomStart,
						AttachTo:      ui.AnchorTopStart,
					})
				}
				if showName {
					ui.Text(c, "/").FontSize(m.FontSize).TextColor(p.Tertiary).SingleLine().Shrink(0)
				}
			}
			sessTitle := tx.AgentUntitledSession()
			if blk.SessionID != "" {
				if sess, ok := a.agentFindSession(blk.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
					sessTitle = strings.TrimSpace(sess.Title)
				}
			}
			sessBtn := ui.ButtonBase(c.Key("hdr-sess-crumb-"+blk.ID)).Height(kit.WorkspaceControlSize(c, 22)).Padding(0, 4).Radius(6).Gap(4).
				AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(sessTitle)
			if sessBtn.Pressed() {
				sessBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, sessBtn) {
				sessBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, sessBtn, 0.96, a.agentMotionDisabled(c))
			sessBtn.Children(func() {
				ui.Text(c, sessTitle).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…")
			})
			sessBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.sidebarUI().OpenQuickPalette(false)
				c.Services().Invalidate()
			})
		} else if blk.Kind == blockKindExplorer {
			// The Explorer keeps exactly one title row: this pane
			// header, with the accent glyph and semibold root name
			// that its old in-content header used.
			kit.ExplorerIcon.StandardView(c, p.Accent).Shrink(0)
			explorerTitle := ui.Text(c, a.blockTitle(tx, blk)).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if root := a.explorer().ExplorerRoot(blk.ID); root != "" {
				explorerTitle.Tooltip(pathfmt.ShortenHome(root))
			}
		} else if blk.Kind == blockKindFilePreview || blk.Kind == blockKindGitChanges || blk.SessionID != "" {
			hdrIcon := a.blockIcon(blk)
			hdrIcon.StandardView(c, hdrIconColor).Shrink(0)
			ui.Text(c, a.blockTitle(tx, blk)).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		}
		if isCreationPane && creationHdr.ShowStatusPill && creationPV != nil {
			a.creation.RenderHeaderStatusPill(c, creationui.HeaderStatusPillArgs{
				Theme:       t,
				Palette:     p,
				Metrics:     m,
				Tx:          tx,
				BlockID:     blk.ID,
				PopoverOpen: &creationPV.reqDeck.creationPopoverOpen,
				Layout:      creationHdr,
			})
		}
		if blk.Kind == blockKindFilePreview {
			if snap, ok := a.explorer().PreviewSnapshot(blk.ID); ok && snap.TargetLine > 0 {
				lineTag := ":" + strconv.Itoa(snap.TargetLine)
				if snap.TargetEndLine > snap.TargetLine {
					lineTag += "-" + strconv.Itoa(snap.TargetEndLine)
				}
				ui.Text(c, lineTag).FontSize(m.CaptionFont).TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)
			}
		}
	})
}

func (a *app) renderLeafHeaderRightChrome(c *ui.Context, hdr ui.Element, hc *leafHeaderCtx, tiledPaneIDs []string, phonePrimaryID string) {
	t, p, m, tx := hc.t, hc.p, hc.m, hc.tx
	wl, win, blk := hc.wl, hc.win, hc.blk
	leafW, availW := hc.leafW, hc.availW
	headerActionTone := hc.headerActionTone
	isTiled, isSingleInLayer := hc.geo.isTiled, hc.geo.isSingleInLayer
	showHeaderActions, isCreationPane := hc.vis.showHeaderActions, hc.vis.isCreationPane
	isRegularAgentChat, wsPopoverOpen := hc.mode.isRegularAgentChat, hc.mode.wsPopoverOpen
	creationHdr := hc.creationHdr

	if isCreationPane {
		a.creation.RenderHeaderActions(c, t, p, m, tx, blk.ID, creationHdr)
	}
	if blk.Kind == blockKindAgentChat && isCreationPane && blk.SessionID != "" && !(showHeaderActions && leafW > 0 && leafW < 280) {
		if leafW <= 0 || leafW >= 320 {
			if sv := a.agent.sessions[blk.SessionID]; sv != nil && strings.TrimSpace(sv.turnDiff) != "" {
				diffLbl := tx.AgentHeaderDiffAction()
				diffBtn := ui.ButtonBase(c.Key("turn-diff-hdr-"+blk.ID)).
					Height(22).Padding(0, 9).Radius(11).Gap(4).
					AlignItems(ui.Center).Justify(ui.Center).Label(diffLbl).Shrink(0)
				kit.StylePillControl(c, diffBtn, p.Accent, false, a.agentMotionDisabled(c), false)
				diffBtn.Children(func() {
					kit.DiffIcon.StandardView(c, p.Accent).Shrink(0)
					ui.Text(c, diffLbl).FontSize(max(10.5, m.CaptionFont)).FontWeight(500).TextColor(p.Accent).SingleLine()
				})
				diffBtn.OnClick(func() {
					a.agentOpenTurnDiffPreview(blk.ID, blk.SessionID, tx)
				})
			}
		}
	}

	explorerChrome := false
	explorerRootPath := ""
	if blk.Kind == blockKindExplorer {
		explorerRootPath = a.explorer().ExplorerRoot(blk.ID)
		explorerChrome = a.explorer().ExplorerHeaderChromeVisible(blk.ID)
	}
	if !showHeaderActions && !explorerChrome && !wsPopoverOpen {
		return
	}
	actionGap := float32(6)
	if leafW > 0 && leafW < 280 {
		actionGap = 2
	}
	if isRegularAgentChat && !a.compactNavA.compactWorkspace {
		canClosePane := !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1)
		hdrPaneW := leafW
		if isTiled {
			if availW > 0 {
				hdrPaneW = availW
			} else {
				hdrPaneW = a.estimatedCanvasWidth(c)
			}
		}
		a.threadDetails().RenderHeaderActions(c, a.fillTDHeaderActionsArgs(wl, win, blk, threaddetails.HeaderActionsArgs{
			Theme: t, Palette: p, Tx: tx, HeaderActionTone: headerActionTone, ActionGap: actionGap, CanClosePane: canClosePane, LeafW: hdrPaneW,
		}))
		return
	}

	var overflow []paneOverflowAction
	addAction := func(color ui.Color, key string, icon kit.IconRef, label string, run func()) {
		if a.compactNavA.compactWorkspace {
			overflow = append(overflow, paneOverflowAction{label: label, run: run})
			return
		}
		kit.LeafAction(c, p, color, key, icon, label, run)
	}
	renderActions := func() {
		a.renderLeafPaneActionItems(c, hc, explorerChrome, explorerRootPath, &overflow, addAction)
	}
	if a.compactNavA.compactWorkspace {
		renderActions()
		a.renderCompactLeafInspectorPills(c, hc, tiledPaneIDs, phonePrimaryID)
		if len(overflow) > 0 {
			size := a.touchControlSize(c, 28)
			label := tx.LayoutPaneActions()
			btn := ui.ButtonBase(c.Key("pane-overflow-"+blk.ID)).Size(size, size).
				Center().Shrink(0).Radius(8).Label(label).Tooltip(label)
			if btn.Pressed() {
				btn.Background(p.Pressed)
			} else if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, btn, 0.92, a.agentMotionDisabled(c))
			btn.Children(func() { (kit.IconRef{Symbol: "ellipsis"}).StandardView(c, headerActionTone) })
			overflowItems := make([]phoneActionSheetItem, 0, len(overflow))
			for _, action := range overflow {
				act := action
				overflowItems = append(overflowItems, phoneActionSheetItem{
					label: act.label,
					run: func() {
						a.touchHapticSelection(c)
						act.run()
					},
				})
			}
			a.attachAdaptiveMenuButton(c, p, btn, "pane-overflow-sheet-"+blk.ID, label, overflowItems)
			if isRegularAgentChat {
				a.threadDetails().RenderPopoverSheet(c, t, p, tx, tdBlockRef(blk), btn)
			}
		} else if isRegularAgentChat {
			a.threadDetails().RenderPopoverSheet(c, t, p, tx, tdBlockRef(blk), hdr)
		}
	} else {
		ui.Row(c.Key("leaf-hdr-actions-" + blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(renderActions)
	}
}

func (a *app) appendCompactLeafOverflowActions(c *ui.Context, hc *leafHeaderCtx, overflowPtr *[]paneOverflowAction) {
	tx, wl, win, layer, blk := hc.tx, hc.wl, hc.win, hc.layer, hc.blk
	isTiled, isSingleInLayer := hc.geo.isTiled, hc.geo.isSingleInLayer
	isRegularAgentChat := hc.mode.isRegularAgentChat
	type paneAction = paneOverflowAction
	overflow := *overflowPtr
	if a.compactNavA.phoneWorkspace && isTiled && !isSingleInLayer && layer.Layout != nil {
		var paneIDs []string
		collectLeafBlockIDs(layer.Layout, &paneIDs)
		for _, pid := range paneIDs {
			targetID := pid
			targetBlk := wl.Blocks[targetID]
			if targetBlk == nil {
				continue
			}
			lbl := a.blockTitle(tx, targetBlk)
			if targetID == blk.ID {
				lbl = "✓ " + lbl
			}
			overflow = append(overflow, paneAction{
				label: lbl,
				run: func() {
					win.FocusedBlockID = targetID
					if win.ZoomedBlockID != "" && win.ZoomedBlockID != targetID {
						win.ZoomedBlockID = ""
					}
					a.recordWorkspaceNav()
					c.Services().Invalidate()
				},
			})
		}
	}
	if a.compactNavA.compactWorkspace {
		if isRegularAgentChat {
			if a.remoteDesktop().CanQuickOpen(blk.ID) {
				overflow = append(overflow, paneAction{
					label: a.remoteDesktop().TooltipForBlock(tx, blk.ID),
					run:   func() { a.remoteDesktop().OpenForBlock(blk.ID) },
				})
			}
			if blk.SessionID != "" {
				overflow = append(overflow, paneAction{
					label: tx.WorkspaceForceRefreshTooltip(),
					run:   func() { a.agentForceRefreshSession(blk.SessionID) },
				})
			}
			overflow = append(overflow,
				paneAction{
					label: tx.WorkspaceMenuTooltip(),
					run:   func() { a.threadDetails().OpenWorkspacePopover(c, blk.ID, "") },
				},
				paneAction{
					label: tx.WorkspaceToggleTerminalTooltip(),
					run:   func() { a.toggleWorkspaceTerminalSplit(blk.ID) },
				},
				paneAction{
					label: tx.WorkspaceToggleChangesTooltip(),
					run:   func() { a.toggleWorkspaceRightPanel(blk.ID) },
				},
			)
		}
		overflow = append(overflow, paneAction{
			label: tx.PaletteTitle(),
			run:   func() { a.sidebarUI().OpenQuickPalette(false) },
		})
	}

	*overflowPtr = overflow
}

func (a *app) renderLeafPaneActionItems(
	c *ui.Context,
	hc *leafHeaderCtx,
	explorerChrome bool,
	explorerRootPath string,
	overflowPtr *[]paneOverflowAction,
	addAction func(ui.Color, string, kit.IconRef, string, func()),
) {
	p, tx, wl, win, blk := hc.p, hc.tx, hc.wl, hc.win, hc.blk
	leafW, headerActionTone := hc.leafW, hc.headerActionTone
	isTiled, isSingleInLayer := hc.geo.isTiled, hc.geo.isSingleInLayer
	showHeaderActions := hc.vis.showHeaderActions
	a.appendCompactLeafOverflowActions(c, hc, overflowPtr)
	if explorerChrome {
		// These used to sit in a second header row inside
		// the Explorer content. Keep them in the single
		// pane header, left of the pane chrome.
		addAction(p.Muted, "explorer-hidden-"+blk.ID, func() kit.IconRef {
			if blk.ExplorerShowHidden {
				return kit.EyeSlashIcon
			}
			return kit.EyeIcon
		}(), func() string {
			if blk.ExplorerShowHidden {
				return tx.ExplorerHideHidden()
			}
			return tx.ExplorerShowHidden()
		}(), func() {
			blk.ExplorerShowHidden = !blk.ExplorerShowHidden
			c.Services().Invalidate()
		})
		addAction(p.Muted, "explorer-refresh-"+blk.ID, kit.RefreshIcon, tx.ExplorerRefresh(), func() {
			a.explorer().RefreshExplorerPane(blk.ID)
		})
		if a.canOpenInLocalHostShell(a.explorer().ExplorerServerID(blk.ID)) {
			addAction(p.Muted, "explorer-reveal-"+blk.ID, kit.FolderIcon, tx.ExplorerRevealRoot(), func() {
				if a.winLifecycle.runtimeReady {
					go func(pth string) { mygo.Shell.ShowItemInFolder(pth) }(explorerRootPath)
				}
			})
		}
	}
	if blk.Kind == blockKindGitChanges && showHeaderActions {
		addAction(headerActionTone, "changes-refresh-"+blk.ID, kit.RefreshIcon, tx.ExplorerRefresh(), func() {
			a.gitPanel().RefreshPane(blk.ID, true)
		})
		wrapTone := headerActionTone
		if gp := a.gitPanel().Pane(blk.ID); gp != nil && gp.SoftWrap {
			wrapTone = p.Accent
		}
		addAction(wrapTone, "changes-wrap-"+blk.ID, kit.WrapLinesIcon, tx.FilePreviewToggleWrap(), func() {
			gp := a.gitPanel().EnsurePane(blk.ID)
			gp.SoftWrap = !gp.SoftWrap
			c.Services().Invalidate()
		})
		zoomLabel := tx.LayoutZoom()
		zoomGlyph := kit.ZoomIcon
		if win.ZoomedBlockID == blk.ID {
			zoomLabel = tx.LayoutUnzoom()
			zoomGlyph = kit.UnzoomIcon
		}
		if (!isSingleInLayer || win.ZoomedBlockID == blk.ID) && (leafW <= 0 || leafW >= 110) {
			addAction(headerActionTone, "zoom-"+blk.ID, zoomGlyph, zoomLabel, func() {
				wl.toggleZoom(blk.ID)
			})
		}
		if !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1) {
			addAction(headerActionTone, "close-"+blk.ID, kit.CloseIcon, tx.LayoutClosePane(), func() {
				wl.closeBlock(blk.ID)
				a.syncAgentAttachments()
				a.recordWorkspaceNav()
			})
		}
		return
	}
	if !showHeaderActions {
		return
	}
	// The Explorer header also carries the Explorer's own
	// chrome (hidden toggle, refresh, reveal). Pane chrome
	// joins it only when the title still has room.
	explorerRoom := func(minWidth float32) bool {
		return blk.Kind != blockKindExplorer || leafW <= 0 || leafW >= minWidth
	}
	splitKind := blockKindAgentChat
	if blk.Kind == blockKindExplorer {
		splitKind = blockKindExplorer
	}
	if blk.Kind == blockKindTerminal {
		splitKind = blockKindTerminal
		if leafW <= 0 || leafW >= 200 {
			addAction(headerActionTone, "term-find-"+blk.ID, kit.SearchIcon, tx.TerminalActionFind(), func() {
				a.term.OpenFind(blk.ID)
			})
			addAction(headerActionTone, "term-clear-"+blk.ID, terminalui.ClearIcon, tx.TerminalActionClear(), func() {
				a.term.ClearBlock(blk.ID, blk.TerminalID)
			})
		}
	}
	showSplits := ((isSingleInLayer && (leafW <= 0 || leafW >= 140)) || (!isSingleInLayer && (leafW <= 0 || leafW >= 240))) && explorerRoom(430)
	if showSplits {
		a.renderLeafSplitActions(hc, splitKind, addAction)
	}
	if isTiled && (leafW <= 0 || leafW >= 280) && explorerRoom(470) {
		addAction(headerActionTone, "float-"+blk.ID, kit.LayerFloating, tx.LayoutAddFloat(), func() {
			a.floatBlockToNewLayer(wl, blk)
		})
	}
	if !isSingleInLayer && (leafW <= 0 || leafW >= 155) && explorerRoom(360) {
		addAction(headerActionTone, "swap-"+blk.ID, kit.SwapIcon, tx.LayoutSwapNext(), func() {
			wl.swapWithNext(blk.ID)
		})
	}
	zoomLabel := tx.LayoutZoom()
	zoomGlyph := kit.ZoomIcon
	if win.ZoomedBlockID == blk.ID {
		zoomLabel = tx.LayoutUnzoom()
		zoomGlyph = kit.UnzoomIcon
	}
	if (!isSingleInLayer || win.ZoomedBlockID == blk.ID) && (leafW <= 0 || leafW >= 110) {
		addAction(headerActionTone, "zoom-"+blk.ID, zoomGlyph, zoomLabel, func() {
			wl.toggleZoom(blk.ID)
		})
	}
	if !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1) {
		addAction(headerActionTone, "close-"+blk.ID, kit.CloseIcon, tx.LayoutClosePane(), func() {
			if blk.Kind == blockKindSwarmBoard {
				a.closeSwarmBoardBlock(blk)
			} else if blk.Kind == blockKindOrchestrator {
				a.closeOrchestratorPaneBlock(blk)
			} else if blk.Kind == blockKindWireInspector {
				a.closeWireInspectorBlock(blk)
			}
			wl.closeBlock(blk.ID)
			a.syncAgentAttachments()
			a.recordWorkspaceNav()
		})
	}
}

func (a *app) renderLeafSplitActions(
	hc *leafHeaderCtx,
	splitKind string,
	addAction func(ui.Color, string, kit.IconRef, string, func()),
) {
	tx, wl, layer, blk := hc.tx, hc.wl, hc.layer, hc.blk
	leafW, headerActionTone := hc.leafW, hc.headerActionTone
	isCreationPane, isSideChatPane := hc.vis.isCreationPane, hc.vis.isSideChatPane
	peerSplitPct := float32(50)
	if a.prefs.Interface.GoldenSplits {
		peerSplitPct = kit.GoldenSplitPct
	}
	addAction(headerActionTone, "split-h-"+blk.ID, kit.SplitHorizontal, tx.LayoutSplitH(), func() {
		newID := wl.splitBlockWithPercent(blk.ID, "horizontal", splitKind, peerSplitPct)
		if newID != "" && splitKind == blockKindTerminal {
			a.initTerminalBlockDefaults(wl.Blocks[newID], blk)
			a.term.MarkPendingFocus(newID, false)
		}
		if newID != "" && splitKind == blockKindExplorer {
			a.explorer().InitExplorerSplit(wl.Blocks[newID].ID, blk.ID)
		}
		if a.prefs.Interface.AutoBalance && !a.prefs.Interface.GoldenSplits {
			balanceSplitTree(layer.Layout)
		}
		a.recordWorkspaceNav()
	})
	addAction(headerActionTone, "split-v-"+blk.ID, kit.SplitVertical, tx.LayoutSplitV(), func() {
		newID := wl.splitBlockWithPercent(blk.ID, "vertical", splitKind, peerSplitPct)
		if newID != "" && splitKind == blockKindTerminal {
			a.initTerminalBlockDefaults(wl.Blocks[newID], blk)
			a.term.MarkPendingFocus(newID, false)
		}
		if newID != "" && splitKind == blockKindExplorer {
			a.explorer().InitExplorerSplit(wl.Blocks[newID].ID, blk.ID)
		}
		if a.prefs.Interface.AutoBalance && !a.prefs.Interface.GoldenSplits {
			balanceSplitTree(layer.Layout)
		}
		a.recordWorkspaceNav()
	})
	if blk.Kind != blockKindTerminal && (leafW <= 0 || leafW >= 200) {
		addAction(headerActionTone, "split-term-"+blk.ID, kit.TerminalIcon, tx.LayoutSplitTerminal(), func() {
			newID := wl.splitBlockWithPercent(blk.ID, "horizontal", blockKindTerminal, kit.GoldenSplitPct)
			if newID != "" {
				a.initTerminalBlockDefaults(wl.Blocks[newID], blk)
				a.term.MarkPendingFocus(newID, false)
			}
			a.recordWorkspaceNav()
		})
	}
	if blk.Kind != blockKindExplorer && (leafW <= 0 || leafW >= 200) {
		addAction(headerActionTone, "split-explorer-"+blk.ID, kit.ExplorerIcon, tx.LayoutSplitExplorer(), func() {
			a.explorer().OpenExplorerInWorkspace(blk.ID, "")
		})
	}
	if blk.Kind == blockKindAgentChat && !isSideChatPane && !isCreationPane && blk.SessionID != "" && (leafW <= 0 || leafW >= 240) {
		sideChatTip := tx.AgentSideChatNew()
		if reason := a.companion().SideChatDisabledReason(tx, blk.ID); reason != "" {
			sideChatTip = reason
		}
		addAction(headerActionTone, "split-sidechat-"+blk.ID, agentSideChatIcon, sideChatTip, func() {
			a.companion().StartSideChat(blk.ID, "")
		})
		if sv := a.agent.sessions[blk.SessionID]; sv != nil && sv.schedUI.swarmBoard != nil {
			addAction(headerActionTone, "open-swarm-board-"+blk.ID, kit.AgentCollabIcon, tx.SwarmBoardOpenTooltip(), func() {
				a.ensureSwarmBoardSplitOpen(blk.ID, blk.SessionID)
			})
		}
	}
}

func (a *app) renderCompactLeafInspectorPills(c *ui.Context, hc *leafHeaderCtx, tiledPaneIDs []string, phonePrimaryID string) {
	p, tx, win, blk := hc.p, hc.tx, hc.win, hc.blk
	hdrHeight, headerActionTone := hc.hdrHeight, hc.headerActionTone
	isTiled := hc.geo.isTiled
	isRegularAgentChat := hc.mode.isRegularAgentChat
	if a.compactNavA.phoneWorkspace && isTiled && len(tiledPaneIDs) > 1 && blk.ID == phonePrimaryID {
		var firstSecondary string
		for _, pid := range tiledPaneIDs {
			if pid != phonePrimaryID {
				firstSecondary = pid
				break
			}
		}
		if firstSecondary != "" {
			pillH := min(float32(36), max(float32(28), hdrHeight-8))
			if a.useTouchUI(c) {
				pillH = min(float32(40), max(float32(36), hdrHeight-6))
			}
			pillLabel := tx.AgentInspectorCountLabel(len(tiledPaneIDs) - 1)
			pill := ui.ButtonBase(c.Key("pane-switch-"+firstSecondary)).
				Height(pillH).Padding(0, 11).Radius(pillH/2).Center().Shrink(0).
				Background(p.SurfaceSubtle).Border(0.5, p.Border).
				Label(pillLabel)
			fg := p.Text
			if pill.Pressed() {
				pill.Background(p.Pressed)
			} else if kit.TouchHover(c, pill) {
				pill.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, pill, 0.94, a.agentMotionDisabled(c))
			pill.Children(func() {
				ui.Text(c, pillLabel).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			})
			targetID := firstSecondary
			pill.OnClick(func() {
				a.touchHapticSelection(c)
				win.FocusedBlockID = targetID
				if win.ZoomedBlockID != "" && win.ZoomedBlockID != targetID {
					win.ZoomedBlockID = ""
				}
				a.recordWorkspaceNav()
				c.Services().Invalidate()
			})
		}
	}
	if a.viewport.SlideOverInspector && isTiled && len(tiledPaneIDs) > 1 && win.ZoomedBlockID == "" && blk.ID == phonePrimaryID {
		inspOpen := a.isSlideOverInspectorOpen(win)
		inspH := min(float32(36), max(float32(28), hdrHeight-8))
		if a.useTouchUI(c) {
			inspH = min(float32(40), max(float32(36), hdrHeight-6))
		}
		inspLabel := tx.AgentInspectorCountLabel(len(tiledPaneIDs) - 1)
		inspBtn := ui.ButtonBase(c.Key("inspector-toggle-"+win.ID)).
			Height(inspH).Padding(0, 10).Radius(8).Center().Shrink(0).
			Label(inspLabel).Tooltip(tx.AgentInspectorOpenLabel())
		fg := p.Muted
		if inspOpen {
			inspBtn.Background(p.SelectedInactive).Border(0.5, p.Border)
			fg = p.Text
		} else if inspBtn.Pressed() {
			inspBtn.Background(p.Pressed)
			fg = p.Text
		} else if kit.TouchHover(c, inspBtn) {
			inspBtn.Background(p.Hover)
			fg = p.Text
		}
		kit.ApplyTouchPressScale(c, inspBtn, 0.94, a.agentMotionDisabled(c))
		inspBtn.Children(func() {
			ui.Text(c, inspLabel).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
		})
		inspBtn.OnClick(func() {
			a.touchHapticSelection(c)
			a.setSlideOverInspectorOpen(win, !a.isSlideOverInspectorOpen(win))
			c.Services().Invalidate()
		})
	}
	if isRegularAgentChat && !a.isDesktopPlatform() && a.remoteDesktop().CanQuickOpen(blk.ID) {
		size := a.touchControlSize(c, 28)
		desktopTip := a.remoteDesktop().TooltipForBlock(tx, blk.ID)
		desktopActive := a.remoteDesktop().IsActiveForBlock(blk.ID)
		dBtn := ui.ButtonBase(c.Key("pane-desktop-"+blk.ID)).Size(size, size).
			Center().Shrink(0).Radius(8).Label(desktopTip).Tooltip(desktopTip).
			AccessSelected(desktopActive)
		dTone := headerActionTone
		if desktopActive {
			dBtn.Background(p.AccentContainer)
			dTone = p.AccentOnContainer
		} else if dBtn.Pressed() {
			dBtn.Background(p.Pressed)
			dTone = p.Text
		} else if kit.TouchHover(c, dBtn) {
			dBtn.Background(p.Hover)
			dTone = p.Text
		}
		kit.ApplyTouchPressScale(c, dBtn, 0.92, a.agentMotionDisabled(c))
		dBtn.Children(func() { kit.WSRemoteDesktopIcon.StandardView(c, dTone) })
		dBtn.OnClick(func() {
			kit.PlayTouchHapticLight(c)
			a.remoteDesktop().OpenForBlock(blk.ID)
		})
	}
}
