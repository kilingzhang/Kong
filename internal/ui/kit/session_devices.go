package kit

import (
	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// SessionDevices names the computers a session works on. Both names are empty
// when everything happens on the computer the app runs on.
type SessionDevices struct {
	// Files is the computer with the project the agent works on.
	Files string
	// Agent is the computer that runs the agent, when the session was sent to
	// another one than holds it. It equals Files when the agent works on its
	// own computer's copy of the project.
	Agent string
	// Engine is the agent, whose logo marks the computer it runs on.
	Engine string
	// EngineLabel is the name of the agent.
	EngineLabel string
	// FilesHere is set when the files are on the device the app runs on,
	// which a label never names (docs/specs/devices.md 3.8).
	FilesHere bool
}

// Sent reports whether the agent runs on another computer than the one that
// holds the session.
func (d SessionDevices) Sent() bool { return d.Agent != "" }

// Tooltip says in a sentence what RenderSessionDevices shows.
func (d SessionDevices) Tooltip(tx locales.Messages) string {
	switch d.Agent {
	case "":
		return tx.SessionDevicesOn(d.Files)
	case d.Files:
		return tx.SessionDevicesOwnCopy(d.EngineLabel, d.Agent)
	}
	return tx.SessionDevicesTooltip(d.EngineLabel, d.Agent, d.Files)
}

// SessionDevicesOpts styles a RenderSessionDevices label.
type SessionDevicesOpts struct {
	Devices  SessionDevices
	Dark     bool
	FontSize float32
	Color    ui.Color
	// NameMaxWidth bounds each name, so that a long one never hides the other.
	NameMaxWidth float32
	// TextOffsetY moves the names onto the baseline of the text around them.
	TextOffsetY float32
	// AgentOnly leaves out the computer with the files, where there is room for
	// one name only or the files are shown next to it.
	AgentOnly bool
}

// RenderSessionDevices shows the computers of a session. One that was sent to
// another computer is a capsule of two parts: the agent's logo in its color with
// the computer it runs on, and a folder with the computer that has the files. A
// session that stays on one computer has a plain machine icon.
func RenderSessionDevices(c *ui.Context, tx locales.Messages, opts SessionDevicesOpts) ui.Element {
	d := opts.Devices
	tip := d.Tooltip(tx)
	row := ui.Row(c).MinWidth(0).AlignItems(ui.Center).Label(tip).Tooltip(tip)
	name := func(text string, weight int) {
		ui.Text(c, text).FontSize(opts.FontSize).FontWeight(weight).TextColor(opts.Color).
			SingleLine().Ellipsis("…").MaxWidth(opts.NameMaxWidth).MinWidth(0).Translate(0, opts.TextOffsetY)
	}
	if !d.Sent() {
		return row.Gap(3).Children(func() {
			SidebarMachineIcon.StandardView(c, opts.Color).Shrink(0).Translate(0, 0.25)
			name(d.Files, 400)
		})
	}
	brand := EngineBrandColor(d.Engine, opts.Dark, opts.Color, true, false)
	tint := brand.Alpha(0.12)
	if opts.Dark {
		tint = brand.Alpha(0.2)
	}
	height := opts.FontSize + 6
	part := func() ui.Element {
		return ui.Row(c).MinWidth(0).Height(height).Padding(0, 6, 0, 5).Gap(3.5).AlignItems(ui.Center)
	}
	return row.Children(func() {
		ui.Row(c).MinWidth(0).Height(height).Radius(height/2).Clip().AlignItems(ui.Center).
			Border(0.5, brand.Alpha(0.35)).Children(func() {
			part().Background(tint).Children(func() {
				EngineBrandIcon(d.Engine).DrawView(
					c, EngineBrandOpticalSize(d.Engine, opts.FontSize+1), brand, 0, false,
				).Shrink(0)
				name(d.Agent, 500)
			})
			if opts.AgentOnly || d.Agent == d.Files || d.FilesHere {
				return
			}
			part().Children(func() {
				AgentFolderIcon.DrawView(c, opts.FontSize+1, opts.Color, 0, true).Shrink(0)
				name(d.Files, WeightRegular)
			})
		})
	})
}
