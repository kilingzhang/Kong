//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// coverHost is a computer whose screen locks, and that notes when an open
// desktop came out from under the cover.
type coverHost struct {
	*glanceFakeBackend
	env       *remoteHostTestEnv
	hangs     bool // told to lock, it does nothing
	opened    int
	typed     int
	coveredAt kongproto.RemoteHostPrivacyMode   // the cover while the password was typed
	lockedAt  []kongproto.RemoteHostPrivacyMode // the cover while it locked
}

func (h *coverHost) SetPrivacyMode(ctx context.Context, mode kongproto.RemoteHostPrivacyMode) (kongproto.RemoteHostPrivacyState, error) {
	if mode == kongproto.RemoteHostPrivacyOff && h.mode != kongproto.RemoteHostPrivacyOff && !h.env.locked.Load() {
		h.opened++
	}
	return h.glanceFakeBackend.SetPrivacyMode(ctx, mode)
}

func (h *coverHost) LockScreen(ctx context.Context) error {
	err := h.glanceFakeBackend.LockScreen(ctx)
	h.lockedAt = append(h.lockedAt, h.mode)
	if err == nil && !h.hangs {
		h.env.locked.Store(true)
	}
	return err
}

func (h *coverHost) UnlockWithPassword(context.Context, string) error {
	h.typed++
	h.coveredAt = h.mode
	h.env.locked.Store(false)
	return nil
}

// onlyMac skips what needs a computer that can be unlocked from afar without
// Kong's helper.
func onlyMac(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("only a Mac can be unlocked from afar")
	}
}

func newCoverHost(t *testing.T) (*RemoteHostManager, *coverHost) {
	t.Helper()
	host := &coverHost{}
	mgr, env, fake := newGlanceTestManager(t, func(b kongproto.RemoteHostBackend) kongproto.RemoteHostBackend {
		host.glanceFakeBackend = b.(*glanceFakeBackend)
		return host
	})
	host.env, fake.unused = env, time.Hour
	return mgr, host
}

// covered attaches a phone and covers the screen for it.
func (h *coverHost) covered(t *testing.T, mgr *RemoteHostManager) (phone remoteHostSubject, session string) {
	t.Helper()
	phone = h.env.desktop(mgr, "phone")
	session = attachTestPrivacyViewer(t, mgr, phone)
	if st, err := mgr.CoverIfUnused(t.Context(), phone); err != nil || st.Mode != kongproto.RemoteHostPrivacyCurtain {
		t.Fatalf("not covered: %+v, %v", st, err)
	}
	return phone, session
}

func (h *coverHost) wants(t *testing.T, when string, mode kongproto.RemoteHostPrivacyMode, locked bool) {
	t.Helper()
	if h.mode != mode || h.env.locked.Load() != locked {
		t.Fatalf("%s: cover %q and locked %v, want %q and %v", when, h.mode, h.env.locked.Load(), mode, locked)
	}
	if h.opened != 0 {
		t.Fatalf("%s: the cover came off an open desktop", when)
	}
}

// drop breaks the phone's connection.
func drop(mgr *RemoteHostManager, session string) {
	mgr.mu.Lock()
	viewer := mgr.sessions[session].viewer
	mgr.mu.Unlock()
	mgr.DetachViewer(viewer)
}

const (
	testCurtain = kongproto.RemoteHostPrivacyCurtain
	testOff     = kongproto.RemoteHostPrivacyOff
)

func TestTheCoverOutlivesABrokenConnection(t *testing.T) {
	for name, leave := range map[string]func(*testing.T, *RemoteHostManager, remoteHostSubject, string){
		"the connection broke": func(_ *testing.T, mgr *RemoteHostManager, _ remoteHostSubject, session string) { drop(mgr, session) },
		"it changes what it looks at": func(t *testing.T, mgr *RemoteHostManager, phone remoteHostSubject, session string) {
			if err := mgr.StopCapture(phone, session); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			mgr, host := newCoverHost(t)
			phone, session := host.covered(t, mgr)
			leave(t, mgr, phone, session)
			host.wants(t, "right after", testCurtain, false)
			host.env.clock.Advance(remoteHostCoverLinger - time.Second)
			mgr.Reap()
			host.wants(t, "just before the time is up", testCurtain, false)
			attachTestPrivacyViewer(t, mgr, phone)
			host.env.clock.Advance(time.Hour)
			mgr.Reap()
			host.wants(t, "long after the phone was back", testCurtain, false)
		})
	}
}

func TestTheComputerLocksBeforeTheCoverComesOff(t *testing.T) {
	onlyMac(t)
	mgr, host := newCoverHost(t)
	_, session := host.covered(t, mgr)
	drop(mgr, session)
	host.env.clock.Advance(remoteHostCoverLinger)
	mgr.Reap()
	host.wants(t, "after the phone stayed away", testOff, true)
	if len(host.lockedAt) != 1 || host.lockedAt[0] != testCurtain {
		t.Fatalf("locked under %v, want once under the curtain", host.lockedAt)
	}
	if streams, _ := mgr.Busy(); streams != 0 {
		t.Fatal("a screen without a cover still holds up updates")
	}
}

func TestAComputerNobodyCanUnlockFromAfarStaysCovered(t *testing.T) {
	mgr, host := newCoverHost(t)
	mayNotType(mgr)
	phone, session := host.covered(t, mgr)
	if _, err := mgr.SetPrivacyMode(t.Context(), phone, kongproto.RemoteHostPrivacyScreenOff, nil); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetSettings(host.env.localUI(mgr), kongproto.RemoteHostSettings{MuteHostOnRemote: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.SetHostAudioMute(t.Context(), phone, true, nil); err != nil {
		t.Fatal(err)
	}
	drop(mgr, session)
	for range 3 {
		host.env.clock.Advance(time.Hour)
		mgr.Reap()
	}
	// The curtain says how to end it. A dark screen could not.
	host.wants(t, "with nobody watching", testCurtain, false)
	if host.lockCalls != 0 {
		t.Fatal("the computer locked, and its user is shut out of it")
	}
	if host.muted {
		t.Fatal("the computer stayed silent after its viewer left")
	}
	if streams, _ := mgr.Busy(); streams != 1 {
		t.Fatal("an update may stop the server, which locks the computer")
	}

	attachTestPrivacyViewer(t, mgr, phone)
	host.wants(t, "when the phone is back", testCurtain, false)
	if !host.muted {
		t.Fatal("the computer plays aloud although it is to be silent for viewers")
	}

	// Somebody locks it, or it locks after a while: nothing is left to hide.
	if err := mgr.StopAll(host.env.localUI(mgr)); err != nil {
		t.Fatal(err)
	}
	mgr.Reap()
	host.env.locked.Store(true)
	host.env.clock.Advance(remoteHostCoverLinger)
	mgr.Reap()
	host.wants(t, "once it is locked", testOff, true)
}

func TestTheCoverStaysWhenLockingFails(t *testing.T) {
	for name, fail := range map[string]func(*coverHost){
		"it cannot lock":        func(h *coverHost) { h.lockErr = errors.New("no") },
		"it was told, and hung": func(h *coverHost) { h.hangs = true },
	} {
		t.Run(name, func(t *testing.T) {
			mgr, host := newCoverHost(t)
			_, session := host.covered(t, mgr)
			fail(host)
			drop(mgr, session)
			host.env.clock.Advance(remoteHostCoverLinger)
			mgr.Reap()
			host.wants(t, "after the failure", testCurtain, false)
			host.lockErr, host.hangs = nil, false
			mgr.Reap()
			host.wants(t, "at the next look", testOff, true)
		})
	}
}

func TestAStoppingServerLocksACoveredScreen(t *testing.T) {
	mgr, host := newCoverHost(t)
	host.covered(t, mgr)
	mgr.Close()
	host.wants(t, "after the server stopped", testOff, true)
}

func TestLockingFromAfarHidesTheDesktopFirst(t *testing.T) {
	mgr, host := newCoverHost(t)
	phone, _ := host.covered(t, mgr)
	if err := mgr.LockScreen(t.Context(), phone); err != nil {
		t.Fatal(err)
	}
	host.wants(t, "after the phone locked it", testOff, true)
}

func TestLockingOnDisconnectKeepsTheCoverUntilThePhoneStaysAway(t *testing.T) {
	mgr, host := newCoverHost(t)
	mgr.settings.AutoLockOnDisconnect = true
	_, session := host.covered(t, mgr)
	drop(mgr, session)
	host.wants(t, "right after", testCurtain, true)
	host.env.clock.Advance(remoteHostCoverLinger)
	mgr.Reap()
	host.wants(t, "after the phone stayed away", testOff, true)
}

func TestThePersonInControlUncoversWithoutALock(t *testing.T) {
	onlyMac(t)
	mgr, host := newCoverHost(t)
	phone, _ := host.covered(t, mgr)
	if _, err := mgr.SetPrivacyMode(t.Context(), phone, testOff, nil); err != nil {
		t.Fatal(err)
	}
	if host.mode != testOff || host.env.locked.Load() {
		t.Fatalf("cover %q, locked %v", host.mode, host.env.locked.Load())
	}
}

func TestUnlockingFromAfarShowsNoDesktop(t *testing.T) {
	onlyMac(t)
	mgr, host := newCoverHost(t)
	phone := host.env.desktop(mgr, "phone")
	host.env.locked.Store(true)
	res, err := mgr.TryAutoUnlockWithRequest(t.Context(), phone, kongproto.RemoteHostUnlockRequest{Password: "pw", Cover: true})
	if err != nil || !res.Unlocked {
		t.Fatalf("not unlocked: %+v, %v", res, err)
	}
	if host.coveredAt != testCurtain {
		t.Fatal("the desktop showed before the cover was there")
	}
	host.wants(t, "after unlocking", testCurtain, false)

	// The phone asked before its picture came. When none comes, the cover ends
	// like after a viewer.
	host.env.clock.Advance(remoteHostCoverLinger)
	mgr.Reap()
	host.wants(t, "when no picture came", testOff, true)

	if _, err := mgr.TryAutoUnlockWithRequest(t.Context(), phone, kongproto.RemoteHostUnlockRequest{Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	host.wants(t, "for a viewer who asked for no cover", testOff, false)
}

// openedFromAfar is a locked computer that a phone opened without a cover.
func openedFromAfar(t *testing.T) (*RemoteHostManager, *coverHost, remoteHostSubject) {
	mgr, host := newCoverHost(t)
	host.env.locked.Store(true)
	phone := host.env.desktop(mgr, "phone")
	res, err := mgr.TryAutoUnlockWithRequest(t.Context(), phone, kongproto.RemoteHostUnlockRequest{Password: "pw"})
	if err != nil || !res.Unlocked {
		t.Fatalf("not unlocked: %+v, %v", res, err)
	}
	return mgr, host, phone
}

func (h *coverHost) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never happened: %s", what)
		}
	}
}

func TestAMacOpenedFromAfarStaysOpenUntilTheVisitEnds(t *testing.T) {
	mgr, host, phone := openedFromAfar(t)
	session := attachTestPrivacyViewer(t, mgr, phone)
	time.Sleep(100 * time.Millisecond)
	host.wants(t, "during the visit", testOff, false)
	drop(mgr, session)
	mgr.Reap()
	time.Sleep(100 * time.Millisecond)
	host.wants(t, "right after the connection broke", testOff, false)
	host.env.clock.Advance(remoteHostCoverLinger)
	mgr.Reap()
	host.until(t, "found locked, it is left locked", host.env.locked.Load)

	mgr, host, _ = openedFromAfar(t)
	host.env.clock.Advance(remoteHostCoverLinger)
	mgr.Reap()
	host.until(t, "it locks when no picture ever came", host.env.locked.Load)
}

func TestAMacOpenedAtTheComputerStaysOpenAfterTheVisit(t *testing.T) {
	mgr, host, phone := openedFromAfar(t)
	session := attachTestPrivacyViewer(t, mgr, phone)
	host.env.locked.Store(true)
	host.until(t, "Kong lets go of a locked screen", func() bool {
		ps := privacyStateFor(mgr)
		ps.opMu.Lock()
		defer ps.opMu.Unlock()
		return !ps.foundLocked && !ps.guardActive
	})
	time.Sleep(50 * time.Millisecond)
	host.env.locked.Store(false) // somebody types the password there
	drop(mgr, session)
	host.env.clock.Advance(remoteHostCoverLinger)
	mgr.Reap()
	time.Sleep(100 * time.Millisecond)
	host.wants(t, "after the visit", testOff, false)
}

// Only a viewer who asks for it unlocks: a small picture of the screen does not,
// and nobody undoes a lock somebody made on purpose by coming back.
func TestAPictureAloneUnlocksNothing(t *testing.T) {
	mgr, host := newCoverHost(t)
	mgr.unlockState.unlockPassword, mgr.unlockState.unlockPasswordCached = "pw", true
	mgr.settings.AutoUnlockEnabled = true
	host.env.locked.Store(true)
	attachTestPrivacyViewer(t, mgr, host.env.desktop(mgr, "phone"))
	host.wants(t, "with a viewer", testOff, true)
	if host.typed != 0 {
		t.Fatal("the password was typed")
	}
}

func TestAViewerHearsHowTheCoverEnds(t *testing.T) {
	onlyMac(t)
	mgr, _ := newCoverHost(t)
	if st := mgr.withCoverEnd(kongproto.RemoteHostPrivacyState{}); st.Ends != kongproto.RemoteHostCoverLocks {
		t.Fatalf("ends %q, although Kong can open it again", st.Ends)
	}
	mayNotType(mgr)
	if st := mgr.withCoverEnd(kongproto.RemoteHostPrivacyState{}); st.Ends != kongproto.RemoteHostCoverStays {
		t.Fatalf("ends %q, although Kong may not type", st.Ends)
	}
}

// watchOnly may show the screen, but not type.
type watchOnly struct{ fakePermissionChecker }

func (watchOnly) Check(p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return fakePermissionChecker{granted: p != kongproto.RemoteHostPermissionAccessibility}.Check(p)
}

// mayNotType takes the permission away that Kong opens a Mac with.
func mayNotType(mgr *RemoteHostManager) {
	mgr.env.Permissions = watchOnly{}
}

// The guard process locks a computer that Kong opened when Kong crashes, also
// one without a cover.
func TestTheGuardKnowsAComputerThatKongOpened(t *testing.T) {
	onlyMac(t)
	guard := &fakePrivacyGuardHandle{}
	mgr, host := newCoverHost(t)
	withFakePrivacyGuardProvider(t, guard, nil)
	privacyStateFor(mgr).guard = guard
	host.env.locked.Store(true)
	phone := host.env.desktop(mgr, "phone")
	if res, err := mgr.TryAutoUnlockWithRequest(t.Context(), phone, kongproto.RemoteHostUnlockRequest{Password: "pw"}); err != nil || !res.Unlocked {
		t.Fatalf("not unlocked: %+v, %v", res, err)
	}
	if rec, armed := guard.last(); !armed || !rec.FoundLocked {
		t.Fatalf("the guard would leave it open: %+v, armed %v", rec, armed)
	}
	host.env.clock.Advance(remoteHostCoverLinger)
	mgr.Reap()
	host.wants(t, "after the visit", testOff, true)
	if _, armed := guard.last(); armed {
		t.Fatal("the guard still waits after the computer locked")
	}
}
