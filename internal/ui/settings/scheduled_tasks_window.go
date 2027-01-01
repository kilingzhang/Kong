package settings

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// scheduleWindow is a window over the scheduled tasks: a panel in the middle on
// a computer, a sheet from the bottom on a phone.
type scheduleWindow struct {
	key  string
	open *bool
	// opened counts how many times it was opened. Its content is made anew for
	// each.
	opened *int
	// width and height are what the panel takes where there is room. It keeps
	// its height whatever it shows, so that nothing in it jumps.
	width, height float32
	// shut closes the window. While it leaves it open it stays.
	shut func()
}

// windowRoom is what a window has to draw in. On a sheet, height is the most
// that its middle part can take.
type windowRoom struct {
	sheet         bool
	width, height func() float32
}

func (d *schedulePen) window(w scheduleWindow, body func(room windowRoom)) {
	size, shadow := ui.Current().Size(), float32(.26)
	if kit.IsDark() {
		shadow = .54
	}
	kit.Dialog(live.Field(func() *bool { return w.open }), kit.DialogOpts{
		Key: w.key, Width: w.width, Radius: 14, Shadow: kit.DialogShadow(shadow), Shut: w.shut,
	}, func(panel ui.Element, in kit.DialogRoom) {
		room := windowRoom{sheet: in.Sheet, width: func() float32 { return size.Get().Width }, height: func() float32 { return in.Height() + 60 }}
		if !in.Sheet {
			height := func() float32 { return max(240, min(w.height, size.Get().Height-48)) }
			panel.Style(style.Height(height))
			room.width = func() float32 { return min(w.width, size.Get().Width-32) }
			room.height = func() float32 { return height() - 2 } // inside its border
		}
		ui.DynamicOn(live.Of(func() int { return *w.opened }), func(int) { body(room) })
	})
}

// line is a hairline between the parts of a window or a page.
func (d *schedulePen) line(alpha float32) {
	ui.Box().Style(style.Width(style.Fill), style.Height(.5), style.Background(d.p.Text.Alpha(alpha)), style.NoShrink(true))
}

// windowLine is the hairline between the parts of a window.
const windowLine = .10

// caption names what is under it.
func (d *schedulePen) caption(text string) ui.Element {
	return d.text(text, kit.FontLabel, kit.WeightMedium, d.p.Text)
}

// copyButton puts text on the clipboard.
func (d *schedulePen) copyButton(key string, text func() string) ui.Element {
	return kit.PageCopyButton(key, d.p, d.secondary, d.tx.SchedTaskWebhookCopyAction(), d.tx.SchedTaskWebhookCopiedAction(), text)
}
