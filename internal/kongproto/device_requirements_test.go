package kongproto

import "testing"

func TestDeviceRequirementsMatchEachAdvertisedAttributeAndAllLabels(t *testing.T) {
	card := NodeCard{Capabilities: NodeCapabilities{OS: "darwin", Arch: "arm64"},
		Hardware: &DeviceHardware{Model: "Mac16,9", Chip: "Apple M4 Pro", GPU: "Virtual Display; Apple M4 Pro", CPUCores: 12, MemoryBytes: 32 << 30},
		Labels:   NormalizeDeviceLabels([]string{"构建", "IOS", " Bench "}),
	}
	req := DeviceRequirements{
		OS: " macOS ", Arch: "ARM64", Model: "mac16,9", Chip: "Apple M4 Pro", GPU: "apple m4 pro",
		Labels: []string{"构建", " iOS ", "IOS"}, MinCPUCores: 12, MinMemoryBytes: 32 << 30,
		MinAvailableMemoryBytes: 4 << 30, MinFreeDiskBytes: 8 << 30,
	}.Normalized()
	if !req.MatchesCard(card) {
		t.Fatal("matching hardware and labels were rejected")
	}
	legacy := NodeCard{Capabilities: card.Capabilities}
	if req.MatchesCard(legacy) || !(DeviceRequirements{OS: "macos"}).MatchesCard(legacy) {
		t.Fatal("a legacy card should satisfy only the attributes it advertises")
	}
	for name, change := range map[string]func(*DeviceRequirements){
		"os": func(r *DeviceRequirements) { r.OS = "linux" }, "arch": func(r *DeviceRequirements) { r.Arch = "amd64" },
		"model": func(r *DeviceRequirements) { r.Model = "Mac mini" }, "chip": func(r *DeviceRequirements) { r.Chip = "Apple M1" },
		"gpu": func(r *DeviceRequirements) { r.GPU = "RTX" }, "cores": func(r *DeviceRequirements) { r.MinCPUCores++ },
		"memory": func(r *DeviceRequirements) { r.MinMemoryBytes++ }, "label": func(r *DeviceRequirements) { r.Labels = []string{"ios", "other"} },
	} {
		t.Run(name, func(t *testing.T) {
			changed := req
			change(&changed)
			if changed.MatchesCard(card) {
				t.Fatal("selected a device missing a required attribute")
			}
		})
	}
	resources := DeviceResources{AvailableMemoryBytes: 4 << 30, FreeDiskBytes: 8 << 30}
	if !req.MatchesResources(resources) {
		t.Fatal("resource threshold should include equality")
	}
	for _, missing := range []DeviceResources{
		{AvailableMemoryBytes: resources.AvailableMemoryBytes},
		{FreeDiskBytes: resources.FreeDiskBytes},
	} {
		if req.MatchesResources(missing) {
			t.Fatal("an unknown required capacity must exclude the device")
		}
	}
}
