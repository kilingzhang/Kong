//go:build windows

package hostsys

import (
	"errors"
	"log"
	"time"

	"golang.org/x/sys/windows"
)

const singleInstanceAcquireRetryWindow = 2500 * time.Millisecond

// AcquireSingleInstance takes ownership of a per-state-directory Win32 mutex.
// When another instance already owns it, it asks that instance to open its main
// window and returns primary=false so the caller can exit cleanly.
func AcquireSingleInstance(scopeKey string) (guard *SingleInstanceGuard, primary bool, err error) {
	hash := singleInstanceScopeHash(scopeKey)
	mutexName := `Local\KongDesktopApp-` + hash
	namePtr, err := windows.UTF16PtrFromString(mutexName)
	if err != nil {
		return nil, true, err
	}
	sockPath := singleInstanceSocketPath(hash)

	deadline := time.Now().Add(singleInstanceAcquireRetryWindow)
	for {
		h, createErr := windows.CreateMutex(nil, false, namePtr)
		if createErr == nil {
			guard = newPrimarySingleInstanceGuard(sockPath, func() {
				_ = windows.CloseHandle(h)
			})
			return guard, true, nil
		}
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		if !errors.Is(createErr, windows.ERROR_ALREADY_EXISTS) {
			return nil, true, createErr
		}
		if trySignalExistingInstance(sockPath, 300*time.Millisecond) {
			return nil, false, nil
		}
		if !time.Now().Before(deadline) {
			log.Printf("single-instance mutex %s held without activation response; exiting duplicate launch", mutexName)
			return nil, false, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}
