package explorer

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// moviePlayer plays the video of a pane: the engine's own player on a computer,
// the system's on a phone (openMovie). What it tells is followed by the views
// that ask.
type moviePlayer interface {
	Play()
	Pause()
	Seek(to time.Duration)
	Close()
	IsPlaying() bool
	Ready() bool
	Buffering() bool
	Position() time.Duration
	Duration() time.Duration
	Size() (w, h int)
	Err() error
}

// videoFacts are the size and the length of the video.
func (fp *filePreviewPane) videoFacts() (w, h int, length time.Duration) {
	if movie := fp.mediaView.movie; movie != nil {
		w, h = movie.Size()
		length = movie.Duration()
	}
	if look := fp.mediaView.stream.look; look.Width > 0 {
		// The file's own size, also while a smaller version plays.
		w, h = look.Width, look.Height
	}
	return w, h, length
}

// movieShown is what the pane shows of a video: the player, why there is none,
// or that it opens.
type movieShown struct {
	movie moviePlayer
	err   string
	opens bool
}

func (d *preview) video() {
	fp, m := d.fp, &d.fp.mediaView
	opens := func() bool {
		return m.movie == nil && m.videoErr == "" && d.ex.host.RuntimeReady() && fp.videoSourcePath() != ""
	}
	live.Sync(func() {
		if m.movie == nil && m.videoErr == "" {
			fp.ensureVideoPlayer(d.ex)
		}
		if d.ex.followVideoLine(fp) {
			live.Again(videoLinePoll)
		}
		if opens() {
			live.Again(filePreviewVideoPollDelay)
		}
	})
	ui.DynamicOn(live.Of(func() movieShown {
		if m.movie == nil {
			return movieShown{err: m.videoErr, opens: opens()}
		}
		if err := m.movie.Err(); err != nil {
			return movieShown{movie: m.movie, err: err.Error()}
		}
		return movieShown{movie: m.movie}
	}), func(now movieShown) {
		p, tx := d.p, d.tx
		switch {
		case now.opens:
			kit.ShowLoadingLate(ui.Column().Key("fp-video-pending-"+d.id).Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8))).Children(func() {
				kit.RenderPixelOrbitSpinner(18, d.t.Dark, p, d.still)
				line(tx.FilePreviewVideoLoading(), kit.FontLabel, s.TextColor(p.Muted))
			})
		case now.movie == nil:
			title, icon, why := tx.FilePreviewVideoTitle(), kit.FileVideoIcon, fmt.Sprintf("%s (%s)", kit.RemotePathBase(fp.path), kit.FormatByteSize(fp.fileSize))
			if now.err != "" {
				title, icon, why = tx.FilePreviewVideoError(), kit.StatusErrorIcon, now.err
			}
			kit.RenderFilePreviewEmptyCard(p, icon, title, why, func() { d.elsewhere("video", fp.videoSourcePath(), true) })
		case now.err != "":
			kit.RenderFilePreviewEmptyCard(p, kit.StatusErrorIcon, tx.FilePreviewVideoTitle(),
				tx.FilePreviewVideoError()+"\n\n"+pathfmt.ShortenHomeInText(now.err), func() { d.elsewhere("video", fp.videoSourcePath(), false) })
		default:
			d.stage(now.movie)
		}
	})
}

// elsewhere are the buttons under a file that cannot show here: apps that open
// it, at path, and saveOrShow where it is, or a copy of it.
func (d *preview) elsewhere(what, path string, saveOrShow bool) {
	live.From(func() bool { return d.ex.host.CanOpenInLocalHostShell(d.fp.serverID) }, func(here bool) {
		if here {
			kit.RenderPreviewShellButton(d.p, "fp-open-"+what+"-"+d.id, kit.ExternalOpenIcon, d.tx.FilePreviewOpenExternal(), func() { d.openPathOutside(path) })
			if saveOrShow {
				kit.RenderPreviewShellButton(d.p, "fp-reveal-"+what+"-"+d.id, kit.FolderIcon, d.tx.FilePreviewRevealInFinder(), d.reveal)
			}
			return
		}
		if saveOrShow {
			d.saveShown()
		}
	})
}

// stage is the video with its controls below it.
func (d *preview) stage(movie moviePlayer) {
	fp, m, host := d.fp, &d.fp.mediaView, d.ex.host
	backdrop := pick(d.t.Dark, s.RGB(8, 9, 12), s.RGB(14, 16, 22))
	// A computer's player can go on in the viewer over the window.
	own, _ := movie.(*ui.VideoPlayer)
	away := live.Of(func() bool { return own != nil && host.IsVideoLightboxPlayer(own) })
	open := func() {
		host.OpenVideoLightbox(VideoLightboxOpts{
			Title: kit.RemotePathBase(fp.path), WaitDetail: func(tx locales.Messages) string { return d.ex.videoWaitDetail(fp, tx) },
			Loaded: fp.loadedVideo, Path: fp.videoSourcePath(), Size: fp.fileSize, BlockID: d.id, BaseDir: fp.projectRoot, Borrowed: own,
			OnReturn: func(muted, loop bool) { m.videoMuted, m.videoLoop = muted, loop },
		})
	}
	play := func() {
		switch {
		case !movie.Ready():
		case movie.IsPlaying():
			movie.Pause()
		default:
			host.StopAudioPlayback()
			host.PauseInlineMarkdownVideo()
			movie.Play()
		}
	}
	waits := func() bool { return !movie.Ready() || movie.Buffering() }
	side := pick[float32](own != nil, 16, 14)
	ui.Column().Key("fp-video-wrap-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Padding(side-2, side, 12, side), s.Gap(10)).Children(func() {
		box := ui.Box().Key("fp-video-media-"+d.id).Style(s.Grow(1), s.MinHeight(pick[float32](own != nil, 120, 140)), s.MinWidth(0),
			s.Radius(10), s.Overflow(s.Clip), s.BorderWidth(0.5), s.BorderColor(s.RGBA(255, 255, 255, .08)), s.Background(backdrop))
		if own != nil {
			box.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 && !away() {
					open()
				}
			})
		}
		box.Children(func() {
			live.Show(away, func() {
				tone := s.RGBA(255, 255, 255, .72)
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
					kit.RDFullScreenIcon.StandardView(tone)
					line(d.tx.MdVideoPreviewTitle(), kit.FontLabel, s.TextColor(tone))
				})
			}, func() {
				drawMovie(movie, "fp-video-picture-"+d.id, backdrop)
				ui.Show(waits, func() {
					kit.RenderVideoWaiting(d.tx, movie.Buffering, func() string { return d.ex.videoWaitDetail(fp, d.tx) })
				}, func() {
					if own == nil {
						d.playsOnTap(movie, play)
					}
				})
			})
		})
		d.controls(movie, play, pick(own != nil, open, nil))
	})
}

// playsOnTap has a tap on a phone's video start and stop it.
func (d *preview) playsOnTap(movie moviePlayer, play func()) {
	ui.ButtonBase().Key("fp-video-stage-"+d.id).Label(d.playLabel(movie)).Style(s.Position(s.Absolute), s.Insets(0)).OnClick(play).Children(func() {
		ui.Show(live.Of(func() bool { return !movie.IsPlaying() }), func() {
			ui.Box().Style(s.Width(52), s.Height(52), s.Radius(26), s.Align(s.Center), s.Justify(s.Center),
				s.Background(s.RGBA(12, 14, 20, 0.64)), s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, 0.24))).Children(func() {
				ui.Box().Style(s.X(1)).Children(func() { kit.PlayIcon.StandardView(s.RGBA(255, 255, 255, 0.96)) })
			})
		})
	})
}

func (d *preview) playLabel(movie moviePlayer) func() string {
	return func() string {
		return pick(movie.IsPlaying(), d.tx.FilePreviewVideoPause(), d.tx.FilePreviewVideoPlay())
	}
}

// controls start and stop the video, seek in it, and choose how it plays. open
// shows it in the viewer over the window, and is nil where there is none.
func (d *preview) controls(movie moviePlayer, play, open func()) {
	p, tx, m := d.p, d.tx, &d.fp.mediaView
	computer := open != nil
	size, small, high := float32(32), float32(28), float32(34)
	if !computer {
		size = kit.WorkspaceControlSize(36)
		small, high = size, size
	}
	at := live.Of(func() time.Duration {
		if m.stream.resumeAt > 0 {
			return m.stream.resumeAt
		}
		return movie.Position()
	})
	clock := func(of func() time.Duration) {
		line(func() string { return kit.FormatMediaClock(of()) }, 0, d.code(kit.FontCaption), s.TextColor(p.Muted), s.FontFeatures("tnum"), s.NoShrink(true))
	}
	ui.Row().Key("fp-video-controls-"+d.id).Style(s.MinHeight(high), s.NoShrink(true), s.Gap(10)).Children(func() {
		d.playButton("fp-video-play-", size, d.playLabel(movie), movie.Ready, movie.IsPlaying, play)
		clock(at)
		d.seekBar(seekBar{
			key: "fp-video-scrub-", label: tx.FilePreviewVideoSeek(), track: p.BorderStrong.Alpha(0.9),
			high: pick(computer, 22, max(28, size-6)), knob: pick[float32](computer, 10, 12),
			share:   func() float32 { return shareOf(at(), movie.Duration()) },
			loaded:  d.fp.loadedVideo,
			knobbed: func() bool { return !computer || movie.IsPlaying() },
			can:     func() bool { return movie.Ready() && movie.Duration() > 0 },
			seek:    func(share float64) { movie.Seek(time.Duration(float64(movie.Duration()) * share)) },
		}).Style(s.Grow(1), s.MinWidth(40))
		clock(movie.Duration)
		d.quality()

		toggle := func(key string, on func() bool, label func() string, flip func(), icon func()) {
			btn := ui.ButtonBase().Key(key+d.id).Label(label).Tooltip(label).OnClick(flip).
				Style(s.Width(small), s.Height(small), s.Radius(pick[float32](computer, 6, 8)), s.NoShrink(true))
			kit.StyleMediaToggle(p, btn, live.Of(on))
			btn.Children(icon)
		}
		muted := live.Of(func() bool { return m.videoMuted })
		toggle("fp-video-mute-", muted, func() string { return pick(muted(), tx.FilePreviewVideoUnmute(), tx.FilePreviewVideoMute()) }, func() {
			m.videoMuted = !m.videoMuted
			muteMovie(movie, m.videoMuted)
		}, func() {
			kit.SwappingIcon(muted, func() { kit.SpeakerLoudIcon.StandardView(p.Muted) }, func() { kit.SpeakerMutedIcon.StandardView(p.Muted) })
		})
		if !computer {
			return
		}
		toggle("fp-video-loop-", func() bool { return m.videoLoop }, func() string { return tx.FilePreviewVideoLoop() }, func() {
			m.videoLoop = !m.videoLoop
			loopMovie(movie, m.videoLoop)
		}, func() { kit.LoopIcon.StandardView(p.Muted) })
		ui.ButtonBase().Key("fp-video-lightbox-"+d.id).Label(tx.MdVideoPreviewOpen()).Tooltip(tx.MdVideoPreviewOpen()).OnClick(open).
			Style(s.Width(small), s.Height(small), s.Radius(6), s.NoShrink(true), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
			Children(func() { kit.RDFullScreenIcon.StandardView(p.Muted) })
	})
}

// quality chooses between the video and its lighter version, where it has one.
func (d *preview) quality() {
	p, tx, fp, st := d.p, d.tx, d.fp, &d.fp.mediaView.stream
	live.Show(func() bool { return fp.streamsVideo() && len(st.look.Light) > 0 }, func() {
		label := live.Of(func() string { return pick(st.light, tx.FilePreviewVideoLight(), tx.FilePreviewVideoOriginal()) })
		key, title := "fp-video-quality-"+d.id, tx.FilePreviewVideoQuality()
		button := ui.ButtonBase().Key(key).Label(func() string { return title + ": " + label() }).Tooltip(tx.FilePreviewVideoQualityHint()).
			Style(s.Height(kit.WorkspaceControlSize(28)), s.Padding(0, 8), s.Radius(6), s.NoShrink(true), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
		button.Children(func() { line(label, kit.FontCaption, s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted)) })
		d.menu(button, key, title, func() []kit.ActionSheetItem {
			item := func(quality videoQuality, name string) kit.ActionSheetItem {
				return kit.ActionSheetItem{Label: name, Checked: st.quality == quality, Run: func() { st.quality, st.recheck = quality, true }}
			}
			return []kit.ActionSheetItem{
				item(videoAuto, tx.FilePreviewVideoAuto()), item(videoLight, tx.FilePreviewVideoLight()), item(videoOriginal, tx.FilePreviewVideoOriginal()),
			}
		})
	})
}
