//go:build darwin && !ios && !android

package kongd

import (
	"context"
	"sync"
	"time"
)

type hostCapPeerVerifier interface {
	VerifyPeerProcess(ctx context.Context, pid int, bundleID, teamID string) (bool, error)
}

// hostCapSignedLocalUI verifies that a Unix peer is the signed Kong.app UI
// using macOS Security.framework in-process via the native hostcap backend
// (zero subprocess spawns). Results are cached briefly per PID.
type hostCapSignedLocalUI struct {
	mu       sync.Mutex
	cache    map[int]hostCapPIDVerdict
	verifier hostCapPeerVerifier
}

type hostCapPIDVerdict struct {
	ok      bool
	expires time.Time
}

func newHostCapLocalUIVerifier(backend HostCapBackend) HostCapLocalUIVerifier {
	pv, _ := backend.(hostCapPeerVerifier)
	return &hostCapSignedLocalUI{
		cache:    make(map[int]hostCapPIDVerdict),
		verifier: pv,
	}
}

func (v *hostCapSignedLocalUI) VerifyLocalUI(pid int) bool {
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

	teamID := expectedKongTeamID()
	ok := false
	if teamID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		res, err := v.verifier.VerifyPeerProcess(ctx, pid, kongAppBundleID, teamID)
		cancel()
		ok = err == nil && res
	}

	v.mu.Lock()
	if len(v.cache) > 64 {
		v.cache = make(map[int]hostCapPIDVerdict)
	}
	v.cache[pid] = hostCapPIDVerdict{ok: ok, expires: now.Add(30 * time.Second)}
	v.mu.Unlock()
	return ok
}

// hostCapExecutableSignatureMode reports the signature mode when no bundle info
// is available (bare or ad-hoc process).
func hostCapExecutableSignatureMode() string {
	return "unsigned"
}
