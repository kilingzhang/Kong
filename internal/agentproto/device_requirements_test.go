package agentproto

import (
	"encoding/json"
	"kong/internal/kongproto"
	"testing"
)

func TestTaskDeviceRequirementsCloneAndRoundTrip(t *testing.T) {
	requirements := &kongproto.DeviceRequirements{Labels: []string{"gpu"}, MinFreeDiskBytes: 1 << 40}
	profile := ExecutionProfile{ServerID: "peer", DeviceRequirements: requirements}
	copyProfile := profile.Clone()
	copyProfile.DeviceRequirements.Labels[0] = "changed"
	if profile.DeviceRequirements.Labels[0] != "gpu" {
		t.Fatal("profile clone aliases requirements")
	}
	task := ScheduledTask{DeviceRequirements: requirements, UserSelection: &profile}
	copyTask := task.Clone()
	copyTask.DeviceRequirements.Labels[0] = "changed"
	copyTask.UserSelection.DeviceRequirements.Labels[0] = "other"
	if task.DeviceRequirements.Labels[0] != "gpu" {
		t.Fatal("task clone aliases requirements")
	}
	for _, request := range []*kongproto.DeviceRequirements{nil, {}, requirements} {
		raw, err := json.Marshal(ScheduledTask{DeviceRequirements: request})
		if err != nil {
			t.Fatal(err)
		}
		var decoded ScheduledTask
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if (decoded.DeviceRequirements == nil) != (request == nil) {
			t.Fatalf("nil and explicit automatic collapsed: %s", raw)
		}
	}
}
