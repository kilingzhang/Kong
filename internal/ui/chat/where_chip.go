package chat

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

// whereChipText is the chip's words: {device} › {project} · {runner}, each
// part left out when empty.
func whereChipText(device, project, runner string) string {
	text := project
	if device != "" {
		text = device + " › " + text
	}
	if runner != "" {
		text += " · " + runner
	}
	return text
}

// whereDeviceName is the chip's device: empty for this device, else its
// name. A phone has no projects of its own, so it always names the device.
func (a *Controller) whereDeviceName(tx locales.Messages, p kit.Palette, projSID string, proj agentproto.Project) string {
	if proj.IsCreation() || (projSID == kit.LocalServerID && a.Host.IsDesktopPlatform()) {
		return ""
	}
	return a.deviceName(tx, p, projSID)
}

// deviceName is a device's name by the server ID requests go to.
func (a *Controller) deviceName(tx locales.Messages, p kit.Palette, serverID string) string {
	if sum, ok := a.Host.DeviceSummary(tx, p, serverID); ok && sum.Name != "" {
		return sum.Name
	}
	return kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), a.gwMgr.ServerLabelOrEmpty(serverID))
}

// whereRunner is the chip's "on {device}" when another device than the
// project's runs the agent, empty otherwise.
func (a *Controller) whereRunner(tx locales.Messages, blk *kit.UIBlock, pv *PaneView) string {
	if blk.SessionID != "" {
		sess, ok := a.AgentFindSession(blk.SessionID)
		if !ok {
			return ""
		}
		if devices := a.SessionDevices(tx, sess); devices.Sent() {
			return tx.ChatChipOn(devices.Agent)
		}
		return ""
	}
	if pv.DevicePlacement.Requirements == nil && pv.DevicePlacement.Target() == "" {
		return ""
	}
	return kit.DevicePlacementRunner(tx, &pv.DevicePlacement, a.gwMgr.DeviceNodeCards())
}

// chatOwnerServerID is the device that holds a chat: its session's, or,
// before the session exists, its pane's.
func chatOwnerServerID(blk *kit.UIBlock, sess agentproto.Session) string {
	ownerSID, _ := kit.SplitServerEntityID(sess.ID)
	if (ownerSID == "" || ownerSID == kit.LocalServerID) && strings.TrimSpace(blk.ServerID) != "" {
		ownerSID = kit.NormalizeServerID(blk.ServerID)
	}
	return ownerSID
}

// hasOtherDevices reports whether a new chat could run on another device
// than its project's: one more of the user's devices has a card here. A
// phone's cards include the computer it goes through, which holds the
// projects, so it needs one more.
func (a *Controller) hasOtherDevices() bool {
	local := a.gwMgr.DeviceForServer(gateway.LocalServerID)
	need := 1
	if !a.Host.IsDesktopPlatform() {
		need, local = 2, ""
	}
	for _, card := range a.gwMgr.DeviceNodeCards() {
		hid := strings.TrimSpace(card.HostID)
		if hid == "" || hid == kit.LocalServerID || (local != "" && strings.EqualFold(hid, local)) {
			continue
		}
		if need--; need == 0 {
			return true
		}
	}
	return false
}
