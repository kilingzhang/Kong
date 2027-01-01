package workspace

import (
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/citation"
	"kong/internal/ui/kit"
)

type phoneWorkspacePageNavState struct {
	inited       bool
	prevOpen     bool
	activeRPID   string
	leavingRPID  string
	animating    bool
	pushing      bool
	skipNextAnim bool
	popOffset    ui.Point
}

type phoneWorkspacePageArgs struct {
	Theme        *ui.Theme
	Pal          kit.Palette
	Met          kit.UIMetrics
	VP           kit.ViewportProfile
	WindowW      float32
	NavBarH      float32
	TopInset     float32
	ThreadBotPad float32
	ThreadBg     ui.Color
	RenderThread func(ignoreInput bool) ui.Element
}

func (w *Controller) activePhoneWorkspacePanel(wl *kit.WorkspaceLayout, win *kit.WorkspaceWindow) (*kit.UIBlock, string) {
	if w == nil || wl == nil || win == nil || !w.UsesPhoneSessionRoot() || w.NavA.PhoneOnSessionList {
		return nil, ""
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != kit.BlockKindRightPanel {
		return nil, ""
	}
	for _, layer := range win.Layers {
		if layer == nil || layer.Kind != kit.LayerKindTiled || layer.Layout == nil {
			continue
		}
		if !kit.SplitNodeContainsBlock(layer.Layout, blk.ID) {
			continue
		}
		primaryID := w.PhonePrimaryBlockID(win, layer)
		if primaryID == blk.ID {
			primaryID = ""
		}
		return blk, primaryID
	}
	return nil, ""
}

func (w *Controller) phoneNavProgressAnim(c *ui.Context) ui.Animation {
	anim := w.GestureNavAnim(c)
	if anim.Duration == 0 {
		// GestureNavAnim uses pixel precision (0.25); normalized 0..1 progress needs tighter settling.
		anim.Spring.Precision = 0.002
	}
	return anim
}

func (w *Controller) advancePhoneWorkspacePageNav(
	c *ui.Context,
	host ui.Element,
	wl *kit.WorkspaceLayout,
	activeRP *kit.UIBlock,
	disableMotion bool,
) (*phoneWorkspacePageNavState, float32) {
	open := activeRP != nil
	nav := ui.Local(host, "phone-ws-page-nav", func() phoneWorkspacePageNavState {
		return phoneWorkspacePageNavState{
			inited:   true,
			prevOpen: open,
		}
	})
	if !nav.inited {
		nav.inited = true
		nav.prevOpen = open
	}

	navAnim := w.phoneNavProgressAnim(c)
	var pos float32
	if nav.prevOpen != open {
		nav.prevOpen = open
		if open {
			nav.activeRPID = activeRP.ID
			nav.leavingRPID = ""
			if disableMotion || nav.skipNextAnim {
				nav.skipNextAnim = false
				nav.animating = false
				pos = host.Jump("phone-ws-pos", 1)
			} else {
				nav.animating = true
				nav.pushing = true
				host.Jump("phone-ws-pos", 0)
				pos = host.AnimateTo("phone-ws-pos", 1, navAnim)
			}
		} else {
			leavingBlk := wl.Blocks[nav.activeRPID]
			if disableMotion || nav.skipNextAnim || leavingBlk == nil || leavingBlk.Kind != kit.BlockKindRightPanel {
				nav.skipNextAnim = false
				nav.animating = false
				nav.leavingRPID = ""
				nav.activeRPID = ""
				pos = host.Jump("phone-ws-pos", 0)
			} else {
				nav.leavingRPID = nav.activeRPID
				nav.activeRPID = ""
				nav.animating = true
				nav.pushing = false
				host.Jump("phone-ws-pos", 1)
				pos = host.AnimateTo("phone-ws-pos", 0, navAnim)
			}
		}
	} else if open {
		nav.activeRPID = activeRP.ID
		if nav.animating {
			if disableMotion {
				nav.animating = false
				pos = host.Jump("phone-ws-pos", 1)
			} else {
				pos = host.AnimateTo("phone-ws-pos", 1, navAnim)
				if math.Abs(float64(pos-1)) <= 0.004 || host.Settled("phone-ws-pos") {
					nav.animating = false
					pos = host.Jump("phone-ws-pos", 1)
				}
			}
		} else {
			pos = host.Jump("phone-ws-pos", 1)
		}
	} else if nav.animating {
		leavingBlk := wl.Blocks[nav.leavingRPID]
		if disableMotion || leavingBlk == nil || leavingBlk.Kind != kit.BlockKindRightPanel {
			nav.animating = false
			nav.leavingRPID = ""
			pos = host.Jump("phone-ws-pos", 0)
		} else {
			pos = host.AnimateTo("phone-ws-pos", 0, navAnim)
			if math.Abs(float64(pos)) <= 0.004 || host.Settled("phone-ws-pos") {
				nav.animating = false
				nav.leavingRPID = ""
				pos = host.Jump("phone-ws-pos", 0)
			}
		}
	} else {
		nav.activeRPID = ""
		nav.leavingRPID = ""
		pos = host.Jump("phone-ws-pos", 0)
	}
	return nav, max(float32(0), min(float32(1), pos))
}

func (w *Controller) renderPhoneWorkspaceBodyHost(
	c *ui.Context,
	wsHost ui.Element,
	rpBlk *kit.UIBlock,
	args phoneWorkspacePageArgs,
	allowUnderlay bool,
	cacheBody bool,
) {
	vp := args.VP
	contentPaneW := max(float32(280), args.WindowW-vp.SafeLeft-vp.SafeRight)
	wsHost.Children(func() {
		if allowUnderlay {
			kit.ResetPhoneModalUnderlayProgress(c)
		}
		wsBody := ui.Column(c.Key("phone-ws-page-body-" + rpBlk.ID)).Fill().MinWidth(0).MinHeight(0).
			Background(args.ThreadBg).Clip()
		if cacheBody {
			wsBody.Cache()
		}
		wsBody.Children(func() {
			w.RenderRightPanelBlock(c, rpBlk, RightPanelBlockOpts{
				Theme:               args.Theme,
				Pal:                 args.Pal,
				Met:                 args.Met,
				ContentPaneW:        contentPaneW,
				HeaderHeight:        args.NavBarH,
				TopSafeInset:        args.TopInset,
				SafeLeft:            vp.SafeLeft,
				SafeRight:           vp.SafeRight,
				BottomPad:           args.ThreadBotPad,
				FullScreenPhonePage: true,
			})
		})
		if allowUnderlay {
			if underlayProg := kit.MaxPhoneModalUnderlayProgress(c); underlayProg > 0.005 {
				wsHost.Background(ui.Hex("#000000"))
				wsBody.Background(args.ThreadBg)
				kit.ApplyCupertinoUnderlayTransform(c, wsBody, underlayProg)
			}
		}
	})
}

// closeLeftPhonePanel closes the workspace the user went back from, once it is
// out of sight, if nothing is open in it.
func (w *Controller) closeLeftPhonePanel(nav *phoneWorkspacePageNavState, shows *kit.UIBlock) {
	left := w.PhoneShell.leftPanel
	if left == "" || nav.animating {
		return
	}
	w.PhoneShell.leftPanel = ""
	if shows != nil && shows.ID == left {
		return // the user came back to it
	}
	if rp := w.RightPanels[left]; rp == nil || len(rp.Surfaces) == 0 {
		w.CloseEmptyRightPanel(left)
	}
}

func (w *Controller) renderPhoneWorkspacePageStack(c *ui.Context, host ui.Element, args phoneWorkspacePageArgs) {
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	activeRP, primaryID := w.activePhoneWorkspacePanel(wl, win)
	open := activeRP != nil
	disableMotion := kit.MotionDisabled(w.host.Motion(), c) || c.Instant()
	nav, pos := w.advancePhoneWorkspacePageNav(c, host, wl, activeRP, disableMotion)
	w.closeLeftPhonePanel(nav, activeRP)
	w.PhoneShell.NavAnimating = nav.animating || nav.popOffset.X > 0.5 || kit.AbsF(w.NavB.PhoneRootPopOffset.X) > 0.5

	if !open && !nav.animating {
		nav.popOffset = ui.Point{}
		w.renderPhoneOnward(c, nav, args)
		return
	}
	if nav.animating {
		nav.popOffset = ui.Point{}
		rpBlk := activeRP
		if !nav.pushing {
			rpBlk = wl.Blocks[nav.leavingRPID]
		}
		if rpBlk == nil || rpBlk.Kind != kit.BlockKindRightPanel {
			nav.animating = false
			nav.leavingRPID = ""
			host.Jump("phone-ws-pos", 0)
			args.RenderThread(false)
			return
		}
		threadEl := args.RenderThread(nav.pushing)
		if threadEl.Valid() {
			threadEl.Cache().Translate(-args.WindowW*kit.PageBelowShift*pos, 0)
		}
		ui.Box(c.Key("phone-ws-page-scrim")).Absolute().Fill().ZIndex(3).
			Background(ui.RGBA(0, 0, 0, 0.16*pos)).IgnoreInput(true)
		wsOver := ui.Column(c.Key("phone-ws-page-host")).Absolute().Fill().ZIndex(4).
			Background(args.ThreadBg).Clip().
			BorderWidth(0, 0, 0, 0.5).BorderColor(args.Pal.Border.Alpha(0.75)).
			Translate(max(float32(0), args.WindowW*(1-pos)), 0).
			Shadow(-10, 0, 24, 0, ui.RGBA(0, 0, 0, 0.24*pos))
		if !nav.pushing {
			wsOver.IgnoreInput(true)
		}
		w.renderPhoneWorkspaceBodyHost(c, wsOver, rpBlk, args, false, true)
		return
	}
	w.renderPhoneWorkspacePageInteractive(c, nav, activeRP, primaryID, args)
}

// rightPanelTakesDrags reports whether the tab that shows is there to be
// dragged, as another computer's screen. A swipe back from it starts at the
// screen's edge alone.
func (w *Controller) rightPanelTakesDrags(rp *RightPanelPane) bool {
	if rp == nil {
		return false
	}
	return slices.ContainsFunc(rp.Surfaces, func(s *RightPanelSurface) bool {
		if s.ID != rp.ActiveSurfaceID {
			return false
		}
		return s.Kind == RPKindRemoteDesktop || s.Kind == RPKindDevice || s.Kind == RPKindBrowser && w.host.BrowserPageStreams(s.Page)
	})
}

func (w *Controller) renderPhoneWorkspacePageInteractive(
	c *ui.Context,
	nav *phoneWorkspacePageNavState,
	activeRP *kit.UIBlock,
	primaryID string,
	args phoneWorkspacePageArgs,
) {
	vp := args.VP
	rp := w.RightPanels[activeRP.ID]
	rpAddOpen := rp != nil && rp.AddMenuOpen
	allowEdgePop := w.UseTouchUI(c) && primaryID != "" && !rpAddOpen &&
		w.PhoneShell.ActiveModal == kit.PhoneModalNone && !w.host.OverlaysBlockingNavigation()
	if !allowEdgePop {
		nav.popOffset = ui.Point{}
	}

	wsHost := ui.Column(c.Key("phone-ws-page-host")).Absolute().Fill().ZIndex(4).
		Background(args.ThreadBg).Clip()
	var dragX, popFrac float32
	if allowEdgePop {
		dragW := max(float32(1), args.WindowW)
		headTop, headBottom := args.TopInset+args.NavBarH, float32(0)
		if w.rightPanelBarLow(true) {
			headTop, headBottom = args.TopInset, args.NavBarH+args.ThreadBotPad
		}
		swipe := kit.BackSwipe{Offset: &nav.popOffset, Width: dragW}
		if w.rightPanelTakesDrags(rp) {
			swipe.Edge, swipe.Top = kit.BackSwipeEdge, headTop
		}
		dragOpts := swipe.Options(c)
		dragSrc := wsHost
		var edge ui.Element
		if kit.HasTouchPointer(c) {
			wsHost.Draggable(&nav.popOffset, dragOpts)
		} else {
			edge = ui.Box(c.Key("phone-ws-edge-back")).Absolute().
				Left(0).Top(headTop).Bottom(headBottom).
				Width(kit.GestureMouseEdgeWidth).ZIndex(5)
			edge.Draggable(&nav.popOffset, dragOpts)
			dragSrc = edge
		}
		dragX = dragSrc.DragOffset().X
		if swipe.Left(c, dragSrc) {
			nav.skipNextAnim = true
			wsHost.Opacity(0).Background(ui.Color{}).IgnoreInput(true).AccessHidden(true)
			w.TouchHapticLight(c)
			w.BlurFocusedInputs(c)
			w.PopToPrimaryPane()
			c.Invalidate()
			args.RenderThread(false)
			return
		}
		if dragX > 16 && vp.KeyboardOpen {
			w.BlurFocusedInputs(c)
		}
		if edge.Valid() && dragX > 0 {
			wsHost.Translate(dragX, 0)
			edge.Translate(-dragX, 0)
		}
		popFrac = max(float32(0), min(float32(1), dragX/dragW))
	}

	if popFrac > 0.005 {
		threadEl := args.RenderThread(true)
		if threadEl.Valid() {
			threadEl.Cache().Translate(-args.WindowW*kit.PageBelowShift*(1-popFrac), 0)
		}
		ui.Box(c.Key("phone-ws-page-scrim")).Absolute().Fill().ZIndex(3).
			Background(ui.RGBA(0, 0, 0, 0.16*(1-popFrac))).IgnoreInput(true)
		wsHost.BorderWidth(0, 0, 0, 0.5).BorderColor(args.Pal.Border.Alpha(0.75)).
			Shadow(-10, 0, 24, 0, ui.RGBA(0, 0, 0, 0.24*(1-popFrac)))
		w.renderPhoneWorkspaceBodyHost(c, wsHost, activeRP, args, false, true)
	} else {
		w.renderPhoneWorkspaceBodyHost(c, wsHost, activeRP, args, true, false)
	}
}

func (w *Controller) renderRightPanelExistingSideChatsSection(c *ui.Context, rc *rightPanelRenderCtx, sheet bool) {
	if w == nil || rc == nil || rc.ownerChat == nil || rc.ownerChat.SessionID == "" {
		return
	}
	sideChats := w.host.MobileSideChatsFor(rc.ownerChat.SessionID)
	if len(sideChats) == 0 {
		return
	}
	p, tx, tones, surf, blk, rp := rc.p, rc.tx, rc.tones, rc.surf, rc.blk, rc.rp
	anchorID := blk.ID
	if rc.ownerChat != nil {
		anchorID = rc.ownerChat.ID
	}
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	touch := rc.flags.touch || sheet
	rowH, rowRadius, rowPadX := float32(30), float32(8), float32(10)
	gap := float32(2)
	keyPrefix := "rp-launch-sc-"
	if sheet {
		rowH, rowRadius, rowPadX = 48, 12, 14
		gap = 6
		keyPrefix = "rp-add-sc-"
	} else if touch {
		rowH, rowRadius, rowPadX = 48, 12, 14
		gap = 7
	}

	ui.Column(c.Key(keyPrefix+"sec-"+blk.ID)).FillWidth().Padding(8, 0, 0, 0).Gap(gap).Children(func() {
		ui.Text(c, tx.TdItemSideChats()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).
			Padding(0, 6, 2, 6).SingleLine()
		for _, item := range sideChats {
			sc := item
			title := citation.PromptDisplayText(sc.Title)
			if title == "" {
				title = tx.AgentSideChatFleeting()
			}
			titleSize := kit.FontBody
			if touch {
				titleSize = kit.FontReading
			}
			row := ui.ButtonBase(c.Key(keyPrefix + blk.ID + "-" + sc.ID)).
				FillWidth().Height(rowH).Radius(rowRadius).AlignItems(ui.Stretch).
				Label(cleanAgentLabel(title))
			row.Children(func() {
				vis := ui.Row(c).Fill().Padding(0, rowPadX).Radius(rowRadius).Gap(12).AlignItems(ui.Center)
				if touch {
					vis.Background(p.Text.Alpha(0.045))
				}
				if row.Pressed() {
					vis.Background(p.Pressed)
				} else if kit.TouchHover(c, row) {
					vis.Background(surf.RowHover)
				}
				if touch {
					kit.ApplyTouchPressScaleTarget(c, row, vis, 0.97, disableMotion)
				}
				vis.Children(func() {
					if touch {
						ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
							Background(p.Accent.Alpha(0.11)).Children(func() {
							kit.AgentSideChatIcon.StandardView(c, p.Accent)
						})
					} else {
						kit.AgentSideChatIcon.StandardView(c, tones.Secondary).Shrink(0)
					}
					if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: anchorID, Source: title, Title: true,
						FontSize: titleSize, FontWeight: kit.WeightMedium, MaxLines: 1,
						Tone: p.Text, ToneOverride: true,
					}); ok {
						md.Grow(1).MinWidth(0)
					} else {
						ui.Text(c, cleanAgentLabel(title)).FontSize(titleSize).FontWeight(kit.WeightMedium).TextColor(p.Text).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					}
					if sc.HasActiveWork() {
						ui.Row(c).Height(20).Padding(0, 7).Radius(10).Gap(4).AlignItems(ui.Center).
							Background(p.AccentContainer).Shrink(0).Children(func() {
							kit.RenderStatusDot(c, 6, p.Accent)
							ui.Text(c, tx.SidebarWorkingShelf()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.AccentOnContainer).SingleLine()
						})
					}
				})
			})
			row.OnClick(func() {
				w.TouchHapticSelection(c)
				if sheet {
					w.BlurFocusedInputs(c)
				}
				rp.AddMenuOpen = false
				rp.AddMenuHighlightIdx = -1
				w.OpenRightPanelSurface(anchorID, RPKindSideChat, sc.ID)
			})
		}
	})
}

func (w *Controller) renderRightPanelOptionTrailing(c *ui.Context, rc *rightPanelRenderCtx, item rpLauncherOption, sheet bool) {
	p := rc.p
	if item.badge != "" {
		bg := p.AccentContainer
		fg := p.AccentOnContainer
		if !item.available {
			bg = p.SurfaceSubtle
			fg = rc.tones.Tertiary
		}
		ui.Row(c).Height(20).Padding(0, 7).Radius(10).Center().Shrink(0).
			Background(bg).Children(func() {
			ui.Text(c, item.badge).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).FontFeatures("tnum").TextColor(fg).SingleLine()
		})
	}
	if sheet && item.alreadyOpen {
		kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
	}
}

func (w *Controller) renderRightPanelReopenClosedButton(c *ui.Context, rc *rightPanelRenderCtx, sheet bool) {
	if w == nil || rc == nil || !w.HasClosedRightPanelTabs(rc.win, rc.blk) {
		return
	}
	p, tx, tones, surf, blk := rc.p, rc.tx, rc.tones, rc.surf, rc.blk
	touch := rc.flags.touch || sheet
	rowH, rowRadius, rowPadX := float32(32), float32(12), float32(14)
	keyPrefix := "rp-launch-reopen-"
	if sheet {
		keyPrefix = "rp-add-reopen-"
	}
	if touch {
		rowH = 48
	}
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	ui.Box(c.Key(keyPrefix+"wrap-"+blk.ID)).FillWidth().Padding(8, 0, 0, 0).Children(func() {
		btn := ui.ButtonBase(c.Key(keyPrefix + blk.ID)).
			FillWidth().Height(rowH).Radius(rowRadius).AlignItems(ui.Stretch).
			Label(tx.RpTabReopenClosed())
		btn.Children(func() {
			vis := ui.Row(c).Fill().Padding(0, rowPadX).Radius(rowRadius).Gap(12).AlignItems(ui.Center)
			if touch {
				vis.Background(p.Text.Alpha(0.045))
			}
			if btn.Pressed() {
				vis.Background(p.Pressed)
			} else if kit.TouchHover(c, btn) {
				vis.Background(surf.RowHover)
			}
			kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.97, disableMotion)
			vis.Children(func() {
				if touch {
					ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
						Background(p.Text.Alpha(0.07)).Children(func() {
						kit.ImgEditUndoIcon.StandardView(c, p.Text)
					})
					ui.Text(c, tx.RpTabReopenClosed()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				} else {
					kit.ImgEditUndoIcon.StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, tx.RpTabReopenClosed()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				}
			})
		})
		btn.OnClick(func() {
			w.TouchHapticSelection(c)
			if sheet {
				w.BlurFocusedInputs(c)
			}
			rc.rp.AddMenuOpen = false
			rc.rp.AddMenuHighlightIdx = -1
			w.ReopenLastClosedRightPanelTab(blk.ID)
		})
	})
}
