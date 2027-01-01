package chat

import (
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	sidebarui "kong/internal/ui/chat/sidebar"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// whereChip is the one place a chat says where it works
// (docs/specs/devices.md 3.8): {device} › {project} under the message box, the
// device left out when it is this one, and "· on {device}" when another device
// runs the agent. A new chat's chip opens the project picker and, from it, Run
// on Another Device. An existing chat's chip shows its device on hover.
type whereChip struct {
	composer
	Proj agentproto.Project
	// server is the computer with the project.
	server string
	label  func() string
}

// where is the chip of the chat as it is now.
func (b composer) where() {
	type place struct {
		Proj agentproto.Project
		New  bool
	}
	live.From(func() place { return place{b.now.Proj, b.sid() == ""} }, func(at place) {
		d := whereChip{composer: b, Proj: at.Proj}
		if at.Proj.ID == "" {
			d.folder()
			return
		}
		d.server, _ = kit.SplitServerEntityID(at.Proj.ID)
		d.label = live.Of(func() string {
			return whereChipText(d.whereDeviceName(d.Tx, d.P, d.server, d.Proj), kit.ProjectDisplayName(d.Tx, d.Proj), d.whereRunner(d.Tx, d.Blk, d.Pv))
		})
		if at.New {
			d.picks()
			return
		}
		d.tells()
	})
}

// chip is the button itself. Its label is no wider than most.
func (d whereChip) chip(label func() string, most func() float32, after func()) ui.Element {
	btn := ui.ButtonBase().Key("composer-folder-"+d.Blk.ID).Label(label).
		Style(s.Height(live.Of(d.metaHeight)), s.Padding(0, 4), s.Radius(6), s.Gap(3), s.Align(s.Center), s.Shrink(1), s.MinWidth(kit.WorkspaceControlSize(0)))
	btn.Children(func() {
		kit.AgentFolderIcon.StandardView(d.Tones.Secondary).Style(s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Secondary), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(live.Of(most)), s.MinWidth(0))
		if after != nil {
			after()
		}
	})
	return btn
}

// folder is the chip of a chat in a folder that is not a project yet.
func (d whereChip) folder() {
	name := strings.TrimSpace(d.Proj.Name)
	if name == "" {
		name = strings.TrimSpace(d.Proj.RootPath)
	}
	tip := d.Tx.WorkbenchModeTempDirTag()
	if root := pathfmt.ShortenHome(d.Proj.RootPath); root != "" {
		tip += " · " + root
	}
	d.chip(live.Just(name), live.Just(float32(210)), nil).Tooltip(tip)
}

// opens is the chip of a project, which opens something: open tells whether it
// is.
func (d whereChip) opens(open func() bool, after func()) ui.Element {
	btn := d.chip(d.label, func() float32 {
		if vp := d.now.View; vp.DockedComposer && vp.IsCompact() {
			return 168
		}
		return 280
	}, after)
	btn.Style(kit.Hovered(s.Background(d.P.Hover)), kit.Holds(open, s.Background(d.surf().RowSelected)), s.Pressed(s.Background(d.P.Pressed)))
	kit.ApplyTouchPressScale(btn, .96, kit.MotionContextDisabled())
	d.Host.AttachAdaptiveContextMenuLazy(d.P, btn, "hdr-proj-actions-"+d.Proj.ID, ui.Untrack(d.label), d.actions)
	return btn
}

// actions are the chip's menu: show the project's folder and copy its path.
func (d whereChip) actions() []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	root, reveal, cp := d.Proj.RootPath, kit.FolderIcon, kit.CopyIcon
	if !d.Proj.IsCreation() && d.gwMgr.CanOpenInLocalHostShell(d.server) {
		items = append(items, kit.ActionSheetItem{Label: d.Tx.FilePreviewRevealInFinder(), Icon: &reveal, Run: func() {
			if d.Host.RuntimeReady() && root != "" {
				go mygo.Shell.ShowItemInFolder(root)
			}
		}})
	}
	if root != "" {
		items = append(items, kit.ActionSheetItem{Label: d.Tx.AgentCopyPath(), Icon: &cp, Run: func() { ui.Current().WriteClipboard(root) }})
	}
	return items
}

// picks is the chip of a new chat, which can work in another project, or on
// another device.
func (d whereChip) picks() {
	sheet := "project-sheet-" + d.Blk.ID
	open, place := kit.SheetOpen(sheet), &d.Pv.DevicePlacement
	btn := d.opens(func() bool { return open.Get() || place.Open }, func() {
		kit.WSChevronDownIcon.DrawView(9, d.Tones.Tertiary, 0, true).Style(s.NoShrink(true))
	})
	btn.Role(ui.RolePopUpButton).Tooltip(pathfmt.ShortenHome(d.Proj.RootPath))
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		if kit.IsPhoneWorkspace() {
			d.Host.BlurFocusedInputs()
		}
		open.Set(!open.Peek())
	})
	live.From(d.hasOtherDevices, func(others bool) {
		var elsewhere func()
		if others {
			elsewhere = func() { place.Open = true }
		}
		d.Host.SidebarUI().RenderProjectPickerPopover(d.P, btn, sidebarui.ProjectPickerProps{
			KeyID: sheet, SheetTitle: ui.Untrack(d.label), Open: open, CurrentProjID: live.Just(d.Proj.ID),
			Pick:  func(value string) { d.Host.PickProject(d.Blk, value) },
			Place: ui.Placement{Side: ui.SideTop, Align: s.Start}, OnRunElsewhere: elsewhere,
		})
	})
	kit.RenderDevicePlacementPanel("run-elsewhere-"+d.Blk.ID, d.P, d.Tx, place, btn, func() kit.DevicePlacementOptions {
		options := d.elsewhereOptions(d.P, d.Tx, d.server, place)
		options.Surface, options.Disabled = d.surf(), d.Pv.Creating.CreatingSession
		return options
	})
}

const (
	// whereHoverDelay is how long the pointer rests on an existing chat's
	// chip before its device shows.
	whereHoverDelay = 350 * time.Millisecond
	// whereLeaveGrace lets the pointer cross from the chip to the card.
	whereLeaveGrace = 180 * time.Millisecond
)

// whereDevices are the devices of an existing chat.
type whereDevices struct {
	Project kit.DeviceSummary
	// Known says that the project's device has a page.
	Known bool
	// Runner runs the agent when that is another device, which Sent says.
	Runner kit.DeviceSummary
	Sent   bool
}

func (d whereChip) devices() (w whereDevices) {
	find := func(server string) (kit.DeviceSummary, bool) {
		if sum, ok := d.Host.DeviceSummary(d.Tx, d.P, server); ok {
			return sum, true
		}
		return kit.DeviceSummary{Name: d.Controller.deviceName(d.Tx, d.P, server)}, false
	}
	w.Project, w.Known = find(d.server)
	if sess, ok := d.AgentFindSession(d.sid()); ok {
		if server := kit.AgentSessionServerID(sess); server != d.server {
			w.Runner, _ = find(server)
			w.Sent = true
		}
	}
	return w
}

// tells is the chip of an existing chat: its device shows while the pointer
// rests on it, and stays after a click.
func (d whereChip) tells() {
	key := "where-hover-" + d.Blk.ID
	open, stays := kit.SheetOpen(key), ui.NewSignal(false)
	btn := d.opens(open.Get, nil)
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		if open.Peek() && !stays.Peek() {
			stays.Set(true)
			return
		}
		open.Set(!open.Peek())
		stays.Set(open.Peek())
	})
	ui.Watch(open.Get, func(on, _ bool) {
		if !on {
			stays.Set(false)
		}
	})
	devices := live.Of(d.devices)
	if kit.IsPhoneWorkspace() {
		kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
			Key: key, Open: open, Title: ui.Untrack(devices).Project.Name, SheetBg: d.P.SurfaceRaised, BorderCol: d.P.Border,
		}, func(ui.Element, bool) { d.card(devices, open) })
		return
	}
	ui.PreviewCardBase(btn, func(panel ui.Element) {
		panel.AccessHidden(false).Role(ui.RolePopup).Label(live.Of(func() string { return devices().Project.Name })).
			Style(s.Width(288), s.Padding(12), s.Radius(12), s.Gap(10), s.Background(d.P.SurfaceRaised), s.BorderWidth(1), s.BorderColor(d.P.Border),
				s.Shadow(s.BoxShadow{Y: 12, Blur: 32, Color: s.RGBA(0, 0, 0, .18)}))
		kit.ApplyAttachedPopoverMotion(panel)
		d.card(devices, open)
	}, ui.PreviewCardOptions{
		Placement: ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 6, EdgeMargin: 6},
		Delay:     whereHoverDelay, CloseDelay: whereLeaveGrace, Open: open, Stay: stays.Get,
	})
}

// card tells about the device of an existing chat: its status and hardware,
// the device that runs the agent when that is another one, and Open Device Page.
func (d whereChip) card(devices func() whereDevices, open *ui.Signal[bool]) {
	live.From(devices, func(w whereDevices) {
		role := ""
		if w.Sent {
			role = d.Tx.ChatWhereFiles()
		}
		d.device(w.Project, role)
		if w.Sent {
			ui.Box().Style(s.Width(s.Fill), s.Height(.5), s.Background(d.P.Border))
			d.device(w.Runner, d.Tx.ChatWhereAgent())
		}
		if w.Known {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				kit.SettingsButton("where-hover-"+d.Blk.ID+"-device-page", d.P, d.Tx.ChatOpenDevicePage()).OnClick(func() {
					open.Set(false)
					d.Host.OpenDevicePage(d.server)
				})
			})
		}
	})
}

// device is one device of the card: what it does for the chat when two devices
// share it, its name, its status, and its hardware.
func (d whereChip) device(sum kit.DeviceSummary, role string) {
	line := func(text string, size float32, color s.Color) ui.Element {
		return ui.Text(text).Style(s.FontSize(size), s.TextColor(color), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		if role != "" {
			line(role, kit.FontCaption, d.Tones.Tertiary)
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
			kit.SidebarMachineIcon.StandardView(d.Tones.Secondary).Style(s.NoShrink(true))
			line(sum.Name, kit.FontBody, d.P.Text).Style(s.FontWeight(kit.WeightStrong), s.Grow(1))
		})
		if sum.Status != "" {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				kit.RenderStatusDot(6, sum.Dot)
				line(sum.Status, kit.FontLabel, d.Tones.Secondary)
			})
		}
		if sum.Hardware != "" {
			line(sum.Hardware, kit.FontLabel, d.Tones.Tertiary)
		}
	})
}
