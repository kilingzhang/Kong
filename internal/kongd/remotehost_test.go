//go:build !ios && !android

package kongd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"iter"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/remotertp"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newViewer(m *RemoteHostManager, sessionID string, subj remoteHostSubject) *remoteHostViewer {
	return newRemoteHostViewer(m, sessionID, subj, nil)
}

func mustStart(t *testing.T, m *RemoteHostManager, subj remoteHostSubject, opts kongproto.RemoteHostCaptureOptions) kongproto.RemoteHostStartResult {
	t.Helper()
	if opts.Mode == "" {
		opts.Mode = kongproto.RemoteHostCaptureLive
	}
	if opts.Target.Kind == "" {
		opts.Target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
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

	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})

	env.clock.Advance(16 * time.Second)
	if _, _, err := env.mgr.IssueTicket(a, res.SessionID); err == nil {
		t.Fatal("a pending session must expire after 15 seconds without a media connection")
	}
}

func TestRemoteHostPermissionChangeInvalidatesTicketAndStopsStream(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatalf("control.acquire: %v", err)
	}
	env.devices["dd_a"] = kongproto.PairedClientSummary{ID: "dd_a", Label: "iPad", Purpose: kongproto.PairingPurposeGeneral, HostScreenView: true, HostDesktopControl: false, AuthzVersion: 4}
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
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "window", WindowID: 9}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	_, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	apiErr, _ := err.(*kongproto.APIError)
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeTargetReadOnly {
		t.Fatalf("want target_read_only, got %v", err)
	}
}

// unsignedRemoteHostBackend reports a helper that is not the signed Kong Server
// bundle, which must keep desktop capabilities closed (spec §18.6).
type unsignedRemoteHostBackend struct {
	*fakeRemoteHostBackend
	info kongproto.RemoteHostInfo
}

func (b unsignedRemoteHostBackend) Info(context.Context) (kongproto.RemoteHostInfo, error) {
	return b.info, nil
}

func TestRemoteHostUnsignedHelperIsUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name string
		info kongproto.RemoteHostInfo
		mode string
	}{
		{
			name: "adhoc",
			info: kongproto.RemoteHostInfo{Platform: "darwin", BundleID: kongproto.ServerBundleID, BundlePath: "/tmp/Kong Server.app", CDHash: "abc", ProcessID: 43},
			mode: "adhoc",
		},
		{
			name: "unsigned",
			info: kongproto.RemoteHostInfo{Platform: "darwin", BundleID: kongproto.ServerBundleID, BundlePath: "/tmp/Kong Server.app", ProcessID: 43},
			mode: "unsigned",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeClock()
			be := unsignedRemoteHostBackend{
				fakeRemoteHostBackend: &fakeRemoteHostBackend{
					displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
				},
				info: tc.info,
			}
			m, err := NewRemoteHostManager(RemoteHostManagerOptions{
				StateDir:  t.TempDir(),
				ServerDir: t.TempDir(),
				ServerUI:  true,
				Env: kongproto.RemoteHostEnvironment{
					Clock:        clock.Now,
					ScreenLocked: func() bool { return false },
					SecureInput:  func() bool { return false },
					Indicator:    &fakeIndicator{},
					Confirmer:    fakeConfirmer{allow: true},
					Backend:      be,
					Permissions:  fakePermissionChecker{granted: true},
				},
				LocalUIVerifier: fakeLocalUIVerifier{},
				DeviceLookup:    func(string) (kongproto.PairedClientSummary, bool) { return kongproto.PairedClientSummary{}, false },
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(m.Close)
			subj := m.Subject(kongproto.Principal{Kind: "peer", Admission: kongproto.AdmissionPeerCredentials, Transport: "unix", Path: "unix", UID: intPtr(501), PID: intPtr(4242)})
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
			} else if apiErr, ok := err.(*kongproto.APIError); !ok || apiErr.Code != kongproto.ErrCodeRemoteHostUnsupported {
				t.Fatalf("displays error = %v, want unsupported", err)
			}
			if _, err := m.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}}); err == nil {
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
	ra := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	rb := mustStart(t, env.mgr, b, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	for _, res := range []kongproto.RemoteHostStartResult{ra, rb} {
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
	apiErr, _ := err.(*kongproto.APIError)
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeControlLeaseConflict {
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
		res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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
	apiErr, _ := err.(*kongproto.APIError)
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeControlLeaseConflict {
		t.Fatalf("a second endpoint must not control the same desktop, got %v", err)
	}
}

func TestRemoteHostIndicatorFailureDoesNotInterruptRemoteSession(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	env.indicator.fail = true
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatalf("remote viewing must stay live even if the menu-bar indicator cannot be shown: %v", err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatalf("remote control must stay available even if indicator fails: %v", err)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []kongproto.RemoteHostInputEvent{{Kind: "text", Text: "ok"}}); err != nil {
		t.Fatalf("input must stay live even if indicator fails: %v", err)
	}
	env.mgr.InvalidateIndicator()
	select {
	case <-viewer.closed:
		t.Fatal("invalidating the indicator must not kill active remote sessions")
	default:
	}

	local := env.localUI(env.mgr)
	lres := mustStart(t, env.mgr, local, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, lres.SessionID, local)); err != nil {
		t.Fatalf("local tool viewing does not need the remote indicator: %v", err)
	}
}

func TestRemoteHostScreenLockAndSecureInputNeverInterruptSessionOrControl(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []kongproto.RemoteHostInputEvent{{Kind: "text", Text: "wake"}}); err != nil {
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
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []kongproto.RemoteHostInputEvent{{Kind: "text", Text: "abc"}}); err != nil {
		t.Fatalf("send input during secure input: %v", err)
	}
}

func TestRemoteHostEncoderReuseAndTeardown(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	opts := kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}, Mode: kongproto.RemoteHostCaptureLive, Codec: kongproto.RemoteHostCodecH264}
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
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	viewer := newViewer(env.mgr, res.SessionID, a)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	env.mgr.DetachViewer(viewer)
	if _, _, err := env.mgr.IssueTicket(a, res.SessionID); err != nil {
		t.Fatalf("a live disconnect keeps a 30 second reconnect window: %v", err)
	}
	env.clock.Advance(15 * time.Second)
	if _, _, err := env.mgr.IssueTicket(a, res.SessionID); err != nil {
		t.Fatalf("expected reconnect window still active at 15s: %v", err)
	}
	env.clock.Advance(16 * time.Second)
	if _, err := env.mgr.CaptureList(a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.mgr.IssueTicket(a, res.SessionID); err == nil {
		t.Fatal("the reconnect window must expire after 30s")
	}
}

func TestRemoteHostSubjectLimits(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	for i := 0; i < remoteHostMaxPerSubject; i++ {
		mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	}
	_, err := env.mgr.StartCapture(context.Background(), a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	apiErr, _ := err.(*kongproto.APIError)
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeSessionLimit {
		t.Fatalf("want session_limit, got %v", err)
	}
}

func TestRemoteHostInputValidationAndRelease(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	bad := []kongproto.RemoteHostInputEvent{{Kind: "mouse_move", DisplayID: 2, X: 0.5, Y: 0.5}}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, bad); err == nil {
		t.Fatal("input for another display must be rejected")
	}
	events := []kongproto.RemoteHostInputEvent{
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
		Env:             kongproto.RemoteHostEnvironment{Clock: env.clock.Now, Indicator: env.indicator, Backend: env.backend, Permissions: fakePermissionChecker{granted: true}, ScreenLocked: func() bool { return false }, SecureInput: func() bool { return false }},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup:    func(string) (kongproto.PairedClientSummary, bool) { return kongproto.PairedClientSummary{}, false },
	})
	if err != nil {
		t.Fatal(err)
	}
	subj := env.localUI(m)
	in := kongproto.RemoteHostSettings{AllowLocalScreenView: false, MaxSessionMinutes: 30, AuditRetentionDays: 7}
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
	if err := env.mgr.SetSettings(subj, kongproto.RemoteHostSettings{AllowLocalScreenView: false, MaxSessionMinutes: 60, AuditRetentionDays: 14}); err != nil {
		t.Fatal(err)
	}
	_, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	apiErr, _ := err.(*kongproto.APIError)
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeRemoteDisabled {
		t.Fatalf("want remote_disabled, got %v", err)
	}
}

func TestRemoteHostDevicePermissionMatrix(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_view", "Viewer", true, false)
	env.addDevice("dd_control", "Controller", true, true)
	view := env.desktop(env.mgr, "dd_view")
	control := env.desktop(env.mgr, "dd_control")
	unverified := env.mgr.Subject(kongproto.Principal{Kind: "peer", Transport: "internal", Path: "internal"})

	if _, err := env.mgr.Displays(context.Background(), view); err != nil {
		t.Fatalf("viewer should enumerate displays: %v", err)
	}
	if _, err := env.mgr.Displays(context.Background(), unverified); err == nil {
		t.Fatal("an unverified peer must not enumerate displays")
	}
	if err := env.mgr.OpenPermissionSettings(unverified, kongproto.RemoteHostPermissionScreenRecording); err == nil {
		t.Fatal("no remote or unverified caller may open permission settings")
	}
	if err := env.mgr.OpenPermissionSettings(view, kongproto.RemoteHostPermissionScreenRecording); err == nil {
		t.Fatal("a desktop device may not trigger TCC")
	}
	res := mustStart(t, env.mgr, view, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	env.mgr.Audit(kongproto.RemoteHostAuditRecord{Event: "test", PrincipalKind: a.kind, SessionID: res.SessionID, Result: "ok"})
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
	frame := kongproto.RemoteHostFrame{Data: make([]byte, 100), Codec: kongproto.RemoteHostCodecJPEG, Keyframe: true}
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

func TestRemoteHostViewerOverflowPurgesStaleVideo(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	v := newViewer(env.mgr, "rhs_test", env.localUI(env.mgr))
	keyframe := kongproto.RemoteHostFrame{Data: make([]byte, 100), Codec: kongproto.RemoteHostCodecH264, Keyframe: true}
	pframe := kongproto.RemoteHostFrame{Data: make([]byte, 100), Codec: kongproto.RemoteHostCodecH264}
	v.SendFrame(keyframe)
	for i := 1; i < remoteHostStreamQueueFrames; i++ {
		v.SendFrame(pframe)
	}
	if got := len(v.q); got != remoteHostStreamQueueFrames {
		t.Fatalf("queue should be full: %d", got)
	}
	// The next P-frame overflows the queue. Every queued frame now precedes a
	// gap the client cannot repair, so none may stay ahead of the next IDR.
	v.SendFrame(pframe)
	v.mu.Lock()
	got, bytes, waitIDR := len(v.q), v.qBytes, v.waitIDR
	purged, reqs := v.diag.qPurged, v.diag.kfReqQDrop
	v.mu.Unlock()
	if got != 0 || bytes != 0 {
		t.Fatalf("overflow must purge the queue: len=%d bytes=%d", got, bytes)
	}
	if !waitIDR {
		t.Fatal("overflow must leave the viewer waiting for an IDR")
	}
	if purged != remoteHostStreamQueueFrames {
		t.Fatalf("purged=%d, want %d", purged, remoteHostStreamQueueFrames)
	}
	if reqs != 1 {
		t.Fatalf("keyframe requests=%d, want 1", reqs)
	}
	// P-frames stay discarded until the IDR arrives, which then starts a fresh queue.
	v.SendFrame(pframe)
	v.SendFrame(keyframe)
	v.mu.Lock()
	got, bytes, waitIDR = len(v.q), v.qBytes, v.waitIDR
	v.mu.Unlock()
	if got != 1 || bytes != 100 || waitIDR {
		t.Fatalf("keyframe must lead an empty queue: len=%d bytes=%d wait_idr=%v", got, bytes, waitIDR)
	}
	if front := <-v.q; !front.Keyframe {
		t.Fatal("stale P-frame queued ahead of the keyframe")
	}
}

func TestRemoteHostViewerKeyframeRequestDedupe(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	v := newViewer(env.mgr, "rhs_test", env.localUI(env.mgr))
	v.requestKeyframe("pli")
	// A request that lands past the plain rate throttle but before the first IDR
	// left the queue must still not stack another one.
	v.mu.Lock()
	v.lastKeyframeReq = time.Now().Add(-400 * time.Millisecond)
	v.mu.Unlock()
	v.requestKeyframe("ws")
	v.mu.Lock()
	pli, ws, suppressed, pending := v.diag.kfReqPLI, v.diag.kfReqWS, v.diag.kfReqSuppressed, v.kfPending
	v.mu.Unlock()
	if pli != 1 || ws != 0 || suppressed != 1 || !pending {
		t.Fatalf("pli=%d ws=%d suppressed=%d pending=%v", pli, ws, suppressed, pending)
	}
	// Once the keyframe has been sent, a later request is honored again.
	v.keyframeLeftQueue(kongproto.RemoteHostFrame{Keyframe: true})
	v.mu.Lock()
	v.lastKeyframeReq = time.Now().Add(-time.Second)
	v.mu.Unlock()
	v.requestKeyframe("ws")
	v.mu.Lock()
	ws, suppressed, pending = v.diag.kfReqWS, v.diag.kfReqSuppressed, v.kfPending
	v.mu.Unlock()
	if ws != 1 || suppressed != 1 || !pending {
		t.Fatalf("after send: ws=%d suppressed=%d pending=%v", ws, suppressed, pending)
	}
	// An encoder that never answers must not block recovery forever.
	v.mu.Lock()
	v.lastKeyframeReq = time.Now().Add(-remoteHostKeyframePendingLimit(0) - time.Second)
	v.mu.Unlock()
	v.requestKeyframe("qdrop")
	v.mu.Lock()
	qdrop := v.diag.kfReqQDrop
	v.mu.Unlock()
	if qdrop != 1 {
		t.Fatalf("expired pending request must be honored: qdrop=%d", qdrop)
	}
}

func TestRemoteHostViewerPurgingUnsentKeyframeClearsPendingForRecovery(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	v := newViewer(env.mgr, "rhs_test", env.localUI(env.mgr))
	keyframe := kongproto.RemoteHostFrame{Data: make([]byte, 100), Codec: kongproto.RemoteHostCodecH264, Keyframe: true}
	pframe := kongproto.RemoteHostFrame{Data: make([]byte, 100), Codec: kongproto.RemoteHostCodecH264}

	// Simulate an in-flight keyframe that is queued locally in v.q before the
	// slow transport drains it.
	v.requestKeyframe("qdrop")
	v.SendFrame(keyframe)
	for i := 1; i < remoteHostStreamQueueFrames; i++ {
		v.SendFrame(pframe)
	}
	v.mu.Lock()
	v.lastKeyframeReq = time.Now().Add(-400 * time.Millisecond)
	v.mu.Unlock()

	// Overflow purges the unsent keyframe from v.q. Because keyframeLeftQueue
	// will never run for it, kfPending must be cleared so the immediate qdrop
	// recovery request is not deduplicated away.
	v.SendFrame(pframe)

	v.mu.Lock()
	qLen, waitIDR := len(v.q), v.waitIDR
	qdrop, suppressed, pending := v.diag.kfReqQDrop, v.diag.kfReqSuppressed, v.kfPending
	v.mu.Unlock()
	if qLen != 0 || !waitIDR {
		t.Fatalf("expected empty queue waiting for IDR: len=%d wait_idr=%v", qLen, waitIDR)
	}
	if qdrop != 2 || suppressed != 0 || !pending {
		t.Fatalf("unsent keyframe purge must re-arm recovery: qdrop=%d suppressed=%d pending=%v", qdrop, suppressed, pending)
	}
}

func TestRemoteHostViewerWaitIDRRecoveryRetries(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	v := newViewer(env.mgr, "rhs_test", env.localUI(env.mgr))
	pframe := kongproto.RemoteHostFrame{Data: make([]byte, 100), Codec: kongproto.RemoteHostCodecH264}

	// Sub-case A: stalled kfPending must not suppress recovery past
	// remoteHostWaitIDRRetryInterval, and discarded P-frames before the limit
	// must not spam kfReqSuppressed or extra requests.
	now := time.Now()
	v.mu.Lock()
	v.waitIDR = true
	v.kfPending = true
	v.lastKeyframeReq = now.Add(-500 * time.Millisecond)
	v.waitIDRSince = now.Add(-500 * time.Millisecond)
	v.mu.Unlock()

	v.SendFrame(pframe)
	v.mu.Lock()
	qdrop, suppressed := v.diag.kfReqQDrop, v.diag.kfReqSuppressed
	v.mu.Unlock()
	if qdrop != 0 || suppressed != 0 {
		t.Fatalf("before retry interval: qdrop=%d suppressed=%d, want 0/0", qdrop, suppressed)
	}

	v.mu.Lock()
	v.lastKeyframeReq = time.Now().Add(-remoteHostWaitIDRRetryInterval - 100*time.Millisecond)
	v.waitIDRSince = time.Now().Add(-remoteHostWaitIDRRetryInterval - 100*time.Millisecond)
	v.mu.Unlock()

	v.SendFrame(pframe)
	v.mu.Lock()
	qdrop, suppressed, pending := v.diag.kfReqQDrop, v.diag.kfReqSuppressed, v.kfPending
	v.mu.Unlock()
	if qdrop != 1 || suppressed != 0 || !pending {
		t.Fatalf("past retry interval: qdrop=%d suppressed=%d pending=%v", qdrop, suppressed, pending)
	}

	v.SendFrame(pframe)
	v.mu.Lock()
	qdrop = v.diag.kfReqQDrop
	v.mu.Unlock()
	if qdrop != 1 {
		t.Fatalf("immediate follow-up P-frame must not duplicate retry: qdrop=%d", qdrop)
	}

	// Sub-case B: an older IDR finishing slow write while waitIDR is already true
	// must immediately trigger a fresh recovery keyframe request.
	v.mu.Lock()
	v.waitIDR = true
	v.kfPending = true
	v.lastKeyframeReq = time.Now().Add(-400 * time.Millisecond)
	v.waitIDRSince = time.Now().Add(-400 * time.Millisecond)
	v.mu.Unlock()

	v.keyframeLeftQueue(kongproto.RemoteHostFrame{Keyframe: true})
	v.mu.Lock()
	qdrop, pending = v.diag.kfReqQDrop, v.kfPending
	v.mu.Unlock()
	if qdrop != 2 || !pending {
		t.Fatalf("keyframeLeftQueue while waitIDR=true must trigger recovery: qdrop=%d pending=%v", qdrop, pending)
	}

	// Sub-case C: a rate-throttled qdrop (waitIDR=true, kfPending=false) must
	// retry once the rate throttle passes.
	v.mu.Lock()
	v.waitIDR = true
	v.kfPending = false
	v.lastKeyframeReq = time.Now().Add(-100 * time.Millisecond)
	v.waitIDRSince = time.Now().Add(-100 * time.Millisecond)
	v.mu.Unlock()

	v.SendFrame(pframe)
	v.mu.Lock()
	qdrop = v.diag.kfReqQDrop
	v.mu.Unlock()
	if qdrop != 2 {
		t.Fatalf("throttled waitIDR must wait for throttle window: qdrop=%d", qdrop)
	}

	v.mu.Lock()
	v.lastKeyframeReq = time.Now().Add(-400 * time.Millisecond)
	v.mu.Unlock()
	v.SendFrame(pframe)
	v.mu.Lock()
	qdrop, pending = v.diag.kfReqQDrop, v.kfPending
	v.mu.Unlock()
	if qdrop != 3 || !pending {
		t.Fatalf("throttled waitIDR must retry past throttle window: qdrop=%d pending=%v", qdrop, pending)
	}
}

func TestRemoteHostErrorMapping(t *testing.T) {
	cases := map[string]int{
		kongproto.ErrCodePermissionRequired: 403, kongproto.ErrCodePermissionNeedsRestart: 409, kongproto.ErrCodeSessionLimit: 429,
		kongproto.ErrCodeSessionExpired: 410, kongproto.ErrCodeTargetNotFound: 404, kongproto.ErrCodeRemoteHostUnsupported: 501,
	}
	for code, want := range cases {
		if got := kongproto.RemoteHostErrorStatus(code); got != want {
			t.Fatalf("%s: want %d, got %d", code, want, got)
		}
	}
}

func TestRemoteHostWireRoundTripAndReassembly(t *testing.T) {
	payload := make([]byte, 200<<10)
	for i := range payload {
		payload[i] = byte(i)
	}
	chunks, err := remotertp.SplitRemoteHostFrame(remotertp.RemoteHostFrameSpec{
		SessionID: "rhs_1", FrameID: 7, Codec: kongproto.RemoteHostCodecH264, Keyframe: true, Width: 1280, Height: 720, PTSMicros: 123,
	}, payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 4 {
		t.Fatalf("200 KiB should split into 4 chunks, got %d", len(chunks))
	}
	reasm := remotertp.NewRemoteHostFrameReassembler("rhs_1")
	var frame kongproto.RemoteHostFrame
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
	other := remotertp.NewRemoteHostFrameReassembler("rhs_other")
	if _, _, err := other.Push(chunks[0]); err == nil {
		t.Fatal("a frame for the wrong session must be rejected")
	}
}

func TestRemoteHostDesktopCredentialLookupRequired(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	p := kongproto.Principal{Kind: "paired_bearer", Transport: "tsnet", PairedClientID: "dd_missing"}
	subj := env.mgr.Subject(p)
	if _, err := env.mgr.Displays(context.Background(), subj); err == nil {
		t.Fatal("a paired device with no stored credential must be rejected")
	}
}

func TestPairedDeviceDesktopPermissionsDefaultOffAndToggle(t *testing.T) {
	p := newPairingService(t.TempDir())
	info, err := p.create(kongproto.HostCard{Label: "Kong", Endpoints: []string{"https://10.0.0.2:8787"}})
	if err != nil {
		t.Fatal(err)
	}
	tok, summary, _, err := p.exchangeSummary(info.Bundle.Token, "iPad", nil)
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
	mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	mustStart(t, env.mgr, b, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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
	_, err := env.mgr.AuthorizePermission(context.Background(), a, kongproto.RemoteHostPermissionScreenRecording)
	apiErr, _ := err.(*kongproto.APIError)
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeLocalActionRequired {
		t.Fatalf("want local_action_required, got %v", err)
	}
	local := env.localUI(env.mgr)
	if _, err := env.mgr.AuthorizePermission(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("local UI may request: %v", err)
	}
	if err := env.mgr.OpenPermissionSettings(a, kongproto.RemoteHostPermissionAccessibility); err == nil {
		t.Fatal("a remote device must not open System Settings")
	}
}

func TestRemoteHostLiveSessionDoesNotExpireWhileConnected(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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
		log.Write(kongproto.RemoteHostAuditRecord{Event: "e", Result: strings.Repeat("x", 64)})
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
	subj := m.Subject(kongproto.Principal{Kind: "peer", Transport: "unix", UID: intPtr(501), PID: intPtr(4242)})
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

	res := mustStart(t, env.mgr, desktop, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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

	res := mustStart(t, env.mgr, desktop, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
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
	if err := env.mgr.SendInput(context.Background(), desktop, res.SessionID, leaseID, []kongproto.RemoteHostInputEvent{{Kind: "text", Text: "still-here"}}); err != nil {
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
	if err := env.mgr.authz.Authorize(viewOff, remoteHostActionEnumerate); err == nil || err.Code != kongproto.ErrCodeRemoteDisabled {
		t.Fatalf("view-off paired caller must be blocked from displays: %v", err)
	}

	unverified := env.mgr.Subject(kongproto.Principal{Kind: "peer", Transport: "internal"})
	if st := env.mgr.Status(unverified); st.DesktopDeviceID != "" || st.RemoteScreenView || st.RemoteDesktopControl {
		t.Fatalf("unverified caller status leaked permissions: %+v", st)
	}
}

type blockingGuidePermissions struct {
	fakePermissionChecker
	started chan kongproto.RemoteHostPermission
	release chan struct{}
}

func (b *blockingGuidePermissions) Guide(ctx context.Context, p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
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
		started: make(chan kongproto.RemoteHostPermission, 1),
		release: make(chan struct{}),
	}
	defer close(perms.release)
	env.mgr.env.Permissions = perms

	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}
	done := make(chan struct{})
	var (
		state kongproto.RemoteHostPermissionState
		err   error
	)
	go func() {
		state, err = env.mgr.GuidePermission(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording)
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
	if state != kongproto.RemoteHostPermissionDenied {
		t.Fatalf("GuidePermission state = %q, want denied", state)
	}
	select {
	case got := <-perms.started:
		if got != kongproto.RemoteHostPermissionScreenRecording {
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
	state        kongproto.RemoteHostPermissionState
	requestState kongproto.RemoteHostPermissionState
	requestSet   bool
	requestErr   error
	// requestGrants flips the passive Check to granted after the system
	// prompt, which is what macOS does when the user allows the request.
	requestGrants bool
	requestStart  chan kongproto.RemoteHostPermission
	requestGate   chan struct{}
	guideRelease  chan struct{}
	requests      []kongproto.RemoteHostPermission
	guides        []kongproto.RemoteHostPermission
	opened        []kongproto.RemoteHostPermission
}

func (s *scriptedPermissions) Check(kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state, nil
}

func (s *scriptedPermissions) Request(_ context.Context, p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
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
		return kongproto.RemoteHostPermissionUnknown, err
	}
	if s.requestGrants {
		s.mu.Lock()
		s.state = kongproto.RemoteHostPermissionGranted
		s.mu.Unlock()
		return kongproto.RemoteHostPermissionGranted, nil
	}
	if set {
		return state, nil
	}
	return s.Check(p)
}

func (s *scriptedPermissions) Guide(ctx context.Context, p kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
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

func (s *scriptedPermissions) OpenSettings(p kongproto.RemoteHostPermission) error {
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
	perms := &scriptedPermissions{state: kongproto.RemoteHostPermissionDenied}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	state, err := env.mgr.AuthorizePermission(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording)
	if err != nil {
		t.Fatalf("AuthorizePermission: %v", err)
	}
	if state != kongproto.RemoteHostPermissionDenied {
		t.Fatalf("state = %q, want denied", state)
	}
	waitRemoteHostCondition(t, "request and guide", func() bool {
		req, guide, _ := perms.counts()
		return req == 1 && guide == 1
	})
}

func TestRemoteHostAuthorizeReusesRecordedPromptAndSkipsRequest(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{state: kongproto.RemoteHostPermissionDenied}
	env.mgr.env.Permissions = perms
	env.mgr.RecordPrompt(env.mgr.identityLabel(), kongproto.RemoteHostPermissionAccessibility)
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	if _, err := env.mgr.AuthorizePermission(context.Background(), local, kongproto.RemoteHostPermissionAccessibility); err != nil {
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
		state:         kongproto.RemoteHostPermissionDenied,
		requestGrants: true,
	}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	state, err := env.mgr.AuthorizePermission(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording)
	if err != nil {
		t.Fatalf("AuthorizePermission: %v", err)
	}
	// The reply describes the passive state at request time; the system prompt
	// finishes later, off the RPC goroutine.
	if state != kongproto.RemoteHostPermissionDenied {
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
		state:         kongproto.RemoteHostPermissionDenied,
		requestGrants: true,
		requestStart:  make(chan kongproto.RemoteHostPermission, 1),
		requestGate:   make(chan struct{}),
	}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	done := make(chan struct{})
	var state kongproto.RemoteHostPermissionState
	go func() {
		state, _ = env.mgr.AuthorizePermission(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("AuthorizePermission waited for the system prompt")
	}
	if state != kongproto.RemoteHostPermissionDenied {
		t.Fatalf("state = %q, want denied", state)
	}
	select {
	case <-perms.requestStart:
	case <-time.After(time.Second):
		t.Fatal("the system prompt was never requested")
	}
	// A second entry must observe the running flow instead of asking again.
	if _, err := env.mgr.AuthorizePermission(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("second AuthorizePermission: %v", err)
	}
	close(perms.requestGate)
	waitRemoteHostCondition(t, "flow release", func() bool {
		return env.mgr.BeginPermissionFlow(kongproto.RemoteHostPermissionScreenRecording)
	})
	env.mgr.EndPermissionFlow(kongproto.RemoteHostPermissionScreenRecording)
	if req, guide, _ := perms.counts(); req != 1 || guide != 0 {
		t.Fatalf("requests=%d guides=%d, want one request and no guide", req, guide)
	}
}

func TestRemoteHostAuthorizeRechecksPassivelyAfterRequest(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{
		// The system prompt claims success; the passive check still says
		// denied. The guide follows the check, not the prompt result.
		state:        kongproto.RemoteHostPermissionDenied,
		requestState: kongproto.RemoteHostPermissionGranted,
		requestSet:   true,
	}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	if _, err := env.mgr.AuthorizePermission(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("AuthorizePermission: %v", err)
	}
	waitRemoteHostCondition(t, "guide after failed recheck", func() bool {
		req, guide, _ := perms.counts()
		return req == 1 && guide == 1
	})
}

func TestRemoteHostAuthorizeCancelEndsFlowWithoutGuide(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{state: kongproto.RemoteHostPermissionDenied, requestErr: errors.New("cancelled")}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	if _, err := env.mgr.AuthorizePermission(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("AuthorizePermission: %v", err)
	}
	waitRemoteHostCondition(t, "flow release after cancel", func() bool {
		return env.mgr.BeginPermissionFlow(kongproto.RemoteHostPermissionScreenRecording)
	})
	env.mgr.EndPermissionFlow(kongproto.RemoteHostPermissionScreenRecording)
	if req, guide, _ := perms.counts(); req != 1 || guide != 0 {
		t.Fatalf("requests=%d guides=%d, want one request and no guide after cancel", req, guide)
	}
}

func TestRemoteHostGuidePermissionShowsOneCardAtATime(t *testing.T) {
	env := newRemoteHostTestEnv(t, false)
	perms := &scriptedPermissions{state: kongproto.RemoteHostPermissionDenied, guideRelease: make(chan struct{})}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	for i := 0; i < 2; i++ {
		if _, err := env.mgr.GuidePermission(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording); err != nil {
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
	perms := &scriptedPermissions{state: kongproto.RemoteHostPermissionDenied}
	env.mgr.env.Permissions = perms
	local := remoteHostSubject{kind: remoteHostSubjectLocalUI, key: "local-ui", label: "Kong.app"}

	if _, err := env.mgr.OpenSettingsOrGuide(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording); err != nil {
		t.Fatalf("OpenSettingsOrGuide denied: %v", err)
	}
	waitRemoteHostCondition(t, "guide for denied permission", func() bool {
		_, guide, opened := perms.counts()
		return guide == 1 && opened == 0
	})

	perms.mu.Lock()
	perms.state = kongproto.RemoteHostPermissionGranted
	perms.mu.Unlock()
	state, err := env.mgr.OpenSettingsOrGuide(context.Background(), local, kongproto.RemoteHostPermissionScreenRecording)
	if err != nil {
		t.Fatalf("OpenSettingsOrGuide granted: %v", err)
	}
	if state != kongproto.RemoteHostPermissionGranted {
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

func (f *fakeVirtualDisplayBackend) EnsureVirtualDisplay(_ context.Context, w, h int, hidpi bool) (kongproto.RemoteHostDisplay, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensured++
	f.lastW, f.lastH, f.lastHiDPI = w, h, hidpi
	if f.dispID == 0 {
		f.dispID = 9001
	}
	return kongproto.RemoteHostDisplay{ID: f.dispID, Width: w, Height: h, Scale: 2, Name: "Kong Virtual Display"}, nil
}

func (f *fakeVirtualDisplayBackend) DestroyVirtualDisplay(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroyed++
	f.dispID = 0
	return nil
}

func TestRemoteHostChroma444KeyAndVirtualDisplayLifecycle(t *testing.T) {
	base := kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   kongproto.RemoteHostCaptureLive, Codec: kongproto.RemoteHostCodecHEVC, Preset: "high",
	}
	c444 := base
	c444.Chroma444 = true
	if remoteHostEncoderKey(base) == remoteHostEncoderKey(c444) {
		t.Fatal("Chroma444 must produce a distinct encoder sharing key")
	}
	if p := remoteHostResolvePreset("high", kongproto.RemoteHostCaptureLive, kongproto.RemoteHostCodecHEVC); p.MaxHeight < 2560 {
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

func (b *flakyCaptureBackend) Capture(ctx context.Context, encoderID string, opts kongproto.RemoteHostCaptureOptions) iter.Seq2[kongproto.RemoteHostFrame, error] {
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		b.mu.Lock()
		b.attempts++
		attempt := b.attempts
		b.mu.Unlock()
		if attempt == 1 {
			// Simulate transient SCStream reset (display sleep/resolution change).
			yield(kongproto.RemoteHostFrame{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "transient SCStream reset"))
			return
		}
		if !yield(kongproto.RemoteHostFrame{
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
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   kongproto.RemoteHostCaptureLive, Codec: kongproto.RemoteHostCodecH264,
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
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []kongproto.RemoteHostInputEvent{{Kind: "text", Text: "ok"}}); err != nil {
		t.Fatalf("control lease must stay active across capture recovery: %v", err)
	}
	env.mgr.DetachViewer(viewer)
	viewer.Close("done")
}

type alwaysNotFoundCaptureBackend struct {
	*fakeRemoteHostBackend
	mu       sync.Mutex
	attempts int
}

func (b *alwaysNotFoundCaptureBackend) Capture(_ context.Context, _ string, _ kongproto.RemoteHostCaptureOptions) iter.Seq2[kongproto.RemoteHostFrame, error] {
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		b.mu.Lock()
		b.attempts++
		b.mu.Unlock()
		yield(kongproto.RemoteHostFrame{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "The desktop target is no longer available."))
	}
}

func TestRemoteHostRunCaptureStopsAfterRepeatedTargetNotFound(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	notFound := &alwaysNotFoundCaptureBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = notFound
	env.addDevice("dd_a", "iPad", true, true)
	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 144},
		Mode:   kongproto.RemoteHostCaptureLive, Codec: kongproto.RemoteHostCodecH264,
	})

	cConn, sConn := net.Pipe()
	t.Cleanup(func() {
		_ = cConn.Close()
		_ = sConn.Close()
	})
	cWS := kongrpc.NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := kongrpc.NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	viewer := newRemoteHostViewer(env.mgr, res.SessionID, a, sWS)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		env.mgr.DetachViewer(viewer)
		viewer.Close("done")
	})

	errCh := make(chan string, 1)
	go func() {
		_, raw, err := cWS.ReadMessage()
		if err != nil {
			errCh <- ""
			return
		}
		errCh <- string(raw)
	}()

	select {
	case msg := <-errCh:
		if !strings.Contains(msg, `"stream.error"`) || !strings.Contains(msg, kongproto.ErrCodeTargetNotFound) {
			t.Fatalf("expected target_not_found stream.error, got %q", msg)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("timed out waiting for repeated target_not_found to terminate runCapture")
	}

	notFound.mu.Lock()
	attempts := notFound.attempts
	notFound.mu.Unlock()
	if attempts != remoteHostDisplayNotFoundLimit {
		t.Fatalf("expected %d attempts before giving up on display target_not_found, got %d", remoteHostDisplayNotFoundLimit, attempts)
	}

	// The failed-target session must be closed immediately so reconnects never
	// hit 409 (ticket on still-connected session) or leak toward 429 session_limit.
	closedDeadline := time.Now().Add(time.Second)
	for time.Now().Before(closedDeadline) {
		env.mgr.mu.Lock()
		sess := env.mgr.sessions[res.SessionID]
		env.mgr.mu.Unlock()
		if sess == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	env.mgr.mu.Lock()
	stillPresent := env.mgr.sessions[res.SessionID] != nil
	env.mgr.mu.Unlock()
	if stillPresent {
		t.Fatalf("expected terminal target_not_found to close session %s immediately", res.SessionID)
	}
	_, _, tErr := env.mgr.IssueTicket(a, res.SessionID)
	var apiErr *kongproto.APIError
	if !errors.As(tErr, &apiErr) || apiErr.Code != kongproto.ErrCodeSessionExpired {
		t.Fatalf("expected IssueTicket after target_not_found to return session_expired, got %v", tErr)
	}
}

var _ = errors.Is
