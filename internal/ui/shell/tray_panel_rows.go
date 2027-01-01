package shell

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/ui/textmarks"
	"kong/locales"
)

const (
	trayServerKey   = "tray-panel-server"
	trayVersionsKey = "tray-panel-versions"
)

// trayPanelItems are what can be chosen in the panel, from top to bottom.
func (ctl *Controller) trayPanelItems(tx locales.Messages) []trayItem {
	words := func(label func() string, shortcut string) func(trayRow) {
		return func(row trayRow) { trayWords(row, label, shortcut, row.ink) }
	}
	screensaver := func() string {
		if ctl.Screensaver.Open {
			return tx.TrayExitScreensaver()
		}
		return tx.MenuScreensaver()
	}
	update := func() string {
		if ctl.Updater.Phase == UpdatePhaseReady {
			return tx.MenuRestartToUpdate()
		}
		return tx.MenuCheckUpdates()
	}
	return []trayItem{
		{
			key: trayServerKey, label: live.Just(tx.ServerTitle()), height: trayHeroRowHeight, ends: true,
			do:   ctl.trayDevices,
			draw: func(row trayRow) { ctl.trayServerRow(row, tx) },
		},
		{key: trayVersionsKey, label: live.Just(tx.ServerCopyVersions()), do: func() {
			ctl.trayCopy(trayVersionsKey, ctl.VersionClipboardText(tx.ServerNotStarted()))
		}},
		{
			key: "tray-panel-open", label: live.Just(tx.TrayOpenKong()), height: trayActionRowHeight,
			do: func() {
				ctl.CloseTrayPanel()
				ctl.host.OpenMainWindow()
			},
			draw: words(live.Just(tx.TrayOpenKong()), ""),
		},
		{
			key: "tray-panel-screensaver", label: screensaver, height: trayActionRowHeight, ends: true,
			do: ctl.trayScreensaver, draw: words(screensaver, ctl.host.ShortcutDisplayFor("client.screensaver")),
		},
		{
			key: "tray-panel-updates", label: update, height: trayActionRowHeight,
			do: func() {
				ctl.CloseTrayPanel()
				ctl.TriggerTrayUpdateAction()
			},
			draw: words(update, ctl.host.ShortcutDisplayFor("client.update.check")),
		},
		{
			key: "tray-panel-settings", label: live.Just(tx.SettingsEllipsis()), height: trayActionRowHeight, ends: true,
			do: ctl.traySettings, draw: words(live.Just(tx.SettingsEllipsis()), "⌘,"),
		},
		{
			key: "tray-panel-quit", label: live.Just(tx.TrayQuitKong()), height: trayActionRowHeight,
			do: ctl.trayQuit, draw: words(live.Just(tx.TrayQuitKong()), "⌘Q"),
		},
	}
}

func (ctl *Controller) trayDevices() {
	ctl.CloseTrayPanel()
	ctl.host.ShowDevicesSettings()
}

func (ctl *Controller) trayScreensaver() {
	ctl.CloseTrayPanel()
	ctl.ToggleScreensaver()
}

func (ctl *Controller) traySettings() {
	ctl.CloseTrayPanel()
	ctl.host.OpenSettingsFromTray()
}

func (ctl *Controller) trayQuit() {
	ctl.CloseTrayPanel()
	ctl.host.QuitFromTray()
}

// trayServerRow is the server and how it is, the row that opens its menu.
func (ctl *Controller) trayServerRow(row trayRow, tx locales.Messages) {
	still, over := kit.MotionContextDisabled(), kit.Over(row.el)
	now := live.Every(time.Second, nil)
	points := kit.Moving(func() float32 { return kit.MapBoolFloat(over() || ctl.TrayPanel.SubOpen, 1.5, 0) }, kit.MotionMicroAnim(kit.MotionContextMode()), still)
	row.el.Style(s.Gap(10))
	ui.Image(live.Of(ctl.CurrentAppIconBadge)).Style(s.Width(32), s.Height(32))
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
		ui.Text(tx.ServerTitle()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.SingleLine(true), s.TextColor(row.ink))
		ui.Row().Style(s.Gap(5)).Children(func() {
			ctl.trayStatusDot(row)
			ui.Text(live.Of(func() string { return trayServerStatus(ctl.host.TrayServerSnapshot(), tx, now()) })).
				Style(s.FontSize(kit.FontCaption), s.SingleLine(true), s.TextColor(row.faint))
		})
	})
	ui.Box().Style(s.X(points.Get), s.Align(s.Center), s.Justify(s.Center)).Children(func() { kit.ForwardIcon.StandardView(row.faint) })
}

// trayStatusDot is the light beside the server's name, bright enough to be seen
// on the mark as well.
func (ctl *Controller) trayStatusDot(row trayRow) {
	still := kit.MotionContextDisabled()
	on, much, plain := s.Hex("#ffffff"), float32(0.30), float32(0.72)
	if textmarks.ContrastRatio(on, row.mark.bg) < 2.6 {
		on, much, plain = s.Hex("#000000"), 0.25, 0.58
	}
	type light struct {
		color, halo s.Color
		busy        bool
	}
	ui.Box().Style(s.Width(10), s.Height(10), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.DynamicOn(live.Of(func() light {
			snap, chosen := ctl.host.TrayServerSnapshot(), row.chosen()
			color, marked := row.p.Muted, row.p.Text.Alpha(plain)
			switch {
			case snap.Transition != "":
				color = row.p.Warning
				marked = color.Mix(on, much)
			case snap.Connected:
				color = row.p.Success
				marked = color.Mix(on, much)
			}
			color = color.Mix(marked, chosen)
			return light{color, color.Alpha(0.22 + 0.08*chosen), snap.Transition != ""}
		}), func(l light) { kit.RenderPixelStateDot(8, l.color, l.halo, l.busy, still) })
	})
}

// trayServerStatus says how the server is: for how long it runs, or why it does
// not.
func trayServerStatus(snap TrayServerSnapshot, tx locales.Messages, now time.Time) string {
	switch {
	case snap.Transition == "stopping":
		return tx.ServerStopping()
	case snap.Transition != "":
		return tx.SidebarConnecting()
	case snap.Connected:
		if !snap.StartedAt.IsZero() && now.After(snap.StartedAt) {
			return tx.ServerRunning() + " · " + kit.FormatUptimeAt(snap.StartedAt, now)
		}
		return tx.ServerRunning()
	case snap.LastError != "":
		first, _, _ := strings.Cut(strings.TrimSpace(pathfmt.ShortenHomeInText(snap.LastError)), "\n")
		return strings.TrimSpace(first)
	}
	return tx.ServerStopped()
}

// renderTrayVersions shows the versions of the app and the server, and the
// button that copies them.
func (ctl *Controller) renderTrayVersions(p kit.Palette, tx locales.Messages, it trayItem) {
	line := func(name string, version func() string) {
		ui.Row().Style(s.Gap(6)).Children(func() {
			ui.Text(name).Style(s.Width(70), s.NoShrink(true), s.SingleLine(true), s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
			ui.Text(version).Style(s.FontSize(kit.FontCaption), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.TextColor(p.Text))
		})
	}
	ui.Row().Style(s.Height(trayVersionRowHeight), s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 9), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			line("Kong", live.Just(ctl.AppVersion()))
			line("Kong Server", live.Of(func() string {
				if v := ctl.host.TrayServerSnapshot().Version; v != "" {
					return v
				}
				return tx.ServerNotStarted()
			}))
		})
		ctl.trayCopyButton(p, tx, it)
	})
}

func (ctl *Controller) trayCopyButton(p kit.Palette, tx locales.Messages, it trayItem) {
	tp, mark, still := &ctl.TrayPanel, trayMarkColors(kit.IsDark(), p), kit.MotionContextDisabled()
	hover := p.Text.Alpha(0.08)
	if kit.IsDark() {
		hover = s.RGBA(255, 255, 255, 0.11)
	}
	copied := live.Of(func() bool { return tp.copied == it.key })
	chosen := live.Of(func() bool { return !tp.SubOpen && tp.Keyboard && tp.Selected == 1 })
	btn := ui.ButtonBase().Key(it.key).Label(live.Of(it.label)).Tooltip(live.Of(it.label)).OnClick(it.do)
	over := kit.Over(btn)
	btn.Style(s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Dynamic(func() s.Attr {
		if copied() {
			return s.Of(s.Height(22), s.Padding(0, 8), s.Radius(11), s.Gap(4), s.Background(p.Success.Alpha(0.12)))
		}
		look := s.Of(s.Width(26), s.Height(26), s.Radius(trayRowRadius))
		switch {
		case chosen():
			look = s.Of(look, s.Background(mark.bg))
		case over():
			look = s.Of(look, s.Background(hover))
		}
		return look
	}))
	if !still {
		btn.Style(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: kit.MotionEaseOut}, Size: true, Colors: true, Radius: true}))
	}
	kit.ApplyInteractivePressScale(btn, 0.94, 0.94, still)
	btn.Children(func() {
		kit.SwappingIcon(copied, func() {
			kit.CopyIcon.StandardView(func() s.Color {
				switch {
				case chosen():
					return mark.fg
				case over():
					return p.Text
				}
				return p.Muted
			})
		}, func() { kit.CopiedIcon.StandardView(p.Success) })
		ui.Show(copied, func() {
			ui.Text(tx.ServerCopied()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.SingleLine(true), s.TextColor(p.Success))
		})
	})
}
