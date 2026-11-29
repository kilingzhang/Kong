//go:build darwin && !ios

package hostsys

import (
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/ebitengine/purego"
)

var (
	metalHUDObjcOnce     sync.Once
	metalHUDObjcGetClass func(name *byte) uintptr
	metalHUDLoaded       atomic.Bool
)

// MetalHUDHardwareSupported reports whether this Mac can show Kong's Metal
// performance overlay. Because Kong draws its own overlay from in-process
// metrics without loading libMTLHud, every desktop GPU (including VirtualMac)
// is supported.
func MetalHUDHardwareSupported() bool {
	return true
}

// MetalHUDLoadedInProcess reports whether libMTLHud has interposed QuartzCore
// in this process. The library registers HUDMTLLayerTracking when it loads,
// and the result is cached once true.
func MetalHUDLoadedInProcess() bool {
	if metalHUDLoaded.Load() {
		return true
	}
	metalHUDObjcOnce.Do(func() {
		if objc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW); err == nil {
			purego.RegisterLibFunc(&metalHUDObjcGetClass, objc, "objc_getClass")
		}
	})
	if metalHUDObjcGetClass == nil {
		return false
	}
	name := append([]byte("HUDMTLLayerTracking"), 0)
	class := metalHUDObjcGetClass(&name[0])
	runtime.KeepAlive(name)
	if class == 0 {
		return false
	}
	metalHUDLoaded.Store(true)
	return true
}
