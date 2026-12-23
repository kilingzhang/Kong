package bots

import (
	"runtime"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// thisDevice names the device Kong runs on, and says when bots can use its
// apps. No iPhone is as tall as an iPad.
func thisDevice(c *ui.Context, tx locales.Messages) (name, note string) {
	w, h := c.Size()
	switch {
	case runtime.GOOS == "darwin":
		return tx.DeviceThisMac(), tx.DeviceAppsNote()
	case max(w, h) >= 1000:
		return tx.DeviceThisIpad(), tx.DeviceAppsNotePhone()
	}
	return tx.DeviceThisIphone(), tx.DeviceAppsNotePhone()
}

// renderDeviceApps lists this device's own apps that bots can use, and lets
// the user allow them ahead of time. It reports whether one matches the search.
func (ctl *Controller) renderDeviceApps(c *ui.Context, p kit.Palette, tx locales.Messages, matches func(...string) bool) bool {
	have := ctl.host.Bots().DeviceApps()
	var apps []string
	for _, app := range agentproto.DeviceAppNames {
		if have.Access(app) != "" && matches(app, tx.DeviceApp(app), tx.DeviceAppWhy(app)) {
			apps = append(apps, app)
		}
	}
	if len(apps) == 0 {
		return false
	}
	device, note := thisDevice(c, tx)
	appsSection(c, p, "device", device, func() {
		ui.Text(c, note).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted)
		for _, app := range apps {
			ctl.renderDeviceApp(c, p, tx, app, have.Access(app))
		}
	})
	return true
}

func (ctl *Controller) renderDeviceApp(c *ui.Context, p kit.Palette, tx locales.Messages, app, access string) {
	b := ctl.host.Bots()
	name := tx.DeviceApp(app)
	w, _ := c.Size()
	narrow := w < 600
	colors := kit.SidebarSessionStatusColors(c.Theme().Dark)
	ui.Row(c.Key("bots-device-app-"+app)).FillWidth().MinWidth(0).MinHeight(48).Padding(3, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		kit.RenderDeviceAppTile(c, app, 32)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
			if narrow && access == agentproto.DeviceDenied {
				// The button needs the room on a phone.
				renderAppState(c, tx.DeviceDenied(), p.Warning)
				return
			}
			ui.Text(c, tx.DeviceAppWhy(app)).FontSize(kit.FontLabel).LineHeight(1.35).TextColor(p.Muted).MaxLines(2).Ellipsis("…")
		})
		allow := func() {
			ctl.host.TouchHapticSelection(c)
			if err := b.AllowDeviceApp(app); err != nil {
				ctl.apps.err = ctl.host.FormatError(err)
			}
		}
		switch access {
		case agentproto.DeviceAllowed:
			renderAppState(c, tx.DeviceAllowed(), colors.Completed)
		case agentproto.DeviceDenied:
			if !narrow {
				renderAppState(c, tx.DeviceDenied(), p.Warning)
			}
			kit.SettingsButton(c, "bots-device-open-"+app, p, tx.DeviceOpenSettings()).Shrink(0).Description(name).OnClick(allow)
		default:
			kit.SettingsButton(c, "bots-device-allow-"+app, p, tx.DeviceAllow()).Shrink(0).Description(name).Disabled(b.AskingDeviceApp() != "").OnClick(allow)
		}
	})
}
