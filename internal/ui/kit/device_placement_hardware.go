package kit

import (
	"slices"
	"strconv"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/ui/live"
	"kong/locales"
)

// renderDeviceHardwareFilters asks for a system, a chip and the like, of those
// that the user's devices have.
func renderDeviceHardwareFilters(key string, p Palette, tx locales.Messages, req func() *kongproto.DeviceRequirements, cards func() []kongproto.NodeCard, disabled func() bool) {
	hardware := func(of func(hw *kongproto.DeviceHardware) []string) func(kongproto.NodeCard) []string {
		return func(card kongproto.NodeCard) []string {
			if card.Hardware == nil {
				return nil
			}
			return of(card.Hardware)
		}
	}
	for _, field := range []struct {
		key, title string
		value      func() *string
		of         func(kongproto.NodeCard) []string
	}{
		{"os", tx.DeviceAttributeOS(), func() *string { return &req().OS }, func(card kongproto.NodeCard) []string {
			return []string{kongproto.PlatformSlugForGOOS(FirstNonEmptyString(card.Platform, card.Capabilities.OS))}
		}},
		{"arch", tx.DeviceAttributeArch(), func() *string { return &req().Arch }, func(card kongproto.NodeCard) []string { return []string{card.Capabilities.Arch} }},
		{"model", tx.DeviceAttributeModel(), func() *string { return &req().Model }, hardware(func(hw *kongproto.DeviceHardware) []string { return []string{hw.Model} })},
		{"chip", tx.DeviceAttributeChip(), func() *string { return &req().Chip }, hardware(func(hw *kongproto.DeviceHardware) []string { return []string{hw.Chip} })},
		{"gpu", tx.DeviceAttributeGPU(), func() *string { return &req().GPU }, hardware(func(hw *kongproto.DeviceHardware) []string { return strings.Split(hw.GPU, ";") })},
	} {
		renderRequirementRow(key+"-"+field.key, p, field.title, live.Field(field.value), func() []SelectOption {
			// A saved filter stays, also when the device that has it is offline.
			values := []string{*field.value()}
			for _, card := range cards() {
				values = append(values, field.of(card)...)
			}
			for i := range values {
				values[i] = strings.TrimSpace(values[i])
			}
			slices.Sort(values)
			options := []SelectOption{{Label: tx.DevicePlacementAnyValue()}}
			for _, value := range slices.Compact(values) {
				if value != "" {
					options = append(options, SelectOption{Value: value, Label: value})
				}
			}
			return options
		}, disabled)
	}

	cores := live.Copy(func() string { return strconv.Itoa(req().MinCPUCores) })
	renderRequirementRow(key+"-cores", p, tx.DevicePlacementMinCores(), cores, func() []SelectOption {
		counts := []int{2, 4, 8, 16, 32, 64, req().MinCPUCores}
		for _, card := range cards() {
			if card.Hardware != nil {
				counts = append(counts, card.Hardware.CPUCores)
			}
		}
		slices.Sort(counts)
		options := []SelectOption{{Value: "0", Label: tx.DevicePlacementAny()}}
		for _, count := range slices.Compact(counts) {
			if count > 0 {
				n := strconv.Itoa(count)
				options = append(options, SelectOption{Value: n, Label: n})
			}
		}
		return options
	}, disabled).OnChange(func() {
		req().MinCPUCores, _ = strconv.Atoi(cores.Peek())
	})
	renderDeviceMemoryMinimum(key+"-disk", p, tx.DevicePlacementMinDisk(), tx.DevicePlacementAny(), func() *uint64 { return &req().MinFreeDiskBytes }, disabled)
}
