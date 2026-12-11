package chat

import (
	"context"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// requestMountSetup runs, on serverID, the action that lets a device mount
// workspaces, then shows why nothing happened when that is the outcome. A
// device picked after the tap owns the message of its own action.
func (a *Controller) requestMountSetup(tx locales.Messages, placement *kit.DevicePlacementState, serverID string) {
	if placement.MountSetupBusy {
		return
	}
	device := kit.FirstDisplayHostLabel(a.gwMgr.ServerLabelOrEmpty(serverID))
	placement.MountSetupBusy = true
	placement.MountSetupErr = ""
	a.Host.InvalidateAllWindows()
	go func() {
		// The device may hold a system prompt for the user before it answers.
		ctx, cancel := context.WithTimeout(context.Background(), kongproto.WSFSOpenSettingsBudget)
		defer cancel()
		var out kongproto.WSFSOpenSettingsOutput
		err := a.gwMgr.CallServerNode(ctx, serverID, "wsfs.open_settings", nil, &out)
		a.gwMgr.RefreshServerStatus()
		message := kit.MountSetupResultText(tx, device, err, out)
		a.Host.AgentRunOnMain(func() {
			placement.MountSetupBusy = false
			if placement.TargetServerID == serverID {
				placement.MountSetupErr = message
			}
			a.Host.InvalidateAllWindows()
		})
	}()
}
