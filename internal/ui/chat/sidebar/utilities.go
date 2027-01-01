package sidebar

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// utility is a button at the bottom of the column on the window's left edge.
type utility struct {
	label string
	icon  kit.IconRef
	// open says that what the button shows is open, nil for one that shows
	// nothing.
	open  func() bool
	click func()
	// more draws over the icon.
	more func()
}

// RenderUtilities draws the buttons at the bottom of the column on the left
// edge, which are the same on every side of the app: an update when there is
// one, the appearance, Open folder, feedback, the devices, usage, and settings.
func (ctl *Controller) RenderUtilities(p kit.Palette) {
	d := ctl.pen(p)
	h, tx := ctl.h, d.tx
	live.From(func() float32 { return kit.SideColumnTile(h.Viewport()) }, func(size float32) {
		ui.Column().Style(middle, s.Gap(2), stays).Children(func() {
			if h.IsDesktopPlatform() {
				h.RenderSidebarUpdateButton(p)
			}
			icon, scheme := kit.AgentMoonIcon, 2
			if d.t.Dark {
				icon, scheme = kit.AgentSunIcon, 1
			}
			d.utility(size, utility{label: tx.SidebarToggleAppearance(), icon: icon, click: func() {
				h.SetPreferencesScheme(scheme)
				h.PreferencesChanged()
			}})
			if h.IsDesktopPlatform() && !kit.HasTouchPointer() {
				d.openFolder(size)
			}
			live.From(func() bool { _, crashed := h.FeedbackState(); return crashed }, func(crashed bool) {
				u := utility{label: tx.SidebarSendFeedback(), icon: kit.FeedbackIcon, open: func() bool { open, _ := h.FeedbackState(); return open }, click: func() {
					h.SetCompactSidebarOpen(false)
					h.OpenFeedbackDialog(crashed)
				}}
				if crashed {
					u.label = tx.FeedbackSidebarCrashTooltip()
					u.more = func() { cornerDot(p.Warning).Style(s.Top(5)) }
				}
				d.utility(size, u)
			})
			live.Show(func() bool { return h.ConnectionsMonitorIndicator().Visible }, func() { d.connections(size) })
			d.utility(size, utility{label: tx.SidebarOpenUsage(), icon: kit.UsageIcon, open: h.UsageOpen, click: h.OpenUsageModal})
			d.utility(size, utility{label: tx.SidebarOpenSettings(), icon: kit.SettingsIcon, click: func() {
				h.SetCompactSidebarOpen(false)
				h.OpenSettings()
			}})
		})
	})
}

func (d *pen) utility(size float32, u utility) ui.Element {
	live.Else(&u.open, false)
	open := live.Of(u.open)
	btn := ui.ButtonBase().Label(u.label).Style(s.Width(size), s.Height(size), stays, s.Radius(8), centre)
	kit.TooltipBeside(btn, u.label)
	material := d.ctl.h.Material()
	d.lit(btn, kit.SidebarChromeIconTone(material, d.t, d.p, false), d.p.Hover)
	btn.Style(kit.Holds(open, s.Background(d.p.Pressed), s.TextColor(kit.SidebarChromeIconTone(material, d.t, d.p, true))))
	kit.ApplyTouchPressScale(btn, .92, d.still)
	btn.Children(func() {
		u.icon.StandardView(s.Color{})
		if u.more != nil {
			u.more()
		}
	})
	kit.BindTouchClick(btn, tapped(u.click))
	return btn
}

func cornerDot[C s.ColorValue](col C) ui.Element {
	return kit.RenderStatusDot(6, col).Style(s.Position(s.Absolute), s.Right(5)).IgnoreInput(true)
}

// connections opens a compact list of the user's devices (docs/specs/devices.md
// 3.7), and tells how they are linked.
func (d *pen) connections(size float32) {
	h, open := d.ctl.h, kit.KeptOpen("sidebar-connections")
	btn := d.utility(size, utility{label: d.tx.SidebarOpenConnections(), icon: kit.NetworkLinksIcon, open: open.Get, click: func() { open.Set(!open.Peek()) }, more: func() {
		live.Show(func() bool { link := h.ConnectionsMonitorIndicator(); return link.AnyRelay || link.AnyOnline }, func() {
			cornerDot(live.Of(func() s.Color {
				if h.ConnectionsMonitorIndicator().AnyRelay {
					return d.p.Warning
				}
				return d.p.Success
			})).Style(s.Bottom(5))
		})
	}})
	h.RenderDevicesStatusPopover(d.p, btn, open)
}

// openFolder opens a folder without a chat, on this computer or from its menu on
// another one.
func (d *pen) openFolder(size float32) {
	ctl, h, tx := d.ctl, d.ctl.h, d.tx
	btn := d.utility(size, utility{label: tx.WorkbenchOpenFolderTooltip(), icon: kit.AgentFolderIcon, click: func() {
		h.SetCompactSidebarOpen(false)
		ctl.search.ProjectFilterOpen = false
		h.OpenFolderForWorkbench(kit.LocalServerID)
	}}).Label(tx.WorkbenchOpenFolder()).Description(tx.WorkbenchOpenFolderTooltip())
	live.Show(func() bool { return len(h.ConnectedRemoteHostsForWorkbench()) > 0 }, func() {
		h.AttachAdaptiveContextMenuLazy(d.p, btn, "sidebar-open-folder-menu", tx.WorkbenchOpenFolder(), func() []kit.ActionSheetItem {
			items := []kit.ActionSheetItem{{Label: tx.WorkbenchOpenFolder(), Icon: &kit.AgentFolderIcon, Run: func() { h.OpenFolderForWorkbench(kit.LocalServerID) }}}
			for _, host := range h.ConnectedRemoteHostsForWorkbench() {
				items = append(items, kit.ActionSheetItem{
					Label: host.Label + " — " + tx.WorkbenchOpenFolder(), Icon: &kit.AgentFolderIcon, Run: func() { h.OpenFolderForWorkbench(host.ServerID) },
				}, kit.ActionSheetItem{
					Label: host.Label + " — " + tx.WorkbenchOpenHere(), Icon: &kit.WSRemoteDesktopIcon, Run: func() { h.OpenHostWorkbench(host.ServerID, "") },
				})
			}
			return items
		})
	})
}
