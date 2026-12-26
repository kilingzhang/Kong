package bots

import (
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// stageState is the page as one view shows it, and what the user does on it.
type stageState struct {
	box ui.Handle
	// The picture fits the view at zoom 1. x and y are where it begins.
	zoom, x, y float32
	focus      bool // the stage takes the keyboard at the next frame
	address    string
	composing  string // what an input method has not settled yet
	caretX     float32
	caretY     float32

	finger    stageFinger
	keys      stageKeyboard
	answer    string // to the page's question
	clicks    int    // of the bot, as last shown
	clickedAt time.Time
}

// stageFinger is the finger on a phone's stage.
type stageFinger struct {
	down, moved, canceled bool
	lifted                bool // it left the glass, and nothing took it over
	startX, startY        float32
	lastX, lastY          float32
}

// stageKeyboard is the phone's keyboard, as it types into the page.
type stageKeyboard struct {
	open     bool
	await    bool // a tap may have gone into a field
	focus    bool
	hadFocus bool
	text     string
}

const (
	maxStageZoom = 4
	tapSlop      = 8
)

// layout puts a picture of pw by ph into a view of w by h, and keeps it there.
func (sg *stageState) layout(w, h, pw, ph float32) (scale float32) {
	sg.zoom = min(max(sg.zoom, 1), maxStageZoom)
	scale = min(w/pw, h/ph) * sg.zoom
	within := func(at, size, view float32) float32 {
		if size <= view {
			return (view - size) / 2
		}
		return min(max(at, view-size), 0)
	}
	sg.x, sg.y = within(sg.x, pw*scale, w), within(sg.y, ph*scale, h)
	return scale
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
	sg.keys = stageKeyboard{open: open, focus: open, await: sg.keys.await}
}

// renderStage is the live picture of the page.
func (v *computerView) renderStage(c *ui.Context) {
	p, sg := v.p, v.sg
	pic, bm := v.ctl.picture(v.e, v.scr.SessionID, true)
	pw, ph := pic.Width, pic.Height
	if pw <= 0 || ph <= 0 {
		pw, ph = 1280, 800
	}
	stage := ui.Box(c.Key("bot-screen-stage")).Bind(&sg.box).Grow(1).FillWidth().MinHeight(0).Clip().Background(c.Theme().Text.Alpha(.045)).Label(v.tx.BotsComputerStage())
	switch {
	case v.phone:
		stage.KeepFocus() // a tap leaves the keyboard open
	case v.mine:
		stage.Focusable().TextCaret(ui.Rect{X: sg.caretX, Y: sg.caretY, W: 1, H: 18})
		if sg.focus {
			sg.focus = false
			sg.box.Focus(c)
		}
	}
	box := sg.box.Bounds(c)
	scale := float32(0)
	if box.W > 0 && box.H > 0 {
		scale = sg.layout(box.W, box.H, pw, ph)
	}
	// A finger that starts to scroll or to go back ends its press here too,
	// with an event like any other. What sees every event sees only real ones.
	stage.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerUp {
			sg.finger.lifted = true
		}
	})
	stage.HandleInput(func(ev ui.InputEvent) bool {
		b := sg.box.Bounds(c)
		if b.W <= 0 || b.H <= 0 {
			return false
		}
		return v.input(c, ev, stageSize{w: b.W, h: b.H, pw: pw, ph: ph})
	})
	stage.Children(func() {
		switch {
		case bm == nil:
			ui.Column(c).Fill().Center().Gap(10).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 18, c.Theme().Dark, p, kit.MotionDisabled(v.ctl.host.Motion(), c))
				ui.Text(c, v.tx.BotsComputerLoadingPicture()).FontSize(kit.FontBody).TextColor(p.Muted)
			})
			return
		case scale == 0:
			ui.Image(c, bm).Fill().Fit(ui.Contain)
		default:
			ui.Box(c.Key("bot-screen-picture")).Absolute().IgnoreInput(true).Left(sg.x).Top(sg.y).Size(pw*scale, ph*scale).Shadow(0, 1, 6, 0, ui.RGBA(0, 0, 0, .12)).Children(func() {
				ui.Image(c, bm).Fill().Fit(ui.Contain)
			})
			if at := pic.Pointer; at != nil && !v.scr.User {
				v.renderPointer(c, *at, scale)
			}
		}
		if sg.composing != "" {
			ui.Text(c.Key("bot-screen-composing"), sg.composing).Absolute().IgnoreInput(true).Left(max(4, sg.caretX)).Top(sg.caretY+20).Padding(3, 7).Radius(6).
				FontSize(kit.FontBody).TextColor(p.Text).Background(c.Theme().Background).Border(1, c.Theme().Text.Alpha(.15)).Underline()
		}
		if v.scr.Question != "" {
			v.renderQuestion(c)
		}
	})
}

// renderPointer shows where the bot points, with a ring when it clicks.
func (v *computerView) renderPointer(c *ui.Context, at agentproto.BotPointer, scale float32) {
	sg := v.sg
	still := kit.MotionDisabled(v.ctl.host.Motion(), c)
	if at.Clicks != sg.clicks {
		if at.Clicks > sg.clicks {
			sg.clickedAt = c.Now()
		}
		sg.clicks = at.Clicks
	}
	size := float32(22)
	dot := ui.Box(c.Key("bot-screen-pointer")).Absolute().IgnoreInput(true).Size(size, size)
	x, y := float32(at.X), float32(at.Y)
	if !still {
		x, y = dot.Animate("x", x, 260*time.Millisecond), dot.Animate("y", y, 260*time.Millisecond)
	}
	dot.Left(sg.x + x*scale - size/2).Top(sg.y + y*scale - size/2)
	accent := v.p.Accent
	dot.Children(func() {
		const ring = 450 * time.Millisecond
		if age := c.Now().Sub(sg.clickedAt); !still && age >= 0 && age < ring {
			f := float32(age) / float32(ring)
			r := size/2 + f*14
			ui.Box(c.Key("ring")).Absolute().Left(size/2-r).Top(size/2-r).Size(2*r, 2*r).Radius(r).Border(2, accent.Alpha(1-f))
			c.AnimationFrame()
		}
		ui.Box(c).Absolute().Left(4).Top(4).Size(size-8, size-8).Radius(size/2).Background(accent).Border(2, ui.Hex("#FFFFFF")).Shadow(0, 1, 5, 0, ui.RGBA(0, 0, 0, .35))
	})
}

// renderQuestion shows what a page asks in a box of its own, which pictures
// do not have.
func (v *computerView) renderQuestion(c *ui.Context) {
	p, sg := v.p, v.sg
	ui.Column(c.Key("bot-screen-question")).Absolute().Fill().Center().Padding(20).Background(ui.RGBA(0, 0, 0, .28)).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(380).Padding(16).Gap(12).Radius(12).Background(c.Theme().Background).Border(1, c.Theme().Text.Alpha(.12)).Children(func() {
			ui.Text(c, v.tx.BotsComputerAsks()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Muted)
			ui.Text(c, v.scr.Question).FontSize(kit.FontReading).LineHeight(1.45).TextColor(p.Text).Selectable()
			if !v.mine {
				return
			}
			answer := func(yes bool) func() {
				return func() {
					v.send(agentproto.BotScreenEvent{Do: "answer", Yes: yes, Text: sg.answer})
					sg.answer, sg.focus = "", true
				}
			}
			if v.scr.Prompts {
				kit.SettingsTextField(c, "bot-screen-answer", &sg.answer, v.tx.BotsComputerAnswer(), "", 0).FillWidth().OnSubmit(answer(true))
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				kit.SettingsButton(c, "bot-screen-no", p, v.tx.BotsCancel()).OnClick(answer(false))
				kit.SettingsPrimaryButton(c, "bot-screen-yes", p, v.tx.DialogOK()).OnClick(answer(true))
			})
		})
	})
}

type stageSize struct{ w, h, pw, ph float32 }

// input takes what the user does on the picture. Zooming and moving it are
// theirs alone; the rest goes to the page while they have control.
func (v *computerView) input(c *ui.Context, ev ui.InputEvent, size stageSize) bool {
	sg := v.sg
	scale := sg.layout(size.w, size.h, size.pw, size.ph)
	mine := v.mine && v.scr.Question == ""
	at := func(do string) agentproto.BotScreenEvent {
		return agentproto.BotScreenEvent{
			Do: do, X: float64((ev.X - sg.x) / scale), Y: float64((ev.Y - sg.y) / scale),
			Shift: ev.Mods&ui.Shift != 0, Alt: ev.Mods&ui.Alt != 0,
		}
	}
	scroll := func(dx, dy float32) {
		dx, dy = sg.pan(dx, dy, size.w, size.h, size.pw, size.ph)
		if mine && (dx != 0 || dy != 0) {
			e := at("wheel")
			e.DX, e.DY = float64(-dx/scale), float64(-dy/scale)
			v.send(e)
		}
	}
	switch ev.Kind {
	case ui.InputZoom:
		sg.zoomAt(ev.Scale, ev.X, ev.Y)
		sg.finger.canceled = true // the fingers of a pinch tap nothing
		return true
	case ui.InputScroll:
		if !mine && sg.zoom <= 1 {
			return false
		}
		scroll(-ev.DX, -ev.DY)
		return true
	case ui.InputPointerDown, ui.InputPointerMove, ui.InputPointerUp:
		if ev.Pointer == ui.PointerTouch {
			return v.touched(ev, at, scroll)
		}
		if !mine {
			return false
		}
		return v.mouse(c, ev, at)
	}
	if !mine {
		return false
	}
	return v.typed(c, ev)
}

var mouseButtons = map[int]string{0: "left", 1: "right", 2: "middle"}

func (v *computerView) mouse(c *ui.Context, ev ui.InputEvent, at func(string) agentproto.BotScreenEvent) bool {
	switch ev.Kind {
	case ui.InputPointerDown:
		if !v.phone {
			v.sg.box.Focus(c)
		}
		v.sg.caretX, v.sg.caretY = ev.X, ev.Y
		e := at("down")
		e.Button, e.Clicks = mouseButtons[ev.Button], ev.Clicks
		v.send(e)
	case ui.InputPointerUp:
		e := at("up")
		e.Button, e.Clicks = mouseButtons[ev.Button], ev.Clicks
		v.send(e)
	default:
		e := at("move")
		e.Button = mouseButtons[ev.Button]
		v.send(e)
	}
	return true
}

// touched turns a tap into a click and a drag into scrolling.
func (v *computerView) touched(ev ui.InputEvent, at func(string) agentproto.BotScreenEvent, scroll func(dx, dy float32)) bool {
	sg, f := v.sg, &v.sg.finger
	switch ev.Kind {
	case ui.InputPointerDown:
		*f = stageFinger{down: true, startX: ev.X, startY: ev.Y, lastX: ev.X, lastY: ev.Y}
	case ui.InputPointerMove:
		if !f.down || f.canceled {
			return f.down
		}
		if !f.moved && math.Hypot(float64(ev.X-f.startX), float64(ev.Y-f.startY)) < tapSlop {
			return true
		}
		f.moved = true
		dx, dy := ev.X-f.lastX, ev.Y-f.lastY
		f.lastX, f.lastY = ev.X, ev.Y
		scroll(dx, dy)
	case ui.InputPointerUp:
		tap := f.down && f.lifted && !f.moved && !f.canceled && !ev.Canceled
		f.down = false
		if tap && v.mine && v.scr.Question == "" {
			sg.caretX, sg.caretY = ev.X, ev.Y
			v.send(at("move"))
			for _, do := range []string{"down", "up"} {
				e := at(do)
				e.Button, e.Clicks = "left", max(ev.Clicks, 1)
				v.send(e)
			}
			sg.keys.await = true
		}
	}
	return true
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

func (v *computerView) typed(c *ui.Context, ev ui.InputEvent) bool {
	sg := v.sg
	switch ev.Kind {
	case ui.InputCompose:
		sg.composing = ev.Text
		return true
	case ui.InputText:
		sg.composing = ""
		v.sendText(ev.Text)
		return true
	case ui.InputCommand:
		return v.edit(c, ev.Text)
	case ui.InputKeyDown:
		if sg.composing != "" {
			return false
		}
		return v.key(c, ev.Key, ev.Mods)
	}
	return false
}

func (v *computerView) key(c *ui.Context, key ui.Key, mods ui.Modifiers) bool {
	name := pageKeys[key]
	if mods&ui.Cmd != 0 {
		command := editKeys[key]
		if command == "undo" && mods&ui.Shift != 0 {
			command = "redo"
		}
		if command != "" {
			return v.edit(c, command)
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

// edit does an edit command with the clipboard of this device.
func (v *computerView) edit(c *ui.Context, command string) bool {
	press := func(key string) { v.send(agentproto.BotScreenEvent{Do: "key", Text: key}) }
	switch command {
	case "copy", "cut":
		services := c.Services()
		v.ctl.host.Bots().CopyFromScreenAsync(v.e.ServerID, v.scr.SessionID, func(text string) {
			services.WriteClipboard(text)
			if command == "cut" {
				press("Backspace")
			}
		})
	case "paste", "pasteAndMatchStyle":
		if text := c.Services().ReadClipboard(); text != "" {
			v.send(agentproto.BotScreenEvent{Do: "text", Text: text})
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

// renderPhoneKeyboard takes what the phone's keyboard types. It opens by
// itself when a tap went into a field.
func (v *computerView) renderPhoneKeyboard(c *ui.Context) {
	sg := v.sg
	if !v.mine {
		sg.keys.open = false
		return
	}
	if sg.keys.await {
		if typing, done := v.ctl.host.Bots().ScreenTyping(v.e.ServerID, v.scr.SessionID); done {
			sg.keys.await = false
			if typing != sg.keys.open {
				sg.setKeyboard(typing)
			}
		}
	}
	if !sg.keys.open {
		return
	}
	in := ui.TextInputBase(c.Key("bot-screen-keys"), &sg.keys.text).FocusBind(&sg.keys.focus, true).Absolute().Bottom(0).Left(0).Size(2, 2).Padding(0).Opacity(0).
		FontSize(kit.FontReading).Label(v.tx.BotsComputerKeyboard()).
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
			return v.key(c, k.Key, k.Mods)
		})
	in.OnChange(func() {
		text := strings.TrimRight(sg.keys.text, "\n")
		sg.keys.text = ""
		if text == " " {
			v.send(agentproto.BotScreenEvent{Do: "key", Text: "Space"})
			return
		}
		v.sendText(text)
	}).OnSubmit(func() { v.send(agentproto.BotScreenEvent{Do: "key", Text: "Enter"}) })
	// The system closed the keyboard.
	if sg.keys.focus {
		sg.keys.hadFocus = true
	} else if sg.keys.hadFocus {
		sg.setKeyboard(false)
	}
}
