package chat

import (
	"slices"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// paneChatServerID returns the computer that keeps the pane's chat, or for a
// new one the computer with the project.
func (a *Controller) paneChatServerID(blk *kit.UIBlock) string {
	sid := pathfmt.NormalizeServerID(a.Host.BlockWorkspaceServerID(blk))
	if blk != nil {
		sessionID := blk.SessionID
		if kit.IsDraftSideChatBlock(blk) {
			sessionID = blk.OwnerSessionID
		}
		if sess, ok := a.AgentFindSession(sessionID); ok && sess.ProjectHost != "" {
			return sid
		}
	}
	if blk == nil || blk.SessionID == "" || sid == gateway.LocalServerID {
		if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
			sid, _ = kit.SplitServerEntityID(proj.ID)
		}
	}
	return sid
}

// blockServers returns the two computers a pane's files can be on: the one with
// the folder, and the one that keeps its chat, where the agent has its own.
func (a *Controller) blockServers(blockID string) (files, chat string) {
	var blk *kit.UIBlock
	if wl := a.Host.WorkspaceLayout(); wl != nil {
		blk = wl.Blocks[blockID]
	}
	if blk == nil {
		blk = a.SessionOverviewPreviewBlock(blockID)
	}
	if blk == nil {
		sid := pathfmt.NormalizeServerID(a.Host.BlockWorkspaceServerIDByID(blockID))
		return sid, sid
	}
	return a.serversOf(blk)
}

func (a *Controller) serversOf(blk *kit.UIBlock) (files, chat string) {
	if sess, ok := a.AgentFindSessionAny(kit.FirstNonEmptyString(blk.SessionID, blk.OwnerSessionID, blk.AgentSessionID)); ok && sess.ProjectHost != "" {
		chat, _ = kit.SplitServerEntityID(sess.ID)
		return pathfmt.NormalizeServerID(kit.SessionFilesServerID(sess)), chat
	}
	sid := pathfmt.NormalizeServerID(a.Host.BlockWorkspaceServerID(blk))
	if sid == gateway.LocalServerID && blk.SessionID == "" && blk.Kind == kit.BlockKindAgentChat {
		// A new chat has no ID yet that names a computer.
		if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
			sid, _ = kit.SplitServerEntityID(proj.ID)
		}
	}
	if target := a.paneTargetServerID(blk, a.State.Panes[blk.ID]); target != "" {
		return sid, target
	}
	return sid, sid
}

// BlockFilesServerID returns the computer with the folder that a pane is about.
func (a *Controller) BlockFilesServerID(blk *kit.UIBlock) string {
	files, _ := a.serversOf(blk)
	return files
}

// sessionFilesServerID returns the computer with the folder of a session.
func (a *Controller) sessionFilesServerID(sessionID string) string {
	if sess, ok := a.AgentFindSessionAny(sessionID); ok && sess.ProjectHost != "" {
		return pathfmt.NormalizeServerID(kit.SessionFilesServerID(sess))
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	return sid
}

// sessionServers returns the computers a session's files can be on, the one
// with the folder first.
func (a *Controller) sessionServers(sessionID string) []string {
	chat, _ := kit.SplitServerEntityID(sessionID)
	return slices.Compact([]string{a.sessionFilesServerID(sessionID), chat})
}

// FilesServerID returns the computer with the folder of a pane.
func (a *Controller) FilesServerID(blockID string) string {
	files, _ := a.blockServers(blockID)
	return files
}

// FileServerID returns the computer that has path, a file which a pane's chat
// names. It is the one with the folder, or the chat's own for what the agent
// and Kong keep there.
func (a *Controller) FileServerID(blockID, path string) string {
	serverID, _ := a.FileServers(blockID, path)
	return serverID
}

// FileServers returns the computer FileServerID does, and the one to ask when
// that turns out not to have path, or "".
func (a *Controller) FileServers(blockID, path string) (serverID, other string) {
	files, chat := a.blockServers(blockID)
	if files == chat || path == "" {
		return files, ""
	}
	root := a.agentBlockProjectRoot(blockID, "")
	if kit.PathInFolder(root, path) {
		return files, ""
	}
	if serverID, _, _ = a.pathServer(files, chat, root, path); serverID == chat {
		return chat, files
	}
	return files, chat
}

// pathServer finds path on the computer with the folder at root, or else among
// what the chat's computer keeps. What is in the folder is only ever on the
// first: the other can have a copy of the same project in the same place.
func (a *Controller) pathServer(files, chat, root, path string) (serverID string, stat pathfmt.PathStat, pending bool) {
	if kit.PathInFolder(root, path) {
		chat = files
	}
	return a.gwMgr.PathOnEither(files, chat, path)
}

// paneExecutionServerID returns the computer that runs the pane's agent. Its
// agents, models, limits and sign-ins are the ones the composer offers.
func (a *Controller) paneExecutionServerID(blk *kit.UIBlock, pv *PaneView) string {
	if target := a.paneTargetServerID(blk, pv); target != "" {
		return target
	}
	return a.paneChatServerID(blk)
}

// agentAwayServerID returns the computer that runs the pane's agent when the
// project is on another one, or "". A new chat has it picked, and one that
// exists lives there.
func (a *Controller) agentAwayServerID(blk *kit.UIBlock, pv *PaneView) string {
	if target := a.paneTargetServerID(blk, pv); target != "" || blk == nil {
		return target
	}
	if files, chat := a.serversOf(blk); chat != files {
		return chat
	}
	return ""
}

// paneTargetServerID returns the computer picked for a chat that is not started
// yet, or "" for the project's own. A chat that exists runs where it is, and a
// side chat where its parent is.
func (a *Controller) paneTargetServerID(blk *kit.UIBlock, pv *PaneView) string {
	return a.targetServerID(a.paneTargetHostID(blk, pv))
}

// paneTargetHostID is paneTargetServerID by the device's host ID, which means
// the same device on every computer.
func (a *Controller) paneTargetHostID(blk *kit.UIBlock, pv *PaneView) string {
	started := blk != nil && (blk.SessionID != "" || kit.IsDraftSideChatBlock(blk) && blk.OwnerSessionID != "")
	if started || pv == nil {
		return ""
	}
	return pv.DevicePlacement.Target()
}

// SessionDevices names the computers a session works on, for every place that
// tells sessions apart.
func (a *Controller) SessionDevices(tx locales.Messages, sess agentproto.Session) kit.SessionDevices {
	filesID, agentID := kit.AgentSessionServerID(sess), ""
	if sess.ProjectHost != "" {
		filesID, agentID = a.targetServerID(sess.ProjectHost), filesID
	}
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
	devices := kit.SessionDevices{Files: name(filesID), Engine: a.AgentSessionEffectiveEngine(sess)}
	devices.EngineLabel = a.Host.EngineDisplayLabel(tx, devices.Engine)
	if agentID != "" {
		devices.Agent = name(agentID)
		devices.FilesHere = filesID == gateway.LocalServerID && a.Host.IsDesktopPlatform()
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
// agent's own process: compaction, review, hooks. A chat that is to start on
// another computer has no agent yet and offers none of them.
func (a *Controller) paneSupports(blk *kit.UIBlock, pv *PaneView, engine string, supports func(serverID, engine string) bool) bool {
	return a.paneTargetServerID(blk, pv) == "" && supports(a.paneChatServerID(blk), engine)
}
