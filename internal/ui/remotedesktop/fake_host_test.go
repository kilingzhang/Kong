package remotedesktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"kong/internal/testrpc"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/screenapp"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	photos, files         []string
	desktop               bool
	windowOpen            bool
	windowShown           int
	phone                 bool
	lang                  string
	stateDir              string
	clientLabel           string
	maxFPS                int
	hosts                 []kongproto.HostRecord
	conns                 map[string]HostConnInfo
	woken                 []string
	remoteKeys            map[string][]kongproto.RemoteKey
	ingress               IngressHostSnapshot
	enrichment            HostEnrichmentSnapshot
	blockServers          map[string]string
	quickInputs           []QuickInput
	nextQuickSeq          int
	hiddenToolbar         map[string]bool
	viewportW             float32
	viewportH             float32
	anchorBlockID         string
	embeddedRPID          string
	embeddedSurfID        string
	embeddedVisible       bool
	embeddedFocused       bool
	windowControlsHidden  bool
	openSettingsCat       string
	savedPrefs            []kongproto.HostRecord
	appleSecrets          map[string]string
	hubUpdates            atomic.Int32
	closeWindowAction     string
	appQuitting           bool
	keepBackgroundFullFPS bool
	autoPiPOnMinimize     bool
	toasts                []string
	chatBehind, chatNews  bool
	noAutoCover           bool
	clockHidden           bool
	dictation             *fakeDictation
	sentSnapshots         [][]byte
	sentSnapshotTitles    []string
	screenApps            bool
	startScreenAppErr     error
	startedApps           []*fakeScreenApp
	mainDock              func()
	opensInPanel          map[string]bool
}

func newTestController(t *testing.T) (*Controller, *fakeHost) {
	t.Helper()
	h := &fakeHost{
		desktop:         true,
		lang:            "en",
		stateDir:        t.TempDir(),
		clientLabel:     "test-client",
		conns:           make(map[string]HostConnInfo),
		blockServers:    make(map[string]string),
		hiddenToolbar:   make(map[string]bool),
		embeddedVisible: true,
		embeddedFocused: true,
	}
	return New(h), h
}

func (h *fakeHost) StateDir() string { return h.stateDir }
func (h *fakeHost) RemoteHostsSnapshot() []kongproto.HostRecord {
	return append([]kongproto.HostRecord(nil), h.hosts...)
}
func (h *fakeHost) HostConnSnapshot(id string) (HostConnInfo, bool) {
	c, ok := h.conns[id]
	return c, ok
}
func (h *fakeHost) PickPhotos(receive func([]string)) { receive(h.photos) }
func (h *fakeHost) PickFiles(receive func([]string))  { receive(h.files) }

func (h *fakeHost) RemoteKeys(app string) ([]kongproto.RemoteKey, bool) {
	keys, ok := h.remoteKeys[app]
	return keys, ok
}
func (h *fakeHost) SetRemoteKeys(app string, keys []kongproto.RemoteKey) {
	if h.remoteKeys == nil {
		h.remoteKeys = map[string][]kongproto.RemoteKey{}
	}
	if h.remoteKeys[app] = keys; keys == nil {
		delete(h.remoteKeys, app)
	}
}
func (h *fakeHost) WakeHost(id string) { h.woken = append(h.woken, id) }
func (h *fakeHost) ClientLabelLookup() func(context.Context) string {
	label := h.clientLabel
	return func(context.Context) string { return label }
}
func (h *fakeHost) IngressHostSnapshot() IngressHostSnapshot       { return h.ingress }
func (h *fakeHost) HostEnrichmentSnapshot() HostEnrichmentSnapshot { return h.enrichment }
func (h *fakeHost) AppleSharePassword(hostKey string) string {
	if h.appleSecrets == nil {
		return ""
	}
	return h.appleSecrets[strings.ToLower(strings.TrimSpace(hostKey))]
}
func (h *fakeHost) SaveAppleSharePassword(hostKey, password string) error {
	if h.appleSecrets == nil {
		h.appleSecrets = make(map[string]string)
	}
	k := strings.ToLower(strings.TrimSpace(hostKey))
	if k != "" && password != "" {
		h.appleSecrets[k] = password
	}
	return nil
}
func (h *fakeHost) DeleteAppleSharePassword(hostKey string) error {
	if h.appleSecrets != nil {
		delete(h.appleSecrets, strings.ToLower(strings.TrimSpace(hostKey)))
	}
	return nil
}
func (h *fakeHost) SaveHostRemoteDesktopPrefs(rec kongproto.HostRecord) {
	h.savedPrefs = append(h.savedPrefs, rec)
	for i := range h.hosts {
		if (rec.ID != "" && strings.EqualFold(h.hosts[i].ID, rec.ID)) ||
			(rec.HostID != "" && strings.EqualFold(h.hosts[i].HostID, rec.HostID)) {
			if rec.RemoteDesktopMode != "" {
				h.hosts[i].RemoteDesktopMode = rec.RemoteDesktopMode
			}
			if rec.AppleShareAddr != "" {
				h.hosts[i].AppleShareAddr = rec.AppleShareAddr
			}
			if rec.AppleShareUser != "" {
				h.hosts[i].AppleShareUser = rec.AppleShareUser
			}
		}
	}
}
func (h *fakeHost) IsDesktopPlatform() bool { return h.desktop }
func (h *fakeHost) PhoneWorkspace() bool    { return h.phone }

func (h *fakeHost) ViewportSize(c *ui.Context) (float32, float32) {
	if c != nil {
		w, hh := c.Size()
		if w > 0 && hh > 0 {
			h.viewportW, h.viewportH = w, hh
			h.phone = w < kit.PhoneWorkspaceWidth
		}
	}
	return h.viewportW, h.viewportH
}

func (h *fakeHost) MotionDisabled(*ui.Context) bool { return true }
func (h *fakeHost) TouchControlSize(c *ui.Context, desktop float32) float32 {
	return kit.WorkspaceControlSize(c, desktop)
}
func (h *fakeHost) ThemePalette(_ bool, base kit.Palette) kit.Palette { return base }
func (h *fakeHost) PostHubUIUpdate(fn func()) {
	h.hubUpdates.Add(1)
	if fn != nil {
		fn()
	}
}
func (h *fakeHost) RunHubUIUpdate(fn func()) {
	h.hubUpdates.Add(1)
	if fn != nil {
		fn()
	}
}
func (h *fakeHost) DeferInvalidate() bool          { return false }
func (h *fakeHost) InvalidateAllWindows()          {}
func (h *fakeHost) BlurFocusedInputs(*ui.Context)  {}
func (h *fakeHost) MarkVisibleActiveSessionRead()  {}
func (h *fakeHost) OpenSettingsCategory(id string) { h.openSettingsCat = id }
func (h *fakeHost) CloseInWindowSettings()         {}
func (h *fakeHost) MainWindow() *mygo.Window       { return nil }
func (h *fakeHost) DedicatedWindow() *mygo.Window  { return nil }
func (h *fakeHost) SettingsWindow() *mygo.Window   { return nil }
func (h *fakeHost) HasDedicatedWindow() bool       { return h.windowOpen }
func (h *fakeHost) OpenDedicatedWindow(string) bool {
	h.windowOpen = true
	h.windowShown++
	return true
}
func (h *fakeHost) CloseDedicatedWindow()                           { h.windowOpen = false }
func (h *fakeHost) SetDedicatedWindowControlsHidden(hidden bool)    { h.windowControlsHidden = hidden }
func (h *fakeHost) ToggleDedicatedFullScreen()                      {}
func (h *fakeHost) IsDedicatedFullScreen() bool                     { return false }
func (h *fakeHost) ResizeDedicatedWindowToAspect(int, int)          {}
func (h *fakeHost) RecordDiagnostic(string, string, map[string]any) {}

func (h *fakeHost) BindAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, cfg AdaptiveDialogConfig) (bool, float32, bool) {
	w, winH := c.Size()
	top, right, bottom, left := c.SafeArea()
	sheet := w > 0 && w < kit.PhoneWorkspaceWidth
	if sheet {
		topPad := max(float32(12), top)
		backdrop.Padding(topPad, right, 0, left).AlignItems(ui.Stretch).Justify(ui.End)
		maxH := max(float32(200), winH-topPad)
		panel.FillWidth().MaxHeight(maxH).Radius(20, 20, 0, 0).
			Padding(max(float32(22), cfg.TopPad), cfg.HorizPad, cfg.BottomPad+bottom, cfg.HorizPad).
			Border(1, cfg.BorderColor)
		return true, max(float32(140), maxH-bottom-128), false
	}
	panel.Width(min(max(float32(280), w-24), cfg.MaxWidth)).
		Padding(cfg.TopPad, cfg.HorizPad, cfg.BottomPad, cfg.HorizPad).
		Radius(cfg.DesktopRadius).
		Border(1, cfg.BorderColor)
	return false, 360, false
}

func (h *fakeHost) WorkspaceAnchorBlockID() string      { return h.anchorBlockID }
func (h *fakeHost) BlockServerID(blockID string) string { return h.blockServers[blockID] }
func (h *fakeHost) IsEmbeddedTabVisible(rpID, surfID string) bool {
	return h.embeddedVisible && rpID != "" && rpID == h.embeddedRPID && surfID == h.embeddedSurfID
}
func (h *fakeHost) IsEmbeddedTabFocused(rpID string) bool {
	return h.embeddedFocused && rpID != "" && rpID == h.embeddedRPID
}
func (h *fakeHost) FocusEmbeddedTab(rpID string) bool {
	if rpID == "" {
		return false
	}
	h.embeddedFocused = true
	return true
}
func (h *fakeHost) EnsureEmbeddedTab(anchorBlockID, _ string) (string, string, bool) {
	if h.embeddedRPID == "" {
		h.embeddedRPID = "rp-" + anchorBlockID
	}
	if h.embeddedSurfID == "" {
		h.embeddedSurfID = "rps-1"
	}
	return h.embeddedRPID, h.embeddedSurfID, true
}
func (h *fakeHost) DetachEmbeddedTab(rpID, surfID string) {
	if h.embeddedRPID == rpID && h.embeddedSurfID == surfID {
		h.embeddedRPID = ""
		h.embeddedSurfID = ""
	}
}

func (h *fakeHost) Msg() locales.Messages              { return locales.In(h.lang) }
func (h *fakeHost) Tx(*ui.Context) locales.Messages    { return h.Msg() }
func (h *fakeHost) EffectiveLocale(*ui.Context) string { return h.lang }
func (h *fakeHost) MaxFPS() int                        { return h.maxFPS }
func (h *fakeHost) SetMaxFPS(fps int)                  { h.maxFPS = fps }
func (h *fakeHost) QuickInputs() []QuickInput          { return append([]QuickInput(nil), h.quickInputs...) }
func (h *fakeHost) AddQuickInput(label, text string) {
	h.nextQuickSeq++
	h.quickInputs = append(h.quickInputs, QuickInput{ID: fmt.Sprintf("qi-%d", h.nextQuickSeq), Label: label, Text: text})
}
func (h *fakeHost) RemoveQuickInput(id string) {
	out := h.quickInputs[:0]
	for _, q := range h.quickInputs {
		if q.ID != id {
			out = append(out, q)
		}
	}
	h.quickInputs = out
}
func (h *fakeHost) IsToolbarItemHidden(id string) bool { return h.hiddenToolbar[id] }
func (h *fakeHost) ToggleToolbarItemHidden(id string)  { h.hiddenToolbar[id] = !h.hiddenToolbar[id] }
func (h *fakeHost) QueueToast(_ string, title, body string) {
	h.toasts = append(h.toasts, title+"|"+body)
}
func (h *fakeHost) CloseWindowAction() string       { return h.closeWindowAction }
func (h *fakeHost) AppQuitting() bool               { return h.appQuitting }
func (h *fakeHost) KeepBackgroundFullFPS() bool     { return h.keepBackgroundFullFPS }
func (h *fakeHost) SetKeepBackgroundFullFPS(v bool) { h.keepBackgroundFullFPS = v }
func (h *fakeHost) AutoPiPOnMinimize() bool         { return h.autoPiPOnMinimize }
func (h *fakeHost) ChatBehind() (bool, bool)        { return h.chatBehind, h.chatNews }
func (h *fakeHost) AutoCover() bool                 { return !h.noAutoCover }
func (h *fakeHost) SetAutoCover(v bool)             { h.noAutoCover = !v }
func (h *fakeHost) SetStatusBarHidden(hidden bool)  { h.clockHidden = hidden }
func (h *fakeHost) DictationAvailable() bool        { return true }
func (h *fakeHost) StartDictation(on func(DictationUpdate)) Dictation {
	h.dictation = &fakeDictation{on: on}
	return h.dictation
}
func (h *fakeHost) OpenDictationSettings(DictationProblem) {}

// fakeDictation hears what a test says.
type fakeDictation struct {
	on                  func(DictationUpdate)
	finished, cancelled bool
}

func (d *fakeDictation) Finish() { d.finished = true }
func (d *fakeDictation) Cancel() { d.cancelled = true }

func (h *fakeHost) SendSnapshotToActiveSession(pngBytes []byte, windowTitle string) bool {
	if len(pngBytes) == 0 {
		return false
	}
	h.sentSnapshots = append(h.sentSnapshots, append([]byte(nil), pngBytes...))
	h.sentSnapshotTitles = append(h.sentSnapshotTitles, windowTitle)
	return true
}

type fakeRemoteSurface struct{ h uintptr }

func (f fakeRemoteSurface) NativeView() uintptr { return f.h }

func makeMockRemoteMacScreen(w, h int) *ui.Bitmap {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		ty := float64(y) / float64(h)
		for x := 0; x < w; x++ {
			tx := float64(x) / float64(w)
			r := uint8(24 + 42*tx + 35*(1-ty))
			g := uint8(34 + 28*ty + 22*tx)
			b := uint8(68 + 64*(1-ty) + 30*tx)
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return ui.NewBitmap(img)
}

func makeSyntheticPNG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func saveRemoteHostSnapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir == "" {
		return
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(renderDir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func startMockControlWSServer(t *testing.T) (string, <-chan string) {
	t.Helper()
	methods := make(chan string, 16)
	srv := httptest.NewServer(&testrpc.Server{
		Features: []string{kongproto.FeatureRemoteHostV1},
		Handle: func(req testrpc.Request) (any, *kongproto.APIError) {
			select {
			case methods <- req.Method:
			default:
			}
			return json.RawMessage(`{}`), nil
		},
	})
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), methods
}

func (h *fakeHost) ScreenAppsAvailable() bool { return h.screenApps }
func (h *fakeHost) StartScreenApp(rec kongproto.HostRecord, onExit func()) (ScreenApp, error) {
	if h.startScreenAppErr != nil {
		return nil, h.startScreenAppErr
	}
	app := &fakeScreenApp{rec: rec, exit: onExit}
	h.startedApps = append(h.startedApps, app)
	return app, nil
}
func (h *fakeHost) MainAppDock() func()          { return h.mainDock }
func (h *fakeHost) OpensInPanel(key string) bool { return h.opensInPanel[key] }
func (h *fakeHost) SetOpensInPanel(key string, inPanel bool) {
	if h.opensInPanel == nil {
		h.opensInPanel = map[string]bool{}
	}
	h.opensInPanel[key] = inPanel
}

type fakeScreenApp struct {
	rec     kongproto.HostRecord
	exit    func()
	shown   int
	minimon int
	closed  bool
	report  screenapp.Report
}

func (a *fakeScreenApp) Show()                    { a.shown++ }
func (a *fakeScreenApp) ToggleMiniMonitor()       { a.minimon++ }
func (a *fakeScreenApp) Close()                   { a.closed = true }
func (a *fakeScreenApp) Report() screenapp.Report { return a.report }

// fakeHostStreams answers media streams as a host does. started gets the
// capture that a stream begins, message every text the viewer sends on it.
func fakeHostStreams(started func(kongproto.RemoteHostCaptureOptions), message func(*kongrpc.WSConn, []byte)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/host/stream" {
			http.NotFound(w, r)
			return
		}
		var opts kongproto.RemoteHostCaptureOptions
		if json.Unmarshal([]byte(r.URL.Query().Get("start")), &opts) == nil && started != nil {
			started(opts)
		}
		ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
			AllowedSubprotocols: []string{kongproto.RemoteHostProtocol},
		})
		if err != nil {
			return
		}
		defer ws.ForceClose()
		cfg, _ := json.Marshal(map[string]any{
			"type": "stream.config", "session_id": "rhs-test", "codec": kongproto.RemoteHostCodecJPEG, "fps": 30,
		})
		if ws.WriteText(cfg) != nil {
			return
		}
		for {
			op, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if op == kongrpc.WsOpText && message != nil {
				message(ws, raw)
			}
		}
	})
}
