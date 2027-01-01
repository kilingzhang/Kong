package agentchat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

type fakeScheduledTasksHost struct {
	calls       []string
	idx         agentproto.IndexSnapshot
	openedSID   string
	openedTask  string
	catalogSIDs []string
}

func (f *fakeScheduledTasksHost) NormalizeServerID(sid string) string {
	if strings.TrimSpace(sid) == "" {
		return localServerID
	}
	return sid
}
func (f *fakeScheduledTasksHost) SplitServerEntityID(id string) (string, string) {
	if strings.HasPrefix(id, "@") {
		if idx := strings.IndexByte(id, '/'); idx > 0 {
			return strings.TrimPrefix(id[:idx], "@"), id[idx+1:]
		}
	}
	return localServerID, id
}
func (f *fakeScheduledTasksHost) QualifyServerEntityID(sid, raw string) string {
	if sid == localServerID || sid == "" {
		return raw
	}
	return "@" + sid + "/" + raw
}
func (f *fakeScheduledTasksHost) ServerIDForDevice(id string) string { return "host:" + id }
func (f *fakeScheduledTasksHost) HasControlBackendFor(string) bool   { return true }
func (f *fakeScheduledTasksHost) ServerIDs() []string                { return []string{localServerID} }
func (f *fakeScheduledTasksHost) RunAgentRPC(fn func())              { fn() }
func (f *fakeScheduledTasksHost) CallServerNode(_ context.Context, _, method string, _, out any) error {
	f.calls = append(f.calls, method)
	if method == "agent.scheduled_tasks.list" && out != nil {
		b, _ := json.Marshal(agentproto.ScheduledTaskListResult{
			TimeZone: "UTC",
			Tasks: []agentproto.ScheduledTask{{
				ID:        "task-1",
				Title:     "Nightly Audit",
				SessionID: "sess-1",
			}},
		})
		_ = json.Unmarshal(b, out)
	}
	return nil
}
func (f *fakeScheduledTasksHost) PostUIUpdate(fn func()) { fn() }
func (f *fakeScheduledTasksHost) InvalidateAllWindows()  {}
func (f *fakeScheduledTasksHost) OpenScheduledTasksUI(sid, editTask string) {
	f.openedSID = sid
	f.openedTask = editTask
}
func (f *fakeScheduledTasksHost) IndexSnapshot() agentproto.IndexSnapshot { return f.idx }
func (f *fakeScheduledTasksHost) EnsureModelCatalogsAsync(sid string) {
	f.catalogSIDs = append(f.catalogSIDs, sid)
}

func TestScheduledTasksControllerLifecycle(t *testing.T) {
	h := &fakeScheduledTasksHost{
		idx: agentproto.IndexSnapshot{
			Projects: []agentproto.Project{
				{ID: "proj-1", Name: "Kong"},
				{ID: "@host:dev/proj-r", Name: "Remote"},
			},
			Sessions: []agentproto.Session{
				{ID: "sess-1", ProjectID: "proj-1", Title: "Main"},
				{ID: "sess-arch", ProjectID: "proj-1", Title: "Old", ArchivedAt: ptrInt64(1)},
				{ID: "sess-bot", ProjectID: "proj-1", Title: "A Bot's own work", BotID: "b1"},
			},
		},
	}
	ctrl := NewScheduledTasksController(h)

	tasks := ctrl.TasksForSession("sess-1")
	if len(tasks) != 1 || tasks[0].ServerID != localServerID || tasks[0].ID != "task-1" || tasks[0].TimeZone != "UTC" {
		t.Fatalf("unexpected TasksForSession: %+v", tasks)
	}
	if title := ctrl.TaskTitleByID("sess-1", "task-1"); title != "Nightly Audit" {
		t.Fatalf("TaskTitleByID = %q, want Nightly Audit", title)
	}
	if projs := ctrl.ProjectsOnServer(localServerID); len(projs) != 1 || projs[0].ID != "proj-1" {
		t.Fatalf("unexpected ProjectsOnServer: %+v", projs)
	}
	if dests := ctrl.DestinationSessionsForProject("proj-1", ""); len(dests) != 1 || dests[0].ID != "sess-1" {
		t.Fatalf("unexpected DestinationSessionsForProject: %+v", dests)
	}

	ctrl.Open(localServerID, "task-1")
	if h.openedSID != localServerID || h.openedTask != "task-1" {
		t.Fatalf("expected OpenSettings to pass task-1, got sid=%q task=%q", h.openedSID, h.openedTask)
	}
}

// A task here can go on in a chat of another computer: both are found.
func TestScheduledTaskOfAChatElsewhere(t *testing.T) {
	h := &fakeScheduledTasksHost{}
	ctrl := NewScheduledTasksController(h)
	ctrl.ApplyList(localServerID, agentproto.ScheduledTaskListResult{TimeZone: "UTC", Tasks: []agentproto.ScheduledTask{
		{ID: "task-far", Title: "Nightly Audit", SessionID: "sess-1", SessionHost: "mac"},
	}})
	ctrl.ApplyList("host:mac", agentproto.ScheduledTaskListResult{TimeZone: "Europe/Oslo"})
	tasks := ctrl.TasksForSession("@host:mac/sess-1")
	if len(tasks) != 1 || tasks[0].ID != "task-far" || tasks[0].ServerID != localServerID || tasks[0].TimeZone != "UTC" {
		t.Fatalf("tasks of the chat elsewhere: %+v", tasks)
	}
	if tasks := ctrl.TasksForSession("sess-1"); len(tasks) != 0 {
		t.Fatalf("a chat here with the same ID has %+v", tasks)
	}
	if title := ctrl.TaskTitleByID("@host:mac/sess-1", "task-far"); title != "Nightly Audit" {
		t.Fatalf("title = %q", title)
	}
}

func ptrInt64(v int64) *int64 { return &v }

// What changed on a computer while it was away is read once it is back, and a
// list nobody looked at yet is left alone.
func TestScheduledTasksAreReadAgainAfterAReconnect(t *testing.T) {
	c := NewScheduledTasksController(&fakeScheduledTasksHost{})
	c.Reconnected("studio")
	if c.servers["studio"] != nil {
		t.Error("a list nobody asked for was read")
	}
	c.StateForServer("studio").Err = "it did not answer"
	c.Reconnected("studio")
	if st := c.StateForServer("studio"); !st.Loaded || st.Err != "" {
		t.Errorf("after the reconnect: %+v", *st)
	}
}
