package remotedesktop

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The small parts that the screens of a computer are made of. They are dark in
// either appearance.

var (
	rdWhite = s.Hex("#FFFFFF")
	// rdUnderBar is where a menu stands under its button.
	rdUnderBar = ui.Placement{Offset: 6}
)

// rdInk is how the words in a button or a box are drawn.
func rdInk[C s.ColorValue](size float32, weight s.Weight, col C) s.Attr {
	return s.Of(s.FontSize(size), s.FontWeight(weight), s.TextColor(col))
}

// rdWords is how a text of one line is drawn.
func rdWords[C s.ColorValue](size float32, weight s.Weight, col C) s.Attr {
	return s.Of(rdInk(size, weight, col), s.SingleLine(true))
}

// rdLabel is the text in a button, which has the button's look. Only the text
// itself can be held on one line, not the button around it.
func rdLabel[V ui.StringValue](words V) ui.Element {
	return ui.Text(words).Style(s.SingleLine(true))
}

func rdCenter() s.Attr { return s.Of(s.Align(s.Center), s.Justify(s.Center)) }

func rdSize(w, h float32) s.Attr { return s.Of(s.Width(w), s.Height(h)) }

// rdRim is a hairline around something.
func rdRim(col s.Color) s.Attr { return s.Of(s.BorderWidth(.5), s.BorderColor(col)) }

// rdCover fills the picture.
func rdCover() s.Attr { return s.Of(s.Position(s.Absolute), s.Insets(0)) }

func rdFill() s.Attr { return s.Of(s.Width(s.Fill), s.Height(s.Fill)) }

// rdNote is the ground of words over the picture.
func rdNote(ch rdChromePalette, radius float32) s.Attr {
	return s.Of(s.Radius(radius), s.Background(s.RGBA(17, 19, 27, 0.90)), rdRim(ch.pillBorder), s.Shadow(s.BoxShadow{Y: 8, Blur: 22, Color: s.RGBA(0, 0, 0, 0.5)}))
}

// rdMenuPanel is the ground of a menu of the bar.
func rdMenuPanel(ch rdChromePalette, width float32) s.Attr {
	return s.Of(s.Width(width), s.Radius(13), s.Background(ch.popBg), s.BorderWidth(1), s.BorderColor(ch.popBorder), s.Shadow(s.BoxShadow{Y: 16, Blur: 40, Color: s.RGBA(0, 0, 0, 0.52)}))
}

// rdFormOpts is a dialog over the screen of a computer.
func rdFormOpts(key, title string, shut func()) kit.DialogOpts {
	return kit.DialogOpts{
		Key: key, Title: title, Width: 400, Edge: s.Palette.Text.Alpha(.2), Top: 18, Side: 18, Bottom: 18, Gap: 14, Shade: .62,
		Shadow: s.BoxShadow{Y: 20, Blur: 52, Color: s.RGBA(0, 0, 0, .58)}, Shut: shut,
	}
}

// rdAcross holds what is wider than its room and scrolls sideways.
func rdAcross(key string) ui.Element {
	return ui.ScrollView().Key(key).Style(s.Overflow(s.ScrollX)).ScrollbarAxes(false, false)
}

func rdLine(ch rdChromePalette) {
	ui.Box().Style(s.Width(s.Fill), s.Height(.5), s.Background(ch.pillBorder))
}

// rdStageBtn is a button on the cards in place of a picture.
func rdStageBtn(key string, ch rdChromePalette, label string, pad float32, solid bool, onClick func()) ui.Element {
	b := ui.ButtonBase().Key(key).Label(label).Style(s.Height(32), s.Padding(0, pad), s.Radius(8), rdCenter())
	if solid {
		b.Style(s.Background(ch.accent), rdInk(kit.FontLabel, kit.WeightStrong, rdWhite))
	} else {
		b.Style(s.Background(ch.pillBg), rdRim(ch.pillBorder), rdInk(kit.FontLabel, kit.WeightMedium, ch.fgPrimary), kit.Hovered(s.Background(ch.pillHover)))
	}
	return b.OnClick(onClick).Children(func() { rdLabel(label) })
}

// rdMenuBtn is a button in a menu of the bar, which shares its line with others.
func rdMenuBtn(key string, ch rdChromePalette, label string, disabled func() bool, onClick func()) {
	live.Else(&disabled, false)
	ui.ButtonBase().Key(key).Label(label).Disabled(live.Of(disabled)).Style(s.Grow(1), s.Height(28), s.Padding(0, 8), s.Radius(7), rdCenter(),
		s.Background(ch.pillBg), rdRim(ch.pillBorder), rdInk(kit.FontLabel, kit.WeightMedium, ch.fgPrimary),
		kit.Hovered(s.Background(ch.pillHover)), s.Disabled(s.TextColor(ch.fgFaint), s.Background(ch.pillBg))).
		OnClick(onClick).Children(func() { rdLabel(label) })
}

// rdSwitch is a line of a menu that turns something on and off.
type rdSwitch struct {
	key, label string
	icon       *kit.IconRef
	on         func() bool
	toggle     func()
	// tall gives it the room of a line on its own.
	tall bool
}

func (o rdSwitch) render(ch rdChromePalette) {
	on := live.Of(o.on)
	h, pad, track, knob := float32(28), float32(6), float32(28), float32(12)
	if o.tall {
		h, pad, track, knob = 32, 8, 30, 13
	}
	if o.icon != nil {
		pad = 8
	}
	ui.ButtonBase().Key(o.key).Label(o.label).AccessSelected(on).Style(s.Width(s.Fill), s.Height(h), s.Padding(0, pad), s.Radius(pad+1), s.Gap(8), s.Align(s.Center),
		kit.Hovered(s.Background(ch.pillHover))).
		OnClick(o.toggle).Children(func() {
		if o.icon != nil {
			o.icon.StandardView(ch.fgMuted).Style(s.NoShrink(true))
		}
		ui.Text(o.label).Style(s.Grow(1), rdWords(kit.FontLabel, kit.WeightMedium, ch.fgPrimary))
		ui.Row().Style(rdSize(track, knob+4), s.Padding(2), s.Radius(knob/2+2), s.Align(s.Center), s.NoShrink(true), s.Background(ch.pillBg),
			s.When(on, s.Justify(s.End), s.Background(ch.emerald))).Children(func() {
			ui.Box().Style(rdSize(knob, knob), s.Radius(knob/2), s.Background(rdWhite))
		})
	})
}

// rdChoice is one of a few answers side by side.
type rdChoice struct {
	key, label string
	on         func() bool
	pick       func()
}

// rdChoices shows the answers to title side by side. On a phone they are tall
// enough for a finger.
func rdChoices(ch rdChromePalette, tall bool, title string, choices ...rdChoice) {
	size, weight, col := kit.FontCaption, kit.WeightMedium, ch.fgMuted
	gap, round, look := float32(5), float32(9), s.Of(s.Height(26), s.Radius(6), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium))
	if tall {
		size, weight = kit.FontLabel, kit.WeightStrong
		gap, round, look = 6, 12, s.Of(s.Height(36), s.Radius(9), s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong))
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
		ui.Text(title).Style(s.FontSize(size), s.FontWeight(weight), s.TextColor(col))
		ui.Row().Style(s.Width(s.Fill), s.Padding(3), s.Gap(3), s.Radius(round), s.Background(ch.pillBg)).Children(func() {
			for _, o := range choices {
				on := live.Of(o.on)
				ui.ButtonBase().Key(o.key).Label(o.label).AccessSelected(on).Style(s.Grow(1), s.MinWidth(0), rdCenter(), look, s.TextColor(ch.fgMuted),
					kit.Hovered(s.Background(ch.pillHover), s.TextColor(ch.fgPrimary)), kit.Holds(on, s.Background(ch.accent), s.TextColor(rdWhite))).
					OnClick(o.pick).Children(func() { rdLabel(o.label) })
			}
		})
	})
}

// rdStarting turns while the first picture is on its way.
func rdStarting(ch rdChromePalette, tx locales.Messages) {
	ui.Column().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		kit.RenderPixelOrbitSpinner(22, true, kit.Colors(true), kit.MotionContextDisabled())
		ui.Text(tx.RemoteDesktopStageStarting()).Style(s.FontSize(kit.FontLabel), s.TextColor(ch.fgMuted))
	})
}
