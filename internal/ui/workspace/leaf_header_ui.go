package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"slices"
	"strings"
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
	showHeaderActions bool
	isCreationPane    bool
	isSideChatPane    bool
}

type leafHeaderModeFlags struct {
	includesSidebarToggle bool
	isRegularAgentChat    bool
	isDockedWBChat        bool
	wsPopoverOpen         bool
}

type leafHeaderCtx struct {
	t                  *ui.Theme
	p                  kit.Palette
	m                  kit.UIMetrics
	tx                 locales.Messages
	wl                 *kit.WorkspaceLayout
	win                *kit.WorkspaceWindow
	layer              *kit.WindowLayer
	blk                *kit.UIBlock
	companionSess      agentproto.Session
	creationHdr        any
	creationStatusPill bool
	hdrIconColor       ui.Color
	hdrTextColor       ui.Color
	headerActionTone   ui.Color
	h                  float32
	shown              float32
	availW             float32
	leafW              float32
	creationW          float32
	hdrHeight          float32
	geo                leafHeaderGeoFlags
	vis                leafHeaderVisFlags
	mode               leafHeaderModeFlags
}

type paneOverflowAction struct {
	label string
	run   func()
}

func (w *Controller) RenderLeafHeaderArea(c *ui.Context, hc *leafHeaderCtx) {
	if hc == nil || hc.blk == nil || hc.blk.Kind == kit.BlockKindRightPanel {
		return
	}
	if w.UsesPhoneSessionRoot() && !w.NavA.PhoneOnSessionList && hc.geo.isTiled && !hc.vis.isCreationPane && !hc.vis.isSideChatPane {
		return
	}
	t, p, m, tx := hc.t, hc.p, hc.m, hc.tx
	wl, win, layer, blk := hc.wl, hc.win, hc.layer, hc.blk
	isTiled, isTopLeft, isTopRight := hc.geo.isTiled, hc.geo.isTopLeft, hc.geo.isTopRight
	isTopRow, isSingleInLayer, isActivePane := hc.geo.isTopRow, hc.geo.isSingleInLayer, hc.geo.isActivePane
	fadeContent := hc.vis.fadeContent
	showHeaderActions, isCreationPane, isSideChatPane := hc.vis.showHeaderActions, hc.vis.isCreationPane, hc.vis.isSideChatPane
	companionSess := hc.companionSess
	h, shown, availW, leafW := hc.h, hc.shown, hc.availW, hc.leafW

	includesSidebarToggle := blk.ID == w.NavA.CompactTogglePane
	bar := c.TitleBar()
	controlInset := float32(116)
	if !w.IsDesktopPlatform() {
		controlInset = w.TouchControlSize(c, 28) + 8
	} else if w.host.FullScreen() {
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
		if w.IsDesktopPlatform() && bar.Left > 0 {
			left = float32(bar.Left) + 8
		}
	}
	right := float32(7)
	if leafW > 0 && leafW < 180 {
		left = min(left, 8)
		right = 5
	}
	if isTiled && isTopRow && isTopRight && w.IsDesktopPlatform() && bar.Right > 0 {
		right = max(right, float32(bar.Right)+8)
	}
	hdrHeight := m.PaneHeaderHeight
	if isTiled && isTopRow {
		hdrHeight = max(h, m.PaneHeaderHeight)
	}
	creationW := leafW
	if isTiled && availW > 0 && win.CanvasHandle.Bounds(c).W > 0 {
		creationW = availW
	}
	if isCreationPane {
		hc.creationHdr, hc.creationStatusPill = w.host.CreationHeaderState(creationW, showHeaderActions, isSingleInLayer)
	}
	isDockedWBChat := kit.IsWorkbenchDockedChatBlock(blk)
	isRegularAgentChat := blk.Kind == kit.BlockKindAgentChat && !isSideChatPane && !isCreationPane && !isDockedWBChat
	wsPopoverOpen := false
	if isRegularAgentChat {
		if _, wsOpen, _, _, _ := w.host.ChatPaneUIState(blk.ID); wsOpen {
			wsPopoverOpen = true
		}
		if w.host.InterfacePrefs().ThreadDetailsOpen || w.FindOwnedRightPanelBlock(win, blk) != nil {
			wsPopoverOpen = true
		}
	}
	hc.creationW = creationW
	hc.hdrHeight = hdrHeight
	hc.mode = leafHeaderModeFlags{
		includesSidebarToggle: includesSidebarToggle,
		isRegularAgentChat:    isRegularAgentChat,
		isDockedWBChat:        isDockedWBChat,
		wsPopoverOpen:         wsPopoverOpen,
	}

	hdrIconColor := p.Muted
	hdrTextColor := p.Text
	headerActionTone := p.Muted
	if w.host.Material() == 0 {
		hdrIconColor = p.Text
		hdrTextColor = p.Text
		headerActionTone = p.Text.Alpha(kit.ChromeFaintAlpha)
	}
	if !isSingleInLayer {
		if isActivePane {
			if w.host.Material() != 0 {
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

	w.ReconcilePaneProjectPicker(blk)
	surf := w.host.AgentSurfaces(t, p)
	hdr := ui.Row(c.Key("leaf-hdr-"+blk.ID)).Height(hdrHeight).Shrink(0).Padding(0, right, 0, left).Gap(6).AlignItems(ui.Center).Clip()
	if isRegularAgentChat {
		w.AttachAgentHeaderContextMenu(c, hdr, AgentHeaderContextMenuArgs{Pal: p, Tx: tx, Layout: wl, Win: win, Layer: layer, Blk: blk, IsTiled: isTiled, IsSingleInLayer: isSingleInLayer})
	}
	if isTiled && w.IsDesktopPlatform() {
		hdr.DragWindow()
	} else if w.NavA.PhoneWorkspace && w.UseTouchUI(c) && isTiled && !isSingleInLayer && layer != nil && layer.Layout != nil {
		w.bindPhoneLeafHeaderSwipe(c, hdr, hc)
	}
	if fadeContent {
		hdr.Opacity(0.75)
	}
	hdr.Children(func() {
		phonePrimaryID := ""
		var tiledPaneIDs []string
		if isTiled && !isSingleInLayer && layer.Layout != nil {
			kit.CollectLeafBlockIDs(layer.Layout, &tiledPaneIDs)
			phonePrimaryID = w.PhonePrimaryBlockID(win, layer)
		}
		inSlideInspector := w.host.Viewport().SlideOverInspector && isTiled && len(tiledPaneIDs) > 1 && win.ZoomedBlockID == "" && phonePrimaryID != "" && blk.ID != phonePrimaryID
		if includesSidebarToggle {
			if w.NavA.PhoneWorkspace && phonePrimaryID != "" && phonePrimaryID != blk.ID {
				w.renderPhonePaneBack(c, p, win, phonePrimaryID, blk.ID)
			} else if w.UsesPhoneSessionRoot() {
				w.renderPhoneSessionListBack(c, p, blk.ID)
			} else {
				w.CompactSidebarToggle(c, p, false)
			}
		} else if inSlideInspector && phonePrimaryID != "" {
			w.renderPhonePaneBack(c, p, win, phonePrimaryID, blk.ID)
		}
		proj, hasProj := w.host.PaneProject(blk)
		if !(isSideChatPane && len(blk.SideChatTabs) > 1) {
			if blk.Kind == kit.BlockKindAgentChat && (hasProj || blk.SessionID != "") && surf.HeaderHairline.A > 0 {
				ui.Box(c.Key("leaf-hdr-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(surf.HeaderHairline)
			} else if blk.Kind == kit.BlockKindTerminal && surf.HeaderHairline.A > 0 {
				ui.Box(c.Key("leaf-hdr-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(surf.HeaderHairline)
			} else if blk.Kind == kit.BlockKindGitChanges {
				ui.Box(c.Key("leaf-hdr-hairline-" + blk.ID)).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).Background(p.Border.Alpha(0.85))
			}
		}
		if isSideChatPane {
			showClose := isTiled || !isSingleInLayer
			showUnzoom := win.ZoomedBlockID == blk.ID && (leafW <= 0 || leafW >= 110)
			w.host.RenderSideChatHeader(c, SideChatHeaderOpts{
				Theme: t, Pal: p, Tx: tx, Blk: blk, Sess: companionSess,
				LeafW: leafW, ActionTone: headerActionTone, ShowUnzoom: showUnzoom, ShowClose: showClose,
			})
			return
		}
		w.renderLeafHeaderTitleRow(c, hc, proj, hasProj)
		w.renderLeafHeaderRightChrome(c, hdr, hc, tiledPaneIDs, phonePrimaryID)
	})
}

func (w *Controller) bindPhoneLeafHeaderSwipe(c *ui.Context, hdr ui.Element, hc *leafHeaderCtx) {
	win, layer, blk := hc.win, hc.layer, hc.blk
	var hdrTiledIDs []string
	kit.CollectLeafBlockIDs(layer.Layout, &hdrTiledIDs)
	if len(hdrTiledIDs) > 1 {
		hdr.Draggable(&w.NavB.CompactHeaderSwipeOffset, ui.DraggableOptions{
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
					w.host.RecordWorkspaceNav()
					w.TouchHapticSelection(c)
					c.Invalidate()
				} else if pt.X >= kit.GestureHeaderSwipeStep {
					prevID := hdrTiledIDs[(curIdx-1+len(hdrTiledIDs))%len(hdrTiledIDs)]
					win.FocusedBlockID = prevID
					if win.ZoomedBlockID != "" && win.ZoomedBlockID != prevID {
						win.ZoomedBlockID = ""
					}
					w.host.RecordWorkspaceNav()
					w.TouchHapticSelection(c)
					c.Invalidate()
				}
				return ui.Point{}
			},
			Animation: w.GestureDragAnim(c),
		})
		hdr.Translate(-hdr.DragOffset().X*0.85, 0)
	}
}

func (w *Controller) renderLeafHeaderTitleRow(c *ui.Context, hc *leafHeaderCtx, proj agentproto.Project, hasProj bool) {
	t, p, m, tx := hc.t, hc.p, hc.m, hc.tx
	blk := hc.blk
	leafW, creationW := hc.leafW, hc.creationW
	hdrIconColor, hdrTextColor := hc.hdrIconColor, hc.hdrTextColor
	showHeaderActions, isCreationPane := hc.vis.showHeaderActions, hc.vis.isCreationPane
	ui.Row(c.Key("leaf-hdr-title-" + blk.ID)).Grow(1).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Clip().Children(func() {
		if blk.Kind == kit.BlockKindTerminal {
			unreadBell := w.host.TerminalHasUnreadBell(blk.ID)
			ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
				kit.TerminalIcon.StandardView(c, hdrIconColor)
			})
			termTitle := w.host.TerminalBlockTitle(tx, blk)
			ui.Text(c, termTitle).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			liveCwd := w.host.TerminalLiveCwd(blk)
			if cwdShort := pathfmt.ShortenHome(liveCwd); cwdShort != "" && !pathfmt.TitleShowsCwd(termTitle, liveCwd) && (leafW <= 0 || leafW >= 240) {
				shownCwd := cwdShort
				if w.NavA.PhoneWorkspace {
					if base := filepath.Base(liveCwd); base != "" && base != "." && base != "/" {
						shownCwd = base
					}
				}
				cwdBg := p.SurfaceSubtle
				if w.host.Material() == 0 {
					cwdBg = p.Text.Alpha(0.08)
				}
				ui.Box(c.Key("term-cwd-"+blk.ID)).Height(18).Padding(0, 6).Radius(5).Center().Shrink(0).
					Background(cwdBg).Children(func() {
					ui.Text(c, shownCwd).FontSize(10.5).TextColor(p.Muted).SingleLine().MaxWidth(150).Ellipsis("…")
				})
			}
			if unreadBell {
				ui.Box(c.Key("term-bell-dot-" + blk.ID)).Center().Shrink(0).Children(func() {
					kit.RenderPixelPendingBeacon(c, 8, t.Dark, p)
				})
			}
		} else if hc.mode.isDockedWBChat {
			w.renderDockedWorkbenchChatHeaderTitle(c, hc, proj, hasProj)
		} else if bot, isBot := w.botHeaderInfo(blk); isBot {
			w.renderBotChatHeaderTitle(c, hc, bot)
		} else if blk.Kind == kit.BlockKindAgentChat && hasProj {
			showBadge := leafW <= 0 || leafW >= 95
			showName := !(w.NavA.PhoneWorkspace || (leafW > 0 && (leafW < 180 || (showHeaderActions && leafW < 280) || (isCreationPane && creationW > 0 && creationW < 460))))
			if showBadge || showName {
				// The project crumb keeps a readable minimum so a long
				// session title truncates first instead of reducing the
				// project to a single letter.
				crumbNameMinW := float32(0)
				if showName && !isCreationPane {
					nameW, _ := c.MeasureText(0, ui.Span{Text: proj.Name, Size: m.FontSize})
					crumbNameMinW = min(nameW+1, 84)
				}
				crumbMinW := float32(8)
				if showBadge {
					crumbMinW += 20
					if crumbNameMinW > 0 {
						crumbMinW += 5
					}
				}
				crumbMinW += crumbNameMinW
				crumbChildren := func() {
					if showBadge {
						badgeBg, badgeFg := kit.ProjectBadgeColors(t.Dark, p, proj.Name)
						badge := ui.Box(c.Key("hdr-proj-badge-"+blk.ID)).Size(20, 20).Radius(5).Center().Shrink(0).
							Background(badgeBg)
						if w.host.Material() == 0 {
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
						ui.Text(c, name).FontSize(m.FontSize).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(crumbNameMinW)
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
					kit.ApplyTouchPressScale(c, crumb, 0.96, kit.MotionDisabled(w.host.Motion(), c))
					crumb.Children(crumbChildren)
					crumb.OnClick(func() {
						w.TouchHapticSelection(c)
						w.host.OpenCreationWorkshop()
					})
				} else {
					open := ui.Local(c.Root(), kit.PhoneActionSheetOpenKey{Key: "hdr-project-sheet-" + blk.ID}, func() bool { return false })
					crumb := ui.ButtonBase(c.Key("hdr-proj-crumb-"+blk.ID)).
						Height(kit.WorkspaceControlSize(c, 22)).Padding(0, 4).Radius(6).Gap(5).
						AlignItems(ui.Center).Shrink(1).MinWidth(crumbMinW).
						Role(ui.RolePopUpButton).
						Label(tx.AgentHeaderProjectCrumb(kit.ProjectDisplayName(tx, proj))).
						Tooltip(pathfmt.ShortenHome(proj.RootPath))
					if crumb.Pressed() {
						crumb.Background(p.Pressed)
					} else if *open || kit.TouchHover(c, crumb) {
						crumb.Background(p.Hover)
					}
					kit.ApplyTouchPressScale(c, crumb, 0.96, kit.MotionDisabled(w.host.Motion(), c))
					crumb.Children(crumbChildren)
					crumb.OnClick(func() {
						w.TouchHapticSelection(c)
						*open = !*open
					})
					w.host.RenderProjectPickerPopover(c, crumb, ProjectPickerPopoverOpts{
						Theme: t, Pal: p, Tones: w.host.AgentChatTones(t, p), Tx: tx,
						BlockID: blk.ID, CurrentProjID: proj.ID, Open: open,
					})
				}
				if showName {
					ui.Text(c, "/").FontSize(m.FontSize).TextColor(p.Tertiary).SingleLine().Shrink(0)
				}
			}
			sessTitle := tx.AgentUntitledSession()
			agentTitle := false
			if blk.SessionID != "" {
				if sess, ok := w.host.FindSession(blk.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
					sessTitle = citation.PromptDisplayText(sess.Title)
					agentTitle = true
				}
			}
			sessBtn := ui.ButtonBase(c.Key("hdr-sess-crumb-"+blk.ID)).Height(kit.WorkspaceControlSize(c, 22)).Padding(0, 4).Radius(6).Gap(4).
				AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(cleanAgentLabel(sessTitle))
			if sessBtn.Pressed() {
				sessBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, sessBtn) {
				sessBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, sessBtn, 0.96, kit.MotionDisabled(w.host.Motion(), c))
			sessBtn.Children(func() {
				if agentTitle {
					if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: blk.ID, Source: sessTitle, Title: true,
						FontSize: m.FontSize, FontWeight: 500, MaxLines: 1,
						Tone: hdrTextColor, ToneOverride: true,
					}); ok {
						md.Shrink(1).MinWidth(0)
					} else {
						ui.Text(c, cleanAgentLabel(sessTitle)).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…")
					}
				} else {
					ui.Text(c, sessTitle).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…")
				}
			})
			sessBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.OpenQuickPalette(false)
				c.Services().Invalidate()
			})
			w.renderHeaderSessionDevices(c, hc)
		} else if blk.Kind == kit.BlockKindGitChanges || blk.SessionID != "" {
			hdrIcon := w.BlockIcon(blk)
			hdrIcon.StandardView(c, hdrIconColor).Shrink(0)
			ui.Text(c, w.BlockTitle(tx, blk)).FontSize(m.FontSize).FontWeight(500).TextColor(hdrTextColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		}
		if isCreationPane && hc.creationStatusPill {
			if _, _, _, _, popOpen := w.host.ChatPaneUIState(blk.ID); popOpen != nil {
				w.host.RenderCreationHeaderStatusPill(c, CreationHeaderStatusPillOpts{
					Theme: t, Pal: p, Met: m, Tx: tx, BlockID: blk.ID, PopoverOpen: popOpen, Layout: hc.creationHdr,
				})
			}
		}
	})
}

func (w *Controller) botHeaderInfo(blk *kit.UIBlock) (BotHeaderInfo, bool) {
	if blk == nil || blk.Kind != kit.BlockKindAgentChat || blk.SessionID == "" {
		return BotHeaderInfo{}, false
	}
	return w.host.BotHeaderInfo(blk.SessionID)
}

// renderBotChatHeaderTitle shows the bot's avatar, name, and role in place of
// the project and session crumbs. Pressing it opens the bot page.
func (w *Controller) renderBotChatHeaderTitle(c *ui.Context, hc *leafHeaderCtx, bot BotHeaderInfo) {
	t, p, m, tx := hc.t, hc.p, hc.m, hc.tx
	blk := hc.blk
	btn := ui.ButtonBase(c.Key("hdr-bot-"+blk.ID)).Height(kit.WorkspaceControlSize(c, 22)).Padding(0, 4).Radius(6).Gap(6).
		AlignItems(ui.Center).Shrink(1).MinWidth(0).Label(bot.Name).Description(bot.Role).Tooltip(tx.BotsActivity())
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, btn, 0.96, kit.MotionDisabled(w.host.Motion(), c))
	showRole := bot.Role != "" && !w.NavA.PhoneWorkspace && (hc.leafW <= 0 || hc.leafW >= 320)
	btn.Children(func() {
		kit.RenderPixelBotAvatar(c, bot.AvatarSeed, 18, t.Dark, p, bot.Dimmed)
		ui.Text(c, bot.Name).FontSize(m.FontSize).FontWeight(500).TextColor(hc.hdrTextColor).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if showRole {
			ui.Text(c, bot.Role).FontSize(m.FontSize).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
		}
	})
	sessID := blk.SessionID
	btn.OnClick(func() {
		w.TouchHapticSelection(c)
		w.host.OpenBotActivity(sessID)
	})
}
