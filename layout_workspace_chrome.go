package main

import (
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
	"kong/locales"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (a *app) workspaceLayoutView(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, h, shown float32) {
	tx := a.tx(c)
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return
	}

	// Layer Canvas: Tiled Layer (each leaf IS a top-level glass pane) + Floating Layers (overlay)
	canvasEl := ui.Box(c.Key("layer-canvas-" + win.ID)).Bind(&win.canvasHandle).Fill()
	canvasEl.Children(func() {
		var tiled *WindowLayer
		var floats []*WindowLayer
		for _, l := range win.Layers {
			if l.Kind == layerKindTiled {
				tiled = l
			} else {
				floats = append(floats, l)
			}
		}

		if tiled != nil {
			var tiledIDs []string
			collectLeafBlockIDs(tiled.Layout, &tiledIDs)
			tiledW := win.canvasHandle.Bounds(c).W
			if tiledW <= 0 {
				tiledW = a.estimatedCanvasWidth(c)
			}
			singleVisibleID := ""
			primaryID := a.phonePrimaryBlockID(win, tiled)
			if win.ZoomedBlockID != "" && slices.Contains(tiledIDs, win.ZoomedBlockID) {
				singleVisibleID = win.ZoomedBlockID
			} else if a.compactNavA.phoneWorkspace && len(tiledIDs) > 1 {
				if slices.Contains(tiledIDs, win.FocusedBlockID) {
					singleVisibleID = win.FocusedBlockID
				} else {
					singleVisibleID = tiledIDs[0]
				}
			} else if a.viewport.SlideOverInspector && len(tiledIDs) > 1 && primaryID != "" {
				a.ensureSecondaryInspectorVisible(win, tiledIDs, primaryID)
				singleVisibleID = primaryID
			}
			type phoneNavStackState struct {
				lastVisibleID string
				leavingID     string
				dir           int
				animating     bool
				primed        bool
			}
			nav := ui.Local(canvasEl, "phone-nav-stack-"+win.ID, func() phoneNavStackState {
				return phoneNavStackState{}
			})
			if singleVisibleID != "" {
				disableNavAnim := a.agentMotionDisabled(c) || c.Instant()
				paneW := max(1, tiledW)
				if a.compactNavA.phoneWorkspace && len(tiledIDs) > 1 && primaryID != "" {
					if nav.lastVisibleID != "" && nav.lastVisibleID != singleVisibleID {
						if !disableNavAnim && wl.Blocks[nav.lastVisibleID] != nil {
							nav.leavingID = nav.lastVisibleID
							if singleVisibleID == primaryID {
								nav.dir = -1
							} else {
								nav.dir = 1
								if a.useTouchUI(c) && a.viewport.KeyboardOpen {
									a.blurFocusedInputs(c)
								}
							}
							nav.animating = true
							nav.primed = false
							canvasEl.Jump("phone-nav-t-"+win.ID, 0)
						} else {
							if singleVisibleID != primaryID && a.useTouchUI(c) && a.viewport.KeyboardOpen {
								a.blurFocusedInputs(c)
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

				canSwipePopPane := a.useTouchUI(c) && a.compactNavA.phoneWorkspace && len(tiledIDs) > 1 && primaryID != "" && singleVisibleID != primaryID
				if blk := wl.Blocks[singleVisibleID]; blk != nil {
					if nav.animating {
						var navT float32
						if !nav.primed {
							nav.primed = true
							navT = canvasEl.Jump("phone-nav-t-"+win.ID, 0)
							c.AnimationFrame()
						} else {
							navT = canvasEl.AnimateTo("phone-nav-t-"+win.ID, 1, a.gestureNavAnim(c))
						}
						if navT >= 0.996 {
							nav.animating = false
							nav.leavingID = ""
						} else {
							leavingBlk := wl.Blocks[nav.leavingID]
							var underBlk, overBlk *UIBlock
							var underX, overX, scrimAlpha, shadowAlpha float32
							var overIgnore bool
							if nav.dir > 0 {
								// Pushing new secondary pane from right over primary.
								underBlk = leavingBlk
								overBlk = blk
								underX = -0.22 * paneW * navT
								overX = (1 - navT) * paneW
								scrimAlpha = 0.16 * navT
								shadowAlpha = 0.22 * (1 - 0.35*navT)
							} else {
								// Popping secondary pane off to right, revealing primary.
								underBlk = blk
								overBlk = leavingBlk
								underX = -0.22 * paneW * (1 - navT)
								overX = navT * paneW
								scrimAlpha = 0.16 * (1 - navT)
								shadowAlpha = 0.22 * (1 - navT)
								overIgnore = true
							}
							ui.Box(c.Key("phone-nav-under-"+underBlk.ID)).Absolute().Top(0).Left(0).Bottom(0).Width(paneW).
								ZIndex(0).Translate(underX, 0).IgnoreInput(nav.dir > 0).Children(func() {
								a.renderLeafBlock(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: tiled, h: h, shown: shown, availW: tiledW, isTopLeft: true, isTopRight: true, isTopRow: true, isSingleInLayer: len(tiledIDs) <= 1}, underBlk)
							})
							if scrimAlpha > 0.004 {
								ui.Box(c).Absolute().Fill().ZIndex(1).Background(ui.RGBA(0, 0, 0, scrimAlpha)).IgnoreInput(true)
							}
							ui.Box(c.Key("phone-nav-over-"+overBlk.ID)).Absolute().Top(0).Left(0).Bottom(0).Width(paneW).
								ZIndex(2).Translate(overX, 0).Background(p.Canvas).
								Shadow(-10, 0, 26, 0, ui.RGBA(0, 0, 0, shadowAlpha)).
								IgnoreInput(overIgnore).Children(func() {
								a.renderLeafBlock(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: tiled, h: h, shown: shown, availW: tiledW, isTopLeft: true, isTopRight: true, isTopRow: true, isSingleInLayer: len(tiledIDs) <= 1}, overBlk)
							})
							a.compactNavB.compactPanePopOffset = ui.Point{}
							goto afterTiledSinglePane
						}
					}
					if canSwipePopPane && !a.isMediaScrubberPreview(blk) {
						paneHost := ui.Box(c.Key("compact-pane-pop-" + singleVisibleID)).Fill().ZIndex(2).Background(p.Canvas)
						dragOpts := ui.DraggableOptions{
							Axis:      ui.Horizontal,
							Bounds:    &ui.Rect{W: paneW},
							Rigid:     true,
							Snap:      ui.Nearest(ui.Point{}, ui.Point{X: paneW}),
							Animation: a.gestureNavAnim(c),
						}
						// Panes with wide horizontal content (code, diffs, tabs, terminal) restrict
						// swipe-right-to-pop to a 28pt left-edge start zone on paneHost itself so
						// mid-screen horizontal panning never pops the pane, while taps, vertical
						// scrolling, and long-press text selection on the left margin pass through.
						edgeOnlyPop := blk.Kind != blockKindExplorer
						if edgeOnlyPop {
							edgeTop := max(float32(44), h)
							if blk.Kind == blockKindRightPanel {
								edgeTop = max(float32(88), h+44)
							}
							dragOpts.StartBounds = &ui.Rect{X: 0, Y: edgeTop, W: 28, H: 100000}
						}
						paneHost.Draggable(&a.compactNavB.compactPanePopOffset, dragOpts)
						dragX := paneHost.DragOffset().X
						draggingPop := paneHost.Dragging()
						transitioningPop := paneHost.Transitioning()
						if !draggingPop && a.compactNavB.compactPanePopOffset.X >= paneW*0.5 &&
							(disableNavAnim || !transitioningPop || dragX >= paneW*0.92) {
							a.compactNavB.compactPanePopOffset = ui.Point{}
							nav.lastVisibleID = primaryID
							nav.animating = false
							nav.leavingID = ""
							a.touchHapticLight(c)
							a.popToPrimaryPane()
							c.Invalidate()
							if primaryBlk := wl.Blocks[primaryID]; primaryBlk != nil {
								a.renderLeafBlock(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: tiled, h: h, shown: shown, availW: tiledW, isTopLeft: true, isTopRight: true, isTopRow: true, isSingleInLayer: len(tiledIDs) <= 1}, primaryBlk)
							}
						} else {
							if dragX > 0.5 {
								frac := max(float32(0), min(float32(1), dragX/paneW))
								paneHost.Shadow(-10, 0, 26, 0, ui.RGBA(0, 0, 0, 0.22*(1-frac)))
								if primaryBlk := wl.Blocks[primaryID]; primaryBlk != nil {
									parallaxX := -0.22 * max(float32(0), paneW-dragX)
									ui.Box(c.Key("compact-pane-underlay-"+primaryID)).Absolute().Top(0).Left(0).Bottom(0).Width(paneW).
										ZIndex(0).Translate(parallaxX, 0).IgnoreInput(true).Children(func() {
										a.renderLeafBlock(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: tiled, h: h, shown: shown, availW: tiledW, isTopLeft: true, isTopRight: true, isTopRow: true, isSingleInLayer: len(tiledIDs) <= 1}, primaryBlk)
									})
									scrimAlpha := 0.16 * (1 - frac)
									ui.Box(c).Absolute().Fill().ZIndex(1).Background(ui.RGBA(0, 0, 0, scrimAlpha)).IgnoreInput(true)
								}
							}
							paneHost.Children(func() {
								a.renderLeafBlock(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: tiled, h: h, shown: shown, availW: tiledW, isTopLeft: true, isTopRight: true, isTopRow: true, isSingleInLayer: len(tiledIDs) <= 1}, blk)
							})
						}
					} else {
						a.compactNavB.compactPanePopOffset = ui.Point{}
						topRightEdge := a.prefs.Interface.Layout != 2 || shown <= 0.01
						a.renderLeafBlock(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: tiled, h: h, shown: shown, availW: tiledW, isTopLeft: true, isTopRight: topRightEdge, isTopRow: true, isSingleInLayer: len(tiledIDs) <= 1}, blk)
					}
				}
			afterTiledSinglePane:
			} else {
				if a.compactNavA.phoneWorkspace && len(tiledIDs) == 1 {
					nav.lastVisibleID = tiledIDs[0]
				} else {
					nav.lastVisibleID = ""
				}
				nav.animating = false
				nav.leavingID = ""
				a.compactNavB.compactPanePopOffset = ui.Point{}
				topRightEdge := a.prefs.Interface.Layout != 2 || shown <= 0.01
				a.renderSplitNode(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: tiled, h: h, shown: shown, availW: tiledW, isTopLeft: true, isTopRight: topRightEdge, isTopRow: true, isSingleInLayer: len(tiledIDs) <= 1}, tiled.Layout)
			}

			if a.viewport.SlideOverInspector && len(tiledIDs) > 1 && win.ZoomedBlockID == "" && primaryID != "" {
				var secondaryIDs []string
				for _, id := range tiledIDs {
					if id != primaryID {
						secondaryIDs = append(secondaryIDs, id)
					}
				}
				if len(secondaryIDs) > 0 {
					inspOpen := a.isSlideOverInspectorOpen(win)
					if !inspOpen {
						a.compactNavB.compactSlideOverOffset = ui.Point{}
					}
					target := boolToFloat(inspOpen)
					mode := motionMode(a.motion)
					var inspProg float32
					if mode == motionOff || c.Preferences().ReduceMotion {
						inspProg = canvasEl.Jump("slideover-inspector-"+win.ID, target)
					} else {
						inspProg = canvasEl.AnimateTo("slideover-inspector-"+win.ID, target, sidebarAnimation(mode))
					}
					inspProg = max(0, min(inspProg, 1))
					if inspProg > 0.001 || inspOpen {
						secID := secondaryIDs[0]
						if slices.Contains(secondaryIDs, win.FocusedBlockID) {
							secID = win.FocusedBlockID
						}
						if secBlk := wl.Blocks[secID]; secBlk != nil {
							inspW := min(float32(480), max(float32(340), tiledW*0.62))
							inspW = min(inspW, max(float32(280), tiledW-24))
							scrim := ui.ButtonBase(c.Key("slideover-inspector-scrim-" + win.ID)).Absolute().Fill().ZIndex(18).
								Background(ui.RGBA(0, 0, 0, 0.28*inspProg)).AccessHidden(!inspOpen).IgnoreInput(!inspOpen)
							scrim.OnClick(func() {
								a.popToPrimaryPane()
								c.Invalidate()
							})
							if inspOpen {
								c.OnShortcut(0, ui.KeyEscape, func() {
									a.popToPrimaryPane()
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
								Shadow(-10, 0, 28, 0, ui.RGBA(0, 0, 0, 0.24*inspProg)).Clip().IgnoreInput(!inspOpen)
							if inspProg > 0.001 && inspProg < 0.999 {
								inspCol.Cache()
							}
							a.applyMobileOverlayPaneGlass(c, inspCol, inspSurf)
							dismissedBySwipe := false
							if inspOpen && a.useTouchUI(c) {
								inspCol.Draggable(&a.compactNavB.compactSlideOverOffset, ui.DraggableOptions{
									Axis:      ui.Horizontal,
									Bounds:    &ui.Rect{W: inspW},
									Rigid:     true,
									Snap:      ui.Nearest(ui.Point{}, ui.Point{X: inspW}),
									Animation: a.gestureNavAnim(c),
								})
								inspDragX := inspCol.DragOffset().X
								if !inspCol.Dragging() && a.compactNavB.compactSlideOverOffset.X >= inspW*0.5 &&
									(!inspCol.Transitioning() || inspDragX >= inspW*0.92) {
									a.compactNavB.compactSlideOverOffset = ui.Point{}
									a.touchHapticLight(c)
									a.popToPrimaryPane()
									canvasEl.Jump("slideover-inspector-"+win.ID, 0)
									scrim.Background(ui.RGBA(0, 0, 0, 0))
									inspCol.Opacity(0).Shadow(0, 0, 0, 0, ui.RGBA(0, 0, 0, 0))
									c.Invalidate()
									dismissedBySwipe = true
								} else if inspDragX > 0 {
									fade := max(float32(0), 1-inspDragX/max(1, inspW))
									scrim.Background(ui.RGBA(0, 0, 0, 0.28*inspProg*fade))
									inspCol.Shadow(-10, 0, 28, 0, ui.RGBA(0, 0, 0, 0.24*inspProg*fade))
								}
							}
							if !dismissedBySwipe {
								inspCol.Children(func() {
									a.renderLeafBlock(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: tiled, h: h, shown: shown, availW: inspW, isTopLeft: false, isTopRight: true, isTopRow: true, isSingleInLayer: false}, secBlk)
								})
							}
						}
					}
				}
			}
		}

		var minimized []*WindowLayer
		for z, fl := range floats {
			if fl.Minimized {
				minimized = append(minimized, fl)
				continue
			}
			a.renderFloatingLayer(c, t, p, m, wl, win, fl, 20+z)
		}

		if len(minimized) > 0 {
			ui.Row(c.Key("minimized-float-dock")).Absolute().Right(12).Bottom(12).Gap(6).ZIndex(100).Children(func() {
				for _, fl := range minimized {
					var ids []string
					collectLeafBlockIDs(fl.Layout, &ids)
					title := tx.LayoutLayerFloating()
					if len(ids) > 0 {
						if blk := wl.Blocks[ids[0]]; blk != nil {
							title = a.blockTitle(tx, blk)
						}
					}
					restoreLbl := tx.LayoutRestoreFloat(title)
					restoreH := workspaceControlSize(c, 26)
					restoreBtn := ui.ButtonBase(c.Key("restore-"+fl.ID)).
						Height(restoreH).Padding(0, 11).Radius(restoreH / 2).Center().Shrink(0).
						Label(restoreLbl)
					a.applyPillButtonSurface(restoreBtn, c, p, restoreH/2, false, a.pillMotionDisabled(c), 0.96)
					restoreBtn.Children(func() {
						ui.Text(c, restoreLbl).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
					})
					restoreBtn.OnClick(func() {
						fl.Minimized = false
						wl.bringLayerToFront(fl.ID)
					})
				}
			})
		}
	})
}

func (a *app) renderSplitNode(c *ui.Context, spec leafPaneRenderSpec, node *SplitNode) {
	if node == nil {
		return
	}
	t, p, wl := spec.t, spec.p, spec.wl
	availW, isTopLeft, isTopRight, isTopRow := spec.availW, spec.isTopLeft, spec.isTopRight, spec.isTopRow
	if node.BlockID != "" {
		if blk := wl.Blocks[node.BlockID]; blk != nil {
			a.renderLeafBlock(c, spec, blk)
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
	// padding, matching the measured the reference app window. Scope the split divider
	// tone via ui.Themed without altering the root background or child panes.
	splitTheme := *t
	splitTheme.Border = a.splitDividerColor(t.Dark, p)
	ui.Themed(c, &splitTheme).Fill().Background(ui.Color{}).Children(func() {
		firstFn := func() {
			ui.Themed(c, t).Fill().Background(ui.Color{}).Children(func() {
				firstSpec := spec
				firstSpec.availW = firstW
				firstSpec.isTopLeft = isTopLeft
				firstSpec.isTopRight = isTopRight && node.Direction == "vertical"
				firstSpec.isSingleInLayer = false
				a.renderSplitNode(c, firstSpec, node.First)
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
				a.renderSplitNode(c, secondSpec, node.Second)
			})
		}
		resetPct := float32(50)
		if a.prefs.Interface.GoldenSplits {
			resetPct = goldenSplitPct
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

func (a *app) renderFloatingLayer(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, wl *workspaceLayout, win *WorkspaceWindow, fl *WindowLayer, z int) {
	tx := a.tx(c)
	canvas := win.canvasHandle.Bounds(c)

	box := ui.Column(c.Key("float-box-"+fl.ID)).
		Bind(&fl.floatHandle).
		Absolute().
		ZIndex(z).
		Radius(m.FloatingRadius).
		Border(1, p.Rim).
		Shadow(0, 10, 24, 0, ui.RGBA(0, 0, 0, .22)).
		Clip()
	if a.compactNavA.phoneWorkspace {
		box.Left(4).Top(4).Right(4).Bottom(4)
	} else {
		box.LeftPercent(fl.Bounds[0] * 100).
			TopPercent(fl.Bounds[1] * 100).
			WidthPercent(fl.Bounds[2] * 100).
			HeightPercent(fl.Bounds[3] * 100)
	}
	if b := fl.floatHandle.Bounds(c); b.W > 0 {
		fl.lastBounds = b
	}
	floatW := fl.lastBounds.W
	if floatW <= 0 {
		cw := canvas.W
		if cw <= 0 {
			cw = 900
		}
		floatW = cw * fl.Bounds[2]
	}

	if a.material == 0 && a.prefs.Interface.GlassPanes {
		surf := a.agentSurfaces(t, p)
		box.Material(glass.Glass{Tint: surf.PopoverBg.Alpha(0.84), Clarity: 0.15})
	} else {
		box.Background(p.Pane)
	}

	boxHovered := box.Hovered()
	var floatIDs []string
	collectLeafBlockIDs(fl.Layout, &floatIDs)
	floatActive := c.WindowActive() && slices.Contains(floatIDs, win.FocusedBlockID)

	box.Children(func() {
		dragBarH := float32(30)
		if a.useTouchUI(c) {
			dragBarH = 38
		}
		dragBar := ui.Row(c.Key("float-drag-"+fl.ID)).Height(dragBarH).Shrink(0).Padding(0, 10).Gap(6).
			AlignItems(ui.Center).Background(p.SelectedInactive).Cursor(ui.CursorGrab)
		if dx, dy, held := dragBar.Dragged(); held && !a.compactNavA.phoneWorkspace && canvas.W > 0 && canvas.H > 0 {
			wl.bringLayerToFront(fl.ID)
			fl.Bounds[0] = min(1-fl.Bounds[2], max(0, fl.Bounds[0]+dx/canvas.W))
			fl.Bounds[1] = min(1-fl.Bounds[3], max(0, fl.Bounds[1]+dy/canvas.H))
		}
		dragBar.Children(func() {
			layerFloating.actionView(c, p.Muted)
			ui.Text(c, tx.LayoutLayerFloating()).FontSize(m.CaptionFont).TextColor(p.Muted)
			ui.Box(c).Grow(1)
			if floatActive || boxHovered || a.useTouchUI(c) {
				leafAction(c, p, p.Muted, "min-"+fl.ID, minimizeIcon, tx.LayoutMinimize(), func() {
					fl.Minimized = true
					if slices.Contains(floatIDs, win.FocusedBlockID) {
						for _, l := range win.Layers {
							if !l.Minimized {
								var ids []string
								collectLeafBlockIDs(l.Layout, &ids)
								if len(ids) > 0 {
									win.FocusedBlockID = ids[0]
									break
								}
							}
						}
					}
				})
				leafAction(c, p, p.Muted, "close-float-"+fl.ID, closeIcon, tx.LayoutClosePane(), func() {
					wl.closeFloatingLayer(fl.ID)
					a.syncAgentAttachments()
					a.recordWorkspaceNav()
				})
			}
		})
		ui.Box(c).Height(1).Shrink(0).Background(p.Border)
		ui.Box(c.Key("float-body-" + fl.ID)).Grow(1).MinHeight(0).Children(func() {
			if win.ZoomedBlockID != "" && slices.Contains(floatIDs, win.ZoomedBlockID) {
				if blk := wl.Blocks[win.ZoomedBlockID]; blk != nil {
					a.renderLeafBlock(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: fl, h: 0, shown: 1, availW: floatW, isTopLeft: false, isTopRight: false, isTopRow: false, isSingleInLayer: len(floatIDs) <= 1}, blk)
				}
			} else {
				a.renderSplitNode(c, leafPaneRenderSpec{t: t, p: p, m: m, wl: wl, win: win, layer: fl, h: 0, shown: 1, availW: floatW, isSingleInLayer: len(floatIDs) <= 1}, fl.Layout)
			}
		})
	})
}

func projectMonogram(name string) string {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "•"
	}
	parts := strings.FieldsFunc(clean, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == '/' || unicode.IsSpace(r)
	})
	if len(parts) >= 2 {
		r1, _ := utf8.DecodeRuneInString(parts[0])
		r2, _ := utf8.DecodeRuneInString(parts[1])
		if r1 != utf8.RuneError && r2 != utf8.RuneError && r1 < 0x80 && r2 < 0x80 {
			return strings.ToUpper(string(r1) + string(r2))
		}
	}
	runes := []rune(clean)
	if runes[0] >= 0x80 {
		return string(runes[0])
	}
	if len(runes) == 1 {
		return strings.ToUpper(string(runes[0]))
	}
	for _, r := range runes[1:] {
		if (r >= 'A' && r <= 'Z') || unicode.IsDigit(r) {
			return strings.ToUpper(string([]rune{runes[0], r}))
		}
	}
	if runes[1] < 0x80 {
		return strings.ToUpper(string(runes[:2]))
	}
	return strings.ToUpper(string(runes[0]))
}

func (a *app) reconcilePaneProjectPicker(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindAgentChat {
		return
	}
	pv := a.agent.panes[blk.ID]
	if pv == nil || pv.projectPickerVal == "" {
		return
	}
	picked := pv.projectPickerVal
	pv.projectPickerVal = ""
	if picked == "__add_project__" {
		a.agentOpenProjectPicker(blk.ID)
		return
	}
	if strings.HasPrefix(picked, "__add_remote_project__:") {
		sid := strings.TrimPrefix(picked, "__add_remote_project__:")
		a.openRemoteProjectPicker(sid, blk.ID)
		return
	}
	if picked == virtualCreationProjectID {
		if wl := a.ensureLayout(); wl != nil {
			if win := wl.activeWindow(); win != nil {
				win.FocusedBlockID = blk.ID
			}
		}
		a.openCreationSession(false)
		return
	}
	a.agentSelectProjectForPane(blk.ID, picked)
}

func (a *app) blockTitle(tx locales.Messages, blk *UIBlock) string {
	if blk != nil && blk.Kind == blockKindExplorer {
		return a.explorerRootLabel(blk, a.explorerRoot(blk))
	}
	if blk != nil && blk.Kind == blockKindFilePreview {
		if blk.TurnDiffSessionID != "" {
			return tx.AgentTurnDiffTitle()
		}
		if blk.FilePath != "" {
			return filepath.Base(blk.FilePath)
		}
		return tx.FilePreviewPaneTitle()
	}
	if blk != nil && blk.Kind == blockKindTerminal {
		return a.terminalBlockTitle(tx, blk)
	}
	if blk != nil && blk.Kind == blockKindSwarmBoard {
		return tx.SwarmBoardTitle()
	}
	if blk != nil && blk.Kind == blockKindOrchestrator {
		return tx.SchedOrcPaneTitle()
	}
	if blk != nil && blk.Kind == blockKindWireInspector {
		return tx.WireInspectorPaneTitle()
	}
	if blk != nil && blk.Kind == blockKindGitChanges {
		return tx.GitChangesPaneTitle()
	}
	if blk != nil && blk.Kind == blockKindRightPanel {
		return tx.WorkspaceToggleChangesTooltip()
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if title := strings.TrimSpace(sess.Title); title != "" {
				return title
			}
			if sess.IsSubagent() {
				return formatAgentSubagentSessionTitle(sess)
			}
			if sess.IsSideChat() {
				if sess.IsRetainedSideChat() {
					return tx.AgentSideChatBranch()
				}
				return tx.AgentSideChatFleeting()
			}
			return tx.AgentUntitledSession()
		}
	}
	return tx.AgentPaneTitle()
}

func (a *app) blockIcon(blk *UIBlock) iconRef {
	if blk != nil && blk.Kind == blockKindExplorer {
		return explorerIcon
	}
	if blk != nil && blk.Kind == blockKindFilePreview {
		if blk.TurnDiffSessionID != "" {
			return agentDiffIcon
		}
		return filePreviewIconForPath(blk.FilePath)
	}
	if blk != nil && blk.Kind == blockKindTerminal {
		return terminalIcon
	}
	if blk != nil && blk.Kind == blockKindSwarmBoard {
		return agentCollabIcon
	}
	if blk != nil && blk.Kind == blockKindOrchestrator {
		return agentPlanRunIcon
	}
	if blk != nil && blk.Kind == blockKindWireInspector {
		return wireInspectorIcon
	}
	if blk != nil && blk.Kind == blockKindGitChanges {
		return agentDiffIcon
	}
	if blk != nil && blk.Kind == blockKindRightPanel {
		return wsChangesPanelIcon
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if sess.IsSubagent() {
				return agentSubagentProviderIcon(sess.UserSelection.Model, sess.EffectiveEngine())
			}
			if sess.IsSideChat() {
				return agentSideChatIcon
			}
		}
		return terminalIcon
	}
	return workspaceIcon
}

// paneSurfaceStyle returns the surface of a tiled pane. the reference app keeps the active
// pane lifted above the window base and steps an inactive split pane below it.
// In the Glass style both washes remain translucent with tightly matched
// transmission, so desktop and split-view backdrops scale together cleanly.
func (a *app) paneSurfaceStyle(t *ui.Theme, p uiPalette, isSingleInLayer, activePane bool) (bg ui.Color, fadeContent bool) {
	fadeMode := a.prefs.Interface.FadeInactive
	if fadeMode == "" {
		fadeMode = "Surface & Content"
	}
	fadeSurface := !isSingleInLayer && !activePane && (fadeMode == "Surface & Content" || fadeMode == "Surface")
	fadeContent = !isSingleInLayer && !activePane && (fadeMode == "Surface & Content" || fadeMode == "Content")
	_, active, inactive, _ := a.mainSurfaces(t, p)
	if fadeSurface {
		return inactive, fadeContent
	}
	return active, fadeContent
}
