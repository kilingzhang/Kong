package chat

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// pictures shows the pictures of a message: one in its own shape, several as
// tiles of one size.
func (m userMessage) pictures(pics *messagePictures) {
	n := len(pics.items)
	if n == 0 {
		return
	}
	room := func() float32 { return messagePictureRoom(m.Pv) }
	gallery := ui.Row().Style(s.Wrap(true), s.Gap(pictureGap))
	if !m.Low && n > 1 {
		gallery.Style(s.MaxWidth(func() float32 {
			w, _, columns := pictureTiles(n, room())
			return float32(columns)*w + float32(columns-1)*pictureGap
		}))
	}
	gallery.Children(func() {
		for i := range pics.items {
			m.picture(pics, i, room)
		}
	})
	if pics.comment != "" && !m.Low {
		m.fileComment(pics.comment)
	}
}

// pictureNow is what there is of a picture to show.
type pictureNow struct {
	Src     ui.ImageSource
	W, H    int
	OK      bool
	Loading bool
	Failure kit.ImageFailure
}

func pictureOf(thumb *AgentThumbEntry) pictureNow {
	if thumb == nil {
		return pictureNow{}
	}
	return pictureNow{thumb.Src, thumb.W, thumb.H, thumb.OK, thumb.Loading, thumb.Failure}
}

func (m userMessage) picture(pics *messagePictures, i int, room func() float32) {
	one, label := pics.items[i], pics.label(m.Tx, i)
	now := live.Memo(func() pictureNow {
		return pictureOf(m.Host.ToolCards().LoadImageThumbForServer(m.pictureServer(m.At, one), AgentMediaItemSource(one)))
	})
	shows := func() bool { return now().OK && now().Src != nil }
	opens := func() bool { return one.Path != "" || AgentMediaIsHTTPURL(one.URL) || shows() }
	size := func() (w, h float32) {
		switch {
		case m.Low:
			return 44, kit.AgentSidebarPreviewControlHeight
		case len(pics.items) == 1 && shows():
			return singlePictureTile(now().W, now().H, room())
		case len(pics.items) == 1:
			return singlePictureTile(0, 0, room())
		}
		w, h, _ = pictureTiles(len(pics.items), room())
		return w, h
	}
	width := func() float32 { w, _ := size(); return w }
	tile := ui.ButtonBase().Style(
		s.Width(width), s.Height(func() float32 { _, h := size(); return h }), s.MaxWidth(s.Percent(100)), s.MinWidth(0),
		s.Radius(10), s.Overflow(s.Clip), s.Justify(s.Center), s.Background(m.Tones.CardBg), s.BorderWidth(0.5), s.BorderColor(m.Tones.CardBorder), s.Pressed(s.Opacity(0.88)),
	).Label(label).Disabled(func() bool { return !opens() }).Tooltip(func() string {
		if opens() {
			return m.Tx.AgentPreviewFileTooltip(label)
		}
		return ""
	}).OnClick(func() { m.openMessagePicture(m.At, pics, m.Tx, i) })
	kit.KeepPreviewControlInView(tile, m.Low)
	tile.Children(func() {
		m.pictureIn(tile, now, label, width)
		if m.Low {
			return
		}
		if pics.numbered() {
			ui.Row().Style(s.Position(s.Absolute), s.Left(5), s.Top(5), s.Height(18), s.MinWidth(18), s.Padding(0, 5), s.Radius(9), s.Justify(s.Center), s.Background(s.RGBA(0, 0, 0, 0.55))).Children(func() {
				ui.Text(strconv.Itoa(i+1)).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.TextColor(s.RGBA(255, 255, 255, 0.95)), s.SingleLine(true))
			})
		}
		if one.Detail != "" && one.Detail != agentproto.ImageDetailAuto {
			ui.Box().Style(s.Position(s.Absolute), s.Right(5), s.Bottom(5), s.Padding(1, 5), s.Radius(4), s.Background(m.P.SurfaceRaised.Alpha(0.90)), s.BorderWidth(0.5), s.BorderColor(m.P.Border)).Children(func() {
				ui.Text(AgentImageDetailShortLabel(m.Tx, one.Detail)).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(m.P.Text), s.SingleLine(true))
			})
		}
	})
}

// pictureIn fills a tile with its picture, or says what is to come or why
// nothing did.
func (m userMessage) pictureIn(tile ui.Element, now func() pictureNow, label string, width func() float32) {
	ui.Show(func() bool { return now().Src != nil }, func() {
		ui.Image(func() ui.ImageSource { return now().Src }).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
		if m.Low {
			return
		}
		ui.Show(func() bool { return now().OK }, func() {
			ui.Row().Style(
				s.Position(s.Absolute), s.Right(6), s.Top(6), s.Width(22), s.Height(22), s.Radius(11), s.Justify(s.Center), s.Background(s.RGBA(0, 0, 0, 0.42)),
				ui.LiveOpacity(kit.Progress(kit.Over(tile)).Get),
			).Children(func() { kit.ZoomIcon.StandardView(s.RGBA(255, 255, 255, 0.92)) })
		})
	}, func() {
		if m.Low {
			kit.AgentVisionIcon.StandardView(m.Tones.Secondary)
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(8), s.Gap(4)).Children(func() {
			kit.AgentVisionIcon.StandardView(m.Tones.Secondary)
			ui.Text(func() string {
				if pic := now(); !pic.Loading && pic.Failure != kit.ImageFailureNone {
					return pic.Failure.Text(m.Tx)
				}
				return label
			}).Style(s.FontSize(kit.FontCaption), s.TextColor(m.Tones.Secondary), s.TextAlign(s.Center), s.MaxWidth(func() float32 { return width() - 14 }), s.MaxLines(2))
		})
	})
}

// soundNow is what is known of a recording but for how far it played.
type soundNow struct {
	source                   string
	loading, active, playing bool
	length                   time.Duration
}

// soundOf is what is known of one, a recording of server.
func (a *Controller) soundOf(server string, one agentproto.MediaInput) soundNow {
	voice, source := a.Host.Voice(), AgentMediaItemSource(one)
	now := soundNow{source: voice.ResolvedAudioSource(server, source), loading: voice.RemoteAudioLoading(server, source)}
	now.active, now.playing, _, now.length, _ = voice.AudioPlaybackState(now.source)
	if now.length <= 0 {
		now.length = a.agentMediaDuration(one)
	}
	if now.length <= 0 && now.source != "" && now.source != source {
		now.length = voice.ProbeAudioMeta(now.source).Duration
	}
	return now
}

func (m userMessage) sounds(items []agentproto.MediaInput) {
	if len(items) == 0 {
		return
	}
	ui.Column().Style(s.Gap(6), s.MinWidth(0)).Children(func() {
		for _, one := range items {
			m.sound(one)
		}
	})
}

// soundWave is the shape that stands for every recording.
var soundWave = [12]float32{0.35, 0.72, 0.50, 0.94, 0.62, 0.85, 0.42, 0.90, 0.58, 0.78, 0.48, 0.36}

func (m userMessage) sound(one agentproto.MediaInput) {
	p, tones, tx, source, label := m.P, m.Tones, m.Tx, AgentMediaItemSource(one), AgentMediaDisplayName(m.Tx, one)
	now := live.Memo(func() soundNow { return m.soundOf(m.At.ServerID, one) })
	tick := live.Every(75*time.Millisecond, func() bool { return now().playing })
	at := func() time.Duration {
		tick()
		_, _, pos, _, _ := m.Host.Voice().AudioPlaybackState(now().source)
		return pos
	}
	opens := one.Path != "" || AgentMediaIsHTTPURL(one.URL) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(one.URL)), "data:audio/")
	open := func() { m.Host.PreviewMediaAt(m.At, one, label) }
	tip := ""
	if opens {
		tip = tx.AgentPreviewFileTooltip(label)
	}

	player, playSize := ui.Row().Style(s.Width(260), s.MaxWidth(s.Percent(100)), s.Padding(7, 10), s.Radius(10), s.Gap(8), s.Background(tones.CardBg), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder)), float32(26)
	if m.Low {
		player.Style(s.Height(kit.AgentSidebarPreviewControlHeight), s.Padding(0, 6), s.Radius(6), s.Gap(5))
		playSize = 20
	}
	player.Children(func() {
		say := func() string {
			switch {
			case now().loading:
				return tx.FilePreviewLoading()
			case now().playing:
				return tx.AgentAudioStop()
			}
			return tx.AgentAudioPlay()
		}
		play := ui.ButtonBase().Style(
			s.Width(playSize), s.Height(playSize), s.Radius(playSize/2), s.Justify(s.Center), s.NoShrink(true),
			s.Background(p.Accent), s.Hover(s.Background(p.Accent.Alpha(0.92))), s.Pressed(s.Background(p.Accent.Alpha(0.84))),
		).Label(say).Tooltip(say).Disabled(func() bool { return source == "" || now().loading }).
			OnClick(func() { m.Host.Voice().ToggleAudioPlaybackForServer(m.At.ServerID, source) })
		kit.KeepPreviewControlInView(play, m.Low)
		play.Children(func() {
			ui.DynamicOn(func() kit.IconRef {
				switch {
				case now().loading:
					return kit.StatusWorkingIcon
				case now().playing:
					return kit.PauseIcon
				}
				return kit.PlayIcon
			}, func(icon kit.IconRef) { icon.StandardView(p.AccentOnSolid) })
		})

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				name := ui.ButtonBase().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Start), s.Radius(4), s.Hover(s.Background(p.Hover))).
					Label(label).Tooltip(tip).Disabled(!opens).OnClick(open)
				kit.KeepPreviewControlInView(name, m.Low)
				name.Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
				})
				ui.Show(func() bool { return now().active || now().length > 0 }, func() {
					ui.Text(func() string {
						switch {
						case now().active && now().length > 0:
							return kit.FormatAudioClock(at()) + " / " + kit.FormatAudioClock(now().length)
						case now().active:
							return kit.FormatAudioClock(at())
						}
						return kit.FormatAudioClock(now().length)
					}).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(tones.Secondary), s.SingleLine(true), s.NoShrink(true))
				})
			})
			if m.Low {
				return
			}
			wave := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(12), s.Radius(3)).Label(label).Tooltip(tip).Disabled(!opens).OnClick(open)
			played := func() float32 { // less than zero where nothing plays
				if !now().active {
					return -1
				}
				if now().length <= 0 {
					return 0
				}
				return float32(max(0, min(1, at().Seconds()/now().length.Seconds())))
			}
			bars := len(soundWave)
			lit := ui.NewMemo(func() int {
				frac := played()
				if frac < 0 {
					return -1
				}
				return min(bars, int(frac*float32(bars))+1)
			})
			wave.Draw(func(pt *ui.Painter, r ui.Rect) {
				const gap = float32(2.5)
				w := max(1.5, min(3.5, (r.W-float32(bars-1)*gap)/float32(bars)))
				for b, high := range soundWave {
					x := r.X + float32(b)*(w+gap)
					if x+w > r.X+r.W {
						break
					}
					col := tones.CardBorder
					switch n := lit.Peek(); {
					case n < 0:
						col = tones.Secondary.Alpha(0.38)
					case b < n:
						col = p.Accent
					}
					h := max(3, high*r.H)
					pt.Fill(ui.Rect{X: x, Y: r.Y + (r.H-h)/2, W: w, H: h}, col, w/2)
				}
			})
			ui.Watch(lit.Get, func(_, _ int) { wave.Repaint() })
		})
	})
}

func (m userMessage) files(items []agentproto.MediaInput) {
	if len(items) == 0 {
		return
	}
	ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
		for _, one := range items {
			name, tip, opens := AgentMediaDisplayName(m.Tx, one), "", one.Path != "" || AgentMediaIsHTTPURL(one.URL)
			if opens {
				tip = m.Tx.AgentPreviewFileTooltip(name)
			}
			chip := ui.ButtonBase().Style(
				s.Height(24), s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Padding(0, 8), s.Radius(6), s.Gap(5), s.Background(m.Tones.CardBg), s.BorderWidth(0.5), s.BorderColor(m.Tones.CardBorder),
				s.Hover(s.Background(m.P.Hover)), s.Pressed(s.Background(m.P.Pressed)),
			).Label(name).Tooltip(tip).Disabled(!opens).OnClick(func() { m.AgentOpenMediaSource(m.At, one) })
			kit.KeepPreviewControlInView(chip, m.Low)
			chip.Children(func() {
				AgentComposerFileIcon(AgentMediaItemSource(one)).StandardView(m.Tones.Secondary).Style(s.NoShrink(true))
				ui.Text(name).Style(s.FontSize(kit.FontCaption), s.TextColor(m.Tones.Secondary), s.MaxWidth(170), s.MinWidth(0), s.SingleLine(true))
			})
		}
	})
}
