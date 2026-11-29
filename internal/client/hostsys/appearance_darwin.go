//go:build darwin && !ios

package hostsys

import (
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
)

const cfStringEncodingUTF8 uint32 = 0x08000100

var (
	systemAppearanceOnce      sync.Once
	cfPreferencesCopyValue    func(key, app, user, host uintptr) uintptr
	cfStringCreateWithCString func(allocator uintptr, cStr *byte, encoding uint32) uintptr
	cfStringGetLength         func(s uintptr) int64
	cfStringGetCString        func(s uintptr, buffer *byte, bufferSize int64, encoding uint32) uint8
	cfRelease                 func(ref uintptr)
	cfAnyApplication          uintptr
	cfCurrentUser             uintptr
	cfAnyHost                 uintptr

	systemAppearanceListener atomic.Value // func()
)

func loadSystemAppearance() {
	systemAppearanceOnce.Do(func() {
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&cfPreferencesCopyValue, cf, "CFPreferencesCopyValue")
		purego.RegisterLibFunc(&cfStringCreateWithCString, cf, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&cfStringGetLength, cf, "CFStringGetLength")
		purego.RegisterLibFunc(&cfStringGetCString, cf, "CFStringGetCString")
		purego.RegisterLibFunc(&cfRelease, cf, "CFRelease")
		cfAnyApplication = cfConstant(cf, "kCFPreferencesAnyApplication")
		cfCurrentUser = cfConstant(cf, "kCFPreferencesCurrentUser")
		cfAnyHost = cfConstant(cf, "kCFPreferencesAnyHost")
	})
}

func cfConstant(lib uintptr, name string) uintptr {
	p, err := purego.Dlsym(lib, name)
	if err != nil || p == 0 {
		return 0
	}
	return **(**uintptr)(unsafe.Pointer(&p))
}

func cfString(value string) uintptr {
	if cfStringCreateWithCString == nil {
		return 0
	}
	b := append([]byte(value), 0)
	s := cfStringCreateWithCString(0, &b[0], cfStringEncodingUTF8)
	runtime.KeepAlive(b)
	return s
}

func cfPreferenceString(keyName string) (string, bool) {
	loadSystemAppearance()
	if cfPreferencesCopyValue == nil || cfStringCreateWithCString == nil || cfStringGetLength == nil ||
		cfStringGetCString == nil || cfRelease == nil || cfAnyApplication == 0 || cfCurrentUser == 0 || cfAnyHost == 0 {
		return "", false
	}
	key := cfString(keyName)
	if key == 0 {
		return "", false
	}
	defer cfRelease(key)
	value := cfPreferencesCopyValue(key, cfAnyApplication, cfCurrentUser, cfAnyHost)
	if value == 0 {
		return "", false
	}
	defer cfRelease(value)
	n := cfStringGetLength(value)
	if n <= 0 || n > 64 {
		return "", false
	}
	var buf [64]byte
	if cfStringGetCString(value, &buf[0], int64(len(buf)), cfStringEncodingUTF8) == 0 {
		return "", false
	}
	return strings.TrimRight(string(buf[:n]), "\x00"), true
}

// SystemAppearanceIsDark reads the system-wide AppleInterfaceStyle rather than
// NSApp.effectiveAppearance, which reflects a forced in-app Light/Dark scheme.
func SystemAppearanceIsDark() bool {
	value, ok := cfPreferenceString("AppleInterfaceStyle")
	return ok && strings.EqualFold(strings.TrimSpace(value), "Dark")
}

// ObserveSystemAppearance delivers AppleInterfaceThemeChangedNotification even
// while the app forces its own Light/Dark appearance.
func ObserveSystemAppearance(fn func()) {
	systemAppearanceListener.Store(fn)
	loadSystemAppearance()
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW)
	if err != nil {
		return
	}
	var getCenter func() uintptr
	var addObserver func(center, observer, callback, name, object uintptr, suspension int64)
	purego.RegisterLibFunc(&getCenter, cf, "CFNotificationCenterGetDistributedCenter")
	purego.RegisterLibFunc(&addObserver, cf, "CFNotificationCenterAddObserver")
	name := cfString("AppleInterfaceThemeChangedNotification")
	if name == 0 {
		return
	}
	defer cfRelease(name)
	addObserver(getCenter(), 0, systemAppearanceCallback, name, 0, 4)
}

var systemAppearanceCallback = purego.NewCallback(func(_, _, _, _, _ uintptr) {
	if fn, ok := systemAppearanceListener.Load().(func()); ok && fn != nil {
		fn()
	}
})
