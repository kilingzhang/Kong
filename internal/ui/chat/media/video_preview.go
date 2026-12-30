package media

import (
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// VideoPreviewState holds state for the workspace video lightbox/fullscreen modal.
type VideoPreviewState struct {
	Open           bool
	Title          string
	Path           string
	modTime        time.Time
	size           int64
	blockID        string
	baseDir        string
	Player         *ui.VideoPlayer
	BorrowedInline bool
	BorrowedReturn func(muted, loop bool)
	waitDetail     func(tx locales.Messages) string
	loaded         func() []kit.LoadedPart
	Fullscreen     bool
	errMsg         string
	Muted          bool
	Loop           bool
	swipe          ui.Point // a finger's swipe back from it
}

// OpenVideoPreview opens a video in the full-window lightbox / fullscreen overlay.
func (ctr *Controller) OpenVideoPreview(opts VideoPreviewOpenOpts) {
	if ctr == nil {
		return
	}
	title, path, modTime, size, blockID, baseDir, borrowed, fromInline, borrowedReturn :=
		opts.Title, opts.Path, opts.ModTime, opts.Size, opts.BlockID, opts.BaseDir, opts.Borrowed, opts.FromInline, opts.BorrowedReturn
	if ctr.VideoPreview.Open {
		ctr.CloseVideoPreview()
	}
	if title == "" {
		title = filepath.Base(path)
	}
	if ctr.host != nil {
		ctr.host.StopAudioPlayback()
		if !fromInline {
			ctr.host.PauseInlineMarkdownVideo()
		}
		if borrowedReturn == nil {
			ctr.host.PauseExplorerVideoPreviews()
		}
	}

	vp := VideoPreviewState{
		Open:           true,
		Title:          title,
		Path:           path,
		modTime:        modTime,
		size:           size,
		blockID:        blockID,
		baseDir:        baseDir,
		BorrowedInline: fromInline && borrowed != nil,
		BorrowedReturn: borrowedReturn,
		waitDetail:     opts.WaitDetail,
		loaded:         opts.Loaded,
	}

	if borrowed != nil {
		vp.Player = borrowed
		vp.Muted = borrowed.Muted()
		vp.Loop = borrowed.Loop()
		if !borrowed.Playing() && borrowed.Ready() {
			borrowed.Play()
		}
	} else if path != "" && ctr.host != nil && ctr.host.IsRuntimeReady() {
		player, err := kit.OpenVideo(path)
		if err != nil {
			vp.errMsg = err.Error()
		} else {
			player.SetMuted(false)
			player.SetLoop(false)
			player.Play()
			vp.Player = player
		}
	}

	ctr.VideoPreview = vp
	ctr.invalidateAll()
}

// CloseVideoPreview dismisses the video lightbox and returns or closes the underlying player.
func (ctr *Controller) CloseVideoPreview() {
	if ctr == nil {
		return
	}
	st := &ctr.VideoPreview
	if !st.Open && st.Player == nil {
		return
	}
	if st.Player != nil {
		if st.BorrowedInline {
			if ctr.host != nil {
				ctr.host.SyncInlineVideoState(st.Player.Muted(), st.Player.Loop())
			}
		} else if st.BorrowedReturn != nil {
			st.BorrowedReturn(st.Player.Muted(), st.Player.Loop())
		} else {
			st.Player.Close()
		}
	}
	ctr.VideoPreview = VideoPreviewState{}
	ctr.invalidateAll()
}

func (ctr *Controller) toggleVideoPreviewFullScreen() {
	if !ctr.VideoPreview.Open {
		return
	}
	ctr.VideoPreview.Fullscreen = !ctr.VideoPreview.Fullscreen
	ctr.invalidateAll()
}

func (ctr *Controller) configureVideoDialog(
	c *ui.Context,
	backdrop ui.Element,
	panel ui.Element,
	togglePlay func(),
	seekBy func(time.Duration),
) (left bool) {
	st := &ctr.VideoPreview
	tx := ctr.host.Tx(c)
	vp := ctr.host.Viewport(c)
	winW, winH := vp.WindowW, vp.WindowH
	isFull := st.Fullscreen
	var padTop, padRight, padBot, padLeft, panelW, panelH, panelRadius float32
	if isFull {
		panelW = max(float32(320), winW)
		panelH = max(float32(240), winH)
	} else {
		padLeft = max(float32(20), vp.SafeLeft+16)
		padRight = max(float32(20), vp.SafeRight+16)
		padTop = max(float32(20), vp.SafeTop+14)
		padBot = max(float32(20), vp.HWBottom+14)
		availW := max(float32(320), float32(math.Floor(float64(winW-padLeft-padRight))))
		availH := max(float32(260), float32(math.Floor(float64(winH-padTop-padBot))))
		panelW = min(availW, max(float32(360), winW*0.86))
		panelH = min(availH, max(float32(280), winH*0.82))
		panelRadius = 12
	}
	backdropAlpha := float32(0.84)
	if isFull {
		backdropAlpha = 1.0
	}
	backdrop.Background(ui.RGBA(0, 0, 0, backdropAlpha)).Center().Padding(padTop, padRight, padBot, padLeft)
	panel.Column().Width(panelW).Height(panelH).Radius(panelRadius).Clip().
		Background(ui.RGBA(8, 9, 13, 1)).Label(tx.MdVideoPreviewTitle())
	disableMotion := ctr.host.MotionDisabled(c) || c.Instant()
	if !disableMotion {
		backdrop.Transition(ui.ElementTransition{
			Duration: 170 * time.Millisecond, ExitDuration: 120 * time.Millisecond, Ease: kit.MotionEaseOut,
			Enter: &ui.Motion{Opacity: 0}, Exit: &ui.Motion{Opacity: 0},
		})
		panelAnim := kit.MotionPopoverAnim(ctr.host.MotionMode())
		panel.Transition(ui.ElementTransition{
			Size: true, Position: true, Animation: &panelAnim,
			ExitDuration: 130 * time.Millisecond, ExitEase: kit.MotionEaseOut,
			Enter: &ui.Motion{Scale: 0.94, Opacity: 0}, Exit: &ui.Motion{Scale: 0.96, Opacity: 0},
		})
	}
	if !isFull {
		panel.MaxWidthPercent(96).MaxHeightPercent(94).
			Border(0.75, ui.RGBA(255, 255, 255, 0.12)).
			Shadow(0, 24, 64, 0, ui.RGBA(0, 0, 0, 0.58))
	}
	left = kit.BackSwipe{Offset: &st.swipe}.FollowOver(c, backdrop, panel, backdropAlpha)
	if st.Open {
		player := st.Player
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
					st.Muted = !player.Muted()
					player.SetMuted(st.Muted)
					c.Services().Invalidate()
				}
				return true
			case ui.KeyF:
				ctr.toggleVideoPreviewFullScreen()
				return true
			}
			return false
		})
	}
	return left
}

func (ctr *Controller) renderVideoHeader(c *ui.Context, tx locales.Messages) {
	st := &ctr.VideoPreview
	vp := ctr.host.Viewport(c)
	white := ui.RGBA(255, 255, 255, 0.94)
	whiteMuted := ui.RGBA(255, 255, 255, 0.64)
	btnSize := ctr.host.TouchControlSize(c, 28)
	headPadTop, headPadLeft, headPadRight := float32(8), float32(12), float32(12)
	if st.Fullscreen {
		headPadTop = max(float32(10), vp.SafeTop+6)
		headPadLeft = max(float32(16), vp.SafeLeft+12)
		headPadRight = max(float32(16), vp.SafeRight+12)
	}
	var vw, vh int
	if st.Player != nil {
		vw, vh = st.Player.Size()
	}
	ui.Row(c.Key("kong-video-preview-head")).FillWidth().Padding(headPadTop, headPadRight, 8, headPadLeft).Gap(8).AlignItems(ui.Center).
		Background(ui.RGBA(14, 16, 22, 0.92)).BorderWidth(0, 0, 0.5, 0).BorderColor(ui.RGBA(255, 255, 255, 0.08)).
		Children(func() {
			kit.FileVideoIcon.StandardView(c, whiteMuted).Shrink(0)
			ui.Text(c, st.Title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(white).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			var metaParts []string
			if vw > 0 && vh > 0 {
				metaParts = append(metaParts, strconv.Itoa(vw)+"×"+strconv.Itoa(vh))
			}
			if st.size > 0 {
				metaParts = append(metaParts, kit.FormatByteSize(st.size))
			}
			if len(metaParts) > 0 {
				ui.Text(c, strings.Join(metaParts, " · ")).Font(ctr.host.MonoFontFamily()).
					FontSize(kit.FontCaption).TextColor(whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)
			}
			if st.Path != "" && !kit.IsWebAddress(st.Path) && st.blockID != "" && st.BorrowedReturn == nil {
				imagePreviewControl(c, "kong-video-preview-split", tx.FilePreviewOpenSplit(), btnSize, btnSize, true, func() {
					pth, blk, base := st.Path, st.blockID, st.baseDir
					ctr.CloseVideoPreview()
					ctr.host.OpenFilePreviewInSplit(blk, base, pth)
					c.Services().Invalidate()
				}).Children(func() { kit.ExternalOpenIcon.StandardView(c, whiteMuted) })
			}
			imagePreviewControl(c, "kong-video-preview-close", tx.AgentImagePreviewClose(), btnSize, btnSize, true,
				ctr.CloseVideoPreview).Children(func() { kit.CloseIcon.StandardView(c, whiteMuted) })
		})
}

func (ctr *Controller) renderVideoStage(c *ui.Context, p kit.Palette, tx locales.Messages, togglePlay func()) {
	st := &ctr.VideoPreview
	player := st.Player
	ready := player != nil && player.Ready()
	buffering := player != nil && player.Buffering()
	playing := player != nil && player.Playing()
	var playErr error
	if player != nil {
		playErr = player.Err()
	}
	white := ui.RGBA(255, 255, 255, 0.94)
	whiteMuted := ui.RGBA(255, 255, 255, 0.64)
	disableMotion := ctr.host.MotionDisabled(c) || c.Instant()

	stage := ui.ButtonBase(c.Key("kong-video-preview-stage")).
		FillWidth().Grow(1).MinHeight(120).Clip().Background(ui.RGBA(6, 7, 10, 1)).
		Label(st.Title)
	stage.OnClick(togglePlay)
	if stage.DoubleClicked() {
		ctr.toggleVideoPreviewFullScreen()
	}
	stage.Children(func() {
		if player == nil || playErr != nil {
			errText := st.errMsg
			if playErr != nil {
				errText = playErr.Error()
			}
			ui.Column(c).Fill().Center().Gap(10).Padding(20).Selectable().Children(func() {
				kit.StatusErrorIcon.StandardView(c, p.Danger)
				ui.Text(c, tx.FilePreviewVideoError()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(white)
				if errText != "" {
					ui.Text(c, pathfmt.ShortenHomeInText(errText)).FontSize(kit.FontLabel).TextColor(whiteMuted).MaxWidth(420)
				}
				if st.Path != "" && ctr.host.IsRuntimeReady() {
					openExt := ui.ButtonBase(c.Key("kong-video-preview-ext")).Height(28).Padding(0, 12).Radius(7).Center().
						Background(ui.RGBA(255, 255, 255, 0.12)).Border(0.5, ui.RGBA(255, 255, 255, 0.18)).
						Label(tx.FilePreviewOpenExternal())
					if openExt.Hovered() {
						openExt.Background(ui.RGBA(255, 255, 255, 0.18))
					}
					openExt.Children(func() {
						ui.Text(c, tx.FilePreviewOpenExternal()).FontSize(kit.FontLabel).TextColor(white).SingleLine()
					})
					openExt.OnClick(func() {
						open := mygo.Shell.OpenPath
						if kit.IsWebAddress(st.Path) {
							open = mygo.Shell.OpenExternal
						}
						go func(pth string) { _ = open(pth) }(st.Path)
					})
				}
			})
			return
		}
		ui.Video(c, player).Fill().Fit(ui.Contain)
		if !ready || buffering {
			detail := ""
			if st.waitDetail != nil {
				detail = st.waitDetail(tx)
			}
			kit.RenderVideoWaiting(c, tx, buffering, detail)
		} else if !playing {
			ui.Box(c).Absolute().Fill().Center().IgnoreInput(true).Children(func() {
				badge := ui.Box(c.Key("kong-video-center-play")).Size(56, 56).Radius(28).Center().
					Background(ui.RGBA(12, 14, 20, 0.68)).Border(1, ui.RGBA(255, 255, 255, 0.24))
				if !disableMotion {
					badge.Transition(ui.ElementTransition{
						Duration: 140 * time.Millisecond, ExitDuration: 100 * time.Millisecond, Ease: kit.MotionEaseOut,
						Enter: &ui.Motion{Scale: 0.88, Opacity: 0}, Exit: &ui.Motion{Scale: 0.90, Opacity: 0},
					})
				}
				badge.Children(func() {
					kit.PlayIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.96)).Translate(1, 0)
				})
			})
		}
	})
}

func (ctr *Controller) renderVideoControls(c *ui.Context, p kit.Palette, tx locales.Messages, togglePlay func()) {
	st := &ctr.VideoPreview
	player := st.Player
	if player == nil || player.Err() != nil {
		return
	}
	ready := player.Ready()
	playing := player.Playing()
	pos := player.Position()
	dur := player.Duration()
	muted := player.Muted()
	loop := player.Loop()
	white := ui.RGBA(255, 255, 255, 0.94)
	whiteMuted := ui.RGBA(255, 255, 255, 0.64)
	btnSize := ctr.host.TouchControlSize(c, 28)
	disableMotion := ctr.host.MotionDisabled(c) || c.Instant()

	ui.Row(c.Key("kong-video-preview-controls")).FillWidth().Padding(10, 14).Gap(10).AlignItems(ui.Center).
		Background(ui.RGBA(16, 18, 24, 0.94)).BorderWidth(0.5, 0, 0, 0).BorderColor(ui.RGBA(255, 255, 255, 0.08)).
		Children(func() {
			playLabel, playIcon := tx.FilePreviewVideoPlay(), kit.PlayIcon
			if playing {
				playLabel, playIcon = tx.FilePreviewVideoPause(), kit.PauseIcon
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
				kit.ApplyInteractivePressScale(c, playBtn, 0.95, 0.92, disableMotion)
			}
			playBtn.Children(func() {
				iconEl := kit.ApplyIconSwapTransition(c, playIcon.StandardView(c, playFg))
				if !playing {
					iconEl.Translate(0.5, 0)
				}
			})
			playBtn.OnClick(togglePlay)

			ui.Text(c, kit.FormatMediaClock(pos)).Font(ctr.host.MonoFontFamily()).FontSize(kit.FontCaption).
				TextColor(whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)

			scrub := ui.ButtonBase(c.Key("kong-video-preview-scrub")).
				Grow(1).MinWidth(48).Height(22).Radius(6).
				Label(tx.FilePreviewVideoSeek()).Disabled(!ready || dur <= 0)
			scrubbing := kit.BindScrubberDrag(c, scrub, ready && dur > 0, func(frac float64) {
				player.Seek(time.Duration(float64(dur) * frac))
			})
			showThumb := scrub.Hovered() || playing || scrubbing
			var loaded []kit.LoadedPart
			if st.loaded != nil {
				loaded = st.loaded()
			}
			scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
				trackH := float32(4.5)
				ty := r.Y + (r.H-trackH)*0.5
				pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, ui.RGBA(255, 255, 255, 0.18), 2.25)
				kit.DrawLoaded(pt, ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, ui.RGBA(255, 255, 255, 0.34), loaded)
				var frac float32
				if dur > 0 {
					frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
				}
				if frac > 0 {
					pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2.25)
				}
				if showThumb {
					pt.Fill(ui.Rect{X: r.X + r.W*frac - 5.5, Y: r.Y + r.H*0.5 - 5.5, W: 11, H: 11}, p.Accent, 5.5)
				}
			})

			ui.Text(c, kit.FormatMediaClock(dur)).Font(ctr.host.MonoFontFamily()).FontSize(kit.FontCaption).
				TextColor(whiteMuted).FontFeatures("tnum").SingleLine().Shrink(0)

			muteLabel, muteIco := tx.FilePreviewVideoMute(), kit.SpeakerLoudIcon
			if muted {
				muteLabel, muteIco = tx.FilePreviewVideoUnmute(), kit.SpeakerMutedIcon
			}
			muteBtn := imagePreviewControl(c, "kong-video-preview-mute", muteLabel, btnSize, btnSize, true, func() {
				st.Muted = !player.Muted()
				player.SetMuted(st.Muted)
			})
			if muted {
				muteBtn.Background(p.Accent.Alpha(0.24))
			}
			muteBtn.Children(func() { muteIco.StandardView(c, white) })

			loopBtn := imagePreviewControl(c, "kong-video-preview-loop", tx.FilePreviewVideoLoop(), btnSize, btnSize, true, func() {
				st.Loop = !player.Loop()
				player.SetLoop(st.Loop)
			})
			if loop {
				loopBtn.Background(p.Accent.Alpha(0.24))
			}
			loopBtn.Children(func() { kit.LoopIcon.StandardView(c, white) })

			fsIcon, fsTip := kit.RDFullScreenIcon, tx.RemoteDesktopFullScreen()
			if st.Fullscreen {
				fsIcon, fsTip = kit.RDExitFullIcon, tx.RemoteDesktopExitFullScreen()
			}
			imagePreviewControl(c, "kong-video-preview-fs-bottom", fsTip, btnSize, btnSize, true,
				ctr.toggleVideoPreviewFullScreen).Children(func() { fsIcon.StandardView(c, white) })
		})
}

// RenderVideoPreviewOverlay renders the modal/fullscreen video player overlay when open.
func (ctr *Controller) RenderVideoPreviewOverlay(c *ui.Context, _ *ui.Theme, p kit.Palette) {
	if ctr == nil || ctr.host == nil {
		return
	}
	st := &ctr.VideoPreview
	if !st.Open {
		return
	}
	tx := ctr.host.Tx(c)
	player := st.Player
	ready := player != nil && player.Ready()
	var pos, dur time.Duration
	if player != nil {
		pos = player.Position()
		dur = player.Duration()
		if !ready || player.Buffering() {
			c.After(kit.FilePreviewVideoPollDelay)
		}
	}
	togglePlay := func() {
		if player == nil || !ready {
			return
		}
		if player.Playing() {
			player.Pause()
		} else {
			ctr.host.StopAudioPlayback()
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
		} else if next > dur {
			next = dur
		}
		player.Seek(next)
		c.Services().Invalidate()
	}

	left := false
	dialog := ui.DialogBase(c.Key("kong-video-preview"), &st.Open, func(backdrop, panel ui.Element) {
		left = ctr.configureVideoDialog(c, backdrop, panel, togglePlay, seekBy)
		panel.Children(func() {
			ctr.renderVideoHeader(c, tx)
			ctr.renderVideoStage(c, p, tx, togglePlay)
			ctr.renderVideoControls(c, p, tx, togglePlay)
		})
	})
	if left {
		kit.PlayTouchHapticLight(c)
	}
	if left || dialog.Dismissed() {
		ctr.CloseVideoPreview()
	}
}
