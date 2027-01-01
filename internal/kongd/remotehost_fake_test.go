//go:build !ios && !android

package kongd

import (
	"context"
	"iter"
	"kong/internal/kongproto"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeRemoteHostBackend struct {
	inputHook func()
	mu        sync.Mutex
	displays  []kongproto.RemoteHostDisplay
	windows   []kongproto.RemoteHostWindow
	captures  int
	stops     int
	frames    int
	inputs    []kongproto.RemoteHostInputEvent
	keyframes int
	wanted    map[string]chan struct{}
}

func (f *fakeRemoteHostBackend) Info(context.Context) (kongproto.RemoteHostInfo, error) {
	return kongproto.RemoteHostInfo{
		Platform: "darwin", BundleID: kongproto.ServerBundleID, BundlePath: "/Applications/Kong Server.app",
		TeamID: "SD58V5WA54", CDHash: "abc", ProcessID: 42,
	}, nil
}

func (f *fakeRemoteHostBackend) Displays(context.Context) ([]kongproto.RemoteHostDisplay, error) {
	return f.displays, nil
}

func (f *fakeRemoteHostBackend) Windows(context.Context) ([]kongproto.RemoteHostWindow, error) {
	return f.windows, nil
}

func (f *fakeRemoteHostBackend) Capture(ctx context.Context, encoderID string, _ kongproto.RemoteHostCaptureOptions, _ kongproto.RemoteHostStreamLimits) iter.Seq2[kongproto.RemoteHostFrame, error] {
	wanted := make(chan struct{}, 1)
	f.mu.Lock()
	f.captures++
	if f.wanted == nil {
		f.wanted = make(map[string]chan struct{})
	}
	f.wanted[encoderID] = wanted
	f.mu.Unlock()
	picture := kongproto.RemoteHostFrame{
		Data: []byte{0xff, 0xd8, 0xff, 0xd9}, Codec: kongproto.RemoteHostCodecJPEG,
		Keyframe: true, Width: 100, Height: 50,
	}
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		if !yield(picture, nil) {
			return
		}
		// Counted only after runCapture finished processing the frame, so tests
		// can synchronize on a capture pipeline that is already live.
		f.mu.Lock()
		f.frames++
		f.mu.Unlock()
		// Nothing moves on this screen, so another picture comes when asked for.
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-wanted:
				if !yield(picture, nil) {
					return
				}
			}
		}
		f.mu.Lock()
		f.stops++
		f.mu.Unlock()
	}
}

// framesYielded reports how many capture pipelines delivered their first frame.
func (f *fakeRemoteHostBackend) framesYielded() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.frames
}

func (f *fakeRemoteHostBackend) RequestKeyframe(_ context.Context, encoderID string) error {
	f.mu.Lock()
	f.keyframes++
	wanted := f.wanted[encoderID]
	f.mu.Unlock()
	select {
	case wanted <- struct{}{}:
	default:
	}
	return nil
}

func (f *fakeRemoteHostBackend) SendInput(_ context.Context, events []kongproto.RemoteHostInputEvent) error {
	if f.inputHook != nil {
		f.inputHook()
	}
	f.mu.Lock()
	f.inputs = append(f.inputs, events...)
	f.mu.Unlock()
	return nil
}

func (f *fakeRemoteHostBackend) Close() error { return nil }

type fakePermissionChecker struct{ granted bool }

func (f fakePermissionChecker) Check(kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	if f.granted {
		return kongproto.RemoteHostPermissionGranted, nil
	}
	return kongproto.RemoteHostPermissionDenied, nil
}
func (f fakePermissionChecker) Request(context.Context, kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return f.Check("")
}
func (f fakePermissionChecker) Guide(context.Context, kongproto.RemoteHostPermission) (kongproto.RemoteHostPermissionState, error) {
	return f.Check("")
}
func (f fakePermissionChecker) OpenSettings(kongproto.RemoteHostPermission) error { return nil }

type fakeIndicator struct {
	mu      sync.Mutex
	fail    bool
	shown   int
	hidden  int
	summary kongproto.RemoteHostIndicatorSummary
}

func (f *fakeIndicator) Show(_ context.Context, s kongproto.RemoteHostIndicatorSummary) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeIndicatorUnavailable, "no menu bar")
	}
	f.shown++
	f.summary = s
	return nil
}

func (f *fakeIndicator) Update(s kongproto.RemoteHostIndicatorSummary) {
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
	secure    bool
	locked    atomic.Bool
}

func newRemoteHostTestEnv(t *testing.T, granted bool) *remoteHostTestEnv {
	t.Helper()
	clock := newFakeClock()
	backend := &fakeRemoteHostBackend{
		displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 1728, Height: 1117, Scale: 2, IsMain: true}},
		windows:  []kongproto.RemoteHostWindow{{ID: 9, PID: 77, AppName: "Notes", BundleID: "com.apple.Notes", IsOnScreen: true}},
	}
	indicator := &fakeIndicator{}
	env := &remoteHostTestEnv{backend: backend, indicator: indicator, clock: clock}
	env.mgr = newRemoteHostTestManager(t, env, granted)
	return env
}

func newRemoteHostTestManager(t *testing.T, env *remoteHostTestEnv, granted bool) *RemoteHostManager {
	t.Helper()
	m, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:  t.TempDir(),
		ServerDir: t.TempDir(),
		ServerUI:  true,
		Env: kongproto.RemoteHostEnvironment{
			Clock:        env.clock.Now,
			ScreenLocked: func() bool { return env.locked.Load() },
			SecureInput:  func() bool { return env.secure },
			Indicator:    env.indicator,
			Confirmer:    fakeConfirmer{allow: true},
			Backend:      env.backend,
			Permissions:  fakePermissionChecker{granted: granted},
		},
		LocalUIVerifier: fakeLocalUIVerifier{},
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
	return m.Subject(kongproto.Principal{Kind: "peer", Admission: kongproto.AdmissionPeerCredentials, Transport: "unix", Path: "unix", UID: intPtr(501), PID: intPtr(4242)})
}

// desktop is one of the user's devices, named by its device key.
func (e *remoteHostTestEnv) desktop(m *RemoteHostManager, deviceKey string) remoteHostSubject {
	return m.Subject(deviceTestPrincipal(deviceKey))
}

func intPtr(v int) *int { return &v }
