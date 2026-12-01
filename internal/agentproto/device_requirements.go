package agentproto

import (
	"kong/internal/kongproto"
	"slices"
)

func CloneDeviceRequirements(requirements *kongproto.DeviceRequirements) *kongproto.DeviceRequirements {
	if requirements == nil {
		return nil
	}
	cloned := *requirements
	cloned.Labels = slices.Clone(requirements.Labels)
	return &cloned
}
