//go:build darwin && !ios

package hostsys

import (
	"errors"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// launchServicesSession is LaunchServices' kLSDefaultSessionID.
const launchServicesSession int32 = -2

// SetAppName renames this running process in the Dock and the app switcher.
// macOS takes those names from the bundle and offers no public way to change
// them, so this uses LaunchServices' own call; where that is missing the
// process keeps the bundle's name.
func SetAppName(name string) error {
	loadSystemAppearance()
	lib, err := purego.Dlopen("/System/Library/Frameworks/CoreServices.framework/CoreServices", purego.RTLD_NOW)
	if err != nil {
		return err
	}
	getASN, err := purego.Dlsym(lib, "_LSGetCurrentApplicationASN")
	if err != nil {
		return err
	}
	setItem, err := purego.Dlsym(lib, "_LSSetApplicationInformationItem")
	if err != nil {
		return err
	}
	key := cfConstant(lib, "_kLSDisplayNameKey")
	value := cfString(name)
	if key == 0 || value == 0 || cfRelease == nil {
		return errors.New("launch services display name is unavailable")
	}
	defer cfRelease(value)
	asn, _, _ := purego.SyscallN(getASN)
	if asn == 0 {
		return errors.New("process is not registered with launch services")
	}
	session := launchServicesSession
	if status, _, _ := purego.SyscallN(setItem, uintptr(session), asn, key, value, 0); int32(status) != 0 {
		return errors.New("launch services refused the display name")
	}
	return nil
}

// ActivateProcess hands the foreground to another of the user's apps. macOS
// lets only the active app give it away, so call it on the main thread while
// this app is in front.
func ActivateProcess(pid int) bool {
	other := objc.ID(objc.GetClass("NSRunningApplication")).
		Send(objc.RegisterName("runningApplicationWithProcessIdentifier:"), int32(pid))
	if other == 0 {
		return false
	}
	app := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	yield := objc.RegisterName("yieldActivationToApplication:")
	if app != 0 && objc.Send[bool](app, objc.RegisterName("respondsToSelector:"), yield) {
		app.Send(yield, other)
	}
	// NSApplicationActivateAllWindows.
	return objc.Send[bool](other, objc.RegisterName("activateWithOptions:"), uint(1))
}
