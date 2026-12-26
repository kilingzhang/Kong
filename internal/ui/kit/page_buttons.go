package kit

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

// The buttons of the pages that fill the main window, such as the tasks and the
// scheduled tasks.

// TouchReach is the size of something to press, larger for a finger.
func TouchReach(c *ui.Context, size float32) float32 {
	if UsesTouchControls(c) {
		return max(size, 34)
	}
	return size
}

// PageGhostButton is a quiet button with an icon and a word. body draws what is
// in it.
func PageGhostButton(c *ui.Context, key any, p Palette, label string, body func()) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(TouchReach(c, 26)).Padding(0, 8, 0, 7).Radius(7).Gap(5).AlignItems(ui.Center).Shrink(0).
		KeepFocus().FocusRing(false).Label(label)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if TouchHover(c, b) {
		b.Background(p.Hover)
	}
	return b.Children(body)
}

// PageSolidButton is the button of the main action of a place.
func PageSolidButton(c *ui.Context, key any, p Palette, label string, h, font float32, plus bool) ui.Element {
	left := float32(12)
	if plus {
		left = 7
	}
	b := ui.ButtonBase(c.Key(key)).Height(TouchReach(c, h)).Padding(0, 12, 0, left).Radius(8).Gap(3).Center().Shrink(0).KeepFocus().Label(label).
		Background(p.Text)
	if b.Pressed() {
		b.Opacity(.75)
	} else if TouchHover(c, b) {
		b.Opacity(.88)
	}
	ApplyTouchPressScale(c, b, .97, MotionContextDisabled(c))
	return b.Children(func() {
		if plus {
			NewTabIcon.StandardView(c, p.Canvas).Shrink(0)
		}
		ui.Text(c, label).FontSize(font).FontWeight(WeightStrong).TextColor(p.Canvas).SingleLine().Ellipsis("…")
	})
}

// PageIcon is the icon of a small button, and the size of the button. A Glyph of
// 0 draws the icon at its standard size.
type PageIcon struct {
	Icon        IconRef
	Size, Glyph float32
	Tone        ui.Color
}

// PageIconButton is a small button with an icon alone, named by label.
func PageIconButton(c *ui.Context, key any, p Palette, icon PageIcon, label string) ui.Element {
	size, tone := TouchReach(c, icon.Size), icon.Tone
	b := ui.ButtonBase(c.Key(key)).Size(size, size).Radius(7).Center().Shrink(0).Label(label).Tooltip(label).FocusRing(false)
	if b.Pressed() {
		b.Background(p.Pressed)
		tone = p.Text
	} else if TouchHover(c, b) {
		b.Background(p.Hover)
		tone = p.Text
	}
	return b.Children(func() {
		if icon.Glyph == 0 {
			icon.Icon.StandardView(c, tone)
			return
		}
		icon.Icon.DrawView(c, icon.Glyph, tone, sfsymbols.Bold, true)
	})
}
