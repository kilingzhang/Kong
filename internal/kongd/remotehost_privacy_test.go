//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"sync"
	"testing"
)

type privacyFakeBackend struct {
	*fakeRemoteHostBackend
	pmu            sync.Mutex
	mode           kongproto.RemoteHostPrivacyMode
	muted          bool
	setModeCalls   []kongproto.RemoteHostPrivacyMode
	setMuteCalls   []bool
	lockCalls      int
	modeErr        error
	muteErr        error
	supportedModes []kongproto.RemoteHostPrivacyMode
}

func (f *privacyFakeBackend) SetPrivacyMode(_ context.Context, mode kongproto.RemoteHostPrivacyMode) (kongproto.RemoteHostPrivacyState, error) {
	f.pmu.Lock()
	defer f.pmu.Unlock()
	f.setModeCalls = append(f.setModeCalls, mode)
	if f.modeErr != nil {
		return kongproto.RemoteHostPrivacyState{Mode: f.mode, SupportedModes: f.supportedModes}, f.modeErr
	}
	f.mode = mode
	modes := f.supportedModes
	if len(modes) == 0 {
		modes = []kongproto.RemoteHostPrivacyMode{
			kongproto.RemoteHostPrivacyOff,
			kongproto.RemoteHostPrivacyCurtain,
			kongproto.RemoteHostPrivacyScreenOff,
		}
	}
	return kongproto.RemoteHostPrivacyState{
		Mode:           f.mode,
		HostMuted:      f.muted,
		SupportedModes: modes,
	}, nil
}

func (f *privacyFakeBackend) SetHostAudioMute(_ context.Context, muted bool) error {
	f.pmu.Lock()
	defer f.pmu.Unlock()
	f.setMuteCalls = append(f.setMuteCalls, muted)
	if f.muteErr != nil {
		return f.muteErr
	}
	f.muted = muted
	return nil
}

func (f *privacyFakeBackend) LockScreen(context.Context) error {
	f.pmu.Lock()
	defer f.pmu.Unlock()
	f.lockCalls++
	return nil
}

type fakePrivacyGuardHandle struct {
	mu      sync.Mutex
	armed   bool
	armErr  error
	disarms int
	arms    int
	lastRec PrivacyRecoveryRecord
	pid     int
}

func (g *fakePrivacyGuardHandle) EnsureArmed(rec PrivacyRecoveryRecord) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.arms++
	if g.armErr != nil {
		return 0, g.armErr
	}
	g.armed = true
	g.lastRec = rec
	if g.pid == 0 {
		g.pid = 7777
	}
	return g.pid, nil
}

func (g *fakePrivacyGuardHandle) Disarm() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.disarms++
	g.armed = false
	return nil
}

func (g *fakePrivacyGuardHandle) GuardPID() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.armed {
		return 0
	}
	return g.pid
}

func withFakePrivacyGuardProvider(t *testing.T, handle *fakePrivacyGuardHandle, staleCalled *int) {
	t.Helper()
	prev := currentPrivacyGuardProvider()
	RegisterPrivacyGuardProvider(PrivacyGuardProvider{
		NewManager: func(string, kongproto.RemoteHostPrivacyBackend) PrivacyGuardHandle {
			return handle
		},
		RecoverStale: func(context.Context, string, kongproto.RemoteHostPrivacyBackend) error {
			if staleCalled != nil {
				*staleCalled++
			}
			return nil
		},
	})
	t.Cleanup(func() { RegisterPrivacyGuardProvider(prev) })
}

func attachTestPrivacyViewer(t *testing.T, mgr *RemoteHostManager, subj remoteHostSubject) string {
	t.Helper()
	start, err := mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecJPEG,
	})
	if err != nil {
		t.Fatalf("StartCapture failed: %v", err)
	}
	viewer := newRemoteHostViewer(mgr, start.SessionID, subj, nil)
	if err := mgr.AttachViewer(viewer); err != nil {
		t.Fatalf("AttachViewer failed: %v", err)
	}
	mgr.reconcilePrivacyOnSessionChange()
	return start.SessionID
}

func TestRemoteHostPrivacyRecoveryFirstGuardFailure(t *testing.T) {
	handle := &fakePrivacyGuardHandle{armErr: errors.New("pipe spawn blocked")}
	staleCalls := 0
	withFakePrivacyGuardProvider(t, handle, &staleCalls)

	env := &remoteHostTestEnv{
		backend: &fakeRemoteHostBackend{
			displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
		},
		indicator: &fakeIndicator{},
		clock:     newFakeClock(),
		devices:   map[string]kongproto.PairedClientSummary{},
	}
	pBackend := &privacyFakeBackend{fakeRemoteHostBackend: env.backend, mode: kongproto.RemoteHostPrivacyOff}
	mgr, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		ServerUI:  true,
		Env: kongproto.RemoteHostEnvironment{
			Clock:       env.clock.Now,
			Indicator:   env.indicator,
			Confirmer:   fakeConfirmer{allow: true},
			Backend:     pBackend,
			Permissions: fakePermissionChecker{granted: true},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup:    func(string) (kongproto.PairedClientSummary, bool) { return kongproto.PairedClientSummary{}, false },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)

	if staleCalls != 1 {
		t.Fatalf("expected RecoverStale on startup, got %d", staleCalls)
	}

	local := env.localUI(mgr)
	if _, err := mgr.SetPrivacyMode(context.Background(), local, kongproto.RemoteHostPrivacyScreenOff, nil); err == nil {
		t.Fatal("expected SetPrivacyMode to fail when EnsureArmed fails")
	}
	if _, err := mgr.SetHostAudioMute(context.Background(), local, true, nil); err == nil {
		t.Fatal("expected SetHostAudioMute to fail when EnsureArmed fails")
	}
	if len(pBackend.setModeCalls) != 0 || len(pBackend.setMuteCalls) != 0 {
		t.Fatalf("recovery-first violated: backend mutated on guard arm failure (modes=%v mutes=%v)", pBackend.setModeCalls, pBackend.setMuteCalls)
	}
}

func TestRemoteHostPrivacyAuthzAndLeaseConflict(t *testing.T) {
	handle := &fakePrivacyGuardHandle{}
	withFakePrivacyGuardProvider(t, handle, nil)

	env := &remoteHostTestEnv{
		backend: &fakeRemoteHostBackend{
			displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
		},
		indicator: &fakeIndicator{},
		clock:     newFakeClock(),
		devices:   map[string]kongproto.PairedClientSummary{},
	}
	pBackend := &privacyFakeBackend{fakeRemoteHostBackend: env.backend, mode: kongproto.RemoteHostPrivacyOff}
	mgr, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		ServerUI:  true,
		Env: kongproto.RemoteHostEnvironment{
			Clock:       env.clock.Now,
			Indicator:   env.indicator,
			Confirmer:   fakeConfirmer{allow: true},
			Backend:     pBackend,
			Permissions: fakePermissionChecker{granted: true},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup: func(id string) (kongproto.PairedClientSummary, bool) {
			c, ok := env.devices[id]
			return c, ok
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)

	env.addDevice("viewer-1", "iPad Viewer", true, false)
	env.addDevice("ctrl-1", "MacBook Ctrl", true, true)
	env.addDevice("ctrl-2", "iPhone Ctrl", true, true)
	viewer := env.desktop(mgr, "viewer-1")
	ctrl1 := env.desktop(mgr, "ctrl-1")
	ctrl2 := env.desktop(mgr, "ctrl-2")
	unverified := mgr.Subject(kongproto.Principal{Kind: "unknown"})

	if _, err := mgr.PrivacyStatus(unverified); err == nil {
		t.Fatal("unverified caller must be rejected on privacy status")
	}
	if _, err := mgr.PrivacyStatus(viewer); err != nil {
		t.Fatalf("paired viewer must be allowed on privacy status: %v", err)
	}
	if _, err := mgr.SetPrivacyMode(context.Background(), viewer, kongproto.RemoteHostPrivacyCurtain, nil); err == nil {
		t.Fatal("view-only device must not toggle privacy mode")
	}
	if _, err := mgr.SetHostAudioMute(context.Background(), viewer, true, nil); err == nil {
		t.Fatal("view-only device must not toggle host audio mute")
	}

	sid1 := attachTestPrivacyViewer(t, mgr, ctrl1)
	if _, _, err := mgr.ControlAcquire(context.Background(), ctrl1, sid1); err != nil {
		t.Fatalf("ControlAcquire failed: %v", err)
	}

	// ctrl2 cannot toggle privacy while ctrl1 holds the active control lease.
	if _, err := mgr.SetPrivacyMode(context.Background(), ctrl2, kongproto.RemoteHostPrivacyCurtain, nil); err == nil {
		t.Fatal("non-lease controller must be rejected during active control lease")
	}

	// Remote controller cannot persist local auto-privacy defaults.
	persist := true
	if _, err := mgr.SetPrivacyMode(context.Background(), ctrl1, kongproto.RemoteHostPrivacyCurtain, &persist); err == nil {
		t.Fatal("paired controller must not persist host auto privacy defaults")
	}

	st, err := mgr.SetPrivacyMode(context.Background(), ctrl1, kongproto.RemoteHostPrivacyCurtain, nil)
	if err != nil {
		t.Fatalf("controller SetPrivacyMode failed: %v", err)
	}
	if st.Mode != kongproto.RemoteHostPrivacyCurtain || !st.GuardActive || st.GuardPID != 7777 {
		t.Fatalf("unexpected privacy state: %+v", st)
	}

	// Local UI can persist auto settings.
	local := env.localUI(mgr)
	if _, err := mgr.SetPrivacyMode(context.Background(), local, kongproto.RemoteHostPrivacyScreenOff, &persist); err != nil {
		t.Fatalf("local SetPrivacyMode failed: %v", err)
	}
	if _, err := mgr.SetHostAudioMute(context.Background(), local, true, &persist); err != nil {
		t.Fatalf("local SetHostAudioMute failed: %v", err)
	}
	if got := mgr.Settings(); got.PrivacyAutoMode != kongproto.RemoteHostPrivacyScreenOff || !got.MuteHostOnRemote {
		t.Fatalf("expected persisted auto settings, got %+v", got)
	}

	// Verify audit trail captured mutations cleanly.
	recs, err := mgr.AuditRecords(local, 20)
	if err != nil {
		t.Fatal(err)
	}
	rawAudit, _ := json.Marshal(recs)
	if len(recs) == 0 {
		t.Fatalf("expected audit records, got none (%s)", rawAudit)
	}
}

func TestRemoteHostPrivacyMultiViewerRefcountEscapeAndLock(t *testing.T) {
	handle := &fakePrivacyGuardHandle{}
	withFakePrivacyGuardProvider(t, handle, nil)

	env := &remoteHostTestEnv{
		backend: &fakeRemoteHostBackend{
			displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
		},
		indicator: &fakeIndicator{},
		clock:     newFakeClock(),
		devices:   map[string]kongproto.PairedClientSummary{},
	}
	pBackend := &privacyFakeBackend{fakeRemoteHostBackend: env.backend, mode: kongproto.RemoteHostPrivacyOff}
	mgr, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		ServerUI:  true,
		Env: kongproto.RemoteHostEnvironment{
			Clock:       env.clock.Now,
			Indicator:   env.indicator,
			Confirmer:   fakeConfirmer{allow: true},
			Backend:     pBackend,
			Permissions: fakePermissionChecker{granted: true},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup: func(id string) (kongproto.PairedClientSummary, bool) {
			c, ok := env.devices[id]
			return c, ok
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)

	local := env.localUI(mgr)
	if err := mgr.SetSettings(local, kongproto.RemoteHostSettings{
		AllowLocalScreenView: true,
		PrivacyAutoMode:      kongproto.RemoteHostPrivacyCurtain,
		MuteHostOnRemote:     true,
	}); err != nil {
		t.Fatal(err)
	}

	env.addDevice("ctrl-a", "A", true, true)
	env.addDevice("ctrl-b", "B", true, true)
	subjA := env.desktop(mgr, "ctrl-a")
	subjB := env.desktop(mgr, "ctrl-b")

	sidA := attachTestPrivacyViewer(t, mgr, subjA)
	st, err := mgr.PrivacyStatus(local)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != kongproto.RemoteHostPrivacyCurtain || !st.HostMuted || !st.GuardActive {
		t.Fatalf("expected auto curtain + host mute on first viewer attach, got %+v", st)
	}

	// Second viewer joins -> stops first -> remains active (refcount=1).
	sidB := attachTestPrivacyViewer(t, mgr, subjB)
	if err := mgr.StopCapture(subjA, sidA); err != nil {
		t.Fatal(err)
	}
	st, _ = mgr.PrivacyStatus(local)
	if st.Mode != kongproto.RemoteHostPrivacyCurtain || !st.HostMuted {
		t.Fatalf("expected privacy active while second viewer still connected, got %+v", st)
	}

	// Last viewer disconnects -> auto restore + disarm guard.
	if err := mgr.StopCapture(subjB, sidB); err != nil {
		t.Fatal(err)
	}
	st, _ = mgr.PrivacyStatus(local)
	if st.Mode != kongproto.RemoteHostPrivacyOff || st.HostMuted || st.GuardActive {
		t.Fatalf("expected full privacy restore when last viewer disconnected, got %+v", st)
	}

	// Test local escape releases control lease and clears privacy.
	sidC := attachTestPrivacyViewer(t, mgr, subjA)
	leaseID, _, err := mgr.ControlAcquire(context.Background(), subjA, sidC)
	if err != nil || leaseID == "" {
		t.Fatalf("ControlAcquire failed: %v", err)
	}
	mgr.NotifyLocalPrivacyEscape()
	st, _ = mgr.PrivacyStatus(local)
	if st.Mode != kongproto.RemoteHostPrivacyOff || st.HostMuted || st.GuardActive {
		t.Fatalf("expected escape to clear privacy state, got %+v", st)
	}
	if _, leases := mgr.Busy(); leases != 0 {
		t.Fatalf("expected escape to release control leases, got %d", leases)
	}

	// LockScreen must restore privacy before locking.
	if _, err := mgr.SetPrivacyMode(context.Background(), local, kongproto.RemoteHostPrivacyScreenOff, nil); err != nil {
		t.Fatal(err)
	}
	if err := mgr.LockScreen(context.Background(), local); err != nil {
		t.Fatalf("LockScreen failed: %v", err)
	}
	st, _ = mgr.PrivacyStatus(local)
	if st.Mode != kongproto.RemoteHostPrivacyOff || pBackend.lockCalls != 1 {
		t.Fatalf("expected LockScreen to restore privacy before locking, state=%+v lockCalls=%d", st, pBackend.lockCalls)
	}
}

func TestRemoteHostControlSupersedesSameSubjectAndRejectsOtherPeer(t *testing.T) {
	env := &remoteHostTestEnv{
		backend: &fakeRemoteHostBackend{
			displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
		},
		indicator: &fakeIndicator{},
		clock:     newFakeClock(),
		devices:   map[string]kongproto.PairedClientSummary{},
	}
	mgr, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		ServerUI:  true,
		Env: kongproto.RemoteHostEnvironment{
			Clock:       env.clock.Now,
			Indicator:   env.indicator,
			Confirmer:   fakeConfirmer{allow: true},
			Backend:     env.backend,
			Permissions: fakePermissionChecker{granted: true},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup: func(id string) (kongproto.PairedClientSummary, bool) {
			c, ok := env.devices[id]
			return c, ok
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)

	env.addDevice("ctrl-a", "iPhone A", true, true)
	env.addDevice("ctrl-b", "iPhone B", true, true)
	subjA := env.desktop(mgr, "ctrl-a")
	subjB := env.desktop(mgr, "ctrl-b")

	sid1 := attachTestPrivacyViewer(t, mgr, subjA)
	lease1, _, err := mgr.ControlAcquire(context.Background(), subjA, sid1)
	if err != nil || lease1 == "" {
		t.Fatalf("first ControlAcquire failed: %v", err)
	}

	// Opening a fresh stream from the same paired client must supersede its own stale lease.
	sid2 := attachTestPrivacyViewer(t, mgr, subjA)
	lease2, _, err := mgr.ControlAcquire(context.Background(), subjA, sid2)
	if err != nil || lease2 == "" || lease2 == lease1 {
		t.Fatalf("same-subject ControlAcquire should supersede prior lease: lease1=%q lease2=%q err=%v", lease1, lease2, err)
	}
	if _, leases := mgr.Busy(); leases != 1 {
		t.Fatalf("expected exactly 1 active lease after same-subject supersede, got %d", leases)
	}

	// A different paired peer must still hit control_lease_conflict while lease2 is active.
	sidB := attachTestPrivacyViewer(t, mgr, subjB)
	if _, _, err := mgr.ControlAcquire(context.Background(), subjB, sidB); err == nil {
		t.Fatal("expected control_lease_conflict when a different device tries to take control")
	}
}

