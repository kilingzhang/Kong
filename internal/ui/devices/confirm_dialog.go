package devices

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (d *Controller) RenderConfirmation(p kit.Palette) {
	t := kit.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	cm := &d.ConfirmModal
	cancel := func() { cm.ConfirmOpen = false; cm.ConfirmAction = nil }
	scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
	shadowAlpha := float32(.24)
	borderAlpha := float32(.12)
	if t.Dark {
		shadowAlpha = .52
		borderAlpha = .16
	}
	kit.Dialog(live.Field(func() *bool { return &cm.ConfirmOpen }), kit.DialogOpts{
		Key:   "server-confirmation",
		Width: 348, Radius: 10, Top: 18, Side: 18, Bottom: 18, Gap: 16,
		Ground: popupColor, Edge: s.Palette.Text.Alpha(borderAlpha), Shade: scrimAlpha, Shadow: kit.DialogShadow(shadowAlpha),
		Shut: cancel,
	}, func(_ ui.Element, _ kit.DialogRoom) {
		btnH := kit.WorkspaceControlSize(30)
		ui.Shortcut(0, ui.KeyEscape, cancel)
		ui.Shortcut(0, ui.KeyEnter, cancel)
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text(live.Of(func() string { return cm.ConfirmTitle })).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
			ui.Text(live.Of(func() string { return cm.ConfirmDetail })).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
		})
		ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			live.View(func() {
				kit.SettingsButton("server-confirm-cancel", p, live.Read(func() string { return locales.Catalog.Format(d.host.EffectiveLocale(), "serverCancel", nil) })).
					Ref(&cm.ConfirmCancel).Style(s.Grow(1), s.MinHeight(btnH)).OnClick(cancel).OnShortcut(0, ui.KeyEnter, cancel)
				kit.SettingsDangerButton("server-confirm-apply", p, live.Read(func() string { return cm.ConfirmLabel })).
					Style(s.Grow(1), s.MinHeight(btnH)).OnClick(func() {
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
