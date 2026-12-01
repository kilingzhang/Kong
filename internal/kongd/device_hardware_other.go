//go:build !darwin && !linux && !windows

package kongd

import "kong/internal/kongproto"

func collectDeviceHardware() kongproto.DeviceHardware { return kongproto.DeviceHardware{} }
func deviceAvailableMemory() uint64                   { return 0 }
func deviceFreeDisk(string) uint64                    { return 0 }
