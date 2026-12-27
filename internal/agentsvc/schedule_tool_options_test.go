//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// listedAgents is a computer directory with one other computer.
type listedAgents struct {
	agents map[string][]string
	models map[string][]agentproto.ModelOption
	away   bool
}

func (l listedAgents) Resolve(ref string) (string, string, bool, error) {
	switch strings.ToLower(ref) {
	case "", "here", "this mac":
		return "here", "This Mac", true, nil
	case "studio", "mac studio":
		return "studio", "Mac Studio", false, nil
	}
	return "", "", false, errors.New("no computer called " + ref + " among the user's devices")
}

func (l listedAgents) Agents(_ context.Context, id string) ([]string, error) {
	if l.away && id != "" {
		return nil, errors.New("away")
	}
	return l.agents[id], nil
}

func (l listedAgents) Models(_ context.Context, _, agent string) ([]agentproto.ModelOption, error) {
	return l.models[agent], nil
}

type scheduleBench struct {
	t      *testing.T
	svc    *Service
	agents *listedAgents
	proj   agentproto.Project
	chat   agentproto.Session
}

func newScheduleBench(t *testing.T, mode string) *scheduleBench {
	t.Helper()
	svc, err := New(Options{StateDir: t.TempDir(), WebhookBaseURLFunc: func() string { return "https://kong.example.test" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	b := &scheduleBench{t: t, svc: svc, agents: &listedAgents{
		agents: map[string][]string{"": {"codex", "grok"}, "studio": {"grok", "kimi"}},
		models: map[string][]agentproto.ModelOption{
			"codex": {{Model: "gpt-big", IsDefault: true, SupportedEfforts: []string{"low", "high"}}, {Model: "gpt-small", SupportedEfforts: []string{"low"}, ServiceTiers: []string{}}},
			"grok":  {{Model: "grok-one", IsDefault: true}},
			"kimi":  {{Model: "kimi-one", IsDefault: true}},
		},
	}}
	svc.SetSessionDirectory(SessionDirectory{Self: "here", Agents: b.agents})
	repo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if b.proj, _, err = svc.AddProject("Demo", repo); err != nil {
		t.Fatal(err)
	}
	b.chat = b.session(b.proj.ID, mode)
	return b
}

func (b *scheduleBench) session(projectID, mode string) agentproto.Session {
	b.t.Helper()
	sess, _, err := b.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: projectID, Title: "Chat", Engine: agentproto.EngineCodex, Model: "gpt-big", ReasoningEffort: "high", RuntimeMode: mode})
	if err != nil {
		b.t.Fatal(err)
	}
	return sess
}

func (b *scheduleBench) try(args string) (mcpScheduledTaskSummary, error) {
	raw, err := b.svc.HandleScheduleTaskMCP(context.Background(), b.chat.ID, json.RawMessage(args))
	var out mcpScheduledTaskSummary
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func (b *scheduleBench) save(args string) (mcpScheduledTaskSummary, agentproto.ScheduledTask) {
	b.t.Helper()
	out, err := b.try(args)
	if err != nil {
		b.t.Fatalf("%s: %v", args, err)
	}
	task, ok := b.svc.findScheduledTask(out.ScheduledTaskID)
	if !ok {
		b.t.Fatalf("%s: not saved", args)
	}
	return out, task
}

func (b *scheduleBench) refused(args, want string) {
	b.t.Helper()
	before := b.svc.ListScheduledTasks().Tasks
	if _, err := b.try(args); err == nil || !strings.Contains(err.Error(), want) {
		b.t.Errorf("%s: %v, want %q", args, err, want)
	}
	if after := b.svc.ListScheduledTasks().Tasks; !reflect.DeepEqual(before, after) {
		b.t.Errorf("%s changed the tasks", args)
	}
}

const hourly = `"prompt":"look","schedule":{"type":"interval","every_ms":3600000}`

// The settings of new chats: agent, model, effort, speed, mode, and folder.
func TestScheduleToolSetsNewChats(t *testing.T) {
	b := newScheduleBench(t, agentproto.RuntimeModeFullAccess)

	_, task := b.save(`{` + hourly + `}`)
	if task.SessionID != b.chat.ID || task.Model != "gpt-big" || task.ReasoningEffort != "high" {
		t.Fatalf("by default %+v", task)
	}
	b.refused(`{"scheduled_task_id":"`+task.ID+`","model":"gpt-small"}`, "keeps its own computer")

	out, task := b.save(`{` + hourly + `,"model":"gpt-small","runtime_mode":"read-only","workspace":{"type":"worktree","base_ref":"next","start_from_origin":false}}`)
	if task.SessionID != "" || task.ThreadMode != agentproto.ScheduledThreadModeNewThread || task.Engine != "codex" || task.Model != "gpt-small" || task.ReasoningEffort != "" ||
		task.RuntimeMode != agentproto.RuntimeModeReadOnly || task.WorkspaceStrategy != (agentproto.ScheduledTaskWorkspaceStrategy{Type: "worktree", BaseRef: "next"}) {
		t.Fatalf("saved %+v", task)
	}
	if out.Agent != "codex" || out.Model != "gpt-small" || out.RuntimeMode != "read-only" || out.Workspace.BaseRef != "next" {
		t.Errorf("told %+v", out)
	}
	at := `{"scheduled_task_id":"` + task.ID + `",`
	if _, got := b.save(at + `"title":"Look"}`); got.Model != "gpt-small" || got.RuntimeMode != "read-only" || got.WorkspaceStrategy != task.WorkspaceStrategy {
		t.Errorf("a rename changed %+v", got)
	}
	if _, got := b.save(at + `"model":"","reasoning_effort":"high","service_tier":"fast"}`); got.Model != "" || got.ReasoningEffort != "high" || got.ServiceTier != "fast" {
		t.Errorf("the default model: %+v", got)
	}
	if _, got := b.save(at + `"model":"gpt-small"}`); got.ReasoningEffort != "" || got.ServiceTier != "" {
		t.Errorf("a model without them kept %+v", got)
	}
	if _, got := b.save(at + `"agent":"grok","workspace":{"type":"existing_worktree","worktree_path":"/tmp/x"}}`); got.Engine != "grok" || got.Model != "" || got.WorkspaceStrategy.WorktreePath != "/tmp/x" {
		t.Errorf("another agent: %+v", got)
	}
	b.refused(at+`"agent":"kimi"}`, "kimi is not installed on this computer, which has codex, grok")
	b.refused(at+`"model":"gpt-big"}`, "it has grok-one")
	b.refused(at+`"runtime_mode":"everything"}`, "unknown runtime_mode")
	b.refused(at+`"workspace":{"type":"cloud"}}`, "unknown workspace type")
	b.refused(at+`"workspace":{"type":"existing_worktree"}}`, "worktree_path")
	b.refused(at+`"bind_to_current_session":true}`, "bind_to_current_session")
}

// Where the runs go: this chat, another one, one of their own, or a new one
// each time, and in which project.
func TestScheduleToolSetsTheChat(t *testing.T) {
	b := newScheduleBench(t, agentproto.RuntimeModeFullAccess)
	proj, _, err := b.svc.AddProject("Other", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, far := b.session(b.proj.ID, agentproto.RuntimeModeFullAccess), b.session(proj.ID, agentproto.RuntimeModeFullAccess)

	_, task := b.save(`{` + hourly + `,"run_in":"none"}`)
	at := `{"scheduled_task_id":"` + task.ID + `",`
	for _, step := range []struct{ args, session, mode string }{
		{`"run_in":"` + other.ID + `"`, other.ID, agentproto.ScheduledThreadModeContinue},
		{`"fresh_session":true`, other.ID, agentproto.ScheduledThreadModeFreshSession},
		{`"fresh_session":false`, other.ID, agentproto.ScheduledThreadModeContinue},
		{`"run_in":"first"`, "", agentproto.ScheduledThreadModeContinue},
		{`"run_in":"self","fresh_session":true`, b.chat.ID, agentproto.ScheduledThreadModeFreshSession},
		{`"project_id":"` + proj.ID + `"`, "", agentproto.ScheduledThreadModeFreshSession},
		{`"run_in":"` + far.ID + `"`, far.ID, agentproto.ScheduledThreadModeContinue},
		{`"run_in":"none"`, "", agentproto.ScheduledThreadModeNewThread},
	} {
		if _, got := b.save(at + step.args + `}`); got.SessionID != step.session || got.ThreadMode != step.mode {
			t.Errorf("%s: session %q, %s", step.args, got.SessionID, got.ThreadMode)
		}
	}
	if _, got := b.save(`{` + hourly + `,"run_in":"` + far.ID + `"}`); got.ProjectID != proj.ID || got.SessionID != far.ID {
		t.Errorf("in a chat of another project: %+v", got)
	}
	b.refused(at+`"run_in":"`+other.ID+`"}`, "different project")
	b.refused(at+`"run_in":"sess-gone"}`, "no longer exists")
	b.refused(at+`"run_in":"none","fresh_session":true}`, "needs a chat")
}

// The computer of the runs, by name.
func TestScheduleToolSetsTheComputer(t *testing.T) {
	b := newScheduleBench(t, agentproto.RuntimeModeFullAccess)
	b.refused(`{`+hourly+`,"server_id":"Mac Studio"}`, "codex is not installed on")
	b.refused(`{`+hourly+`,"server_id":"fridge","agent":"kimi"}`, "session_targets lists them")
	b.refused(`{`+hourly+`,"server_id":"studio","agent":"kimi","device_requirements":{}}`, "give one")

	_, task := b.save(`{` + hourly + `,"server_id":"Mac Studio","agent":"kimi"}`)
	if task.UserSelection == nil || task.UserSelection.ServerID != "studio" || task.Engine != "kimi" || task.SessionID != "" {
		t.Fatalf("saved %+v", task)
	}
	at := `{"scheduled_task_id":"` + task.ID + `",`
	b.refused(at+`"server_id":"this mac"}`, "kimi is not installed")
	b.refused(at+`"keep_on":"studio"}`, "stays on the computer")
	if out, got := b.save(at + `"server_id":"","agent":"grok","model":"grok-one"}`); scheduleRunsOn(got) != "" || got.Model != "grok-one" || out.RunsOn != "" {
		t.Errorf("back here: %+v", got)
	}
	if _, got := b.save(at + `"device_requirements":{"gpu":"any"}}`); got.DeviceRequirements == nil {
		t.Errorf("any computer: %+v", got)
	}
	if _, got := b.save(at + `"server_id":"studio"}`); got.DeviceRequirements != nil || scheduleRunsOn(got) != "studio" || got.Model != "grok-one" {
		t.Errorf("a fixed one again: %+v", got)
	}
	b.agents.away = true
	if out, got := b.save(at + `"agent":"kimi"}`); got.Engine != "kimi" || !strings.Contains(out.Note, "unchecked") {
		t.Errorf("one that is away: %+v, note %q", got, out.Note)
	}
}

// A task never gets more rights than the chat that saves it.
func TestScheduleToolStaysWithinTheCaller(t *testing.T) {
	b := newScheduleBench(t, agentproto.RuntimeModeWorkspaceWrite)
	free := b.session(b.proj.ID, agentproto.RuntimeModeFullAccess)
	b.refused(`{`+hourly+`,"runtime_mode":"full-access"}`, "permission denied")
	b.refused(`{`+hourly+`,"run_in":"`+free.ID+`"}`, "permission denied")
	_, task := b.save(`{` + hourly + `,"run_in":"none"}`)
	b.refused(`{"scheduled_task_id":"`+task.ID+`","runtime_mode":"auto"}`, "permission denied")
	if task.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite {
		t.Errorf("mode %s", task.RuntimeMode)
	}
	hook, err := b.svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{Title: "Hook", Prompt: "go", Enabled: true, ProjectID: b.proj.ID,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeWebhook}, RuntimeMode: agentproto.RuntimeModeFullAccess})
	if err != nil {
		t.Fatal(err)
	}
	// Its address would let a caller start what it may not run.
	raw, err := b.svc.HandleListScheduledTasksMCP(context.Background(), b.chat.ID, json.RawMessage(`{"scheduled_task_id":"`+hook.ID+`"}`))
	if err != nil || strings.Contains(string(raw), "/api/hooks/") || !strings.Contains(string(raw), hook.ID) {
		t.Errorf("listed %s, %v", raw, err)
	}
}

// All of a webhook: its checks, its address, and what it got.
func TestScheduleToolSetsWebhooks(t *testing.T) {
	b := newScheduleBench(t, agentproto.RuntimeModeFullAccess)
	out, task := b.save(`{"prompt":"handle {{body.id}}","schedule":{"type":"webhook","signature":{"header":"X-Sig","encoding":"hex","prefix":"v1=","secret":"s3cret"},"max_delivery_age_minutes":30,
		"dedupe":{"replay_key":"{{body.id}}"},"filters":[{"path":"body.action","op":"in","values":["open","close"]}]}}`)
	if out.WebhookURL == "" || out.WebhookSignature != "set" || task.Schedule.Signature == nil || len(task.Schedule.Filters) != 1 || task.Schedule.Dedupe == nil {
		t.Fatalf("saved %+v, told %+v", task.Schedule, out)
	}
	at := `{"scheduled_task_id":"` + task.ID + `",`
	_, got := b.save(at + `"schedule":{"type":"webhook","filters":[]}}`)
	if s := got.Schedule; len(s.Filters) != 0 || s.Signature == nil || *s.Signature != *task.Schedule.Signature || s.Dedupe == nil || s.MaxDeliveryAgeMinutes == nil || !got.Webhook.HasSecret {
		t.Errorf("without filters: %+v", s)
	}
	if _, got = b.save(at + `"schedule":{"type":"webhook","signature":{"secret":"new"}}}`); *got.Schedule.Signature != *task.Schedule.Signature {
		t.Errorf("a new secret changed %+v", got.Schedule.Signature)
	}
	if _, got = b.save(at + `"schedule":{"type":"webhook","clear_signature":true,"max_delivery_age_minutes":0,"dedupe":{}}}`); got.Schedule.Signature != nil || got.Schedule.MaxDeliveryAgeMinutes != nil || got.Schedule.Dedupe != nil {
		t.Errorf("cleared: %+v", got.Schedule)
	}

	list := func(args string) (res struct {
		Tasks      []mcpScheduledTaskSummary                 `json:"tasks"`
		Deliveries []agentproto.ScheduledTaskWebhookDelivery `json:"deliveries"`
	}) {
		t.Helper()
		raw, err := b.svc.HandleListScheduledTasksMCP(context.Background(), b.chat.ID, json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	if got := list(at + `"deliveries":true}`); got.Tasks[0].WebhookURL != out.WebhookURL || len(got.Deliveries) != 0 {
		t.Errorf("listed %+v", got)
	}
	b.svc.schedTasks.mu.Lock()
	for _, id := range []string{"d1", "d2", "d3"} {
		b.svc.schedTasks.deliveries[task.ID] = append(b.svc.schedTasks.deliveries[task.ID], agentproto.ScheduledTaskWebhookDelivery{
			ScheduledTaskWebhookDeliverySummary: agentproto.ScheduledTaskWebhookDeliverySummary{ID: id, TaskID: task.ID, Outcome: agentproto.WebhookOutcomeFiltered}, Body: "body of " + id})
	}
	b.svc.schedTasks.mu.Unlock()
	if got := list(at + `"deliveries":true}`); len(got.Deliveries) != 3 || got.Deliveries[0].Body != "" {
		t.Errorf("deliveries %+v", got.Deliveries)
	}
	if got := list(at + `"delivery_id":"d2"}`); len(got.Deliveries) != 1 || got.Deliveries[0].Body != "body of d2" {
		t.Errorf("one delivery %+v", got.Deliveries)
	}
	b.save(at + `"delete_deliveries":["d2"]}`)
	if got := list(at + `"deliveries":true}`); len(got.Deliveries) != 2 {
		t.Errorf("after deleting one %+v", got.Deliveries)
	}
	turned, _ := b.save(at + `"rotate_webhook_url":true,"delete_deliveries":["*"]}`)
	if turned.WebhookURL == "" || turned.WebhookURL == out.WebhookURL || len(list(at+`"deliveries":true}`).Deliveries) != 0 {
		t.Errorf("a new address: %q, was %q", turned.WebhookURL, out.WebhookURL)
	}
}

// What the editor can save, agents can too: a field that is new in the save
// request needs a place in schedule_save, or a reason to be missing here.
func TestScheduleToolKeepsUpWithTheEditor(t *testing.T) {
	as := map[string]string{
		"id": "scheduled_task_id", "command_id": "client_request_id", "user_selection": "server_id", "session_id": "run_in", "unbind_session": "run_in",
		"thread_mode": "fresh_session", "workspace_strategy": "workspace", "engine": "agent", "issue": "task", "flow": "workflow",
		// Kong fills these in.
		"require_existing": "", "project_host": "", "created_by": "", "creation_source": "",
	}
	names := func(v any) (out []string) {
		for f := range reflect.TypeOf(v).Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			out = append(out, name)
		}
		return out
	}
	takes := names(scheduleTaskMCPInput{})
	for _, name := range names(agentproto.ScheduledTaskUpsertInput{}) {
		want, renamed := as[name]
		if !renamed {
			want = name
		}
		if want != "" && !slices.Contains(takes, want) {
			t.Errorf("schedule_save has no way to set %s", name)
		}
	}
	if got, want := names(scheduleWorkspaceArg{}), names(agentproto.ScheduledTaskWorkspaceStrategy{}); !slices.Equal(got, want) {
		t.Errorf("workspace takes %v, the editor saves %v", got, want)
	}
}
