package bots

import (
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// stageState is the page as one view shows it, and what the user does on it.
type stageState struct {
	// The picture fits the view at zoom 1. x and y are where it begins.
	zoom, x, y float32
	focus      bool // the stage takes the keyboard at the next chance
	address    string
	composing  string // what an input method has not settled yet
	caretX     float32
	caretY     float32

	finger stageFinger
	keys   stageKeyboard
	answer string // to the page's question
	clicks int    // of the bot, as last shown
}

// stageFinger is the finger on a phone's stage.
type stageFinger struct {
	down, moved, canceled bool
	startX, startY        float32
	lastX, lastY          float32
}

// stageKeyboard is the phone's keyboard, as it types into the page.
type stageKeyboard struct {
	open  bool
	await bool // a tap may have gone into a field
	text  string
}

const (
	maxStageZoom = 4
	tapSlop      = 8
)

// stagePlace is where the picture stands in the view.
type stagePlace struct{ scale, x, y float32 }

// place puts a picture of pw by ph into a view of w by h.
func (sg *stageState) place(w, h, pw, ph float32) stagePlace {
	scale := min(w/pw, h/ph) * min(max(sg.zoom, 1), maxStageZoom)
	within := func(at, size, view float32) float32 {
		if size <= view {
			return (view - size) / 2
		}
		return min(max(at, view-size), 0)
	}
	return stagePlace{scale, within(sg.x, pw*scale, w), within(sg.y, ph*scale, h)}
}

// layout is place, and keeps the picture there.
func (sg *stageState) layout(w, h, pw, ph float32) (scale float32) {
	sg.zoom = min(max(sg.zoom, 1), maxStageZoom)
	at := sg.place(w, h, pw, ph)
	sg.x, sg.y = at.x, at.y
	return at.scale
}

// zoomAt zooms around a point of the view.
func (sg *stageState) zoomAt(by, x, y float32) {
	before := max(sg.zoom, 1)
	sg.zoom = min(max(before*by, 1), maxStageZoom)
	by = sg.zoom / before
	sg.x, sg.y = x-(x-sg.x)*by, y-(y-sg.y)*by
}

// pan moves a zoomed picture, and returns what is left once its edge is reached.
func (sg *stageState) pan(dx, dy, w, h, pw, ph float32) (restX, restY float32) {
	wantX, wantY := sg.x+dx, sg.y+dy
	sg.x, sg.y = wantX, wantY
	sg.layout(w, h, pw, ph)
	if w >= pw*min(w/pw, h/ph)*sg.zoom {
		restX = dx
	} else {
		restX = wantX - sg.x
	}
	if h >= ph*min(w/pw, h/ph)*sg.zoom {
		restY = dy
	} else {
		restY = wantY - sg.y
	}
	return restX, restY
}

func (sg *stageState) setKeyboard(open bool) {
	sg.keys = stageKeyboard{open: open, await: sg.keys.await}
}

// stageHold is what a press on the picture does.
type stageHold int

const (
	stageWatched stageHold = iota // nothing
	stageZoomed                   // a finger moves the picture
	stageMine                     // it goes to the page
)

func (sg *stageState) held(scr agentproto.BotScreen) stageHold {
	switch {
	case scr.User && !scr.Elsewhere:
		return stageMine
	case sg.zoom > 1:
		return stageZoomed
	}
	return stageWatched
}

// picture is the newest picture, nil until the first one is here, and pageSize
// the size of the page on it.
func (v *computerView) picture() *screenBitmap {
	return v.ctl.bitmaps[screenKey(v.bot().ServerID, v.session)]
}

func (v *computerView) pageSize() (w, h float32) {
	if b := v.picture(); b != nil && b.width > 0 && b.height > 0 {
		return b.width, b.height
	}
	return 1280, 800
}

// pointer is where the Bot points, while the page is its own.
func (v *computerView) pointer() *agentproto.BotPointer {
	if b := v.picture(); b != nil && !v.scr().User {
		return b.pointer
	}
	return nil
}

// renderStage is the live picture of the page.
func (v *computerView) renderStage() {
	p, tx, sg, t := v.p, v.tx, v.sg, kit.Theme()
	live.Sync(func() { v.ctl.lookAt(v.bot(), v.session, true) })
	hold := live.Of(func() stageHold { return sg.held(v.scr()) })
	stage := ui.Box().Key("bot-screen-stage").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip), s.Background(t.Text.Alpha(.045))).
		Label(func() string {
			if hold() == stageMine {
				return "" // what takes the keys has the name
			}
			return tx.BotsComputerStage()
		})
	size := stage.Size()
	place := ui.NewMemo(live.Of(func() stagePlace {
		box := size.Get()
		w, h := v.pageSize()
		return sg.place(box.Width, box.Height, w, h)
	})).Get
	stage.OnScroll(func(ev ui.ScrollEvent) bool {
		if !v.takes() && sg.zoom <= 1 {
			return false
		}
		v.scroll(stage, ev.X, ev.Y, -ev.DX, -ev.DY)
		return true
	})
	stage.OnPinch(func(ev ui.Pinch) {
		sg.zoomAt(ev.Scale, ev.X, ev.Y)
		box := stage.LayoutBounds()
		w, h := v.pageSize()
		sg.layout(box.W, box.H, w, h)
		sg.finger.canceled = true // the fingers of a pinch tap nothing
	})
	whole := s.Of(s.Position(s.Absolute), s.Insets(0))
	stage.Children(func() {
		live.From(func() *ui.Bitmap { return v.ctl.bitmap(v.bot().ServerID, v.session) }, func(bm *ui.Bitmap) {
			if bm == nil {
				ui.Column().Style(whole, s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					kit.RenderPixelOrbitSpinner(18, kit.IsDark(), p, kit.MotionContextDisabled())
					ui.Text(tx.BotsComputerLoadingPicture()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
				})
				return
			}
			ui.Box().Key("bot-screen-picture").IgnoreInput(true).Style(whole, s.Shadow(s.BoxShadow{Y: 1, Blur: 6, Color: s.RGBA(0, 0, 0, .12)}), s.Dynamic(func() s.Attr {
				at := place()
				if at.scale == 0 {
					return s.Attr{}
				}
				w, h := v.pageSize()
				return s.Of(s.Right(s.Auto), s.Bottom(s.Auto), s.Left(at.x), s.Top(at.y), s.Width(w*at.scale), s.Height(h*at.scale))
			})).Children(func() {
				ui.Image(bm).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
			})
			live.Show(func() bool { return v.pointer() != nil && place().scale > 0 }, func() { v.renderPointer(place) })
		})
		ui.DynamicOn(hold, func(now stageHold) {
			if now != stageWatched {
				v.renderHands(stage, now)
			}
		})
		live.From(func() string { return sg.composing }, func(text string) {
			if text != "" {
				ui.Text(text).Key("bot-screen-composing").IgnoreInput(true).
					Style(s.Position(s.Absolute), s.Left(max(4, sg.caretX)), s.Top(sg.caretY+20), s.Padding(3, 7), s.Radius(6), s.FontSize(kit.FontBody), s.TextColor(p.Text),
						s.Background(t.Background), s.BorderWidth(1), s.BorderColor(t.Text.Alpha(.15)), s.Underline(true))
			}
		})
		type asked struct {
			question      string
			prompts, mine bool
		}
		live.From(func() asked { scr := v.scr(); return asked{scr.Question, scr.Prompts, v.mine()} }, func(q asked) {
			if q.question != "" {
				v.renderQuestion(q.question, q.prompts, q.mine)
			}
		})
	})
}

// renderPointer shows where the bot points, with a ring when it clicks.
func (v *computerView) renderPointer(place func() stagePlace) {
	const size = float32(22)
	accent, sg := v.p.Accent, v.sg
	still := kit.MotionContextDisabled()
	last := new(agentproto.BotPointer)
	at := func() agentproto.BotPointer {
		if at := v.pointer(); at != nil {
			*last = *at
		}
		return *last
	}
	glide := ui.Animation{Duration: 260 * time.Millisecond, Ease: ui.EaseOut}
	x := kit.Moving(func() float32 { return float32(at().X) }, glide, still)
	y := kit.Moving(func() float32 { return float32(at().Y) }, glide, still)
	ring := ui.NewAnimated(1, ui.Animation{Duration: 450 * time.Millisecond, Ease: ui.Linear})
	ui.Watch(live.Of(func() int { return at().Clicks }), func(clicks, _ int) {
		if clicks > sg.clicks && !still {
			ring.Jump(0)
			ring.Set(1)
		}
		sg.clicks = clicks
	})
	ui.Box().Key("bot-screen-pointer").IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(size), s.Height(size),
		s.X(func() float32 { at := place(); return at.x + x.Get()*at.scale - size/2 }), s.Y(func() float32 { at := place(); return at.y + y.Get()*at.scale - size/2 })).Children(func() {
		ui.Show(func() bool { return ring.Get() < 1 }, func() {
			ui.Box().Key("ring").Style(s.Position(s.Absolute), s.BorderWidth(2), s.Dynamic(func() s.Attr {
				f := ring.Get()
				r := size/2 + f*14
				return s.Of(s.Left(size/2-r), s.Top(size/2-r), s.Width(2*r), s.Height(2*r), s.Radius(r), s.BorderColor(accent.Alpha(1-f)))
			}))
		})
		ui.Box().Style(s.Position(s.Absolute), s.Left(4), s.Top(4), s.Width(size-8), s.Height(size-8), s.Radius(size/2), s.Background(accent),
			s.BorderWidth(2), s.BorderColor(s.Hex("#FFFFFF")), s.Shadow(s.BoxShadow{Y: 1, Blur: 5, Color: s.RGBA(0, 0, 0, .35)}))
	})
}

// renderQuestion shows what a page asks in a box of its own, which pictures
// do not have.
func (v *computerView) renderQuestion(question string, prompts, mine bool) {
	p, sg, tx, t := v.p, v.sg, v.tx, kit.Theme()
	ui.Column().Key("bot-screen-question").Style(s.Position(s.Absolute), s.Insets(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(20), s.Background(s.RGBA(0, 0, 0, .28))).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(380), s.Padding(16), s.Gap(12), s.Radius(12), s.Background(t.Background), s.BorderWidth(1), s.BorderColor(t.Text.Alpha(.12))).Children(func() {
			ui.Text(tx.BotsComputerAsks()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted))
			ui.Text(question).Style(s.FontSize(kit.FontReading), s.LineHeight(1.45), s.TextColor(p.Text)).Selectable()
			if !mine {
				return
			}
			answer := func(yes bool) func() {
				return func() {
					v.send(agentproto.BotScreenEvent{Do: "answer", Yes: yes, Text: sg.answer})
					sg.answer, sg.focus = "", true
				}
			}
			if prompts {
				kit.Sentences(kit.SettingsTextField("bot-screen-answer", live.Field(func() *string { return &sg.answer }), tx.BotsComputerAnswer(), "", 0)).OnSubmit(answer(true)).Style(s.Width(s.Fill))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
				kit.SettingsButton("bot-screen-no", p, tx.BotsCancel()).OnClick(answer(false))
				kit.SettingsPrimaryButton("bot-screen-yes", p, tx.DialogOK()).OnClick(answer(true))
			})
		})
	})
}

// takes reports that the page takes what the user does. While it asks
// something it waits for the answer.
func (v *computerView) takes() bool { return v.mine() && v.scr().Question == "" }

// event is something the user does at a place of the view.
func (v *computerView) event(stage ui.Element, do string, x, y float32, mods ui.Modifiers) agentproto.BotScreenEvent {
	box := stage.LayoutBounds()
	w, h := v.pageSize()
	scale := v.sg.layout(box.W, box.H, w, h)
	return agentproto.BotScreenEvent{
		Do: do, X: float64((x - v.sg.x) / scale), Y: float64((y - v.sg.y) / scale),
		Shift: mods&ui.Shift != 0, Alt: mods&ui.Alt != 0,
	}
}

// scroll moves the picture while it is larger than the view, and then the page.
func (v *computerView) scroll(stage ui.Element, x, y, dx, dy float32) {
	box := stage.LayoutBounds()
	w, h := v.pageSize()
	scale := v.sg.layout(box.W, box.H, w, h)
	dx, dy = v.sg.pan(dx, dy, box.W, box.H, w, h)
	if v.takes() && (dx != 0 || dy != 0) {
		e := v.event(stage, "wheel", x, y, 0)
		e.DX, e.DY = float64(-dx/scale), float64(-dy/scale)
		v.send(e)
	}
}

// renderHands takes the mouse, the finger, and the keys on the picture. Zooming
// and moving it are the user's alone; the rest goes to the page while they have
// control.
func (v *computerView) renderHands(stage ui.Element, hold stageHold) {
	c, sg := ui.Current(), v.sg
	hands := ui.Box().Key("bot-screen-hands").Style(s.Position(s.Absolute), s.Insets(0))
	hands.DragAxis().OnPointer(func(ev ui.PointerEvent) {
		switch {
		case ev.Pointer == ui.PointerTouch:
			v.touched(stage, ev)
		case v.takes():
			if ev.Kind == ui.PointerPress && !v.phone {
				hands.Focus()
			}
			v.mouse(stage, ev)
		}
	})
	if v.phone {
		hands.KeepFocus() // a tap leaves the keyboard open
		kit.BackSwipeStrip(nil)
	}
	if hold != stageMine {
		return
	}
	if !kit.HasTouchPointer() {
		hands.OnPointerMove(func(x, y float32) {
			live.Quiet()
			if v.takes() {
				v.send(v.event(stage, "move", x, y, 0))
			}
		})
	}
	if v.phone {
		hands.Label(v.tx.BotsComputerStage())
		return
	}
	hands.Label(v.tx.BotsComputerStage()).FocusRing(false).TextClient(&stageTyping{v, hands}).OnKey(func(ev ui.KeyEvent) bool {
		return v.takes() && sg.composing == "" && !c.ShortcutTakes(ev.Mods, ev.Key) && v.key(ev.Key, ev.Mods)
	})
	live.Sync(func() {
		if sg.focus {
			sg.focus = false
			hands.Focus()
		}
	})
}

var mouseButtons = map[int]string{0: "left", 1: "right", 2: "middle"}

func (v *computerView) mouse(stage ui.Element, ev ui.PointerEvent) {
	switch ev.Kind {
	case ui.PointerPress:
		v.sg.caretX, v.sg.caretY = ev.X, ev.Y
		v.click(stage, "down", ev)
	case ui.PointerRelease, ui.PointerCancel:
		v.click(stage, "up", ev)
	default:
		e := v.event(stage, "move", ev.X, ev.Y, ev.Mods)
		e.Button = mouseButtons[ev.Button]
		v.send(e)
	}
}

// click presses or lets go of a button at the place of ev.
func (v *computerView) click(stage ui.Element, do string, ev ui.PointerEvent) {
	e := v.event(stage, do, ev.X, ev.Y, ev.Mods)
	e.Button, e.Clicks = mouseButtons[ev.Button], max(ev.Clicks, 1)
	v.send(e)
}

// touched turns a tap into a click and a drag into scrolling.
func (v *computerView) touched(stage ui.Element, ev ui.PointerEvent) {
	sg, f := v.sg, &v.sg.finger
	switch ev.Kind {
	case ui.PointerPress:
		*f = stageFinger{down: true, startX: ev.X, startY: ev.Y, lastX: ev.X, lastY: ev.Y}
	case ui.PointerMove:
		if !f.down || f.canceled || !f.moved && math.Hypot(float64(ev.X-f.startX), float64(ev.Y-f.startY)) < tapSlop {
			return
		}
		f.moved = true
		dx, dy := ev.X-f.lastX, ev.Y-f.lastY
		f.lastX, f.lastY = ev.X, ev.Y
		v.scroll(stage, ev.X, ev.Y, dx, dy)
	case ui.PointerRelease:
		tap := f.down && !f.moved && !f.canceled
		f.down = false
		if tap && v.takes() {
			sg.caretX, sg.caretY = ev.X, ev.Y
			v.send(v.event(stage, "move", ev.X, ev.Y, ev.Mods))
			ev.Button = 0
			v.click(stage, "down", ev)
			v.click(stage, "up", ev)
			sg.keys.await = true
		}
	case ui.PointerCancel:
		f.down = false
	}
}

// pageKeys are the keys a page gets by name.
var pageKeys = map[ui.Key]string{
	ui.KeyEnter: "Enter", ui.KeyTab: "Tab", ui.KeyEscape: "Escape", ui.KeyBackspace: "Backspace", ui.KeyDelete: "Delete", ui.KeySpace: "Space",
	ui.KeyUp: "ArrowUp", ui.KeyDown: "ArrowDown", ui.KeyLeft: "ArrowLeft", ui.KeyRight: "ArrowRight",
	ui.KeyHome: "Home", ui.KeyEnd: "End", ui.KeyPageUp: "PageUp", ui.KeyPageDown: "PageDown",
}

// editKeys are the shortcuts that edit, as the edit commands they stand for.
// The rest stay Kong's.
var editKeys = map[ui.Key]string{ui.KeyA: "selectAll", ui.KeyC: "copy", ui.KeyX: "cut", ui.KeyV: "paste", ui.KeyZ: "undo"}

// stageTyping has the system type into the page: the keyboard's text, input
// methods, and the Edit menu.
type stageTyping struct {
	v     *computerView
	hands ui.Element
}

func (k *stageTyping) InsertText(text string, _ bool, _, _ int) {
	k.v.sg.composing = ""
	if k.v.takes() {
		k.v.sendText(text)
	}
}

func (k *stageTyping) Compose(text string, _ int, _ bool, _, _ int) {
	if k.v.takes() {
		k.v.sg.composing = text
	}
}

func (k *stageTyping) EndComposition() { k.v.sg.composing = "" }

func (k *stageTyping) RefusesComposition() bool { return !k.v.takes() }

func (k *stageTyping) TextInputState() ui.TextInputState {
	box, sg := k.hands.LayoutBounds(), k.v.sg
	return ui.TextInputState{Caret: ui.Rect{X: box.X + sg.caretX, Y: box.Y + sg.caretY, W: 1, H: 18}, Multiline: true}
}

func (k *stageTyping) Command(name string, run bool) bool {
	return k.v.takes() && k.v.edit(name, run)
}

func (v *computerView) key(key ui.Key, mods ui.Modifiers) bool {
	name := pageKeys[key]
	if mods&ui.Cmd != 0 {
		command := editKeys[key]
		if command == "undo" && mods&ui.Shift != 0 {
			command = "redo"
		}
		if command != "" {
			return v.edit(command, true)
		}
		if name == "" {
			return false
		}
		name = "Mod+" + name
	} else if name == "" {
		// Its text comes by itself.
		return mods&(ui.Ctrl|ui.Super) == 0
	}
	v.send(agentproto.BotScreenEvent{Do: "key", Text: name, Shift: mods&ui.Shift != 0, Alt: mods&ui.Alt != 0})
	return true
}

// sendText types. Single characters go as keys, since some pages wait for those.
func (v *computerView) sendText(text string) {
	r, n := utf8.DecodeRuneInString(text)
	switch {
	case text == "", n == len(text) && (unicode.IsControl(r) || r == ' '): // keys bring these
	case n == len(text) && r < utf8.RuneSelf && r != '+':
		v.send(agentproto.BotScreenEvent{Do: "key", Text: text})
	default:
		v.send(agentproto.BotScreenEvent{Do: "text", Text: text})
	}
}

// edit does an edit command with the clipboard of this device, and reports
// whether there is one of that name. Without run it only reports.
func (v *computerView) edit(command string, run bool) bool {
	do := func(e agentproto.BotScreenEvent) {
		if run {
			v.send(e)
		}
	}
	press := func(key string) { do(agentproto.BotScreenEvent{Do: "key", Text: key}) }
	c := ui.Current()
	switch command {
	case "copy", "cut":
		if run {
			v.ctl.host.Bots().CopyFromScreenAsync(v.bot().ServerID, v.session, func(text string) {
				c.WriteClipboard(text)
				if command == "cut" {
					press("Backspace")
				}
			})
		}
	case "paste", "pasteAndMatchStyle":
		if text := c.Clipboard().Text(); text != "" {
			do(agentproto.BotScreenEvent{Do: "text", Text: text})
		}
	case "selectAll":
		press("Mod+A")
	case "undo":
		press("Mod+Z")
	case "redo":
		press("Mod+Shift+Z")
	case "delete":
		press("Delete")
	default:
		return false
	}
	return true
}

// followKeyboard opens the phone's keyboard when a tap went into a field.
func (v *computerView) followKeyboard() {
	sg := v.sg
	if !v.mine() {
		sg.keys.open = false
		return
	}
	if !sg.keys.await {
		return
	}
	if typing, done := v.ctl.host.Bots().ScreenTyping(v.bot().ServerID, v.session); done {
		sg.keys.await = false
		if typing != sg.keys.open {
			sg.setKeyboard(typing)
		}
	}
}

// renderPhoneKeyboard takes what the phone's keyboard types.
func (v *computerView) renderPhoneKeyboard() {
	sg := v.sg
	in := ui.TextInputBase(live.Field(func() *string { return &sg.keys.text })).
		OnPaste(func(text string) bool {
			if text != "" {
				v.send(agentproto.BotScreenEvent{Do: "text", Text: text})
			}
			return true
		}).
		OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeySpace || pageKeys[k.Key] == "" {
				return false
			}
			return v.key(k.Key, k.Mods)
		}).
		OnChange(func() {
			text := strings.TrimRight(sg.keys.text, "\n")
			sg.keys.text = ""
			if text == " " {
				v.send(agentproto.BotScreenEvent{Do: "key", Text: "Space"})
				return
			}
			v.sendText(text)
		}).
		OnSubmit(func() { v.send(agentproto.BotScreenEvent{Do: "key", Text: "Enter"}) })
	in.Key("bot-screen-keys").Label(v.tx.BotsComputerKeyboard()).
		Style(s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Width(2), s.Height(2), s.Padding(0), s.Opacity(0), s.FontSize(kit.FontReading)).AutoFocus().
		OnFocus(func(in bool) {
			if !in && sg.keys.open {
				sg.setKeyboard(false) // the system closed the keyboard
			}
		})
}
