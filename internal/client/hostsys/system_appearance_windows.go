//go:build windows

package hostsys

import (
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

const (
	windowsPersonalizeRegPath     = `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`
	windowsRegNotifyChangeLastSet = 0x00000004
)

var (
	systemAppearanceListener  atomic.Value // func()
	systemAppearanceWatchOnce sync.Once
	advapi32DLL               = syscall.NewLazyDLL("advapi32.dll")
	procRegNotifyChangeKeyVal = advapi32DLL.NewProc("RegNotifyChangeKeyValue")
)

func SystemAppearanceIsDark() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, windowsPersonalizeRegPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()

	appsVal, _, appsErr := k.GetIntegerValue("AppsUseLightTheme")
	sysVal, _, sysErr := k.GetIntegerValue("SystemUsesLightTheme")
	return windowsThemeValuesAreDark(appsVal, appsErr == nil, sysVal, sysErr == nil)
}

// ObserveSystemAppearance watches Windows Personalize registry changes via
// RegNotifyChangeKeyValue with zero polling and zero subprocesses.
func ObserveSystemAppearance(fn func()) {
	if fn == nil {
		return
	}
	systemAppearanceListener.Store(fn)
	systemAppearanceWatchOnce.Do(func() {
		go func() {
			k, err := registry.OpenKey(registry.CURRENT_USER, windowsPersonalizeRegPath, registry.NOTIFY|registry.QUERY_VALUE)
			if err != nil {
				return
			}
			defer k.Close()

			last := SystemAppearanceIsDark()
			for {
				r1, _, _ := procRegNotifyChangeKeyVal.Call(
					uintptr(k),
					0, // watchSubtree = FALSE
					windowsRegNotifyChangeLastSet,
					0, // hEvent = NULL
					0, // asynchronous = FALSE
				)
				if r1 != 0 {
					return
				}
				cur := SystemAppearanceIsDark()
				if cur != last {
					last = cur
					if cb, ok := systemAppearanceListener.Load().(func()); ok && cb != nil {
						cb()
					}
				}
			}
		}()
	})
}
