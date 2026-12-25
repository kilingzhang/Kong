package chat

import (
	"context"
	"time"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// requestMountSetup is Set Up in Run on Another Device. A device picked
// after the tap owns the message of its own action.
func (a *Controller) requestMountSetup(tx locales.Messages, placement *kit.DevicePlacementState, serverID string) {
	if placement.MountSetupBusy {
		return
	}
	placement.MountSetupBusy = true
	placement.MountSetupErr = ""
	a.SetUpFileAccess(tx, serverID, func(problem string) {
		placement.MountSetupBusy = false
		if placement.TargetServerID == serverID {
			placement.MountSetupErr = problem
		}
	})
}

// SetUpFileAccess runs, on serverID, the action that lets a device open
// another computer's project files. done runs on the main thread, with why
// nothing happened when that is the outcome.
func (a *Controller) SetUpFileAccess(tx locales.Messages, serverID string, done func(problem string)) {
	device := kit.FirstDisplayHostLabel(a.gwMgr.ServerLabelOrEmpty(serverID))
	a.Host.InvalidateAllWindows()
	go func() {
		// The device may hold a system prompt for the user before it answers.
		ctx, cancel := context.WithTimeout(context.Background(), kongproto.WSFSOpenSettingsBudget)
		defer cancel()
		var out kongproto.WSFSOpenSettingsOutput
		err := a.gwMgr.CallServerNode(ctx, serverID, "wsfs.open_settings", nil, &out)
		a.gwMgr.RefreshServerStatus()
		problem := kit.MountSetupResultText(tx, device, err, out)
		a.Host.AgentRunOnMain(func() {
			done(problem)
			a.Host.InvalidateAllWindows()
		})
	}()
}

// checkFileAccess asks serverID itself whether it can open another computer's
// project files by now. What the others know of it is only what it last said,
// and asking makes it say so again when that changed.
func (a *Controller) checkFileAccess(serverID string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = a.gwMgr.CallServerNode(ctx, serverID, "server.status", nil, nil)
		a.Host.AgentRunOnMain(a.gwMgr.RefreshServerStatus)
	}()
}
