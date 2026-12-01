package kongproto

import (
	"sort"
	"strings"

	"golang.org/x/text/cases"
)

type DeviceHardware struct {
	Model       string `json:"model"`
	Chip        string `json:"chip"`
	GPU         string `json:"gpu"`
	CPUCores    int    `json:"cpu_cores"`
	MemoryBytes uint64 `json:"memory_bytes"`
}

type DeviceResources struct {
	AvailableMemoryBytes uint64 `json:"available_memory_bytes"`
	FreeDiskBytes        uint64 `json:"free_disk_bytes"`
	ActiveTurns          int    `json:"active_turns"`
	WorkspaceAvailable   bool   `json:"workspace_available"`
}

func NormalizeDeviceLabels(labels []string) []string {
	folder := cases.Fold()
	unique := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		if normalized := folder.String(strings.TrimSpace(label)); normalized != "" {
			unique[normalized] = struct{}{}
		}
	}
	if len(unique) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(unique))
	for label := range unique {
		normalized = append(normalized, label)
	}
	sort.Strings(normalized)
	return normalized
}
