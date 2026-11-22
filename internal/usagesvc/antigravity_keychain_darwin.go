//go:build darwin

package usagesvc

import (
	"context"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	secSuccess               = int32(0)
	secUnlockStateStatus     = uint32(1 << 0)
	securityFrameworkLibPath = "/System/Library/Frameworks/Security.framework/Security"
)

var (
	keychainInitOnce sync.Once
	keychainInitErr  error
	keychainCallMu   sync.Mutex

	secKeychainCopyDefault               func(keychain *uintptr) int32
	secKeychainGetStatus                 func(keychain uintptr, status *uint32) int32
	secKeychainGetUserInteractionAllowed func(state *uint8) int32
	secKeychainSetUserInteractionAllowed func(state uint8) int32
	secKeychainFindGenericPassword       func(keychainOrArray uintptr, serviceLen uint32, service *byte, accountLen uint32, account *byte, passwordLen *uint32, passwordData *unsafe.Pointer, itemRef *uintptr) int32
	secKeychainItemFreeContent           func(attrList uintptr, data unsafe.Pointer) int32
	cfRelease                            func(cf uintptr)
)

func initSecurityKeychain() error {
	keychainInitOnce.Do(func() {
		secLib, err := purego.Dlopen(securityFrameworkLibPath, purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			keychainInitErr = err
			return
		}
		cfLib, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			keychainInitErr = err
			return
		}
		purego.RegisterLibFunc(&secKeychainCopyDefault, secLib, "SecKeychainCopyDefault")
		purego.RegisterLibFunc(&secKeychainGetStatus, secLib, "SecKeychainGetStatus")
		purego.RegisterLibFunc(&secKeychainGetUserInteractionAllowed, secLib, "SecKeychainGetUserInteractionAllowed")
		purego.RegisterLibFunc(&secKeychainSetUserInteractionAllowed, secLib, "SecKeychainSetUserInteractionAllowed")
		purego.RegisterLibFunc(&secKeychainFindGenericPassword, secLib, "SecKeychainFindGenericPassword")
		purego.RegisterLibFunc(&secKeychainItemFreeContent, secLib, "SecKeychainItemFreeContent")
		purego.RegisterLibFunc(&cfRelease, cfLib, "CFRelease")
	})
	return keychainInitErr
}

// readAntigravityKeychain reads the Antigravity OAuth item from the macOS
// Login Keychain in-process with interactive prompts disabled. Background usage
// scans must never trigger a modal Keychain password dialog or spawn
// `/usr/bin/security` subprocesses.
func readAntigravityKeychain(ctx context.Context) (string, error) {
	return findGenericPasswordNonInteractive(ctx, "gemini", "antigravity")
}

func findGenericPasswordNonInteractive(ctx context.Context, service, account string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if service == "" || account == "" {
		return "", nil
	}
	if err := initSecurityKeychain(); err != nil {
		return "", nil
	}

	keychainCallMu.Lock()
	defer keychainCallMu.Unlock()

	// Skip locked keychains before touching any item.
	var defKC uintptr
	if secKeychainCopyDefault(&defKC) == secSuccess && defKC != 0 {
		defer cfRelease(defKC)
		var kcStatus uint32
		if secKeychainGetStatus(defKC, &kcStatus) == secSuccess && kcStatus&secUnlockStateStatus == 0 {
			return "", nil
		}
	}

	var prevInteraction uint8 = 1
	_ = secKeychainGetUserInteractionAllowed(&prevInteraction)
	_ = secKeychainSetUserInteractionAllowed(0)
	defer func() {
		_ = secKeychainSetUserInteractionAllowed(prevInteraction)
	}()

	svcBytes := []byte(service)
	acctBytes := []byte(account)
	var pwLen uint32
	var pwData unsafe.Pointer
	st := secKeychainFindGenericPassword(
		0,
		uint32(len(svcBytes)), &svcBytes[0],
		uint32(len(acctBytes)), &acctBytes[0],
		&pwLen, &pwData,
		nil,
	)
	if st != secSuccess || pwData == nil {
		return "", nil
	}
	defer secKeychainItemFreeContent(0, pwData)
	if pwLen == 0 {
		return "", nil
	}
	return string(unsafe.Slice((*byte)(pwData), pwLen)), nil
}
