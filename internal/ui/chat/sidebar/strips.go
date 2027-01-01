package sidebar

import (
	"strconv"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// WorkbenchHostChoice describes a connected host selectable for opening a remote workbench.
type WorkbenchHostChoice struct {
	ServerID string
	Label    string
}

// WorkbenchEntry describes an open independent directory or host workbench.
type WorkbenchEntry struct {
	Key           string
	Mode          string
	ServerID      string
	Title         string
	RootPath      string
	Active        bool
	Running       bool
	Unread        bool
	TerminalCount int
	HasRD         bool
	ChatOpen      bool
	HostOnline    bool
}

// ResidentRemoteDesktopItem describes one open Remote Desktop session kept
// live in the foreground, Floating PiP, or background tier.
type ResidentRemoteDesktopItem struct {
	Key              string
	Label            string
	Phase            string // "live" | "reconnecting" | "connecting"
	Tier             string // "active" | "pip" | "background"
	Controlling      bool
	ReconnectAttempt int
	Active           bool
	PiP              bool
}

// strip draws what is open beside the chats, under its own title. It is not there
// while nothing is.
func (d *pen) strip[T any](title string, items func() []T, key func(T) string, row func(T)) {
	live.Show(func() bool { return len(items()) > 0 }, func() {
		ui.Column().Style(wide, stays, s.Padding(4, 2, 2), s.Gap(3)).Children(func() {
			ui.Box().Style(s.Height(.5), stays, s.Margin(0, 4, 2), s.Background(d.p.Border.Alpha(.55)))
			ui.Row().Style(wide, s.Padding(0, 6)).Children(func() {
				d.line(title, kit.FontCaption, kit.WeightStrong, d.tones.Section).Style(takes)
			})
			live.Each(items, key, func(_ string, now func() T) { live.From(now, row) })
		})
	})
}

const stripRow = float32(28)

// stripped is one thing that is open: dot tells how it is and says does so in a
// word, open leads there, and the buttons after it are for the rest.
type stripped struct {
	title, tip, says  string
	dot, ground, edge s.Color
	icon              *kit.IconRef
	unread            bool
	open, buttons     func()
}

func (d *pen) stripped(it stripped) {
	ui.Row().Style(wide, s.Height(stripRow), stays, s.Radius(8), s.Padding(0, 4), s.Gap(3), s.Background(it.ground), s.BorderWidth(.5), s.BorderColor(it.edge)).Children(func() {
		ui.ButtonBase().Label(it.title).Tooltip(it.tip).Style(takes, s.Height(stripRow-4), s.Padding(0, 5), s.Radius(6), s.Gap(6), s.Justify(s.Start), kit.Hovered(s.Background(d.p.Hover))).OnClick(it.open).Children(func() {
			kit.RenderStatusDot(6, it.dot)
			if it.icon != nil {
				it.icon.StandardView(d.tones.TitleRecede).Style(stays)
			}
			d.line(it.title, kit.FontLabel, kit.WeightMedium, d.p.Text).Style(takes)
			if it.unread {
				kit.RenderStatusDot(6, d.p.Accent)
			}
			d.line(it.says, kit.FontMicro, kit.WeightRegular, d.tones.Meta).Style(stays)
		})
		it.buttons()
	})
}

func (d *pen) stripButton(label string, icon kit.IconRef, over, overTone s.Color, do func()) ui.Element {
	btn := ui.ButtonBase().Label(label).Tooltip(label).Style(s.Width(22), s.Height(22), s.Radius(6), centre, stays, s.TextColor(d.tones.TitleRecede), kit.Hovered(s.Background(over), s.TextColor(overTone))).OnClick(do)
	return btn.Children(func() { icon.StandardView(s.Color{}) })
}

// workbenches are the folders and computers that are open without a chat.
func (d *pen) workbenches() {
	h, p, tx := d.ctl.h, d.p, d.tx
	d.strip(tx.WorkbenchStripHeading(), h.OpenWorkbenches, func(it WorkbenchEntry) string { return it.Key }, func(it WorkbenchEntry) {
		dot, says := p.Muted, tx.WorkbenchStatusBackground()
		if it.Active {
			dot, says = p.Success, tx.WorkbenchStatusForeground()
		}
		if it.Running {
			dot = p.Accent
		}
		if it.TerminalCount > 0 && !it.Active {
			says += " · " + strconv.Itoa(it.TerminalCount)
		}
		icon, ground, edge := kit.AgentFolderIcon, p.SurfaceSubtle.Alpha(.75), p.Border.Alpha(.65)
		if it.Mode == kit.WorkbenchModeHost {
			icon = kit.WSRemoteDesktopIcon
		}
		if it.Active {
			ground, edge = p.AccentContainer.Alpha(.35), p.Accent.Alpha(.45)
		}
		d.stripped(stripped{title: it.Title, tip: kit.FirstNonEmptyString(it.RootPath, it.Title), says: says, dot: dot, ground: ground, edge: edge, icon: &icon, unread: it.Unread, open: func() {
			h.SetCompactSidebarOpen(false)
			h.FocusWorkbench(it.Key)
		}, buttons: func() {
			d.stripButton(tx.WorkbenchClose(), kit.CloseIcon, p.DangerContainer, p.Danger, func() { h.CloseWorkbench(it.Key) })
		}})
	})
}

// screens are the computers whose screen is open.
func (d *pen) screens() {
	h, p, tx := d.ctl.h, d.p, d.tx
	d.strip(tx.RemoteDesktopResidentSection(), h.ResidentRemoteDesktops, func(it ResidentRemoteDesktopItem) string { return it.Key }, func(it ResidentRemoteDesktopItem) {
		dot, says := p.Accent, tx.RemoteDesktopStatusLive()
		switch {
		case it.Phase == "reconnecting":
			dot, says = p.Warning, tx.RemoteDesktopStatusReconnecting()
			if it.ReconnectAttempt > 0 {
				says += " #" + strconv.Itoa(it.ReconnectAttempt)
			}
		case it.Phase == "connecting":
			dot, says = p.Warning, tx.RemoteDesktopConnecting()
		case it.PiP:
			says = tx.RemoteDesktopStatusPiP()
		case !it.Active || it.Tier == "background":
			dot, says = p.Muted, tx.RemoteDesktopStatusBackground()
		case it.Controlling:
			dot = p.Success
		}
		label := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), it.Label)
		d.stripped(stripped{title: label, tip: label, says: says, dot: dot, ground: p.SurfaceSubtle.Alpha(.75), edge: p.Border.Alpha(.65), open: func() { h.FocusRemoteDesktopSession(it.Key) }, buttons: func() {
			small := d.stripButton(tx.RemoteDesktopMiniMonitor(), kit.RDPiPIcon, p.Hover, p.Text, func() { h.ToggleRemoteDesktopPiP(it.Key) }).AccessSelected(it.PiP)
			if it.PiP {
				small.Style(kit.Holds(live.Just(true), s.Background(p.AccentContainer), s.TextColor(p.AccentOnContainer)))
			}
			d.stripButton(tx.RemoteDesktopDisconnect(), kit.CloseIcon, p.DangerContainer, p.Danger, func() { h.DisconnectRemoteDesktopSession(it.Key) })
		}})
	})
}
