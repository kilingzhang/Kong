package workflows

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// RenderDialogs draws the dialogs of Workflows over the app.
func (ctl *Controller) RenderDialogs(c *ui.Context, a Args) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	d.confirmDialog(c)
	d.dropDialog(c)
	d.ownDialog(c)
}

// dialog is a window over the page: a panel in the middle on a computer, a
// sheet from the bottom on a phone.
func (d *pen) dialog(c *ui.Context, key string, open *bool, width float32, shut func(), body func(maxH float32)) {
	ui.DialogBase(c.Key(key), open, func(backdrop, panel ui.Element) {
		scrim := kit.AdaptiveDialogScrimAlpha(d.th.Dark)
		backdrop.Background(ui.Hex("#000000").Alpha(scrim))
		sheet, maxH := d.ctl.host.ConfigureAdaptiveDialog(c, backdrop, panel, width)
		panel.Column().Background(d.surf.PopoverBg).Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, .30)).Clip()
		d.ctl.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: d.surf.PopoverBorder, DesktopRadius: 14})
		if d.ctl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: key, Sheet: sheet, Open: open, OnDismiss: shut, BaseAlpha: scrim, BorderColor: d.surf.PopoverBorder,
		}) {
			return
		}
		if !sheet {
			_, winH := c.Size()
			maxH = max(220, winH-160)
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, shut)
			body(maxH)
		})
	})
}

// field is a line of a form: its name at the left, what it is at the right.
func (d *pen) field(c *ui.Context, key, label string, body func()) {
	ui.Row(c.Key(key)).FillWidth().MinHeight(30).Gap(12).AlignItems(ui.Center).Children(func() {
		d.line(c, label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary).Width(92).Shrink(0)
		ui.Row(c.Key("value")).Grow(1).Basis(0).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(body)
	})
}

// choice is a button that shows what is picked and opens what it can be.
func (d *pen) choice(c *ui.Context, key, title, word string, items func() []kit.ActionSheetItem) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(kit.TouchReach(c, 28)).MaxWidth(320).Padding(0, 7, 0, 10).Radius(8).Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).
		KeepFocus().Label(title).Background(d.p.Text.Alpha(.06))
	if kit.TouchHover(c, b) {
		b.Background(d.p.Text.Alpha(.09))
	}
	b.Children(func() {
		d.line(c, word, kit.FontLabel, kit.WeightMedium, d.p.Text).Shrink(1).MinWidth(0)
		pickIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	})
	d.ctl.host.AttachMenu(c, d.p, b, "flows-"+key, title, items)
	return b
}

// confirmDialog asks before a run that is over is removed.
func (d *pen) confirmDialog(c *ui.Context) {
	ctl := d.ctl
	open := ctl.asked != ""
	shut := func() { ctl.asked = "" }
	d.dialog(c, "flows-remove", &open, 400, shut, func(float32) {
		e, ok := ctl.flows().Get(ctl.asked)
		if !ok {
			shut()
			return
		}
		ui.Column(c.Key("col")).FillWidth().Padding(18, 18, 14, 18).Gap(8).Children(func() {
			d.text(c, d.tx.FlowRemoveTitle(d.runName(e)), kit.FontHeading, kit.WeightStrong, d.p.Text).LineHeight(1.35)
			d.text(c, d.tx.FlowRemoveText(), kit.FontBody, kit.WeightRegular, d.tones.Secondary).LineHeight(1.5)
			ui.Row(c.Key("foot")).FillWidth().Margin(8, 0, 0, 0).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				kit.PageGhostButton(c, "cancel", d.p, d.tx.FlowCancel(), func() {
					d.line(c, d.tx.FlowCancel(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
				}).OnClick(shut)
				id := e.ID
				kit.PageSolidButton(c, "remove", d.p, d.tx.FlowRemove(), 28, kit.FontLabel, false).OnClick(func() {
					shut()
					ctl.flows().Remove(id, func(err error) {
						if err != nil {
							ctl.host.QueueToast("error", d.tx.FlowActFailed(), ctl.host.FormatError(err))
						}
					})
				})
			})
		})
	})
	if !open {
		ctl.asked = ""
	}
}

// dropDialog asks before a Workflow of the user's own is taken away.
func (d *pen) dropDialog(c *ui.Context) {
	ctl := d.ctl
	open := ctl.dropping != (shown{})
	shut := func() { ctl.dropping = shown{} }
	d.dialog(c, "flows-drop", &open, 400, shut, func(float32) {
		t, ok := ctl.flows().Template(ctl.dropping.server, ctl.dropping.template)
		if !ok {
			shut()
			return
		}
		ui.Column(c.Key("col")).FillWidth().Padding(18, 18, 14, 18).Gap(8).Children(func() {
			// Taking away what the user made of one of Kong's brings Kong's back.
			title, text, do := d.tx.FlowDeleteTitle(say(d.tx, t.Name)), d.tx.FlowDeleteText(), d.tx.FlowEditDelete()
			if ctl.ofKongs(t) {
				title, text, do = d.tx.FlowRestoreTitle(say(d.tx, t.Name)), d.tx.FlowRestoreText(), d.tx.FlowRestoreDo()
			}
			d.text(c, title, kit.FontHeading, kit.WeightStrong, d.p.Text).LineHeight(1.35)
			d.text(c, text, kit.FontBody, kit.WeightRegular, d.tones.Secondary).LineHeight(1.5)
			ui.Row(c.Key("foot")).FillWidth().Margin(8, 0, 0, 0).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				kit.PageGhostButton(c, "cancel", d.p, d.tx.FlowCancel(), func() {
					d.line(c, d.tx.FlowCancel(), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
				}).OnClick(shut)
				at := ctl.dropping
				kit.PageSolidButton(c, "drop", d.p, do, 28, kit.FontLabel, false).OnClick(func() {
					shut()
					ctl.dropWorkflow(d.tx, at)
				})
			})
		})
	})
	if !open {
		ctl.dropping = shown{}
	}
}
