//go:build linux && !android

package kongd

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"kong/internal/kongproto"
)

func deviceFileValue(path string) string {
	raw, _ := os.ReadFile(path)
	return strings.TrimSpace(strings.Trim(string(raw), "\x00"))
}

func deviceMemInfo() map[string]uint64 {
	values := make(map[string]uint64)
	for _, line := range strings.Split(deviceFileValue("/proc/meminfo"), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[2] == "kB" {
			value, err := strconv.ParseUint(fields[1], 10, 64)
			if err == nil {
				values[strings.TrimSuffix(fields[0], ":")] = value * 1024
			}
		}
	}
	return values
}

func collectDeviceHardware() kongproto.DeviceHardware {
	hardware := kongproto.DeviceHardware{CPUCores: runtime.NumCPU(), MemoryBytes: deviceMemInfo()["MemTotal"]}
	hardware.Model = deviceFileValue("/sys/class/dmi/id/product_name")
	if hardware.Model == "" {
		hardware.Model = deviceFileValue("/sys/firmware/devicetree/base/model")
	}
	for _, line := range strings.Split(deviceFileValue("/proc/cpuinfo"), "\n") {
		key, value, found := strings.Cut(line, ":")
		if found && (strings.TrimSpace(key) == "model name" || strings.TrimSpace(key) == "Hardware") {
			hardware.Chip = strings.TrimSpace(value)
			break
		}
	}
	paths, _ := filepath.Glob("/sys/class/drm/card[0-9]*/device/uevent")
	models := make(map[string]bool)
	for _, path := range paths {
		for _, line := range strings.Split(deviceFileValue(path), "\n") {
			if value, found := strings.CutPrefix(line, "PCI_ID="); found {
				models[value] = true
			}
		}
	}
	var gpu []string
	for model := range models {
		gpu = append(gpu, model)
	}
	sort.Strings(gpu)
	hardware.GPU = strings.Join(gpu, "; ")
	return hardware
}

func deviceAvailableMemory() uint64 {
	return deviceMemInfo()["MemAvailable"]
}
