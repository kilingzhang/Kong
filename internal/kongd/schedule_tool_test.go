//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
)

// Every argument that schedule_save offers is one it reads, down to the parts
// of a webhook. The save refuses what it does not know.
func TestScheduleSaveSchemaIsReadInFull(t *testing.T) {
	var sample func(schema map[string]any) any
	sample = func(schema map[string]any) any {
		if values, ok := schema["enum"].([]any); ok {
			return values[0]
		}
		switch schema["type"] {
		case "object":
			out := map[string]any{}
			props, _ := schema["properties"].(map[string]any)
			for name, p := range props {
				out[name] = sample(p.(map[string]any))
			}
			return out
		case "array":
			return []any{sample(schema["items"].(map[string]any))}
		case "integer":
			return 1
		case "boolean":
			return false
		}
		return "x"
	}
	var schema map[string]any
	if err := json.Unmarshal(scheduledTaskDeviceSchema(schemaScheduleSave), &schema); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(sample(schema))
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	// The values make no sense together, but each is one the tool knows.
	if _, err := svc.HandleScheduleTaskMCP(context.Background(), "", args); err == nil || strings.Contains(err.Error(), "invalid schedule_save arguments") {
		t.Fatal(err)
	}
}

// An agent has another computer run a task, or keep it, and changes there all
// that it can change here.
func TestAgentsPutSchedulesOnOtherComputers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	agent := p.create(t, ctx, map[string]any{"runtime_mode": agentproto.RuntimeModeWorkspaceWrite})
	type saved struct {
		ID       string `json:"scheduled_task_id"`
		Computer string `json:"computer"`
		RunsOn   string `json:"runs_on"`
		Mode     string `json:"runtime_mode"`
		URL      string `json:"webhook_url"`
	}
	save := func(args map[string]any) (out saved) {
		t.Helper()
		raw, err := p.tool(t, ctx, agent.ID, ctrlmcp.ToolScheduleSave, args)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	hourly := map[string]any{"type": "interval", "every_ms": 3600000}
	root := map[string]any{"type": "root"}

	// It runs there, and its clock is here.
	there := save(map[string]any{"title": "There", "prompt": "check", "schedule": hourly, "server_id": p.project.hostID, "workspace": root})
	if got, ok := p.chat.taskNow(there.ID); !ok || got.UserSelection == nil || got.UserSelection.ServerID != p.project.hostID || there.RunsOn == "" {
		t.Fatalf("saved %+v, told %+v", got, there)
	}
	if run := p.chat.runNow(t, ctx, there.ID); run.LastRunError != "" || run.LastRunSessionHost != p.project.hostID {
		t.Fatalf("run = %+v", run)
	}

	// It is kept there, and goes on in the chat here that made it.
	kept := save(map[string]any{"title": "Kept", "prompt": "check", "schedule": hourly, "keep_on": p.project.hostID, "run_in": "self"})
	got, ok := p.project.taskNow(kept.ID)
	if _, here := p.chat.taskNow(kept.ID); !ok || here || kept.Computer == "" || got.SessionID != agent.ID || got.SessionHost != p.chat.hostID {
		t.Fatalf("saved %+v, told %+v", got, kept)
	}
	// From afar its runs get a chat of their own, back here, in a lower mode.
	save(map[string]any{"scheduled_task_id": kept.ID, "run_in": "none", "server_id": "local", "runtime_mode": "read-only", "workspace": root})
	if got, _ = p.project.taskNow(kept.ID); got.SessionID != "" || got.UserSelection == nil || got.UserSelection.ServerID != p.chat.hostID || got.RuntimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("changed to %+v", got)
	}
	if run := p.project.runNow(t, ctx, kept.ID); run.LastRunError != "" || run.LastRunSessionHost != p.chat.hostID || p.session(t, run.LastRunSessionID).RuntimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("run = %+v", run)
	}
	if raw, err := p.tool(t, ctx, agent.ID, ctrlmcp.ToolScheduleSave, map[string]any{"scheduled_task_id": kept.ID, "runtime_mode": "full-access"}); err == nil {
		t.Fatalf("it gave a task there more than it may itself: %s", raw)
	}

	// A webhook there tells its address and what it got.
	hook := save(map[string]any{"prompt": "handle", "schedule": map[string]any{"type": "webhook"}, "keep_on": p.project.hostID})
	raw, err := p.tool(t, ctx, agent.ID, ctrlmcp.ToolScheduleList, map[string]any{"scheduled_task_id": hook.ID, "deliveries": true})
	if err != nil || hook.URL == "" || !strings.Contains(raw, hook.URL) || !strings.Contains(raw, `"deliveries":[]`) {
		t.Fatalf("listed %s, %v, address %q", raw, err, hook.URL)
	}
	if turned := save(map[string]any{"scheduled_task_id": hook.ID, "rotate_webhook_url": true}); turned.URL == "" || turned.URL == hook.URL {
		t.Fatalf("a new address: %q", turned.URL)
	}
}
