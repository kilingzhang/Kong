package workspace

import (
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
		"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"slices"
	"strings"
)

type phoneNavStackState struct {
	lastVisibleID string
	leavingID     string
	dir           int
	animating     bool
	primed        bool
}

func (w *Controller) renderWorkspacePhoneNavTransition(
	c *ui.Context,
	canvasEl ui.Element,
	spec leafPaneRenderSpec,
	nav *phoneNavStackState,
	blk *kit.UIBlock,
	paneW float32,
) bool {
	if !nav.animating {
		return false
	}
	var navT float32
	if !nav.primed {
		nav.primed = true
		navT = canvasEl.Jump("phone-nav-t-"+spec.win.ID, 0)
		c.AnimationFrame()
	} else {
		navT = canvasEl.AnimateTo("phone-nav-t-"+spec.win.ID, 1, w.phoneNavProgressAnim(c))
	}
	if navT >= 0.996 || canvasEl.Settled("phone-nav-t-"+spec.win.ID) {
		nav.animating = false
		nav.leavingID = ""
		return false
	}
	leavingBlk := spec.wl.Blocks[nav.leavingID]
	var underBlk, overBlk *kit.UIBlock
	var underX, overX, scrimAlpha, shadowAlpha float32
	var overIgnore bool
	if nav.dir > 0 {
		underBlk, overBlk = leavingBlk, blk
		underX, overX = -0.22*paneW*navT, (1-navT)*paneW
		scrimAlpha = 0.16 * navT
		shadowAlpha = 0.22 * (1 - 0.35*navT)
	} else {
		underBlk, overBlk = blk, leavingBlk
		underX, overX = -0.22*paneW*(1-navT), navT*paneW
		scrimAlpha = 0.16 * (1 - navT)
		shadowAlpha = 0.22 * (1 - navT)
		overIgnore = true
	}
	ui.Box(c.Key("phone-nav-under-"+underBlk.ID)).Absolute().Top(0).Left(0).Bottom(0).Width(paneW).
		ZIndex(0).Background(spec.p.Canvas).Cache().Translate(underX, 0).IgnoreInput(nav.dir > 0).Children(func() {
		w.RenderLeafBlock(c, spec, underBlk)
	})
	if scrimAlpha > 0.004 {
		ui.Box(c).Absolute().Fill().ZIndex(1).Background(ui.RGBA(0, 0, 0, scrimAlpha)).IgnoreInput(true)
	}
	ui.Box(c.Key("phone-nav-over-"+overBlk.ID)).Absolute().Top(0).Left(0).Bottom(0).Width(paneW).
		ZIndex(2).Translate(overX, 0).Background(spec.p.Canvas).
		Shadow(-10, 0, 24, 0, ui.RGBA(0, 0, 0, shadowAlpha)).
		IgnoreInput(overIgnore).Children(func() {
		ui.Box(c.Key("phone-nav-over-cache-"+overBlk.ID)).Fill().Background(spec.p.Canvas).Clip().Cache().Children(func() {
			w.RenderLeafBlock(c, spec, overBlk)
		})
	})
	w.NavB.CompactPanePopOffset = ui.Point{}
	return true
}

func (w *Controller) renderWorkspaceTiledSinglePane(
	c *ui.Context,
	canvasEl ui.Element,
	spec leafPaneRenderSpec,
	tiledIDs []string,
	singleVisibleID string,
	primaryID string,
) {
	wl, win := spec.wl, spec.win
	nav := ui.Local(canvasEl, "phone-nav-stack-"+win.ID, func() phoneNavStackState {
		return phoneNavStackState{}
	})
	if singleVisibleID == "" {
		if w.NavA.PhoneWorkspace && len(tiledIDs) == 1 {
			nav.lastVisibleID = tiledIDs[0]
		} else {
			nav.lastVisibleID = ""
		}
		nav.animating = false
		nav.leavingID = ""
		w.NavB.CompactPanePopOffset = ui.Point{}
		w.renderSplitNode(c, spec, spec.layer.Layout)
		return
	}

	disableNavAnim := kit.MotionDisabled(w.host.Motion(), c) || c.Instant()
	paneW := max(1, spec.availW)
	if w.NavA.PhoneWorkspace && len(tiledIDs) > 1 && primaryID != "" {
		if nav.lastVisibleID != "" && nav.lastVisibleID != singleVisibleID {
			if !disableNavAnim && wl.Blocks[nav.lastVisibleID] != nil {
				nav.leavingID = nav.lastVisibleID
				if singleVisibleID == primaryID {
					nav.dir = -1
				} else {
					nav.dir = 1
					if w.UseTouchUI(c) && w.host.Viewport().KeyboardOpen {
						w.BlurFocusedInputs(c)
					}
				}
				nav.animating = true
				nav.primed = false
				canvasEl.Jump("phone-nav-t-"+win.ID, 0)
			} else {
				if singleVisibleID != primaryID && w.UseTouchUI(c) && w.host.Viewport().KeyboardOpen {
					w.BlurFocusedInputs(c)
				}
				nav.animating = false
				nav.leavingID = ""
			}
		}
		nav.lastVisibleID = singleVisibleID
	} else {
		nav.lastVisibleID = singleVisibleID
		nav.animating = false
		nav.leavingID = ""
	}
	if nav.animating && (disableNavAnim || wl.Blocks[nav.leavingID] == nil || nav.leavingID == singleVisibleID) {
		nav.animating = false
		nav.leavingID = ""
	}

	blk := wl.Blocks[singleVisibleID]
	if blk == nil {
		return
	}
	singleSpec := spec
	singleSpec.isTopRight = true
	if w.renderWorkspacePhoneNavTransition(c, canvasEl, singleSpec, nav, blk, paneW) {
		return
	}
	canSwipePopPane := w.UseTouchUI(c) && w.NavA.PhoneWorkspace && len(tiledIDs) > 1 && primaryID != "" && singleVisibleID != primaryID
	if !canSwipePopPane || w.IsMediaScrubberPreview(blk) {
		w.NavB.CompactPanePopOffset = ui.Point{}
		w.RenderLeafBlock(c, spec, blk)
		return
	}

	paneHost := ui.Box(c.Key("compact-pane-pop-" + singleVisibleID)).Fill().ZIndex(2).Background(spec.p.Canvas)
	edgeTop := max(float32(44), spec.h)
	if blk.Kind == kit.BlockKindRightPanel {
		edgeTop = max(float32(88), spec.h+44)
	}
	dragOpts := ui.DraggableOptions{
		Axis:        ui.Horizontal,
		Bounds:      &ui.Rect{W: paneW},
		StartBounds: &ui.Rect{X: 0, Y: edgeTop, W: 28 + w.host.Viewport().SafeLeft, H: 100000},
		Rigid:       true,
		Snap:        ui.Nearest(ui.Point{}, ui.Point{X: paneW}),
		Animation:   w.GestureNavAnim(c),
	}
	paneHost.Draggable(&w.NavB.CompactPanePopOffset, dragOpts)
	dragX := paneHost.DragOffset().X
	if !paneHost.Dragging() && w.NavB.CompactPanePopOffset.X >= paneW*0.5 &&
		(disableNavAnim || !paneHost.Transitioning() || dragX >= paneW*0.92) {
		w.NavB.CompactPanePopOffset = ui.Point{}
		nav.lastVisibleID = primaryID
		nav.animating = false
		nav.leavingID = ""
		w.TouchHapticLight(c)
		w.PopToPrimaryPane()
		c.Invalidate()
		if primaryBlk := wl.Blocks[primaryID]; primaryBlk != nil {
			w.RenderLeafBlock(c, singleSpec, primaryBlk)
		}
		return
	}
	if dragX > 0.5 {
		frac := max(float32(0), min(float32(1), dragX/paneW))
		paneHost.Shadow(-10, 0, 24, 0, ui.RGBA(0, 0, 0, 0.22*(1-frac)))
		if primaryBlk := wl.Blocks[primaryID]; primaryBlk != nil {
			ui.Box(c.Key("compact-pane-underlay-"+primaryID)).Absolute().Top(0).Left(0).Bottom(0).Width(paneW).
				ZIndex(0).Cache().Translate(-0.22*max(float32(0), paneW-dragX), 0).IgnoreInput(true).Children(func() {
				w.RenderLeafBlock(c, singleSpec, primaryBlk)
			})
			ui.Box(c).Absolute().Fill().ZIndex(1).Background(ui.RGBA(0, 0, 0, 0.16*(1-frac))).IgnoreInput(true)
		}
	}
	paneHost.Children(func() {
		paneBody := ui.Box(c.Key("compact-pane-body-" + singleVisibleID)).Fill().Background(spec.p.Canvas).Clip()
		if dragX > 0.5 {
			paneBody.Cache()
		}
		paneBody.Children(func() {
			w.RenderLeafBlock(c, singleSpec, blk)
		})
	})
}

func (w *Controller) renderWorkspaceSlideOverInspector(
	c *ui.Context,
	canvasEl ui.Element,
	spec leafPaneRenderSpec,
	tiledIDs []string,
	primaryID string,
) {
	wl, win, p := spec.wl, spec.win, spec.p
	var secondaryIDs []string
	for _, id := range tiledIDs {
		if id != primaryID {
			secondaryIDs = append(secondaryIDs, id)
		}
	}
	if len(secondaryIDs) == 0 {
		return
	}
	inspOpen := w.IsSlideOverInspectorOpen(win)
	if !inspOpen {
		w.NavB.CompactSlideOverOffset = ui.Point{}
	}
	target := kit.BoolToFloat(inspOpen)
	mode := kit.MotionMode(w.host.Motion())
	var inspProg float32
	if mode == kit.MotionOff || c.Preferences().ReduceMotion {
		inspProg = canvasEl.Jump("slideover-inspector-"+win.ID, target)
	} else {
		inspProg = canvasEl.AnimateTo("slideover-inspector-"+win.ID, target, kit.SidebarAnimation(mode))
	}
	inspProg = max(0, min(inspProg, 1))
	if inspProg <= 0.001 && !inspOpen {
		return
	}
	secID := secondaryIDs[0]
	if slices.Contains(secondaryIDs, win.FocusedBlockID) {
		secID = win.FocusedBlockID
	}
	secBlk := wl.Blocks[secID]
	if secBlk == nil {
		return
	}
	inspW := min(min(float32(480), max(float32(340), spec.availW*0.62)), max(float32(280), spec.availW-24))
	scrim := ui.ButtonBase(c.Key("slideover-inspector-scrim-" + win.ID)).Absolute().Fill().ZIndex(18).
		Background(ui.RGBA(0, 0, 0, 0.28*inspProg)).AccessHidden(!inspOpen).IgnoreInput(!inspOpen)
	scrim.OnClick(func() {
		w.PopToPrimaryPane()
		c.Invalidate()
	})
	if inspOpen {
		c.OnShortcut(0, ui.KeyEscape, func() {
			w.PopToPrimaryPane()
			c.Invalidate()
		})
	}
	inspSurf := p.Pane
	if inspSurf.A < 255 {
		inspSurf = p.Canvas.Mix(inspSurf, float32(inspSurf.A)/255)
		inspSurf.A = 255
	}
	inspCol := ui.Column(c.Key("slideover-inspector-"+win.ID)).Absolute().Top(0).Right(0).Bottom(0).
		Width(inspW).ZIndex(19).Translate((1-inspProg)*inspW, 0).
		BorderWidth(0, 0, 0, 1).BorderColor(p.Border).
		Shadow(-10, 0, 24, 0, ui.RGBA(0, 0, 0, 0.24*inspProg)).Clip().IgnoreInput(!inspOpen)
	kit.ApplyMobileOverlayPaneGlass(c, inspCol, inspSurf, w.IsDesktopPlatform(), w.host.Material() == 0)
	dismissedBySwipe := false
	inspDraggingOrSettling := false
	if inspOpen && w.UseTouchUI(c) {
		inspCol.Draggable(&w.NavB.CompactSlideOverOffset, ui.DraggableOptions{
			Axis: ui.Horizontal, Bounds: &ui.Rect{W: inspW}, Rigid: true,
			Snap: ui.Nearest(ui.Point{}, ui.Point{X: inspW}), Animation: w.GestureNavAnim(c),
		})
		inspDraggingOrSettling = inspCol.Dragging() || inspCol.Transitioning() || w.NavB.CompactSlideOverOffset.X != 0
		var inspDragX float32
		if inspDraggingOrSettling {
			inspDragX = inspCol.DragOffset().X
		}
		if !inspCol.Dragging() && w.NavB.CompactSlideOverOffset.X >= inspW*0.5 &&
			(!inspCol.Transitioning() || inspDragX >= inspW*0.92) {
			w.NavB.CompactSlideOverOffset = ui.Point{}
			w.TouchHapticLight(c)
			w.PopToPrimaryPane()
			canvasEl.Jump("slideover-inspector-"+win.ID, 0)
			scrim.Background(ui.RGBA(0, 0, 0, 0))
			inspCol.Opacity(0).Shadow(0, 0, 0, 0, ui.RGBA(0, 0, 0, 0))
			c.Invalidate()
			dismissedBySwipe = true
		} else if inspDragX > 0 {
			fade := max(float32(0), 1-inspDragX/max(1, inspW))
			scrim.Background(ui.RGBA(0, 0, 0, 0.28*inspProg*fade))
			inspCol.Shadow(-10, 0, 24, 0, ui.RGBA(0, 0, 0, 0.24*inspProg*fade))
		}
	}
	if !dismissedBySwipe {
		inspSpec := spec
		inspSpec.availW = inspW
		inspSpec.isTopLeft = false
		inspSpec.isTopRight = true
		inspSpec.isSingleInLayer = false
		inspCol.Children(func() {
			inspBody := ui.Column(c.Key("slideover-inspector-body-" + win.ID)).Fill().MinWidth(0).MinHeight(0).Clip()
			if (inspProg > 0.001 && inspProg < 0.999) || inspDraggingOrSettling {
				inspBody.Cache()
			}
			inspBody.Children(func() {
				w.RenderLeafBlock(c, inspSpec, secBlk)
			})
		})
	}
}

func (w *Controller) renderMinimizedFloatDock(
	c *ui.Context,
	tx locales.Messages,
	p kit.Palette,
	wl *kit.WorkspaceLayout,
	minimized []*kit.WindowLayer,
) {
	if len(minimized) == 0 {
		return
	}
	ui.Row(c.Key("minimized-float-dock")).Absolute().Right(12).Bottom(12).Gap(6).ZIndex(100).Children(func() {
		for _, fl := range minimized {
			var ids []string
			kit.CollectLeafBlockIDs(fl.Layout, &ids)
			title := tx.LayoutLayerFloating()
			if len(ids) > 0 {
				if blk := wl.Blocks[ids[0]]; blk != nil {
					title = w.BlockTitle(tx, blk)
				}
			}
			restoreLbl := tx.LayoutRestoreFloat(title)
			restoreH := kit.WorkspaceControlSize(c, 26)
			restoreBtn := ui.ButtonBase(c.Key("restore-"+fl.ID)).
				Height(restoreH).Padding(0, 11).Radius(restoreH / 2).Center().Shrink(0).
				Label(restoreLbl)
			kit.ApplyPillButtonSurface(restoreBtn, c, kit.PillButtonOpts{
				Palette:          p,
				Radius:           restoreH / 2,
				GlassMaterial:    w.host.Material() == 0,
				DisableMotion:    kit.MotionDisabled(w.host.Motion(), c),
				PressScaleTarget: 0.96,
			})
			restoreBtn.Children(func() {
				ui.Text(c, restoreLbl).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
			})
			restoreBtn.OnClick(func() {
				fl.Minimized = false
				wl.BringLayerToFront(fl.ID)
			})
		}
	})
}

func (w *Controller) WorkspaceLayoutView(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h, shown float32) {
	tx := w.host.Tx(c)
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return
	}

	canvasEl := ui.Box(c.Key("layer-canvas-" + win.ID)).Bind(&win.CanvasHandle).Fill()
	canvasEl.Children(func() {
		var tiled *kit.WindowLayer
		var floats []*kit.WindowLayer
		for _, l := range win.Layers {
			if l.Kind == kit.LayerKindTiled {
				tiled = l
			} else {
				floats = append(floats, l)
			}
		}

		if tiled != nil {
			var tiledIDs []string
			kit.CollectLeafBlockIDs(tiled.Layout, &tiledIDs)
			tiledW := win.CanvasHandle.Bounds(c).W
			if tiledW <= 0 {
				tiledW = w.EstimatedCanvasWidth(c)
			}
			singleVisibleID := ""
			primaryID := w.PhonePrimaryBlockID(win, tiled)
			if win.ZoomedBlockID != "" && slices.Contains(tiledIDs, win.ZoomedBlockID) {
				singleVisibleID = win.ZoomedBlockID
			} else if w.NavA.PhoneWorkspace && len(tiledIDs) > 1 {
				if slices.Contains(tiledIDs, win.FocusedBlockID) {
					singleVisibleID = win.FocusedBlockID
				} else {
					singleVisibleID = tiledIDs[0]
				}
			} else if w.host.Viewport().SlideOverInspector && len(tiledIDs) > 1 && primaryID != "" {
				w.ensureSecondaryInspectorVisible(win, tiledIDs, primaryID)
				singleVisibleID = primaryID
			}
			if w.UsesPhoneSessionRoot() && len(tiledIDs) > 1 && singleVisibleID != "" {
				if visBlk := wl.Blocks[singleVisibleID]; visBlk != nil && visBlk.Kind == kit.BlockKindRightPanel {
					if primaryID != "" && wl.Blocks[primaryID] != nil && wl.Blocks[primaryID].Kind != kit.BlockKindRightPanel {
						singleVisibleID = primaryID
					} else {
						for _, id := range tiledIDs {
							if cand := wl.Blocks[id]; cand != nil && cand.Kind != kit.BlockKindRightPanel {
								singleVisibleID = id
								break
							}
						}
					}
				}
			}
			topRightEdge := w.host.InterfacePrefs().Layout != 2 || shown <= 0.01
			spec := leafPaneRenderSpec{
				t: t, p: p, m: m, wl: wl, win: win, layer: tiled,
				h: h, shown: shown, availW: tiledW,
				isTopLeft: true, isTopRight: topRightEdge, isTopRow: true, isSingleInLayer: len(tiledIDs) <= 1,
			}
			w.renderWorkspaceTiledSinglePane(c, canvasEl, spec, tiledIDs, singleVisibleID, primaryID)
			if w.host.Viewport().SlideOverInspector && len(tiledIDs) > 1 && win.ZoomedBlockID == "" && primaryID != "" {
				w.renderWorkspaceSlideOverInspector(c, canvasEl, spec, tiledIDs, primaryID)
			}
		}

		var minimized []*kit.WindowLayer
		for z, fl := range floats {
			if fl.Minimized {
				minimized = append(minimized, fl)
				continue
			}
			w.renderFloatingLayer(c, FloatingLayerRenderArgs{Theme: t, Pal: p, Met: m, Layout: wl, Win: win, Layer: fl, Z: 20 + z})
		}
		w.renderMinimizedFloatDock(c, tx, p, wl, minimized)
	})
}

func (w *Controller) renderSplitNode(c *ui.Context, spec leafPaneRenderSpec, node *kit.SplitNode) {
	if node == nil {
		return
	}
	t, p, wl := spec.t, spec.p, spec.wl
	availW, isTopLeft, isTopRight, isTopRow := spec.availW, spec.isTopLeft, spec.isTopRight, spec.isTopRow
	if node.BlockID != "" {
		if blk := wl.Blocks[node.BlockID]; blk != nil {
			w.RenderLeafBlock(c, spec, blk)
		}
		return
	}

	if node.Percent < 15 {
		node.Percent = 15
	} else if node.Percent > 85 {
		node.Percent = 85
	}

	firstW, secondW := availW, availW
	if node.Direction != "vertical" {
		firstW = availW * (node.Percent / 100)
		secondW = availW * ((100 - node.Percent) / 100)
	}

	// Panes meet on the split's own one point line, with no gap and no
	// padding, matching the measured the reference app window. Scope the split Divider
	// tone via ui.Themed without altering the root background or child panes.
	splitTheme := *t
	splitTheme.Border = w.host.SplitDividerColor(t.Dark, p)
	ui.Themed(c, &splitTheme).Fill().Background(ui.Color{}).Children(func() {
		firstFn := func() {
			ui.Themed(c, t).Fill().Background(ui.Color{}).Children(func() {
				firstSpec := spec
				firstSpec.availW = firstW
				firstSpec.isTopLeft = isTopLeft
				firstSpec.isTopRight = isTopRight && node.Direction == "vertical"
				firstSpec.isSingleInLayer = false
				w.renderSplitNode(c, firstSpec, node.First)
			})
		}
		secondFn := func() {
			ui.Themed(c, t).Fill().Background(ui.Color{}).Children(func() {
				secondSpec := spec
				secondSpec.availW = secondW
				secondSpec.isTopLeft = false
				secondSpec.isTopRight = isTopRight && node.Direction != "vertical"
				secondSpec.isTopRow = isTopRow && node.Direction != "vertical"
				secondSpec.isSingleInLayer = false
				w.renderSplitNode(c, secondSpec, node.Second)
			})
		}
		resetPct := float32(50)
		if w.host.InterfacePrefs().GoldenSplits {
			resetPct = kit.GoldenSplitPct
		}
		if node.Direction == "vertical" {
			ui.SplitVerticalPercent(c.Key(node.ID), &node.Percent, firstFn, secondFn).
				Fill().SplitReset(resetPct)
		} else {
			ui.SplitPercent(c.Key(node.ID), &node.Percent, firstFn, secondFn).
				Fill().SplitReset(resetPct)
		}
	})
}

func (w *Controller) renderFloatingLayer(c *ui.Context, args FloatingLayerRenderArgs) {
	t, p, m, wl, win, fl, z := args.Theme, args.Pal, args.Met, args.Layout, args.Win, args.Layer, args.Z
	tx := w.host.Tx(c)
	canvas := win.CanvasHandle.Bounds(c)

	box := ui.Column(c.Key("float-box-"+fl.ID)).
		Bind(&fl.FloatHandle).
		Absolute().
		ZIndex(z).
		Radius(m.FloatingRadius).
		Border(1, p.Rim).
		Shadow(0, 10, 24, 0, ui.RGBA(0, 0, 0, .22)).
		Clip()
	if w.NavA.PhoneWorkspace {
		box.Left(4).Top(4).Right(4).Bottom(4)
	} else {
		box.LeftPercent(fl.Bounds[0] * 100).
			TopPercent(fl.Bounds[1] * 100).
			WidthPercent(fl.Bounds[2] * 100).
			HeightPercent(fl.Bounds[3] * 100)
	}
	if b := fl.FloatHandle.Bounds(c); b.W > 0 {
		fl.LastBounds = b
	}
	floatW := fl.LastBounds.W
	if floatW <= 0 {
		cw := canvas.W
		if cw <= 0 {
			cw = 900
		}
		floatW = cw * fl.Bounds[2]
	}

	if w.host.Material() == 0 && w.host.InterfacePrefs().GlassPanes {
		surf := w.host.AgentSurfaces(t, p)
		if w.IsDesktopPlatform() {
			box.Material(glass.Glass{Tint: surf.PopoverBg.Alpha(0.84), Clarity: 0.15})
		} else {
			box.Background(surf.PopoverBg.Alpha(0.95))
		}
	} else {
		box.Background(p.Pane)
	}

	boxHovered := box.Hovered()
	var floatIDs []string
	kit.CollectLeafBlockIDs(fl.Layout, &floatIDs)
	floatActive := c.WindowActive() && slices.Contains(floatIDs, win.FocusedBlockID)

	box.Children(func() {
		dragBarH := float32(30)
		if w.UseTouchUI(c) {
			dragBarH = 38
		}
		dragBar := ui.Row(c.Key("float-drag-"+fl.ID)).Height(dragBarH).Shrink(0).Padding(0, 10).Gap(6).
			AlignItems(ui.Center).Background(p.SelectedInactive).Cursor(ui.CursorGrab)
		if dx, dy, held := dragBar.Dragged(); held && !w.NavA.PhoneWorkspace && canvas.W > 0 && canvas.H > 0 {
			wl.BringLayerToFront(fl.ID)
			fl.Bounds[0] = min(1-fl.Bounds[2], max(0, fl.Bounds[0]+dx/canvas.W))
			fl.Bounds[1] = min(1-fl.Bounds[3], max(0, fl.Bounds[1]+dy/canvas.H))
		}
		dragBar.Children(func() {
			kit.LayerFloating.ActionView(c, p.Muted)
			ui.Text(c, tx.LayoutLayerFloating()).FontSize(m.CaptionFont).TextColor(p.Muted)
			ui.Box(c).Grow(1)
			if floatActive || boxHovered || w.UseTouchUI(c) {
				kit.LeafAction(c, p, p.Muted, "min-"+fl.ID, kit.MinimizeIcon, tx.LayoutMinimize(), func() {
					fl.Minimized = true
					if slices.Contains(floatIDs, win.FocusedBlockID) {
						for _, l := range win.Layers {
							if !l.Minimized {
								var ids []string
								kit.CollectLeafBlockIDs(l.Layout, &ids)
								if len(ids) > 0 {
									win.FocusedBlockID = ids[0]
									break
								}
							}
						}
					}
				})
				kit.LeafAction(c, p, p.Muted, "close-float-"+fl.ID, kit.CloseIcon, tx.LayoutClosePane(), func() {
					wl.CloseFloatingLayer(fl.ID)
					w.host.SyncAgentAttachments()
					w.host.RecordWorkspaceNav()
				})
			}
		})
		ui.Box(c).Height(1).Shrink(0).Background(p.Border)
		ui.Box(c.Key("float-body-" + fl.ID)).Grow(1).MinHeight(0).Children(func() {
			if win.ZoomedBlockID != "" && slices.Contains(floatIDs, win.ZoomedBlockID) {
				if blk := wl.Blocks[win.ZoomedBlockID]; blk != nil {
					w.RenderLeafBlock(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: fl, h: 0, shown: 1, availW: floatW, isTopLeft: false, isTopRight: false, isTopRow: false, isSingleInLayer: len(floatIDs) <= 1}, blk)
				}
			} else {
				w.renderSplitNode(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: fl, h: 0, shown: 1, availW: floatW, isSingleInLayer: len(floatIDs) <= 1}, fl.Layout)
			}
		})
	})
}

func (w *Controller) ReconcilePaneProjectPicker(blk *kit.UIBlock) {
	if blk == nil || blk.Kind != kit.BlockKindAgentChat {
		return
	}
	picked, clearVal := w.host.ProjectPickerVal(blk.ID)
	if picked == "" {
		return
	}
	clearVal()
	if picked == "__add_project__" {
		w.host.OpenProjectPicker(blk.ID)
		return
	}
	if strings.HasPrefix(picked, "__add_remote_project__:") {
		sid := strings.TrimPrefix(picked, "__add_remote_project__:")
		w.host.OpenRemoteProjectPicker(sid, blk.ID)
		return
	}
	if picked == w.host.CreationVirtualProjectID() {
		if wl := w.EnsureLayout(); wl != nil {
			if win := wl.ActiveWindow(); win != nil {
				win.FocusedBlockID = blk.ID
			}
		}
		w.host.OpenCreationSession()
		return
	}
	w.host.SelectProjectForPane(blk.ID, picked)
}

func (w *Controller) BlockTitle(tx locales.Messages, blk *kit.UIBlock) string {
	if blk != nil && blk.Kind == kit.BlockKindExplorer {
		return w.host.ExplorerRootLabel(blk.ID)
	}
	if blk != nil && blk.Kind == kit.BlockKindFilePreview {
		if blk.TurnDiffSessionID != "" {
			return tx.AgentTurnDiffTitle()
		}
		if blk.FilePath != "" {
			return filepath.Base(blk.FilePath)
		}
		return tx.FilePreviewPaneTitle()
	}
	if blk != nil && blk.Kind == kit.BlockKindTerminal {
		return w.host.TerminalBlockTitle(tx, blk)
	}
	if blk != nil && blk.Kind == kit.BlockKindSwarmBoard {
		return tx.SwarmBoardTitle()
	}
	if blk != nil && blk.Kind == kit.BlockKindOrchestrator {
		return tx.SchedOrcPaneTitle()
	}
	if blk != nil && blk.Kind == kit.BlockKindWireInspector {
		return tx.WireInspectorPaneTitle()
	}
	if blk != nil && blk.Kind == kit.BlockKindGitChanges {
		return tx.GitChangesPaneTitle()
	}
	if blk != nil && blk.Kind == kit.BlockKindRightPanel {
		return tx.WorkspaceToggleChangesTooltip()
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := w.host.FindSession(blk.SessionID); ok {
			if title := strings.TrimSpace(sess.Title); title != "" {
				return title
			}
			if sess.IsSubagent() {
				return w.host.FormatSubagentSessionTitle(sess)
			}
			if sess.IsSideChat() {
				return tx.AgentSideChatFleeting()
			}
			return tx.AgentUntitledSession()
		}
	}
	return tx.AgentPaneTitle()
}

func (w *Controller) BlockIcon(blk *kit.UIBlock) kit.IconRef {
	if blk != nil && blk.Kind == kit.BlockKindExplorer {
		return kit.ExplorerIcon
	}
	if blk != nil && blk.Kind == kit.BlockKindFilePreview {
		if blk.TurnDiffSessionID != "" {
			return kit.DiffIcon
		}
		return kit.FilePreviewIconForPath(blk.FilePath)
	}
	if blk != nil && blk.Kind == kit.BlockKindTerminal {
		return kit.TerminalIcon
	}
	if blk != nil && blk.Kind == kit.BlockKindSwarmBoard {
		return kit.AgentCollabIcon
	}
	if blk != nil && blk.Kind == kit.BlockKindOrchestrator {
		return kit.AgentPlanRunIcon
	}
	if blk != nil && blk.Kind == kit.BlockKindWireInspector {
		return kit.WireInspectorIcon
	}
	if blk != nil && blk.Kind == kit.BlockKindGitChanges {
		return kit.DiffIcon
	}
	if blk != nil && blk.Kind == kit.BlockKindRightPanel {
		return kit.WSChangesPanelIcon
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := w.host.FindSession(blk.SessionID); ok {
			if sess.IsSubagent() {
				return w.host.SubagentProviderIcon(sess)
			}
			if sess.IsSideChat() {
				return kit.AgentSideChatIcon
			}
		}
		return kit.TerminalIcon
	}
	return kit.WorkspaceIcon
}

// paneSurfaceStyle returns the surface of a tiled pane. the reference app keeps the active
// pane lifted above the window base and steps an inactive split pane below it.
// In the Glass style both washes remain translucent with tightly matched
// transmission, so desktop and split-view backdrops scale together cleanly.
func (w *Controller) PaneSurfaceStyle(t *ui.Theme, p kit.Palette, isSingleInLayer, activePane bool) (bg ui.Color, fadeContent bool) {
	fadeMode := w.host.InterfacePrefs().FadeInactive
	if fadeMode == "" {
		fadeMode = "Surface & Content"
	}
	fadeSurface := !isSingleInLayer && !activePane && (fadeMode == "Surface & Content" || fadeMode == "Surface")
	fadeContent = !isSingleInLayer && !activePane && (fadeMode == "Surface & Content" || fadeMode == "Content")
	_, active, inactive, _ := w.host.MainSurfaces(t, p)
	if fadeSurface {
		return inactive, fadeContent
	}
	return active, fadeContent
}
