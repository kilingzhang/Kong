package main

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/mobilekeepalive"
	"kong/internal/testpreview"

	"kong/internal/ui/chat"
	outboxui "kong/internal/ui/chat/outbox"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

type fakeMobileKeepAliveService struct {
	mu              sync.Mutex
	configs         []mobilekeepalive.Config
	status          mobilekeepalive.Status
	closed          bool
	eventCh         chan mobilekeepalive.Status
	exportCaptureFn func(kind string) (string, error)
}

func newFakeMobileKeepAliveService() *fakeMobileKeepAliveService {
	return &fakeMobileKeepAliveService{
		status:  mobilekeepalive.Status{Supported: true, LastEvent: "ready", BackgroundRemainingSecs: -1},
		eventCh: make(chan mobilekeepalive.Status, 8),
	}
}

func (f *fakeMobileKeepAliveService) Configure(cfg mobilekeepalive.Config) (mobilekeepalive.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configs = append(f.configs, cfg)
	return f.status, nil
}

func (f *fakeMobileKeepAliveService) Status() (mobilekeepalive.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, nil
}

func (f *fakeMobileKeepAliveService) WatchEvents(ctx context.Context) iter.Seq2[mobilekeepalive.Status, error] {
	return func(yield func(mobilekeepalive.Status, error) bool) {
		for {
			select {
			case <-ctx.Done():
				return
			case st, ok := <-f.eventCh:
				if !ok {
					return
				}
				if !yield(st, nil) {
					return
				}
			}
		}
	}
}

func (f *fakeMobileKeepAliveService) ExportRecentCapture(_ context.Context, kind string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.exportCaptureFn != nil {
		return f.exportCaptureFn(kind)
	}
	return "", nil
}

func (f *fakeMobileKeepAliveService) Close() error {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.eventCh)
	}
	f.mu.Unlock()
	return nil
}

func (f *fakeMobileKeepAliveService) snapshotConfigs() []mobilekeepalive.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mobilekeepalive.Config(nil), f.configs...)
}

func (f *fakeMobileKeepAliveService) lastConfig() (mobilekeepalive.Config, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.configs) == 0 {
		return mobilekeepalive.Config{}, false
	}
	return f.configs[len(f.configs)-1], true
}

func TestNetworkPreferencesBackgroundKeepAliveDefaultAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "preferences.json")

	// Legacy preferences without "backgroundKeepAlive" must default to enabled.
	if err := os.WriteFile(path, []byte(`{"version":1,"network":{"relaySource":"off"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readPreferences(path)
	if err != nil {
		t.Fatalf("readPreferences legacy: %v", err)
	}
	if !loaded.Network.BackgroundKeepAlive {
		t.Fatal("expected legacy preferences without backgroundKeepAlive key to default to true")
	}

	// Explicit false must round-trip cleanly.
	loaded.Network.BackgroundKeepAlive = false
	if err := writePreferences(path, loaded); err != nil {
		t.Fatalf("writePreferences: %v", err)
	}
	reloaded, err := readPreferences(path)
	if err != nil {
		t.Fatalf("readPreferences explicit false: %v", err)
	}
	if reloaded.Network.BackgroundKeepAlive {
		t.Fatal("expected explicit backgroundKeepAlive=false to persist across reloads")
	}
}

func TestMobileKeepAliveSyncTracksConnectionsAndDirtyChecks(t *testing.T) {
	a := newApp()
	isDesktop := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &isDesktop
	fake := newFakeMobileKeepAliveService()
	a.mobileRuntime().KeepAlive.Backend = fake

	a.mobileRuntime().StartKeepAliveRuntime()
	defer a.mobileRuntime().StopKeepAliveRuntime()

	// Initial state: enabled, 0 remote hosts -> ActiveConnections=0 (zero idle audio).
	cfgs := fake.snapshotConfigs()
	if len(cfgs) != 1 || !cfgs[0].Enabled || !cfgs[0].SilentAudio || cfgs[0].ActiveConnections != 0 {
		t.Fatalf("unexpected initial keepalive config: %+v", cfgs)
	}

	// Repeated sync with unchanged state must be dirty-checked (no duplicate FFI calls).
	a.mobileRuntime().SyncKeepAlive()
	if got := len(fake.snapshotConfigs()); got != 1 {
		t.Fatalf("expected dirty check to skip redundant Configure call, got %d calls", got)
	}

	// Simulate an active ingress gateway connection on mobile.
	gw := newFakeGateway("host:mac-1")
	a.setTestGateway(gw)
	a.mobileRuntime().SyncKeepAlive()

	cfgs = fake.snapshotConfigs()
	if len(cfgs) != 2 || cfgs[1].ActiveConnections != 1 || !cfgs[1].Enabled || !cfgs[1].SilentAudio {
		t.Fatalf("expected ActiveConnections=1 after host connect, got %+v", cfgs)
	}

	// Disabling user preference immediately disarms background keep-alive.
	a.prefs.Network.BackgroundKeepAlive = false
	a.preferencesChanged()

	cfgs = fake.snapshotConfigs()
	if len(cfgs) != 3 || cfgs[2].Enabled || cfgs[2].SilentAudio || cfgs[2].ActiveConnections != 0 {
		t.Fatalf("expected keepalive disarmed when preference turned off, got %+v", cfgs)
	}

	// Re-enabling and then disconnecting the gateway drops ActiveConnections back to 0.
	a.prefs.Network.BackgroundKeepAlive = true
	a.preferencesChanged()
	a.setTestGateway(nil)
	a.mobileRuntime().SyncKeepAlive()

	cfgs = fake.snapshotConfigs()
	last := cfgs[len(cfgs)-1]
	if !last.Enabled || last.ActiveConnections != 0 {
		t.Fatalf("expected ActiveConnections=0 after gateway disconnect, got %+v", last)
	}
}

// TestWhatKeepsAPhoneAwake checks what counts as a task when the app leaves
// the screen.
func TestWhatKeepsAPhoneAwake(t *testing.T) {
	quiet := func() *app {
		a := newApp()
		a.chatCtrl().ApplyAgentIndex(scaleBenchIndex(3))
		for i := range a.chatCtrl().State.Index.Sessions {
			sess := &a.chatCtrl().State.Index.Sessions[i]
			sess.Status, sess.TurnStartedAt = "idle", nil
		}
		return a
	}
	if host := (&mobileRuntimeHost{a: quiet()}); host.HasTasks() {
		t.Fatal("a phone with nothing to do says it has a task")
	}
	for name, begin := range map[string]func(a *app){
		"an agent works": func(a *app) { a.chatCtrl().State.Index.Sessions[2].Status = "running" },
		"an agent waits for an answer": func(a *app) {
			id := a.chatCtrl().State.Index.Sessions[1].ID
			a.chatCtrl().State.Sessions[id] = &chat.SessionView{PendingRequests: []agentproto.PendingRequest{{}}}
		},
		"a message waits for its computer": func(a *app) {
			a.outbox().TestRetryDelay = time.Hour
			a.outbox().Enqueue(outboxui.EnqueueRequest{SessionID: "s1", Prompt: "hello"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := quiet()
			begin(a)
			if !(&mobileRuntimeHost{a: a}).HasTasks() {
				t.Fatal("the phone would sleep over it")
			}
		})
	}
}

func TestMobileKeepAliveSettingsToggleUI(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	isDesktop := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &isDesktop
	fake := newFakeMobileKeepAliveService()
	a.mobileRuntime().KeepAlive.Backend = fake
	a.mobileRuntime().StartKeepAliveRuntime()
	defer a.mobileRuntime().StopKeepAliveRuntime()

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	a.settings.NavigateSubpage("network")
	tt := testpreview.NewTester(t, func() {
		a.inWindowLook(nil, func(l windowLook) {
			_, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(l.Theme)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
				a.subsystems.devices.RenderDevicesSettings(l.Palette, card, "network")
			})
		})
	}, 390, 960)
	tt.Frame()

	if !tt.HasText("Stay Connected in Background") {
		t.Fatal("expected English settings row for Stay Connected in Background")
	}

	sw, ok := tt.AccessByRole(ui.RoleSwitch, "Stay Connected in Background")
	if !ok {
		t.Fatal("expected accessible Stay Connected in Background switch")
	}
	tt.ClickAt(ui.Point{X: sw.Bounds.X + sw.Bounds.W/2, Y: sw.Bounds.Y + sw.Bounds.H/2})
	tt.Frame()
	if a.prefs.Network.BackgroundKeepAlive {
		t.Fatal("expected clicking switch to disable BackgroundKeepAlive")
	}
	if cfg, ok := fake.lastConfig(); !ok || cfg.Enabled {
		t.Fatalf("expected native keep-alive backend disabled after toggle, got ok=%v cfg=%+v", ok, cfg)
	}

	// Click again to re-enable.
	tt.ClickAt(ui.Point{X: sw.Bounds.X + sw.Bounds.W/2, Y: sw.Bounds.Y + sw.Bounds.H/2})
	tt.Frame()
	if !a.prefs.Network.BackgroundKeepAlive {
		t.Fatal("expected second click to re-enable BackgroundKeepAlive")
	}
	if cfg, ok := fake.lastConfig(); !ok || !cfg.Enabled {
		t.Fatalf("expected native keep-alive backend re-enabled after second toggle, got ok=%v cfg=%+v", ok, cfg)
	}

	// Verify Chinese localization switches live.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if !tt.HasText("后台保持连接") {
		t.Fatal("expected Simplified Chinese settings row for 后台保持连接")
	}
}
