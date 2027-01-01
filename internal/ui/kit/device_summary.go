package kit

import (
	"strings"

	"github.com/egoist/mygo/style"

	"kong/internal/kongproto"
)

// DeviceSummary is one of the user's devices as a line outside the Devices
// page says it: its name, its plain status, and its hardware
// (docs/specs/devices.md 3.1, 3.8).
type DeviceSummary struct {
	// ServerID is where requests to the device go.
	ServerID string
	Name     string
	// Badge marks this device's own entry ("This Mac") in a list of
	// devices, empty for the others.
	Badge string
	// Status is the plain status: "Online", "Offline · last seen 2 h ago".
	Status string
	Dot    style.Color
	Online bool
	// Hardware is "Apple M4 Pro · 48 GiB · macOS", empty when unknown.
	Hardware string
}

// DeviceHardwareSummary is a device's chip, memory, and system in one line.
func DeviceHardwareSummary(card *kongproto.NodeCard) string {
	if card == nil {
		return ""
	}
	identity := card.Capabilities.Arch
	if card.Hardware != nil {
		identity = FirstNonEmptyString(card.Hardware.Chip, card.Hardware.Model, identity)
	}
	parts := []string{identity}
	if card.Hardware != nil && card.Hardware.MemoryBytes > 0 {
		parts = append(parts, FormatDeviceMemory(card.Hardware.MemoryBytes))
	}
	parts = append(parts, DeviceOSName(FirstNonEmptyString(card.Capabilities.OS, card.Platform)))
	summary := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			summary = append(summary, part)
		}
	}
	return strings.Join(summary, " · ")
}

// DeviceOSName is a system's name as people write it.
func DeviceOSName(raw string) string {
	s := strings.TrimSpace(raw)
	switch strings.ToLower(s) {
	case "darwin", "macos":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	case "ios":
		return "iOS"
	}
	return s
}
