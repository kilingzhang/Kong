package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// SessionDevices names the computers a session works on. Both names are empty
// when everything happens on the computer the app runs on.
type SessionDevices struct {
	// Files is the computer with the project the agent works on.
	Files string
	// Agent is the computer that runs the agent, when that is another one than
	// the one with the project.
	Agent string
	// Engine is the agent, whose logo marks the computer it runs on. It is set
	// whenever a computer is named.
	Engine string
	// EngineLabel is the name of the agent.
	EngineLabel string
	// FilesHere is set when the files are on the device the app runs on,
	// which a label never names (docs/specs/devices.md 3.8).
	FilesHere bool
}

// Sent reports whether the agent runs on another computer than the one with the
// project.
func (d SessionDevices) Sent() bool { return d.Agent != "" }

// Tooltip says in a sentence what RenderSessionDevices shows.
func (d SessionDevices) Tooltip(tx locales.Messages) string {
	if d.Agent == "" {
		return tx.SessionDevicesOn(d.Files)
	}
	return tx.SessionDevicesTooltip(d.EngineLabel, d.Agent, d.Files)
}

// SessionDevicesOpts styles a RenderSessionDevices label.
type SessionDevicesOpts struct {
	Devices  SessionDevices
	Dark     bool
	FontSize float32
	Color    s.Color
	// NameMaxWidth bounds each name, so that a long one never hides the other.
	NameMaxWidth float32
	// TextOffsetY moves the names onto the baseline of the text around them.
	TextOffsetY float32
	// AgentOnly leaves out the computer with the files, where there is room for
	// one name only or the files are shown next to it.
	AgentOnly bool
}

// RenderSessionDevices shows the computers of a session as a capsule: the
// agent's logo in its color with the computer it runs on. A session that was
// sent to another computer than the one with the files adds a second part, a
// folder with that computer.
func RenderSessionDevices(tx locales.Messages, opts SessionDevicesOpts) ui.Element {
	d := opts.Devices
	tip := d.Tooltip(tx)
	row := ui.Row().Style(s.MinWidth(0), s.Align(s.Center)).Label(tip).Tooltip(tip)
	name := func(text string, weight int) {
		ui.Text(text).Style(s.FontSize(opts.FontSize), s.FontWeight(s.Weight(weight)), s.TextColor(opts.Color), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(opts.NameMaxWidth), s.MinWidth(0), s.Y(opts.TextOffsetY))
	}
	brand := EngineBrandColor(d.Engine, opts.Dark, opts.Color, true, false)
	tint := brand.Alpha(0.12)
	if opts.Dark {
		tint = brand.Alpha(0.2)
	}
	height := max(float32(15), opts.FontSize+2) // grows only with large text
	part := func() ui.Element {
		return ui.Row().Style(s.MinWidth(0), s.Height(height), s.Padding(0, 6, 0, 5), s.Gap(3.5), s.Align(s.Center))
	}
	return row.Children(func() {
		ui.Row().Style(s.MinWidth(0), s.Height(height), s.Radius(height/2), s.Overflow(s.Clip), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(brand.Alpha(0.35))).Children(func() {
			part().Style(s.Background(tint)).Children(func() {
				EngineBrandIcon(d.Engine).DrawView(
					EngineBrandOpticalSize(d.Engine, opts.FontSize+1), brand, 0, false,
				).Style(s.NoShrink(true))
				agent := d.Agent
				if !d.Sent() {
					agent = d.Files
				}
				name(agent, WeightMedium)
			})
			if opts.AgentOnly || !d.Sent() || d.FilesHere {
				return
			}
			part().Children(func() {
				AgentFolderIcon.DrawView(opts.FontSize+1, opts.Color, 0, true).Style(s.NoShrink(true))
				name(d.Files, WeightRegular)
			})
		})
	})
}
