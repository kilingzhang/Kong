package main

import (
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

// issuesHost adapts the app to agentchat.IssuesHost: the tasks of every
// computer of the user (docs/specs/tasks.md).
type issuesHost struct {
	scheduledTasksHost
}

func (h *issuesHost) HasServer(sid string) bool {
	if sid = normalizeServerID(sid); sid == localServerID {
		return true
	}
	h.a.gw.Mu.RLock()
	defer h.a.gw.Mu.RUnlock()
	return h.a.gw.Nodes[sid] != nil
}

func (h *issuesHost) SaveIssues(sid string, all []agentproto.IssueSummary) {
	h.a.gwMgr().SaveIssues(sid, all)
}

func (h *issuesHost) IssueResource(r agentproto.Resource) (agentproto.ResourceSeen, bool) {
	sid := h.ServerIDForDevice(r.Device)
	if sid == "" || !h.HasControlBackendFor(sid) {
		return agentproto.ResourceSeen{}, false
	}
	id, now := qualifyServerEntityID(sid, r.ID), time.Now().UnixMilli()
	switch r.Kind {
	case agentproto.ResourceSession:
		if sess, ok := h.a.chatCtrl().AgentFindSession(id); ok {
			return agentproto.SessionSeen(sess, now), true
		}
	case agentproto.ResourceHive:
		if e, ok := h.a.rooms().Room(id); ok {
			return agentproto.RoomSeen(e.Room, now), true
		}
	case agentproto.ResourceFlow:
		if e, ok := h.a.flows().Get(r.ID); ok && normalizeServerID(e.ServerID) == normalizeServerID(sid) {
			return agentproto.FlowSeen(e.FlowSummary, now), true
		}
	}
	return agentproto.ResourceSeen{}, false
}

// issues is the store of every task on every computer of the user.
func (a *app) issues() *agentchat.IssuesController {
	if a.chatCtrl().State.Issues == nil {
		a.chatCtrl().State.Issues = agentchat.NewIssuesController(&issuesHost{scheduledTasksHost{a: a}})
	}
	return a.chatCtrl().State.Issues
}

func (h *chatHost) Issues() *agentchat.IssuesController { return h.a.issues() }
