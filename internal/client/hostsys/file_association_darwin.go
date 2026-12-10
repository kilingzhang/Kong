//go:build darwin && !ios

package hostsys

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const lsRolesAll uint32 = 0xffffffff

var (
	fileAssocOnce    sync.Once
	fileAssocLoadErr error
	lsSetDefaultRole uintptr
)

func loadFileAssocFrameworks() error {
	fileAssocOnce.Do(func() {
		loadSystemAppearance()
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_LAZY); err != nil {
			fileAssocLoadErr = err
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/UniformTypeIdentifiers.framework/UniformTypeIdentifiers", purego.RTLD_LAZY); err != nil {
			fileAssocLoadErr = err
			return
		}
		cs, err := purego.Dlopen("/System/Library/Frameworks/CoreServices.framework/CoreServices", purego.RTLD_LAZY)
		if err != nil {
			fileAssocLoadErr = err
			return
		}
		sym, err := purego.Dlsym(cs, "LSSetDefaultRoleHandlerForContentType")
		if err != nil {
			fileAssocLoadErr = err
			return
		}
		lsSetDefaultRole = sym
	})
	return fileAssocLoadErr
}

func nsToGoString(id objc.ID) string {
	if id == 0 {
		return ""
	}
	return objc.Send[string](id, objc.RegisterName("UTF8String"))
}

func currentAppBundleIdentity() (bundleID string, canSet bool) {
	class := func(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
	sel := objc.RegisterName
	mainBundle := class("NSBundle").Send(sel("mainBundle"))
	if mainBundle == 0 {
		return "", false
	}
	bundleID = nsToGoString(mainBundle.Send(sel("bundleIdentifier")))
	bundlePath := nsToGoString(mainBundle.Send(sel("bundlePath")))
	return bundleID, bundleID != "" && strings.HasSuffix(strings.ToLower(bundlePath), ".app")
}

// InspectFileExtensionDefault resolves the macOS UTI and current default
// application for rawExt.
func InspectFileExtensionDefault(rawExt string) (FileAssociationInfo, error) {
	ext, err := NormalizeFileExtension(rawExt)
	if err != nil {
		return FileAssociationInfo{}, err
	}
	if err := loadFileAssocFrameworks(); err != nil {
		return FileAssociationInfo{Extension: ext}, err
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	class := func(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
	sel := objc.RegisterName
	pool := class("NSAutoreleasePool").Send(sel("new"))
	defer pool.Send(sel("drain"))

	selfID, canSet := currentAppBundleIdentity()
	info := FileAssociationInfo{
		Extension:     ext,
		CanSetDefault: canSet,
	}

	nsExt := class("NSString").Send(sel("stringWithUTF8String:"), ext)
	if nsExt == 0 {
		return info, errors.New("failed to allocate extension string")
	}
	ut := class("UTType").Send(sel("typeWithFilenameExtension:"), nsExt)
	if ut == 0 {
		return info, nil
	}
	info.UTI = nsToGoString(ut.Send(sel("identifier")))

	ws := class("NSWorkspace").Send(sel("sharedWorkspace"))
	if ws == 0 {
		return info, nil
	}
	appURL := ws.Send(sel("URLForApplicationToOpenContentType:"), ut)
	if appURL == 0 {
		return info, nil
	}
	appPath := nsToGoString(appURL.Send(sel("path")))
	if appPath != "" {
		fm := class("NSFileManager").Send(sel("defaultManager"))
		if fm != 0 {
			nsPath := class("NSString").Send(sel("stringWithUTF8String:"), appPath)
			info.DefaultAppName = nsToGoString(fm.Send(sel("displayNameAtPath:"), nsPath))
		}
		if info.DefaultAppName == "" {
			info.DefaultAppName = strings.TrimSuffix(filepath.Base(appPath), ".app")
		}
	}
	if bundle := class("NSBundle").Send(sel("bundleWithURL:"), appURL); bundle != 0 {
		info.DefaultBundleID = nsToGoString(bundle.Send(sel("bundleIdentifier")))
	}
	if selfID != "" && info.DefaultBundleID != "" && strings.EqualFold(selfID, info.DefaultBundleID) {
		info.IsKongDefault = true
	}
	return info, nil
}

// SetKongDefaultForExtension sets the packaged Kong app bundle as the macOS
// default handler for rawExt via LaunchServices.
func SetKongDefaultForExtension(rawExt string) (FileAssociationInfo, error) {
	info, err := InspectFileExtensionDefault(rawExt)
	if err != nil {
		return info, err
	}
	selfID, canSet := currentAppBundleIdentity()
	if !canSet || selfID == "" {
		return info, errors.New("setting default opener requires packaged Kong.app")
	}
	if info.UTI == "" {
		return info, fmt.Errorf("cannot resolve content type for .%s", info.Extension)
	}
	if lsSetDefaultRole == 0 || cfRelease == nil {
		return info, errors.New("launch services handler API is unavailable")
	}
	cfUTI := cfString(info.UTI)
	cfSelf := cfString(selfID)
	if cfUTI == 0 || cfSelf == 0 {
		if cfUTI != 0 {
			cfRelease(cfUTI)
		}
		if cfSelf != 0 {
			cfRelease(cfSelf)
		}
		return info, errors.New("failed to allocate CoreFoundation strings")
	}
	defer cfRelease(cfUTI)
	defer cfRelease(cfSelf)

	st, _, _ := purego.SyscallN(lsSetDefaultRole, cfUTI, uintptr(lsRolesAll), cfSelf)
	if int32(st) != 0 {
		return info, fmt.Errorf("launch services status %d", int32(st))
	}
	updated, err := InspectFileExtensionDefault(info.Extension)
	if err != nil {
		return updated, err
	}
	if !updated.IsKongDefault {
		return updated, fmt.Errorf("macOS kept %s as default for .%s; set Kong via Finder Get Info -> Open with -> Change All", nonEmptyAppName(updated.DefaultAppName), updated.Extension)
	}
	return updated, nil
}

func nonEmptyAppName(name string) string {
	if strings.TrimSpace(name) == "" {
		return "the system handler"
	}
	return name
}
