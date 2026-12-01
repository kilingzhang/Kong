//go:build !ios && !android

package kongd

import "encoding/json"

func scheduledTaskDeviceSchema(schema json.RawMessage) json.RawMessage {
	var document map[string]any
	if err := json.Unmarshal(schema, &document); err != nil {
		panic(err)
	}
	properties := document["properties"].(map[string]any)
	properties["use_default_device"] = map[string]any{
		"type": "boolean", "description": "Set to true to clear automatic placement for future new sessions and use the task's default device.",
	}
	fields := map[string]any{}
	for _, name := range []string{"os", "arch", "model", "chip", "gpu"} {
		fields[name] = map[string]any{"type": "string"}
	}
	for _, name := range []string{"min_cpu_cores", "min_memory_bytes", "min_available_memory_bytes", "min_free_disk_bytes"} {
		fields[name] = map[string]any{"type": "integer", "minimum": 0}
	}
	fields["labels"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	properties["device_requirements"] = map[string]any{
		"type": "object", "properties": fields, "additionalProperties": false,
		"description": "Opt into automatic device selection for each new session. An empty object permits any matching device. Omit to preserve the default or existing requirements. Bound sessions retain their device; no match fails without local fallback.",
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		panic(err)
	}
	return encoded
}
