package markdown

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// row is the box of a card that says one thing: that a file is missing, or
// elsewhere, or did not load.
func (v mediaView) row(width float32) s.Attr {
	return s.Of(s.Width(width), s.MaxWidth(s.Percent(100)), s.Padding(10, 12), s.Radius(12), s.Gap(10), s.Align(s.Center),
		s.Background(v.tones.CardBg), s.BorderWidth(0.5), s.BorderColor(v.tones.CardBorder))
}

// pressable is the look of a card, or of a button in one, under the pointer.
func (v mediaView) pressable() s.Attr {
	return s.Of(s.Hover(s.Background(v.p.Hover)), s.Pressed(s.Background(v.p.Pressed)))
}

// badge is the small square with an icon that such a card begins with.
func (v mediaView) badge(icon kit.IconRef, col, ground s.Color, look ...s.Attr) {
	ui.Box().Style(s.Width(32), s.Height(32), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(ground)).
		Style(look...).Children(func() { icon.StandardView(col) })
}

// words are a card's title and the line under it.
func (v mediaView) words(title, under string, wrap bool) {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
		ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(v.p.Text), s.SingleLine(true), s.Ellipsis("…"))
		line := ui.Text(under).Style(s.FontSize(kit.FontCaption), s.TextColor(v.tones.Secondary))
		if !wrap {
			line.Style(s.SingleLine(true), s.Ellipsis("…"))
		}
	})
}

// iconButton is a square button of size with an icon, in a card's controls.
func (v mediaView) iconButton(size, radius float32, icon kit.IconRef, col s.Color, label string, click func()) {
	ui.ButtonBase().Label(label).Tooltip(label).OnClick(click).
		Style(s.Width(size), s.Height(size), s.Radius(radius), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), v.pressable()).
		Children(func() { icon.StandardView(col) })
}

// textButton is a small raised button with words.
func (v mediaView) textButton(label string, side float32, click func()) {
	ui.ButtonBase().Label(label).Tooltip(label).OnClick(click).
		Style(s.Height(26), s.Padding(0, side), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Background(v.p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(v.tones.CardBorder), s.Hover(s.Background(v.p.Hover))).
		Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontCaption), s.TextColor(v.p.Text), s.SingleLine(true))
		})
}

// openHere opens the file of c in the file preview beside the document.
func (v mediaView) openHere(c mediaCard) {
	v.PauseInlineVideo()
	v.host.OpenFilePreviewFromBlock(v.BlockID, v.BaseDir, c.item.resolved, c.serverID)
}

// loadImage loads the image item of a document whose files are on serverID.
func (ctl *Controller) loadImage(item mediaItem, serverID, baseDir string) ImageThumb {
	if item.web {
		return ctl.host.LoadWebPicture(item.rawDest)
	}
	return ctl.host.LoadMarkdownImage(serverID, baseDir, item.rawDest)
}

func (v mediaView) image(c mediaCard) {
	thumb := live.Read(func() ImageThumb { return v.loadImage(c.item, c.serverID, v.BaseDir) })
	searching := c.searching && thumb.Failure == kit.ImageFailureMissing
	switch {
	case thumb.OK && thumb.Src != nil:
		v.picture(c, thumb.Src)
	case !thumb.Loading && !searching && thumb.Failure != kit.ImageFailureNone:
		v.failedImage(c, thumb.Failure)
	default:
		v.imageToCome(c, searching || thumb.Loading)
	}
}

func (v mediaView) picture(c mediaCard, src ui.ImageSource) {
	tip := c.item.title
	if tip == "" {
		tip = v.tx.AgentImagePreviewTitle()
	}
	w, h := ui.ImageSize(src)
	ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Key("md-img-open-"+c.key).
		Role(ui.RoleImage).Label(c.item.alt).Tooltip(tip).
		OnClick(func() { v.openImage(c.item) }).
		Style(s.Cursor(s.CursorZoomIn), s.BorderWidth(1), s.BorderColor(v.tones.CardBorder), kit.Hovered(s.BorderColor(v.p.Accent.Alpha(0.65))),
			live.Style(func() s.Attr {
				maxW, maxH := v.inlineImageBounds()
				dispW, dispH := kit.FitMediaBoxSize(w, h, maxW, maxH)
				if dispW <= 0 || dispH <= 0 {
					return s.Of(s.MaxWidth(maxW), s.MaxHeight(maxH), s.Radius(8))
				}
				return s.Of(s.Width(dispW), s.MaxWidth(s.Percent(100)), s.Height(s.Auto), s.MaxHeight(dispH), s.AspectRatio(w/h),
					s.Radius(min(8, max(3, min(dispW, dispH)*0.2))))
			}))
}

// imageToCome is the name of an image that loads, or that Kong does not load.
func (v mediaView) imageToCome(c mediaCard, loading bool) {
	ui.Row().Role(ui.RoleImage).Label(c.item.alt).
		Style(s.Padding(6, 10), s.Radius(6), s.Gap(6), s.Align(s.Center), s.Background(v.tones.CardBg), s.BorderWidth(0.5), s.BorderColor(v.tones.CardBorder)).
		Children(func() {
			if loading {
				kit.RenderPixelOrbitSpinner(14, kit.IsDark(), v.p, kit.MotionContextDisabled())
			}
			ui.Text(imageLabel(c.item)).Style(s.FontSize(kit.FontLabel), s.TextColor(v.tones.Secondary), s.SingleLine(true), s.Ellipsis("…"))
		})
}

func imageLabel(item mediaItem) string {
	if item.alt != "" {
		return item.alt
	}
	if name := kit.WebAddressFile(item.rawDest); item.web && name != "" {
		return name
	}
	return kit.RemotePathBase(item.rawDest)
}

// openImage previews the clicked image among all its document shows.
func (v mediaView) openImage(clicked mediaItem) {
	d := v.document()
	var images []PreviewImage
	index := -1
	for block := 1; block < d.Len(); block++ {
		items, ok := v.extractMediaParagraph(d, block, v.BaseDir, true, v.Web)
		if !ok {
			continue
		}
		for _, item := range items {
			if item.kind != MediaImage {
				continue
			}
			if index < 0 && item.rawDest == clicked.rawDest && item.alt == clicked.alt {
				index = len(images)
			}
			images = append(images, PreviewImage{Label: imageLabel(item), Load: func() ImageThumb {
				server, _ := v.serverOf(item)
				return v.loadImage(item, server, v.BaseDir)
			}})
		}
	}
	if index >= 0 {
		v.host.OpenImagePreview(images, index)
	}
}

// failedImage says which picture failed and why, and loads it again when
// tapped.
func (v mediaView) failedImage(c mediaCard, failure kit.ImageFailure) {
	label, reason := imageLabel(c.item), failure.Text(v.tx)
	buttonH := float32(28)
	if kit.UsesTouchControls() {
		buttonH = 36
	}
	ui.ButtonBase().Key("md-img-failed-"+c.key).Label(v.tx.AgentRetryAction()+": "+label+". "+reason).
		Style(v.row(440), v.pressable()).
		OnClick(func() {
			if c.item.web {
				v.host.RetryWebPicture(c.item.rawDest)
			} else {
				v.host.RetryMarkdownImage(c.serverID, v.BaseDir, c.item.rawDest)
			}
		}).
		Children(func() {
			v.badge(kit.AgentVisionIcon, v.tones.Secondary, v.p.SurfaceRaised, s.BorderWidth(0.5), s.BorderColor(v.tones.CardBorder))
			v.words(label, reason, true)
			ui.Row().Style(s.Height(buttonH), s.Padding(0, 11), s.Radius(6), s.Gap(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Background(v.p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(v.p.BorderStrong)).Children(func() {
				kit.RefreshIcon.StandardView(v.p.Text)
				ui.Text(v.tx.AgentRetryAction()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(v.p.Text), s.SingleLine(true))
			})
		})
}

// videoCard is a video with what its card says about it and does with it.
type videoCard struct {
	mediaView
	mediaCard
	title, fileName string
	// open opens the video in the file preview, or in the browser when it is
	// on the web. openLabel says which.
	open      func()
	openLabel string
	backdrop  s.Color
}

func (v mediaView) video(c mediaCard) {
	card := videoCard{mediaView: v, mediaCard: c, fileName: kit.RemotePathBase(c.item.resolved), title: c.item.alt,
		open: func() { v.openHere(c) }, openLabel: v.tx.FilePreviewOpenSplit(), backdrop: s.RGBA(18, 20, 27, 0.96)}
	if kit.IsDark() {
		card.backdrop = s.RGBA(12, 14, 20, 1)
	}
	if c.item.web {
		card.fileName, card.openLabel = kit.WebAddressFile(c.item.resolved), v.tx.AgentOpenURL()
		card.open = func() {
			v.PauseInlineVideo()
			if v.openLink != nil {
				v.openLink(c.item.resolved)
			}
		}
	}
	if card.title == "" {
		card.title = card.fileName
	}
	switch {
	case c.remote:
		card.elsewhere()
	case !c.item.exists:
		card.missing()
	default:
		card.here()
	}
}

func (v videoCard) missing() {
	ui.Row().Style(v.row(440)).Children(func() {
		v.badge(kit.FileVideoIcon, v.tones.Secondary, v.p.SurfaceRaised, s.BorderWidth(0.5), s.BorderColor(v.tones.CardBorder))
		v.words(v.title, v.tx.FilePreviewNotFoundTitle()+" · "+v.fileName, false)
	})
}

// elsewhere is the card of a video on another computer, which the file preview
// plays.
func (v videoCard) elsewhere() {
	ui.ButtonBase().Key("md-video-remote-"+v.mediaCard.key).Label(v.title).Tooltip(v.tx.FilePreviewOpenSplit()).OnClick(v.open).
		Style(v.row(440), v.pressable()).
		Children(func() {
			v.badge(kit.FileVideoIcon, v.p.Accent, v.p.AccentContainer)
			v.words(v.title, v.fileName, false)
			kit.ExternalOpenIcon.StandardView(v.tones.Secondary).Style(s.NoShrink(true))
		})
}

// state returns the inline player where it is this card's.
func (v videoCard) state() *InlineVideoState {
	if iv := &v.InlineVideo; iv.Key == v.mediaCard.key && iv.Path == v.item.resolved {
		return iv
	}
	return nil
}

func (v videoCard) player() *ui.VideoPlayer {
	if iv := v.state(); iv != nil {
		return iv.Player
	}
	return nil
}

// size is the width of the card and the height of the picture in it.
func (v videoCard) size() (cardW, stageH float32) {
	maxW, maxH := v.inlineVideoBounds()
	if player := v.player(); player != nil && player.Err() == nil {
		vw, vh := player.Size()
		return SizeInlineVideoCard(vw, vh, maxW, maxH)
	}
	return min(maxW, InlineMarkdownVideoIdleMaxWidth), min(InlineMarkdownVideoIdleStageHeight, maxH)
}

// here is the card of a video this device plays: a player opens when the user
// first plays it.
func (v videoCard) here() {
	live.Sync(func() {
		if v.player() != nil && !v.InlineVideo.ModTime.Equal(v.item.modTime) {
			v.CloseInlineVideo() // the file was written anew
		}
	})
	cardW, stageH := live.Two(v.size)
	ui.Column().Style(s.Width(cardW), s.MaxWidth(s.Percent(100)), s.Radius(12), s.Overflow(s.Clip),
		s.Background(v.tones.CardBg), s.BorderWidth(0.5), s.BorderColor(v.tones.CardBorder)).Children(func() {
		live.From(v.player, func(player *ui.VideoPlayer) {
			if player == nil {
				v.idle(stageH)
				return
			}
			ui.Show(func() bool { return player.Err() != nil }, v.broken, func() {
				v.stage(player, stageH)
				v.controls(player)
			})
		})
	})
}

func (v videoCard) broken() {
	ui.Row().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(10), s.Align(s.Center)).Children(func() {
		kit.StatusErrorIcon.StandardView(v.p.Danger).Style(s.NoShrink(true))
		v.words(v.title, v.tx.FilePreviewVideoError(), false)
		v.textButton(v.openLabel, 9, v.open)
	})
}

// playPause plays player, for which all else that plays stops, or pauses it.
func (v videoCard) playPause(player *ui.VideoPlayer) {
	if !player.Ready() {
		return
	}
	if player.Playing() {
		player.Pause()
		return
	}
	v.host.StopAudioPlayback()
	v.host.PauseExplorerVideoPreviews()
	player.Play()
}

// openLarge moves player, or a new one, to the large preview.
func (v videoCard) openLarge(player *ui.VideoPlayer) {
	v.host.OpenVideoPreview(VideoPreviewRequest{
		Title: v.title, Path: v.item.resolved, ModTime: v.item.modTime, Size: v.item.size,
		BlockID: v.BlockID, BaseDir: v.BaseDir, Borrowed: player, FromInline: player != nil,
	})
}

// overStage is a layer over the picture that lets presses through.
func overStage(what func()) {
	ui.Column().Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).
		IgnoreInput(true).Children(what)
}

// playCircle is the round play mark in the middle of a picture.
func playCircle(size float32, look ...s.Attr) ui.Element {
	return ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, 0.24))).
		Style(look...).Children(func() {
		kit.PlayIcon.StandardView(s.RGBA(255, 255, 255, 0.96)).Style(s.X(1))
	})
}

func (v videoCard) stage(player *ui.VideoPlayer, height func() float32) {
	inPreview := live.Of(func() bool { return v.host.IsVideoPlayerInLightbox(player) })
	twice := false
	stage := ui.ButtonBase().Key("md-video-stage-"+v.mediaCard.key).Label(v.title).
		Style(s.Width(s.Fill), s.Height(height), s.Overflow(s.Clip), s.Background(v.backdrop)).
		OnClick(func() {
			if inPreview() {
				return
			}
			v.playPause(player)
			if twice {
				v.openLarge(player)
			}
		})
	stage.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			twice = ev.Clicks == 2
		}
	})
	stage.Children(func() {
		live.Show(inPreview, func() {
			overStage(func() {
				kit.RDFullScreenIcon.StandardView(s.RGBA(255, 255, 255, 0.72))
				ui.Text(v.tx.MdVideoPreviewTitle()).Style(s.FontSize(kit.FontLabel), s.TextColor(s.RGBA(255, 255, 255, 0.72)), s.SingleLine(true))
			})
		}, func() {
			ui.Video(player).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
			ui.DynamicOn(func() string {
				switch {
				case player.Buffering() || !player.Ready():
					return "waiting"
				case !player.IsPlaying():
					return "paused"
				}
				return ""
			}, func(state string) {
				switch state {
				case "waiting":
					kit.RenderVideoWaiting(v.tx, player.Buffering, nil)
				case "paused":
					overStage(func() { playCircle(44, s.Background(s.RGBA(12, 14, 20, 0.62))) })
				}
			})
		})
	})
}

// playButton is the round button that plays and pauses, whose icon is in offCol
// while off holds.
func (v mediaView) playButton(size float32, icon func() kit.IconRef, label func() string, off func() bool, offCol s.Color, click func()) ui.Element {
	btn := ui.ButtonBase().Label(label).Tooltip(label).Disabled(off).OnClick(click).
		Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(v.p.Accent),
			s.Hover(s.Background(v.p.Accent.Alpha(0.92))), s.Pressed(s.Background(v.p.Accent.Alpha(0.84))))
	return btn.Children(func() {
		ui.DynamicOn(icon, func(icon kit.IconRef) {
			mark := icon.StandardView(func() s.Color {
				if off() {
					return offCol
				}
				return v.p.AccentOnSolid
			})
			if icon == kit.PlayIcon {
				mark.Style(s.X(0.5))
			}
		})
	})
}

// clock is a time of a video in the controls.
func (v mediaView) clock(at func() string, look ...s.Attr) {
	ui.Text(at).Style(v.mono, s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true)).Style(look...)
}

// seekBar shows how far something played, and goes where it is pressed or
// dragged.
type seekBar struct {
	// thick is the height of the line, in ground until where it played.
	thick  float32
	ground s.Color
	on     func() bool
	// at is the part played, from 0 to 1.
	at   func() float32
	seek func(part float64)
	// knob, when set, tells whether a knob marks the place.
	knob func(over, dragged bool) bool
}

func (v mediaView) seekBar(b seekBar, look ...s.Attr) {
	bar := ui.ButtonBase().Label(v.tx.FilePreviewVideoSeek()).Disabled(func() bool { return !b.on() }).Style(look...)
	dragged := kit.BindScrubberDrag(bar, b.on, b.seek)
	over := kit.Over(bar)
	at := ui.NewMemo(func() float32 { return max(0, min(1, b.at())) })
	knob := ui.NewMemo(func() bool { return b.knob != nil && b.knob(over(), dragged()) })
	ui.Watch(func() [2]any { return [2]any{at.Get(), knob.Get()} }, func(_, _ [2]any) { bar.Repaint() })
	bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		y, until := r.Y+(r.H-b.thick)/2, r.W*at.Peek()
		pt.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: b.thick}, b.ground, 2)
		if until > 0 {
			pt.Fill(ui.Rect{X: r.X, Y: y, W: until, H: b.thick}, v.p.Accent, 2)
		}
		if knob.Peek() {
			pt.Fill(ui.Rect{X: r.X + until - 4.5, Y: r.Y + r.H/2 - 4.5, W: 9, H: 9}, v.p.Accent, 4.5)
		}
	})
}

// played is the part of dur before pos.
func played(pos, dur time.Duration) float32 {
	if dur <= 0 {
		return 0
	}
	return float32(pos.Seconds() / dur.Seconds())
}

func (v videoCard) controls(player *ui.VideoPlayer) {
	tx := v.tx
	either := func(on func() bool, yes, no string) func() string {
		return func() string {
			if on() {
				return yes
			}
			return no
		}
	}
	muted := live.Of(player.Muted)
	timeLook := s.Of(s.FontSize(live.Read(func() float32 { return v.host.ScaledCardMonoFont(kit.FontCaption) })), s.TextColor(v.p.Muted))
	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
		play := v.playButton(28, func() kit.IconRef {
			if player.IsPlaying() {
				return kit.PauseIcon
			}
			return kit.PlayIcon
		}, either(player.IsPlaying, tx.FilePreviewVideoPause(), tx.FilePreviewVideoPlay()), func() bool { return !player.Ready() }, v.p.Muted, func() { v.playPause(player) }).
			Style(s.Disabled(s.Background(v.p.SurfaceRaised)))
		if !kit.MotionContextDisabled() && !kit.UsesTouchControls() {
			play.Style(s.Pressed(s.Scale(0.95)))
		}

		v.clock(func() string { return kit.FormatMediaClock(player.Position()) }, timeLook)
		v.seekBar(seekBar{
			thick: 4, ground: v.p.BorderStrong.Alpha(0.9),
			on:   func() bool { return player.Ready() && player.Duration() > 0 },
			at:   func() float32 { return played(player.Position(), player.Duration()) },
			seek: func(part float64) { player.Seek(time.Duration(float64(player.Duration()) * part)) },
			knob: func(over, dragged bool) bool { return over || dragged || player.IsPlaying() },
		}, s.Grow(1), s.MinWidth(36), s.Height(20), s.Radius(6))
		v.clock(func() string { return kit.FormatMediaClock(player.Duration()) }, timeLook)

		toggle := func(label func() string, on func() bool, icon func() kit.IconRef, click func()) {
			btn := ui.ButtonBase().Label(label).Tooltip(label).OnClick(click).
				Style(s.Width(26), s.Height(26), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
			kit.StyleMediaToggle(v.p, btn, on)
			btn.Children(func() {
				ui.DynamicOn(icon, func(icon kit.IconRef) { icon.StandardView(v.p.Muted) })
			})
		}
		toggle(either(muted, tx.FilePreviewVideoUnmute(), tx.FilePreviewVideoMute()), muted, func() kit.IconRef {
			if muted() {
				return kit.SpeakerMutedIcon
			}
			return kit.SpeakerLoudIcon
		}, func() {
			v.InlineVideo.Muted = !player.Muted()
			player.SetMuted(v.InlineVideo.Muted)
		})
		toggle(live.Just(tx.FilePreviewVideoLoop()), live.Of(player.Loop), live.Just(kit.LoopIcon), func() {
			v.InlineVideo.Loop = !player.Loop()
			player.SetLoop(v.InlineVideo.Loop)
		})
		v.iconButton(26, 7, kit.RDFullScreenIcon, v.p.Muted, tx.MdVideoPreviewOpen(), func() { v.openLarge(player) })
		v.iconButton(26, 6, kit.ExternalOpenIcon, v.p.Muted, v.openLabel, v.open)
	})
}

// idle is the card before the video plays, which opens no player yet.
func (v videoCard) idle(height func() float32) {
	tx, item := v.tx, v.item
	runtimeReady := live.Read(v.host.RuntimeReady)
	failed := live.Read(func() bool { iv := v.state(); return iv != nil && iv.ErrMsg != "" })
	badge := strings.ToUpper(strings.TrimPrefix(kit.RemotePathExt(v.fileName), "."))
	if badge == "" {
		badge = "VIDEO"
	}
	stage := ui.ButtonBase().Group().Key("md-video-poster-"+v.mediaCard.key).Label(tx.FilePreviewVideoPlay()+": "+v.title).Tooltip(tx.FilePreviewVideoPlay()).
		Style(s.Width(s.Fill), s.Height(height), s.Overflow(s.Clip), s.Background(v.backdrop)).
		OnClick(func() {
			if v.host.RuntimeReady() {
				v.toggleInlineVideo(v.mediaCard.key, item.resolved, item.modTime)
			} else {
				v.open()
			}
		})
	stage.Children(func() {
		overStage(func() {
			circle := playCircle(48, s.Background(s.RGBA(255, 255, 255, 0.16)), s.GroupHover(s.Background(v.p.Accent)), s.GroupPressed(s.Background(v.p.Accent.Alpha(0.88))))
			if !kit.MotionContextDisabled() {
				circle.Style(s.GroupPressed(s.Scale(0.94)))
			}
		})
		ui.Row().IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(10), s.Top(10), s.Padding(2, 7), s.Radius(6), s.Gap(4), s.Align(s.Center),
			s.Background(s.RGBA(255, 255, 255, 0.10)), s.BorderWidth(0.5), s.BorderColor(s.RGBA(255, 255, 255, 0.14))).Children(func() {
			kit.FileVideoIcon.StandardView(s.RGBA(255, 255, 255, 0.84))
			ui.Text(badge).Style(v.mono, s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(s.RGBA(255, 255, 255, 0.88)), s.SingleLine(true))
		})
	})

	under := v.fileName
	switch {
	case failed:
		under = tx.FilePreviewVideoError()
	case item.size > 0 && v.title != v.fileName:
		under = fmt.Sprintf("%s · %s", v.fileName, kit.FormatByteSize(item.size))
	case item.size > 0:
		under = kit.FormatByteSize(item.size)
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
		v.words(v.title, under, false)
		if failed && runtimeReady && !item.web {
			v.textButton(tx.FilePreviewOpenExternal(), 8, func() {
				go func() { _ = mygo.Shell.OpenPath(item.resolved) }()
			})
		}
		v.iconButton(28, 7, kit.RDFullScreenIcon, v.tones.Secondary, tx.MdVideoPreviewOpen(), func() { v.openLarge(nil) })
		v.iconButton(28, 7, kit.ExternalOpenIcon, v.tones.Secondary, v.openLabel, v.open)
	})
}

// audioState is what is known of a recording but for how far it played.
type audioState struct {
	source          string
	loading         bool
	active, playing bool
	length          time.Duration
}

func (v mediaView) audio(c mediaCard) {
	tx, item := v.tx, c.item
	embedded := len(item.resolved) >= 11 && strings.EqualFold(item.resolved[:11], "data:audio/")
	fileName := kit.RemotePathBase(item.resolved)
	if embedded {
		fileName = "audio"
	}
	title := item.alt
	if title == "" {
		title = fileName
	}
	if !c.remote && !item.exists && !embedded {
		ui.Row().Style(v.row(340), s.Padding(9, 12)).Children(func() {
			kit.SpeakerLoudIcon.StandardView(v.tones.Secondary).Style(s.NoShrink(true))
			v.words(title, tx.FilePreviewNotFoundTitle()+" · "+fileName, false)
		})
		return
	}

	st := live.Memo(func() audioState {
		a := audioState{source: v.host.ResolvedAudioSource(c.serverID, item.resolved), loading: v.host.RemoteAudioLoading(c.serverID, item.resolved)}
		a.active, a.playing, _, a.length = v.host.AudioPlaybackState(a.source)
		if a.length <= 0 && (!c.remote || a.source != item.resolved || embedded) {
			a.length = max(0, v.host.AudioDurationMeta(a.source))
		}
		return a
	})
	// How far it played goes by a clock of its own, which only the time and the
	// bar follow.
	every := 75 * time.Millisecond
	if kit.MotionContextDisabled() {
		every = 250 * time.Millisecond
	}
	tick := live.Every(every, func() bool { return st().playing })
	position := func() time.Duration {
		tick()
		_, _, pos, _ := v.host.AudioPlaybackState(st().source)
		return pos
	}
	canSeek := func() bool { return st().active && st().length > 0 }

	ui.Row().Style(v.row(360), s.Padding(8, 12)).Children(func() {
		v.playButton(30, func() kit.IconRef {
			switch {
			case st().loading:
				return kit.StatusWorkingIcon
			case st().playing:
				return kit.PauseIcon
			}
			return kit.PlayIcon
		}, func() string {
			switch {
			case st().loading:
				return tx.FilePreviewLoading()
			case st().playing:
				return tx.AgentAudioStop()
			}
			return tx.AgentAudioPlay()
		}, func() bool { return item.resolved == "" || st().loading }, v.p.AccentOnSolid, func() { v.host.ToggleAudioPlaybackForServer(c.serverID, item.resolved) })

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(title).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(v.p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				ui.Show(func() bool { return st().active || st().length > 0 }, func() {
					v.clock(func() string {
						switch {
						case canSeek():
							return kit.FormatAudioClock(position()) + " / " + kit.FormatAudioClock(st().length)
						case st().active:
							return kit.FormatAudioClock(position())
						}
						return kit.FormatAudioClock(st().length)
					}, s.FontSize(kit.FontCaption), s.TextColor(v.tones.Secondary))
				})
			})
			v.seekBar(seekBar{
				thick: 3.5, ground: v.p.BorderStrong.Alpha(0.85), on: canSeek,
				at: func() float32 {
					if !canSeek() {
						return 0
					}
					return played(position(), st().length)
				},
				seek: v.host.SeekAudioPlayback,
			}, s.Width(s.Fill), s.Height(14), s.Radius(4))
		})
		if !embedded {
			v.iconButton(26, 6, kit.ExternalOpenIcon, v.tones.Secondary, tx.FilePreviewOpenSplit(), func() {
				v.host.OpenFilePreviewFromBlock(v.BlockID, v.BaseDir, item.resolved, c.serverID)
			})
		}
	})
}
