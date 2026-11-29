//go:build windows

package kongd

import (
	"context"
	"sync"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

type remoteHostPeerVerifier interface {
	VerifyPeerProcess(ctx context.Context, pid int, bundleID, teamID string) (bool, error)
}

// remoteHostSignedLocalUI verifies that a local AF_UNIX peer belongs to the
// same Windows user account and is a Kong executable via Win32 token/image
// checks (zero subprocess spawns). Results are cached briefly per PID.
type remoteHostSignedLocalUI struct {
	mu       sync.Mutex
	cache    map[int]remoteHostPIDVerdict
	verifier remoteHostPeerVerifier
}

type remoteHostPIDVerdict struct {
	ok      bool
	expires time.Time
}

func newRemoteHostLocalUIVerifier(backend kongproto.RemoteHostBackend) kongproto.RemoteHostLocalUIVerifier {
	pv, _ := backend.(remoteHostPeerVerifier)
	return &remoteHostSignedLocalUI{
		cache:    make(map[int]remoteHostPIDVerdict),
		verifier: pv,
	}
}

func (v *remoteHostSignedLocalUI) VerifyLocalUI(pid int) bool {
	if pid <= 0 || v == nil || v.verifier == nil {
		return false
	}
	now := time.Now()
	v.mu.Lock()
	if verdict, ok := v.cache[pid]; ok && now.Before(verdict.expires) {
		v.mu.Unlock()
		return verdict.ok
	}
	v.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	res, err := v.verifier.VerifyPeerProcess(ctx, pid, daemonctl.KongAppBundleID, "")
	cancel()
	ok := err == nil && res

	v.mu.Lock()
	if len(v.cache) > 64 {
		v.cache = make(map[int]remoteHostPIDVerdict)
	}
	v.cache[pid] = remoteHostPIDVerdict{ok: ok, expires: now.Add(30 * time.Second)}
	v.mu.Unlock()
	return ok
}

func remoteHostExecutableSignatureMode() string {
	return "windows_user"
}
