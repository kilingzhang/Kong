//go:build !ios && !android

package kongd

import (
	"context"
	"iter"
	"sync"
	"testing"
	"time"
)

type fakeHostCapBackend struct {
	mu        sync.Mutex
	displays  []HostCapDisplay
	windows   []HostCapWindow
	captures  int
	stops     int
	inputs    []HostCapInputEvent
	keyframes int
}

func (f *fakeHostCapBackend) Info(context.Context) (HostCapInfo, error) {
	return HostCapInfo{
		Platform: "darwin", BundleID: ServerBundleID, BundlePath: "/Applications/Kong Server.app",
		TeamID: "SD58V5WA54", CDHash: "abc", ProcessID: 42,
	}, nil
}

func (f *fakeHostCapBackend) Displays(context.Context) ([]HostCapDisplay, error) {
	return f.displays, nil
}

func (f *fakeHostCapBackend) Windows(context.Context) ([]HostCapWindow, error) {
	return f.windows, nil
}

func (f *fakeHostCapBackend) Capture(ctx context.Context, _ string, _ HostCapCaptureOptions) iter.Seq2[HostCapFrame, error] {
	f.mu.Lock()
	f.captures++
	f.mu.Unlock()
	return func(yield func(HostCapFrame, error) bool) {
		if !yield(HostCapFrame{
			Data: []byte{0xff, 0xd8, 0xff, 0xd9}, Codec: HostCapCodecJPEG,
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

func (f *fakeHostCapBackend) RequestKeyframe(context.Context, string) error {
	f.mu.Lock()
	f.keyframes++
	f.mu.Unlock()
	return nil
}

func (f *fakeHostCapBackend) SendInput(_ context.Context, events []HostCapInputEvent) error {
	f.mu.Lock()
	f.inputs = append(f.inputs, events...)
	f.mu.Unlock()
	return nil
}

func (f *fakeHostCapBackend) Close() error { return nil }

type fakePermissionChecker struct{ granted bool }

func (f fakePermissionChecker) Check(HostCapPermission) (HostCapPermissionState, error) {
	if f.granted {
		return HostCapPermissionGranted, nil
	}
	return HostCapPermissionDenied, nil
}
func (f fakePermissionChecker) Request(context.Context, HostCapPermission) (HostCapPermissionState, error) {
	return f.Check("")
}
func (f fakePermissionChecker) Guide(context.Context, HostCapPermission) (HostCapPermissionState, error) {
	return f.Check("")
}
func (f fakePermissionChecker) OpenSettings(HostCapPermission) error { return nil }

type fakeIndicator struct {
	mu      sync.Mutex
	fail    bool
	shown   int
	hidden  int
	summary HostCapIndicatorSummary
}

func (f *fakeIndicator) Show(_ context.Context, s HostCapIndicatorSummary) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return HostCapAPIError(ErrCodeIndicatorUnavailable, "no menu bar")
	}
	f.shown++
	f.summary = s
	return nil
}

func (f *fakeIndicator) Update(s HostCapIndicatorSummary) {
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

type hostCapTestEnv struct {
	mgr      *HostCapManager
	backend  *fakeHostCapBackend
	indicator *fakeIndicator
	clock    *fakeClock
	devices  map[string]PairedClientSummary
	secure   bool
	locked   bool
}

func newHostCapTestEnv(t *testing.T, granted bool) *hostCapTestEnv {
	t.Helper()
	clock := newFakeClock()
	backend := &fakeHostCapBackend{
		displays: []HostCapDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
		windows:  []HostCapWindow{{ID: 9, PID: 77, AppName: "Notes", BundleID: "com.apple.Notes", IsOnScreen: true}},
	}
	indicator := &fakeIndicator{}
	env := &hostCapTestEnv{backend: backend, indicator: indicator, clock: clock, devices: map[string]PairedClientSummary{}}
	env.mgr = newHostCapTestManager(t, env, granted)
	return env
}

func newHostCapTestManager(t *testing.T, env *hostCapTestEnv, granted bool) *HostCapManager {
	t.Helper()
	m, err := NewHostCapManager(HostCapManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		ServerUI:  true,
		Env: HostCapEnvironment{
			Clock:        env.clock.Now,
			ScreenLocked: func() bool { return env.locked },
			SecureInput:  func() bool { return env.secure },
			Indicator:    env.indicator,
			Confirmer:    fakeConfirmer{allow: true},
			Backend:      env.backend,
			Permissions:  fakePermissionChecker{granted: granted},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
		DeviceLookup: func(id string) (PairedClientSummary, bool) {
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

func (e *hostCapTestEnv) localUI(m *HostCapManager) hostCapSubject {
	return m.Subject(Principal{Kind: "peer", Admission: AdmissionPeerCredentials, Transport: "unix", Path: "unix", UID: intPtr(501), PID: intPtr(4242)})
}

func (e *hostCapTestEnv) desktop(m *HostCapManager, deviceID string) hostCapSubject {
	return m.Subject(Principal{Kind: "paired_bearer", Admission: AdmissionPairedBearer, Transport: "tsnet", Path: "tailscale", PairedClientID: deviceID})
}

func (e *hostCapTestEnv) addDevice(deviceID, label string, view, control bool) {
	e.devices[deviceID] = PairedClientSummary{
		ID: deviceID, Label: label, Purpose: HostCapPurposeGeneral,
		HostScreenView: view, HostDesktopControl: control, AuthzVersion: 3,
	}
}

func intPtr(v int) *int { return &v }
