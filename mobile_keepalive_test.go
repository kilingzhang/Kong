package main

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"kong/internal/agentproto"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/internal/mobilekeepalive"
	"kong/internal/testpreview"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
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

// perConnBlackholeProxy can blackhole only existing sockets (simulating an iOS
// suspended socket whose NAT mapping died) while still accepting fresh sockets
// (simulating the app resuming in foreground on a live network).
type perConnBlackholeProxy struct {
	ln     net.Listener
	target string

	mu     sync.Mutex
	active []*proxiedConn
}

type proxiedConn struct {
	in        net.Conn
	out       net.Conn
	blackhole atomic.Bool
}

func newPerConnBlackholeProxy(t *testing.T, target string) *perConnBlackholeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	p := &perConnBlackholeProxy{ln: ln, target: target}
	go p.acceptLoop()
	t.Cleanup(func() { p.Close() })
	return p
}

func (p *perConnBlackholeProxy) Addr() string { return p.ln.Addr().String() }

func (p *perConnBlackholeProxy) BlackholeExisting() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.active {
		c.blackhole.Store(true)
	}
}

func (p *perConnBlackholeProxy) Close() {
	_ = p.ln.Close()
	p.mu.Lock()
	conns := append([]*proxiedConn(nil), p.active...)
	p.active = nil
	p.mu.Unlock()
	for _, c := range conns {
		_ = c.in.Close()
		_ = c.out.Close()
	}
}

func (p *perConnBlackholeProxy) acceptLoop() {
	for {
		in, err := p.ln.Accept()
		if err != nil {
			return
		}
		out, err := net.DialTimeout("tcp", p.target, 3*time.Second)
		if err != nil {
			_ = in.Close()
			continue
		}
		pc := &proxiedConn{in: in, out: out}
		p.mu.Lock()
		p.active = append(p.active, pc)
		p.mu.Unlock()
		go p.pipe(pc, out, in)
		go p.pipe(pc, in, out)
	}
}

func (p *perConnBlackholeProxy) pipe(pc *proxiedConn, dst, src net.Conn) {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 && !pc.blackhole.Load() {
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				return
			}
		}
		if err != nil {
			if !pc.blackhole.Load() {
				_ = dst.Close()
			}
			return
		}
	}
}

func isolateMobileKeepAliveTestEnv(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	binDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", binDir)
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CLAUDE_BINARY_PATH", "")
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")
	t.Setenv("KONG_STATE_DIR", "")
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
}

func TestMobileResumeDetectsZombieAndFastResumesWithToken(t *testing.T) {
	isolateMobileKeepAliveTestEnv(t)
	stateDir := t.TempDir()
	sockPath := filepath.Join(stateDir, "kong.sock")
	tmpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	tcpAddr := tmpLn.Addr().String()
	_ = tmpLn.Close()

	srv, err := kongd.NewServer(daemonctl.Config{
		StateDir:       stateDir,
		SocketPath:     sockPath,
		Endpoint:       "unix://" + sockPath,
		ExtraListeners: []string{"tcp://" + tcpAddr},
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srvCtx, cancelSrv := context.WithCancel(context.Background())
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		cancelSrv()
		<-srvDone
	})

	waitMobileKeepAliveCondition(t, 5*time.Second, func() bool {
		c, dErr := net.DialTimeout("tcp", tcpAddr, 100*time.Millisecond)
		if dErr == nil {
			_ = c.Close()
			return true
		}
		return false
	}, "remote kongd TCP listener")

	proxy := newPerConnBlackholeProxy(t, tcpAddr)

	a := newApp()
	isDesktop := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &isDesktop
	a.mobileRuntime().KeepAlive.ProbeTimeout = 200 * time.Millisecond
	fake := newFakeMobileKeepAliveService()
	a.mobileRuntime().KeepAlive.Backend = fake
	a.mobileRuntime().StartKeepAliveRuntime()
	t.Cleanup(func() {
		a.mobileRuntime().StopKeepAliveRuntime()
		a.gwMgr().ShutdownRemoteHub()
	})

	cli, boot, err := kongrpc.Connect(context.Background(), kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir: stateDir,
			Endpoint: "ws://" + proxy.Addr(),
		},
		ClientLabel: "test-mobile-keepalive",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect initial mobile gateway: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	a.server.Cfg.Endpoint = "ws://" + proxy.Addr()
	a.server.Client = cli
	a.server.Connected = true
	a.server.Status = boot.ServerStatus
	a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(cli), "mac-studio", "Mac Studio", "tcp", 0)

	origClient := a.activeKongdClient()
	origClientID, _, _, _ := origClient.Info()
	if origClientID == "" {
		t.Fatal("expected non-empty initial clientID")
	}

	// Simulate OS background suspension / silent NAT expiry on the existing TCP flow,
	// while fresh dials still succeed once the app wakes in foreground.
	proxy.BlackholeExisting()

	// Trigger foreground resume wake: must detect zombie via Ping and resume with reconnect_token.
	a.mobileRuntime().OnConnectionWake("keepalive_foreground")

	waitMobileKeepAliveCondition(t, 5*time.Second, func() bool {
		c := a.activeKongdClient()
		if c == nil {
			return false
		}
		_, _, resumed, _ := c.Info()
		return resumed
	}, "fast token resume after zombie detection")

	curClient := a.activeKongdClient()
	resumedClientID, _, resumed, _ := curClient.Info()
	if !resumed {
		t.Fatal("expected client.Info().resumed == true after fast resume")
	}
	if resumedClientID != origClientID {
		t.Fatalf("expected fast resume to preserve clientID %q, got %q", origClientID, resumedClientID)
	}
	if curClient != origClient {
		t.Fatal("expected in-place fast resume to reuse existing kongd.Client")
	}
}

func TestMobileFastResumeReattachesActiveSessionAndReplaysEvents(t *testing.T) {
	isolateMobileKeepAliveTestEnv(t)
	stateDir := t.TempDir()
	sockPath := filepath.Join(stateDir, "kong.sock")
	tmpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	tcpAddr := tmpLn.Addr().String()
	_ = tmpLn.Close()

	srv, err := kongd.NewServer(daemonctl.Config{
		StateDir:       stateDir,
		SocketPath:     sockPath,
		Endpoint:       "unix://" + sockPath,
		ExtraListeners: []string{"tcp://" + tcpAddr},
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srvCtx, cancelSrv := context.WithCancel(context.Background())
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		cancelSrv()
		<-srvDone
	})

	waitMobileKeepAliveCondition(t, 5*time.Second, func() bool {
		c, dErr := net.DialTimeout("tcp", tcpAddr, 100*time.Millisecond)
		if dErr == nil {
			_ = c.Close()
			return true
		}
		return false
	}, "remote kongd TCP listener")

	proxy := newPerConnBlackholeProxy(t, tcpAddr)

	mainCh := make(chan func(), 256)
	mainStop := make(chan struct{})
	mainDone := make(chan struct{})
	go func() {
		defer close(mainDone)
		for {
			select {
			case fn := <-mainCh:
				if fn != nil {
					fn()
				}
			case <-mainStop:
				return
			}
		}
	}()
	enqueueMain := func(fn func()) {
		select {
		case mainCh <- fn:
		case <-mainStop:
		}
	}
	onMain := func(fn func()) {
		done := make(chan struct{})
		enqueueMain(func() {
			defer close(done)
			fn()
		})
		select {
		case <-done:
		case <-mainStop:
		}
	}
	t.Cleanup(func() {
		close(mainStop)
		<-mainDone
	})

	a := newApp()
	isDesktop := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &isDesktop
	a.winLifecycle.runtimeReady = true
	a.shell().Dispatch.RunOnMainHook = enqueueMain
	a.chatCtrl().State.BinCodex.BinaryDispatchMain = enqueueMain
	a.mobileRuntime().KeepAlive.ProbeTimeout = 200 * time.Millisecond
	fake := newFakeMobileKeepAliveService()
	a.mobileRuntime().KeepAlive.Backend = fake
	a.mobileRuntime().StartKeepAliveRuntime()
	t.Cleanup(func() {
		onMain(func() {
			a.mobileRuntime().StopKeepAliveRuntime()
			a.gwMgr().ShutdownRemoteHub()
		})
	})

	var evMu sync.Mutex
	var seenTitles []string
	recordEvent := func(ev kongrpc.SequencedEvent) {
		switch ev.Type {
		case "agent_session_event":
			var sev agentproto.SessionEvent
			if json.Unmarshal(ev.Data, &sev) == nil && sev.Item != nil && sev.Item.SchedulerEvent != nil {
				evMu.Lock()
				seenTitles = append(seenTitles, sev.Item.SchedulerEvent.Title)
				evMu.Unlock()
			}
		case "agent_session_events_batch":
			var batch []agentproto.SessionEvent
			if json.Unmarshal(ev.Data, &batch) == nil {
				evMu.Lock()
				for _, sev := range batch {
					if sev.Item != nil && sev.Item.SchedulerEvent != nil {
						seenTitles = append(seenTitles, sev.Item.SchedulerEvent.Title)
					}
				}
				evMu.Unlock()
			}
		}
	}
	hasSeenTitle := func(want string) bool {
		evMu.Lock()
		defer evMu.Unlock()
		for _, title := range seenTitles {
			if title == want {
				return true
			}
		}
		return false
	}

	const initialGen uint64 = 1
	cli, boot, err := kongrpc.Connect(context.Background(), kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir: stateDir,
			Endpoint: "ws://" + proxy.Addr(),
		},
		ClientLabel: "test-mobile-fast-resume-attach",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			recordEvent(ev)
			a.gwMgr().HandleGatewaySequencedEvent(initialGen, ev)
		},
	})
	if err != nil {
		t.Fatalf("connect initial mobile gateway: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	repoDir := t.TempDir()
	var projResp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cli.Call(context.Background(), "agent.project.add", map[string]any{
		"name":      "FastResumeProj",
		"root_path": repoDir,
	}, &projResp); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessResp struct {
		Session agentproto.Session       `json:"session"`
		Index   agentproto.IndexSnapshot `json:"index"`
	}
	if _, err := cli.Call(context.Background(), "agent.session.create", map[string]any{
		"project_id": projResp.Project.ID,
		"title":      "Fast Resume Stream",
	}, &sessResp); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	sid := sessResp.Session.ID

	onMain(func() {
		a.server.Gen = initialGen
		a.server.Cfg.Endpoint = "ws://" + proxy.Addr()
		a.server.Client = cli
		a.server.Connected = true
		a.server.Status = boot.ServerStatus
		a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(cli), "mac-studio", "Mac Studio", "tcp", 0)
		wl := a.wsCtrl().EnsureLayout()
		var blk *UIBlock
		for _, cand := range wl.Blocks {
			if cand != nil && cand.Kind == blockKindAgentChat {
				blk = cand
				break
			}
		}
		if blk == nil {
			blk = &UIBlock{ID: "mobile-chat", Kind: blockKindAgentChat}
			wl.Blocks[blk.ID] = blk
		}
		blk.SessionID = sid
		a.chatCtrl().ReconcileAgentServerConnected(sessResp.Index, true, false)
	})

	waitMobileKeepAliveCondition(t, 5*time.Second, func() bool {
		var ok bool
		onMain(func() {
			sv := a.chatCtrl().State.EnsureSessionView(sid)
			ok = sv.Hydration.Hydrated && !sv.Hydration.AttachInFlight && a.chatCtrl().State.Attached[sid]
		})
		return ok
	}, "initial session attach")

	// 1. Confirm live session events arrive before the blackhole.
	srv.AgentService().EmitSchedulerEvent(sid, agentproto.SchedulerEventMeta{
		Module:    "goal",
		EventKind: "goal_set",
		Title:     "before-drop",
	})
	var origAttachOp uint64
	waitMobileKeepAliveCondition(t, 5*time.Second, func() bool {
		var seq uint64
		onMain(func() {
			sv := a.chatCtrl().State.EnsureSessionView(sid)
			seq = sv.LastSeq
			origAttachOp = sv.Hydration.AttachOp
		})
		return hasSeenTitle("before-drop") && seq > 0
	}, "initial live session event")

	// 2. Blackhole existing TCP flow and emit a missed event while disconnected.
	proxy.BlackholeExisting()
	srv.AgentService().EmitSchedulerEvent(sid, agentproto.SchedulerEventMeta{
		Module:    "goal",
		EventKind: "goal_updated",
		Title:     "missed-during-drop",
	})

	// 3. Foreground wake detects zombie, fast-resumes with reconnect_token, and must
	// re-attach the active session on the new controlConn + replay missed events.
	onMain(func() {
		a.mobileRuntime().OnConnectionWake("keepalive_foreground")
	})

	waitMobileKeepAliveCondition(t, 5*time.Second, func() bool {
		_, _, resumed, _ := cli.Info()
		if !resumed {
			return false
		}
		var ok bool
		onMain(func() {
			sv := a.chatCtrl().State.EnsureSessionView(sid)
			ok = sv.Hydration.AttachOp > origAttachOp && !sv.Hydration.AttachInFlight && a.chatCtrl().State.Attached[sid]
		})
		return ok
	}, "fast resume re-attach on new controlConn")

	waitMobileKeepAliveCondition(t, 5*time.Second, func() bool {
		return hasSeenTitle("missed-during-drop")
	}, "replayed event after fast resume")

	// 4. Subsequent live events must continue streaming on the resumed controlConn.
	srv.AgentService().EmitSchedulerEvent(sid, agentproto.SchedulerEventMeta{
		Module:    "goal",
		EventKind: "goal_completed",
		Title:     "live-after-resume",
	})
	waitMobileKeepAliveCondition(t, 5*time.Second, func() bool {
		return hasSeenTitle("live-after-resume")
	}, "live event after fast resume")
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
	a.settings.NavigateSubpage("network_advanced")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		_, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.Column(c).Fill().Padding(16).Children(func() {
			a.subsystems.devices.RenderDevicesSettings(c, p, card)
		})
	}, 390, 960)
	tt.Frame()

	if !tt.HasText("Background Keep-Alive") {
		t.Fatal("expected English settings row for Background Keep-Alive")
	}

	sw, ok := tt.AccessByRole(ui.RoleSwitch, "Background Keep-Alive")
	if !ok {
		t.Fatal("expected accessible Background Keep-Alive switch")
	}
	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tt.Frame()
	if a.prefs.Network.BackgroundKeepAlive {
		t.Fatal("expected clicking switch to disable BackgroundKeepAlive")
	}
	if cfg, ok := fake.lastConfig(); !ok || cfg.Enabled {
		t.Fatalf("expected native keep-alive backend disabled after toggle, got ok=%v cfg=%+v", ok, cfg)
	}

	// Click again to re-enable.
	tt.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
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
	if !tt.HasText("后台连接保活") {
		t.Fatal("expected Simplified Chinese settings row for 后台连接保活")
	}
}

func waitMobileKeepAliveCondition(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}
