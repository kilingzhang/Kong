//go:build darwin && !ios && !android

package kongd

import (
	"context"
	"kong/internal/daemonctl"
	"sync/atomic"
	"testing"
)

type fakePeerVerifierBackend struct {
	*fakeRemoteHostBackend
	calls atomic.Int32
	allow map[int]bool
}

func (b *fakePeerVerifierBackend) VerifyPeerProcess(_ context.Context, pid int, bundleID, teamID string) (bool, error) {
	b.calls.Add(1)
	if bundleID != daemonctl.KongAppBundleID || teamID != daemonctl.ExpectedKongTeamID() {
		return false, nil
	}
	return b.allow[pid], nil
}

func TestRemoteHostLocalUIVerifierUsesInProcessBackendAndCaches(t *testing.T) {
	backend := &fakePeerVerifierBackend{
		fakeRemoteHostBackend: &fakeRemoteHostBackend{},
		allow:                 map[int]bool{4242: true},
	}
	v := newRemoteHostLocalUIVerifier(backend)

	if !v.VerifyLocalUI(4242) {
		t.Fatal("signed Kong.app PID should be trusted")
	}
	if !v.VerifyLocalUI(4242) {
		t.Fatal("cached signed Kong.app PID should stay trusted")
	}
	if backend.calls.Load() != 1 {
		t.Fatalf("expected 1 in-process Security.framework check (cached), got %d", backend.calls.Load())
	}
	if v.VerifyLocalUI(9999) {
		t.Fatal("unknown PID must be rejected")
	}
	if v.VerifyLocalUI(0) {
		t.Fatal("non-positive PID must be rejected")
	}
}
