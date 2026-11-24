package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"kong/internal/agentsvc"
)

type scheduledTasksServerState struct {
	tasks    []agentsvc.ScheduledTask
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
	if a.isDesktopPlatform() && (a.server.connected || a.agent.localSvc != nil || len(a.hub.hosts) == 0) {
		ids = append(ids, localServerID)
	}
	if a.hub.conns != nil {
		a.hub.mu.RLock()
		for sid, conn := range a.hub.conns {
			if sid == "" || sid == localServerID || conn == nil || !conn.connected {
				continue
			}
			ids = append(ids, sid)
		}
		a.hub.mu.RUnlock()
	}
	return ids
}

func (a *app) applyScheduledTasksList(serverID string, res agentsvc.ScheduledTaskListResult) {
	st := a.scheduledTasksStateForServer(serverID)
	tasks := make([]agentsvc.ScheduledTask, len(res.Tasks))
	for i := range res.Tasks {
		tasks[i] = res.Tasks[i].Clone()
	}
	st.tasks = tasks
	if strings.TrimSpace(res.TimeZone) != "" {
		st.timeZone = strings.TrimSpace(res.TimeZone)
	} else if st.timeZone == "" {
		st.timeZone = agentsvc.ServerLocalTimeZoneName()
	}
	st.loaded = true
	st.loading = false
	st.err = ""
}

func (a *app) refreshAllScheduledTasksAsync() {
	for _, sid := range a.scheduledTasksServerIDs() {
		a.refreshScheduledTasksForServerAsync(sid)
	}
}

func (a *app) refreshScheduledTasksForServerAsync(serverID string) {
	if a == nil {
		return
	}
	sid := normalizeServerID(serverID)
	st := a.scheduledTasksStateForServer(sid)

	client := a.serverClientFor(sid)
	if client == nil {
		if sid == localServerID && a.agent.localSvc != nil {
			res := a.agent.localSvc.ListScheduledTasks()
			a.applyScheduledTasksList(sid, res)
			a.invalidateAllWindows()
			return
		}
		return
	}

	st.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var res agentsvc.ScheduledTaskListResult
		_, err := client.Call(ctx, "agent.scheduled_tasks.list", nil, &res)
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
	}()
}

func (a *app) upsertScheduledTaskAsync(serverID string, input agentsvc.ScheduledTaskUpsertInput, onDone func(agentsvc.ScheduledTask, error)) {
	sid := normalizeServerID(serverID)
	client := a.serverClientFor(sid)
	if client == nil {
		if sid == localServerID && a.agent.localSvc != nil {
			task, err := a.agent.localSvc.UpsertScheduledTask(context.Background(), input)
			if err == nil {
				a.applyScheduledTasksList(sid, a.agent.localSvc.ListScheduledTasks())
			}
			if onDone != nil {
				onDone(task, err)
			}
			a.invalidateAllWindows()
			return
		}
		if onDone != nil {
			onDone(agentsvc.ScheduledTask{}, errors.New("server is not connected"))
		}
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Task agentsvc.ScheduledTask `json:"task"`
		}
		_, err := client.Call(ctx, "agent.scheduled_tasks.upsert", input, &out)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(out.Task, err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) setScheduledTaskEnabledAsync(serverID, taskID string, enabled bool, onDone func(agentsvc.ScheduledTask, error)) {
	sid := normalizeServerID(serverID)
	in := agentsvc.ScheduledTaskSetEnabledInput{ID: taskID, Enabled: enabled}
	client := a.serverClientFor(sid)
	if client == nil {
		if sid == localServerID && a.agent.localSvc != nil {
			task, err := a.agent.localSvc.SetScheduledTaskEnabled(in)
			if err == nil {
				a.applyScheduledTasksList(sid, a.agent.localSvc.ListScheduledTasks())
			}
			if onDone != nil {
				onDone(task, err)
			}
			a.invalidateAllWindows()
			return
		}
		if onDone != nil {
			onDone(agentsvc.ScheduledTask{}, errors.New("server is not connected"))
		}
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Task agentsvc.ScheduledTask `json:"task"`
		}
		_, err := client.Call(ctx, "agent.scheduled_tasks.set_enabled", in, &out)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(out.Task, err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) deleteScheduledTaskAsync(serverID, taskID string, onDone func(error)) {
	sid := normalizeServerID(serverID)
	in := agentsvc.ScheduledTaskDeleteInput{ID: taskID}
	client := a.serverClientFor(sid)
	if client == nil {
		if sid == localServerID && a.agent.localSvc != nil {
			err := a.agent.localSvc.DeleteScheduledTask(taskID)
			if err == nil {
				a.applyScheduledTasksList(sid, a.agent.localSvc.ListScheduledTasks())
			}
			if onDone != nil {
				onDone(err)
			}
			a.invalidateAllWindows()
			return
		}
		if onDone != nil {
			onDone(errors.New("server is not connected"))
		}
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, err := client.Call(ctx, "agent.scheduled_tasks.delete", in, nil)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) runScheduledTaskNowAsync(serverID, taskID string, onDone func(agentsvc.ScheduledTaskRunNowResult, error)) {
	sid := normalizeServerID(serverID)
	in := agentsvc.ScheduledTaskRunNowInput{ID: taskID}
	client := a.serverClientFor(sid)
	if client == nil {
		if sid == localServerID && a.agent.localSvc != nil {
			res, err := a.agent.localSvc.RunScheduledTaskNow(context.Background(), taskID)
			if err == nil {
				a.applyScheduledTasksList(sid, a.agent.localSvc.ListScheduledTasks())
				a.recordLocalAgentIndex(a.agent.localSvc.Index())
			}
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
			return
		}
		if onDone != nil {
			onDone(agentsvc.ScheduledTaskRunNowResult{}, errors.New("server is not connected"))
		}
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentsvc.ScheduledTaskRunNowResult
		_, err := client.Call(ctx, "agent.scheduled_tasks.run_now", in, &res)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) rotateScheduledTaskWebhookTokenAsync(serverID, taskID string, onDone func(agentsvc.ScheduledTask, error)) {
	sid := normalizeServerID(serverID)
	in := agentsvc.ScheduledTaskRotateWebhookTokenInput{ID: taskID}
	client := a.serverClientFor(sid)
	if client == nil {
		if sid == localServerID && a.agent.localSvc != nil {
			task, err := a.agent.localSvc.RotateScheduledTaskWebhookToken(taskID)
			if err == nil {
				a.applyScheduledTasksList(sid, a.agent.localSvc.ListScheduledTasks())
			}
			if onDone != nil {
				onDone(task, err)
			}
			a.invalidateAllWindows()
			return
		}
		if onDone != nil {
			onDone(agentsvc.ScheduledTask{}, errors.New("server is not connected"))
		}
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Task agentsvc.ScheduledTask `json:"task"`
		}
		_, err := client.Call(ctx, "agent.scheduled_tasks.rotate_webhook_token", in, &out)
		a.postHubUIUpdate(func() {
			if err == nil {
				a.refreshScheduledTasksForServerAsync(sid)
			}
			if onDone != nil {
				onDone(out.Task, err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) listScheduledTaskWebhookDeliveriesAsync(serverID, taskID string, onDone func(agentsvc.ScheduledTaskListWebhookDeliveriesResult, error)) {
	sid := normalizeServerID(serverID)
	in := agentsvc.ScheduledTaskListWebhookDeliveriesInput{ID: taskID}
	client := a.serverClientFor(sid)
	if client == nil {
		if sid == localServerID && a.agent.localSvc != nil {
			res, err := a.agent.localSvc.ListScheduledTaskWebhookDeliveries(taskID)
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
			return
		}
		if onDone != nil {
			onDone(agentsvc.ScheduledTaskListWebhookDeliveriesResult{}, errors.New("server is not connected"))
		}
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var res agentsvc.ScheduledTaskListWebhookDeliveriesResult
		_, err := client.Call(ctx, "agent.scheduled_tasks.webhook_deliveries.list", in, &res)
		a.postHubUIUpdate(func() {
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) getScheduledTaskWebhookDeliveryAsync(serverID, taskID, deliveryID string, onDone func(agentsvc.ScheduledTaskGetWebhookDeliveryResult, error)) {
	sid := normalizeServerID(serverID)
	in := agentsvc.ScheduledTaskGetWebhookDeliveryInput{ID: taskID, DeliveryID: deliveryID}
	client := a.serverClientFor(sid)
	if client == nil {
		if sid == localServerID && a.agent.localSvc != nil {
			res, err := a.agent.localSvc.GetScheduledTaskWebhookDelivery(taskID, deliveryID)
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
			return
		}
		if onDone != nil {
			onDone(agentsvc.ScheduledTaskGetWebhookDeliveryResult{}, errors.New("server is not connected"))
		}
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var res agentsvc.ScheduledTaskGetWebhookDeliveryResult
		_, err := client.Call(ctx, "agent.scheduled_tasks.webhook_deliveries.get", in, &res)
		a.postHubUIUpdate(func() {
			if onDone != nil {
				onDone(res, err)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) handleScheduledTasksServerEvent(serverID string, raw json.RawMessage) bool {
	var res agentsvc.ScheduledTaskListResult
	if json.Unmarshal(raw, &res) != nil {
		return false
	}
	a.applyScheduledTasksList(serverID, res)
	return true
}

// scheduledTasksForSession returns all scheduled tasks bound to qualifiedSessionID on its owning server,
// lazily triggering a single background fetch if that server's task list has not been loaded yet.
func (a *app) scheduledTasksForSession(qualifiedSessionID string) (serverID string, tasks []agentsvc.ScheduledTask, tz string) {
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
		tz = agentsvc.ServerLocalTimeZoneName()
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
	a.settings.navigate(settingsCategoryIndex("scheduled_tasks"))
	a.settings.showCategories = false
	a.refreshScheduledTasksForServerAsync(sid)
	a.openSettings()
	if tid := strings.TrimSpace(editTaskID); tid != "" {
		st := a.scheduledTasksStateForServer(sid)
		for _, task := range st.tasks {
			if task.ID == tid {
				a.openEditScheduledTaskEditor(sid, task)
				break
			}
		}
	}
	a.invalidateAllWindows()
}
