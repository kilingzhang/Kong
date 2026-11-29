//go:build darwin && !ios && !android

package kongd

import (
	"context"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"sync"
	"time"
)

type remoteHostPeerVerifier interface {
	VerifyPeerProcess(ctx context.Context, pid int, bundleID, teamID string) (bool, error)
}

// remoteHostSignedLocalUI verifies that a Unix peer is the signed Kong.app UI
// using macOS Security.framework in-process via the native remoteHost backend
// (zero subprocess spawns). Results are cached briefly per PID.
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

	teamID := daemonctl.ExpectedKongTeamID()
	ok := false
	if teamID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		res, err := v.verifier.VerifyPeerProcess(ctx, pid, daemonctl.KongAppBundleID, teamID)
		cancel()
		ok = err == nil && res
	}

	v.mu.Lock()
	if len(v.cache) > 64 {
		v.cache = make(map[int]remoteHostPIDVerdict)
	}
	v.cache[pid] = remoteHostPIDVerdict{ok: ok, expires: now.Add(30 * time.Second)}
	v.mu.Unlock()
	return ok
}

// remoteHostExecutableSignatureMode reports the signature mode when no bundle info
// is available (bare or ad-hoc process).
func remoteHostExecutableSignatureMode() string {
	return "unsigned"
}
