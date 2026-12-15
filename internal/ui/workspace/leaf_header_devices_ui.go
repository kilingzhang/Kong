package workspace

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// headerDevicesMinWidth is the narrowest pane whose title bar also has room for
// the computers of the session.
const headerDevicesMinWidth = 420

// renderHeaderSessionDevices says after the session title which computer runs
// the agent and which one has the files.
func (w *Controller) renderHeaderSessionDevices(c *ui.Context, hc *leafHeaderCtx) {
	if hc.leafW > 0 && hc.leafW < headerDevicesMinWidth {
		return
	}
	sess, ok := w.host.FindSession(hc.blk.SessionID)
	if !ok {
		return
	}
	devices := w.host.SessionDevices(hc.tx, sess)
	if devices.Files == "" {
		return
	}
	kit.RenderSessionDevices(c.Key("hdr-devices-"+hc.blk.ID), hc.tx, kit.SessionDevicesOpts{
		Devices: devices, Dark: hc.t.Dark, FontSize: hc.m.FontSize - 1, Color: hc.p.Muted, NameMaxWidth: 120,
	}).Shrink(0).Padding(0, 4)
}
