package main

import (
	"context"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

// openImagePreview shows an already loaded image over the workspace.
func (a *app) openImagePreview(label string, src ui.ImageSource, width, height int, size int64, gifData []byte) {
	a.openImagePreviewWithEditTarget(label, src, width, height, size, gifData, nil)
}

// openImagePreviewFromThumb opens the workspace lightbox immediately with the
// cached image and, if thumb is a downscaled remote preview, progressively
// upgrades to the full-resolution original in the background.
func (a *app) openImagePreviewFromThumb(label string, thumb *agentThumbEntry, editTarget *agentImageEditTarget) {
	if thumb == nil || !thumb.ok || thumb.src == nil {
		return
	}
	w, h := thumb.w, thumb.h
	if thumb.origW > 0 && thumb.origH > 0 {
		w, h = thumb.origW, thumb.origH
	}
	if w <= 0 || h <= 0 {
		iw, ih := ui.ImageSize(thumb.src)
		w, h = int(iw+0.5), int(ih+0.5)
	}
	a.openImagePreviewWithEditTarget(label, thumb.src, w, h, thumb.size, thumb.gifData, editTarget)
	if !thumb.isPreview || !a.runtimeReady || thumb.remoteSID == "" || thumb.remotePath == "" {
		return
	}
	client := a.serverClientFor(thumb.remoteSID)
	if client == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	previewSrc := thumb.src
	a.agent.imagePreview.cancelFullRes = cancel
	a.agent.imagePreview.upgradingFullRes = true
	sid, remotePath := thumb.remoteSID, thumb.remotePath
	go func() {
		res, err := readRemoteImagePreviewBytes(client, remotePath, filePreviewMaxImageSize, false)
		if err != nil || ctx.Err() != nil || len(res.data) == 0 || res.truncated {
			mygo.RunOnMain(func() {
				if a.agent.imagePreview.src == previewSrc {
					a.agent.imagePreview.upgradingFullRes = false
					a.invalidateAllWindows()
				}
			})
			return
		}
		fullSrc, decErr := decodeMarkdownImageBytes(filepath.Ext(remotePath), res.data)
		if decErr != nil || fullSrc == nil || ctx.Err() != nil {
			mygo.RunOnMain(func() {
				if a.agent.imagePreview.src == previewSrc {
					a.agent.imagePreview.upgradingFullRes = false
					a.invalidateAllWindows()
				}
			})
			return
		}
		fw, fh := ui.ImageSize(fullSrc)
		fullGIF := imagePreviewGIFData(res.data)
		mygo.RunOnMain(func() {
			if ctx.Err() != nil {
				return
			}
			// Cache the full-res bitmap on the thumb entry too so subsequent zooms are instant.
			if thumb.remoteSID == sid && thumb.remotePath == remotePath {
				thumb.src = fullSrc
				thumb.isPreview = false
				thumb.w = int(fw + 0.5)
				thumb.h = int(fh + 0.5)
				thumb.origW = thumb.w
				thumb.origH = thumb.h
				thumb.size = res.totalSize
				thumb.gifData = fullGIF
			}
			if a.agent.imagePreview.open && a.agent.imagePreview.src == previewSrc {
				a.agent.imagePreview.src = fullSrc
				a.agent.imagePreview.width = int(fw + 0.5)
				a.agent.imagePreview.height = int(fh + 0.5)
				if res.totalSize > 0 {
					a.agent.imagePreview.size = res.totalSize
				}
				a.agent.imagePreview.upgradingFullRes = false
				if len(fullGIF) > 0 && a.agent.imagePreview.gifPlayer == nil {
					a.loadImagePreviewGIF(fullGIF)
				}
				a.invalidateAllWindows()
			}
		})
	}()
}

func (a *app) openImagePreviewWithEditTarget(label string, src ui.ImageSource, width, height int, size int64, gifData []byte, editTarget *agentImageEditTarget) {
	if a.agent.imagePreview.src != nil {
		a.closeImagePreview()
	}
	a.agent.imagePreview = agentImagePreview{
		open:       true,
		src:        src,
		label:      label,
		width:      width,
		height:     height,
		size:       size,
		zoom:       1,
		editTarget: editTarget,
	}
	if len(gifData) != 0 {
		a.loadImagePreviewGIF(gifData)
	}
	a.invalidateAllWindows()
}

func imagePreviewGIFData(data []byte) []byte {
	if len(data) >= 6 && (string(data[:6]) == "GIF89a" || string(data[:6]) == "GIF87a") {
		return data
	}
	return nil
}

func newImagePreviewGIFPlayer(data []byte) *ui.VideoPlayer {
	decoder, err := ui.NewGIFDecoder(data)
	if err != nil {
		return nil
	}
	// A single-frame GIF is already displayed as a bitmap.
	if _, err := decoder.Next(); err != nil {
		return nil
	}
	if _, err := decoder.Next(); err != nil {
		return nil
	}
	if err := decoder.Rewind(); err != nil {
		return nil
	}
	player, err := ui.NewVideoPlayer(decoder)
	if err != nil {
		return nil
	}
	return player
}

func (a *app) loadImagePreviewGIF(data []byte) {
	ctx, cancel := context.WithCancel(context.Background())
	a.agent.imagePreview.cancelGIF = cancel
	publish := func(player *ui.VideoPlayer) {
		if ctx.Err() != nil {
			if player != nil {
				player.Close()
			}
			return
		}
		st := &a.agent.imagePreview
		st.cancelGIF = nil
		cancel()
		if player != nil {
			st.gifPlayer = player.SetLoop(true)
			st.width, st.height = player.Size()
			a.invalidateAllWindows()
		}
	}
	if !a.runtimeReady {
		publish(newImagePreviewGIFPlayer(data))
		return
	}
	go func() {
		player := newImagePreviewGIFPlayer(data)
		mygo.RunOnMain(func() { publish(player) })
	}()
}

// codexPreviewMedia opens the preview that fits an attachment: images over the
// chat wherever they come from, other files in the file preview pane, audio
// with nothing to open inline, and a remote URL in the browser.
func (a *app) agentPreviewMedia(blockID, projectRoot string, m agentsvc.MediaInput, label string) {
	a.agentPreviewMediaAt(a.agentMessageLocation(blockID, projectRoot), m, label)
}

func (a *app) agentPreviewMediaAt(location agentUserMessageLocation, m agentsvc.MediaInput, label string) {
	switch m.Kind {
	case agentsvc.MediaKindLocalImage, agentsvc.MediaKindImage:
		if thumb := a.agentLoadImageThumbForServer(location.serverID, agentMediaItemSource(m)); thumb != nil && thumb.ok && thumb.src != nil {
			a.openImagePreview(label, thumb.src, thumb.w, thumb.h, thumb.size, thumb.gifData)
			return
		}
	case agentsvc.MediaKindLocalAudio, agentsvc.MediaKindAudio:
		if m.Path == "" && !agentMediaIsHTTPURL(m.URL) {
			if src := agentMediaItemSource(m); strings.HasPrefix(strings.ToLower(src), "data:audio/") {
				a.agentToggleAudioPlayback(src)
				return
			}
		}
	}
	a.agentOpenMediaSource(location, m)
}

func (a *app) agentPreviewComposerMedia(blockID, projectRoot string, mediaIdx int, m agentsvc.MediaInput, label string) {
	location := a.agentMessageLocation(blockID, projectRoot)
	switch m.Kind {
	case agentsvc.MediaKindLocalImage, agentsvc.MediaKindImage:
		if thumb := a.agentLoadImageThumbForServer(location.serverID, agentMediaItemSource(m)); thumb != nil && thumb.ok && thumb.src != nil {
			target := &agentImageEditTarget{
				blockID:  blockID,
				mediaIdx: mediaIdx,
				serverID: location.serverID,
				media:    m,
			}
			a.openImagePreviewWithEditTarget(label, thumb.src, thumb.w, thumb.h, thumb.size, thumb.gifData, target)
			return
		}
	}
	a.agentPreviewMediaAt(location, m, label)
}

func (a *app) closeImagePreview() {
	st := &a.agent.imagePreview
	if st.cancelFullRes != nil {
		st.cancelFullRes()
	}
	if st.cancelGIF != nil {
		st.cancelGIF()
	}
	if st.gifPlayer != nil {
		st.gifPlayer.Close()
	}
	a.agent.imagePreview = agentImagePreview{}
	a.invalidateAllWindows()
}

type imagePreviewGeometry struct {
	width, height         float32
	viewWidth, viewHeight float32
}

func sizeImagePreview(width, height, maxW, maxH, fit, zoom float32) imagePreviewGeometry {
	imgW := max(1, float32(math.Round(float64(width*fit*zoom))))
	imgH := max(1, float32(math.Round(float64(height*fit*zoom))))
	return imagePreviewGeometry{
		width:      imgW,
		height:     imgH,
		viewWidth:  min(maxW, max(imgW, float32(math.Round(float64(width*fit))))),
		viewHeight: min(maxH, max(imgH, float32(math.Round(float64(height*fit))))),
	}
}

func imagePreviewControl(c *ui.Context, key, label string, width, height float32, enabled bool, action func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Size(width, height).Radius(8).Center().
		Label(label).Tooltip(label).Disabled(!enabled).OnClick(func() {
		playTouchHapticSelection(c)
		if action != nil {
			action()
		}
	})
	if btn.Pressed() {
		btn.Background(ui.RGBA(255, 255, 255, 0.20))
	} else if touchHover(c, btn) {
		btn.Background(ui.RGBA(255, 255, 255, 0.11))
	}
	if enabled {
		applyTouchPressScale(c, btn, 0.92, c.Preferences().ReduceMotion)
	}
	return btn
}

func (a *app) agentImagePreviewOverlay(c *ui.Context, t *ui.Theme, p uiPalette) {
	a.agentImagePreviewOverlayForWindow(c, t, p, false)
}

func (a *app) agentImagePreviewOverlayForWindow(c *ui.Context, t *ui.Theme, p uiPalette, inSettingsWindow bool) {
	st := &a.agent.imagePreview
	if !st.open || st.src == nil {
		return
	}
	bothOpen := a.win != nil && !a.win.IsDestroyed() && a.settingsWin != nil && !a.settingsWin.IsDestroyed()
	if bothOpen && st.inSettingsWindow != inSettingsWindow {
		return
	}
	if !bothOpen && inSettingsWindow && !st.inSettingsWindow {
		return
	}
	tx := a.tx(c)

	winW, winH := c.Size()
	maxW := max(float32(200), float32(math.Floor(float64(winW-96))))
	maxH := max(float32(160), float32(math.Floor(float64(winH-140))))
	iw, ih := float32(st.width), float32(st.height)
	if iw <= 0 || ih <= 0 {
		iw, ih = ui.ImageSize(st.src)
	}
	if iw <= 0 || ih <= 0 {
		iw, ih = 320, 240
	}
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	winW, winH = vp.WindowW, vp.WindowH
	safeTop, safeRight, hwBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft
	maxW = max(float32(220), winW-safeLeft-safeRight-32)
	maxH = max(float32(200), winH-safeTop-hwBottom-96)
	fit := min(1, maxW/iw, maxH/ih)
	const minZoom, step = 0.25, 1.25
	maxZoom := max(4, 2/fit)
	zoom := min(maxZoom, max(minZoom, st.zoom))
	g := sizeImagePreview(iw, ih, maxW, maxH, fit, zoom)
	panelW := min(max(g.viewWidth, 240), max(240, winW-safeLeft-safeRight-24))
	setZoomAt := func(next, anchorX, anchorY float32, hasAnchor bool) {
		next = min(maxZoom, max(minZoom, next))
		if next == zoom {
			return
		}
		target := sizeImagePreview(iw, ih, maxW, maxH, fit, next)
		x := float32(0.5)
		y := float32(0.5)
		if hasAnchor && g.width > 0 && g.height > 0 {
			offX := max(float32(0), (g.viewWidth-g.width)/2)
			offY := max(float32(0), (g.viewHeight-g.height)/2)
			x = max(0, min(1, (st.scroll.X+anchorX-offX)/g.width))
			y = max(0, min(1, (st.scroll.Y+anchorY-offY)/g.height))
			offNewX := max(float32(0), (target.viewWidth-target.width)/2)
			offNewY := max(float32(0), (target.viewHeight-target.height)/2)
			st.scroll.X = min(max(0, target.width-target.viewWidth), max(0, x*target.width-(anchorX-offNewX)))
			st.scroll.Y = min(max(0, target.height-target.viewHeight), max(0, y*target.height-(anchorY-offNewY)))
		} else {
			x = (st.scroll.X + min(g.viewWidth, g.width)/2) / g.width
			y = (st.scroll.Y + min(g.viewHeight, g.height)/2) / g.height
			st.scroll.X = min(max(0, target.width-target.viewWidth), max(0, x*target.width-target.viewWidth/2))
			st.scroll.Y = min(max(0, target.height-target.viewHeight), max(0, y*target.height-target.viewHeight/2))
		}
		st.zoom = next
		a.invalidateAllWindows()
	}
	setZoom := func(next float32) {
		setZoomAt(next, 0, 0, false)
	}

	white := ui.RGBA(255, 255, 255, 0.94)
	whiteMuted := ui.RGBA(255, 255, 255, 0.62)
	btnSize := a.touchControlSize(c, 24)
	fitBtnW := max(float32(48), btnSize)
	type imgDragState struct {
		offset      ui.Point
		prevOpen    bool
		enterPrimed bool
	}
	dragSt := ui.Local(c.Root(), "codex-img-drag", func() imgDragState { return imgDragState{} })
	disableMotion := a.agentMotionDisabled(c) || c.Instant()

	dialog := ui.DialogBase(c.Key("codex-image-preview"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.80)).Center().
			Padding(max(16, safeTop+8), max(16, safeRight+8), max(16, hwBottom+8), max(16, safeLeft+8))
		panel.Column().Width(panelW).MaxWidthPercent(96).Gap(10).AlignItems(ui.Center).
			Label(tx.AgentImagePreviewTitle())
		if !st.open {
			dragSt.offset = ui.Point{}
			dragSt.prevOpen = false
			dragSt.enterPrimed = false
			if st.src == nil && st.gifPlayer == nil {
				backdrop.Background(ui.RGBA(0, 0, 0, 0))
				panel.Opacity(0)
				return
			}
			if !disableMotion {
				backdrop.Transition(ui.ElementTransition{
					ExitDuration: 130 * time.Millisecond,
					ExitEase:     motionEaseOut,
					Exit:         &ui.Motion{Opacity: 0},
				})
				panel.Transition(ui.ElementTransition{
					ExitDuration: 130 * time.Millisecond,
					ExitEase:     motionEaseOut,
					Exit:         &ui.Motion{Scale: 0.94, Opacity: 0},
				})
			}
		} else {
			panelMounted := ui.Local(panel, "img-panel-mounted", func() bool { return false })
			if !*panelMounted {
				*panelMounted = true
				dragSt.prevOpen = false
				dragSt.enterPrimed = false
			}
			if !dragSt.prevOpen {
				dragSt.prevOpen = true
				dragSt.offset = ui.Point{}
				dragSt.enterPrimed = disableMotion
				if !disableMotion {
					panel.Jump("img-enter", 0)
					c.AnimationFrame()
				} else {
					panel.Jump("img-enter", 1)
				}
			}
			var enterProg float32 = 1
			if disableMotion {
				enterProg = panel.Jump("img-enter", 1)
				dragSt.enterPrimed = true
			} else if !dragSt.enterPrimed {
				enterProg = 0
				dragSt.enterPrimed = true
				c.AnimationFrame()
			} else {
				enterProg = panel.AnimateTo("img-enter", 1, a.gestureSheetAnim(c))
			}
			enterProg = max(0, min(1, enterProg))

			const dismissDist = float32(120)
			dismissTarget := max(float32(180), min(float32(340), winH*0.38))
			var dragFrac float32
			if zoom <= 1.02 {
				dragOpts := ui.DraggableOptions{
					Axis:   ui.Vertical,
					Bounds: &ui.Rect{Y: -dismissTarget * 1.2, H: dismissTarget * 2.4},
					Snap: func(pt ui.Point) ui.Point {
						if pt.Y <= -dismissDist*0.5 {
							return ui.Point{Y: -dismissTarget}
						}
						if pt.Y >= dismissDist*0.5 {
							return ui.Point{Y: dismissTarget}
						}
						return ui.Point{}
					},
					Animation: a.gestureSheetAnim(c),
				}
				panel.Draggable(&dragSt.offset, dragOpts)
				shownY := panel.DragOffset().Y
				absShownY := max(shownY, -shownY)
				absOffY := max(dragSt.offset.Y, -dragSt.offset.Y)
				if !panel.Dragging() && absOffY >= dismissTarget*0.5 &&
					(disableMotion || !panel.Transitioning() || absShownY >= dismissTarget*0.86) {
					dragSt.offset = ui.Point{}
					dragSt.prevOpen = false
					dragSt.enterPrimed = false
					backdrop.Background(ui.RGBA(0, 0, 0, 0)).Transition(ui.ElementTransition{Duration: -1})
					panel.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
					a.touchHapticLight(c)
					a.closeImagePreview()
					return
				}
				dragFrac = max(float32(0), min(float32(1), absShownY/dismissTarget))
			} else {
				dragSt.offset = ui.Point{}
			}
			backdrop.Background(ui.RGBA(0, 0, 0, 0.80*enterProg*(1-dragFrac*0.85)))
			if !disableMotion {
				backdrop.Transition(ui.ElementTransition{
					ExitDuration: 130 * time.Millisecond,
					ExitEase:     motionEaseOut,
					Exit:         &ui.Motion{Opacity: 0},
				})
				panel.Transition(ui.ElementTransition{
					ExitDuration: 130 * time.Millisecond,
					ExitEase:     motionEaseOut,
					Exit:         &ui.Motion{Scale: 0.94, Opacity: 0},
				})
				enterScale := 0.92 + 0.08*enterProg
				dragScale := 1 - 0.14*dragFrac
				totalScale := enterScale * dragScale
				if totalScale < 0.999 {
					panel.Scale(totalScale, totalScale)
				}
				if enterProg < 0.999 {
					panel.Opacity(enterProg)
				}
			}
		}

		panel.Children(func() {
			ui.Row(c.Key("codex-image-preview-head")).Width(panelW).Justify(ui.End).Children(func() {
				ui.Row(c).Padding(3).Radius(10).Gap(2).AlignItems(ui.Center).
					Background(ui.RGBA(18, 18, 22, 0.72)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).Children(func() {
					if st.editTarget != nil {
						tgt := *st.editTarget
						lbl := st.label
						editBtn := ui.ButtonBase(c.Key("codex-image-preview-edit")).
							Height(btnSize).Padding(0, 8).Radius(8).Gap(5).AlignItems(ui.Center).
							Label(tx.AgentImageEdit()).Tooltip(tx.AgentImageEdit()).OnClick(func() {
							playTouchHapticSelection(c)
							a.closeImagePreview()
							if tgt.feedbackAttID != "" {
								a.openImageEditorForFeedbackAttachment(tgt.feedbackAttID)
							} else {
								a.openImageEditorForComposer(tgt.blockID, tgt.mediaIdx, tgt.media, lbl)
							}
						})
						if editBtn.Pressed() {
							editBtn.Background(ui.RGBA(255, 255, 255, 0.22))
						} else if touchHover(c, editBtn) {
							editBtn.Background(ui.RGBA(255, 255, 255, 0.12))
						}
						applyTouchPressScale(c, editBtn, 0.94, disableMotion)
						editBtn.Children(func() {
							wsEditIcon.standardView(c, white)
							ui.Text(c, tx.AgentImageEditAction()).FontSize(11.5).FontWeight(500).TextColor(white).SingleLine()
						})
						ui.Box(c).Size(1, max(12, btnSize-10)).Background(ui.RGBA(255, 255, 255, 0.14)).Shrink(0)
					}
					imagePreviewControl(c, "codex-image-preview-zoom-out", tx.AgentImagePreviewZoomOut(), btnSize, btnSize, zoom > minZoom,
						func() { setZoom(zoom / step) }).Children(func() { minimizeIcon.standardView(c, white) })
					imagePreviewControl(c, "codex-image-preview-fit", tx.AgentImagePreviewFit(), fitBtnW, btnSize, zoom != 1,
						func() { setZoom(1) }).Children(func() {
						applyNumericRollTransition(c, ui.Text(c, strconv.Itoa(max(1, int(math.Round(float64(fit*zoom*100)))))+"%").
							FontSize(11).TextColor(white).FontFeatures("tnum").SingleLine(), false)
					})
					imagePreviewControl(c, "codex-image-preview-zoom-in", tx.AgentImagePreviewZoomIn(), btnSize, btnSize, zoom < maxZoom,
						func() { setZoom(zoom * step) }).Children(func() { newTabIcon.standardView(c, white) })
					imagePreviewControl(c, "codex-image-preview-close", tx.AgentImagePreviewClose(), btnSize, btnSize, true,
						a.closeImagePreview).Children(func() { closeIcon.standardView(c, whiteMuted) })
				})
			})

			picture := func() {
				var img ui.Element
				if st.gifPlayer != nil {
					img = ui.Video(c, st.gifPlayer)
				} else {
					img = ui.Image(c, st.src)
				}
				img.Size(g.width, g.height).Shrink(0).Fit(ui.Contain).Radius(10).Label(st.label).
					Border(0.5, ui.RGBA(255, 255, 255, 0.10)).Shadow(0, 22, 60, 0, ui.RGBA(0, 0, 0, 0.50))
			}
			var viewWrap ui.Element
			if g.width > g.viewWidth || g.height > g.viewHeight {
				viewWrap = ui.ScrollBoth(c.Key("codex-image-preview-scroll")).Size(g.viewWidth, g.viewHeight).
					Radius(10).Clip().TrackScroll(&st.scroll).Children(func() {
					ui.Box(c).Size(max(g.width, g.viewWidth), max(g.height, g.viewHeight)).Center().Children(picture)
				})
			} else {
				viewWrap = ui.Box(c.Key("codex-image-preview-frame")).Size(g.viewWidth, g.viewHeight).Center().Children(picture)
			}
			viewWrap.HandleInput(func(ev ui.InputEvent) bool {
				switch ev.Kind {
				case ui.InputZoom:
					scale := ev.Scale
					if scale > 0 {
						setZoomAt(zoom*scale, ev.X, ev.Y, true)
					}
					return true
				case ui.InputPointerDown:
					if ev.Button == 0 && ev.Clicks == 2 {
						a.touchHapticSelection(c)
						if zoom > 1.05 {
							setZoomAt(1, ev.X, ev.Y, true)
						} else {
							setZoomAt(min(maxZoom, 2.0), ev.X, ev.Y, true)
						}
						return true
					}
				}
				return false
			})
			if viewWrap.DoubleClicked() {
				px, py, ok := viewWrap.PointerPosition()
				a.touchHapticSelection(c)
				if zoom > 1.05 {
					setZoomAt(1, px, py, ok)
				} else {
					setZoomAt(min(maxZoom, 2.0), px, py, ok)
				}
			}

			ui.Row(c.Key("codex-image-preview-caption")).Gap(7).AlignItems(ui.Center).
				MaxWidth(panelW).Padding(4, 10).Radius(8).
				Background(ui.RGBA(0, 0, 0, 0.46)).
				Border(0.5, ui.RGBA(255, 255, 255, 0.08)).Children(func() {
				ui.Text(c, st.label).FontSize(11.5).FontWeight(500).TextColor(white).
					MaxWidth(max(float32(120), panelW-170)).SingleLine().Ellipsis("…")
				if st.width > 0 && st.height > 0 {
					ui.Text(c, tx.AgentImagePreviewSize(strconv.Itoa(st.width), strconv.Itoa(st.height))).
						FontSize(11).TextColor(whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)
				}
				if st.size > 0 {
					ui.Text(c, "·").FontSize(11).TextColor(whiteMuted).Shrink(0)
					ui.Text(c, formatByteSize(st.size)).FontSize(11).TextColor(whiteMuted).
						FontFeatures("tnum").SingleLine().Shrink(0)
				}
			})
		})
	})
	if dialog.Dismissed() {
		a.closeImagePreview()
	}
}

func resolveMarkdownImageCandidates(rawURL, baseDir string) []string {
	return resolveMarkdownImageCandidatesForFS(rawURL, baseDir, false)
}

func resolveMarkdownImageCandidatesForFS(rawURL, baseDir string, remoteFS bool) []string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil
	}
	resolveOne := func(rawPath string) string {
		p := filepath.FromSlash(strings.TrimSpace(rawPath))
		if p == "" {
			return ""
		}
		if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
			if remoteFS {
				suffix := strings.TrimLeft(p[2:], `/\`)
				if suffix == "" {
					return ""
				}
				return "~/" + filepath.ToSlash(filepath.Clean(suffix))
			}
			p = expandHomePath(p)
		} else if !remoteFS {
			p = expandHomePath(p)
		}
		if p == "" {
			return ""
		}
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		if strings.TrimSpace(baseDir) != "" {
			return filepath.Clean(filepath.Join(baseDir, p))
		}
		return ""
	}

	var rawCandidates []string
	if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "file:") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return nil
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return nil
		}
		p := u.Path
		if p == "" {
			p = u.Opaque
			if strings.Contains(p, "%") {
				if unescaped, uerr := url.PathUnescape(p); uerr == nil && unescaped != "" {
					p = unescaped
				}
			}
		}
		if p != "" {
			rawCandidates = append(rawCandidates, p)
		}
	} else {
		if hasNonFileURLScheme(trimmed) || strings.HasPrefix(trimmed, "//") {
			return nil
		}
		rawCandidates = append(rawCandidates, trimmed)
		if strings.Contains(trimmed, "%") {
			if unescaped, err := url.PathUnescape(trimmed); err == nil && unescaped != trimmed {
				rawCandidates = append(rawCandidates, unescaped)
			}
		}
	}

	out := make([]string, 0, len(rawCandidates))
	for _, rc := range rawCandidates {
		resolved := resolveOne(rc)
		if resolved == "" || !isImageFileExt(resolved) {
			continue
		}
		dup := false
		for _, prev := range out {
			if prev == resolved {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, resolved)
		}
	}
	return out
}

func decodeMarkdownImageBytes(ext string, data []byte) (ui.ImageSource, error) {
	if strings.EqualFold(ext, ".svg") {
		return ui.ParseSVG(data)
	}
	return ui.DecodeBitmap(data)
}

func (a *app) newMarkdownImageLoader(serverID string, localClient *kongd.Client, baseDir string, remoteFS bool) func(string) (ui.ImageSource, error) {
	sid := normalizeServerID(serverID)
	return func(rawURL string) (ui.ImageSource, error) {
		trimmed := strings.TrimSpace(rawURL)
		if trimmed == "" {
			return nil, os.ErrNotExist
		}
		if len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:image/") {
			_, ext, isImg, _, data, ok := decodeAgentDataURI(trimmed)
			if !ok || !isImg || len(data) == 0 || int64(len(data)) > filePreviewMaxImageSize {
				return nil, os.ErrNotExist
			}
			return decodeMarkdownImageBytes(ext, data)
		}
		candidates := resolveMarkdownImageCandidatesForFS(trimmed, baseDir, remoteFS)
		if len(candidates) == 0 {
			return nil, os.ErrNotExist
		}
		if remoteFS {
			client := a.serverClientFor(sid)
			if client == nil && sid == localServerID {
				client = localClient
			}
			if client == nil {
				return nil, os.ErrNotExist
			}
			for _, pth := range candidates {
				data, totalSize, truncated, _, err := readRemoteImageBytes(client, pth, filePreviewMaxImageSize)
				if err == nil && !truncated && totalSize <= filePreviewMaxImageSize && len(data) > 0 {
					return decodeMarkdownImageBytes(filepath.Ext(pth), data)
				}
			}
			return nil, os.ErrNotExist
		}
		for _, pth := range candidates {
			info, err := os.Stat(pth)
			if err != nil || info.IsDir() || info.Size() > filePreviewMaxImageSize {
				continue
			}
			data, err := os.ReadFile(pth)
			if err != nil {
				continue
			}
			return decodeMarkdownImageBytes(filepath.Ext(pth), data)
		}
		return nil, os.ErrNotExist
	}
}
