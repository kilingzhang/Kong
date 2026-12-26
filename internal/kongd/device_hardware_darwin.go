//go:build darwin && !ios

package kongd

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"kong/internal/childproc"
	"kong/internal/kongproto"
	"kong/internal/resourcediag"
)

func collectDeviceHardware() kongproto.DeviceHardware {
	model, _ := unix.Sysctl("hw.model")
	chip, _ := unix.Sysctl("machdep.cpu.brand_string")
	cores, _ := unix.SysctlUint32("hw.logicalcpu")
	memory, _ := unix.SysctlUint64("hw.memsize")
	return kongproto.DeviceHardware{Model: strings.TrimSpace(model), Chip: strings.TrimSpace(chip), CPUCores: int(cores), MemoryBytes: memory, GPU: darwinDeviceGPU()}
}

func darwinDeviceGPU() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := childproc.Command(ctx, "/usr/sbin/system_profiler", "SPDisplaysDataType", "-json").Output()
	if err != nil {
		return ""
	}
	var report struct {
		Displays []struct {
			Model string `json:"sppci_model"`
		} `json:"SPDisplaysDataType"`
	}
	if json.Unmarshal(raw, &report) != nil {
		return ""
	}
	var models []string
	for _, display := range report.Displays {
		if model := strings.TrimSpace(display.Model); model != "" {
			models = append(models, model)
		}
	}
	return strings.Join(models, "; ")
}

func deviceAvailableMemory() uint64 {
	return resourcediag.AvailableMemoryBytes()
}
