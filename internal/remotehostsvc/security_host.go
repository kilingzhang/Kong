//go:build (darwin || windows || linux) && !ios && !android

package remotehostsvc

import (
	"context"
	"sync"
	"time"

	"kong/internal/remotehost"
)

const securityCacheTTL = 250 * time.Millisecond

var (
	securityMu      sync.Mutex
	securitySvc     remotehost.Service
	securitySvcErr  error
	securityTried   bool
	securityChecked time.Time
	securityState   remotehost.SecurityState
)

func setActiveSecurityService(svc remotehost.Service) {
	if svc == nil {
		return
	}
	securityMu.Lock()
	securitySvc = svc
	securitySvcErr = nil
	securityTried = true
	securityMu.Unlock()
}

func clearActiveSecurityService(svc remotehost.Service) {
	securityMu.Lock()
	if securitySvc == svc {
		securitySvc = nil
		securityTried = false
	}
	securityMu.Unlock()
}

func securityService() (remotehost.Service, error) {
	if !securityTried {
		securityTried = true
		securitySvc, securitySvcErr = newPlatformService()
	}
	return securitySvc, securitySvcErr
}

// Security reports passive macOS lock-screen and secure-input status.
// Transient probe errors never falsely report the Mac as locked.
func Security() (screenLocked bool, secureInput bool) {
	securityMu.Lock()
	defer securityMu.Unlock()
	if !securityChecked.IsZero() && time.Since(securityChecked) < securityCacheTTL {
		return securityState.ScreenLocked, securityState.SecureInput
	}
	svc, err := securityService()
	if err != nil {
		securityChecked = time.Now()
		return securityState.ScreenLocked, securityState.SecureInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	st, err := svc.Security(ctx)
	if err == nil {
		securityState = st
	}
	securityChecked = time.Now()
	return securityState.ScreenLocked, securityState.SecureInput
}
