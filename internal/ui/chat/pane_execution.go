package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// paneProjectServerID returns the computer that holds the pane's project and
// its session history.
func (a *Controller) paneProjectServerID(blk *kit.UIBlock) string {
	sid := pathfmt.NormalizeServerID(a.Host.BlockWorkspaceServerID(blk))
	if blk == nil || blk.SessionID == "" || sid == gateway.LocalServerID {
		if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
			sid, _ = kit.SplitServerEntityID(proj.ID)
		}
	}
	return sid
}

// paneExecutionServerID returns the computer that runs the pane's agent. Its
// agents, models, limits and sign-ins are the ones the composer offers.
func (a *Controller) paneExecutionServerID(blk *kit.UIBlock, pv *PaneView) string {
	if target := a.paneTargetServerID(blk, pv); target != "" {
		return target
	}
	return a.paneProjectServerID(blk)
}

// paneTargetServerID returns the computer picked to run the pane's agent, or
// "" when the project's own computer does. A session keeps the computer it was
// created with, and a side chat uses the one of its parent.
func (a *Controller) paneTargetServerID(blk *kit.UIBlock, pv *PaneView) string {
	return a.targetServerID(a.paneTargetHostID(blk, pv))
}

// paneTargetHostID is paneTargetServerID by the device's host ID, which means
// the same device on every computer.
func (a *Controller) paneTargetHostID(blk *kit.UIBlock, pv *PaneView) string {
	if blk != nil {
		sessionID := blk.SessionID
		if kit.IsDraftSideChatBlock(blk) {
			sessionID = blk.OwnerSessionID
		}
		if sessionID != "" {
			sess, _ := a.AgentFindSession(sessionID)
			return sess.TargetServerID()
		}
	}
	if pv == nil {
		return ""
	}
	return pv.DevicePlacement.Target()
}

// sessionTargetServerID is paneTargetServerID for a session without a pane.
func (a *Controller) sessionTargetServerID(sess agentproto.Session) string {
	return a.targetServerID(sess.TargetServerID())
}

func (a *Controller) sessionExecutionServerID(sess agentproto.Session) string {
	if target := a.sessionTargetServerID(sess); target != "" {
		return target
	}
	return kit.AgentSessionServerID(sess)
}

// SessionDevices names the computers a session works on, for every place that
// tells sessions apart.
func (a *Controller) SessionDevices(tx locales.Messages, sess agentproto.Session) kit.SessionDevices {
	filesID, agentID := kit.AgentSessionServerID(sess), a.sessionTargetServerID(sess)
	if agentID == filesID {
		agentID = ""
	}
	if agentID == "" && filesID == gateway.LocalServerID {
		return kit.SessionDevices{}
	}
	name := func(serverID string) string {
		unnamed := tx.DevicesUnnamed()
		if serverID == gateway.LocalServerID {
			unnamed = tx.DevicePlacementThisDevice()
		}
		return kit.FirstDisplayHostLabelOr(unnamed, a.gwMgr.ServerLabelOrEmpty(serverID))
	}
	devices := kit.SessionDevices{Files: name(filesID)}
	if agentID != "" {
		devices.Agent = name(agentID)
		devices.Engine = a.AgentSessionEffectiveEngine(sess)
		devices.EngineLabel = a.Host.EngineDisplayLabel(tx, devices.Engine)
		devices.FilesHere = filesID == gateway.LocalServerID && a.Host.IsDesktopPlatform()
		if sess.UsesRunnersOwnCopy() {
			devices.Files, devices.FilesHere = devices.Agent, false
		}
	}
	return devices
}

// targetServerID finds the computer a device's host ID names.
func (a *Controller) targetServerID(hostID string) string {
	if hostID == "" {
		return ""
	}
	return a.gwMgr.ServerIDForDevice(hostID)
}

// paneSupports reports whether the pane offers an action that reaches into the
// agent's own process: compaction, review, hooks. Only turns travel to another
// computer, so a pane whose agent runs there offers none of them.
func (a *Controller) paneSupports(blk *kit.UIBlock, pv *PaneView, engine string, supports func(serverID, engine string) bool) bool {
	return a.paneTargetServerID(blk, pv) == "" && supports(a.paneProjectServerID(blk), engine)
}
