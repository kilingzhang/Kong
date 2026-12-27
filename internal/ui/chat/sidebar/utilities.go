package sidebar

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// utility is a button at the bottom of the column on the window's left edge.
type utility struct {
	key, label string
	icon       kit.IconRef
	// open says that what the button shows is open.
	open  bool
	click func()
}

// RenderUtilities draws the buttons at the bottom of the column on the left
// edge, which are the same on every side of the app: an update when there is
// one, the appearance, Open folder, feedback, the devices, usage, and settings.
func (s *Controller) RenderUtilities(c *ui.Context, t *ui.Theme, p kit.Palette) {
	tx := s.h.Tx(c)
	size := kit.SideColumnTile(c, s.h.Viewport())
	const radius = float32(8)
	disableMotion := kit.MotionDisabled(s.h.Motion(), c)
	tone := func(active bool) ui.Color { return kit.SidebarChromeIconTone(s.h.Material(), t, p, active) }
	dot := func(key string, col ui.Color) ui.Element {
		return ui.Box(c.Key(key)).Absolute().Right(5).Size(6, 6).Radius(3).Background(col).IgnoreInput(true)
	}
	button := func(u utility, more func()) ui.Element {
		btn := ui.ButtonBase(c.Key(u.key)).Size(size, size).Shrink(0).Radius(radius).Center().Label(u.label)
		kit.TooltipBeside(c, btn, u.label)
		if btn.Pressed() || u.open {
			btn.Background(p.Pressed)
		} else if kit.TouchHover(c, btn) {
			btn.Background(p.Hover)
		}
		kit.ApplyTouchPressScale(c, btn, 0.92, disableMotion)
		btn.Children(func() {
			u.icon.StandardView(c, tone(kit.TouchHover(c, btn) || btn.Pressed() || u.open))
			if more != nil {
				more()
			}
		})
		kit.BindTouchClick(c, btn, func() {
			s.h.TouchHapticSelection(c)
			u.click()
		})
		return btn
	}

	ui.Column(c.Key("sidebar-utilities")).AlignItems(ui.Center).Gap(2).Shrink(0).Children(func() {
		if s.h.IsDesktopPlatform() {
			s.h.DrainCreationMain()
			s.h.RenderSidebarUpdateButton(c, t, p, tx)
		}

		appearance := kit.AgentMoonIcon
		if t.Dark {
			appearance = kit.AgentSunIcon
		}
		button(utility{key: "sidebar-theme-toggle", label: tx.SidebarToggleAppearance(), icon: appearance, click: func() {
			scheme := 2
			if t.Dark {
				scheme = 1
			}
			s.h.SetPreferencesScheme(scheme)
			s.h.PreferencesChanged()
		}}, nil)

		s.renderSidebarOpenFolderButton(c, p, tx, size, radius, disableMotion, tone)

		feedbackOpen, crashed := s.h.FeedbackState()
		feedback := tx.SidebarSendFeedback()
		if crashed {
			feedback = tx.FeedbackSidebarCrashTooltip()
		}
		button(utility{key: "sidebar-feedback-btn", label: feedback, icon: kit.FeedbackIcon, open: feedbackOpen, click: func() {
			s.h.SetCompactSidebarOpen(false)
			s.h.OpenFeedbackDialog(crashed)
		}}, func() {
			if crashed {
				dot("sidebar-feedback-crash-dot", p.Warning).Top(5)
			}
		})

		if link := s.h.ConnectionsMonitorIndicator(); link.Visible {
			// The status button opens a compact list of the user's devices
			// (docs/specs/devices.md 3.7).
			open := ui.Local(c.Root(), "sidebar-devices-popover-open", func() bool { return false })
			btn := button(utility{key: "sidebar-connections-btn", label: tx.SidebarOpenConnections(), icon: kit.NetworkLinksIcon, open: *open, click: func() {
				*open = !*open
			}}, func() {
				switch {
				case link.AnyRelay:
					dot("sidebar-connections-dot", p.Warning).Bottom(5)
				case link.AnyOnline:
					dot("sidebar-connections-dot", p.Success).Bottom(5)
				}
			})
			s.h.RenderDevicesStatusPopover(c, p, btn, open)
		}

		button(utility{key: "sidebar-usage-btn", label: tx.SidebarOpenUsage(), icon: kit.UsageIcon, open: s.h.UsageOpen(), click: s.h.OpenUsageModal}, nil)
		button(utility{key: "sidebar-settings-btn", label: tx.SidebarOpenSettings(), icon: kit.SettingsIcon, click: func() {
			s.h.SetCompactSidebarOpen(false)
			s.h.OpenSettings()
		}}, nil)
	})
}
