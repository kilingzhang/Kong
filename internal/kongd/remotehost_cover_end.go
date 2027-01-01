//go:build !ios && !android

package kongd

import (
	"context"
	"runtime"
	"time"

	"kong/internal/kongproto"
)

// How the cover over a computer's own screen ends. It never opens on an
// unlocked desktop by itself: the computer locks first. A computer that could
// not be unlocked again from afar keeps its cover instead, because locking
// would shut its user out until they are back at it. There, Escape pressed
// three times locks it and takes the cover off. Only the person in control may
// take the cover off an open desktop.

const (
	// remoteHostCoverLinger is how long the cover outlasts the last viewer. A
	// device that lost its connection, or that only changes what it looks at,
	// is back before that.
	remoteHostCoverLinger = remoteHostReconnectGrace
	// remoteHostLockSettle is how long a computer may take to lock.
	remoteHostLockSettle = 3 * time.Second
)

// endCoverLocked takes the cover off and gives the computer its sound back,
// after nobody watches any more or before the server stops. The caller holds
// ps.opMu.
func (m *RemoteHostManager) endCoverLocked(ps *remoteHostPrivacyState, closing bool) {
	ps.manualModeSet = false
	ps.manualMuteSet = false
	covered := ps.mode != kongproto.RemoteHostPrivacyOff
	if !covered && !ps.hostMuted && !ps.guardActive && !ps.foundLocked {
		ps.leftAt = time.Time{}
		return
	}
	locked := m.env.IsScreenLocked()
	if !locked && (ps.foundLocked || covered && (closing || m.opensFromAfar())) {
		locked = m.lockComputer()
	}
	target, detail := kongproto.RemoteHostPrivacyOff, "last_viewer_disconnected"
	if closing {
		detail = "manager_closed"
	}
	switch {
	case locked || closing || !covered && !ps.foundLocked:
		ps.leftAt = time.Time{}
		ps.foundLocked = false
	case !covered:
		return // the next look, at Reap, tries again
	default:
		// The next look, at Reap, tries again. Words on the curtain say how to
		// end it, which a dark screen cannot.
		target, detail = kongproto.RemoteHostPrivacyCurtain, "kept"
		if ps.mode == target && !ps.hostMuted {
			return
		}
	}
	res := "ok"
	if err := m.applyPrivacyLocked(ps, target, false); err != nil {
		res, detail = "error", err.Error()
	}
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "privacy.auto", PrincipalKind: "system", Target: string(target),
		Result: res, Detail: detail,
	})
}

// applyPrivacyLocked brings the cover and the sound to what is asked. The
// caller holds ps.opMu.
func (m *RemoteHostManager) applyPrivacyLocked(ps *remoteHostPrivacyState, mode kongproto.RemoteHostPrivacyMode, muted bool) error {
	m.mu.Lock()
	stateDir := m.stateDir
	pb := privacyBackendOf(m.env.Backend)
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := ps.applyLocked(ctx, stateDir, pb, currentPrivacyGuardProvider(), mode, muted)
	return err
}

// opensFromAfar reports whether Kong could unlock this computer for a viewer:
// a Mac that lets it type, and Windows once Kong's helper is there.
func (m *RemoteHostManager) opensFromAfar() bool {
	switch runtime.GOOS {
	case "darwin":
		return m.permissionState(kongproto.RemoteHostPermissionAccessibility) == kongproto.RemoteHostPermissionGranted
	case "windows":
		return m.reachesEverywhere()
	}
	return false
}

// lockComputer locks the computer and reports whether it is locked.
func (m *RemoteHostManager) lockComputer() bool {
	m.mu.Lock()
	lb, ok := m.env.Backend.(remoteHostLockScreenBackend)
	m.mu.Unlock()
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteHostLockSettle)
	defer cancel()
	err := lb.LockScreen(ctx)
	rec := kongproto.RemoteHostAuditRecord{Event: "remotehost.lock", PrincipalKind: "system", Result: "ok"}
	if err != nil {
		rec.Result, rec.Detail = "error", err.Error()
	}
	m.audit.Write(rec)
	return err == nil && m.waitLocked(ctx)
}

// waitLocked reports whether a computer that was told to lock did so. One that
// cannot tell counts as locked.
func (m *RemoteHostManager) waitLocked(ctx context.Context) bool {
	return m.env.ScreenLocked == nil ||
		waitUnlocked(ctx, func() bool { return !m.env.ScreenLocked() }, remoteHostLockSettle)
}

// uncoverLockedScreen takes the cover off after somebody locked the computer on
// purpose. The lock hides the desktop from then on.
func (m *RemoteHostManager) uncoverLockedScreen(ctx context.Context) {
	ps := privacyStateFor(m)
	ps.opMu.Lock()
	defer ps.opMu.Unlock()
	if ps.mode == kongproto.RemoteHostPrivacyOff && !ps.hostMuted && !ps.guardActive || !m.waitLocked(ctx) {
		return
	}
	ps.manualModeSet = false
	ps.manualMuteSet = false
	_ = m.applyPrivacyLocked(ps, kongproto.RemoteHostPrivacyOff, false)
}

// coverBeforeUnlock covers a locked screen that opens for somebody who is not
// at it, so that no desktop shows in between. The cover lies under the lock
// screen until then. It stays when unlocking fails: a slow computer may open
// after all.
func (m *RemoteHostManager) coverBeforeUnlock(ctx context.Context, subj remoteHostSubject) {
	if !m.env.IsScreenLocked() {
		return
	}
	ps := privacyStateFor(m)
	m.mu.Lock()
	pb := privacyBackendOf(m.env.Backend)
	m.mu.Unlock()
	ps.opMu.Lock()
	now := ps.snapshotLocked(pb)
	ps.opMu.Unlock()
	mode := coverMode(now.SupportedModes)
	if now.Mode != kongproto.RemoteHostPrivacyOff || mode == "" {
		return
	}
	if _, err := m.SetPrivacyMode(ctx, subj, mode, nil); err != nil {
		return // written down there
	}
	ps.opMu.Lock()
	if ps.lastViewerCount == 0 {
		ps.leftAt = m.now() // its picture may never come
	}
	ps.opMu.Unlock()
}

// withCoverEnd adds how the cover would end to what a viewer hears about it.
func (m *RemoteHostManager) withCoverEnd(st kongproto.RemoteHostPrivacyState) kongproto.RemoteHostPrivacyState {
	st.Ends = kongproto.RemoteHostCoverStays
	if m.opensFromAfar() {
		st.Ends = kongproto.RemoteHostCoverLocks
	}
	return st
}
