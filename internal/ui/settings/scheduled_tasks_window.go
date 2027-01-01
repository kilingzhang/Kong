package settings

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// scheduleWindow is a window over the scheduled tasks: a panel in the middle on
// a computer, a sheet from the bottom on a phone.
type scheduleWindow struct {
	key  string
	open *bool
	// width and height are what the panel takes where there is room. It keeps
	// its height whatever it shows, so that nothing in it jumps.
	width, height float32
	// held keeps a finger from pulling the sheet away.
	held bool
	// shut closes the window, and escape is what the key does.
	shut, escape func()
}

// windowRoom is what a window has to draw in. On a sheet, height is the most
// that its middle part can take.
type windowRoom struct {
	sheet         bool
	width, height float32
}

// windowPen is the pen of a window over the list.
func (s *Controller) windowPen(c *ui.Context, p kit.Palette) *schedulePen {
	return s.schedulePen(c, p, scheduleList{}, time.Now())
}

func (d *schedulePen) window(c *ui.Context, w scheduleWindow, body func(room windowRoom)) {
	t, host := c.Theme(), d.s.host
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	kit.DialogBase(c.Key(w.key+"-dialog"), w.open, func(backdrop, panel ui.Element) {
		scrim, shadow, border := kit.AdaptiveDialogScrimAlpha(t.Dark), float32(.26), t.Text.Alpha(.12)
		if t.Dark {
			shadow, border = .54, t.Text.Alpha(.16)
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrim))
		sheet, middle := host.ConfigureAdaptiveDialog(c, backdrop, panel, w.width)
		panel.Column().Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadow)).Gap(0).Clip()
		host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: border, DesktopRadius: 14})
		if host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{
			Key: w.key, Sheet: sheet && !w.held, Open: w.open, OnDismiss: w.shut, BaseAlpha: scrim, BorderColor: border,
		}) {
			return
		}
		winW, winH := c.Size()
		room := windowRoom{sheet: sheet, width: winW, height: middle}
		if !sheet {
			height := max(240, min(w.height, winH-48))
			panel.Height(height)
			room.width, room.height = min(w.width, winW-32), height-2 // inside its border
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, w.escape)
			body(room)
		})
	})
}

// line is a hairline between the parts of a window.
func (d *schedulePen) line(c *ui.Context, key string) {
	ui.Box(c.Key(key)).FillWidth().Height(.5).Background(d.p.Text.Alpha(.10)).Shrink(0)
}

// caption names what is under it.
func (d *schedulePen) caption(c *ui.Context, text string) ui.Element {
	return d.text(c, text, kit.FontLabel, kit.WeightMedium, d.p.Text)
}

// copyShown is how long a copy button says that it did its work.
const copyShown = 2 * time.Second

// copyButton puts text on the clipboard.
func (d *schedulePen) copyButton(c *ui.Context, key, label, text string) ui.Element {
	until := ui.Local(c.Root(), key+"-copied", func() time.Time { return time.Time{} })
	icon, tone := kit.CopyIcon, d.secondary
	if left := until.Sub(time.Now()); left > 0 {
		icon, tone, label = kit.CopiedIcon, d.p.Success, d.tx.SchedTaskWebhookCopiedAction()
		c.After(left)
	}
	services := c.Services()
	return kit.PageIconButton(c, key, d.p, kit.PageIcon{Icon: icon, Size: 26, Tone: tone}, label).OnClick(func() {
		kit.PlayTouchHapticSuccess(c)
		services.WriteClipboard(text)
		*until = time.Now().Add(copyShown)
		c.Invalidate()
	})
}
