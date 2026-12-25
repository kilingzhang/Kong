//go:build ios || android

package explorer

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/videoplayer"
	"github.com/egoist/mygo/ui"

	"kong/locales"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type mobileVideoPreviewState struct {
	player    *videoplayer.Player
	lastState videoplayer.State
}

func (fp *filePreviewPane) hasPlatformVideoPlayer() bool {
	return fp != nil && fp.mediaView.mobileVideo.player != nil
}

func (fp *filePreviewPane) ensurePlatformVideoPlayer(ex *Controller) bool {
	if ex == nil || ex.host.MainWindow() == nil || ex.host.MainWindow().IsDestroyed() {
		return true
	}
	source := fp.videoSourcePath()
	if source == "" {
		return true
	}
	p, err := videoplayer.New(ex.host.MainWindow(), source, videoplayer.Options{
		AutoPlay: false,
		Loop:     fp.mediaView.videoLoop,
		Muted:    fp.mediaView.videoMuted,
	})
	if err != nil {
		fp.mediaView.videoErr = err.Error()
		fp.mediaView.videoPath = source
		fp.mediaView.videoModTime = fp.modTime
		return true
	}
	fp.mediaView.mobileVideo.player = p
	fp.mediaView.mobileVideo.lastState = p.State()
	fp.mediaView.videoPath = source
	fp.mediaView.videoModTime = fp.modTime
	fp.mediaView.videoErr = ""

	p.OnState(func(st videoplayer.State) {
		if fp.mediaView.mobileVideo.player != p {
			return
		}
		prev := fp.mediaView.mobileVideo.lastState
		changed := st.Ready != prev.Ready ||
			st.Playing != prev.Playing ||
			st.Ended != prev.Ended ||
			st.Width != prev.Width ||
			st.Height != prev.Height ||
			st.Duration != prev.Duration ||
			st.Error != prev.Error ||
			(st.Playing && absDuration(st.Position-prev.Position) >= 200*time.Millisecond) ||
			(!st.Playing && st.Position != prev.Position)
		if !changed {
			return
		}
		fp.mediaView.mobileVideo.lastState = st
		ex.host.InvalidateAllWindows()
	})
	return true
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

func (fp *filePreviewPane) closePlatformVideoPlayer() {
	if fp == nil || fp.mediaView.mobileVideo.player == nil {
		return
	}
	fp.mediaView.mobileVideo.player.Destroy()
	fp.mediaView.mobileVideo = mobileVideoPreviewState{}
}

func (fp *filePreviewPane) pausePlatformVideoPlayer() {
	if fp == nil || fp.mediaView.mobileVideo.player == nil {
		return
	}
	if fp.mediaView.mobileVideo.player.State().Playing {
		fp.mediaView.mobileVideo.player.Pause()
	}
}

func (fp *filePreviewPane) platformVideoState() (pos time.Duration, playing, ready, failed bool) {
	if !fp.hasPlatformVideoPlayer() {
		return 0, false, false, false
	}
	st := fp.mediaView.mobileVideo.player.State()
	return st.Position, st.Playing, st.Ready, st.Error != ""
}

func (fp *filePreviewPane) seekPlatformVideo(at time.Duration) {
	if fp.hasPlatformVideoPlayer() {
		fp.mediaView.mobileVideo.player.Seek(at)
	}
}

func (fp *filePreviewPane) playPlatformVideo() {
	if fp.hasPlatformVideoPlayer() {
		fp.mediaView.mobileVideo.player.Play()
	}
}

func (fp *filePreviewPane) platformVideoFooterMetrics() (int, int, time.Duration) {
	if fp == nil || fp.mediaView.mobileVideo.player == nil {
		return 0, 0, 0
	}
	st := fp.mediaView.mobileVideo.player.State()
	return st.Width, st.Height, st.Duration
}

func (fp *filePreviewPane) renderPlatformVideoView(
	ex *Controller, c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string,
) bool {
	player := fp.mediaView.mobileVideo.player
	if player == nil {
		return false
	}
	st := player.State()
	if st.Error != "" {
		var errActions func()
		if ex.host.CanOpenInLocalHostShell(fp.serverID) {
			errActions = func() {
				ex.renderShellBtn(c, p, "fp-open-video-"+blockID, kit.ExternalOpenIcon, tx.FilePreviewOpenExternal(), func() {
					if ex.host.RuntimeReady() {
						go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(fp.videoSourcePath())
					}
				})
			}
		}
		ex.renderEmptyCard(c, p, tx, kit.StatusErrorIcon, tx.FilePreviewVideoTitle(), tx.FilePreviewVideoError()+"\n\n"+pathfmt.ShortenHomeInText(st.Error), errActions)
		return true
	}

	disableMotion := ex.host.MotionDisabled(c)
	ready := st.Ready
	playing := st.Playing
	pos := st.Position
	if at := fp.mediaView.stream.resumeAt; at > 0 {
		pos = at
	}
	dur := st.Duration
	muted := fp.mediaView.videoMuted

	togglePlay := func() {
		if !ready {
			return
		}
		if player.State().Playing {
			player.Pause()
		} else {
			ex.host.StopAudioPlayback()
			ex.host.PauseInlineMarkdownVideo()
			if player.State().Ended {
				player.Seek(0)
			}
			player.Play()
		}
	}

	backdrop := ui.RGBA(8, 9, 12, 1)
	if !t.Dark {
		backdrop = ui.RGBA(14, 16, 22, 1)
	}
	ctrlSize := ex.host.TouchControlSize(c, 36)
	playLabel := tx.FilePreviewVideoPlay()
	playIcon := kit.PlayIcon
	if playing {
		playLabel = tx.FilePreviewVideoPause()
		playIcon = kit.PauseIcon
	}
	wrap := ui.Column(c.Key("fp-video-wrap-"+blockID)).Fill().MinHeight(0).MinWidth(0).Padding(12, 14, 12, 14).Gap(10)
	wrap.Children(func() {
		mediaBox := ui.Box(c.Key("fp-video-media-"+blockID)).Grow(1).MinHeight(140).MinWidth(0).
			Radius(10).Clip().Border(0.5, ui.RGBA(255, 255, 255, .08)).Background(backdrop)
		mediaBox.Children(func() {
			kit.RenderResizeSmoothWebView(c, "fp-video-mobile-wv-"+blockID, player, kit.ResizeSmoothWebViewOpts{
				Radius:     10,
				Background: backdrop,
			}).Fill()
			if !ready {
				kit.RenderVideoWaiting(c, tx, false, ex.videoWaitDetail(fp, tx))
			} else {
				stage := ui.ButtonBase(c.Key("fp-video-stage-" + blockID)).Absolute().Fill().Label(playLabel)
				stage.OnClick(togglePlay)
				if !playing {
					stage.Children(func() {
						ui.Box(c).Fill().Center().IgnoreInput(true).Children(func() {
							ui.Box(c).Size(52, 52).Radius(26).Center().
								Background(ui.RGBA(12, 14, 20, 0.64)).Border(1, ui.RGBA(255, 255, 255, 0.24)).Children(func() {
								kit.PlayIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.96)).Translate(1, 0)
							})
						})
					})
				}
			}
		})

		controls := ui.Row(c.Key("fp-video-controls-" + blockID)).FillWidth().MinHeight(ctrlSize).Shrink(0).Gap(10).AlignItems(ui.Center)
		controls.Children(func() {
			playBg := p.Accent
			playFg := p.AccentOnSolid
			if !ready {
				playBg = p.SurfaceRaised
				playFg = p.Muted
			}
			playBtn := ui.ButtonBase(c.Key("fp-video-play-"+blockID)).Size(ctrlSize, ctrlSize).Radius(ctrlSize / 2).Center().Shrink(0).
				Background(playBg).Label(playLabel).Tooltip(playLabel).Disabled(!ready)
			if ready && playBtn.Pressed() {
				playBtn.Background(p.Accent.Alpha(0.84))
				if !disableMotion && !kit.UsesTouchControls(c) {
					playBtn.Scale(0.95, 0.95)
				}
			}
			playBtn.Children(func() {
				playIcon.StandardView(c, playFg)
			})
			playBtn.OnClick(togglePlay)

			ui.Text(c, kit.FormatMediaClock(pos)).Font(ex.host.MonoFontFamily()).FontSize(ex.host.ScaledCardMonoFont(kit.FontCaption)).
				TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

			scrub := ui.ButtonBase(c.Key("fp-video-scrub-" + blockID)).
				Grow(1).MinWidth(40).Height(max(float32(28), ctrlSize-6)).Radius(6).
				Label(tx.FilePreviewVideoSeek()).Disabled(!ready || dur <= 0)
			_ = kit.BindScrubberDrag(c, scrub, ready && dur > 0, func(frac float64) {
				player.Seek(time.Duration(float64(dur) * frac))
			})
			loaded := fp.loadedVideo()
			scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
				trackH := float32(4)
				ty := r.Y + (r.H-trackH)*0.5
				pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.BorderStrong.Alpha(0.9), 2)
				kit.DrawLoaded(pt, ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.Muted.Alpha(0.5), loaded)
				var frac float32
				if dur > 0 {
					frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
				}
				if frac > 0 {
					pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2)
				}
				kx := r.X + r.W*frac - 6
				ky := r.Y + r.H*0.5 - 6
				pt.Fill(ui.Rect{X: kx, Y: ky, W: 12, H: 12}, p.Accent, 6)
			})

			ui.Text(c, kit.FormatMediaClock(dur)).Font(ex.host.MonoFontFamily()).FontSize(ex.host.ScaledCardMonoFont(kit.FontCaption)).
				TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

			ex.renderVideoQuality(c, p, tx, blockID, fp)

			muteLabel := tx.FilePreviewVideoMute()
			if muted {
				muteLabel = tx.FilePreviewVideoUnmute()
			}
			muteBtn := ui.ButtonBase(c.Key("fp-video-mute-"+blockID)).Size(ctrlSize, ctrlSize).Radius(8).Center().Shrink(0).
				Label(muteLabel).Tooltip(muteLabel)
			kit.StyleMediaToggle(p, muteBtn, muted)
			muteBtn.Children(func() {
				icon := kit.SpeakerLoudIcon
				if muted {
					icon = kit.SpeakerMutedIcon
				}
				icon.StandardView(c, p.Muted)
			})
			muteBtn.OnClick(func() {
				fp.mediaView.videoMuted = !fp.mediaView.videoMuted
				if fp.mediaView.videoMuted {
					player.SetVolume(0)
				} else {
					player.SetVolume(1)
				}
			})
		})
	})
	return true
}
