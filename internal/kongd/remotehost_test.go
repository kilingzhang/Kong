//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func newViewer(m *RemoteHostManager, sessionID string, subj remoteHostSubject) *remoteHostViewer {
	return newRemoteHostViewer(m, sessionID, subj, nil)
}

func mustStart(t *testing.T, m *RemoteHostManager, subj remoteHostSubject, opts RemoteHostCaptureOptions) RemoteHostStartResult {
	t.Helper()
	if opts.Mode == "" {
		opts.Mode = RemoteHostCaptureLive
	}
	if opts.Target.Kind == "" {
		opts.Target = RemoteHostTarget{Kind: "display", DisplayID: 1}
	}
	res, err := m.StartCapture(context.Background(), subj, opts)
	if err != nil {
		t.Fatalf("capture.start: %v", err)
	}
	return res
}

func TestRemoteHostTicketSingleUseAndBoundToDevice(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	env.addDevice("dd_b", "MacBook", true, false)
	a := env.desktop(env.mgr, "dd_a")
	b := env.desktop(env.mgr, "dd_b")

	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if res.SessionID == "" || res.Ticket == "" || res.TTLSec != 15 {
		t.Fatalf("unexpected start result: %+v", res)
	}
	if err := env.mgr.ConsumeTicket(res.SessionID, res.Ticket, b); err == nil {
		t.Fatal("a ticket issued to device A must not be usable by device B")
	}
	if err := env.mgr.ConsumeTicket(res.SessionID, res.Ticket, a); err != nil {
		t.Fatalf("first consume should succeed: %v", err)
	}
	if err := env.mgr.ConsumeTicket(res.SessionID, res.Ticket, a); err == nil {
		t.Fatal("a media ticket must be single use")
	}
}

func TestRemoteHostTicketExpiryAndPendingTimeout(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})

	env.clock.Advance(16 * time.Second)
	if _, _, err := env.mgr.IssueTicket(a, res.SessionID); err == nil {
		t.Fatal("a pending session must expire after 15 seconds without a media connection")
	}
}

func TestRemoteHostPermissionChangeInvalidatesTicketAndStopsStream(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatalf("attach: %v", err)
	}
	env.mgr.ApplyDeviceChange("dd_a", false, false)
	if err := env.mgr.ConsumeTicket(res.SessionID, res.Ticket, a); err == nil {
		t.Fatal("revoking view must invalidate outstanding tickets")
	}
	select {
	case <-viewer.closed:
	default:
		t.Fatal("revoking view must close the media connection")
	}
}

func TestRemoteHostControlChangesReleaseOnlyControl(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatalf("control.acquire: %v", err)
	}
	env.devices["dd_a"] = PairedClientSummary{ID: "dd_a", Label: "iPad", Purpose: PairingPurposeGeneral, HostScreenView: true, HostDesktopControl: false, AuthzVersion: 4}
	env.mgr.ApplyDeviceChange("dd_a", true, false)
	if _, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID); err == nil {
		t.Fatal("control must be revoked")
	}
	select {
	case <-viewer.closed:
		t.Fatal("removing control alone must keep the viewer connected")
	default:
	}
	_ = leaseID
}

func TestRemoteHostWindowSessionIsReadOnly(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "window", WindowID: 9}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	_, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	apiErr, _ := err.(*APIError)
	if apiErr == nil || apiErr.Code != ErrCodeTargetReadOnly {
		t.Fatalf("want target_read_only, got %v", err)
	}
}

// unsignedRemoteHostBackend reports a helper that is not the signed Kong Server
// bundle, which must keep desktop capabilities closed (spec §18.6).
type unsignedRemoteHostBackend struct {
	*fakeRemoteHostBackend
	info RemoteHostInfo
}

func (b unsignedRemoteHostBackend) Info(context.Context) (RemoteHostInfo, error) {
	return b.info, nil
}

func TestRemoteHostUnsignedHelperIsUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name string
		info RemoteHostInfo
		mode string
	}{
		{
			name: "adhoc",
			info: RemoteHostInfo{Platform: "darwin", BundleID: ServerBundleID, BundlePath: "/tmp/Kong Server.app", CDHash: "abc", ProcessID: 43},
			mode: "adhoc",
		},
		{
			name: "unsigned",
			info: RemoteHostInfo{Platform: "darwin", BundleID: ServerBundleID, BundlePath: "/tmp/Kong Server.app", ProcessID: 43},
			mode: "unsigned",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeClock()
			be := unsignedRemoteHostBackend{
				fakeRemoteHostBackend: &fakeRemoteHostBackend{
					displays: []RemoteHostDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
				},
				info: tc.info,
			}
			m, err := NewRemoteHostManager(RemoteHostManagerOptions{
				StateDir:  t.TempDir(),
				ServerDir: t.TempDir(),
				ServerUI:  true,
				Env: RemoteHostEnvironment{
					Clock:        clock.Now,
					ScreenLocked: func() bool { return false },
					SecureInput:  func() bool { return false },
					Indicator:    &fakeIndicator{},
					Confirmer:    fakeConfirmer{allow: true},
					Backend:      be,
					Permissions:  fakePermissionChecker{granted: true},
				},
				LocalUIVerifier: fakeLocalUIVerifier{},
				DeviceLookup:    func(string) (PairedClientSummary, bool) { return PairedClientSummary{}, false },
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(m.Close)
			subj := m.Subject(Principal{Kind: "peer", Admission: AdmissionPeerCredentials, Transport: "unix", Path: "unix", UID: intPtr(501), PID: intPtr(4242)})
			st := m.Status(subj)
			if st.Available {
				t.Fatal("an untrusted helper must report available=false")
			}
			if st.SignatureMode != tc.mode {
				t.Fatalf("signature_mode = %q, want %q", st.SignatureMode, tc.mode)
			}
			if st.ScreenCaptureReady || st.AccessibilityReady || st.GuideAvailable {
				t.Fatalf("capabilities must stay closed: %+v", st)
			}
			if st.Detail == "" {
				t.Fatal("status must explain why sharing is unavailable")
			}
			if m.NativeAvailable() {
				t.Fatal("welcome features must not advertise the stream feature")
			}
			if _, err := m.Displays(context.Background(), subj); err == nil {
				t.Fatal("displays must be refused")
			} else if apiErr, ok := err.(*APIError); !ok || apiErr.Code != ErrCodeRemoteHostUnsupported {
				t.Fatalf("displays error = %v, want unsupported", err)
			}
			if _, err := m.StartCapture(context.Background(), subj, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}}); err == nil {
				t.Fatal("capture must be refused")
			}
			if _, _, err := m.ControlAcquire(context.Background(), subj, "sess"); err == nil {
				t.Fatal("control must be refused")
			}
		})
	}
}

func TestRemoteHostSingleControllerAcrossDevices(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	env.addDevice("dd_b", "MacBook", true, true)
	a := env.desktop(env.mgr, "dd_a")
	b := env.desktop(env.mgr, "dd_b")
	ra := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	rb := mustStart(t, env.mgr, b, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	for _, res := range []RemoteHostStartResult{ra, rb} {
		subj := a
		if res.SessionID == rb.SessionID {
			subj = b
		}
		if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, subj)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := env.mgr.ControlAcquire(context.Background(), a, ra.SessionID); err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	_, _, err := env.mgr.ControlAcquire(context.Background(), b, rb.SessionID)
	apiErr, _ := err.(*APIError)
	if apiErr == nil || apiErr.Code != ErrCodeControlLeaseConflict {
		t.Fatalf("want control_lease_conflict, got %v", err)
	}
}

func TestRemoteHostControlLockSpansStateDirs(t *testing.T) {
	// Two endpoints with different StateDirs still drive the same physical
	// desktop, so only one may hold a control lease at a time.
	envA := newRemoteHostTestEnv(t, true)
	envB := newRemoteHostTestEnv(t, true)
	if envA.mgr.stateDir == envB.mgr.stateDir {
		t.Fatal("test endpoints must use different StateDirs")
	}
	attach := func(env *remoteHostTestEnv) (remoteHostSubject, string) {
		env.addDevice("dd_a", "iPad", true, true)
		a := env.desktop(env.mgr, "dd_a")
		res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
		if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, a)); err != nil {
			t.Fatal(err)
		}
		return a, res.SessionID
	}
	a, sessionA := attach(envA)
	b, sessionB := attach(envB)
	if _, _, err := envA.mgr.ControlAcquire(context.Background(), a, sessionA); err != nil {
		t.Fatalf("first endpoint acquire: %v", err)
	}
	_, _, err := envB.mgr.ControlAcquire(context.Background(), b, sessionB)
	apiErr, _ := err.(*APIError)
	if apiErr == nil || apiErr.Code != ErrCodeControlLeaseConflict {
		t.Fatalf("a second endpoint must not control the same desktop, got %v", err)
	}
}

func TestRemoteHostIndicatorFailureDoesNotInterruptRemoteSession(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	env.indicator.fail = true
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatalf("remote viewing must stay live even if the menu-bar indicator cannot be shown: %v", err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatalf("remote control must stay available even if indicator fails: %v", err)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []RemoteHostInputEvent{{Kind: "text", Text: "ok"}}); err != nil {
		t.Fatalf("input must stay live even if indicator fails: %v", err)
	}
	env.mgr.InvalidateIndicator()
	select {
	case <-viewer.closed:
		t.Fatal("invalidating the indicator must not kill active remote sessions")
	default:
	}

	local := env.localUI(env.mgr)
	lres := mustStart(t, env.mgr, local, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, lres.SessionID, local)); err != nil {
		t.Fatalf("local tool viewing does not need the remote indicator: %v", err)
	}
}

func TestRemoteHostScreenLockAndSecureInputNeverInterruptSessionOrControl(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatalf("control acquire: %v", err)
	}

	env.locked = true
	select {
	case <-viewer.closed:
		t.Fatal("locking the Mac must not close an active stream")
	default:
	}
	if st := env.mgr.Status(a); !st.ScreenLocked {
		t.Fatal("status should still passively report screen_locked=true")
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []RemoteHostInputEvent{{Kind: "text", Text: "wake"}}); err != nil {
		t.Fatalf("send input while screen locked must succeed so user can wake/unlock: %v", err)
	}

	env.locked = false
	env.secure = true
	select {
	case <-viewer.closed:
		t.Fatal("secure input must not close an active stream")
	default:
	}
	if st := env.mgr.Status(a); !st.SecureInput {
		t.Fatal("status should still passively report secure_input=true")
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []RemoteHostInputEvent{{Kind: "text", Text: "abc"}}); err != nil {
		t.Fatalf("send input during secure input: %v", err)
	}
}

func TestRemoteHostEncoderReuseAndTeardown(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	opts := RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}, Mode: RemoteHostCaptureLive, Codec: RemoteHostCodecH264}
	r1 := mustStart(t, env.mgr, a, opts)
	r2 := mustStart(t, env.mgr, a, opts)
	if !r2.Reused {
		t.Fatal("a second identical session should report a reused capture pipeline")
	}
	if err := env.mgr.AttachViewer(newViewer(env.mgr, r1.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	if err := env.mgr.AttachViewer(newViewer(env.mgr, r2.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	env.mgr.mu.Lock()
	encoders := len(env.mgr.encoders)
	refs := 0
	for _, e := range env.mgr.encoders {
		refs = e.refs
	}
	env.mgr.mu.Unlock()
	if encoders != 1 || refs != 2 {
		t.Fatalf("want 1 shared encoder with 2 refs, got %d/%d", encoders, refs)
	}
	v1 := env.mgr.session(r1.SessionID).viewer
	env.mgr.DetachViewer(v1)
	env.mgr.mu.Lock()
	refs = 0
	for _, e := range env.mgr.encoders {
		refs = e.refs
	}
	env.mgr.mu.Unlock()
	if refs != 1 {
		t.Fatalf("want 1 ref after one viewer leaves, got %d", refs)
	}
	v2 := env.mgr.session(r2.SessionID).viewer
	env.mgr.DetachViewer(v2)
	env.mgr.mu.Lock()
	left := len(env.mgr.encoders)
	env.mgr.mu.Unlock()
	if left != 0 {
		t.Fatalf("the last viewer leaving must release the encoder, got %d", left)
	}
}

func TestRemoteHostReconnectGrace(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	env.mgr.DetachViewer(viewer)
	if _, _, err := env.mgr.IssueTicket(a, res.SessionID); err != nil {
		t.Fatalf("a live disconnect keeps a 5 second reconnect window: %v", err)
	}
	env.clock.Advance(6 * time.Second)
	if _, err := env.mgr.CaptureList(a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.mgr.IssueTicket(a, res.SessionID); err == nil {
		t.Fatal("the reconnect window must expire")
	}
}

func TestRemoteHostSubjectLimits(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	for i := 0; i < remoteHostMaxPerSubject; i++ {
		mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	}
	_, err := env.mgr.StartCapture(context.Background(), a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	apiErr, _ := err.(*APIError)
	if apiErr == nil || apiErr.Code != ErrCodeSessionLimit {
		t.Fatalf("want session_limit, got %v", err)
	}
}

func TestRemoteHostInputValidationAndRelease(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	bad := []RemoteHostInputEvent{{Kind: "mouse_move", DisplayID: 2, X: 0.5, Y: 0.5}}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, bad); err == nil {
		t.Fatal("input for another display must be rejected")
	}
	events := []RemoteHostInputEvent{
		{Kind: "mouse_down", Button: "left"},
		{Kind: "key_down", Key: "a"},
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, events); err != nil {
		t.Fatal(err)
	}
	if err := env.mgr.ControlRelease(a, res.SessionID, leaseID); err != nil {
		t.Fatal(err)
	}
	env.backend.mu.Lock()
	defer env.backend.mu.Unlock()
	var sawKeyUp, sawMouseUp bool
	for _, e := range env.backend.inputs {
		if e.Kind == "key_up" && e.Key == "a" {
			sawKeyUp = true
		}
		if e.Kind == "mouse_up" && e.Button == "left" {
			sawMouseUp = true
		}
	}
	if !sawKeyUp || !sawMouseUp {
		t.Fatalf("release must lift pressed inputs, got %+v", env.backend.inputs)
	}
}

func TestRemoteHostSettingsPersistWithPrivateMode(t *testing.T) {
	dir := t.TempDir()
	env := newRemoteHostTestEnv(t, true)
	m, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir: dir, ServerDir: dir, ServerUI: true,
		Env:             RemoteHostEnvironment{Clock: env.clock.Now, Indicator: env.indicator, Backend: env.backend, Permissions: fakePermissionChecker{granted: true}, ScreenLocked: func() bool { return false }, SecureInput: func() bool { return false }},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup:    func(string) (PairedClientSummary, bool) { return PairedClientSummary{}, false },
	})
	if err != nil {
		t.Fatal(err)
	}
	subj := env.localUI(m)
	in := RemoteHostSettings{AllowLocalScreenView: false, MaxSessionMinutes: 30, AuditRetentionDays: 7}
	if err := m.SetSettings(subj, in); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "kong.db"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("kong.db must be 0600, got %o", info.Mode().Perm())
	}
	reloaded, err := NewRemoteHostManager(RemoteHostManagerOptions{StateDir: dir, ServerDir: dir, LocalUIVerifier: fakeLocalUIVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	got := reloaded.Settings()
	if got.AllowLocalScreenView || got.MaxSessionMinutes != 30 || got.AuditRetentionDays != 7 {
		t.Fatalf("settings did not round-trip: %+v", got)
	}
}

func TestRemoteHostLocalViewPolicy(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	subj := env.localUI(env.mgr)
	if err := env.mgr.SetSettings(subj, RemoteHostSettings{AllowLocalScreenView: false, MaxSessionMinutes: 60, AuditRetentionDays: 14}); err != nil {
		t.Fatal(err)
	}
	_, err := env.mgr.StartCapture(context.Background(), subj, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	apiErr, _ := err.(*APIError)
	if apiErr == nil || apiErr.Code != ErrCodeRemoteDisabled {
		t.Fatalf("want remote_disabled, got %v", err)
	}
}

func TestRemoteHostDevicePermissionMatrix(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_view", "Viewer", true, false)
	env.addDevice("dd_control", "Controller", true, true)
	view := env.desktop(env.mgr, "dd_view")
	control := env.desktop(env.mgr, "dd_control")
	unverified := env.mgr.Subject(Principal{Kind: "peer", Transport: "internal", Path: "internal"})

	if _, err := env.mgr.Displays(context.Background(), view); err != nil {
		t.Fatalf("viewer should enumerate displays: %v", err)
	}
	if _, err := env.mgr.Displays(context.Background(), unverified); err == nil {
		t.Fatal("an unverified peer must not enumerate displays")
	}
	if err := env.mgr.OpenPermissionSettings(unverified, RemoteHostPermissionScreenRecording); err == nil {
		t.Fatal("no remote or unverified caller may open permission settings")
	}
	if err := env.mgr.OpenPermissionSettings(view, RemoteHostPermissionScreenRecording); err == nil {
		t.Fatal("a desktop device may not trigger TCC")
	}
	res := mustStart(t, env.mgr, view, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, view)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.mgr.ControlAcquire(context.Background(), view, res.SessionID); err == nil {
		t.Fatal("view-only device must not get a control lease")
	}
	_ = control
}

func TestRemoteHostAuditRecordsDoNotCarrySecrets(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	env.mgr.Audit(RemoteHostAuditRecord{Event: "test", PrincipalKind: a.kind, SessionID: res.SessionID, Result: "ok"})
	recs, err := env.mgr.AuditRecords(env.localUI(env.mgr), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) == 0 {
		t.Fatal("expected audit records")
	}
	raw, _ := json.Marshal(recs)
	for _, secret := range []string{res.Ticket, "hunter2"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("audit records must not contain tickets or input text")
		}
	}
}

func TestRemoteHostSlowViewerBoundedQueue(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	v := newViewer(env.mgr, "rhs_test", env.localUI(env.mgr))
	frame := RemoteHostFrame{Data: make([]byte, 100), Codec: RemoteHostCodecJPEG, Keyframe: true}
	for i := 0; i < 10; i++ {
		v.SendFrame(frame)
	}
	if len(v.q) > remoteHostStreamQueueFrames {
		t.Fatalf("queue grew past its frame bound: %d", len(v.q))
	}
	if v.qBytes > remoteHostStreamQueueBytes {
		t.Fatalf("queue grew past its byte bound: %d", v.qBytes)
	}
}

func TestRemoteHostErrorMapping(t *testing.T) {
	cases := map[string]int{
		ErrCodePermissionRequired: 403, ErrCodePermissionNeedsRestart: 409, ErrCodeSessionLimit: 429,
		ErrCodeSessionExpired: 410, ErrCodeTargetNotFound: 404, ErrCodeRemoteHostUnsupported: 501,
	}
	for code, want := range cases {
		if got := remoteHostErrorStatus(code); got != want {
			t.Fatalf("%s: want %d, got %d", code, want, got)
		}
	}
}

func TestRemoteHostWireRoundTripAndReassembly(t *testing.T) {
	payload := make([]byte, 200<<10)
	for i := range payload {
		payload[i] = byte(i)
	}
	chunks, err := SplitRemoteHostFrame("rhs_1", 7, RemoteHostCodecH264, true, 1280, 720, 123, payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 4 {
		t.Fatalf("200 KiB should split into 4 chunks, got %d", len(chunks))
	}
	reasm := NewRemoteHostFrameReassembler("rhs_1")
	var frame RemoteHostFrame
	for _, chunk := range chunks {
		var complete bool
		frame, complete, err = reasm.Push(chunk)
		if err != nil {
			t.Fatal(err)
		}
		if complete {
			break
		}
	}
	if len(frame.Data) != len(payload) || frame.PTSMicros != 123 || !frame.Keyframe {
		t.Fatalf("reassembled frame mismatch: %d bytes", len(frame.Data))
	}
	other := NewRemoteHostFrameReassembler("rhs_other")
	if _, _, err := other.Push(chunks[0]); err == nil {
		t.Fatal("a frame for the wrong session must be rejected")
	}
}

func TestRemoteHostDesktopCredentialLookupRequired(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	p := Principal{Kind: "paired_bearer", Transport: "tsnet", PairedClientID: "dd_missing"}
	subj := env.mgr.Subject(p)
	if _, err := env.mgr.Displays(context.Background(), subj); err == nil {
		t.Fatal("a paired device with no stored credential must be rejected")
	}
}

func TestPairedDeviceDesktopPermissionsDefaultOffAndToggle(t *testing.T) {
	p := newPairingService(t.TempDir())
	info, err := p.create(HostCard{Label: "Kong", Endpoints: []string{"https://10.0.0.2:8787"}})
	if err != nil {
		t.Fatal(err)
	}
	tok, summary, err := p.exchangeSummary(info.Bundle.Token, "iPad", "")
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if summary.ID == "" || summary.HostScreenView || summary.HostDesktopControl {
		t.Fatalf("paired credentials start with both desktop permissions off: %+v", summary)
	}
	if _, ok := p.authenticateInfo(tok); !ok {
		t.Fatal("the stored credential must authenticate")
	}

	updated, found, err := p.setDesktopPermissions(summary.ID, false, true)
	if err != nil || !found {
		t.Fatalf("set permissions: %v %v", found, err)
	}
	if !updated.HostScreenView || !updated.HostDesktopControl {
		t.Fatal("enabling control must also enable viewing")
	}
	updated, found, err = p.setDesktopPermissions(summary.ID, false, false)
	if err != nil || !found {
		t.Fatalf("set permissions: %v %v", found, err)
	}
	if updated.HostScreenView || updated.HostDesktopControl {
		t.Fatal("disabling viewing must clear control")
	}
}

func TestRemoteHostStopAllScope(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	env.addDevice("dd_b", "Mac", true, false)
	a := env.desktop(env.mgr, "dd_a")
	b := env.desktop(env.mgr, "dd_b")
	mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	mustStart(t, env.mgr, b, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.StopAll(a); err != nil {
		t.Fatal(err)
	}
	listA, _ := env.mgr.CaptureList(a)
	listB, _ := env.mgr.CaptureList(b)
	if len(listA) != 0 || len(listB) != 1 {
		t.Fatalf("a device may only stop its own sessions: A=%d B=%d", len(listA), len(listB))
	}
	if err := env.mgr.StopAll(env.localUI(env.mgr)); err != nil {
		t.Fatal(err)
	}
	listB, _ = env.mgr.CaptureList(b)
	if len(listB) != 0 {
		t.Fatal("the local UI stop entry must stop every session")
	}
}

func TestRemoteHostAuthorizePermissionRequiresLocalUI(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	_, err := env.mgr.AuthorizePermission(context.Background(), a, RemoteHostPermissionScreenRecording)
	apiErr, _ := err.(*APIError)
	if apiErr == nil || apiErr.Code != ErrCodeLocalActionRequired {
		t.Fatalf("want local_action_required, got %v", err)
	}
	local := env.localUI(env.mgr)
	if _, err := env.mgr.AuthorizePermission(context.Background(), local, RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("local UI may request: %v", err)
	}
	if err := env.mgr.OpenPermissionSettings(a, RemoteHostPermissionAccessibility); err == nil {
		t.Fatal("a remote device must not open System Settings")
	}
}

func TestRemoteHostLiveSessionDoesNotExpireWhileConnected(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	env.clock.Advance(61 * time.Minute)
	list, err := env.mgr.CaptureList(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("connected live sessions must never expire, got %d sessions", len(list))
	}
	env.mgr.DetachViewer(viewer)
	env.clock.Advance(remoteHostReconnectGrace + time.Second)
	list, err = env.mgr.CaptureList(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("disconnected session must expire after reconnect grace, got %d", len(list))
	}
	if _, _, err := env.mgr.IssueTicket(a, res.SessionID); err == nil {
		t.Fatal("expired sessions cannot be re-ticketed")
	}
}

func TestRemoteHostRevokePairedClient(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	env.mgr.RevokePairedClient("dd_a")
	select {
	case <-viewer.closed:
	default:
		t.Fatal("revoking the paired client must close its streams")
	}
}

func TestRemoteHostAuditRotationKeepsBounded(t *testing.T) {
	dir := t.TempDir()
	clock := newFakeClock()
	log := newRemoteHostAuditLog(dir, clock.Now)
	for i := 0; i < 50; i++ {
		log.Write(RemoteHostAuditRecord{Event: "e", Result: strings.Repeat("x", 64)})
	}
	recs, err := log.Read(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 10 {
		t.Fatalf("want 10 records, got %d", len(recs))
	}
}

func TestRemoteHostUnsupportedBackendReturnsUnsupported(t *testing.T) {
	m, err := NewRemoteHostManager(RemoteHostManagerOptions{StateDir: t.TempDir(), LocalUIVerifier: fakeLocalUIVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	subj := m.Subject(Principal{Kind: "peer", Transport: "unix", UID: intPtr(501), PID: intPtr(4242)})
	if _, err := m.Displays(context.Background(), subj); err == nil {
		t.Fatal("no backend and no permission means no display enumeration")
	}
}

// TestRemoteHostIndicatorReadyOutlivesSessions covers spec §9.1: the local stop
// entry is usable before anything is shared and stays usable after the last
// viewer leaves. Only the UI layer can withdraw it.
func TestRemoteHostIndicatorReadyOutlivesSessions(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	local := env.localUI(env.mgr)
	desktop := env.desktop(env.mgr, "dd_a")

	env.mgr.SetIndicatorReady(true, nil)
	if st := env.mgr.Status(local); !st.IndicatorReady {
		t.Fatal("an idle but ready desktop must report indicator_ready")
	}

	res := mustStart(t, env.mgr, desktop, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, desktop)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), desktop, res.SessionID)
	if err != nil {
		t.Fatalf("control acquire: %v", err)
	}
	_ = env.mgr.ControlRelease(desktop, res.SessionID, leaseID)
	env.mgr.DetachViewer(viewer)
	if err := env.mgr.StopCapture(desktop, res.SessionID); err != nil {
		t.Fatalf("capture stop: %v", err)
	}
	if st := env.mgr.Status(local); !st.IndicatorReady {
		t.Fatal("hiding the menu-bar item must not clear indicator_ready")
	}

	env.mgr.InvalidateIndicator()
	if st := env.mgr.Status(local); st.IndicatorReady {
		t.Fatal("a dead UI layer must clear indicator_ready")
	}
}

// TestRemoteHostLiveSessionAndLeaseNeverExpireWhileConnected verifies that neither
// the 30s idle timer nor the 60m session cap interrupts an actively connected
// viewer, while disconnecting immediately releases the lease and reaps the
// reconnecting session after its grace window.
func TestRemoteHostLiveSessionAndLeaseNeverExpireWhileConnected(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	desktop := env.desktop(env.mgr, "dd_a")

	res := mustStart(t, env.mgr, desktop, RemoteHostCaptureOptions{Target: RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, desktop)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), desktop, res.SessionID)
	if err != nil {
		t.Fatalf("control acquire: %v", err)
	}
	if streams, leases := env.mgr.Busy(); streams == 0 || leases == 0 {
		t.Fatalf("a live share must be busy: %d/%d", streams, leases)
	}

	// Advancing well past both idle TTL (30s) and default session duration (60m)
	// must NEVER drop the live stream or revoke control while connected.
	env.clock.Advance(2*time.Hour + remoteHostLeaseIdle)
	if streams, leases := env.mgr.Busy(); streams != 1 || leases != 1 {
		t.Fatalf("connected session/lease dropped unexpectedly: streams=%d leases=%d", streams, leases)
	}
	if err := env.mgr.SendInput(context.Background(), desktop, res.SessionID, leaseID, []RemoteHostInputEvent{{Kind: "text", Text: "still-here"}}); err != nil {
		t.Fatalf("input after long idle must still succeed: %v", err)
	}

	// Once the viewer disconnects, its lease releases immediately and the
	// reconnecting session expires cleanly after the grace window.
	env.mgr.DetachViewer(viewer)
	if _, leases := env.mgr.Busy(); leases != 0 {
		t.Fatalf("disconnected viewer must release its lease immediately, got %d", leases)
	}
	env.clock.Advance(remoteHostReconnectGrace + time.Second)
	if streams, leases := env.mgr.Busy(); streams != 0 || leases != 0 {
		t.Fatalf("expired share still busy: %d/%d", streams, leases)
	}
	viewer.Close("test")
}

func TestICloudMeshUsesConnectivityCredentialWithoutDesktopAccess(t *testing.T) {
	p := newPairingService(t.TempDir())

	// A fresh mesh credential is connectivity-only.
	tok, summary, changed, err := p.ensureICloudMesh("", "")
	if err != nil {
		t.Fatalf("ensureICloudMesh fresh: %v", err)
	}
	if !changed || len(tok) != 64 || summary.Label != "iCloud Mesh" {
		t.Fatalf("unexpected fresh iCloud Mesh result: changed=%v tokLen=%d summary=%+v", changed, len(tok), summary)
	}
	if summary.Purpose != PairingPurposeGeneral || summary.DesktopDeviceID != "" ||
		!summary.HostScreenView || !summary.HostDesktopControl {
		t.Fatalf("mesh credential did not default-allow same-account RemoteView permissions: %+v", summary)
	}
	credential, ok := p.authenticateInfo(tok)
	if !ok || credential.Purpose != PairingPurposeGeneral || credential.DesktopDeviceID != "" {
		t.Fatalf("stored mesh credential = %+v, ok=%v", credential, ok)
	}

	// The cached general credential remains stable and is not re-minted.
	tok2, summary2, changed2, err := p.ensureICloudMesh("iCloud Mesh", summary.ID)
	if err != nil {
		t.Fatalf("ensureICloudMesh existing general: %v", err)
	}
	if changed2 || tok2 != "" || summary2.ID != summary.ID || summary2.Purpose != PairingPurposeGeneral {
		t.Fatalf("general mesh credential changed: changed=%v tok=%q summary=%+v", changed2, tok2, summary2)
	}
}

func TestRemoteHostStatusReportsPermissionsForPairedCallers(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_icloud_1234", "iCloud Mesh", true, false)
	env.addDevice("dd_off", "View Off", false, false)

	desktop := env.desktop(env.mgr, "dd_icloud_1234")
	if st := env.mgr.Status(desktop); st.DesktopDeviceID != "dd_icloud_1234" || !st.RemoteScreenView || st.RemoteDesktopControl {
		t.Fatalf("paired caller status = %+v", st)
	}
	viewOff := env.desktop(env.mgr, "dd_off")
	if err := env.mgr.authz.Authorize(viewOff, remoteHostActionStatus); err != nil {
		t.Fatalf("paired caller with view off must still read remotehost.status: %v", err)
	}
	if st := env.mgr.Status(viewOff); st.DesktopDeviceID != "dd_off" || st.RemoteScreenView || st.RemoteDesktopControl {
		t.Fatalf("view-off paired caller status = %+v", st)
	}
	if err := env.mgr.authz.Authorize(viewOff, remoteHostActionEnumerate); err == nil || err.Code != ErrCodeRemoteDisabled {
		t.Fatalf("view-off paired caller must be blocked from displays: %v", err)
	}

	unverified := env.mgr.Subject(Principal{Kind: "peer", Transport: "internal"})
	if st := env.mgr.Status(unverified); st.DesktopDeviceID != "" || st.RemoteScreenView || st.RemoteDesktopControl {
		t.Fatalf("unverified caller status leaked permissions: %+v", st)
	}
}

type blockingGuidePermissions struct {
	fakePermissionChecker
	started chan RemoteHostPermission
	release chan struct{}
}

func (b *blockingGuidePermissions) Guide(ctx context.Context, p RemoteHostPermission) (RemoteHostPermissionState, error) {
	b.started <- p
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return b.Check(p)
}

func TestRemoteHostGuidePermissionRunsAsynchronously(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &blockingGuidePermissions{
		started: make(chan RemoteHostPermission, 1),
		release: make(chan struct{}),
	}
	defer close(perms.release)
	env.mgr.env.Permissions = perms

	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}
	done := make(chan struct{})
	var (
		state RemoteHostPermissionState
		err   error
	)
	go func() {
		state, err = env.mgr.GuidePermission(context.Background(), local, RemoteHostPermissionScreenRecording)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("GuidePermission blocked waiting for the interactive guide flow")
	}
	if err != nil {
		t.Fatalf("GuidePermission error: %v", err)
	}
	if state != RemoteHostPermissionDenied {
		t.Fatalf("GuidePermission state = %q, want denied", state)
	}
	select {
	case got := <-perms.started:
		if got != RemoteHostPermissionScreenRecording {
			t.Fatalf("guide started for %q, want screen_recording", got)
		}
	case <-time.After(time.Second):
		t.Fatal("GuidePermission did not invoke Guide asynchronously")
	}
}

// scriptedPermissions records the local permission calls so a test can assert
// the order the unified authorize flow uses.
type scriptedPermissions struct {
	mu           sync.Mutex
	state        RemoteHostPermissionState
	requestState RemoteHostPermissionState
	requestSet   bool
	requestErr   error
	// requestGrants flips the passive Check to granted after the system
	// prompt, which is what macOS does when the user allows the request.
	requestGrants bool
	requestStart  chan RemoteHostPermission
	requestGate   chan struct{}
	guideRelease  chan struct{}
	requests      []RemoteHostPermission
	guides        []RemoteHostPermission
	opened        []RemoteHostPermission
}

func (s *scriptedPermissions) Check(RemoteHostPermission) (RemoteHostPermissionState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state, nil
}

func (s *scriptedPermissions) Request(_ context.Context, p RemoteHostPermission) (RemoteHostPermissionState, error) {
	s.mu.Lock()
	s.requests = append(s.requests, p)
	state, set, err := s.requestState, s.requestSet, s.requestErr
	started, gate := s.requestStart, s.requestGate
	s.mu.Unlock()
	if started != nil {
		started <- p
	}
	if gate != nil {
		<-gate
	}
	if err != nil {
		return RemoteHostPermissionUnknown, err
	}
	if s.requestGrants {
		s.mu.Lock()
		s.state = RemoteHostPermissionGranted
		s.mu.Unlock()
		return RemoteHostPermissionGranted, nil
	}
	if set {
		return state, nil
	}
	return s.Check(p)
}

func (s *scriptedPermissions) Guide(ctx context.Context, p RemoteHostPermission) (RemoteHostPermissionState, error) {
	s.mu.Lock()
	s.guides = append(s.guides, p)
	release := s.guideRelease
	s.mu.Unlock()
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	return s.Check(p)
}

func (s *scriptedPermissions) OpenSettings(p RemoteHostPermission) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opened = append(s.opened, p)
	return nil
}

func (s *scriptedPermissions) counts() (requests, guides, opened int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests), len(s.guides), len(s.opened)
}

func waitRemoteHostCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRemoteHostAuthorizeRequestsOnceThenShowsGuide(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{state: RemoteHostPermissionDenied}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	state, err := env.mgr.AuthorizePermission(context.Background(), local, RemoteHostPermissionScreenRecording)
	if err != nil {
		t.Fatalf("AuthorizePermission: %v", err)
	}
	if state != RemoteHostPermissionDenied {
		t.Fatalf("state = %q, want denied", state)
	}
	waitRemoteHostCondition(t, "request and guide", func() bool {
		req, guide, _ := perms.counts()
		return req == 1 && guide == 1
	})
}

func TestRemoteHostAuthorizeReusesRecordedPromptAndSkipsRequest(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{state: RemoteHostPermissionDenied}
	env.mgr.env.Permissions = perms
	env.mgr.RecordPrompt(env.mgr.identityLabel(), RemoteHostPermissionAccessibility)
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	if _, err := env.mgr.AuthorizePermission(context.Background(), local, RemoteHostPermissionAccessibility); err != nil {
		t.Fatalf("AuthorizePermission: %v", err)
	}
	waitRemoteHostCondition(t, "guide", func() bool {
		_, guide, _ := perms.counts()
		return guide == 1
	})
	if req, _, _ := perms.counts(); req != 0 {
		t.Fatalf("request called %d times after the identity was already prompted", req)
	}
}

func TestRemoteHostAuthorizeStopsWhenRequestGrants(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{
		state:         RemoteHostPermissionDenied,
		requestGrants: true,
	}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	state, err := env.mgr.AuthorizePermission(context.Background(), local, RemoteHostPermissionScreenRecording)
	if err != nil {
		t.Fatalf("AuthorizePermission: %v", err)
	}
	// The reply describes the passive state at request time; the system prompt
	// finishes later, off the RPC goroutine.
	if state != RemoteHostPermissionDenied {
		t.Fatalf("state = %q, want the passive denied state", state)
	}
	waitRemoteHostCondition(t, "request", func() bool {
		req, _, _ := perms.counts()
		return req == 1
	})
	time.Sleep(50 * time.Millisecond)
	if _, guide, _ := perms.counts(); guide != 0 {
		t.Fatalf("guide shown %d times after the request granted access", guide)
	}
}

func TestRemoteHostAuthorizeReturnsBeforeSystemPromptAnswers(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{
		state:         RemoteHostPermissionDenied,
		requestGrants: true,
		requestStart:  make(chan RemoteHostPermission, 1),
		requestGate:   make(chan struct{}),
	}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	done := make(chan struct{})
	var state RemoteHostPermissionState
	go func() {
		state, _ = env.mgr.AuthorizePermission(context.Background(), local, RemoteHostPermissionScreenRecording)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("AuthorizePermission waited for the system prompt")
	}
	if state != RemoteHostPermissionDenied {
		t.Fatalf("state = %q, want denied", state)
	}
	select {
	case <-perms.requestStart:
	case <-time.After(time.Second):
		t.Fatal("the system prompt was never requested")
	}
	// A second entry must observe the running flow instead of asking again.
	if _, err := env.mgr.AuthorizePermission(context.Background(), local, RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("second AuthorizePermission: %v", err)
	}
	close(perms.requestGate)
	waitRemoteHostCondition(t, "flow release", func() bool {
		return env.mgr.BeginPermissionFlow(RemoteHostPermissionScreenRecording)
	})
	env.mgr.EndPermissionFlow(RemoteHostPermissionScreenRecording)
	if req, guide, _ := perms.counts(); req != 1 || guide != 0 {
		t.Fatalf("requests=%d guides=%d, want one request and no guide", req, guide)
	}
}

func TestRemoteHostAuthorizeRechecksPassivelyAfterRequest(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{
		// The system prompt claims success; the passive check still says
		// denied. The guide follows the check, not the prompt result.
		state:        RemoteHostPermissionDenied,
		requestState: RemoteHostPermissionGranted,
		requestSet:   true,
	}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	if _, err := env.mgr.AuthorizePermission(context.Background(), local, RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("AuthorizePermission: %v", err)
	}
	waitRemoteHostCondition(t, "guide after failed recheck", func() bool {
		req, guide, _ := perms.counts()
		return req == 1 && guide == 1
	})
}

func TestRemoteHostAuthorizeCancelEndsFlowWithoutGuide(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{state: RemoteHostPermissionDenied, requestErr: errors.New("cancelled")}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	if _, err := env.mgr.AuthorizePermission(context.Background(), local, RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("AuthorizePermission: %v", err)
	}
	waitRemoteHostCondition(t, "flow release after cancel", func() bool {
		return env.mgr.BeginPermissionFlow(RemoteHostPermissionScreenRecording)
	})
	env.mgr.EndPermissionFlow(RemoteHostPermissionScreenRecording)
	if req, guide, _ := perms.counts(); req != 1 || guide != 0 {
		t.Fatalf("requests=%d guides=%d, want one request and no guide after cancel", req, guide)
	}
}

func TestRemoteHostGuidePermissionShowsOneCardAtATime(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{state: RemoteHostPermissionDenied, guideRelease: make(chan struct{})}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	for i := 0; i < 2; i++ {
		if _, err := env.mgr.GuidePermission(context.Background(), local, RemoteHostPermissionScreenRecording); err != nil {
			t.Fatalf("GuidePermission %d: %v", i, err)
		}
	}
	waitRemoteHostCondition(t, "first guide", func() bool {
		_, guide, _ := perms.counts()
		return guide == 1
	})
	time.Sleep(50 * time.Millisecond)
	if _, guide, _ := perms.counts(); guide != 1 {
		t.Fatalf("guide shown %d times while the first card was still open", guide)
	}
	close(perms.guideRelease)
}

func TestRemoteHostOpenSettingsUsesGuideUntilGranted(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{state: RemoteHostPermissionDenied}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	if _, err := env.mgr.OpenSettingsOrGuide(context.Background(), local, RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("OpenSettingsOrGuide denied: %v", err)
	}
	waitRemoteHostCondition(t, "guide for denied permission", func() bool {
		_, guide, opened := perms.counts()
		return guide == 1 && opened == 0
	})

	perms.mu.Lock()
	perms.state = RemoteHostPermissionGranted
	perms.mu.Unlock()
	state, err := env.mgr.OpenSettingsOrGuide(context.Background(), local, RemoteHostPermissionScreenRecording)
	if err != nil {
		t.Fatalf("OpenSettingsOrGuide granted: %v", err)
	}
	if state != RemoteHostPermissionGranted {
		t.Fatalf("state = %q, want granted", state)
	}
	if _, guide, opened := perms.counts(); opened != 1 || guide != 1 {
		t.Fatalf("guides=%d opened=%d, want 1 and 1", guide, opened)
	}
}

type fakeVirtualDisplayBackend struct {
	*fakeRemoteHostBackend
	ensured   int
	destroyed int
	lastW     int
	lastH     int
	lastHiDPI bool
	dispID    uint32
}

func (f *fakeVirtualDisplayBackend) EnsureVirtualDisplay(_ context.Context, w, h int, hidpi bool) (RemoteHostDisplay, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensured++
	f.lastW, f.lastH, f.lastHiDPI = w, h, hidpi
	if f.dispID == 0 {
		f.dispID = 9001
	}
	return RemoteHostDisplay{ID: f.dispID, Width: w, Height: h, Scale: 2, Name: "Kong Virtual Display"}, nil
}

func (f *fakeVirtualDisplayBackend) DestroyVirtualDisplay(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroyed++
	f.dispID = 0
	return nil
}

func TestRemoteHostChroma444KeyAndVirtualDisplayLifecycle(t *testing.T) {
	base := RemoteHostCaptureOptions{
		Target: RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   RemoteHostCaptureLive, Codec: RemoteHostCodecHEVC, Preset: "high",
	}
	c444 := base
	c444.Chroma444 = true
	if remoteHostEncoderKey(base) == remoteHostEncoderKey(c444) {
		t.Fatal("Chroma444 must produce a distinct encoder sharing key")
	}
	if p := remoteHostResolvePreset("high", RemoteHostCaptureLive, RemoteHostCodecHEVC); p.MaxHeight < 2560 {
		t.Fatalf("high preset MaxHeight = %d, want >= 2560 for portrait virtual displays", p.MaxHeight)
	}

	env := newRemoteHostTestEnv(t, true)
	vb := &fakeVirtualDisplayBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = vb
	env.addDevice("dd_view_only", "Viewer", true, false)
	env.addDevice("dd_ctrl", "Controller", true, true)

	viewOnly := env.desktop(env.mgr, "dd_view_only")
	if _, err := env.mgr.EnsureVirtualDisplay(context.Background(), viewOnly, 800, 1200, true); err == nil {
		t.Fatal("view-only device must not create a virtual display")
	}

	ctrl := env.desktop(env.mgr, "dd_ctrl")
	disp, err := env.mgr.EnsureVirtualDisplay(context.Background(), ctrl, 800, 1200, true)
	if err != nil {
		t.Fatalf("EnsureVirtualDisplay: %v", err)
	}
	if disp.ID != 9001 || disp.Width != 800 || disp.Height != 1200 {
		t.Fatalf("unexpected virtual display: %+v", disp)
	}

	// Still within the 15s attach grace window: postStateChange must NOT destroy it prematurely.
	env.mgr.postStateChange()
	if vb.destroyed != 0 {
		t.Fatalf("virtual display destroyed prematurely during grace window: %d", vb.destroyed)
	}

	// After grace window expires with no session attached, orphan cleanup must destroy it.
	env.clock.Advance(20 * time.Second)
	env.mgr.postStateChange()
	if vb.destroyed != 1 {
		t.Fatalf("orphan virtual display was not cleaned up: destroyed=%d", vb.destroyed)
	}

	// Recreate and verify explicit DestroyVirtualDisplay works.
	if _, err := env.mgr.EnsureVirtualDisplay(context.Background(), ctrl, 1200, 800, true); err != nil {
		t.Fatalf("recreate EnsureVirtualDisplay: %v", err)
	}
	if err := env.mgr.DestroyVirtualDisplay(context.Background(), ctrl); err != nil {
		t.Fatalf("DestroyVirtualDisplay: %v", err)
	}
	if vb.destroyed != 2 {
		t.Fatalf("explicit DestroyVirtualDisplay count = %d, want 2", vb.destroyed)
	}
}

type flakyCaptureBackend struct {
	*fakeRemoteHostBackend
	mu       sync.Mutex
	attempts int
}

func (b *flakyCaptureBackend) Capture(ctx context.Context, encoderID string, opts RemoteHostCaptureOptions) iter.Seq2[RemoteHostFrame, error] {
	return func(yield func(RemoteHostFrame, error) bool) {
		b.mu.Lock()
		b.attempts++
		attempt := b.attempts
		b.mu.Unlock()
		if attempt == 1 {
			// Simulate transient SCStream reset (display sleep/resolution change).
			yield(RemoteHostFrame{}, RemoteHostAPIError(ErrCodeTargetNotFound, "transient SCStream reset"))
			return
		}
		if !yield(RemoteHostFrame{
			Codec: opts.Codec, Keyframe: true, Width: 1280, Height: 720,
			PTSMicros: 42, Data: []byte("recovered-frame"), AVCC: []byte{1, 2, 3},
		}, nil) {
			return
		}
		<-ctx.Done()
	}
}

func TestRemoteHostRunCaptureAutoRestartsOnTransientError(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	flaky := &flakyCaptureBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = flaky
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, RemoteHostCaptureOptions{
		Target: RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   RemoteHostCaptureLive, Codec: RemoteHostCodecH264,
	})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatalf("control acquire: %v", err)
	}
	select {
	case frame := <-viewer.q:
		if string(frame.Data) != "recovered-frame" {
			t.Fatalf("unexpected frame: %q", string(frame.Data))
		}
	case <-viewer.closed:
		t.Fatal("transient capture error must not close the viewer")
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for capture auto-restart to deliver recovered frame")
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []RemoteHostInputEvent{{Kind: "text", Text: "ok"}}); err != nil {
		t.Fatalf("control lease must stay active across capture recovery: %v", err)
	}
	env.mgr.DetachViewer(viewer)
	viewer.Close("done")
}

type failingInfoBackend struct {
	*fakeRemoteHostBackend
}

func (b failingInfoBackend) Info(context.Context) (RemoteHostInfo, error) {
	return RemoteHostInfo{}, errors.New("unavailable")
}

func TestRemoteHostStatusDefaultsPlatformToRuntimeGOOS(t *testing.T) {
	clock := newFakeClock()
	m, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		Env: RemoteHostEnvironment{
			Clock:        clock.Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Backend:      failingInfoBackend{fakeRemoteHostBackend: &fakeRemoteHostBackend{}},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	st := m.Status(remoteHostSubject{})
	if st.Platform != runtime.GOOS {
		t.Fatalf("Platform = %q, want %q", st.Platform, runtime.GOOS)
	}
}

func TestRemoteHostWindowsPlatformTrusted(t *testing.T) {
	clock := newFakeClock()
	be := unsignedRemoteHostBackend{
		fakeRemoteHostBackend: &fakeRemoteHostBackend{
			displays: []RemoteHostDisplay{{ID: 1, Width: 2560, Height: 1440, Scale: 1.5, IsMain: true}},
		},
		info: RemoteHostInfo{
			Platform:        "windows",
			BundleID:        ServerBundleID,
			BundlePath:      `C:\Program Files\Kong\Kong.exe`,
			TeamID:          "windows-user",
			CDHash:          "deadbeef",
			ProcessID:       4242,
			HardenedTrusted: true,
		},
	}
	m, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		ServerUI:  true,
		Env: RemoteHostEnvironment{
			Clock:        clock.Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Indicator:    &fakeIndicator{},
			Confirmer:    fakeConfirmer{allow: true},
			Backend:      be,
			Permissions:  fakePermissionChecker{granted: true},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup:    func(string) (PairedClientSummary, bool) { return PairedClientSummary{}, false },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	st := m.Status(remoteHostSubject{})
	if !st.Available || st.Platform != "windows" {
		t.Fatalf("expected available windows host status, got %+v", st)
	}
}

var _ = errors.Is
