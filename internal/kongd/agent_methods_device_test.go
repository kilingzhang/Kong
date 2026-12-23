//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"testing"
)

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
