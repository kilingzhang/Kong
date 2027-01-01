package explorer

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// clockSteps is how often the clock of a sound that plays goes on.
const clockSteps = 100 * time.Millisecond

func shareOf(at, length time.Duration) float32 {
	if length <= 0 {
		return 0
	}
	return float32(max(0, min(1, at.Seconds()/length.Seconds())))
}

// playButton starts and stops what plays, size across.
func (d *preview) playButton(key string, size float32, label func() string, can, playing func() bool, play func()) {
	p := d.p
	can = live.Of(can)
	btn := ui.ButtonBase().Key(key+d.id).Label(label).Tooltip(label).Disabled(func() bool { return !can() }).OnClick(play).Style(
		s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true), s.Background(p.SurfaceRaised), s.TextColor(p.Muted),
		s.When(can, s.Background(p.Accent), s.TextColor(p.AccentOnSolid), kit.Hovered(s.Background(p.Accent.Alpha(0.92))), s.Pressed(s.Background(p.Accent.Alpha(0.84)))))
	if !d.still && !d.touch {
		btn.Style(s.Pressed(s.Scale(0.96)))
	}
	btn.Children(func() {
		kit.SwappingIcon(playing, func() { kit.PlayIcon.StandardView(s.Color{}) }, func() { kit.PauseIcon.StandardView(s.Color{}) })
	})
}

// seekBar shows how far something plays, and goes to where it is pressed.
type seekBar struct {
	key, label string
	high, knob float32
	track      s.Color
	share      func() float32
	loaded     func() []kit.LoadedPart // nil where all of it is here
	knobbed    func() bool             // the knob shows, besides under the pointer
	can        func() bool
	seek       func(share float64)
}

func (d *preview) seekBar(o seekBar) ui.Element {
	const thick = 4
	p := d.p
	can := live.Of(o.can)
	bar := ui.ButtonBase().Key(o.key+d.id).Label(o.label).Disabled(func() bool { return !can() }).Style(s.Height(o.high), s.Radius(6))
	dragged := kit.BindScrubberDrag(bar, can, o.seek)
	type drawn struct {
		x    float32 // in pixels, which is all that shows of a step
		knob bool
	}
	knobbed := live.Of(o.knobbed)
	at := ui.NewMemo(func() drawn {
		return drawn{float32(math.Round(float64(o.share()*bar.Size().Get().Width*2)) / 2), dragged() || knobbed() || kit.Over(bar)()}
	})
	ui.Watch(at.Get, func(_, _ drawn) { bar.Repaint() })
	loaded := func() []kit.LoadedPart { return nil }
	if o.loaded != nil {
		loaded = live.Memo(o.loaded)
		ui.WatchFunc(loaded, func(_, _ []kit.LoadedPart) { bar.Repaint() }, slices.Equal[[]kit.LoadedPart])
	}
	return bar.Draw(func(pt *ui.Painter, r ui.Rect) {
		now, y := at.Peek(), r.Y+(r.H-thick)/2
		track := ui.Rect{X: r.X, Y: y, W: r.W, H: thick}
		pt.Fill(track, o.track, thick/2)
		kit.DrawLoaded(pt, track, p.Muted.Alpha(0.5), loaded())
		if now.x > 0 {
			pt.Fill(ui.Rect{X: r.X, Y: y, W: now.x, H: thick}, p.Accent, thick/2)
		}
		if now.knob {
			pt.Fill(ui.Rect{X: r.X + now.x - o.knob/2, Y: r.Y + (r.H-o.knob)/2, W: o.knob, H: o.knob}, p.Accent, o.knob/2)
		}
	})
}

// sound is what is known of a sound file and of its playing.
type sound struct {
	meta            AudioMeta
	active, playing bool
	at, length      time.Duration
	err             string
}

func (d *preview) audio() {
	p, tx, host := d.p, d.tx, d.ex.host
	source := func() string { return d.fp.mediaSourcePath() }
	plays := live.Of(func() bool { _, playing, _, _, _ := host.AudioPlaybackState(source()); return playing })
	tick := live.Every(clockSteps, plays)
	now := live.Memo(func() sound {
		tick()
		meta := host.ProbeAudioMeta(source())
		active, playing, at, length, err := host.AudioPlaybackState(source())
		if length <= 0 {
			length = meta.Duration
		}
		if !active {
			at = 0
		}
		return sound{meta, active, playing, at, length, kit.FirstNonEmptyString(err, meta.Err)}
	})
	ui.Column().Key("fp-audio-wrap-"+d.id).Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24)).Children(func() {
		ui.Column().Key("fp-audio-card-"+d.id).Style(s.Width(s.Percent(100)), s.MaxWidth(440), s.Padding(22, 24), s.Radius(14), s.Gap(16),
			s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border)).Children(func() {
			ui.Row().Style(s.Gap(12)).Children(func() {
				ui.Box().Style(s.Width(34), s.Height(34), s.Radius(10), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Background(p.AccentContainer), s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.24))).
					Children(func() { kit.AudioWaveIcon.StandardView(p.AccentOnContainer) })
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					line(kit.RemotePathBase(d.fp.path), kit.FontReading, s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
					line(tx.AgentAudioPreviewSubtitle(), kit.FontLabel, s.TextColor(p.Muted))
				})
			})
			live.From(func() AudioMeta { return now().meta }, d.soundBadges)
			ui.Row().Style(s.Gap(12)).Children(func() {
				d.playButton("fp-audio-play-", 38, func() string { return pick(now().playing, tx.AgentAudioStop(), tx.AgentAudioPlay()) },
					func() bool { return now().meta.Err == "" || now().active }, func() bool { return now().playing },
					func() { host.ToggleAudioPlayback(source()) })
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
					d.seekBar(seekBar{
						key: "fp-audio-scrub-", label: tx.AgentAudioPreviewSubtitle(), high: 20, knob: 10, track: p.Border.Alpha(0.9),
						share:   func() float32 { return shareOf(now().at, now().length) },
						knobbed: func() bool { return now().active },
						can:     func() bool { return now().length > 0 && now().meta.Err == "" },
						seek: func(share float64) {
							if active, _, _, _, _ := host.AudioPlaybackState(source()); !active {
								host.ToggleAudioPlayback(source())
							}
							host.SeekAudioPlayback(share)
						},
					})
					ui.Row().Style(s.Justify(s.SpaceBetween)).Children(func() {
						for _, of := range []func() time.Duration{func() time.Duration { return now().at }, func() time.Duration { return now().length }} {
							line(func() string { return kit.FormatAudioClock(of()) }, kit.FontCaption, s.FontFeatures("tnum"), s.TextColor(p.Muted))
						}
					})
				})
			})
			live.From(func() string { return now().err }, func(why string) {
				if why != "" {
					ui.Text(why).Selectable().Style(s.Padding(8, 10), s.Radius(8), s.Background(p.Danger.Alpha(0.08)), s.BorderWidth(0.5),
						s.BorderColor(p.Danger.Alpha(0.28)), s.FontSize(kit.FontLabel), s.TextColor(p.Danger))
				}
			})
		})
	})
}

func (d *preview) soundBadges(meta AudioMeta) {
	var facts []string
	if meta.Format != "" {
		facts = append(facts, strings.ToUpper(meta.Format))
	}
	if meta.SampleRate > 0 {
		facts = append(facts, fmt.Sprintf("%d Hz", meta.SampleRate))
	}
	if meta.Channels > 0 {
		facts = append(facts, strconv.Itoa(meta.Channels)+"ch")
	}
	if len(facts) == 0 {
		return
	}
	ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
		for _, fact := range facts {
			line(fact, kit.FontCaption, s.FontWeight(kit.WeightMedium), s.TextColor(d.p.Muted), s.FontFeatures("tnum"), s.Padding(2, 7), s.Radius(5),
				s.Background(d.p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(d.p.Border))
		}
	})
}
