package main

import (
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

// openVideoPreview opens a video in the full-window lightbox / fullscreen
// overlay. When borrowed is non-nil it reuses the live player directly
// (preserving playback position, mute, and loop) and returns ownership on close.
func (a *app) openVideoPreview(
	title, path string,
	modTime time.Time,
	size int64,
	blockID, baseDir string,
	borrowed *ui.VideoPlayer,
	fromInline bool,
	fromFP *filePreviewPane,
) {
	if a.agent.mediaModals.videoPreview.open {
		a.closeVideoPreview()
	}
	if title == "" {
		title = filepath.Base(path)
	}
	a.agentStopAudioPlayback()
	if !fromInline {
		a.pauseInlineMarkdownVideo()
	}
	if fromFP == nil {
		a.pauseAllVideoPreviews()
	}

	vp := agentVideoPreview{
		open:           true,
		title:          title,
		path:           path,
		modTime:        modTime,
		size:           size,
		blockID:        blockID,
		baseDir:        baseDir,
		borrowedInline: fromInline && borrowed != nil,
		borrowedFP:     fromFP,
	}

	if borrowed != nil {
		vp.player = borrowed
		vp.muted = borrowed.Muted()
		vp.loop = borrowed.Loop()
		if !borrowed.Playing() && borrowed.Ready() {
			borrowed.Play()
		}
	} else if path != "" && a.winLifecycle.runtimeReady {
		player, err := video.Open(path)
		if err != nil {
			vp.errMsg = err.Error()
		} else {
			player.SetMuted(false)
			player.SetLoop(false)
			player.Play()
			vp.player = player
		}
	}

	a.agent.mediaModals.videoPreview = vp
	a.invalidateAllWindows()
}

func (a *app) closeVideoPreview() {
	st := &a.agent.mediaModals.videoPreview
	if !st.open && st.player == nil {
		return
	}
	if st.player != nil {
		if st.borrowedInline {
			// Sync mute/loop back to inline video state; keep inline player alive.
			a.agent.mediaModals.inlineVideo.muted = st.player.Muted()
			a.agent.mediaModals.inlineVideo.loop = st.player.Loop()
		} else if st.borrowedFP != nil {
			st.borrowedFP.mediaView.videoMuted = st.player.Muted()
			st.borrowedFP.mediaView.videoLoop = st.player.Loop()
		} else {
			st.player.Close()
		}
	}
	a.agent.mediaModals.videoPreview = agentVideoPreview{}
	a.invalidateAllWindows()
}

func (a *app) toggleVideoPreviewFullScreen() {
	if !a.agent.mediaModals.videoPreview.open {
		return
	}
	a.agent.mediaModals.videoPreview.fullscreen = !a.agent.mediaModals.videoPreview.fullscreen
	a.invalidateAllWindows()
}

func (a *app) agentVideoPreviewOverlay(c *ui.Context, t *ui.Theme, p uiPalette) {
	st := &a.agent.mediaModals.videoPreview
	if !st.open {
		return
	}
	tx := a.tx(c)
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	winW, winH := vp.WindowW, vp.WindowH
	safeTop, safeRight, hwBottom, safeLeft := vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft

	isFull := st.fullscreen
	var padTop, padRight, padBot, padLeft, panelW, panelH, panelRadius float32
	if isFull {
		padTop, padRight, padBot, padLeft = 0, 0, 0, 0
		panelW = max(float32(320), winW)
		panelH = max(float32(240), winH)
		panelRadius = 0
	} else {
		padLeft = max(float32(20), safeLeft+16)
		padRight = max(float32(20), safeRight+16)
		padTop = max(float32(20), safeTop+14)
		padBot = max(float32(20), hwBottom+14)
		availW := max(float32(320), float32(math.Floor(float64(winW-padLeft-padRight))))
		availH := max(float32(260), float32(math.Floor(float64(winH-padTop-padBot))))
		panelW = min(availW, max(float32(360), winW*0.86))
		panelH = min(availH, max(float32(280), winH*0.82))
		panelRadius = 12
	}

	white := ui.RGBA(255, 255, 255, 0.94)
	whiteMuted := ui.RGBA(255, 255, 255, 0.64)
	btnSize := a.touchControlSize(c, 28)
	disableMotion := a.agentMotionDisabled(c) || c.Instant()

	player := st.player
	ready := player != nil && player.Ready()
	buffering := player != nil && player.Buffering()
	playing := player != nil && player.Playing()
	var pos, dur time.Duration
	var muted, loop bool
	var playErr error
	var vw, vh int
	if player != nil {
		playErr = player.Err()
		pos = player.Position()
		dur = player.Duration()
		muted = player.Muted()
		loop = player.Loop()
		vw, vh = player.Size()
		if !ready || buffering {
			c.After(filePreviewVideoPollDelay)
		}
	}

	togglePlay := func() {
		if player == nil || !ready {
			return
		}
		if player.Playing() {
			player.Pause()
		} else {
			a.agentStopAudioPlayback()
			player.Play()
		}
		c.Services().Invalidate()
	}

	seekBy := func(delta time.Duration) {
		if player == nil || !ready || dur <= 0 {
			return
		}
		next := pos + delta
		if next < 0 {
			next = 0
		}
		if next > dur {
			next = dur
		}
		player.Seek(next)
		c.Services().Invalidate()
	}

	dialog := ui.DialogBase(c.Key("kong-video-preview"), &st.open, func(backdrop, panel ui.Element) {
		backdropAlpha := float32(0.84)
		if isFull {
			backdropAlpha = 1.0
		}
		backdrop.Background(ui.RGBA(0, 0, 0, backdropAlpha)).Center().
			Padding(padTop, padRight, padBot, padLeft)
		panel.Column().Width(panelW).Height(panelH).
			Radius(panelRadius).Clip().Background(ui.RGBA(8, 9, 13, 1)).
			Label(tx.MdVideoPreviewTitle())
		if !disableMotion {
			backdrop.Transition(ui.ElementTransition{
				Duration:     170 * time.Millisecond,
				ExitDuration: 120 * time.Millisecond,
				Ease:         motionEaseOut,
				Enter:        &ui.Motion{Opacity: 0},
				Exit:         &ui.Motion{Opacity: 0},
			})
			panelAnim := motionPopoverAnim(motionMode(a.motion))
			panel.Transition(ui.ElementTransition{
				Size:         true,
				Position:     true,
				Animation:    &panelAnim,
				ExitDuration: 130 * time.Millisecond,
				ExitEase:     motionEaseOut,
				Enter:        &ui.Motion{Scale: 0.94, Opacity: 0},
				Exit:         &ui.Motion{Scale: 0.96, Opacity: 0},
			})
		}
		if !isFull {
			panel.MaxWidthPercent(96).MaxHeightPercent(94).
				Border(0.75, ui.RGBA(255, 255, 255, 0.12)).
				Shadow(0, 24, 64, 0, ui.RGBA(0, 0, 0, 0.58))
		}

		// Keyboard shortcuts while the video lightbox is open.
		if st.open {
			panel.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputKeyDown {
					return false
				}
				switch ev.Key {
				case ui.KeySpace:
					togglePlay()
					return true
				case ui.KeyLeft:
					seekBy(-5 * time.Second)
					return true
				case ui.KeyRight:
					seekBy(5 * time.Second)
					return true
				case ui.KeyM:
					if player != nil {
						st.muted = !player.Muted()
						player.SetMuted(st.muted)
						c.Services().Invalidate()
					}
					return true
				case ui.KeyF:
					a.toggleVideoPreviewFullScreen()
					return true
				}
				return false
			})
		}

		panel.Children(func() {
			// Header bar: title, dimensions/size metadata, open in split, close.
			headPadTop := float32(8)
			headPadLeft := float32(12)
			headPadRight := float32(12)
			if isFull {
				headPadTop = max(float32(10), safeTop+6)
				headPadLeft = max(float32(16), safeLeft+12)
				headPadRight = max(float32(16), safeRight+12)
			}
			ui.Row(c.Key("kong-video-preview-head")).FillWidth().Padding(headPadTop, headPadRight, 8, headPadLeft).Gap(8).AlignItems(ui.Center).
				Background(ui.RGBA(14, 16, 22, 0.92)).BorderWidth(0, 0, 0.5, 0).BorderColor(ui.RGBA(255, 255, 255, 0.08)).
				Children(func() {
					fileVideoIcon.standardView(c, whiteMuted).Shrink(0)
					ui.Text(c, st.title).FontSize(12.5).FontWeight(500).TextColor(white).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					var metaParts []string
					if vw > 0 && vh > 0 {
						metaParts = append(metaParts, strconv.Itoa(vw)+"×"+strconv.Itoa(vh))
					}
					if st.size > 0 {
						metaParts = append(metaParts, formatByteSize(st.size))
					}
					if len(metaParts) > 0 {
						ui.Text(c, strings.Join(metaParts, " · ")).Font(a.monoFontFamily()).
							FontSize(11).TextColor(whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)
					}

					if st.path != "" && st.blockID != "" && st.borrowedFP == nil {
						imagePreviewControl(c, "kong-video-preview-split", tx.FilePreviewOpenSplit(), btnSize, btnSize, true, func() {
							pth, blk, base := st.path, st.blockID, st.baseDir
							a.closeVideoPreview()
							a.openFilePreviewFromBlock(blk, base, filePreviewTarget{Path: pth})
							c.Services().Invalidate()
						}).Children(func() { externalOpenIcon.standardView(c, whiteMuted) })
					}

					imagePreviewControl(c, "kong-video-preview-close", tx.AgentImagePreviewClose(), btnSize, btnSize, true,
						a.closeVideoPreview).Children(func() { closeIcon.standardView(c, whiteMuted) })
				})

			// Main cinema video stage.
			stage := ui.ButtonBase(c.Key("kong-video-preview-stage")).
				FillWidth().Grow(1).MinHeight(120).Clip().Background(ui.RGBA(6, 7, 10, 1)).
				Label(st.title)
			stage.OnClick(togglePlay)
			if stage.DoubleClicked() {
				a.toggleVideoPreviewFullScreen()
			}
			stage.Children(func() {
				if player == nil || playErr != nil {
					errText := st.errMsg
					if playErr != nil {
						errText = playErr.Error()
					}
					ui.Column(c).Fill().Center().Gap(10).Padding(20).Selectable().Children(func() {
						statusErrorIcon.standardView(c, p.Danger)
						ui.Text(c, tx.FilePreviewVideoError()).FontSize(13).FontWeight(500).TextColor(white)
						if errText != "" {
							ui.Text(c, displayHomeText(errText)).FontSize(11.5).TextColor(whiteMuted).MaxWidth(420)
						}
						if st.path != "" && a.winLifecycle.runtimeReady {
							openExt := ui.ButtonBase(c.Key("kong-video-preview-ext")).Height(28).Padding(0, 12).Radius(7).Center().
								Background(ui.RGBA(255, 255, 255, 0.12)).Border(0.5, ui.RGBA(255, 255, 255, 0.18)).
								Label(tx.FilePreviewOpenExternal())
							if openExt.Hovered() {
								openExt.Background(ui.RGBA(255, 255, 255, 0.18))
							}
							openExt.Children(func() {
								ui.Text(c, tx.FilePreviewOpenExternal()).FontSize(11.5).TextColor(white).SingleLine()
							})
							openExt.OnClick(func() {
								go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(st.path)
							})
						}
					})
					return
				}

				ui.Video(c, player).Fill().Fit(ui.Contain)
				if !ready || buffering {
					ui.Column(c).Absolute().Fill().Center().Gap(8).IgnoreInput(true).Children(func() {
						statusWorkingIcon.standardView(c, ui.RGBA(255, 255, 255, 0.86))
						lbl := tx.FilePreviewVideoLoading()
						if buffering {
							lbl = tx.FilePreviewVideoBuffering()
						}
						ui.Text(c, lbl).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.78)).SingleLine()
					})
				} else if !playing {
					ui.Box(c).Absolute().Fill().Center().IgnoreInput(true).Children(func() {
						badge := ui.Box(c.Key("kong-video-center-play")).Size(56, 56).Radius(28).Center().
							Background(ui.RGBA(12, 14, 20, 0.68)).Border(1, ui.RGBA(255, 255, 255, 0.24))
						if !disableMotion {
							badge.Transition(ui.ElementTransition{
								Duration:     140 * time.Millisecond,
								ExitDuration: 100 * time.Millisecond,
								Ease:         motionEaseOut,
								Enter:        &ui.Motion{Scale: 0.88, Opacity: 0},
								Exit:         &ui.Motion{Scale: 0.90, Opacity: 0},
							})
						}
						badge.Children(func() {
							agentPlayIcon.standardView(c, ui.RGBA(255, 255, 255, 0.96)).Translate(1, 0)
						})
					})
				}
			})

			// Bottom cinema playback control bar.
			if player != nil && playErr == nil {
				ui.Row(c.Key("kong-video-preview-controls")).FillWidth().Padding(10, 14).Gap(10).AlignItems(ui.Center).
					Background(ui.RGBA(16, 18, 24, 0.94)).BorderWidth(0.5, 0, 0, 0).BorderColor(ui.RGBA(255, 255, 255, 0.08)).
					Children(func() {
						playLabel := tx.FilePreviewVideoPlay()
						playIcon := agentPlayIcon
						if playing {
							playLabel = tx.FilePreviewVideoPause()
							playIcon = agentPauseIcon
						}
						playBg, playFg := p.Accent, p.AccentOnSolid
						if !ready {
							playBg, playFg = ui.RGBA(255, 255, 255, 0.14), whiteMuted
						}
						playBtn := ui.ButtonBase(c.Key("kong-video-preview-play")).
							Size(32, 32).Radius(16).Center().Shrink(0).
							Background(playBg).Label(playLabel).Tooltip(playLabel).Disabled(!ready)
						if ready {
							if playBtn.Pressed() {
								playBtn.Background(p.Accent.Alpha(0.84))
							} else if playBtn.Hovered() {
								playBtn.Background(p.Accent.Alpha(0.92))
							}
							applyInteractivePressScale(c, playBtn, 0.95, 0.92, disableMotion)
						}
						playBtn.Children(func() {
							iconEl := applyIconSwapTransition(c, playIcon.standardView(c, playFg))
							if !playing {
								iconEl.Translate(0.5, 0)
							}
						})
						playBtn.OnClick(togglePlay)

						ui.Text(c, formatMediaClock(pos)).Font(a.monoFontFamily()).FontSize(11).
							TextColor(whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)

						scrub := ui.ButtonBase(c.Key("kong-video-preview-scrub")).
							Grow(1).MinWidth(48).Height(22).Radius(6).
							Label(tx.FilePreviewVideoSeek()).Disabled(!ready || dur <= 0)
						// The exit transition can paint this scrubber after the element expires.
						showThumb := scrub.Hovered() || playing
						scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
							trackH := float32(4.5)
							ty := r.Y + (r.H-trackH)*0.5
							pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, ui.RGBA(255, 255, 255, 0.18), 2.25)
							var frac float32
							if dur > 0 {
								frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
							}
							if frac > 0 {
								pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2.25)
							}
							if showThumb {
								kx := r.X + r.W*frac - 5.5
								ky := r.Y + r.H*0.5 - 5.5
								pt.Fill(ui.Rect{X: kx, Y: ky, W: 11, H: 11}, p.Accent, 5.5)
							}
						})
						seekAtPointer := func() {
							if !ready || dur <= 0 {
								return
							}
							b := scrub.LayoutBounds()
							px, _, ok := scrub.PointerPosition()
							if !ok || b.W <= 0 {
								return
							}
							frac := max(0.0, min(1.0, float64(px)/float64(b.W)))
							player.Seek(time.Duration(float64(dur) * frac))
						}
						if _, _, held := scrub.Dragged(); held {
							seekAtPointer()
						}
						scrub.OnClick(seekAtPointer)

						ui.Text(c, formatMediaClock(dur)).Font(a.monoFontFamily()).FontSize(11).
							TextColor(whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)

						muteLabel := tx.FilePreviewVideoMute()
						muteIco := speakerLoudIcon
						if muted {
							muteLabel = tx.FilePreviewVideoUnmute()
							muteIco = speakerMutedIcon
						}
						muteBtn := imagePreviewControl(c, "kong-video-preview-mute", muteLabel, btnSize, btnSize, true, func() {
							st.muted = !player.Muted()
							player.SetMuted(st.muted)
						})
						if muted {
							muteBtn.Background(p.Accent.Alpha(0.24))
						}
						muteBtn.Children(func() { muteIco.standardView(c, white) })

						loopBtn := imagePreviewControl(c, "kong-video-preview-loop", tx.FilePreviewVideoLoop(), btnSize, btnSize, true, func() {
							st.loop = !player.Loop()
							player.SetLoop(st.loop)
						})
						if loop {
							loopBtn.Background(p.Accent.Alpha(0.24))
						}
						loopBtn.Children(func() { loopIcon.standardView(c, white) })

						fsIcon := rdFullScreenIcon
						fsTip := tx.RemoteDesktopFullScreen()
						if isFull {
							fsIcon = rdExitFullIcon
							fsTip = tx.RemoteDesktopExitFullScreen()
						}
						imagePreviewControl(c, "kong-video-preview-fs-bottom", fsTip, btnSize, btnSize, true,
							a.toggleVideoPreviewFullScreen).Children(func() { fsIcon.standardView(c, white) })
					})
			}
		})
	})
	if dialog.Dismissed() {
		a.closeVideoPreview()
	}
}
