package workflows

import (
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func icon(symbol, svg string) kit.IconRef {
	return kit.IconRef{Symbol: symbol, Weight: sfsymbols.Medium, SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` + svg + `</svg>`))}
}

var (
	backIcon   = icon("arrow.uturn.backward", `<path d="M5.5 3L2.5 6l3 3"/><path d="M2.8 6h6.4a3.6 3.6 0 0 1 0 7.2H6"/>`)
	playIcon   = icon("play.fill", `<path d="M4.6 3.2l8 4.8-8 4.8z" fill="currentColor"/>`)
	pauseIcon  = icon("pause.fill", `<path d="M5.4 3.6v8.8M10.6 3.6v8.8" stroke-width="2"/>`)
	stopIcon   = icon("stop.fill", `<rect x="4" y="4" width="8" height="8" rx="1.6" fill="currentColor"/>`)
	againIcon  = icon("arrow.clockwise", `<path d="M13 8a5 5 0 1 1-1.6-3.7"/><path d="M13.2 2.6v3h-3"/>`)
	doneIcon   = icon("checkmark", `<path d="M3.6 8.4l2.9 2.9 5.9-6.6"/>`)
	skipIcon   = icon("forward.end", `<path d="M3.4 3.8l5.4 4.2-5.4 4.2z"/><path d="M12.4 3.6v8.8"/>`)
	eyeIcon    = icon("eye", `<path d="M1.8 8s2.3-4.2 6.2-4.2S14.2 8 14.2 8s-2.3 4.2-6.2 4.2S1.8 8 1.8 8z"/><circle cx="8" cy="8" r="1.9"/>`)
	lockIcon   = icon("lock", `<rect x="3.6" y="7.2" width="8.8" height="6.2" rx="1.6"/><path d="M5.6 7.2V5.4a2.4 2.4 0 0 1 4.8 0v1.8"/>`)
	clockIcon  = icon("clock", `<circle cx="8" cy="8" r="5.8"/><path d="M8 4.8V8l2.2 1.4"/>`)
	branchIcon = icon("arrow.triangle.branch", `<path d="M8 1.9l6.1 6.1L8 14.1 1.9 8z"/><path d="M8 5.6v2.8M8 10.6v.1"/>`)
	eachIcon   = icon("list.bullet", `<path d="M5.5 4h8M5.5 8h8M5.5 12h8M2.5 4h.1M2.5 8h.1M2.5 12h.1" stroke-width="1.6"/>`)
	codeIcon   = icon("curlybraces", `<path d="M5.6 2.6c-1.5 0-2 .7-2 1.9v1.6c0 1-.5 1.6-1.4 1.9.9.3 1.4.9 1.4 1.9v1.6c0 1.2.5 1.9 2 1.9M10.4 2.6c1.5 0 2 .7 2 1.9v1.6c0 1 .5 1.6 1.4 1.9-.9.3-1.4.9-1.4 1.9v1.6c0 1.2-.5 1.9-2 1.9"/>`)
	minusIcon  = icon("minus", `<path d="M3.5 8h9"/>`)
	fitIcon    = icon("arrow.up.left.and.arrow.down.right", `<path d="M2.5 6V3.6a1.1 1.1 0 0 1 1.1-1.1H6M10 2.5h2.4a1.1 1.1 0 0 1 1.1 1.1V6M13.5 10v2.4a1.1 1.1 0 0 1-1.1 1.1H10M6 13.5H3.6a1.1 1.1 0 0 1-1.1-1.1V10"/>`)
	crossIcon  = icon("xmark", `<path d="M4 4l8 8M12 4l-8 8"/>`)
	trashIcon  = icon("trash", `<path d="M2.8 4.2h10.4M6 4V2.6h4V4M4 4.2l.6 9.2h6.8l.6-9.2M6.7 6.8v4M9.3 6.8v4"/>`)
	chatIcon   = icon("bubble.left", `<path d="M2.4 4.4c0-1 .8-1.8 1.8-1.8h7.6c1 0 1.8.8 1.8 1.8v5c0 1-.8 1.8-1.8 1.8H7.2l-3 2.4v-2.4c-1 0-1.800-.8-1.800-1.800z"/>`)
	powerIcon  = icon("power", `<path d="M8 2.4v5.2"/><path d="M4.7 4.5a5 5 0 1 0 6.6 0"/>`)
	redoIcon   = icon("arrow.uturn.forward", `<path d="M10.5 3l3 3-3 3"/><path d="M13.2 6H6.8a3.6 3.6 0 0 0 0 7.2H10"/>`)
	tidyIcon   = icon("square.grid.2x2", `<rect x="2.6" y="2.6" width="4.4" height="4.4" rx="1.1"/><rect x="9" y="2.6" width="4.4" height="4.4" rx="1.1"/><rect x="2.6" y="9" width="4.4" height="4.4" rx="1.1"/><rect x="9" y="9" width="4.4" height="4.4" rx="1.1"/>`)
	pickIcon   = icon("chevron.up.chevron.down", `<path d="M5 6l3-3 3 3M5 10l3 3 3-3"/>`)
	moreIcon   = icon("ellipsis", `<path d="M3.4 8h.1M8 8h.1M12.6 8h.1" stroke-width="2.2"/>`)
	penIcon    = icon("pencil", `<path d="M3 13l.7-3L10.600 3.100a1.300 1.300 0 0 1 1.800 0l.5.5a1.300 1.300 0 0 1 0 1.800L6 12.300z"/>`)
	fileIcon   = icon("text.badge.plus", `<path d="M2.6 4h9.600M2.6 7.600h6M2.6 11.200h3.800"/><path d="M11.400 8.400v5.200M8.800 11h5.200"/>`)
	copyIcon   = icon("doc.on.doc", `<rect x="5.400" y="5.400" width="7.600" height="7.600" rx="1.700"/><path d="M10.600 3.200A1.400 1.400 0 0 0 9.300 2.600H4.200a1.600 1.600 0 0 0-1.600 1.600v5.100c0 .6.300 1.100.700 1.300"/>`)
	joinIcon   = icon("arrow.triangle.merge", `<path d="M2.6 3.6h2.2c1.7 0 2.6 4.4 4.4 4.4h4.2M2.6 12.4h2.2c1.7 0 2.6-4.400 4.400-4.400"/><path d="M11.4 6l2 2-2 2"/>`)
)

func markSVG(inner string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16">` + inner + `</svg>`))
}

var (
	askMark   = markSVG(`<circle cx="8" cy="8" r="6.4" fill="currentColor" fill-opacity=".22"/><circle cx="8" cy="8" r="3.4" fill="currentColor"/>`)
	pauseMark = markSVG(`<circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" stroke-width="1.5"/><path d="M6.4 5.8v4.4M9.6 5.8v4.4" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/>`)
	doneMark  = markSVG(`<circle cx="8" cy="8" r="6.75" fill="currentColor"/><path d="M5.2 8.2L7.2 10.2L10.9 6" fill="none" stroke="#ffffff" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>`)
	endMark   = markSVG(`<circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" stroke-width="1.5"/><path d="M5.8 5.8L10.2 10.2M10.2 5.800L5.800 10.200" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/>`)
)

// pen has the look of the window. What draws with it is made anew with that, so
// all of it stays as it is.
type pen struct {
	ctl   *Controller
	th    *ui.Theme
	p     kit.Palette
	tx    locales.Messages
	tones kit.AgentTones
	side  kit.AgentSidebarTones
	surf  kit.AgentSurfaceSpec
	st    kit.SidebarSessionColors
	// still leaves out motion, phone says the page is a screen of a phone, and
	// nested that it is drawing the list that is open under a button.
	still  bool
	phone  bool
	nested bool
	// clock tells the time every now and then, for what says how long ago
	// something was. Without it that is said once.
	clock func() time.Time
}

func (ctl *Controller) pen(th *ui.Theme, p kit.Palette, tx locales.Messages) *pen {
	return &pen{
		ctl: ctl, th: th, p: p, tx: tx, tones: ctl.host.AgentTones(th, p),
		side: kit.AgentSidebarTextTones(th, p), surf: kit.AgentSurfaces(ctl.host.Material(), th, p), st: kit.SidebarSessionStatusColors(th.Dark),
		still: kit.MotionDisabled(ctl.host.Motion()),
	}
}

// text is words of a size, a weight and a colour. What changes while it shows is
// given as a function.
func (d *pen) text[T ui.StringValue, C s.ColorValue](words T, size float32, weight s.Weight, col C) ui.Element {
	return ui.Text(words).Style(s.FontSize(size), s.FontWeight(weight), s.TextColor(col))
}

// line is text that is cut where its line ends.
func (d *pen) line[T ui.StringValue, C s.ColorValue](words T, size float32, weight s.Weight, col C) ui.Element {
	return d.text(words, size, weight, col).Style(s.SingleLine(true), s.Ellipsis("…"))
}

// ground is the colour under the canvas.
func (d *pen) ground() s.Color { return d.p.Canvas.Mix(d.p.Text, .026) }

// float gives something that lies over the canvas its surface.
func (d *pen) float(e ui.Element) ui.Element {
	return e.Style(s.Background(d.p.SurfaceRaised), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.13)), s.Shadow(s.BoxShadow{Y: 3, Blur: 14, Color: s.RGBA(15, 18, 30, .10)}))
}

// comesUp has something that floats come in from a little way below.
func (d *pen) comesUp(e ui.Element, by float32, in time.Duration) ui.Element {
	if d.still {
		return e
	}
	return e.Style(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: in, Ease: kit.MotionEaseOut}, Pose: true, Opacity: true, ExitDuration: -1}),
		s.Enter(s.Opacity(0), s.Y(by)))
}

// iconButton is a small button with an icon alone, named by label.
func (d *pen) iconButton(key any, ic kit.IconRef, size, glyph float32, label string, tone s.Color) ui.Element {
	return kit.PageIconButton(key, d.p, kit.PageIcon{Icon: ic, Size: size, Glyph: glyph, Tone: tone}, label)
}

// ghost is a quiet button with an icon and a word.
func (d *pen) ghost(key string, ic kit.IconRef, label string, tone s.Color) ui.Element {
	return kit.PageGhostButton(key, d.p, label, func() {
		ic.DrawView(12, tone, sfsymbols.Medium, true).Style(s.NoShrink(true))
		d.line(label, kit.FontLabel, kit.WeightMedium, tone)
	})
}

// rule is a thin line across.
func (d *pen) rule() {
	ui.Box().Style(s.Width(s.Fill), s.Height(.5), s.Background(d.p.Text.Alpha(.08)), s.NoShrink(true))
}

func (d *pen) monogram(name string, size float32) {
	kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: d.th.Dark, P: d.p, Name: name, Size: size, Radius: 3.5})
}

// ago says how long ago a moment was, in a few characters.
func (d *pen) ago(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return kit.FormatRelativeAge(d.tx, d.ctl.now(), ms)
}

// age says that of a moment for as long as it shows.
func (d *pen) age(ms int64) func() string {
	return func() string {
		if d.clock != nil {
			d.clock()
		}
		return d.ago(ms)
	}
}

// took says how long something lasted.
func (d *pen) took(ms int64) string {
	sec := max(ms, 0) / 1000
	switch {
	case sec < 60:
		return d.tx.FlowSeconds(int(max(sec, 1)))
	case sec < 3600:
		return d.tx.FlowMinutes(int(sec / 60))
	}
	return d.tx.FlowHours(int(sec / 3600))
}

// lasts says how long something that goes on has lasted by now, and goes on
// saying it.
func (d *pen) lasts(since int64) func() string {
	now := live.Every(time.Second, nil)
	return func() string {
		now()
		return d.took(d.ctl.now().UnixMilli() - since)
	}
}

// Attributes that stand in many places here.
var (
	// takesRest gives a line what room the others leave.
	takesRest = s.Of(s.Grow(1), s.Basis(0), s.MinWidth(0))
	// gives lets a line get shorter than its words.
	gives  = s.Of(s.Shrink(1), s.MinWidth(0))
	stays  = s.NoShrink(true)
	middle = s.Align(s.Center)
	centre = s.Of(s.Align(s.Center), s.Justify(s.Center))
	wide   = s.Width(s.Fill)
	digits = s.FontFeatures("tnum")
)

// lit is what something wears while the pointer is over it or presses it.
func lit(attrs ...s.Attr) s.Attr { return s.Of(kit.Hovered(attrs...), s.Pressed(attrs...)) }

// square is the room of a mark.
func square(w, h float32) s.Attr { return s.Of(s.Width(w), s.Height(h), centre, stays) }

// mark is an icon in the middle of a room of its own.
func (d *pen) mark(w, h float32, ic kit.IconRef, glyph float32, tone s.Color) ui.Element {
	return ui.Box().Style(square(w, h)).Children(func() { ic.DrawView(glyph, tone, sfsymbols.Medium, true) })
}
