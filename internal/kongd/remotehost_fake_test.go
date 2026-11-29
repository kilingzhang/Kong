//go:build !ios && !android

package kongd

import (
	"context"
	"iter"
	"kong/internal/kongrpc"
	"sync"
	"testing"
	"time"
)

type fakeRemoteHostBackend struct {
	mu        sync.Mutex
	displays  []kongrpc.RemoteHostDisplay
	windows   []kongrpc.RemoteHostWindow
	captures  int
	stops     int
	inputs    []kongrpc.RemoteHostInputEvent
	keyframes int
}

func (f *fakeRemoteHostBackend) Info(context.Context) (kongrpc.RemoteHostInfo, error) {
	return kongrpc.RemoteHostInfo{
		Platform: "darwin", BundleID: kongrpc.ServerBundleID, BundlePath: "/Applications/Kong Server.app",
		TeamID: "SD58V5WA54", CDHash: "abc", ProcessID: 42,
	}, nil
}

func (f *fakeRemoteHostBackend) Displays(context.Context) ([]kongrpc.RemoteHostDisplay, error) {
	return f.displays, nil
}

func (f *fakeRemoteHostBackend) Windows(context.Context) ([]kongrpc.RemoteHostWindow, error) {
	return f.windows, nil
}

func (f *fakeRemoteHostBackend) Capture(ctx context.Context, _ string, _ kongrpc.RemoteHostCaptureOptions) iter.Seq2[kongrpc.RemoteHostFrame, error] {
	f.mu.Lock()
	f.captures++
	f.mu.Unlock()
	return func(yield func(kongrpc.RemoteHostFrame, error) bool) {
		if !yield(kongrpc.RemoteHostFrame{
			Data: []byte{0xff, 0xd8, 0xff, 0xd9}, Codec: kongrpc.RemoteHostCodecJPEG,
			Keyframe: true, Width: 100, Height: 50,
		}, nil) {
			return
		}
		<-ctx.Done()
		f.mu.Lock()
		f.stops++
		f.mu.Unlock()
	}
}

func (f *fakeRemoteHostBackend) RequestKeyframe(context.Context, string) error {
	f.mu.Lock()
	f.keyframes++
	f.mu.Unlock()
	return nil
}

func (f *fakeRemoteHostBackend) SendInput(_ context.Context, events []kongrpc.RemoteHostInputEvent) error {
	f.mu.Lock()
	f.inputs = append(f.inputs, events...)
	f.mu.Unlock()
	return nil
}

func (f *fakeRemoteHostBackend) Close() error { return nil }

type fakePermissionChecker struct{ granted bool }

func (f fakePermissionChecker) Check(kongrpc.RemoteHostPermission) (kongrpc.RemoteHostPermissionState, error) {
	if f.granted {
		return kongrpc.RemoteHostPermissionGranted, nil
	}
	return kongrpc.RemoteHostPermissionDenied, nil
}
func (f fakePermissionChecker) Request(context.Context, kongrpc.RemoteHostPermission) (kongrpc.RemoteHostPermissionState, error) {
	return f.Check("")
}
func (f fakePermissionChecker) Guide(context.Context, kongrpc.RemoteHostPermission) (kongrpc.RemoteHostPermissionState, error) {
	return f.Check("")
}
func (f fakePermissionChecker) OpenSettings(kongrpc.RemoteHostPermission) error { return nil }

type fakeIndicator struct {
	mu      sync.Mutex
	fail    bool
	shown   int
	hidden  int
	summary kongrpc.RemoteHostIndicatorSummary
}

func (f *fakeIndicator) Show(_ context.Context, s kongrpc.RemoteHostIndicatorSummary) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return kongrpc.RemoteHostAPIError(kongrpc.ErrCodeIndicatorUnavailable, "no menu bar")
	}
	f.shown++
	f.summary = s
	return nil
}

func (f *fakeIndicator) Update(s kongrpc.RemoteHostIndicatorSummary) {
	f.mu.Lock()
	f.summary = s
	f.mu.Unlock()
}

func (f *fakeIndicator) Hide() {
	f.mu.Lock()
	f.hidden++
	f.mu.Unlock()
}

type fakeConfirmer struct{ allow bool }

func (f fakeConfirmer) ConfirmLocalAction(context.Context, string, string) (bool, error) {
	return f.allow, nil
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type remoteHostTestEnv struct {
	mgr       *RemoteHostManager
	backend   *fakeRemoteHostBackend
	indicator *fakeIndicator
	clock     *fakeClock
	devices   map[string]kongrpc.PairedClientSummary
	secure    bool
	locked    bool
}

func newRemoteHostTestEnv(t *testing.T, granted bool) *remoteHostTestEnv {
	t.Helper()
	clock := newFakeClock()
	backend := &fakeRemoteHostBackend{
		displays: []kongrpc.RemoteHostDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
		windows:  []kongrpc.RemoteHostWindow{{ID: 9, PID: 77, AppName: "Notes", BundleID: "com.apple.Notes", IsOnScreen: true}},
	}
	indicator := &fakeIndicator{}
	env := &remoteHostTestEnv{backend: backend, indicator: indicator, clock: clock, devices: map[string]kongrpc.PairedClientSummary{}}
	env.mgr = newRemoteHostTestManager(t, env, granted)
	return env
}

func newRemoteHostTestManager(t *testing.T, env *remoteHostTestEnv, granted bool) *RemoteHostManager {
	t.Helper()
	m, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		ServerUI:  true,
		Env: kongrpc.RemoteHostEnvironment{
			Clock:        env.clock.Now,
			ScreenLocked: func() bool { return env.locked },
			SecureInput:  func() bool { return env.secure },
			Indicator:    env.indicator,
			Confirmer:    fakeConfirmer{allow: true},
			Backend:      env.backend,
			Permissions:  fakePermissionChecker{granted: granted},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup: func(id string) (kongrpc.PairedClientSummary, bool) {
			c, ok := env.devices[id]
			return c, ok
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

type fakeLocalUIVerifier struct{}

func (fakeLocalUIVerifier) VerifyLocalUI(pid int) bool { return pid == 4242 }

func (e *remoteHostTestEnv) localUI(m *RemoteHostManager) remoteHostSubject {
	return m.Subject(kongrpc.Principal{Kind: "peer", Admission: kongrpc.AdmissionPeerCredentials, Transport: "unix", Path: "unix", UID: intPtr(501), PID: intPtr(4242)})
}

func (e *remoteHostTestEnv) desktop(m *RemoteHostManager, deviceID string) remoteHostSubject {
	return m.Subject(kongrpc.Principal{Kind: "paired_bearer", Admission: kongrpc.AdmissionPairedBearer, Transport: "tsnet", Path: "tailscale", PairedClientID: deviceID})
}

func (e *remoteHostTestEnv) addDevice(deviceID, label string, view, control bool) {
	e.devices[deviceID] = kongrpc.PairedClientSummary{
		ID: deviceID, Label: label, Purpose: kongrpc.PairingPurposeGeneral,
		HostScreenView: view, HostDesktopControl: control, AuthzVersion: 3,
	}
}

func intPtr(v int) *int { return &v }
