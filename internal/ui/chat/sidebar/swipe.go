package sidebar

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// How a finger pulls a row aside on a tablet, for what can be done with its chat.
const (
	swipeTileWidth   = float32(78) // of each of two
	swipeSingleWidth = float32(88)
	swipeGap         = float32(6)
	// swipeSlack is how far back the finger may go before what it armed is not.
	swipeSlack  = float32(10)
	swipeLeaves = 200 * time.Millisecond
)

// swipeCushion holds the start of a row that is pulled the other way, where it
// has nothing.
func swipeCushion(over float32) float32 {
	const most, soft = 11, .35
	return over * soft * most / (most + over*soft)
}

func swipeAnim() ui.Animation {
	long, bounce := 345*time.Millisecond, .08
	switch kit.MotionMode(kit.MotionContextMode()) {
	case kit.MotionSnappy:
		long = 305 * time.Millisecond
	case kit.MotionOverdrive:
		long, bounce = 255*time.Millisecond, .14
	}
	return ui.Animation{Spring: ui.SpringOptions{Duration: long, Bounce: bounce, Precision: .2}}
}

// swiped is a row that a finger pulls aside.
type swiped struct {
	*chatRow
	key  string
	list *kit.MobileSwipeListState
	busy bool
	// at is where the row rests, shown where it is on its way, and opens how far
	// it is aside at rest.
	at, shown *ui.Signal[ui.Point]
	opens     float32
	dragging  *ui.Signal[bool]
	// armed says that the finger is so far that letting go settles the chat.
	armed *ui.Signal[bool]
	// leaving is what was chosen, while the row goes, and gone how far it has.
	leaving *ui.Signal[string]
	gone    *ui.Animated
	host    ui.Element
}

// swipes draws the row with a tray under it.
func (r *chatRow) swipes() {
	live.From(func() bool { return r.facts().busy() }, func(busy bool) {
		key, list, opens := r.prefix+r.id, kit.MobileSwipeListStateFor(), float32(2*swipeTileWidth)
		if busy {
			opens = swipeSingleWidth
		}
		var start ui.Point
		if list.OpenKey == key {
			start.X = -opens
		}
		w := &swiped{
			chatRow: r, key: key, list: list, busy: busy, opens: opens,
			at: ui.NewSignal(start), shown: ui.NewSignal(start), dragging: ui.NewSignal(false),
			armed: ui.NewSignal(false), leaving: ui.NewSignal(""), gone: ui.NewAnimated(0, ui.Animation{Duration: swipeLeaves, Ease: kit.PixelEaseOut}),
		}
		w.draw()
	})
}

func (w *swiped) draw() {
	w.host = ui.Box().Style(wide, stays, s.Radius(w.radius))
	w.host.Style(s.When(func() bool { return w.aside() || w.shown.Get().X > .25 }, s.Overflow(s.Clip)))
	leaves := func() bool { return w.leaving.Get() != "" }
	high := ui.NewSignal(w.high)
	ui.Watch(leaves, func(on, _ bool) {
		if on {
			high.Set(w.host.LayoutBounds().H)
		}
	})
	w.host.Style(s.When(leaves, s.Overflow(s.Clip)), s.Dynamic(func() s.Attr {
		if !leaves() {
			return s.Of()
		}
		left := 1 - w.gone.Get()
		return s.Of(s.Height(high.Get()*left), s.Opacity(left))
	}))
	kit.HoldSelection(w.host, func() {
		w.tray()
		right := false // the finger pulled the row the other way
		front := ui.Box().Style(wide, s.ZIndex(1), s.X(func() float32 {
			x := w.shown.Get().X
			switch {
			case leaves():
				return -w.gone.Get() * (max(w.host.LayoutBounds().W, 380) + x)
			case x > 0 && w.dragging.Get():
				right = true
				return swipeCushion(x) - x
			case x > 0 && right:
				return swipeCushion(x) - x
			case x > 0:
				return -x // it comes back without going past its place
			}
			right = false
			return 0
		}))
		kit.HoldSelection(front, func() {
			row, _ := w.chatRow.draw(w)
			row.Draggable(w.at, ui.DraggableOptions{
				Axis: s.Horizontal, Bounds: &ui.Rect{X: -w.opens, W: w.opens}, Animation: swipeAnim(),
				Dragging: w.dragging, Shown: w.shown, Snap: w.rests, OnDragEnd: func(ui.Point) { w.letGo() },
			})
			row.Style(s.Dynamic(func() s.Attr {
				far := min(1, w.reveal()/20)
				if far <= 0 {
					return s.Of()
				}
				dark := float32(.11)
				if w.t.Dark {
					dark = .28
				}
				return s.Shadow(s.BoxShadow{X: 5, Y: 1, Blur: 14, Color: s.RGBA(0, 0, 0, dark*far)})
			}))
		})
	})
	w.follow()
}

// follow has the row answer to where it is, and go back when the list is
// scrolled or another row is pulled aside.
func (w *swiped) follow() {
	ui.Watch(live.Of(func() bool { return w.list.OpenKey == w.key }), func(open, was bool) {
		if was && !open && w.leaving.Peek() == "" {
			w.at.Set(ui.Point{})
		}
	})
	opened, start := false, float32(0)
	ui.Watch(w.dragging.Get, func(on, _ bool) {
		if !on {
			return
		}
		start = -w.shown.Peek().X
		opened = start >= w.opens*.9
		if w.list.OpenKey != "" && w.list.OpenKey != w.key {
			w.list.OpenKey = ""
			live.Changed()
		}
	})
	ui.Watch(func() float32 { return -w.shown.Get().X }, func(x, _ float32) {
		if !w.dragging.Peek() {
			return
		}
		switch {
		case !opened && x >= w.opens*.9:
			opened = true
			kit.PlayTouchHapticSelection()
		case opened && x < w.opens*.74:
			opened = false
		}
		switch armed := w.armed.Peek(); {
		case w.busy:
		case !armed && x >= w.commitsAt():
			w.armed.Set(true)
			kit.PlayTouchHapticMedium()
		case armed && x < w.commitsAt()-swipeSlack:
			w.armed.Set(false)
			kit.PlayTouchHapticLight()
		}
	})
}

// commitsAt is how far the finger pulls the row to settle the chat at once.
func (w *swiped) commitsAt() float32 {
	return w.opens + max(36, min(46, w.host.LayoutBounds().W*.11))
}

// rests is where the row comes to rest, let go at shown on its way to there.
func (w *swiped) rests(there ui.Point) ui.Point {
	far, goes := -w.shown.Peek().X, -there.X
	open := w.list.OpenKey == w.key
	switch {
	case w.armed.Peek() && goes >= w.opens*.9:
	case open && far >= w.opens*.66 && goes >= w.opens*.6:
	case !open && far >= w.opens*.42 && goes >= w.opens*.28:
	case !open && far >= 20 && goes >= w.opens*.65:
	default:
		w.armed.Set(false)
		return ui.Point{}
	}
	return ui.Point{X: -w.opens}
}

func (w *swiped) letGo() {
	switch {
	case w.armed.Peek():
		kit.PlayTouchHapticSuccess()
		w.leave("settle")
	case w.at.Peek().X < 0:
		w.list.OpenKey = w.key
	default:
		w.close()
	}
}

func (w *swiped) close() {
	w.at.Set(ui.Point{})
	if w.list.OpenKey == w.key {
		w.list.OpenKey = ""
	}
}

// took has a tap put the tray away, of this row or another, rather than open the
// chat.
func (w *swiped) took() bool {
	switch {
	case w.leaving.Peek() != "":
	case w.at.Peek().X < -6 || w.shown.Peek().X < -6:
		w.close()
	case w.list.OpenKey != "" && w.list.OpenKey != w.key:
		w.list.OpenKey = ""
	default:
		return false
	}
	return true
}

// aside says that the row is not in its place, so that the tray may show.
func (w *swiped) aside() bool {
	return w.shown.Get().X < -.1 || w.at.Get().X < -.1 || w.leaving.Get() != ""
}

// reveal is how much of the tray shows.
func (w *swiped) reveal() float32 {
	x := -w.shown.Get().X
	if w.leaving.Get() != "" {
		x += w.gone.Get() * (max(w.host.LayoutBounds().W, 380) - x)
	}
	return max(0, x)
}

// leave takes the row out of the list, and then does what was chosen.
func (w *swiped) leave(what string) {
	if w.leaving.Peek() != "" {
		return
	}
	if w.list.OpenKey == w.key {
		w.list.OpenKey = ""
	}
	id := w.id
	done := func() {
		// The chat may stay after all, as when a dialog asks first.
		w.leaving.Set("")
		w.armed.Set(false)
		w.at.Set(ui.Point{})
		w.gone.Jump(0)
		if what == "archive" {
			w.ctl.h.RequestArchiveWithCheck(id)
		} else {
			w.ctl.h.ToggleSessionSettled(id)
		}
	}
	if w.still {
		done()
		return
	}
	w.leaving.Set(what)
	w.gone.Set(1)
	ui.Current().After(swipeLeaves, done)
}

// tray is what the row covers.
func (w *swiped) tray() {
	clamp := func(v float32) float32 { return max(0, min(1, v)) }
	ui.Show(func() bool { return w.reveal() > swipeGap+2 }, func() {
		room := func() float32 { return max(0, w.reveal()-swipeGap) }
		near := func() float32 { // how far the tray has opened, slower towards the end
			left := 1 - clamp((w.reveal()-6)/(w.opens-6))
			return 1 - left*left
		}
		past := func() float32 { // and how near it is to settling the chat
			if w.busy {
				return 0
			}
			return clamp((w.reveal() - w.opens) / (w.commitsAt() - w.opens))
		}
		full := func() float32 { return 0 }
		if !w.busy {
			full = kit.Moving(func() float32 {
				return kit.BoolToFloat(w.leaving.Get() == "settle" || w.armed.Get())
			}, ui.Animation{Spring: ui.SpringOptions{Duration: 230 * time.Millisecond, Bounce: .12, Precision: .005}}, w.still).Get
		}
		shown := func() float32 { return clamp((w.reveal() - 4) / 14) }
		grown := func() float32 { return .88 + .12*near() }
		tile := swipeTile{shift: func() float32 { return (1 - near()) * 8 * (1 - clamp(full())) }, shown: shown}

		tray := ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(0), s.Width(w.reveal), s.Padding(0, 0, 0, swipeGap), s.Gap(swipeGap), s.Align(s.Stretch), s.Justify(s.End), s.Overflow(s.Clip))
		tray.Children(func() {
			if w.busy {
				pin := tile
				pin.label, pin.says, pin.icon, pin.ground = w.tx.AgentPinSession(), w.tx.AgentPinSession(), kit.AgentPinIcon, w.p.Accent
				if ui.Untrack(w.now).PinnedAt != nil {
					pin.label, pin.says, pin.icon = w.tx.AgentUnpinSession(), w.tx.AgentUnpinSession(), kit.AgentPinSlashIcon
				}
				pin.wide, pin.large, pin.leads = room, grown, live.Just(false)
				w.tile(pin, func() {
					kit.PlayTouchHapticLight()
					w.close()
					w.ctl.h.ToggleSessionPin(w.id)
				})
				return
			}
			archives := func() bool { return w.leaving.Get() == "archive" }
			// The two share the room, and the first gives way as the finger goes
			// on to where letting go settles the chat.
			first := func() float32 {
				wide := max(0, room()-swipeGap) * .48
				if clamp(full()) < .99 {
					wide -= min(wide*.18, 12*past())
				}
				return wide
			}
			there := func() float32 { return 1 - clamp(full()) }
			archive, settle := tile, tile
			archive.label, archive.says, archive.icon, archive.ground = w.tx.AgentArchiveSession(), w.tx.CatArchive(), kit.AgentArchiveIcon, w.p.Danger
			archive.leads = archives
			archive.wide = func() float32 {
				if archives() {
					return room()
				}
				return first() * there()
			}
			archive.large = func() float32 {
				if archives() {
					return 1
				}
				return grown() * (.86 + .14*there())
			}
			archive.shown = func() float32 { return shown() * there() }
			archive.off = func() bool { return w.armed.Get() || w.leaving.Get() != "" }
			w.tile(archive, func() {
				kit.PlayTouchHapticMedium()
				w.leave("archive")
			})
			settle.label, settle.icon, settle.ground = w.tx.AgentSettleSession(), kit.AgentSettleCheckIcon, w.p.Accent
			if ui.Untrack(w.now).SettledAt != nil {
				settle.label, settle.icon = w.tx.AgentReopenSession(), kit.AgentResetIcon
			}
			settle.says = settle.label
			settle.leads = func() bool { return clamp(full()) > .55 }
			settle.wide = func() float32 {
				if archives() {
					return 0
				}
				rest := max(0, room()-swipeGap) - first()
				return rest + (room()-rest)*clamp(full())
			}
			settle.large = func() float32 {
				f := clamp(full())
				return grown()*(1+.025*past())*(1-f) + (1+.03*full())*f
			}
			settle.off = func() bool { return w.leaving.Get() != "" }
			w.tile(settle, func() {
				kit.PlayTouchHapticLight()
				w.leave("settle")
			})
		})
	})
}

// swipeTile is a button of the tray.
type swipeTile struct {
	label, says string
	icon        kit.IconRef
	ground      s.Color
	// wide is how wide it is, large its size, shown how much of it shows, and
	// shift how far it is behind.
	wide, large, shown, shift func() float32
	// leads puts what it says at its start, and off keeps it from being pressed.
	leads, off func() bool
}

func (d *pen) tile(o swipeTile, press func()) {
	live.Else(&o.off, false)
	white := s.RGB(255, 255, 255)
	ui.Show(func() bool { return o.wide() > 2 && o.shown() > .02 }, func() {
		btn := ui.ButtonBase().Label(o.label).IgnoreInput(o.off).AccessHidden(o.off).OnClick(press).Style(s.Width(o.wide), s.Opacity(o.shown), stays)
		down := func() bool { return !o.off() && btn.Pressing().Get() }
		black := s.RGB(0, 0, 0)
		fill := func(on bool) ui.LinearGradient {
			if on {
				return ui.LinearGradient{Angle: 180, From: o.ground.Mix(black, .08).Alpha(.96), To: o.ground.Mix(black, .16).Alpha(.98)}
			}
			return ui.LinearGradient{Angle: 180, From: o.ground.Mix(white, .18).Alpha(.92), To: o.ground.Mix(black, .04).Alpha(.94)}
		}
		btn.Children(func() {
			tile := ui.Column().PassThrough(true).Style(
				fills, s.Radius(10), s.Gap(3), s.Overflow(s.Clip), s.Justify(s.Center),
				s.BorderWidth(.75), s.BorderColor(s.RGBA(255, 255, 255, .36)), s.Shadow(s.BoxShadow{Y: 3, Blur: 10, Color: o.ground.Alpha(.24)}),
				s.Dynamic(func() s.Attr { return ui.GradientFill(fill(down())) }),
				s.Dynamic(func() s.Attr {
					if o.leads() {
						return s.Of(s.Align(s.Start), s.Padding(0, 14, 0, 18))
					}
					return s.Of(s.Align(s.Center), s.Padding(0, 6))
				}),
			)
			if !d.still {
				btn.Style(s.X(o.shift))
				press := kit.Moving(func() float32 { return 1 - .07*kit.BoolToFloat(down()) }, kit.Sharing(kit.MotionControlAnim(kit.MotionMode(kit.MotionContextMode()))), false)
				tile.Style(s.Scale(func() float32 { return o.large() * press.Get() }))
			}
			tile.Children(func() {
				o.icon.StandardView(white).Style(stays)
				d.line(o.says, kit.FontCaption, kit.WeightStrong, white).Style(s.Opacity(func() float32 { return max(0, min(1, (o.wide()-42)/16)) }))
			})
		})
	})
}
