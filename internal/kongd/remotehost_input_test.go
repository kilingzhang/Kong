//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// blockingReleaseBackend records the order of native input calls and blocks
// ReleaseInput until the test lets it finish.
type blockingReleaseBackend struct {
	*fakeRemoteHostBackend
	started chan struct{}
	unblock chan struct{}
	once    sync.Once

	mu    sync.Mutex
	order []string
}

func (b *blockingReleaseBackend) ReleaseInput() error {
	b.once.Do(func() { close(b.started) })
	<-b.unblock
	b.mu.Lock()
	b.order = append(b.order, "release")
	b.mu.Unlock()
	return nil
}

func (b *blockingReleaseBackend) SendInput(ctx context.Context, events []kongproto.RemoteHostInputEvent) error {
	b.mu.Lock()
	b.order = append(b.order, "input")
	b.mu.Unlock()
	return b.fakeRemoteHostBackend.SendInput(ctx, events)
}

func (b *blockingReleaseBackend) calls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.order...)
}

func (b *blockingReleaseBackend) resetCalls() {
	b.mu.Lock()
	b.order = nil
	b.mu.Unlock()
}

func TestRemoteHostNextLeaseWaitsForPreviousNativeRelease(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, true)
	backend := &blockingReleaseBackend{
		fakeRemoteHostBackend: env.backend,
		started:               make(chan struct{}),
		unblock:               make(chan struct{}),
	}
	env.mgr.env.Backend = backend

	a := env.desktop(env.mgr, "dd_a")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []kongproto.RemoteHostInputEvent{
		{Kind: "key_down", Key: "a"},
	}); err != nil {
		t.Fatal(err)
	}
	backend.resetCalls()

	releaseDone := make(chan struct{})
	go func() {
		defer close(releaseDone)
		_ = env.mgr.ControlRelease(a, res.SessionID, leaseID)
	}()
	select {
	case <-backend.started:
	case <-time.After(2 * time.Second):
		t.Fatal("native ReleaseInput was never called")
	}

	acquired := make(chan string, 1)
	go func() {
		id, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
		if err != nil {
			acquired <- "error: " + err.Error()
			return
		}
		acquired <- id
	}()
	select {
	case got := <-acquired:
		t.Fatalf("the next lease was granted before the previous release finished: %s", got)
	case <-time.After(100 * time.Millisecond):
	}

	close(backend.unblock)
	<-releaseDone
	var nextLease string
	select {
	case nextLease = <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatal("the next lease was not granted after the release finished")
	}
	if !strings.HasPrefix(nextLease, "lease_") {
		t.Fatalf("next lease = %q", nextLease)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, nextLease, []kongproto.RemoteHostInputEvent{
		{Kind: "key_down", Key: "b"},
	}); err != nil {
		t.Fatal(err)
	}
	order := backend.calls()
	if len(order) != 2 || order[0] != "release" || order[1] != "input" {
		t.Fatalf("native input order = %v, want [release input]", order)
	}
}

func TestRemoteHostRawKeyCodeAndPreciseScrollInput(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_raw", "Mac", true, true)
	a := env.desktop(env.mgr, "dd_raw")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []kongproto.RemoteHostInputEvent{
		{Kind: "key_down", HasKeyCode: true, KeyCode: 55, Modifiers: []string{"cmd"}},
		{Kind: "key_down", HasKeyCode: true, KeyCode: 49, Modifiers: []string{"cmd"}},
		{Kind: "key_up", HasKeyCode: true, KeyCode: 49, Modifiers: []string{"cmd"}},
		{Kind: "scroll", X: 0.5, Y: 0.5, DeltaY: -12, Precise: true, ScrollPhase: "changed"},
	}); err != nil {
		t.Fatalf("SendInput raw keycode + precise scroll failed: %v", err)
	}
	if err := env.mgr.SendInput(context.Background(), a, res.SessionID, leaseID, []kongproto.RemoteHostInputEvent{
		{Kind: "key_down", HasKeyCode: true, KeyCode: 300},
	}); err == nil {
		t.Fatal("expected out-of-range KeyCode to be rejected")
	}
	// Release lease with keycode 55 still held; fallback release must emit key_up with HasKeyCode=true, KeyCode=55.
	env.backend.mu.Lock()
	env.backend.inputs = nil
	env.backend.mu.Unlock()
	if err := env.mgr.ControlRelease(a, res.SessionID, leaseID); err != nil {
		t.Fatal(err)
	}
	env.backend.mu.Lock()
	defer env.backend.mu.Unlock()
	foundRelease := false
	for _, ev := range env.backend.inputs {
		if ev.Kind == "key_up" && ev.HasKeyCode && ev.KeyCode == 55 {
			foundRelease = true
		}
	}
	if !foundRelease {
		t.Fatalf("expected raw key_code 55 release on lease end, got %+v", env.backend.inputs)
	}
}

func TestRemoteHostControlReleaseIdempotentAfterRelease(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_idem", "Mac", true, true)
	a := env.desktop(env.mgr, "dd_idem")
	b := env.desktop(env.mgr, "dd_other")
	res := mustStart(t, env.mgr, a, kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}})
	if err := env.mgr.AttachViewer(newViewer(env.mgr, res.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), a, res.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.mgr.ControlRelease(a, res.SessionID, leaseID); err != nil {
		t.Fatalf("first ControlRelease: %v", err)
	}
	// Repeating release after disconnect/expiry must succeed idempotently for the same owner.
	if err := env.mgr.ControlRelease(a, res.SessionID, leaseID); err != nil {
		t.Fatalf("second idempotent ControlRelease returned error: %v", err)
	}
	// Another device must still be rejected.
	if err := env.mgr.ControlRelease(b, res.SessionID, leaseID); err == nil {
		t.Fatal("expected different subject ControlRelease to be rejected")
	}
}

type fakeAppsRemoteHostBackend struct {
	*fakeRemoteHostBackend
	apps []kongproto.RemoteHostApp
}

func (f *fakeAppsRemoteHostBackend) Apps(context.Context) ([]kongproto.RemoteHostApp, error) {
	return append([]kongproto.RemoteHostApp(nil), f.apps...), nil
}
func (f *fakeAppsRemoteHostBackend) OpenApp(context.Context, string, string) error { return nil }
func (f *fakeAppsRemoteHostBackend) FocusWindow(context.Context, int, uint32, uint32, bool) (kongproto.RemoteHostWindowPlacement, error) {
	return kongproto.RemoteHostWindowPlacement{}, nil
}
func (f *fakeAppsRemoteHostBackend) WindowAction(context.Context, int, uint32, string) error {
	return nil
}
func (f *fakeAppsRemoteHostBackend) RestoreWindows(context.Context) error { return nil }

func TestRemoteHostSendInputFastMouseMoveUsesFastPathAndClampsCoords(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dev-fast", "Trackpad", true, true)
	subj := env.desktop(env.mgr, "dev-fast")
	res, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecH264,
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}
	viewer := newRemoteHostViewer(env.mgr, res.SessionID, subj, nil)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatalf("AttachViewer: %v", err)
	}
	defer env.mgr.DetachViewer(viewer)

	if _, _, err := env.mgr.ControlAcquire(context.Background(), subj, res.SessionID); err != nil {
		t.Fatalf("ControlAcquire: %v", err)
	}
	if err := env.mgr.SendInputFastMouseMove(context.Background(), subj, res.SessionID, kongproto.RemoteHostInputEvent{
		Kind: "mouse_move", X: 1.5, Y: -0.25,
	}); err != nil {
		t.Fatalf("SendInputFastMouseMove: %v", err)
	}
	if err := env.mgr.SendInputFastMouseMove(context.Background(), subj, res.SessionID, kongproto.RemoteHostInputEvent{
		Kind: "key_down", Key: "a",
	}); err == nil {
		t.Fatal("expected SendInputFastMouseMove to reject non-mouse_move event")
	}

	env.backend.mu.Lock()
	defer env.backend.mu.Unlock()
	if len(env.backend.inputs) != 1 {
		t.Fatalf("expected 1 injected input event, got %d", len(env.backend.inputs))
	}
	ev := env.backend.inputs[0]
	if ev.Kind != "mouse_move" || ev.DisplayID != 1 || ev.X != 1 || ev.Y != 0 {
		t.Fatalf("unexpected clamped fast mouse move: %+v", ev)
	}
}

func TestRemoteHostFastMouseMoveCoalescesPendingPositions(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dev-coalesce", "Trackpad", true, true)
	subj := env.desktop(env.mgr, "dev-coalesce")
	res, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecH264,
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}
	viewer := newRemoteHostViewer(env.mgr, res.SessionID, subj, nil)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatalf("AttachViewer: %v", err)
	}
	defer env.mgr.DetachViewer(viewer)
	if _, _, err := env.mgr.ControlAcquire(context.Background(), subj, res.SessionID); err != nil {
		t.Fatalf("ControlAcquire: %v", err)
	}

	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	env.backend.inputHook = func() {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- env.mgr.SendInputFastMouseMove(context.Background(), subj, res.SessionID, kongproto.RemoteHostInputEvent{
			Kind: "mouse_move", X: 0.01, Y: 0.01,
		})
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first pointer move never reached the backend")
	}

	// A burst of 60 Hz moves while injection is blocked must not queue 20
	// separate positions; only the newest one should survive.
	for i := 1; i <= 20; i++ {
		x := float64(i) / 20
		if err := env.mgr.SendInputFastMouseMove(context.Background(), subj, res.SessionID, kongproto.RemoteHostInputEvent{
			Kind: "mouse_move", X: x, Y: x,
		}); err != nil {
			t.Fatalf("coalesced move %d: %v", i, err)
		}
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first move: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		env.backend.mu.Lock()
		inputs := append([]kongproto.RemoteHostInputEvent(nil), env.backend.inputs...)
		env.backend.mu.Unlock()
		if len(inputs) >= 2 || time.Now().After(deadline) {
			if len(inputs) > 3 {
				t.Fatalf("expected coalesced pointer moves, got %d injections", len(inputs))
			}
			if len(inputs) < 2 {
				t.Fatalf("expected first and newest pointer moves, got %d", len(inputs))
			}
			last := inputs[len(inputs)-1]
			if last.X != 1 || last.Y != 1 {
				t.Fatalf("expected newest coalesced position, got %+v", last)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRemoteHostAppsStripsIconsWhenIncludeIconsFalse(t *testing.T) {
	stateDir := remoteHostTempDir(t)
	sock := filepath.Join(stateDir, "s.sock")
	backend := &fakeAppsRemoteHostBackend{
		fakeRemoteHostBackend: &fakeRemoteHostBackend{},
		apps: []kongproto.RemoteHostApp{
			{Name: "Notes", BundleID: "com.apple.Notes", Path: "/System/Applications/Notes.app", Running: true, PID: 77, IconPNG: []byte("png-bytes")},
		},
	}
	srv, err := NewServer(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: sock,
		Endpoint:   "unix://" + sock,
		ServerUI:   true,
	}, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		LocalUIVerifier: fakeLocalUIVerifier{},
		RemoteHostEnv: &kongproto.RemoteHostEnvironment{
			Clock:        newFakeClock().Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Indicator:    &fakeIndicator{},
			Confirmer:    fakeConfirmer{allow: true},
			Backend:      backend,
			Permissions:  fakePermissionChecker{granted: true},
		},
	}))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Shutdown()

	uid, pid := 501, 4242
	principal := kongproto.Principal{
		Kind: "peer", Admission: kongproto.AdmissionPeerCredentials, Transport: "unix",
		Path: "unix", UID: &uid, PID: &pid,
	}

	resDefault, apiErr := srv.remoteHostApps(context.Background(), principal, nil)
	if apiErr != nil {
		t.Fatalf("remoteHostApps(default): %+v", apiErr)
	}
	appsDefault := resDefault.(map[string]any)["apps"].([]kongproto.RemoteHostApp)
	if len(appsDefault) != 1 || len(appsDefault[0].IconPNG) == 0 {
		t.Fatalf("expected default remoteHostApps to preserve IconPNG, got %+v", appsDefault)
	}

	resNoIcons, apiErr := srv.remoteHostApps(context.Background(), principal, json.RawMessage(`{"include_icons":false}`))
	if apiErr != nil {
		t.Fatalf("remoteHostApps(include_icons=false): %+v", apiErr)
	}
	appsNoIcons := resNoIcons.(map[string]any)["apps"].([]kongproto.RemoteHostApp)
	if len(appsNoIcons) != 1 || len(appsNoIcons[0].IconPNG) != 0 || appsNoIcons[0].BundleID != "com.apple.Notes" {
		t.Fatalf("expected include_icons=false to strip IconPNG while preserving metadata, got %+v", appsNoIcons)
	}
}

func remoteHostTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
