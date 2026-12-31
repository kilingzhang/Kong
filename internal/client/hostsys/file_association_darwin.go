//go:build darwin && !ios

package hostsys

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const (
	// macOS may ask the user before it changes a default app, so the answer can
	// take as long as a person needs to read a dialog.
	defaultAppAnswerWait = 2 * time.Minute
	// Launch Services can report the old app for a moment after the answer.
	defaultAppSettleWait = 3 * time.Second
	defaultAppSettleStep = 100 * time.Millisecond
)

var (
	fileAssocOnce    sync.Once
	fileAssocLoadErr error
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

// SetKongDefaultForExtension asks macOS to open rawExt with the packaged Kong
// app. It blocks until macOS answers, which can include a question to the user,
// so never call it on the UI thread. When the user or macOS keeps another app,
// the returned info names that app and the error is nil.
func SetKongDefaultForExtension(rawExt string) (FileAssociationInfo, error) {
	info, err := InspectFileExtensionDefault(rawExt)
	if err != nil || info.IsKongDefault {
		return info, err
	}
	if !info.CanSetDefault {
		return info, errors.New("setting default opener requires packaged Kong.app")
	}
	if info.UTI == "" {
		return info, fmt.Errorf("cannot resolve content type for .%s", info.Extension)
	}
	answered := make(chan struct{}, 1)
	if err := requestKongAsDefaultApp(info.Extension, func() { answered <- struct{}{} }); err != nil {
		return info, err
	}
	select {
	case <-answered:
	case <-time.After(defaultAppAnswerWait):
	}
	return settledDefaultApp(info.Extension, InspectFileExtensionDefault, defaultAppSettleWait, defaultAppSettleStep)
}

// requestKongAsDefaultApp sends the request and returns at once; onAnswer runs
// on a system queue after macOS has applied or refused it.
func requestKongAsDefaultApp(ext string, onAnswer func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	class := func(name string) objc.ID { return objc.ID(objc.GetClass(name)) }
	sel := objc.RegisterName
	pool := class("NSAutoreleasePool").Send(sel("new"))
	defer pool.Send(sel("drain"))

	appURL := class("NSBundle").Send(sel("mainBundle")).Send(sel("bundleURL"))
	nsExt := class("NSString").Send(sel("stringWithUTF8String:"), ext)
	contentType := class("UTType").Send(sel("typeWithFilenameExtension:"), nsExt)
	ws := class("NSWorkspace").Send(sel("sharedWorkspace"))
	if appURL == 0 || contentType == 0 || ws == 0 {
		return fmt.Errorf("cannot ask macOS to change the default app for .%s", ext)
	}
	// The refusal reason is not needed: reading the default app back tells what
	// macOS decided. AppKit keeps its own reference to the block.
	block := objc.NewBlock(func(_ objc.Block, _ objc.ID) { onAnswer() })
	defer block.Release()
	ws.Send(sel("setDefaultApplicationAtURL:toOpenContentType:completionHandler:"), appURL, contentType, block)
	return nil
}
