package kit

import (
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The buttons of the pages that fill the main window, such as the tasks and the
// scheduled tasks.

// TouchReach is the size of something to press, larger for a finger.
func TouchReach(size float32) float32 {
	if UsesTouchControls() {
		return max(size, 34)
	}
	return size
}

// PageGhostButton is a quiet button with an icon and a word. body draws what is
// in it.
func PageGhostButton(key any, p Palette, label string, body func()) ui.Element {
	b := ui.ButtonBase().Key(key).Style(s.Height(TouchReach(26)), s.Padding(0, 8, 0, 7), s.Radius(7), s.Gap(5), s.Align(s.Center), s.NoShrink(true)).
		KeepFocus().FocusRing(false).Label(label)
	b.Style(Hovered(s.Background(p.Hover)))
	b.Style(s.Pressed(s.Background(p.Pressed)))
	return b.Children(body)
}

// PageSolidButton is the button of the main action of a place.
func PageSolidButton(key any, p Palette, label string, h, font float32, plus bool) ui.Element {
	left := float32(12)
	if plus {
		left = 7
	}
	b := ui.ButtonBase().Key(key).Style(s.Height(TouchReach(h)), s.Padding(0, 12, 0, left), s.Radius(8), s.Gap(3), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Text)).KeepFocus().Label(label)

	b.Style(Hovered(s.Opacity(.88)))
	b.Style(s.Pressed(s.Opacity(.75)))
	ApplyTouchPressScale(b, .97, MotionContextDisabled())
	return b.Children(func() {
		if plus {
			NewTabIcon.StandardView(p.Canvas).Style(s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(font), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(p.Canvas), s.SingleLine(true), s.Ellipsis("…"))
	})
}

// PageIcon is the icon of a small button, and the size of the button. A Glyph of
// 0 draws the icon at its standard size.
type PageIcon struct {
	Icon        IconRef
	Size, Glyph float32
	Tone        s.Color
}

// PageIconButton is a small button with an icon alone, named by label.
func PageIconButton(key any, p Palette, icon PageIcon, label string) ui.Element {
	return pageIconButton(key, p, icon, label).Children(func() {
		if icon.Glyph == 0 {
			icon.Icon.StandardView(s.Color{})
			return
		}
		icon.Icon.DrawView(icon.Glyph, s.Color{}, sfsymbols.Bold, true)
	})
}

func pageIconButton[V ui.StringValue](key any, p Palette, icon PageIcon, label V) ui.Element {
	size := TouchReach(icon.Size)
	b := ui.ButtonBase().Key(key).Style(s.Width(size), s.Height(size), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(label).Tooltip(label).FocusRing(false)
	return b.Style(s.TextColor(icon.Tone), Hovered(s.Background(p.Hover), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text)))
}

// copyShown is how long a copy button says that it did its work.
const copyShown = 1800 * time.Millisecond

// CopySays is for a button that copies: copy puts text on the clipboard, and
// copied holds for a moment after it, for the button to say so.
func CopySays() (copied func() bool, copy func(text string)) {
	c := ui.Current()
	copied, say := SaysBriefly(copyShown)
	return copied, func(text string) {
		PlayTouchHapticSuccess()
		c.WriteClipboard(text)
		say()
	}
}

// SaysBriefly is for a button that says that it did its work: did holds for d
// after say.
func SaysBriefly(d time.Duration) (did func() bool, say func()) {
	c := ui.Current()
	says, forget := ui.NewSignal(false), func() {}
	ui.OnCleanup(func() { forget() })
	return says.Get, func() {
		forget()
		says.Set(true)
		forget = c.After(d, func() { says.Set(false) })
	}
}

// PageCopyButton is a PageIconButton that puts text on the clipboard. It says
// done for a moment then.
func PageCopyButton(key any, p Palette, tone s.Color, label, done string, text func() string) ui.Element {
	copied, copy := CopySays()
	name := func() string {
		if copied() {
			return done
		}
		return label
	}
	return pageIconButton(key, p, PageIcon{Size: 26, Tone: tone}, name).Children(func() {
		ui.Show(copied, func() { CopiedIcon.StandardView(p.Success) }, func() { CopyIcon.StandardView(s.Color{}) })
	}).OnClick(func() { copy(text()) })
}
