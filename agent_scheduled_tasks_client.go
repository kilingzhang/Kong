package main

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	settingsui "kong/internal/ui/settings"
	"strings"
	"time"
)

type scheduledTasksServerState struct {
	tasks    []agentproto.ScheduledTask
	timeZone string
	loaded   bool
	loading  bool
	err      string
}

func (a *app) ensureScheduledTasksMap() {
	if a.agent.scheduledTasks == nil {
		a.agent.scheduledTasks = make(map[string]*scheduledTasksServerState)
	}
}

func (a *app) scheduledTasksStateForServer(serverID string) *scheduledTasksServerState {
	sid := normalizeServerID(serverID)
	a.ensureScheduledTasksMap()
	st := a.agent.scheduledTasks[sid]
	if st == nil {
		st = &scheduledTasksServerState{}
		a.agent.scheduledTasks[sid] = st
	}
	return st
}

func (a *app) scheduledTasksServerIDs() []string {
	ids := make([]string, 0, 4)
	hasLocal := a.hasControlBackendFor(localServerID)
	a.gw.mu.RLock()
	hasHosts := len(a.gw.hosts) > 0
	if hasLocal || (a.isDesktopPlatform() && !hasHosts) {
		ids = append(ids, localServerID)
	}
	for sid, conn := range a.gw.nodes {
		if sid == "" || sid == localServerID || conn == nil || conn.Summary.IsIngress || !conn.connected {
			continue
		}
		ids = append(ids, sid)
	}
	a.gw.mu.RUnlock()
	return ids
}

func (a *app) applyScheduledTasksList(serverID string, res agentproto.ScheduledTaskListResult) {
	st := a.scheduledTasksStateForServer(serverID)
	tasks := make([]agentproto.ScheduledTask, len(res.Tasks))
	for i := range res.Tasks {
		tasks[i] = res.Tasks[i].Clone()
	}
	st.tasks = tasks
	if strings.TrimSpace(res.TimeZone) != "" {
		st.timeZone = strings.TrimSpace(res.TimeZone)
	} else if st.timeZone == "" {
		st.timeZone = agentproto.ServerLocalTimeZoneName()
	}
	st.loaded = true
	st.loading = false
	st.err = ""
}

func (a *app) refreshScheduledTasksForServerAsync(serverID string) {
	if a == nil {
		return
	}
	sid := normalizeServerID(serverID)
	st := a.scheduledTasksStateForServer(sid)

	if !a.hasControlBackendFor(sid) {
		return
	}

	st.loading = true
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var res agentproto.ScheduledTaskListResult
		_, err := a.callServerNode(ctx, sid, "agent.scheduled_tasks.list", nil, &res)
		a.postHubUIUpdate(func() {
			cur := a.scheduledTasksStateForServer(sid)
			cur.loading = false
			if err != nil {
				cur.err = err.Error()
			} else {
				a.applyScheduledTasksList(sid, res)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) upsertScheduledTaskAsync(serverID string, input agentproto.ScheduledTaskUpsertInput, onDone func(agentproto.ScheduledTask, error)) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone(agentproto.ScheduledTask{}, errors.New("server is not connected"))
		}
		return
	}

	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Task agentproto.ScheduledTask `json:"task"`
		}
		_, err := a.callServerNode(ctx, sid, "agent.scheduled_tasks.upsert", input, &out)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(out.Task, err)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) setScheduledTaskEnabledAsync(serverID, taskID string, enabled bool, onDone func(agentproto.ScheduledTask, error)) {
	sid := normalizeServerID(serverID)
	in := agentproto.ScheduledTaskSetEnabledInput{ID: taskID, Enabled: enabled}
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone(agentproto.ScheduledTask{}, errors.New("server is not connected"))
		}
		return
	}

	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Task agentproto.ScheduledTask `json:"task"`
		}
		_, err := a.callServerNode(ctx, sid, "agent.scheduled_tasks.set_enabled", in, &out)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(out.Task, err)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) deleteScheduledTaskAsync(serverID, taskID string, onDone func(error)) {
	sid := normalizeServerID(serverID)
	in := agentproto.ScheduledTaskDeleteInput{ID: taskID}
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone(errors.New("server is not connected"))
		}
		return
	}

	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, sid, "agent.scheduled_tasks.delete", in, nil)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(err)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) runScheduledTaskNowAsync(serverID, taskID string, onDone func(agentproto.ScheduledTaskRunNowResult, error)) {
	sid := normalizeServerID(serverID)
	in := agentproto.ScheduledTaskRunNowInput{ID: taskID}
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone(agentproto.ScheduledTaskRunNowResult{}, errors.New("server is not connected"))
		}
		return
	}

	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentproto.ScheduledTaskRunNowResult
		_, err := a.callServerNode(ctx, sid, "agent.scheduled_tasks.run_now", in, &res)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) rotateScheduledTaskWebhookTokenAsync(serverID, taskID string, onDone func(agentproto.ScheduledTask, error)) {
	sid := normalizeServerID(serverID)
	in := agentproto.ScheduledTaskRotateWebhookTokenInput{ID: taskID}
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone(agentproto.ScheduledTask{}, errors.New("server is not connected"))
		}
		return
	}

	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Task agentproto.ScheduledTask `json:"task"`
		}
		_, err := a.callServerNode(ctx, sid, "agent.scheduled_tasks.rotate_webhook_token", in, &out)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(out.Task, err)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) listScheduledTaskWebhookDeliveriesAsync(serverID, taskID string, onDone func(agentproto.ScheduledTaskListWebhookDeliveriesResult, error)) {
	sid := normalizeServerID(serverID)
	in := agentproto.ScheduledTaskListWebhookDeliveriesInput{ID: taskID}
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone(agentproto.ScheduledTaskListWebhookDeliveriesResult{}, errors.New("server is not connected"))
		}
		return
	}

	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var res agentproto.ScheduledTaskListWebhookDeliveriesResult
		_, err := a.callServerNode(ctx, sid, "agent.scheduled_tasks.webhook_deliveries.list", in, &res)
		a.postHubUIUpdate(func() {
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) getScheduledTaskWebhookDeliveryAsync(serverID, taskID, deliveryID string, onDone func(agentproto.ScheduledTaskGetWebhookDeliveryResult, error)) {
	sid := normalizeServerID(serverID)
	in := agentproto.ScheduledTaskGetWebhookDeliveryInput{ID: taskID, DeliveryID: deliveryID}
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone(agentproto.ScheduledTaskGetWebhookDeliveryResult{}, errors.New("server is not connected"))
		}
		return
	}

	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var res agentproto.ScheduledTaskGetWebhookDeliveryResult
		_, err := a.callServerNode(ctx, sid, "agent.scheduled_tasks.webhook_deliveries.get", in, &res)
		a.postHubUIUpdate(func() {
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) deleteScheduledTaskWebhookDeliveriesAsync(serverID string, in agentproto.ScheduledTaskDeleteWebhookDeliveriesInput, onDone func(agentproto.ScheduledTaskDeleteWebhookDeliveriesResult, error)) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone(agentproto.ScheduledTaskDeleteWebhookDeliveriesResult{}, errors.New("server is not connected"))
		}
		return
	}

	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var res agentproto.ScheduledTaskDeleteWebhookDeliveriesResult
		_, err := a.callServerNode(ctx, sid, "agent.scheduled_tasks.webhook_deliveries.delete", in, &res)
		a.postHubUIUpdate(func() {
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) handleScheduledTasksServerEvent(serverID string, raw json.RawMessage) bool {
	var res agentproto.ScheduledTaskListResult
	if json.Unmarshal(raw, &res) != nil {
		return false
	}
	a.applyScheduledTasksList(serverID, res)
	return true
}

// scheduledTasksForSession returns all scheduled tasks bound to qualifiedSessionID on its owning server,
// lazily triggering a single background fetch if that server's task list has not been loaded yet.
func (a *app) scheduledTasksForSession(qualifiedSessionID string) (serverID string, tasks []agentproto.ScheduledTask, tz string) {
	if a == nil || strings.TrimSpace(qualifiedSessionID) == "" {
		return localServerID, nil, ""
	}
	owner, rawID := splitServerEntityID(qualifiedSessionID)
	sid := normalizeServerID(owner)
	st := a.scheduledTasksStateForServer(sid)
	if !st.loaded && !st.loading {
		a.refreshScheduledTasksForServerAsync(sid)
	}
	tz = st.timeZone
	if tz == "" {
		tz = agentproto.ServerLocalTimeZoneName()
	}
	for _, task := range st.tasks {
		if task.SessionID != "" && task.SessionID == rawID {
			tasks = append(tasks, task)
		}
	}
	return sid, tasks, tz
}

// scheduledTaskTitleByID looks up the live title of taskID on the server owning qualifiedSessionID.
func (a *app) scheduledTaskTitleByID(qualifiedSessionID, taskID string) string {
	taskID = strings.TrimSpace(taskID)
	if a == nil || taskID == "" {
		return ""
	}
	owner, _ := splitServerEntityID(qualifiedSessionID)
	sid := normalizeServerID(owner)
	st := a.scheduledTasksStateForServer(sid)
	if !st.loaded && !st.loading {
		a.refreshScheduledTasksForServerAsync(sid)
	}
	for _, task := range st.tasks {
		if task.ID == taskID {
			return strings.TrimSpace(task.Title)
		}
	}
	return ""
}

// openScheduledTasksSettings opens Settings directly to the Scheduled tasks category,
// optionally opening the edit dialog for editTaskID on serverID.
func (a *app) openScheduledTasksSettings(serverID, editTaskID string) {
	if a == nil {
		return
	}
	sid := normalizeServerID(serverID)
	a.selectSettingsTargetDevice(sid)
	a.settings.Navigate(settingsui.CategoryIndex("scheduled_tasks"))
	a.settings.Nav.ShowCategories = false
	a.refreshScheduledTasksForServerAsync(sid)
	a.openSettings()
	if tid := strings.TrimSpace(editTaskID); tid != "" {
		st := a.scheduledTasksStateForServer(sid)
		for _, task := range st.tasks {
			if task.ID == tid {
				a.settings.OpenEditScheduledTaskEditor(sid, task)
				break
			}
		}
	}
	a.invalidateAllWindows()
}

func (a *app) projectsOnServer(serverID string) []agentproto.Project {
	sid := normalizeServerID(serverID)
	out := make([]agentproto.Project, 0, len(a.agent.index.Projects))
	for _, proj := range a.agent.index.Projects {
		if proj.IsCreation() || proj.ArchivedAt != nil {
			continue
		}
		owner, _ := splitServerEntityID(proj.ID)
		if normalizeServerID(owner) == sid {
			out = append(out, proj)
		}
	}
	return out
}

func (a *app) destinationSessionsForProject(serverID, rawProjectID string) []agentproto.Session {
	qualProjID := qualifyServerEntityID(serverID, rawProjectID)
	out := make([]agentproto.Session, 0)
	for _, sess := range a.agent.index.Sessions {
		if sess.ArchivedAt != nil || sess.IsHiddenChild() || sess.IsCreation() {
			continue
		}
		if sess.ProjectID == qualProjID {
			out = append(out, sess)
		}
	}
	return out
}

func (a *app) ensureScheduledTaskModelCatalogsAsync(serverID string) {
	sid := normalizeServerID(serverID)
	// Only trigger lazy RPC refreshes when connected to that server's kongd.
	// Headless tests without a server client seed daemon/model state directly
	// and must not spawn host CLI probes via localSvc fallback.
	if !a.hasControlBackendFor(sid) {
		return
	}
	if cxSt, ok := a.codexStatusForServer(sid); !ok || len(cxSt.Models) == 0 {
		a.refreshCodexStatusForServerAsync(sid)
	}
	if agySt, ok := a.antigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 {
		a.refreshAntigravityStatusForServerAsync(sid)
	}
	if clSt, ok := a.claudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
		a.refreshClaudeStatusForServerAsync(sid, false)
	}
	if sid != localServerID {
		a.refreshExternalCLIBinariesForServerAsync(sid)
	}
}
