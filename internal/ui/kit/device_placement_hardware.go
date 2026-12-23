package kit

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/locales"
)

func renderDeviceHardwareFilters(c *ui.Context, key string, p Palette, tx locales.Messages, req *kongproto.DeviceRequirements, cards []kongproto.NodeCard, disabled bool) {
	var systems, architectures, models, chips, gpus []string
	coreCounts := []int{2, 4, 8, 16, 32, 64, req.MinCPUCores}
	for _, card := range cards {
		systems = append(systems, kongproto.PlatformSlugForGOOS(FirstNonEmptyString(card.Platform, card.Capabilities.OS)))
		architectures = append(architectures, card.Capabilities.Arch)
		if hw := card.Hardware; hw != nil {
			models = append(models, hw.Model)
			chips = append(chips, hw.Chip)
			for gpu := range strings.SplitSeq(hw.GPU, ";") {
				gpus = append(gpus, strings.TrimSpace(gpu))
			}
			coreCounts = append(coreCounts, hw.CPUCores)
		}
	}
	for _, field := range []struct {
		key, title string
		selected   *string
		values     []string
	}{
		{"os", tx.DeviceAttributeOS(), &req.OS, systems},
		{"arch", tx.DeviceAttributeArch(), &req.Arch, architectures},
		{"model", tx.DeviceAttributeModel(), &req.Model, models},
		{"chip", tx.DeviceAttributeChip(), &req.Chip, chips},
		{"gpu", tx.DeviceAttributeGPU(), &req.GPU, gpus},
	} {
		// Retain a saved filter even when the device that advertised it is offline.
		values := append(field.values, *field.selected)
		slices.Sort(values)
		options := []SelectOption{{Label: tx.DevicePlacementAnyValue()}}
		for _, value := range slices.Compact(values) {
			if value != "" {
				options = append(options, SelectOption{Value: value, Label: value})
			}
		}
		ui.Text(c, field.title).FontSize(FontLabel).TextColor(p.Text)
		SettingsSelect(c.Key(key+"-"+field.key), field.selected, options).FillWidth().Label(field.title).Disabled(disabled)
	}

	slices.Sort(coreCounts)
	options := []SelectOption{{Value: "0", Label: tx.DevicePlacementAny()}}
	for _, count := range slices.Compact(coreCounts) {
		if count > 0 {
			n := strconv.Itoa(count)
			options = append(options, SelectOption{Value: n, Label: n})
		}
	}
	cores := strconv.Itoa(req.MinCPUCores)
	ui.Text(c, tx.DevicePlacementMinCores()).FontSize(FontLabel).TextColor(p.Text)
	SettingsSelect(c.Key(key+"-cores"), &cores, options).FillWidth().Label(tx.DevicePlacementMinCores()).Disabled(disabled).OnChange(func() {
		req.MinCPUCores, _ = strconv.Atoi(cores)
	})
	renderDeviceMemoryMinimum(c, key+"-disk", p, tx.DevicePlacementMinDisk(), tx.DevicePlacementAny(), &req.MinFreeDiskBytes, disabled)
}
