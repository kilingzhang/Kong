package chat

import (
	"math"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// effortSlider picks how hard the agent thinks: a stop for each effort the model
// knows.
type effortSlider struct {
	look
	State *AgentEffortSliderState
	// Model is another for another model, whose thumb does not come from where
	// that of the last one was.
	Model   func() string
	Options func() []kit.SelectOption
	// Value is the effort that is picked, and Usual the one recommended.
	Value, Usual func() string
	// Locked says that the message itself asks for an effort.
	Locked func() bool
	Pick   func(value string)
}

func effortIndex(options []kit.SelectOption, value string) int {
	return max(0, slices.IndexFunc(options, func(o kit.SelectOption) bool { return o.Value == value }))
}

func (e effortSlider) last() int { return max(0, len(e.Options())-1) }
func (e effortSlider) rec() int  { return effortIndex(e.Options(), e.Usual()) }

// label is the name of the effort that is picked, empty for a model without any.
func (e effortSlider) label() string {
	options := e.Options()
	if len(options) == 0 {
		return ""
	}
	return options[effortIndex(options, e.Value())].Label
}

// follow has the slider stand where the effort is.
func (e effortSlider) follow() {
	live.Sync(func() {
		if options := e.Options(); len(options) > 0 {
			e.State.sync(e.Model(), effortIndex(options, e.Value()), len(options)-1, ui.Current().Now(), kit.MotionContextDisabled())
		}
	})
}

// shake has card tremble as the highest stop is reached.
func (e effortSlider) shake(card ui.Element) {
	if kit.MotionContextDisabled() {
		return
	}
	c, off := ui.Current(), ui.NewSignal(s.Transform{})
	card.Style(ui.LivePose(off.Get))
	shakes := ui.OnFrame(func(ui.Frame) bool {
		x, y := e.State.shakeAt(c.Now(), false)
		off.Set(s.Transform{X: x, Y: y})
		return x != 0 || y != 0
	})
	ui.Watch(live.Of(func() time.Time { return e.State.galaxyAt }), func(at, before time.Time) {
		if !at.Equal(before) && e.State.galaxyLeft.IsZero() {
			shakes.Start()
		}
	})
}

// pick goes to the stop under a finger or a key.
func (e effortSlider) picked() {
	if e.State.atTop() {
		kit.PlayTouchHapticMedium()
	} else {
		kit.PlayTouchHapticSelection()
	}
	e.Pick(e.Options()[e.State.Level].Value)
}

// render draws the slider between what its ends mean, and under it which stop is
// recommended.
func (e effortSlider) render() {
	hint := func(text string) ui.Element {
		return ui.Text(text).Style(s.FontSize(kit.FontCaption), s.TextColor(e.Tones.Tertiary), s.SingleLine(true))
	}
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 2), s.Justify(s.SpaceBetween)).Children(func() {
		hint(e.Tx.AgentEffortFaster())
		hint(e.Tx.AgentEffortSmarter())
	})
	e.track()
	const wide float32 = 84
	ui.Box().Style(s.Width(s.Fill), s.Height(14)).Children(func() {
		room := kit.Space()
		ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Width(wide), s.Justify(s.Center), s.Left(live.Of(func() float32 {
			w := room().Width
			at := EffortStopInset
			if last := e.last(); last >= 1 {
				at += max(0, w-2*EffortStopInset) * float32(e.rec()) / float32(last)
			}
			return max(0, min(w-wide, at-wide/2))
		}))).Children(func() { hint(e.Tx.AgentEffortRecommended()) })
	})
}

func (e effortSlider) track() {
	c, st, still := ui.Current(), e.State, kit.MotionContextDisabled()
	high := float32(34)
	if kit.UsesTouchControls() {
		high = 40
	}
	value := live.Via(func() float64 { return float64(st.Level) }, func(v float64) {
		// A finger that holds the thumb picks as it moves.
		if !st.holding && st.setLevel(int(math.Round(v)), c.Now(), still) {
			e.picked()
		}
	})
	bar := ui.SliderBase(value, 0, live.Of(func() float64 { return float64(max(1, e.last())) }), ui.SliderOptions{Step: 1}).Key("effort-slider").FocusRing(false).
		Style(s.Width(s.Fill), s.Height(high), s.Padding(0, EffortStopInset)).
		Label(e.Tx.AgentEffortGroupLabel()).Disabled(live.Of(func() bool { return e.last() < 1 || e.Locked() }))
	bar.DragAxis(s.Horizontal).Draw(e.paint)
	ui.Watch(live.Of(func() [5]any {
		return [5]any{st.Level, st.holding, st.movedAt, st.galaxyAt, [2]int{e.last(), e.rec()}}
	}), func(_, _ [5]any) { bar.Repaint() })

	var from ui.Point
	pressed := false
	let := func() {
		if pressed {
			pressed = false
			kit.ClearWorkspaceResizePhase()
		}
		st.release(c.Now(), still)
	}
	ui.OnCleanup(let)
	bar.OnPointer(func(ev ui.PointerEvent) {
		switch {
		case ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel:
			let()
			return
		case ev.Button != 0 || e.last() < 1 || e.Locked():
			return
		case ev.Kind == ui.PointerPress:
			pressed, from = true, ui.Point{X: ev.X, Y: ev.Y}
			kit.SetPointerDragShield(kit.ResizeAxisNone)
		case ev.Kind != ui.PointerMove || !pressed:
			return
		}
		pos := float64(ev.X-EffortStopInset) / float64(max(1, bar.LayoutBounds().W-2*EffortStopInset)) * float64(e.last())
		thumb, _ := st.Thumb(c.Now(), still)
		moved := kit.AbsF(ev.X-from.X) >= .5 || kit.AbsF(ev.Y-from.Y) >= .5
		// A press far from the thumb has it come. One on it, or a move, takes
		// it along.
		if !st.holding && !moved && math.Abs(pos-thumb) > .55 {
			return
		}
		if st.Hold(pos, c.Now(), still) {
			e.picked()
		} else {
			live.Quiet()
		}
		bar.Repaint()
	})
}

// title is the name of the effort, whose letters come one after another over
// what was there.
func (e effortSlider) title(label func() string) {
	const (
		stagger = 15 * time.Millisecond
		comes   = 290 * time.Millisecond
	)
	still, touch := kit.MotionContextDisabled(), kit.UsesTouchControls()
	primary, secondary, tertiary := kit.PixelAccents(e.T.Dark, e.P)
	top := primary.Mix(secondary, .52)
	if e.T.Dark {
		top = primary.Mix(tertiary.Mix(s.Hex("#ffffff"), .25), .55)
	}
	tone := live.Of(func() s.Color {
		if e.State.atTop() {
			return top
		}
		return e.P.Accent
	})
	look := s.Of(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.SingleLine(true))
	soft := func(sigma float32) s.Attr {
		if touch {
			return s.Of()
		}
		return s.Blur(sigma)
	}
	c, label := ui.Current(), live.Of(label)
	coming, since := ui.NewSignal(false), time.Time{}
	if !still {
		ui.Watch(label, func(now, before string) {
			if now == before || before == "" {
				return
			}
			at := c.Now()
			since = at
			coming.Set(true)
			c.After(comes+stagger*time.Duration(max(0, len([]rune(now))-1)), func() {
				if since.Equal(at) {
					coming.Set(false)
				}
			})
		})
	}
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(20), s.Justify(s.Center)).Label(label).Children(func() {
		live.From(label, func(word string) {
			text := ui.Text(word).Style(look, s.TextColor(func() s.Color {
				if coming.Get() {
					return s.Transparent // its letters come over it
				}
				return tone()
			}))
			if !still {
				text.Style(s.Exit(s.Opacity(0), s.Y(-3.2), soft(1.8)), ui.Animate(&ui.Transition{
					Opacity: true, Pose: true, ExitDelay: 20 * time.Millisecond, ExitDuration: 300 * time.Millisecond, ExitEase: effortLabelEase,
				}))
			}
		})
		ui.Row().Style(s.Position(s.Absolute), s.Insets(0), s.Justify(s.Center)).IgnoreInput(true).AccessHidden(true).Children(func() {
			ui.Show(coming.Get, func() {
				live.From(label, func(word string) {
					for i, letter := range []rune(word) {
						ui.Text(string(letter)).Style(look, s.TextColor(tone), s.Enter(s.Opacity(.01), s.Y(3), soft(1.75)), s.Exit(s.Opacity(0)), ui.Animate(&ui.Transition{
							Animation: ui.Animation{Duration: comes, Delay: stagger * time.Duration(i), Ease: effortLabelEase},
							Opacity:   true, Pose: true, ExitDuration: -1,
						}))
					}
				})
			})
		})
	})
}
