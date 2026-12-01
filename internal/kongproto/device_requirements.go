package kongproto

import (
	"errors"
	"slices"
	"strings"
)

// DeviceRequirements describes an opt-in request to place a task on a matching
// execution device. A nil request leaves the caller's execution device unchanged.
// All specified attributes and labels must match. Capacities are measured in bytes.
type DeviceRequirements struct {
	OS                      string   `json:"os,omitempty"`
	Arch                    string   `json:"arch,omitempty"`
	Model                   string   `json:"model,omitempty"`
	Chip                    string   `json:"chip,omitempty"`
	GPU                     string   `json:"gpu,omitempty"`
	Labels                  []string `json:"labels,omitempty"`
	MinCPUCores             int      `json:"min_cpu_cores,omitempty"`
	MinMemoryBytes          uint64   `json:"min_memory_bytes,omitempty"`
	MinAvailableMemoryBytes uint64   `json:"min_available_memory_bytes,omitempty"`
	MinFreeDiskBytes        uint64   `json:"min_free_disk_bytes,omitempty"`
}

// Normalized returns an independent request in the same units and spelling used
// by device cards. Both the Go OS name darwin and the platform name macOS work.
func (r DeviceRequirements) Normalized() DeviceRequirements {
	r.OS = PlatformSlugForGOOS(r.OS)
	r.Arch = strings.ToLower(strings.TrimSpace(r.Arch))
	r.Model = strings.TrimSpace(r.Model)
	r.Chip = strings.TrimSpace(r.Chip)
	r.GPU = strings.TrimSpace(r.GPU)
	r.Labels = NormalizeDeviceLabels(r.Labels)
	return r
}

func (r DeviceRequirements) Validate() error {
	if r.MinCPUCores < 0 {
		return errors.New("minimum CPU core count must be zero or greater")
	}
	return nil
}

// MatchesCard checks advertised properties before opening any live resource query.
func (r DeviceRequirements) MatchesCard(card NodeCard) bool {
	hw := DeviceHardware{}
	if card.Hardware != nil {
		hw = *card.Hardware
	}
	platform := card.Platform
	if platform == "" {
		platform = card.Capabilities.OS
	}
	matches := func(want, have string) bool { return want == "" || strings.EqualFold(want, have) }
	if !matches(r.OS, PlatformSlugForGOOS(platform)) || !matches(r.Arch, card.Capabilities.Arch) ||
		!matches(r.Model, hw.Model) || !matches(r.Chip, hw.Chip) || !deviceHasGPU(hw.GPU, r.GPU) ||
		hw.CPUCores < r.MinCPUCores || hw.MemoryBytes < r.MinMemoryBytes {
		return false
	}
	for _, label := range r.Labels {
		if !slices.Contains(card.Labels, label) {
			return false
		}
	}
	return true
}

func deviceHasGPU(advertised, requested string) bool {
	if requested == "" {
		return true
	}
	for model := range strings.SplitSeq(advertised, ";") {
		if strings.EqualFold(strings.TrimSpace(model), requested) {
			return true
		}
	}
	return false
}

func (r DeviceRequirements) MatchesResources(sample DeviceResources) bool {
	return sample.WorkspaceAvailable && sample.AvailableMemoryBytes >= r.MinAvailableMemoryBytes &&
		sample.FreeDiskBytes >= r.MinFreeDiskBytes
}
