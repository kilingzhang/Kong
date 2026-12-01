//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"testing"
)

func TestTaskDeviceSessionCreatePayload(t *testing.T) {
	for _, name := range []string{"ordinary", "automatic", "explicit", "no match"} {
		t.Run(name, func(t *testing.T) {
			for _, variable := range []string{"KONG_SERVER", "KONG_SERVER_SOCK", "KONG_STATE_DIR"} {
				t.Setenv(variable, "")
			}
			calls := 0
			root := t.TempDir()
			service, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), SelectTaskDevice: func(_ context.Context, _ kongproto.DeviceRequirements, cwd string) (string, error) {
				calls++
				if cwd != root {
					t.Fatalf("cwd=%q want %q", cwd, root)
				}
				if name == "no match" {
					return "", errors.New("no compatible device")
				}
				return "peer-selected", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()
			project, _, err := service.AddProject("task", root)
			if err != nil {
				t.Fatal(err)
			}
			root = project.RootPath
			payload := map[string]any{"project_id": project.ID, "engine": "codex", "runtime_mode": "read-only"}
			if name != "ordinary" {
				payload["device_requirements"] = map[string]any{}
			}
			if name == "explicit" {
				payload["user_selection"] = agentproto.ExecutionProfile{Driver: "codex", ProviderInstanceID: "codex:default", ServerID: "peer-explicit"}
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			server := &Server{agent: service}
			result, apiErr := server.handleAgentSessionCreate(context.Background(), nil, raw)
			if name == "no match" {
				if apiErr == nil || len(service.Index().Sessions) != 0 {
					t.Fatalf("expected API failure without session: %s %v", result, apiErr)
				}
				return
			}
			if apiErr != nil {
				t.Fatal(apiErr)
			}
			var response struct {
				Session agentproto.Session `json:"session"`
			}
			if err := json.Unmarshal(result, &response); err != nil {
				t.Fatal(err)
			}
			want, wantCalls := "", 0
			if name == "automatic" {
				want, wantCalls = "peer-selected", 1
			}
			if name == "explicit" {
				want = "peer-explicit"
			}
			if response.Session.UserSelection.ServerID != want || calls != wantCalls || response.Session.RuntimeMode != "read-only" {
				t.Fatalf("session=%+v calls=%d", response.Session, calls)
			}
		})
	}
}

func TestTaskDeviceScheduledToolSchema(t *testing.T) {
	raw := scheduledTaskDeviceSchema(json.RawMessage(`{"type":"object","properties":{"scheduled_task_id":{"type":"string"}},"required":["scheduled_task_id"]}`))
	var schema struct {
		Properties map[string]struct {
			Properties map[string]any `json:"properties"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	fields := schema.Properties["device_requirements"].Properties
	for _, field := range []string{"os", "arch", "model", "chip", "gpu", "labels", "min_cpu_cores", "min_memory_bytes", "min_available_memory_bytes", "min_free_disk_bytes"} {
		if _, ok := fields[field]; !ok {
			t.Fatalf("schema omitted %s", field)
		}
	}
	if len(schema.Required) != 1 || schema.Required[0] != "scheduled_task_id" {
		t.Fatal("schema lost required ID")
	}
}
