//go:build darwin && !ios && !android

package hostcapsvc

import (
	"context"
	"sync"
	"time"

	"kong/internal/hostcap"
)

const securityCacheTTL = 250 * time.Millisecond

var (
	securityMu      sync.Mutex
	securitySvc     hostcap.Service
	securitySvcErr  error
	securityTried   bool
	securityChecked time.Time
	securityState   hostcap.SecurityState
)

func securityService() (hostcap.Service, error) {
	if !securityTried {
		securityTried = true
		securitySvc, securitySvcErr = hostcap.New()
	}
	return securitySvc, securitySvcErr
}

// Security reports whether the interactive desktop is currently usable. It
// fails closed: if the native probe cannot answer, the desktop counts as
// locked so no pixels or synthetic input leave the Mac. Results are cached
// briefly so a 1s security tick costs one native round trip, not several.
func Security() (screenLocked bool, secureInput bool) {
	securityMu.Lock()
	defer securityMu.Unlock()
	if !securityChecked.IsZero() && time.Since(securityChecked) < securityCacheTTL {
		return securityState.ScreenLocked, securityState.SecureInput
	}
	svc, err := securityService()
	if err != nil {
		securityChecked = time.Now()
		securityState = hostcap.SecurityState{ScreenLocked: true, SecureInput: true}
		return true, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	st, err := svc.Security(ctx)
	if err != nil {
		st = hostcap.SecurityState{ScreenLocked: true, SecureInput: true}
	}
	securityState = st
	securityChecked = time.Now()
	return st.ScreenLocked, st.SecureInput
}
