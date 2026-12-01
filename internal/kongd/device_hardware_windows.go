//go:build windows

package kongd

import (
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"kong/internal/kongproto"
)

var deviceMemoryStatus = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

type deviceWindowsMemory struct {
	Length, Load     uint32
	Total, Available uint64
	Other            [5]uint64
}

func readDeviceWindowsMemory() deviceWindowsMemory {
	var status deviceWindowsMemory
	status.Length = uint32(unsafe.Sizeof(status))
	if err := deviceMemoryStatus.Find(); err != nil {
		return deviceWindowsMemory{}
	}
	result, _, _ := deviceMemoryStatus.Call(uintptr(unsafe.Pointer(&status)))
	if result == 0 {
		return deviceWindowsMemory{}
	}
	return status
}

func deviceRegistryValue(path, name string) string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	value, _, _ := key.GetStringValue(name)
	return strings.TrimSpace(value)
}

func collectDeviceHardware() kongproto.DeviceHardware {
	hardware := kongproto.DeviceHardware{
		Model:    deviceRegistryValue(`HARDWARE\DESCRIPTION\System\BIOS`, "SystemProductName"),
		Chip:     deviceRegistryValue(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString"),
		CPUCores: runtime.NumCPU(), MemoryBytes: readDeviceWindowsMemory().Total,
	}
	const displayClass = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, displayClass, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return hardware
	}
	defer key.Close()
	names, _ := key.ReadSubKeyNames(-1)
	var models []string
	for _, name := range names {
		if model := deviceRegistryValue(displayClass+`\`+name, "DriverDesc"); model != "" {
			models = append(models, model)
		}
	}
	hardware.GPU = strings.Join(models, "; ")
	return hardware
}

func deviceAvailableMemory() uint64 {
	return readDeviceWindowsMemory().Available
}

func deviceFreeDisk(root string) uint64 {
	path, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return 0
	}
	var available uint64
	if windows.GetDiskFreeSpaceEx(path, &available, nil, nil) != nil {
		return 0
	}
	return available
}
