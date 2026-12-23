package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// ScheduledTaskServerState stores cached scheduled tasks and probe status for a single server.
type ScheduledTaskServerState struct {
	Tasks    []agentproto.ScheduledTask
	TimeZone string
	Loaded   bool
	Loading  bool
	Err      string
}

// ScheduledTasksHost provides gateway RPC and navigation hooks for ScheduledTasksController.
type ScheduledTasksHost interface {
	NormalizeServerID(serverID string) string
	SplitServerEntityID(id string) (serverID, rawID string)
	QualifyServerEntityID(serverID, rawID string) string
	HasControlBackendFor(serverID string) bool
	ServerIDs() []string
	RunAgentRPC(fn func())
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error
	PostUIUpdate(fn func())
	InvalidateAllWindows()
	OpenScheduledTasksSettingsUI(serverID string, editTask *agentproto.ScheduledTask)
	IndexSnapshot() agentproto.IndexSnapshot
	EnsureModelCatalogsAsync(serverID string)
}

// ScheduledTasksController manages client-side scheduled-task state and RPC actions across servers.
type ScheduledTasksController struct {
	host    ScheduledTasksHost
	servers map[string]*ScheduledTaskServerState
}

// NewScheduledTasksController creates a ScheduledTasksController backed by host.
func NewScheduledTasksController(host ScheduledTasksHost) *ScheduledTasksController {
	return &ScheduledTasksController{
		host:    host,
		servers: make(map[string]*ScheduledTaskServerState),
	}
}

// ForgetServers drops the tasks of every server, once a phone goes through
// another computer (BotsController.ForgetServers).
func (c *ScheduledTasksController) ForgetServers() { clear(c.servers) }

func (c *ScheduledTasksController) normSID(serverID string) string {
	if c != nil && c.host != nil {
		return c.host.NormalizeServerID(serverID)
	}
	if strings.TrimSpace(serverID) == "" {
		return localServerID
	}
	return serverID
}

// StateForServer returns (and initializes if needed) the task cache for serverID.
func (c *ScheduledTasksController) StateForServer(serverID string) *ScheduledTaskServerState {
	sid := c.normSID(serverID)
	if c.servers == nil {
		c.servers = make(map[string]*ScheduledTaskServerState)
	}
	st := c.servers[sid]
	if st == nil {
		st = &ScheduledTaskServerState{}
		c.servers[sid] = st
	}
	return st
}

// ServerIDs returns the server IDs visible for scheduled task queries.
func (c *ScheduledTasksController) ServerIDs() []string {
	if c == nil || c.host == nil {
		return nil
	}
	return c.host.ServerIDs()
}

// ApplyList clones and stores a scheduled-task snapshot for serverID.
func (c *ScheduledTasksController) ApplyList(serverID string, res agentproto.ScheduledTaskListResult) {
	st := c.StateForServer(serverID)
	tasks := make([]agentproto.ScheduledTask, len(res.Tasks))
	for i := range res.Tasks {
		tasks[i] = res.Tasks[i].Clone()
	}
	st.Tasks = tasks
	if strings.TrimSpace(res.TimeZone) != "" {
		st.TimeZone = strings.TrimSpace(res.TimeZone)
	} else if st.TimeZone == "" {
		st.TimeZone = agentproto.ServerLocalTimeZoneName()
	}
	st.Loaded = true
	st.Loading = false
	st.Err = ""
}

// RefreshForServerAsync reloads scheduled tasks for serverID via agent.scheduled_tasks.list.
func (c *ScheduledTasksController) RefreshForServerAsync(serverID string) {
	if c == nil || c.host == nil {
		return
	}
	sid := c.normSID(serverID)
	st := c.StateForServer(sid)
	if !c.host.HasControlBackendFor(sid) {
		return
	}
	st.Loading = true
	c.host.RunAgentRPC(func() {
		ctx := context.Background()
		var res agentproto.ScheduledTaskListResult
		err := c.host.CallServerNode(ctx, sid, "agent.scheduled_tasks.list", nil, &res)
		c.host.PostUIUpdate(func() {
			cur := c.StateForServer(sid)
			cur.Loading = false
			if err != nil {
				cur.Err = err.Error()
			} else {
				c.ApplyList(sid, res)
			}
			c.host.InvalidateAllWindows()
		})
	})
}

func (c *ScheduledTasksController) callTaskNodeRPC(
	serverID, method string, timeout time.Duration, in, out any, refreshOnOK bool, deliver func(error),
) {
	if c == nil || c.host == nil {
		return
	}
	sid := c.normSID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		if deliver != nil {
			deliver(errors.New("server is not connected"))
		}
		return
	}
	c.host.RunAgentRPC(func() {
		ctx := context.Background()
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		err := c.host.CallServerNode(ctx, sid, method, in, out)
		c.host.PostUIUpdate(func() {
			if err == nil && refreshOnOK {
				c.RefreshForServerAsync(sid)
			}
			if deliver != nil {
				deliver(err)
			}
			c.host.InvalidateAllWindows()
		})
	})
}

// UpsertAsync creates or updates a scheduled task on serverID.
func (c *ScheduledTasksController) UpsertAsync(serverID string, input agentproto.ScheduledTaskUpsertInput, onDone func(agentproto.ScheduledTask, error)) {
	var out struct {
		Task agentproto.ScheduledTask `json:"task"`
	}
	c.callTaskNodeRPC(serverID, "agent.scheduled_tasks.upsert", 10*time.Second, input, &out, true, func(err error) {
		if onDone != nil {
			onDone(out.Task, err)
		}
	})
}

// SetEnabledAsync enables or disables a scheduled task on serverID.
func (c *ScheduledTasksController) SetEnabledAsync(serverID, taskID string, enabled bool, onDone func(agentproto.ScheduledTask, error)) {
	var out struct {
		Task agentproto.ScheduledTask `json:"task"`
	}
	c.callTaskNodeRPC(serverID, "agent.scheduled_tasks.set_enabled", 8*time.Second,
		agentproto.ScheduledTaskSetEnabledInput{ID: taskID, Enabled: enabled}, &out, true, func(err error) {
			if onDone != nil {
				onDone(out.Task, err)
			}
		})
}

// DeleteAsync deletes a scheduled task on serverID.
func (c *ScheduledTasksController) DeleteAsync(serverID, taskID string, onDone func(error)) {
	c.callTaskNodeRPC(serverID, "agent.scheduled_tasks.delete", 8*time.Second,
		agentproto.ScheduledTaskDeleteInput{ID: taskID}, nil, true, onDone)
}

// RunNowAsync triggers an immediate run of taskID on serverID.
func (c *ScheduledTasksController) RunNowAsync(serverID, taskID string, onDone func(agentproto.ScheduledTaskRunNowResult, error)) {
	var res agentproto.ScheduledTaskRunNowResult
	c.callTaskNodeRPC(serverID, "agent.scheduled_tasks.run_now", 15*time.Second,
		agentproto.ScheduledTaskRunNowInput{ID: taskID}, &res, true, func(err error) {
			if onDone != nil {
				onDone(res, err)
			}
		})
}

// RotateWebhookTokenAsync rotates taskID's webhook token on serverID.
func (c *ScheduledTasksController) RotateWebhookTokenAsync(serverID, taskID string, onDone func(agentproto.ScheduledTask, error)) {
	var out struct {
		Task agentproto.ScheduledTask `json:"task"`
	}
	c.callTaskNodeRPC(serverID, "agent.scheduled_tasks.rotate_webhook_token", 8*time.Second,
		agentproto.ScheduledTaskRotateWebhookTokenInput{ID: taskID}, &out, true, func(err error) {
			if onDone != nil {
				onDone(out.Task, err)
			}
		})
}

// ListWebhookDeliveriesAsync lists recent webhook deliveries for taskID on serverID.
func (c *ScheduledTasksController) ListWebhookDeliveriesAsync(serverID, taskID string, onDone func(agentproto.ScheduledTaskListWebhookDeliveriesResult, error)) {
	var res agentproto.ScheduledTaskListWebhookDeliveriesResult
	c.callTaskNodeRPC(serverID, "agent.scheduled_tasks.webhook_deliveries.list", 8*time.Second,
		agentproto.ScheduledTaskListWebhookDeliveriesInput{ID: taskID}, &res, false, func(err error) {
			if onDone != nil {
				onDone(res, err)
			}
		})
}

// GetWebhookDeliveryAsync retrieves one webhook delivery payload from serverID.
func (c *ScheduledTasksController) GetWebhookDeliveryAsync(serverID, taskID, deliveryID string, onDone func(agentproto.ScheduledTaskGetWebhookDeliveryResult, error)) {
	var res agentproto.ScheduledTaskGetWebhookDeliveryResult
	c.callTaskNodeRPC(serverID, "agent.scheduled_tasks.webhook_deliveries.get", 8*time.Second,
		agentproto.ScheduledTaskGetWebhookDeliveryInput{ID: taskID, DeliveryID: deliveryID}, &res, false, func(err error) {
			if onDone != nil {
				onDone(res, err)
			}
		})
}

// DeleteWebhookDeliveriesAsync clears matching webhook deliveries on serverID.
func (c *ScheduledTasksController) DeleteWebhookDeliveriesAsync(serverID string, in agentproto.ScheduledTaskDeleteWebhookDeliveriesInput, onDone func(agentproto.ScheduledTaskDeleteWebhookDeliveriesResult, error)) {
	var res agentproto.ScheduledTaskDeleteWebhookDeliveriesResult
	c.callTaskNodeRPC(serverID, "agent.scheduled_tasks.webhook_deliveries.delete", 8*time.Second, in, &res, false, func(err error) {
		if onDone != nil {
			onDone(res, err)
		}
	})
}

// HandleServerEvent decodes and applies an updated scheduled-task list pushed by serverID.
func (c *ScheduledTasksController) HandleServerEvent(serverID string, raw json.RawMessage) bool {
	var res agentproto.ScheduledTaskListResult
	if json.Unmarshal(raw, &res) != nil {
		return false
	}
	c.ApplyList(serverID, res)
	return true
}

// TasksForSession returns scheduled tasks bound to qualifiedSessionID on its owning server.
func (c *ScheduledTasksController) TasksForSession(qualifiedSessionID string) (serverID string, tasks []agentproto.ScheduledTask, tz string) {
	if c == nil || c.host == nil || strings.TrimSpace(qualifiedSessionID) == "" {
		return localServerID, nil, ""
	}
	owner, rawID := c.host.SplitServerEntityID(qualifiedSessionID)
	sid := c.normSID(owner)
	st := c.StateForServer(sid)
	if !st.Loaded && !st.Loading {
		c.RefreshForServerAsync(sid)
	}
	tz = st.TimeZone
	if tz == "" {
		tz = agentproto.ServerLocalTimeZoneName()
	}
	for _, task := range st.Tasks {
		if task.SessionID != "" && task.SessionID == rawID {
			tasks = append(tasks, task)
		}
	}
	return sid, tasks, tz
}

// TaskTitleByID looks up the title of taskID on the server owning qualifiedSessionID.
func (c *ScheduledTasksController) TaskTitleByID(qualifiedSessionID, taskID string) string {
	taskID = strings.TrimSpace(taskID)
	if c == nil || c.host == nil || taskID == "" {
		return ""
	}
	owner, _ := c.host.SplitServerEntityID(qualifiedSessionID)
	sid := c.normSID(owner)
	st := c.StateForServer(sid)
	if !st.Loaded && !st.Loading {
		c.RefreshForServerAsync(sid)
	}
	for _, task := range st.Tasks {
		if task.ID == taskID {
			return strings.TrimSpace(task.Title)
		}
	}
	return ""
}

// OpenSettings navigates Settings to scheduled tasks on serverID, optionally editing editTaskID.
func (c *ScheduledTasksController) OpenSettings(serverID, editTaskID string) {
	if c == nil || c.host == nil {
		return
	}
	sid := c.normSID(serverID)
	var edit *agentproto.ScheduledTask
	if tid := strings.TrimSpace(editTaskID); tid != "" {
		st := c.StateForServer(sid)
		for i := range st.Tasks {
			if st.Tasks[i].ID == tid {
				cp := st.Tasks[i]
				edit = &cp
				break
			}
		}
	}
	c.RefreshForServerAsync(sid)
	c.host.OpenScheduledTasksSettingsUI(sid, edit)
}

// ProjectsOnServer returns active non-creation projects hosted on serverID.
func (c *ScheduledTasksController) ProjectsOnServer(serverID string) []agentproto.Project {
	if c == nil || c.host == nil {
		return nil
	}
	sid := c.normSID(serverID)
	idx := c.host.IndexSnapshot()
	out := make([]agentproto.Project, 0, len(idx.Projects))
	for _, proj := range idx.Projects {
		if proj.IsSystem() || proj.ArchivedAt != nil {
			continue
		}
		owner, _ := c.host.SplitServerEntityID(proj.ID)
		if c.normSID(owner) == sid {
			out = append(out, proj)
		}
	}
	return out
}

// DestinationSessionsForProject returns active chat sessions under rawProjectID on serverID.
func (c *ScheduledTasksController) DestinationSessionsForProject(serverID, rawProjectID string) []agentproto.Session {
	if c == nil || c.host == nil {
		return nil
	}
	qualProjID := c.host.QualifyServerEntityID(serverID, rawProjectID)
	idx := c.host.IndexSnapshot()
	out := make([]agentproto.Session, 0)
	for _, sess := range idx.Sessions {
		if sess.ArchivedAt != nil || sess.IsHiddenChild() || sess.IsCreation() {
			continue
		}
		if sess.ProjectID == qualProjID {
			out = append(out, sess)
		}
	}
	return out
}

// EnsureModelCatalogsAsync triggers missing provider/binary probes needed by scheduled task editors on serverID.
func (c *ScheduledTasksController) EnsureModelCatalogsAsync(serverID string) {
	if c == nil || c.host == nil {
		return
	}
	sid := c.normSID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		return
	}
	c.host.EnsureModelCatalogsAsync(sid)
}
