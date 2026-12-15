package chat

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// renderComposerAgentDevice shows next to the model which computer runs the
// agent, when that is another one than holds the session. The project on the
// other side of the row belongs to the computer with the files. A new session
// shows its device in the picker above the composer.
func (a *Controller) renderComposerAgentDevice(c *ui.Context, args composerMetaRightArgs) {
	sess, ok := a.AgentFindSession(args.Blk.SessionID)
	if !ok {
		return
	}
	devices := a.SessionDevices(args.Tx, sess)
	if !devices.Sent() {
		return
	}
	nameMaxWidth := float32(150)
	if args.CompactSideChat {
		nameMaxWidth = 64
	}
	kit.RenderSessionDevices(c.Key("composer-agent-device-"+args.Blk.ID), args.Tx, kit.SessionDevicesOpts{
		Devices: devices, Dark: args.T.Dark, FontSize: 12, Color: args.Tones.Secondary,
		NameMaxWidth: nameMaxWidth, AgentOnly: true,
	}).Height(args.MetaCtrlH).Shrink(1)
}
