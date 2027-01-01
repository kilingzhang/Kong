package bots

import (
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// thisDevice names the device Kong runs on, and says when bots can use its
// apps. No iPhone is as tall as an iPad.
func thisDevice(tx locales.Messages) (name, note string) {
	size := ui.Current().Size().Peek()
	switch {
	case runtime.GOOS == "darwin":
		return tx.DeviceThisMac(), tx.DeviceAppsNote()
	case max(size.Width, size.Height) >= 1000:
		return tx.DeviceThisIpad(), tx.DeviceAppsNotePhone()
	}
	return tx.DeviceThisIphone(), tx.DeviceAppsNotePhone()
}

// deviceApp is one of this device's own apps, and whether bots may use it.
type deviceApp struct{ name, access string }

// deviceApps are the ones bots can use that match the search.
func (ctl *Controller) deviceApps(tx locales.Messages, matches func(...string) bool) []deviceApp {
	have := ctl.host.Bots().DeviceApps()
	var apps []deviceApp
	for _, app := range agentproto.DeviceAppNames {
		if access := have.Access(app); access != "" && matches(app, tx.DeviceApp(app), tx.DeviceAppWhy(app)) {
			apps = append(apps, deviceApp{app, access})
		}
	}
	return apps
}

// renderDeviceApps lists this device's own apps, and lets the user allow them
// ahead of time.
func (v *appsView) renderDeviceApps(apps func() []deviceApp) {
	live.Show(func() bool { return len(apps()) > 0 }, func() {
		device, note := thisDevice(v.tx)
		appsSection(v.p, "device", device, func() {
			ui.Text(note).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(v.p.Muted))
			live.Each(apps, func(a deviceApp) string { return a.name }, func(_ string, app func() deviceApp) {
				live.From(app, v.renderDeviceApp)
			})
		})
	})
}

func (v *appsView) renderDeviceApp(app deviceApp) {
	ctl, p, tx, b, c := v.ctl, v.p, v.tx, v.ctl.host.Bots(), ui.Current()
	name := tx.DeviceApp(app.name)
	narrow := func() bool { return c.Size().Get().Width < 600 }
	denied := app.access == agentproto.DeviceDenied
	ui.Row().Key("bots-device-app-"+app.name).Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(48), s.Padding(3, 0), s.Gap(10), s.Align(s.Center)).Children(func() {
		kit.RenderDeviceAppTile(app.name, 32)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
			// The button needs the room on a phone.
			ui.Show(func() bool { return denied && narrow() }, func() { renderAppState(tx.DeviceDenied(), p.Warning) }, func() {
				ui.Text(tx.DeviceAppWhy(app.name)).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.35), s.TextColor(p.Muted), s.MaxLines(2), s.Ellipsis("…"))
			})
		})
		allow := func() {
			if err := b.AllowDeviceApp(app.name); err != nil {
				ctl.apps.err = ctl.host.FormatError(err)
			}
		}
		switch {
		case app.access == agentproto.DeviceAllowed:
			renderAppState(tx.DeviceAllowed(), kit.SidebarSessionStatusColors(kit.IsDark()).Completed)
		case denied:
			ui.Show(func() bool { return !narrow() }, func() { renderAppState(tx.DeviceDenied(), p.Warning) })
			press(kit.SettingsButton("bots-device-open-"+app.name, p, tx.DeviceOpenSettings()).Description(name).Style(s.NoShrink(true)), allow)
		default:
			press(kit.SettingsButton("bots-device-allow-"+app.name, p, tx.DeviceAllow()).Description(name).Style(s.NoShrink(true)).
				Disabled(live.Of(func() bool { return b.AskingDeviceApp() != "" })), allow)
		}
	})
}
