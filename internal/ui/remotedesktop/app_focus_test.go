package remotedesktop

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
)

// asyncFakeHost wraps fakeHost so PostHubUIUpdate and RunHubUIUpdate execute
// asynchronously on a dedicated UI goroutine after a short scheduling delay,
// matching production GatewayManager.PostHubUIUpdate behavior and letting -race
// catch synchronous state readback bugs.
type asyncFakeHost struct {
	*fakeHost
	queue  chan func()
	stopCh chan struct{}
	once   sync.Once
	wg     sync.WaitGroup
}

func newAsyncTestController(t *testing.T) (*Controller, *asyncFakeHost) {
	t.Helper()
	base := &fakeHost{
		desktop:         false,
		phone:           true,
		lang:            "en",
		stateDir:        t.TempDir(),
		clientLabel:     "test-client",
		conns:           make(map[string]HostConnInfo),
		blockServers:    make(map[string]string),
		hiddenToolbar:   make(map[string]bool),
		embeddedVisible: true,
		embeddedFocused: true,
		viewportW:       402,
		viewportH:       874,
	}
	ah := &asyncFakeHost{
		fakeHost: base,
		queue:    make(chan func(), 256),
		stopCh:   make(chan struct{}),
	}
	ah.wg.Add(1)
	go func() {
		defer ah.wg.Done()
		for {
			select {
			case <-ah.stopCh:
				return
			case fn := <-ah.queue:
				if fn != nil {
					// Delay slightly so callers assuming synchronous RunHubUIUpdate
					// observe the stale initial value before fn runs.
					time.Sleep(2 * time.Millisecond)
					fn()
				}
			}
		}
	}()
	t.Cleanup(func() {
		ah.once.Do(func() { close(ah.stopCh) })
		ah.wg.Wait()
	})
	return New(ah), ah
}

func (h *asyncFakeHost) PostHubUIUpdate(fn func()) {
	h.hubUpdates.Add(1)
	if fn == nil {
		return
	}
	select {
	case <-h.stopCh:
	case h.queue <- fn:
	default:
	}
}

func (h *asyncFakeHost) RunHubUIUpdate(fn func()) {
	h.PostHubUIUpdate(fn)
}

func (h *asyncFakeHost) syncUI(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	select {
	case <-h.stopCh:
		t.Fatal("asyncFakeHost already stopped")
	case h.queue <- func() {
		defer close(done)
		if fn != nil {
			fn()
		}
	}:
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for UI loop execution")
	}
}

func waitUntilOnAsyncUI(t *testing.T, ah *asyncFakeHost, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		var ok bool
		ah.syncUI(t, func() {
			ok = cond()
		})
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for expected UI state")
}

type appFocusMockServer struct {
	srv           *httptest.Server
	addr          string
	mu            sync.Mutex
	methodCounts  map[string]int
	windows       []kongproto.RemoteHostWindow
	nextFocusWin  uint32
	vdDisplay     kongproto.RemoteHostDisplay
}

func startAppFocusMockServer(t *testing.T) *appFocusMockServer {
	t.Helper()
	m := &appFocusMockServer{
		methodCounts: make(map[string]int),
		vdDisplay: kongproto.RemoteHostDisplay{
			ID:     27,
			Name:   "Kong Virtual Display",
			Width:  402,
			Height: 720,
		},
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/host/stream") {
			ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
				AllowedSubprotocols: []string{kongproto.RemoteHostProtocol},
			})
			if err != nil {
				return
			}
			defer ws.ForceClose()
			for {
				if _, _, err := ws.ReadMessage(); err != nil {
					return
				}
			}
		}
		ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
			AllowedSubprotocols: []string{kongproto.ControlProtocol},
		})
		if err != nil {
			return
		}
		defer ws.ForceClose()
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
		welcome, _ := json.Marshal(kongproto.WelcomeMessage{
			Type:        "welcome",
			Protocol:    kongproto.ControlProtocol,
			APIRevision: kongproto.CurrentAPIRevision,
			Features:    []string{kongproto.FeatureRemoteHostV1},
			Client:      &kongproto.WelcomeClient{ID: "mock-client"},
		})
		if err := ws.WriteText(welcome); err != nil {
			return
		}
		for {
			op, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if op != kongrpc.WsOpText {
				continue
			}
			var req kongproto.RequestMessage
			if json.Unmarshal(raw, &req) != nil || req.ID == "" {
				continue
			}
			payload := m.handleMethod(req.Method, req.Payload)
			resp, _ := json.Marshal(kongproto.ResponseMessage{
				Type:    "response",
				ID:      req.ID,
				Payload: payload,
			})
			if err := ws.WriteText(resp); err != nil {
				return
			}
		}
	}))
	m.addr = strings.TrimPrefix(m.srv.URL, "http://")
	t.Cleanup(m.srv.Close)
	return m
}

func (m *appFocusMockServer) handleMethod(method string, raw json.RawMessage) json.RawMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.methodCounts[method]++
	var respObj any = map[string]any{}
	switch method {
	case "remotehost.display.virtual.ensure":
		respObj = map[string]any{"display": m.vdDisplay}
	case "remotehost.capture.start":
		respObj = kongproto.RemoteHostStartResult{
			SessionID: "rhs-focus-1",
			Ticket:    "tkt-focus-1",
			Codec:     kongproto.RemoteHostCodecJPEG,
			FPS:       30,
		}
	case "remotehost.window.focus":
		winID := m.nextFocusWin
		if winID == 0 {
			var in struct {
				WindowID uint32 `json:"window_id"`
			}
			_ = json.Unmarshal(raw, &in)
			winID = in.WindowID
		}
		respObj = map[string]any{
			"placement": kongproto.RemoteHostWindowPlacement{
				Fitted:       true,
				WindowID:     winID,
				ActualWidth:  m.vdDisplay.Width,
				ActualHeight: m.vdDisplay.Height,
				AreaWidth:    m.vdDisplay.Width,
				AreaHeight:   m.vdDisplay.Height,
			},
		}
	case "remotehost.app.open":
		m.windows = []kongproto.RemoteHostWindow{{
			ID: 77, PID: 707, AppName: "TextEdit", BundleID: "com.apple.TextEdit",
			Title: "Untitled", Width: 640, Height: 480, IsOnScreen: true,
		}}
	case "remotehost.window.action":
		var in struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(raw, &in)
		if in.Action == "new_window" {
			m.windows = append(m.windows, kongproto.RemoteHostWindow{
				ID: 88, PID: 808, AppName: "Finder", BundleID: "com.apple.finder",
				Title: "Documents", Width: 700, Height: 520, IsOnScreen: true,
			})
		}
	case "remotehost.windows":
		respObj = map[string]any{"windows": m.windows}
	case "remotehost.apps":
		respObj = map[string]any{"apps": []kongproto.RemoteHostApp{}}
	}
	b, _ := json.Marshal(respObj)
	return b
}

func (m *appFocusMockServer) count(method string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.methodCounts[method]
}

func (m *appFocusMockServer) dial(t *testing.T) *kongrpc.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:  "ws://" + m.addr,
		AutoStart: false,
		CustomDial: func(dCtx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(dCtx, "tcp", m.addr)
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })
	return cli
}

func setupAsyncAppModeSession(t *testing.T, r *Controller, ah *asyncFakeHost, cli *kongrpc.Client) *remoteDesktopState {
	t.Helper()
	var st *remoteDesktopState
	ah.syncUI(t, func() {
		rec := kongproto.HostRecord{ID: "dev-mac", HostID: "host:dev-mac", Label: "dev"}
		st, _, _ = r.activatePoolKey(rec)
		st.open = true
		st.gen = 1
		st.hostID = rec.HostID
		st.recordID = rec.ID
		st.client = cli
		st.sessionID = "sess-1"
		st.phase = remoteDesktopStreaming
		st.status.RemoteDesktopControl = true
		st.status.AccessibilityReady = true
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = true
	})
	return st
}

func TestRemoteDesktopAppFocusAndOpenWithAsyncUIUpdates(t *testing.T) {
	t.Run("focus_app_window_async_ui", func(t *testing.T) {
		mock := startAppFocusMockServer(t)
		cli := mock.dial(t)
		r, ah := newAsyncTestController(t)
		st := setupAsyncAppModeSession(t, r, ah, cli)
		t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

		ah.syncUI(t, func() {
			r.remoteDesktopFocusAppWindow(kongproto.RemoteHostWindow{
				ID: 42, PID: 402, AppName: "Kong", BundleID: "com.kong.app",
				Title: "Kong", Width: 1920, Height: 1080, IsOnScreen: true,
			})
			if st.appStage.appBusyLabel != "Kong" {
				t.Fatalf("expected appBusyLabel 'Kong' while focusing, got %q", st.appStage.appBusyLabel)
			}
		})

		waitUntilOnAsyncUI(t, ah, func() bool {
			return st.appStage.appBusyLabel == "" && !st.appLib.appModeHome && st.appLib.activeAppWindow != nil
		})
		if mock.count("remotehost.window.focus") != 1 {
			t.Fatalf("expected remotehost.window.focus called once, got %d", mock.count("remotehost.window.focus"))
		}
		ah.syncUI(t, func() {
			if st.appLib.activeAppWindow == nil || st.appLib.activeAppWindow.ID != 42 {
				t.Fatalf("expected activeAppWindow ID 42, got %+v", st.appLib.activeAppWindow)
			}
		})
	})

	t.Run("focus_deduplicates_capture_start_when_busy", func(t *testing.T) {
		mock := startAppFocusMockServer(t)
		cli := mock.dial(t)
		r, ah := newAsyncTestController(t)
		st := setupAsyncAppModeSession(t, r, ah, cli)
		t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

		var desiredW, desiredH int
		ah.syncUI(t, func() {
			desiredW, desiredH = r.remoteDesktopAppModeDesiredVirtualSize(st)
		})
		mock.mu.Lock()
		mock.vdDisplay = kongproto.RemoteHostDisplay{ID: 27, Name: "Kong Virtual Display", Width: desiredW, Height: desiredH}
		mock.mu.Unlock()

		ah.syncUI(t, func() {
			st.avDisplay.virtualDisplayOn = true
			st.avDisplay.virtualDisplayID = 27
			st.avDisplay.virtualDisplayW = desiredW
			st.avDisplay.virtualDisplayH = desiredH
			st.avDisplay.virtualBaseW = desiredW
			st.avDisplay.virtualBaseH = desiredH
			st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 27}
			st.stream = nil
			// Simulate virtual display capture already starting in flight.
			st.busy = true
			r.remoteDesktopFocusAppWindow(kongproto.RemoteHostWindow{
				ID: 43, PID: 403, AppName: "Keel", BundleID: "com.keel.app",
				Title: "Keel", Width: 1400, Height: 900, IsOnScreen: true,
			})
		})

		waitUntilOnAsyncUI(t, ah, func() bool {
			return st.appStage.appBusyLabel == "" && !st.appLib.appModeHome && st.appLib.activeAppWindow != nil
		})
		if mock.count("remotehost.capture.start") != 0 {
			t.Fatalf("expected 0 duplicate remotehost.capture.start calls when virtual display capture is already busy, got %d", mock.count("remotehost.capture.start"))
		}
		if mock.count("remotehost.window.focus") != 1 {
			t.Fatalf("expected remotehost.window.focus called once, got %d", mock.count("remotehost.window.focus"))
		}
	})

	t.Run("open_remote_app_async_ui", func(t *testing.T) {
		mock := startAppFocusMockServer(t)
		cli := mock.dial(t)
		r, ah := newAsyncTestController(t)
		st := setupAsyncAppModeSession(t, r, ah, cli)
		t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

		ah.syncUI(t, func() {
			r.remoteDesktopOpenRemoteApp(kongproto.RemoteHostApp{
				Name: "TextEdit", BundleID: "com.apple.TextEdit", Path: "/System/Applications/TextEdit.app",
			})
		})

		waitUntilOnAsyncUI(t, ah, func() bool {
			return st.appStage.appBusyLabel == "" && !st.appLib.appModeHome && st.appLib.activeAppWindow != nil
		})
		if mock.count("remotehost.app.open") != 1 || mock.count("remotehost.window.focus") != 1 {
			t.Fatalf("expected app.open=1 and window.focus=1, got open=%d focus=%d",
				mock.count("remotehost.app.open"), mock.count("remotehost.window.focus"))
		}
		ah.syncUI(t, func() {
			if st.appLib.activeAppWindow == nil || st.appLib.activeAppWindow.ID != 77 {
				t.Fatalf("expected activeAppWindow ID 77, got %+v", st.appLib.activeAppWindow)
			}
		})
	})

	t.Run("new_app_window_async_ui", func(t *testing.T) {
		mock := startAppFocusMockServer(t)
		cli := mock.dial(t)
		r, ah := newAsyncTestController(t)
		st := setupAsyncAppModeSession(t, r, ah, cli)
		t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

		ah.syncUI(t, func() {
			r.remoteDesktopNewAppWindow(rdRunningAppGroup{
				key:      "com.apple.finder",
				appName:  "Finder",
				bundleID: "com.apple.finder",
				pid:      808,
			})
		})

		waitUntilOnAsyncUI(t, ah, func() bool {
			return st.appStage.appBusyLabel == "" && !st.appLib.appModeHome && st.appLib.activeAppWindow != nil
		})
		if mock.count("remotehost.window.action") != 1 || mock.count("remotehost.window.focus") != 1 {
			t.Fatalf("expected window.action=1 and window.focus=1, got action=%d focus=%d",
				mock.count("remotehost.window.action"), mock.count("remotehost.window.focus"))
		}
		ah.syncUI(t, func() {
			if st.appLib.activeAppWindow == nil || st.appLib.activeAppWindow.ID != 88 {
				t.Fatalf("expected activeAppWindow ID 88, got %+v", st.appLib.activeAppWindow)
			}
		})
	})

	t.Run("mode_switch_idempotency_and_refresh_loop_exit", func(t *testing.T) {
		mock := startAppFocusMockServer(t)
		cli := mock.dial(t)
		r, ah := newAsyncTestController(t)
		st := setupAsyncAppModeSession(t, r, ah, cli)
		t.Cleanup(func() { ah.syncUI(t, func() { r.Close(false) }) })

		ah.syncUI(t, func() {
			st.avDisplay.virtualDisplayOn = true
			st.avDisplay.virtualDisplayID = 27
			st.displays = []kongproto.RemoteHostDisplay{
				{ID: 1, Name: "Built-in", Width: 1920, Height: 1080, IsMain: true},
				{ID: 27, Name: "Kong Virtual Display", Width: 402, Height: 720},
			}
			st.appLib.appModeHome = true
			st.appLib.activeAppWindow = &kongproto.RemoteHostWindow{ID: 42, PID: 402, AppName: "Kong"}
			st.zoom = 2.0
			st.softKB.panX, st.softKB.panY = 0.25, -0.15

			// Clicking App Mode while already in App Mode Home must remain on App Library Home.
			r.remoteDesktopSetViewMode(rdViewModeApp)
			if !st.appLib.appModeHome {
				t.Fatal("SetViewMode(app) must stay idempotently on appModeHome")
			}

			// Start refresh loop under -race, then switch to Desktop Mode.
			r.remoteDesktopEnsureAppLibraryRefreshLoopSession(st)
			if !st.appLib.appRefreshRunning {
				t.Fatal("expected appRefreshRunning=true after starting loop")
			}
			prevOpGen := st.appStage.appOpGen
			r.remoteDesktopSetViewMode(rdViewModeDesktop)
			if st.zoom != 1 || st.softKB.panX != 0 || st.softKB.panY != 0 {
				t.Fatalf("expected viewport reset on desktop switch, got zoom=%v pan=(%v,%v)", st.zoom, st.softKB.panX, st.softKB.panY)
			}
			if st.appStage.appOpGen == prevOpGen {
				t.Fatal("expected desktop switch to bump appOpGen")
			}
			if st.avDisplay.virtualDisplayOn || st.avDisplay.virtualDisplayID != 0 {
				t.Fatalf("expected VD cleared on desktop switch: on=%v id=%d", st.avDisplay.virtualDisplayOn, st.avDisplay.virtualDisplayID)
			}
		})

		waitUntilOnAsyncUI(t, ah, func() bool {
			return !st.appLib.appRefreshRunning
		})
	})

	t.Run("stale_stream_gen_attach_rejected", func(t *testing.T) {
		r, ah := newAsyncTestController(t)
		cli, staleStream, _ := dialMockStreamSession(t)
		defer ah.syncUI(t, func() { r.Close(false) })

		var gen uint64
		ah.syncUI(t, func() {
			st := r.remoteDesktopState()
			st.open = true
			st.gen = r.allocateGen()
			st.client = cli
			st.streamGen = 5
			gen = st.gen
		})

		done := make(chan struct{})
		go func() {
			defer close(done)
			r.attachRemoteHostStream(remoteHostStreamAttachParams{
				gen:            gen,
				streamGen:      4, // stale generation
				client:         cli,
				stream:         staleStream,
				sessionID:      "rhs-stale",
				codec:          kongproto.RemoteHostCodecHEVC,
				streamFPS:      60,
				telemetryFlags: nil,
				target:         kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
			})
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for stale stream attach rejection")
		}
		ah.syncUI(t, func() {
			st := r.remoteDesktopState()
			if st.stream != nil || st.sessionID != "" {
				t.Fatalf("stale stream should not attach: stream=%v sessionID=%q", st.stream, st.sessionID)
			}
		})
	})

	t.Run("park_mode_residency_guards", func(t *testing.T) {
		r, _ := newTestController(t)
		r.host.(*fakeHost).desktop = false
		st := r.remoteDesktopState()
		st.open = true
		st.gen = r.allocateGen()
		st.phase = remoteDesktopStreaming
		st.avDisplay.pipArmed = true

		// OS backgrounding unparks on Focus and clears pipArmed.
		st.setParked(rdParkOSBackground)
		r.handleRemoteDesktopWindowFocus()
		if st.avDisplay.pipArmed {
			t.Fatal("expected handleRemoteDesktopWindowFocus to reset pipArmed=false")
		}
		if st.residency.parkedInBackground || st.residency.parkMode != rdParkNone {
			t.Fatalf("expected OS background park to unpark on Focus: mode=%v parked=%v", st.residency.parkMode, st.residency.parkedInBackground)
		}

		// User-initiated background park must NOT unpark on incidental Focus/Show.
		r.ParkActiveToBackground()
		r.handleRemoteDesktopWindowFocus()
		if !st.residency.parkedInBackground || st.residency.parkMode != rdParkUser {
			t.Fatalf("expected rdParkUser to stay parked across Focus: mode=%v parked=%v", st.residency.parkMode, st.residency.parkedInBackground)
		}

		// Embedded hidden park must NOT unpark on Focus.
		st.connMeta.embeddedRPBlockID = "rp-1"
		st.connMeta.embeddedSurfaceID = "surf-1"
		st.setParked(rdParkEmbeddedHidden)
		r.handleRemoteDesktopWindowFocus()
		if !st.residency.parkedInBackground || st.residency.parkMode != rdParkEmbeddedHidden {
			t.Fatalf("expected rdParkEmbeddedHidden to stay parked across Focus: mode=%v parked=%v", st.residency.parkMode, st.residency.parkedInBackground)
		}
	})

	t.Run("transient_overlays_skip_virtual_display_resize", func(t *testing.T) {
		mock := startAppFocusMockServer(t)
		cli := mock.dial(t)
		r, _ := newTestController(t)
		r.host.(*fakeHost).desktop = false
		r.host.(*fakeHost).phone = true
		st := r.remoteDesktopState()
		st.open = true
		st.gen = 1
		st.client = cli
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = false
		st.appLib.activeAppWindow = &kongproto.RemoteHostWindow{ID: 44, PID: 404, AppName: "TextEdit"}
		st.avDisplay.virtualDisplayOn = true
		st.avDisplay.virtualDisplayID = 145
		st.avDisplay.virtualDisplayW = 540
		st.avDisplay.virtualDisplayH = 992
		st.avDisplay.virtualBaseW = 540
		st.avDisplay.virtualBaseH = 992
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 145}

		for _, flag := range []struct {
			name string
			set  func(bool)
		}{
			{"appShotCropping", func(v bool) { st.appShot.appShotCropping = v }},
			{"mobileSheetOpen", func(v bool) { st.menusA.mobileSheetOpen = v }},
			{"keyboardOpen", func(v bool) { st.softKB.keyboardOpen = v }},
		} {
			flag.set(true)
			prevGen := st.avDisplay.virtualResizeGen
			r.handleRemoteDesktopViewportAction(st, st.gen, remoteview.InputAction{
				ViewWidth:  402,
				ViewHeight: 790, // Home Bar hidden delta (~70pt)
			})
			if st.avDisplay.virtualResizeTimer != nil || st.avDisplay.virtualResizeGen != prevGen || st.appStage.appBusyLabel != "" {
				t.Fatalf("%s: expected transient overlay viewport change to skip resize/refit; timer=%v gen=%d->%d busy=%q",
					flag.name, st.avDisplay.virtualResizeTimer != nil, prevGen, st.avDisplay.virtualResizeGen, st.appStage.appBusyLabel)
			}
			flag.set(false)
		}
	})
}
