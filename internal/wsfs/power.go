//go:build !ios && !android

package wsfs

import "sync"

type sleepInhibitor struct {
	mu      sync.Mutex
	refs    int
	release func()
}

var globalSleepInhibitor sleepInhibitor

// acquireHostSleepLock increments the active remote-lease refcount and keeps
// the Workspace Host awake until the returned release function is invoked.
func acquireHostSleepLock(reason string) func() {
	globalSleepInhibitor.mu.Lock()
	globalSleepInhibitor.refs++
	if globalSleepInhibitor.refs == 1 && globalSleepInhibitor.release == nil {
		globalSleepInhibitor.release = startPlatformSleepInhibit(reason)
	}
	globalSleepInhibitor.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			globalSleepInhibitor.mu.Lock()
			if globalSleepInhibitor.refs > 0 {
				globalSleepInhibitor.refs--
			}
			var rel func()
			if globalSleepInhibitor.refs == 0 && globalSleepInhibitor.release != nil {
				rel = globalSleepInhibitor.release
				globalSleepInhibitor.release = nil
			}
			globalSleepInhibitor.mu.Unlock()
			if rel != nil {
				rel()
			}
		})
	}
}
