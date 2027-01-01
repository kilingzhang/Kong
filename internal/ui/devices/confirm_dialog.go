package devices

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// OpenConfirmModal opens the destructive action confirmation modal without switching windows.
func (d *Controller) OpenConfirmModal(title, detail, confirm string, action func()) {
	d.ConfirmModal.ConfirmTitle = title
	d.ConfirmModal.ConfirmDetail = detail
	d.ConfirmModal.ConfirmLabel = confirm
	d.ConfirmModal.ConfirmAction = action
	d.ConfirmModal.ConfirmOpen = true
	d.host.InvalidateAllWindows()
}

// ConfirmServerAction switches to Devices settings and opens the confirmation modal.
func (d *Controller) ConfirmServerAction(title, detail, confirm string, action func()) {
	d.host.ShowDevicesSettings()
	d.OpenConfirmModal(title, detail, confirm, action)
}

// RenderConfirmation renders the destructive action confirmation modal when open.
func (d *Controller) RenderConfirmation(c *ui.Context, p kit.Palette) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	cm := &d.ConfirmModal
	cancel := func() { cm.ConfirmOpen = false; cm.ConfirmAction = nil }
	kit.DialogBase(c.Key("server-confirmation"), &cm.ConfirmOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 348)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "server-confirmation", Sheet: sheet, Open: &cm.ConfirmOpen, OnDismiss: cancel, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := d.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			c.OnShortcut(0, ui.KeyEnter, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, cm.ConfirmTitle).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, cm.ConfirmDetail).FontSize(kit.FontBody).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "server-confirm-cancel", p, locales.Catalog.Format(d.host.EffectiveLocale(c), "serverCancel", nil)).
					Bind(&cm.ConfirmCancel).Grow(1).MinHeight(btnH).OnClick(cancel).OnShortcut(0, ui.KeyEnter, cancel)
				kit.SettingsDangerButton(c, "server-confirm-apply", p, cm.ConfirmLabel).
					Grow(1).MinHeight(btnH).OnClick(func() {
					action := cm.ConfirmAction
					cancel()
					if action != nil {
						action()
					}
				})
			})
		})
	})
}
