package media

import (
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// videoRoom is where the video viewer stands in the window as it is.
type videoRoom struct {
	around        ui.Insets
	width, height float32
	full          bool
}

func (ctr *Controller) videoRoom() videoRoom {
	vp := ctr.host.Viewport()
	if ctr.VideoPreview.Fullscreen {
		return videoRoom{width: max(float32(320), vp.WindowW), height: max(float32(240), vp.WindowH), full: true}
	}
	r := videoRoom{around: ui.Insets{
		Top: max(float32(20), vp.SafeTop+14), Right: max(float32(20), vp.SafeRight+16),
		Bottom: max(float32(20), vp.HWBottom+14), Left: max(float32(20), vp.SafeLeft+16),
	}}
	mostW := max(float32(320), float32(math.Floor(float64(vp.WindowW-r.around.Left-r.around.Right))))
	mostH := max(float32(260), float32(math.Floor(float64(vp.WindowH-r.around.Top-r.around.Bottom))))
	r.width = min(mostW, max(float32(360), vp.WindowW*0.86))
	r.height = min(mostH, max(float32(280), vp.WindowH*0.82))
	return r
}

var videoMuted = s.RGBA(255, 255, 255, 0.64)

// videoViewer is what the parts of the video viewer share.
type videoViewer struct {
	*Controller
	p    kit.Palette
	tx   locales.Messages
	room func() videoRoom
	btn  float32
	mono s.Attr
}

// RenderVideoPreviewOverlay renders the modal/fullscreen video player overlay when open.
func (ctr *Controller) RenderVideoPreviewOverlay(p kit.Palette) {
	st := &ctr.VideoPreview
	open := overlay(func() bool { return st.Open }, ctr.CloseVideoPreview)
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		v := videoViewer{Controller: ctr, p: p, tx: ctr.host.Tx(), room: ui.NewMemo(live.Of(ctr.videoRoom)).Get, btn: kit.WorkspaceControlSize(28), mono: s.Font(ctr.host.MonoFontFamily())}
		full := func() bool { return v.room().full }
		aside := kit.BackSwipe{Back: func() {
			kit.PlayTouchHapticLight()
			ctr.CloseVideoPreview()
		}}.FollowOver(backdrop, panel)
		backdrop.Style(s.Dynamic(func() s.Attr {
			r, shade := v.room(), float32(0.84)
			if r.full {
				shade = 1
			}
			return s.Of(s.Background(s.RGBA(0, 0, 0, shade*(1-aside.Gone()))), s.Padding(r.around.Top, r.around.Right, r.around.Bottom, r.around.Left))
		}))
		panel.Label(v.tx.MdVideoPreviewTitle()).Style(s.Overflow(s.Clip), s.Background(s.RGB(8, 9, 13)),
			s.Dynamic(func() s.Attr {
				r := v.room()
				return s.Of(s.Width(r.width), s.Height(r.height))
			}),
			s.When(func() bool { return !full() }, s.MaxWidth(s.Percent(96)), s.MaxHeight(s.Percent(94)), s.Radius(12), s.BorderWidth(0.75), s.BorderColor(s.RGBA(255, 255, 255, 0.12)),
				s.Shadow(s.BoxShadow{Y: 24, Blur: 64, Color: s.RGBA(0, 0, 0, 0.58)})))
		if !kit.MotionContextDisabled() {
			panel.Style(ui.Animate(&ui.Transition{Animation: kit.MotionPopoverAnim(kit.MotionContextMode()), Size: true, Position: true, ExitDuration: 130 * time.Millisecond, ExitEase: kit.MotionEaseOut}),
				s.Enter(s.Scale(0.94), s.Opacity(0)), s.Exit(s.Scale(0.96), s.Opacity(0)))
		}
		panel.OnKey(v.key)
		// The player may go over to another version of the same video.
		live.From(func() *ui.VideoPlayer { return st.Player }, func(player *ui.VideoPlayer) {
			v.header(player)
			v.stage(player)
			if player != nil {
				ui.Show(func() bool { return player.Err() == nil }, func() { v.controls(player) })
			}
		})
	})
}

func (v videoViewer) togglePlay() {
	player := v.VideoPreview.Player
	switch {
	case player == nil || !player.Ready():
	case player.Playing():
		player.Pause()
	default:
		v.host.StopAudioPlayback()
		player.Play()
	}
}

func (v videoViewer) seekBy(by time.Duration) {
	if player := v.VideoPreview.Player; player != nil && player.Ready() && player.Duration() > 0 {
		player.Seek(max(0, min(player.Duration(), player.Position()+by)))
	}
}

func (v videoViewer) toggleMuted() {
	if st := &v.VideoPreview; st.Player != nil {
		st.Muted = !st.Player.Muted()
		st.Player.SetMuted(st.Muted)
	}
}

func (v videoViewer) toggleLoop() {
	if st := &v.VideoPreview; st.Player != nil {
		st.Loop = !st.Player.Loop()
		st.Player.SetLoop(st.Loop)
	}
}

func (v videoViewer) key(ev ui.KeyEvent) bool {
	switch ev.Key {
	case ui.KeySpace:
		v.togglePlay()
	case ui.KeyLeft:
		v.seekBy(-5 * time.Second)
	case ui.KeyRight:
		v.seekBy(5 * time.Second)
	case ui.KeyM:
		v.toggleMuted()
	case ui.KeyF:
		v.toggleVideoPreviewFullScreen()
	default:
		return false
	}
	return true
}

func (v videoViewer) header(player *ui.VideoPlayer) {
	st, tx := &v.VideoPreview, v.tx
	about := live.Of(func() string {
		var parts []string
		if player != nil {
			if w, h := player.Size(); w > 0 && h > 0 {
				parts = append(parts, strconv.Itoa(w)+"×"+strconv.Itoa(h))
			}
		}
		if st.size > 0 {
			parts = append(parts, kit.FormatByteSize(st.size))
		}
		return strings.Join(parts, " · ")
	})
	ui.Row().Key("kong-video-preview-head").Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
		s.Background(s.RGBA(14, 16, 22, 0.92)), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.RGBA(255, 255, 255, 0.08)), live.Style(func() s.Attr {
			if !v.room().full {
				return s.Padding(8, 12, 8, 12)
			}
			vp := v.host.Viewport()
			return s.Padding(max(float32(10), vp.SafeTop+6), max(float32(16), vp.SafeRight+12), 8, max(float32(16), vp.SafeLeft+12))
		})).Children(func() {
		kit.FileVideoIcon.StandardView(videoMuted).Style(s.NoShrink(true))
		ui.Text(live.Of(func() string { return st.Title })).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(imageWhite), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		live.Show(func() bool { return about() != "" }, func() {
			ui.Text(about).Style(v.mono, s.FontSize(kit.FontCaption), s.TextColor(videoMuted), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
		})
		live.Show(func() bool {
			return st.Path != "" && !kit.IsWebAddress(st.Path) && st.blockID != "" && st.BorrowedReturn == nil
		}, func() {
			control("kong-video-preview-split", live.Just(tx.FilePreviewOpenSplit()), v.btn, v.btn, always, func() {
				path, block, base := st.Path, st.blockID, st.baseDir
				v.CloseVideoPreview()
				v.host.OpenFilePreviewInSplit(block, base, path)
			}).Children(func() { kit.ExternalOpenIcon.StandardView(videoMuted) })
		})
		control("kong-video-preview-close", live.Just(tx.AgentImagePreviewClose()), v.btn, v.btn, always, v.CloseVideoPreview).
			Children(func() { kit.CloseIcon.StandardView(videoMuted) })
	})
}

// stage shows the video. A press plays and pauses it, and a second one right
// after has it fill the window, or not.
func (v videoViewer) stage(player *ui.VideoPlayer) {
	st, tx := &v.VideoPreview, v.tx
	twice := false
	stage := ui.ButtonBase().Key("kong-video-preview-stage").Label(live.Of(func() string { return st.Title })).
		Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(120), s.Overflow(s.Clip), s.Background(s.RGB(6, 7, 10))).
		OnClick(func() {
			v.togglePlay()
			if twice {
				v.toggleVideoPreviewFullScreen()
			}
		})
	stage.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			twice = ev.Clicks == 2
		}
	})
	stage.Children(func() {
		if player == nil {
			v.failed(live.Read(func() string { return st.errMsg }))
			return
		}
		ui.DynamicOn(player.Err, func(err error) {
			if err != nil {
				v.failed(err.Error())
				return
			}
			ui.Video(player).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
			waits := func() bool { return !player.Ready() || player.Buffering() }
			// What it says about the wait goes on while the video does not.
			clock := live.Every(kit.FilePreviewVideoPollDelay, waits)
			ui.Show(waits, func() {
				kit.RenderVideoWaiting(tx, player.Buffering, func() string {
					clock()
					if st.waitDetail == nil {
						return ""
					}
					return st.waitDetail(tx)
				})
			})
			ui.Show(func() bool { return !waits() && !player.IsPlaying() }, v.pausedMark)
		})
	})
}

// pausedMark is the play mark in the middle of a video that stands still.
func (v videoViewer) pausedMark() {
	ui.Box().Key("kong-video-center-play").IgnoreInput(true).Style(s.Position(s.Absolute), s.Insets(0), s.Align(s.Center), s.Justify(s.Center),
		kit.ComesAndGoes(ui.Animation{Duration: 140 * time.Millisecond, Ease: kit.MotionEaseOut}, 100*time.Millisecond),
		s.Enter(s.Scale(0.88), s.Opacity(0)), s.Exit(s.Scale(0.90), s.Opacity(0))).Children(func() {
		ui.Box().Style(s.Width(56), s.Height(56), s.Radius(28), s.Align(s.Center), s.Justify(s.Center),
			s.Background(s.RGBA(12, 14, 20, 0.68)), s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, 0.24))).Children(func() {
			kit.PlayIcon.StandardView(s.RGBA(255, 255, 255, 0.96)).Style(s.X(1))
		})
	})
}

// failed says why there is no video to play.
func (v videoViewer) failed(why string) {
	st, tx := &v.VideoPreview, v.tx
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(20)).Selectable().Children(func() {
		kit.StatusErrorIcon.StandardView(v.p.Danger)
		ui.Text(tx.FilePreviewVideoError()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(imageWhite))
		if why != "" {
			ui.Text(pathfmt.ShortenHomeInText(why)).Style(s.FontSize(kit.FontLabel), s.TextColor(videoMuted), s.MaxWidth(420))
		}
		live.Show(func() bool { return st.Path != "" && v.host.IsRuntimeReady() }, func() {
			ui.ButtonBase().Key("kong-video-preview-ext").Label(tx.FilePreviewOpenExternal()).
				Style(s.Height(28), s.Padding(0, 12), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(0.5), s.BorderColor(s.RGBA(255, 255, 255, 0.18)),
					s.Background(s.RGBA(255, 255, 255, 0.12)), s.Hover(s.Background(s.RGBA(255, 255, 255, 0.18)))).
				OnClick(func() {
					open := mygo.Shell.OpenPath
					if kit.IsWebAddress(st.Path) {
						open = mygo.Shell.OpenExternal
					}
					go func(path string) { _ = open(path) }(st.Path)
				}).
				Children(func() {
					ui.Text(tx.FilePreviewOpenExternal()).Style(s.FontSize(kit.FontLabel), s.TextColor(imageWhite), s.SingleLine(true))
				})
		})
	})
}

func (v videoViewer) controls(player *ui.VideoPlayer) {
	st, tx := &v.VideoPreview, v.tx
	either := func(on func() bool, yes, no string) func() string {
		return func() string {
			if on() {
				return yes
			}
			return no
		}
	}
	clock := func(at func() time.Duration) {
		ui.Text(func() string { return kit.FormatMediaClock(at()) }).Style(v.mono, s.FontSize(kit.FontCaption), s.TextColor(videoMuted), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true))
	}
	ui.Row().Key("kong-video-preview-controls").Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(10), s.Align(s.Center), s.NoShrink(true),
		s.Background(s.RGBA(16, 18, 24, 0.94)), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(s.RGBA(255, 255, 255, 0.08))).Children(func() {
		v.playButton(player, either(player.IsPlaying, tx.FilePreviewVideoPause(), tx.FilePreviewVideoPlay()))
		clock(player.Position)
		v.seekBar(player)
		clock(player.Duration)

		toggle := func(key string, label func() string, on func() bool, icon func() kit.IconRef, click func()) {
			tint := s.Background(v.p.Accent.Alpha(0.24))
			control(key, label, v.btn, v.btn, always, click).Style(kit.Holds(on, tint)).Children(func() {
				ui.DynamicOn(icon, func(icon kit.IconRef) { icon.StandardView(imageWhite) })
			})
		}
		muted, full := live.Of(player.Muted), live.Of(func() bool { return st.Fullscreen })
		toggle("kong-video-preview-mute", either(muted, tx.FilePreviewVideoUnmute(), tx.FilePreviewVideoMute()), muted, func() kit.IconRef {
			if muted() {
				return kit.SpeakerMutedIcon
			}
			return kit.SpeakerLoudIcon
		}, v.toggleMuted)
		toggle("kong-video-preview-loop", live.Just(tx.FilePreviewVideoLoop()), live.Of(player.Loop), live.Just(kit.LoopIcon), v.toggleLoop)
		toggle("kong-video-preview-fs-bottom", either(full, tx.RemoteDesktopExitFullScreen(), tx.RemoteDesktopFullScreen()), live.Just(false), func() kit.IconRef {
			if full() {
				return kit.RDExitFullIcon
			}
			return kit.RDFullScreenIcon
		}, v.toggleVideoPreviewFullScreen)
	})
}

func (v videoViewer) playButton(player *ui.VideoPlayer, label func() string) {
	p := v.p
	btn := ui.ButtonBase().Key("kong-video-preview-play").Label(label).Tooltip(label).Disabled(func() bool { return !player.Ready() }).OnClick(v.togglePlay).
		Style(s.Width(32), s.Height(32), s.Radius(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Accent),
			s.Hover(s.Background(p.Accent.Alpha(0.92))), s.Pressed(s.Background(p.Accent.Alpha(0.84))), s.Disabled(s.Background(s.RGBA(255, 255, 255, 0.14))))
	kit.ApplyInteractivePressScale(btn, 0.95, 0.92, false)
	btn.Children(func() {
		tone := func() s.Color {
			if player.Ready() {
				return p.AccentOnSolid
			}
			return videoMuted
		}
		kit.SwappingIcon(player.IsPlaying,
			func() { kit.PlayIcon.StandardView(tone).Style(s.X(0.5)) },
			func() { kit.PauseIcon.StandardView(tone) })
	})
}

// seekBar shows how far the video is, and which parts of it are on this device.
func (v videoViewer) seekBar(player *ui.VideoPlayer) {
	st := &v.VideoPreview
	ready := func() bool { return player.Ready() && player.Duration() > 0 }
	bar := ui.ButtonBase().Key("kong-video-preview-scrub").Label(v.tx.FilePreviewVideoSeek()).Disabled(func() bool { return !ready() }).
		Style(s.Grow(1), s.MinWidth(48), s.Height(22), s.Radius(6))
	dragged := kit.BindScrubberDrag(bar, ready, func(part float64) { player.Seek(time.Duration(float64(player.Duration()) * part)) })
	over, clock := kit.Over(bar), live.Every(kit.FilePreviewVideoPollDelay, func() bool { return !player.Ready() || player.Buffering() })
	type look struct {
		at     float32
		thumb  bool
		loaded []kit.LoadedPart
	}
	now := live.Memo(func() look {
		clock()
		l := look{thumb: over() || dragged() || player.IsPlaying()}
		if dur := player.Duration(); dur > 0 {
			l.at = float32(max(0.0, min(1.0, player.Position().Seconds()/dur.Seconds())))
		}
		if st.loaded != nil {
			l.loaded = st.loaded()
		}
		return l
	})
	ui.WatchFunc(now, func(_, _ look) { bar.Repaint() }, func(a, b look) bool {
		return a.at == b.at && a.thumb == b.thumb && slices.Equal(a.loaded, b.loaded)
	})
	bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		l := ui.Untrack(now)
		track := ui.Rect{X: r.X, Y: r.Y + (r.H-4.5)*0.5, W: r.W, H: 4.5}
		pt.Fill(track, s.RGBA(255, 255, 255, 0.18), 2.25)
		kit.DrawLoaded(pt, track, s.RGBA(255, 255, 255, 0.34), l.loaded)
		if l.at > 0 {
			pt.Fill(ui.Rect{X: r.X, Y: track.Y, W: r.W * l.at, H: 4.5}, v.p.Accent, 2.25)
		}
		if l.thumb {
			pt.Fill(ui.Rect{X: r.X + r.W*l.at - 5.5, Y: r.Y + r.H*0.5 - 5.5, W: 11, H: 11}, v.p.Accent, 5.5)
		}
	})
}
