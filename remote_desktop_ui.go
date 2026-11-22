package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/internal/remoteview"
	"kong/locales"
)

// remoteDesktopPhase is what the shared desktop stage is doing right now.
// Every status, capture error, or pairing failure maps to one explicit state.
type remoteDesktopPhase int

const (
	remoteDesktopIdle remoteDesktopPhase = iota
	remoteDesktopConnecting
	remoteDesktopReady
	remoteDesktopStreaming
	remoteDesktopUnsupported
	remoteDesktopNeedsEncryption
	remoteDesktopPermissionNeeded
	remoteDesktopNeedsRestart
	remoteDesktopNeedsPairing
	remoteDesktopRemoteDisabled
	remoteDesktopError
)

const (
	remoteDesktopPressSlop    = float32(6)
	remoteDesktopLongPress    = 450 * time.Millisecond
	remoteDesktopResumeWindow = 5 * time.Second
)

const (
	rdQualityHigh     = "high"
	rdQualityBalanced = "balanced"
	rdQualityLow      = "low"
)

// remoteDesktopFrame is one media frame handed from the reader goroutine to
// the main thread, where the hardware decoder displays it.
type remoteDesktopFrame struct {
	codec     kongd.HostCapCodec
	configure bool
	width     int
	height    int
	avcc      []byte
	fps       int
	data      []byte
	keyframe  bool
	pts       int64
	bitmap    *ui.Bitmap
	bitmapW   int
	bitmapH   int
}

type remoteDesktopState struct {
	open           bool
	openInSettings bool
	pickerOpen     bool
	gen            uint64

	recordID       string
	hostID         string
	tlsFingerprint string
	label          string
	endpoints      []string

	phase   remoteDesktopPhase
	detail  string
	status  kongd.HostCapStatus
	client  *kongd.Client
	stream   *kongd.HostCapStream
	svc      remoteview.Service
	audioSvc *atomic.Pointer[remoteview.Service]
	surface  remoteview.Surface
	// svcVisible mirrors the decoder's own visibility flag. It starts false
	// and drops every frame while hidden, so it is set explicitly.
	svcVisible bool

	displays       []kongd.HostCapDisplay
	displayModes   []kongd.HostCapDisplayMode
	displayModesID uint32
	windows        []kongd.HostCapWindow
	target         kongd.HostCapTarget

	sessionID     string
	leaseID       string
	codec         kongd.HostCapCodec
	quality       string
	frameW        int
	frameH        int
	streamFPS     int
	measuredFPS   int
	transportName string
	jpeg          *ui.Bitmap
	preferJPEG    bool
	userViewOnly  bool

	pin  string
	code string

	busy        bool
	pairingBusy bool
	errText     string

	pressActive  bool
	pressButton  string
	pressClicks  int
	pressTouch   bool
	pressX       float32
	pressY       float32
	lastDragX    float32
	lastDragY    float32
	pressNX      float64
	pressNY      float64
	pressAt      time.Time
	pressDragged bool
	lastTapAt    time.Time
	trackpadDrag bool
	lastClickAt  time.Time

	trackpadMode       bool
	cursorNX           float64
	cursorNY           float64
	cursorShape        string
	lastHoverAt        time.Time
	lastClipboard      string
	readClipboard      func() string
	writeClipboard     func(string)
	canvasHandle       ui.Handle
	canvasPendingFocus bool

	// Popover, overlay & sheet states (mutually exclusive menus).
	infoMenuOpen          bool
	targetMenuOpen        bool
	clipMenuOpen          bool
	cmdMenuOpen           bool
	mobileSheetOpen       bool
	mobileToolbarExpanded bool
	showDebugHUD          bool
	clipboardSyncDisabled bool
	scaleActual           bool
	zoomMode              bool
	pointerLockDesired    bool
	pointerLocked         bool
	pointerLockHintUntil  time.Time
	switching             bool
	fnKeysOpen            bool
	lastCanvasW           float32
	lastCanvasH           float32
	nativeLetterLeft      float32
	nativeLetterTop       float32
	frameDecoded       int64
	frameDrops         int64
	rttMs              int64
	decodeMs           float64
	bitrateBps         float64
	shownFPS           float64
	stutters           int64
	stutterTimeline    []float64
	audioEnabled       bool
	audioCaptured      bool
	hdrEnabled         bool
	chroma444Enabled   bool
	virtualDisplayOn   bool
	virtualDisplayID   uint32
	virtualDisplayW    int
	virtualDisplayH    int
	virtualResizeGen   uint64
	pipArmed           bool
	pipActive          bool
	cursorScale        float64
	localIME           bool
	dropHover          bool
	occluded           bool
	occlusionGen       uint64
	aspectSized        bool
	toolbarCustomOpen  bool
	quickInputLabel    string
	quickInputText     string
	lastInteraction    remoteview.InteractionState
	hasLastInteraction bool

	// Ephemeral non-blocking HUD toast (e.g. clipboard synced, 1.8s).
	toastText  string
	toastUntil time.Time

	// Mobile soft keyboard bridge.
	keyboardOpen   bool
	kbInput        string
	kbHandle       ui.Handle
	kbFocusBind    bool
	kbPendingFocus bool

	zoom float64
	panX float64
	panY float64

	modifiers    map[string]bool
	modLocked    map[string]bool
	modLastTap   map[string]time.Time
	modHoldStart map[string]time.Time
	modHolding   map[string]bool

	pausedAt            time.Time
	pausedForBackground bool
	windowOff           []func()
}

func (st *remoteDesktopState) reset() {
	gen := st.gen + 1
	*st = remoteDesktopState{gen: gen}
}

func (st *remoteDesktopState) closeMenus() {
	st.infoMenuOpen = false
	st.targetMenuOpen = false
	st.clipMenuOpen = false
	st.cmdMenuOpen = false
	st.mobileSheetOpen = false
}

func (st *remoteDesktopState) needsCleanup() bool {
	return st.open || st.hostID != "" || st.client != nil || st.stream != nil || st.svc != nil || st.sessionID != "" || len(st.windowOff) > 0
}

func (st *remoteDesktopState) clearVideoSurface() {
	if st.svc != nil {
		_ = st.svc.SetVisible(false)
		_ = st.svc.Reset()
	}
	st.svcVisible = false
	st.surface = nil
	st.frameW, st.frameH = 0, 0
}

// teardownLocal drops every local handle without touching the remote end.
func (st *remoteDesktopState) teardownLocal() {
	if st.stream != nil {
		_ = st.stream.Close()
		st.stream = nil
	}
	if st.svc != nil {
		if st.audioSvc != nil {
			st.audioSvc.Store(nil)
		}
		_ = st.svc.SetAudioEnabled(false)
		_ = st.svc.SetVisible(false)
		_ = st.svc.Reset()
		_ = st.svc.Close()
		st.svc = nil
	}
	st.svcVisible = false
	st.surface = nil
	st.jpeg = nil
	st.frameW, st.frameH = 0, 0
	st.measuredFPS = 0
	st.frameDecoded, st.frameDrops = 0, 0
	st.rttMs = 0
	st.decodeMs = 0
	st.bitrateBps = 0
	st.shownFPS = 0
	st.stutters = 0
	st.stutterTimeline = nil
	st.dropHover = false
	st.occluded = false
	st.occlusionGen++
	st.aspectSized = false
	st.hasLastInteraction = false
	st.pointerLocked = false
	st.pointerLockDesired = false
	st.zoomMode = false
	if st.client != nil {
		st.client.Close(context.Background())
		st.client = nil
	}
	st.leaseID = ""
	st.sessionID = ""
	st.pressActive = false
	st.pressDragged = false
}

func remoteDesktopPhaseForError(err error) (remoteDesktopPhase, string) {
	var apiErr *kongd.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case kongd.ErrCodeHostCapUnsupported:
			return remoteDesktopUnsupported, apiErr.Message
		case kongd.ErrCodePermissionRequired, kongd.ErrCodePermissionDenied:
			return remoteDesktopPermissionNeeded, apiErr.Message
		case kongd.ErrCodePermissionNeedsRestart:
			return remoteDesktopNeedsRestart, apiErr.Message
		case kongd.ErrCodeRemoteDisabled:
			return remoteDesktopRemoteDisabled, apiErr.Message
		case kongd.ErrCodeDesktopIdentityRequired, kongd.ErrCodeInvalidTicket:
			return remoteDesktopNeedsPairing, apiErr.Message
		}
	}
	return remoteDesktopError, err.Error()
}

// remoteDesktopLetterbox fits a frame of frameW x frameH inside a view of
// viewW x viewH, centered, and reports the painted rectangle.
func remoteDesktopLetterbox(viewW, viewH float32, frameW, frameH int) (x, y, w, h float32) {
	if viewW <= 0 || viewH <= 0 || frameW <= 0 || frameH <= 0 {
		return 0, 0, viewW, viewH
	}
	scale := viewW / float32(frameW)
	if s := viewH / float32(frameH); s < scale {
		scale = s
	}
	w = float32(frameW) * scale
	h = float32(frameH) * scale
	x = (viewW - w) / 2
	y = (viewH - h) / 2
	return x, y, w, h
}

func (a *app) remoteDesktopState() *remoteDesktopState {
	return &a.remoteHostsUI.desktop
}

func (a *app) remoteDesktopApply(gen uint64, fn func(*remoteDesktopState)) {
	a.runHubUIUpdate(func() {
		st := a.remoteDesktopState()
		if !st.open || st.gen != gen {
			return
		}
		fn(st)
		a.invalidateAllWindows()
	})
}

func (a *app) remoteDesktopWindow() *mygo.Window {
	if a.desktopWin != nil && !a.desktopWin.IsDestroyed() {
		return a.desktopWin
	}
	st := a.remoteDesktopState()
	if st.openInSettings && a.settingsWin != nil && !a.settingsWin.IsDestroyed() && a.settingsWin.IsVisible() {
		return a.settingsWin
	}
	if a.win != nil && !a.win.IsDestroyed() {
		return a.win
	}
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() && a.settingsWin.IsVisible() {
		return a.settingsWin
	}
	return nil
}

func (a *app) enabledRemoteHosts() []kongd.HostRecord {
	var out []kongd.HostRecord
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		out = append(out, rec)
	}
	return out
}

func (a *app) sessionRemoteDesktopHost(blk *UIBlock) (kongd.HostRecord, bool) {
	if a == nil || blk == nil {
		return kongd.HostRecord{}, false
	}
	sid, _, _, _ := a.agentBlockEffectiveServerAndRoot(blk)
	sid = normalizeServerID(sid)
	if sid == "" || sid == localServerID {
		return kongd.HostRecord{}, false
	}
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if rec.ID == sid || rec.HostID == sid {
			return rec, true
		}
	}
	return kongd.HostRecord{}, false
}

func (a *app) canQuickOpenRemoteDesktop(blk *UIBlock) bool {
	if _, ok := a.sessionRemoteDesktopHost(blk); ok {
		return true
	}
	return len(a.enabledRemoteHosts()) > 0
}

func (a *app) isRemoteDesktopActiveForBlock(blk *UIBlock) bool {
	st := a.remoteDesktopState()
	if !st.open {
		return false
	}
	if rec, ok := a.sessionRemoteDesktopHost(blk); ok {
		return st.recordID == rec.ID || (rec.HostID != "" && st.hostID == rec.HostID)
	}
	return true
}

func (a *app) remoteDesktopTooltipForBlock(tx locales.Messages, blk *UIBlock) string {
	if rec, ok := a.sessionRemoteDesktopHost(blk); ok {
		lbl := displayHostLabel(rec.Label)
		if lbl != "" {
			return tx.RemoteDesktopSessionHostTooltip(lbl)
		}
	}
	return tx.RemoteDesktopSessionTooltip()
}

func (a *app) openRemoteDesktopForBlock(blk *UIBlock) {
	if rec, ok := a.sessionRemoteDesktopHost(blk); ok {
		a.openRemoteDesktopHostInWindow(rec, false)
		return
	}
	hosts := a.enabledRemoteHosts()
	switch len(hosts) {
	case 0:
		a.openSettingsCategory("devices")
	case 1:
		a.openRemoteDesktopHostInWindow(hosts[0], false)
	default:
		st := a.remoteDesktopState()
		st.openInSettings = false
		st.pickerOpen = true
		a.invalidateAllWindows()
	}
}

func (a *app) openRemoteDesktopHost(rec kongd.HostRecord) {
	inSettings := a.settingsWin != nil && !a.settingsWin.IsDestroyed() && a.settingsWin.IsVisible()
	a.openRemoteDesktopHostInWindow(rec, inSettings)
}

func (a *app) openRemoteDesktopHostInWindow(rec kongd.HostRecord, inSettings bool) {
	st := a.remoteDesktopState()
	a.closeRemoteDesktopKeepWindow(false)
	st.open = true
	st.openInSettings = inSettings
	st.pickerOpen = false
	st.gen++
	st.hostID = rec.HostID
	if st.hostID == "" {
		st.hostID = rec.ID
	}
	st.recordID = rec.ID
	if st.recordID == "" {
		st.recordID = st.hostID
	}
	st.tlsFingerprint = rec.TLSFingerprint
	st.label = displayHostLabel(rec.Label)
	st.endpoints = append([]string(nil), rec.Endpoints...)
	st.phase = remoteDesktopConnecting
	st.quality = rdQualityHigh
	st.audioEnabled = true
	st.modifiers = map[string]bool{}
	st.modLocked = map[string]bool{}
	st.modLastTap = map[string]time.Time{}
	st.modHoldStart = map[string]time.Time{}
	st.modHolding = map[string]bool{}
	st.trackpadMode = runtime.GOOS == "ios" || !a.isDesktopPlatform()
	st.cursorNX, st.cursorNY = 0.5, 0.5
	st.zoom, st.panX, st.panY = 1, 0, 0
	st.scaleActual = false
	gen := st.gen
	// On desktop, open a dedicated native resizable & full-screenable OS window
	// just like Apple Screen Sharing / Parsec / Jump Desktop.
	_ = a.openRemoteDesktopWindow()
	a.bindRemoteDesktopLifecycle()
	a.invalidateAllWindows()
	go a.remoteDesktopConnectAsync(gen, a.desktopEndpointFor(rec), rec, a.server.cfg.StateDir)
}

// desktopEndpointsFor orders encrypted routes for the host, preferring the
// route already carrying its control connection and falling back across all
// other encrypted routes (LAN / Tailscale / Iroh P2P) if the first fails.
func (a *app) desktopEndpointsFor(rec kongd.HostRecord) []string {
	var out []string
	seen := map[string]bool{}
	add := func(ep string) {
		ep = strings.TrimSpace(ep)
		if ep == "" || seen[ep] || !kongd.EndpointCarriesEncryption(ep) {
			return
		}
		seen[ep] = true
		out = append(out, ep)
	}
	if conn, ok := a.remoteConnSnapshot(rec.ID); ok {
		add(conn.activeEndpoint)
	}
	for _, ep := range rec.Endpoints {
		add(ep)
	}
	return out
}

func (a *app) desktopEndpointFor(rec kongd.HostRecord) string {
	eps := a.desktopEndpointsFor(rec)
	if len(eps) == 0 {
		return ""
	}
	return eps[0]
}

func (a *app) bindRemoteDesktopLifecycle() {
	st := a.remoteDesktopState()
	a.unbindRemoteDesktopLifecycle()
	w := a.remoteDesktopWindow()
	if w == nil {
		return
	}
	isDedicatedDesktop := a.desktopWin != nil && w == a.desktopWin
	st.windowOff = append(st.windowOff,
		w.OnBlur(func() {
			cur := a.remoteDesktopState()
			// Release any held sticky modifiers when switching away so no key sticks.
			if cur.leaseID != "" && len(cur.modifiers) > 0 {
				releaseRemoteKeys(cur.client, cur.sessionID, cur.leaseID, cur.modifiers, cur.target.DisplayID)
			}
			// Dedicated macOS desktop windows stay live side-by-side when unfocused
			// (just like Apple Screen Sharing / Parsec); only pause on hide/background.
			if !isDedicatedDesktop {
				a.pauseRemoteDesktop(true)
			}
		}),
		w.OnHide(func() { a.pauseRemoteDesktop(true) }),
		w.OnFocus(func() { a.resumeRemoteDesktop() }),
		w.OnShow(func() { a.resumeRemoteDesktop() }),
	)
}

func (a *app) unbindRemoteDesktopLifecycle() {
	st := a.remoteDesktopState()
	for _, off := range st.windowOff {
		if off != nil {
			off()
		}
	}
	st.windowOff = nil
}

// pauseRemoteDesktop stops pixels and input when Kong leaves the foreground or
// the desktop window is hidden, releasing control cleanly.
func (a *app) pauseRemoteDesktop(forBackground bool) {
	st := a.remoteDesktopState()
	if !st.open || st.phase != remoteDesktopStreaming {
		return
	}
	// Keep the live video stream running when iOS Picture-in-Picture is armed
	// or active so the floating PiP window stays live while switching apps.
	if forBackground && runtime.GOOS == "ios" && (st.pipActive || st.pipArmed) {
		return
	}
	if !st.pausedAt.IsZero() {
		return
	}
	st.pausedAt = time.Now()
	st.pausedForBackground = forBackground
	sessionID := st.sessionID
	leaseID := st.leaseID
	stream := st.stream
	svc := st.svc
	client := st.client
	st.stream = nil
	st.svc = nil
	st.surface = nil
	st.jpeg = nil
	st.leaseID = ""
	st.sessionID = ""
	st.phase = remoteDesktopReady
	if stream != nil {
		_ = stream.Close()
	}
	if svc != nil {
		if st.audioSvc != nil {
			st.audioSvc.Store(nil)
		}
		_ = svc.SetAudioEnabled(false)
		_ = svc.SetVisible(false)
		_ = svc.Reset()
	}
	st.svcVisible = false
	a.invalidateAllWindows()
	if client == nil || sessionID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if leaseID != "" {
			_, _ = client.Call(ctx, "hostcap.control.release", map[string]any{
				"session_id": sessionID,
				"lease_id":   leaseID,
			}, nil)
		}
		_, _ = client.Call(ctx, "hostcap.capture.stop", map[string]any{"session_id": sessionID}, nil)
	}()
}

// resumeRemoteDesktop reopens the stream when returning inside the grace window.
func (a *app) resumeRemoteDesktop() {
	st := a.remoteDesktopState()
	if !st.open || st.pausedAt.IsZero() || !st.pausedForBackground {
		return
	}
	pausedFor := time.Since(st.pausedAt)
	st.pausedAt = time.Time{}
	st.pausedForBackground = false
	if pausedFor > remoteDesktopResumeWindow || !st.targetValid() {
		a.invalidateAllWindows()
		return
	}
	a.startRemoteDesktopTarget(st.target, false)
}

func (st *remoteDesktopState) targetValid() bool {
	switch st.target.Kind {
	case "display":
		return st.target.DisplayID != 0
	case "window":
		return st.target.WindowID != 0
	}
	return false
}

func (a *app) closeRemoteDesktop(notifyHost bool) {
	a.closeRemoteDesktopWith(notifyHost, true)
	a.closeRemoteDesktopWindow()
}

func (a *app) closeRemoteDesktopKeepWindow(notifyHost bool) {
	a.closeRemoteDesktopWith(notifyHost, true)
}

func (a *app) closeRemoteDesktopWith(notifyHost, invalidate bool) {
	st := a.remoteDesktopState()
	if !st.needsCleanup() {
		return
	}
	sessionID := st.sessionID
	leaseID := st.leaseID
	virtualDispID := st.virtualDisplayID
	client := st.client
	st.pausedAt = time.Time{}
	a.unbindRemoteDesktopLifecycle()
	st.teardownLocal()
	st.reset()
	if invalidate {
		a.invalidateAllWindows()
	}
	if !notifyHost || client == nil || (sessionID == "" && virtualDispID == 0) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if leaseID != "" && sessionID != "" {
			_, _ = client.Call(ctx, "hostcap.control.release", map[string]any{
				"session_id": sessionID,
				"lease_id":   leaseID,
			}, nil)
		}
		if sessionID != "" {
			_, _ = client.Call(ctx, "hostcap.capture.stop", map[string]any{"session_id": sessionID}, nil)
		}
		if virtualDispID != 0 {
			_, _ = client.Call(ctx, "hostcap.display.virtual.destroy", map[string]any{}, nil)
		}
		client.Close(ctx)
	}()
}

func (a *app) remoteDesktopConnectAsync(gen uint64, primaryEndpoint string, rec kongd.HostRecord, stateDir string) {
	candidates := a.desktopEndpointsFor(rec)
	if ep := strings.TrimSpace(primaryEndpoint); ep != "" && kongd.EndpointCarriesEncryption(ep) {
		filtered := []string{ep}
		for _, c := range candidates {
			if c != ep {
				filtered = append(filtered, c)
			}
		}
		candidates = filtered
	}
	if len(candidates) == 0 {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsEncryption
		})
		return
	}
	bearerToken := strings.TrimSpace(rec.Token)
	if bearerToken == "" {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsPairing
		})
		return
	}
	var (
		client *kongd.Client
		err    error
	)
	for _, ep := range candidates {
		p2pDial := a.hostTransportDialer(rec, ep)
		dialCtx, cancelDial := context.WithTimeout(context.Background(), 12*time.Second)
		client, err = kongd.ConnectControl(dialCtx, kongd.ClientOptions{
			Config:         kongd.Config{StateDir: stateDir},
			Endpoint:       ep,
			HostLabel:      rec.Label,
			TLSFingerprint: rec.TLSFingerprint,
			SSHAgent:       rec.SSHAgent,
			AskpassHandler: a.sshPrompts.HandlerForHost(rec.ID, rec.Label),
			BearerToken:    bearerToken,
			P2PDial:        p2pDial,
			ClientLabel:    a.remoteClientLabel(),
			ClientKind:     "app",
			AutoStart:      false,
		})
		cancelDial()
		if err == nil {
			break
		}
		if remoteDesktopLooksUnauthorized(err) {
			break
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err != nil {
		phase, detail := remoteDesktopPhaseForError(err)
		if phase == remoteDesktopError && remoteDesktopLooksUnauthorized(err) {
			phase = remoteDesktopNeedsPairing
		}
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = phase
			st.detail = detail
		})
		return
	}
	if !client.SupportsFeature(kongd.FeatureHostCapV1) {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopUnsupported
		})
		return
	}
	var status kongd.HostCapStatus
	if _, err := client.Call(ctx, "hostcap.status", map[string]any{}, &status); err != nil {
		client.Close(context.Background())
		phase, detail := remoteDesktopPhaseForError(err)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = phase
			st.detail = detail
		})
		return
	}
	var displays struct {
		Displays []kongd.HostCapDisplay `json:"displays"`
	}
	fetchedDisplays := false
	if status.DesktopDeviceID == "" && !status.RemoteScreenView {
		if _, err := client.Call(ctx, "hostcap.displays", map[string]any{}, &displays); err != nil {
			client.Close(context.Background())
			phase, detail := remoteDesktopPhaseForError(err)
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.phase = phase
				st.detail = detail
			})
			return
		}
		fetchedDisplays = true
	} else if !status.RemoteScreenView {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopRemoteDisabled
		})
		return
	}
	if status.NeedsRestart {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsRestart
		})
		return
	}
	if status.ScreenRecording != kongd.HostCapPermissionGranted {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopPermissionNeeded
		})
		return
	}
	var windows struct {
		Windows []kongd.HostCapWindow `json:"windows"`
	}
	if !fetchedDisplays {
		_, _ = client.Call(ctx, "hostcap.displays", map[string]any{}, &displays)
	}
	_, _ = client.Call(ctx, "hostcap.windows", map[string]any{"on_screen_only": true}, &windows)
	var defaultTarget kongd.HostCapTarget
	if len(displays.Displays) > 0 {
		defaultTarget = kongd.HostCapTarget{Kind: "display", DisplayID: displays.Displays[0].ID}
	} else if len(windows.Windows) > 0 {
		win := windows.Windows[0]
		defaultTarget = kongd.HostCapTarget{Kind: "window", WindowID: win.ID, PID: win.PID}
	}
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.client = client
		st.status = status
		st.displays = displays.Displays
		st.windows = windows.Windows
		st.phase = remoteDesktopReady
		st.detail = ""
		if !st.targetValid() && defaultTarget.Kind != "" {
			st.target = defaultTarget
		}
		if st.targetValid() && st.stream == nil && !st.busy {
			a.startRemoteDesktopTarget(st.target, false)
		}
	})
}

func remoteDesktopLooksUnauthorized(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "401") || strings.Contains(text, "403") ||
		strings.Contains(text, "pair this client") || strings.Contains(text, "unauthorized")
}

func (a *app) pairRemoteDesktopPIN() {
	st := a.remoteDesktopState()
	if st.pairingBusy || st.pin == "" {
		return
	}
	st.pairingBusy = true
	st.errText = ""
	gen := st.gen
	recordID := st.recordID
	fingerprint := st.tlsFingerprint
	label := st.label
	pin := strings.TrimSpace(st.pin)
	endpoint := ""
	if conn, ok := a.remoteConnSnapshot(recordID); ok {
		endpoint = conn.activeEndpoint
	}
	stateDir := a.server.cfg.StateDir
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		pairedRec, err := kongd.ExchangePairingPIN(ctx, endpoint, fingerprint, pin, a.remoteClientLabel())
		var rec kongd.HostRecord
		if err == nil {
			rec = a.remoteHostRecord(recordID)
			rec.Token = pairedRec.Token
			if rec.HostID == "" {
				rec.HostID = pairedRec.HostID
			}
			if len(rec.Endpoints) == 0 {
				rec.Endpoints = []string{endpoint}
			}
			if rec.Label == "" {
				rec.Label = label
			}
		}
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.pairingBusy = false
			if err != nil {
				st.errText = err.Error()
				return
			}
			st.pin = ""
			st.phase = remoteDesktopConnecting
		})
		if err == nil {
			go a.remoteDesktopConnectAsync(gen, a.desktopEndpointFor(rec), rec, stateDir)
		}
	}()
}

func (a *app) pairRemoteDesktopCode() {
	st := a.remoteDesktopState()
	if st.pairingBusy || strings.TrimSpace(st.code) == "" {
		return
	}
	bundle, err := kongd.ParsePairingCode(st.code)
	if err != nil {
		st.errText = err.Error()
		a.invalidateAllWindows()
		return
	}
	st.pairingBusy = true
	st.errText = ""
	gen := st.gen
	recordID := st.recordID
	stateDir := a.server.cfg.StateDir
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		pairedRec, err := kongd.ExchangePairingBundle(ctx, bundle, a.remoteClientLabel())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.pairingBusy = false
			if err != nil {
				st.errText = err.Error()
				return
			}
			st.code = ""
			st.phase = remoteDesktopConnecting
		})
		if err == nil {
			rec := a.remoteHostRecord(recordID)
			rec.Token = pairedRec.Token
			if len(rec.Endpoints) == 0 {
				rec.Endpoints = pairedRec.Endpoints
			}
			go a.remoteDesktopConnectAsync(gen, a.desktopEndpointFor(rec), rec, stateDir)
		}
	}()
}

func (a *app) remoteHostRecord(hostID string) kongd.HostRecord {
	for _, rec := range a.remoteHostsSnapshot() {
		if rec.HostID == hostID || rec.ID == hostID {
			return rec
		}
	}
	return kongd.HostRecord{HostID: hostID, ID: hostID}
}

func remoteDesktopCaptureOptionsForQuality(client *kongd.Client, target kongd.HostCapTarget, quality string, preferJPEG bool) kongd.HostCapCaptureOptions {
	opts := kongd.HostCapCaptureOptions{Target: target}
	if preferJPEG {
		opts.Mode = kongd.HostCapCaptureSnapshot
		opts.Codec = kongd.HostCapCodecJPEG
		opts.Preset = "snapshot"
		return opts
	}
	opts.Mode = kongd.HostCapCaptureLive
	useHEVC := client != nil && client.SupportsFeature(kongd.FeatureHostCapHEVCV1)
	if useHEVC {
		opts.Codec = kongd.HostCapCodecHEVC
	} else {
		opts.Codec = kongd.HostCapCodecH264
	}
	switch quality {
	case rdQualityLow:
		opts.Preset = "standard"
		opts.MaxWidth = 1280
		opts.MaxHeight = 720
		opts.FPS = 24
	case rdQualityBalanced:
		opts.Preset = "standard"
		opts.MaxWidth = 1920
		opts.MaxHeight = 1920
		opts.FPS = 30
	default:
		opts.Preset = "high"
		opts.MaxWidth = 2560
		opts.MaxHeight = 2560
		opts.FPS = 60
	}
	return opts
}

// startRemoteDesktopTarget stops the previous capture before starting the new
// one, so switching displays or quality never leaves an orphan stream running.
func (a *app) startRemoteDesktopTarget(target kongd.HostCapTarget, snapshot bool) {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	gen := st.gen
	client := st.client
	oldSession := st.sessionID
	oldLease := st.leaseID
	hadFrame := st.phase == remoteDesktopStreaming && (st.jpeg != nil || st.surface != nil)
	if st.stream != nil {
		_ = st.stream.Close()
	}
	if !hadFrame {
		if st.svc != nil {
			_ = st.svc.SetVisible(false)
			_ = st.svc.Reset()
		}
		st.svcVisible = false
		st.surface = nil
		st.jpeg = nil
		st.phase = remoteDesktopConnecting
		st.switching = false
	} else {
		// Keep the previous frame subtly dimmed underneath while switching
		// display or quality so there is never a jarring black flash.
		st.switching = true
	}
	st.stream = nil
	st.localLeaseClear()
	st.target = target
	st.busy = true
	st.detail = ""
	st.measuredFPS = 0
	preferJPEG := st.preferJPEG || snapshot
	quality := st.quality
	if quality == "" {
		quality = rdQualityHigh
		st.quality = quality
	}
	a.invalidateAllWindows()

	opts := remoteDesktopCaptureOptionsForQuality(client, target, quality, preferJPEG)
	if opts.Mode == kongd.HostCapCaptureLive && target.Kind == "display" {
		// Suppress baked-in cursor in live display video so macOS uses native
		// 120Hz NSCursor / CursorOverlayLayer and iOS uses CursorOverlayLayer +
		// PointerLoupeView with zero double-cursors.
		opts.ShowCursor = false
		opts.CaptureAudio = st.audioEnabled
		opts.HDR = st.hdrEnabled
		opts.Chroma444 = st.chroma444Enabled && !st.hdrEnabled
	} else {
		opts.ShowCursor = true
	}
	st.audioCaptured = opts.CaptureAudio
	st.aspectSized = false
	if st.audioSvc == nil {
		st.audioSvc = &atomic.Pointer[remoteview.Service]{}
	}
	audioSvcPtr := st.audioSvc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if oldSession != "" {
			if oldLease != "" {
				_, _ = client.Call(ctx, "hostcap.control.release", map[string]any{
					"session_id": oldSession, "lease_id": oldLease,
				}, nil)
			}
			_, _ = client.Call(ctx, "hostcap.capture.stop", map[string]any{"session_id": oldSession}, nil)
		}
		var res kongd.HostCapStartResult
		if _, err := client.Call(ctx, "hostcap.capture.start", opts, &res); err != nil {
			phase, detail := remoteDesktopPhaseForError(err)
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.busy = false
				st.switching = false
				st.phase = phase
				st.detail = detail
			})
			return
		}
		stream, err := client.DialHostStream(ctx, res.SessionID, res.Ticket)
		if err != nil {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.busy = false
				st.switching = false
				st.phase = remoteDesktopError
				st.detail = err.Error()
			})
			return
		}
		stream.OnAudio(func(data []byte, ptsMicros int64) {
			if p := audioSvcPtr.Load(); p != nil && *p != nil {
				_ = (*p).DecodeAudio(data, ptsMicros)
			}
		})
		stream.OnCursorShape(func(shape string) {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream == stream && st.cursorShape != shape {
					st.cursorShape = shape
				}
			})
		})
		stream.OnCursorState(func(cs kongd.HostCapCursorState) {
			a.runHubUIUpdate(func() {
				st := a.remoteDesktopState()
				if !st.open || st.gen != gen || st.stream != stream {
					return
				}
				shapeChanged := cs.Shape != "" && st.cursorShape != cs.Shape
				if shapeChanged {
					st.cursorShape = cs.Shape
				}
				if st.svc != nil {
					_ = st.svc.SetRemoteCursor(cs.X, cs.Y, cs.Shape, cs.Visible)
				}
				if shapeChanged {
					a.syncRemoteDesktopNativeInteraction()
					a.invalidateAllWindows()
				}
			})
		})
		stream.OnClipboard(func(text string) {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream != stream || st.clipboardSyncDisabled || text == "" || text == st.lastClipboard {
					return
				}
				st.lastClipboard = text
				if st.writeClipboard != nil {
					st.writeClipboard(text)
				}
				a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardPulled())
			})
		})
		stream.OnClipboardImage(func(png []byte) {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream != stream || st.clipboardSyncDisabled || len(png) == 0 || st.svc == nil {
					return
				}
				if err := st.svc.WriteClipboardImage(png); err == nil {
					a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardImagePulled())
				}
			})
		})
		stream.OnPong(func(rttMs int64) {
			a.runHubUIUpdate(func() {
				st := a.remoteDesktopState()
				if !st.open || st.gen != gen || st.stream != stream || !st.showDebugHUD {
					return
				}
				if st.rttMs != rttMs {
					st.rttMs = rttMs
					a.invalidateAllWindows()
				}
			})
		})
		stream.OnControlReleased(func(leaseID, reason string) {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream != stream {
					return
				}
				if st.leaseID != "" && (leaseID == "" || st.leaseID == leaseID) {
					st.localLeaseClear()
				}
			})
		})
		if target.Kind == "display" && target.DisplayID != 0 {
			go a.remoteDesktopFetchDisplayModes(gen, client, target.DisplayID)
		}
		autoAcquire := false
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.busy = false
			st.switching = false
			if st.svc != nil {
				_ = st.svc.Reset()
			}
			st.stream = stream
			st.sessionID = res.SessionID
			st.codec = res.Codec
			st.streamFPS = res.FPS
			st.transportName = stream.Transport()
			st.cursorShape = ""
			st.zoom, st.panX, st.panY = 1, 0, 0
			st.scaleActual = false
			st.phase = remoteDesktopStreaming
			st.pausedAt = time.Time{}
			st.canvasPendingFocus = true
			// Auto-acquire control like Parsec / Apple Screen Sharing when the
			// host already granted control AND Accessibility is ready, and the
			// user hasn't explicitly opted into View-Only mode.
			if !snapshot && st.target.Kind == "display" && st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.userViewOnly {
				autoAcquire = true
			}
		})
		if autoAcquire {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream == stream && st.leaseID == "" && !st.busy {
					a.remoteDesktopAcquireControl()
				}
			})
		}
		go a.remoteDesktopReadLoop(gen, client, stream, audioSvcPtr, opts.Mode == kongd.HostCapCaptureSnapshot)
	}()
}

func (st *remoteDesktopState) localLeaseClear() {
	st.leaseID = ""
	st.pressActive = false
	st.pressDragged = false
	st.trackpadDrag = false
	st.cursorShape = ""
}

func (a *app) remoteDesktopReadLoop(gen uint64, client *kongd.Client, stream *kongd.HostCapStream, activeSvcPtr *atomic.Pointer[remoteview.Service], snapshot bool) {
	var lastCodec string
	var lastW, lastH int
	var lastAVCC string
	var lastTransport string
	var svcConfigured bool
	var fpsCount int
	var lastReportedFPS = -1
	fpsWindowStart := time.Now()
	for {
		frame, err := stream.ReadFrame(context.Background())
		if err != nil {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream != stream {
					return
				}
				st.stream = nil
				st.sessionID = ""
				st.measuredFPS = 0
				st.localLeaseClear()
				st.phase = remoteDesktopReady
				if snapshot && st.jpeg != nil {
					st.detail = ""
					return
				}
				st.clearVideoSurface()
				st.jpeg = nil
				st.detail = err.Error()
			})
			return
		}
		fpsCount++
		statsTick := false
		updateFPS := -1
		if elapsed := time.Since(fpsWindowStart); elapsed >= time.Second {
			statsTick = true
			fps := int(float64(fpsCount)/elapsed.Seconds() + 0.5)
			fpsCount = 0
			fpsWindowStart = time.Now()
			if fps != lastReportedFPS {
				lastReportedFPS = fps
				updateFPS = fps
			}
		}
		cfg := stream.Config()
		out := remoteDesktopFrame{
			codec:    frame.Codec,
			data:     frame.Data,
			keyframe: frame.Keyframe,
			pts:      frame.PTSMicros,
		}
		if frame.Codec == kongd.HostCapCodecJPEG {
			if img, derr := jpeg.Decode(bytes.NewReader(frame.Data)); derr == nil {
				out.bitmap = ui.NewBitmap(img)
				b := img.Bounds()
				out.bitmapW, out.bitmapH = b.Dx(), b.Dy()
			}
		} else {
			if cfg.Codec != lastCodec || cfg.Width != lastW || cfg.Height != lastH || cfg.AVCC != lastAVCC {
				out.configure = true
				out.width, out.height, out.fps = cfg.Width, cfg.Height, cfg.FPS
				out.avcc, _ = base64.StdEncoding.DecodeString(cfg.AVCC)
				lastCodec, lastW, lastH, lastAVCC = cfg.Codec, cfg.Width, cfg.Height, cfg.AVCC
			}
		}
		transport := stream.Transport()
		transportChanged := transport != "" && transport != lastTransport
		if transportChanged {
			lastTransport = transport
		}

		// Fast path (60fps steady-state video): decode directly on the background
		// reader goroutine! Remoteview pushes decoded CMSampleBuffers straight to
		// AVSampleBufferDisplayLayer with ZERO main-thread hops and ZERO MyGo UI
		// window invalidations per frame.
		if frame.Codec != kongd.HostCapCodecJPEG && !out.configure && svcConfigured && activeSvcPtr != nil {
			if p := activeSvcPtr.Load(); p != nil && *p != nil {
				svc := *p
				if derr := svc.Decode(out.data, out.keyframe, out.pts); derr != nil {
					if errors.Is(derr, remoteview.ErrKeyframeRequired) {
						go func() { _ = stream.RequestKeyframe() }()
					}
				}
				if statsTick || transportChanged {
					stats := svc.Stats()
					a.runHubUIUpdate(func() {
						st := a.remoteDesktopState()
						if !st.open || st.gen != gen || st.stream != stream {
							return
						}
						changed := false
						if updateFPS >= 0 {
							st.measuredFPS = updateFPS
							changed = true
						}
						if transportChanged {
							st.transportName = transport
							changed = true
						}
						if statsTick {
							st.frameDecoded = stats.Decoded
							st.frameDrops = stats.Dropped
							st.shownFPS = stats.ShownFPS
							st.decodeMs = stats.DecodeMs
							st.bitrateBps = stats.BitrateBps
							st.stutters = stats.Stutters
							st.stutterTimeline = stats.Timeline
							if st.showDebugHUD {
								changed = true
								s := st.stream
								go func() { _ = s.Ping(time.Now().UnixMilli()) }()
							}
						}
						if changed {
							a.invalidateAllWindows()
						}
					})
				}
				continue
			}
		}

		// Slow path: JPEG frame, initial decoder creation, or codec/resolution reconfiguration.
		done := make(chan bool, 1)
		a.runHubUIUpdate(func() {
			configuredNow := false
			defer func() { done <- configuredNow }()
			st := a.remoteDesktopState()
			if !st.open || st.gen != gen || st.stream != stream {
				return
			}
			if updateFPS >= 0 {
				st.measuredFPS = updateFPS
			}
			if transport != "" {
				st.transportName = transport
			}
			a.applyRemoteDesktopFrame(st, client, stream, out)
			configuredNow = st.svc != nil && st.svcVisible && frame.Codec != kongd.HostCapCodecJPEG
			a.invalidateAllWindows()
		})
		if <-done {
			svcConfigured = true
		}
	}
}

func (a *app) applyRemoteDesktopFrame(st *remoteDesktopState, client *kongd.Client, stream *kongd.HostCapStream, frame remoteDesktopFrame) {
	if frame.codec == kongd.HostCapCodecJPEG {
		if frame.bitmap != nil {
			st.jpeg = frame.bitmap
			st.frameW, st.frameH = frame.bitmapW, frame.bitmapH
		}
		return
	}
	if st.svc == nil {
		svc, err := remoteview.New()
		if err != nil {
			st.preferJPEG = true
			a.startRemoteDesktopTarget(st.target, false)
			return
		}
		st.svc = svc
		if st.audioSvc == nil {
			st.audioSvc = &atomic.Pointer[remoteview.Service]{}
		}
		svcCopy := svc
		st.audioSvc.Store(&svcCopy)
		_ = svc.SetAudioEnabled(st.audioEnabled && st.phase == remoteDesktopStreaming)
		st.hasLastInteraction = false
		a.bindRemoteDesktopNativeInput(st.gen, svc)
		if surface, err := svc.Surface(); err == nil {
			st.surface = surface
		}
		a.syncRemoteDesktopNativeInteraction()
	}
	if st.surface == nil {
		if surface, err := st.svc.Surface(); err == nil {
			st.surface = surface
		}
	}
	st.jpeg = nil
	if !st.svcVisible {
		if err := st.svc.SetVisible(true); err != nil {
			st.detail = err.Error()
		} else {
			st.svcVisible = true
		}
	}
	if frame.configure && len(frame.avcc) > 0 {
		if err := st.svc.ConfigureCodec(string(frame.codec), frame.width, frame.height, frame.avcc); err != nil {
			st.detail = err.Error()
		}
		st.frameW, st.frameH = frame.width, frame.height
	}
	if err := st.svc.Decode(frame.data, frame.keyframe, frame.pts); err != nil {
		if errors.Is(err, remoteview.ErrKeyframeRequired) {
			go func() { _ = stream.RequestKeyframe() }()
			return
		}
		st.detail = err.Error()
	}
	_ = client
}

func remoteDesktopMergeModifiers(st *remoteDesktopState, nativeMods []string) []string {
	if len(nativeMods) == 0 && len(st.modifiers) == 0 {
		return nil
	}
	out := make([]string, 0, len(nativeMods)+len(st.modifiers))
	seen := make(map[string]bool, len(nativeMods)+len(st.modifiers))
	for _, m := range nativeMods {
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if st.modifiers[name] && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func (a *app) syncRemoteDesktopNativeInteraction() {
	st := a.remoteDesktopState()
	if st.svc == nil {
		return
	}
	next := remoteview.InteractionState{
		Controlling:       st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display",
		ObserveOnly:       st.target.Kind != "display" || st.userViewOnly,
		ZoomMode:          st.zoomMode,
		PointerLock:       st.pointerLockDesired,
		TrackpadMode:      st.trackpadMode,
		CursorShape:       st.cursorShape,
		ChromeBlocking:    st.infoMenuOpen || st.targetMenuOpen || st.clipMenuOpen || st.cmdMenuOpen || st.mobileSheetOpen,
		NaturalScrolling:  true,
		LocalIME:          st.localIME,
		ShowCursorOverlay: runtime.GOOS == "ios" || !a.isDesktopPlatform() || st.leaseID == "",
		CursorScale:       remoteDesktopEffectiveCursorScale(st.cursorScale),
	}
	if st.hasLastInteraction && st.lastInteraction == next {
		return
	}
	st.lastInteraction = next
	st.hasLastInteraction = true
	_ = st.svc.SetInteraction(next)
}

func (a *app) bindRemoteDesktopNativeInput(gen uint64, svc remoteview.Service) {
	_ = svc.OnInput(func(act remoteview.InputAction) {
		st := a.remoteDesktopState()
		if !st.open || st.gen != gen || st.svc != svc {
			return
		}
		switch act.Kind {
		case "viewport":
			changed := false
			if act.Zoom >= 0.99 && absF(float32(st.zoom-act.Zoom)) > 0.005 {
				st.zoom = act.Zoom
				changed = true
			}
			if st.scaleActual != act.ScaleActual {
				st.scaleActual = act.ScaleActual
				changed = true
			}
			ll, lt := float32(act.LetterLeft), float32(act.LetterTop)
			if absF(st.nativeLetterLeft-ll) > 0.5 || absF(st.nativeLetterTop-lt) > 0.5 {
				st.nativeLetterLeft, st.nativeLetterTop = ll, lt
				changed = true
			}
			if act.ViewWidth > 0 && act.ViewHeight > 0 {
				st.lastCanvasW, st.lastCanvasH = float32(act.ViewWidth), float32(act.ViewHeight)
				if st.virtualDisplayOn && st.virtualDisplayID != 0 && st.client != nil {
					desiredW, desiredH := remoteDesktopVirtualDisplayLogicalSize(act.ViewWidth, act.ViewHeight)
					if absInt(desiredW-st.virtualDisplayW) >= 40 || absInt(desiredH-st.virtualDisplayH) >= 40 {
						st.virtualResizeGen++
						resizeGen := st.virtualResizeGen
						go func(w, h int) {
							time.Sleep(450 * time.Millisecond)
							a.remoteDesktopResizeVirtualDisplay(gen, resizeGen, w, h)
						}(desiredW, desiredH)
					}
				}
			}
			if changed {
				a.invalidateAllWindows()
			}
		case "pip":
			if st.pipActive != act.Active {
				st.pipActive = act.Active
				a.invalidateAllWindows()
			}
		case "pointer_lock":
			if st.pointerLocked != act.Active {
				st.pointerLocked = act.Active
				if act.Active {
					until := time.Now().Add(3 * time.Second)
					st.pointerLockHintUntil = until
					go func() {
						time.Sleep(3050 * time.Millisecond)
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							if cur.pointerLockHintUntil.Equal(until) {
								cur.pointerLockHintUntil = time.Time{}
							}
						})
					}()
				} else {
					st.pointerLockHintUntil = time.Time{}
				}
				a.invalidateAllWindows()
			}
		case "keyboard":
			if st.keyboardOpen != act.Active {
				st.keyboardOpen = act.Active
				a.invalidateAllWindows()
			}
		case "occlusion":
			st.occlusionGen++
			occGen := st.occlusionGen
			if act.Active {
				st.occluded = true
				go func() {
					time.Sleep(1500 * time.Millisecond)
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						if cur.occluded && cur.occlusionGen == occGen {
							a.pauseRemoteDesktop(true)
						}
					})
				}()
			} else {
				st.occluded = false
				a.resumeRemoteDesktop()
			}
		case "aspect_size":
			if !st.aspectSized && act.ViewWidth > 0 && act.ViewHeight > 0 {
				st.aspectSized = true
				a.resizeRemoteDesktopWindowToAspect(int(act.ViewWidth), int(act.ViewHeight))
			}
		case "drop_hover":
			if st.dropHover != act.Active {
				st.dropHover = act.Active
				a.invalidateAllWindows()
			}
		case "drop_files":
			st.dropHover = false
			a.invalidateAllWindows()
			var paths []string
			if err := json.Unmarshal([]byte(act.Text), &paths); err == nil && len(paths) > 0 {
				a.remoteDesktopUploadDroppedFiles(paths)
			}
		case "dismiss_chrome":
			changed := false
			if st.infoMenuOpen || st.targetMenuOpen || st.clipMenuOpen || st.cmdMenuOpen {
				st.closeMenus()
				changed = true
			}
			if st.mobileToolbarExpanded {
				st.mobileToolbarExpanded = false
				changed = true
			}
			if changed {
				a.syncRemoteDesktopNativeInteraction()
				a.invalidateAllWindows()
			}
		case "focus_request":
			if st.leaseID == "" && !st.userViewOnly && st.target.Kind == "display" &&
				st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.busy && st.sessionID != "" {
				a.remoteDesktopAcquireControl()
			}
		case "clipboard_paste":
			if !st.clipboardSyncDisabled {
				a.remoteDesktopSyncClipboardToHost()
			}
		case "clipboard_copy":
			if !st.clipboardSyncDisabled {
				go func() {
					time.Sleep(150 * time.Millisecond)
					a.remoteDesktopPullClipboardFromHost()
				}()
			}
		case "release_keys":
			if st.leaseID != "" && len(st.modifiers) > 0 {
				releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.modifiers, st.target.DisplayID)
			}
		case "mouse_move", "mouse_down", "mouse_up", "scroll":
			if st.leaseID == "" || st.target.Kind != "display" {
				return
			}
			st.cursorNX, st.cursorNY = act.X, act.Y
			if act.Kind == "mouse_down" {
				st.lastClickAt = time.Now()
			}
			a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
				Kind:        act.Kind,
				DisplayID:   st.target.DisplayID,
				X:           act.X,
				Y:           act.Y,
				Button:      act.Button,
				Clicks:      act.Clicks,
				DeltaX:      act.DeltaX,
				DeltaY:      act.DeltaY,
				Modifiers:   remoteDesktopMergeModifiers(st, act.Modifiers),
				Precise:     act.Precise,
				ScrollPhase: act.ScrollPhase,
			}})
			if act.Kind == "mouse_up" {
				a.remoteDesktopConsumeStickyModifiers()
			}
			if runtime.GOOS == "ios" && st.trackpadMode {
				a.invalidateAllWindows()
			}
		case "key_down", "key_up":
			if st.leaseID == "" || st.target.Kind != "display" {
				return
			}
			a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
				Kind:       act.Kind,
				DisplayID:  st.target.DisplayID,
				Key:        act.Key,
				HasKeyCode: act.HasKeyCode,
				KeyCode:    act.KeyCode,
				Modifiers:  remoteDesktopMergeModifiers(st, act.Modifiers),
			}})
			if act.Kind == "key_up" {
				a.remoteDesktopConsumeStickyModifiers()
			}
		case "text":
			if st.leaseID == "" || st.target.Kind != "display" || act.Text == "" {
				return
			}
			a.remoteDesktopDispatchVirtualText(act.Text)
		}
	})
}

func (a *app) remoteDesktopAcquireControl() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.sessionID == "" || st.busy {
		return
	}
	if st.target.Kind != "display" {
		st.detail = "window"
		a.invalidateAllWindows()
		return
	}
	st.userViewOnly = false
	gen := st.gen
	client := st.client
	sessionID := st.sessionID
	st.busy = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			LeaseID string `json:"lease_id"`
		}
		_, err := client.Call(ctx, "hostcap.control.acquire", map[string]any{"session_id": sessionID}, &out)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.busy = false
			if err != nil {
				if apiErr, ok := err.(*kongd.APIError); ok {
					switch apiErr.Code {
					case kongd.ErrCodeControlLeaseConflict:
						st.detail = "control_lease_conflict"
					case kongd.ErrCodePermissionRequired, kongd.ErrCodePermissionDenied:
						st.detail = "accessibility_required"
					case kongd.ErrCodePermissionNeedsRestart:
						st.detail = "needs_restart"
					default:
						st.detail = apiErr.Message
					}
				} else {
					st.detail = err.Error()
				}
				return
			}
			st.leaseID = out.LeaseID
			st.detail = ""
			st.canvasPendingFocus = true
		})
	}()
}

func (a *app) remoteDesktopReleaseControl() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.sessionID == "" || st.leaseID == "" {
		return
	}
	st.userViewOnly = true
	gen := st.gen
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	st.leaseID = ""
	st.keyboardOpen = false
	st.kbFocusBind = false
	releaseRemoteKeys(client, sessionID, leaseID, st.modifiers, st.target.DisplayID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "hostcap.control.release", map[string]any{
			"session_id": sessionID, "lease_id": leaseID,
		}, nil)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.detail = ""
		})
	}()
}

func remoteDesktopKeyUpName(name string) string {
	switch name {
	case "cmd":
		return "command"
	case "ctrl":
		return "control"
	}
	return name
}

func remoteDesktopReleaseEvents(mods map[string]bool, displayID uint32) []kongd.HostCapInputEvent {
	events := make([]kongd.HostCapInputEvent, 0, len(mods))
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if mods[name] {
			events = append(events, kongd.HostCapInputEvent{
				Kind: "key_up", DisplayID: displayID, Key: remoteDesktopKeyUpName(name),
			})
		}
	}
	return events
}

func releaseRemoteKeys(client *kongd.Client, sessionID, leaseID string, mods map[string]bool, displayID uint32) {
	events := remoteDesktopReleaseEvents(mods, displayID)
	for name := range mods {
		delete(mods, name)
	}
	if len(events) == 0 || client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "hostcap.input.send", map[string]any{
			"session_id": sessionID, "lease_id": leaseID, "events": events,
		}, nil)
	}()
}

func (a *app) sendRemoteDesktopInput(events []kongd.HostCapInputEvent) {
	st := a.remoteDesktopState()
	if len(events) == 0 || st.leaseID == "" {
		return
	}
	stream := st.stream
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	if stream != nil {
		go func() { _ = stream.SendInput(leaseID, events) }()
		return
	}
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "hostcap.input.send", map[string]any{
			"session_id": sessionID, "lease_id": leaseID, "events": events,
		}, nil)
	}()
}

// remoteDesktopNormalizedPoint maps a point inside the view to 0..1 on the
// shared display, removing the letterbox bars first.
func remoteDesktopNormalizedPoint(ev ui.InputEvent, view ui.Rect, frameW, frameH int) (float64, float64, bool) {
	return remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, frameW, frameH, 1, 0, 0)
}

func remoteDesktopNormalizedPointWithViewport(px, py float32, view ui.Rect, frameW, frameH int, zoom, panX, panY float64) (float64, float64, bool) {
	ux, uy := px, py
	if zoom > 1.001 && view.W > 0 && view.H > 0 {
		cx := view.W / 2
		cy := view.H / 2
		ux = float32((float64(px)-float64(cx)-panX*float64(view.W))/zoom) + cx
		uy = float32((float64(py)-float64(cy)-panY*float64(view.H))/zoom) + cy
	}
	x, y, w, h := remoteDesktopLetterbox(view.W, view.H, frameW, frameH)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	nx := (ux - x) / w
	ny := (uy - y) / h
	if nx < 0 || nx > 1 || ny < 0 || ny > 1 {
		return 0, 0, false
	}
	return float64(nx), float64(ny), true
}

// remoteDesktopNormalizedPointClamped maps any pointer coordinate (even in
// letterbox margins during an active drag) into [0, 1] so drags and mouse_up
// are never dropped at screen edges.
func remoteDesktopNormalizedPointClamped(px, py float32, view ui.Rect, frameW, frameH int, zoom, panX, panY float64) (float64, float64, bool) {
	ux, uy := px, py
	if zoom > 1.001 && view.W > 0 && view.H > 0 {
		cx := view.W / 2
		cy := view.H / 2
		ux = float32((float64(px)-float64(cx)-panX*float64(view.W))/zoom) + cx
		uy = float32((float64(py)-float64(cy)-panY*float64(view.H))/zoom) + cy
	}
	x, y, w, h := remoteDesktopLetterbox(view.W, view.H, frameW, frameH)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return remoteDesktopClamp01(float64((ux - x) / w)), remoteDesktopClamp01(float64((uy - y) / h)), true
}

// remoteDesktopPointToView maps normalized 0..1 display coordinates back into
// view pixel coordinates (accounting for letterbox and GPU zoom/pan) so the
// mobile virtual cursor sits on the exact target pixel.
func remoteDesktopPointToView(nx, ny float64, view ui.Rect, frameW, frameH int, zoom, panX, panY float64) (float32, float32, bool) {
	if view.W <= 0 || view.H <= 0 {
		return 0, 0, false
	}
	x, y, w, h := remoteDesktopLetterbox(view.W, view.H, frameW, frameH)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	ux := x + float32(remoteDesktopClamp01(nx))*w
	uy := y + float32(remoteDesktopClamp01(ny))*h
	if zoom > 1.001 {
		cx := view.W / 2
		cy := view.H / 2
		ux = float32(float64(ux-cx)*zoom+panX*float64(view.W)) + cx
		uy = float32(float64(uy-cy)*zoom+panY*float64(view.H)) + cy
	}
	return ux, uy, true
}

func remoteDesktopUICursor(shape string) ui.Cursor {
	switch shape {
	case "pointer":
		return ui.CursorPointer
	case "text":
		return ui.CursorText
	case "crosshair":
		return ui.CursorCrosshair
	case "grab":
		return ui.CursorGrab
	case "grabbing":
		return ui.CursorGrabbing
	case "resize_ew":
		return ui.CursorResizeEW
	case "resize_ns":
		return ui.CursorResizeNS
	case "not_allowed":
		return ui.CursorNotAllowed
	default:
		return ui.CursorDefault
	}
}

func remoteDesktopClamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (a *app) remoteDesktopSetViewport(zoom, panX, panY float64) {
	st := a.remoteDesktopState()
	if zoom <= 1.01 {
		zoom, panX, panY = 1, 0, 0
	} else if zoom > 4 {
		zoom = 4
	}
	maxPan := (zoom - 1) / 2
	if maxPan < 0 {
		maxPan = 0
	}
	if panX < -maxPan {
		panX = -maxPan
	} else if panX > maxPan {
		panX = maxPan
	}
	if panY < -maxPan {
		panY = -maxPan
	} else if panY > maxPan {
		panY = maxPan
	}
	st.zoom, st.panX, st.panY = zoom, panX, panY
	if st.svc != nil {
		_ = st.svc.SetViewport(zoom, panX, panY)
	}
	if zoom <= 1.01 {
		st.scaleActual = false
	}
}

// remoteDesktopActualScale computes the zoom factor that displays the remote
// display at crisp 1:1 actual pixels relative to the current Fit-to-Window view.
func remoteDesktopActualScale(st *remoteDesktopState) float64 {
	if st == nil || st.frameW <= 0 || st.frameH <= 0 || st.lastCanvasW <= 0 || st.lastCanvasH <= 0 {
		return 1.5
	}
	_, _, fitW, fitH := remoteDesktopLetterbox(st.lastCanvasW, st.lastCanvasH, st.frameW, st.frameH)
	if fitW <= 0 || fitH <= 0 {
		return 1.5
	}
	z := float64(st.frameW) / float64(fitW)
	if z < 1.15 {
		return 1.5
	}
	if z > 4 {
		return 4
	}
	return z
}

func (a *app) remoteDesktopToggleScale() {
	st := a.remoteDesktopState()
	if st.svc != nil && st.codec.IsVideo() {
		nextActual := st.zoom <= 1.01
		st.scaleActual = nextActual
		_ = st.svc.SetScaleMode(nextActual)
		a.invalidateAllWindows()
		return
	}
	if st.zoom > 1.01 {
		st.scaleActual = false
		a.remoteDesktopSetViewport(1, 0, 0)
	} else {
		st.scaleActual = true
		a.remoteDesktopSetViewport(remoteDesktopActualScale(st), 0, 0)
	}
	a.invalidateAllWindows()
}

// remoteDesktopTapModifier implements 3-state modifier ergonomics:
// single tap -> one-shot sticky (accent circle, auto-releases after next key),
// double tap within 420ms -> locked (accent circle + white underline bar),
// tap while locked -> unlock & release.
func (a *app) remoteDesktopTapModifier(id, keyName string, now time.Time) {
	st := a.remoteDesktopState()
	if st.modifiers == nil {
		st.modifiers = map[string]bool{}
	}
	if st.modLocked == nil {
		st.modLocked = map[string]bool{}
	}
	if st.modLastTap == nil {
		st.modLastTap = map[string]time.Time{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	if st.modLocked[id] {
		delete(st.modLocked, id)
		delete(st.modifiers, id)
		delete(st.modLastTap, id)
		a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
			Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
		return
	}
	if st.modifiers[id] {
		if prev := st.modLastTap[id]; !prev.IsZero() && now.Sub(prev) <= 420*time.Millisecond {
			st.modLocked[id] = true
			st.modLastTap[id] = now
			return
		}
		delete(st.modifiers, id)
		delete(st.modLastTap, id)
		a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
			Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
		return
	}
	st.modifiers[id] = true
	st.modLastTap[id] = now
	a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
		Kind: "key_down", DisplayID: st.target.DisplayID, Key: keyName,
		Modifiers: remoteDesktopEventModifiers(st, 0),
	}})
}

// remoteDesktopModifierPressDown handles pointer-down on a 4-state mobile
// modifier key (hold >= 300ms -> active while held, released on lift;
// quick tap -> one-shot sticky; double tap -> locked; tap while locked -> off).
func (a *app) remoteDesktopModifierPressDown(id, keyName string, now time.Time) {
	st := a.remoteDesktopState()
	if st.modifiers == nil {
		st.modifiers = map[string]bool{}
	}
	if st.modHoldStart == nil {
		st.modHoldStart = map[string]time.Time{}
	}
	if st.modHolding == nil {
		st.modHolding = map[string]bool{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	st.modHoldStart[id] = now
	if !st.modifiers[id] {
		st.modHolding[id] = true
		st.modifiers[id] = true
		a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
			Kind: "key_down", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
	} else {
		st.modHolding[id] = false
	}
}

// remoteDesktopModifierPressUp resolves pointer-up for a 4-state modifier key.
func (a *app) remoteDesktopModifierPressUp(id, keyName string, now time.Time) {
	st := a.remoteDesktopState()
	if now.IsZero() {
		now = time.Now()
	}
	started := st.modHoldStart[id]
	wasHolding := st.modHolding[id]
	delete(st.modHoldStart, id)
	delete(st.modHolding, id)
	if !started.IsZero() && now.Sub(started) >= 300*time.Millisecond {
		// Press-and-hold released: immediately lift the modifier.
		delete(st.modLocked, id)
		delete(st.modifiers, id)
		delete(st.modLastTap, id)
		a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
			Kind: "key_up", DisplayID: st.target.DisplayID, Key: keyName,
			Modifiers: remoteDesktopEventModifiers(st, 0),
		}})
		return
	}
	if wasHolding {
		// Quick tap from Off: key_down already sent on down; mark sticky timestamp.
		if st.modLastTap == nil {
			st.modLastTap = map[string]time.Time{}
		}
		st.modLastTap[id] = now
		return
	}
	// Quick tap while already sticky or locked: delegate to 3-state transition.
	a.remoteDesktopTapModifier(id, keyName, now)
}

// remoteDesktopConsumeStickyModifiers releases one-shot sticky modifiers after
// a key or click while preserving double-tap locked modifiers.
func (a *app) remoteDesktopConsumeStickyModifiers() {
	st := a.remoteDesktopState()
	if len(st.modifiers) == 0 {
		return
	}
	var ups []kongd.HostCapInputEvent
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if st.modifiers[name] && !st.modLocked[name] {
			delete(st.modifiers, name)
			delete(st.modLastTap, name)
			ups = append(ups, kongd.HostCapInputEvent{
				Kind: "key_up", DisplayID: st.target.DisplayID, Key: remoteDesktopKeyUpName(name),
			})
		}
	}
	if len(ups) > 0 {
		a.sendRemoteDesktopInput(ups)
	}
}

func (a *app) remoteDesktopShowToast(text string) {
	if text == "" {
		return
	}
	st := a.remoteDesktopState()
	st.toastText = text
	st.toastUntil = time.Now().Add(1800 * time.Millisecond)
	gen := st.gen
	until := st.toastUntil
	a.invalidateAllWindows()
	go func() {
		time.Sleep(1850 * time.Millisecond)
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.toastUntil.Equal(until) {
				cur.toastText = ""
				cur.toastUntil = time.Time{}
			}
		})
	}()
}

func (a *app) remoteDesktopSyncClipboardToHost() {
	st := a.remoteDesktopState()
	if st.stream == nil || st.leaseID == "" {
		return
	}
	stream := st.stream
	leaseID := st.leaseID
	text := ""
	if st.readClipboard != nil {
		text = st.readClipboard()
	}
	if text != "" {
		st.lastClipboard = text
		a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardSent())
		go func() { _ = stream.SetClipboard(leaseID, text) }()
		return
	}
	// Rich image clipboard fallback when pasteboard holds an image instead of text.
	if st.svc != nil {
		if png, err := st.svc.ReadClipboardImage(); err == nil && len(png) > 0 {
			a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardImageSent())
			go func() { _ = stream.SetClipboardImage(leaseID, png) }()
		}
	}
}

func (a *app) remoteDesktopToggleAudio() {
	st := a.remoteDesktopState()
	st.audioEnabled = !st.audioEnabled
	if st.svc != nil {
		_ = st.svc.SetAudioEnabled(st.audioEnabled && st.phase == remoteDesktopStreaming)
	}
	// If audio is enabled now but the active stream didn't enable host audio capture,
	// restart the capture so ScreenCaptureKit starts streaming AAC audio.
	if st.audioEnabled && !st.audioCaptured && st.phase == remoteDesktopStreaming && st.target.Kind == "display" && st.client != nil {
		a.startRemoteDesktopTarget(st.target, false)
		return
	}
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopToggleHDR() {
	st := a.remoteDesktopState()
	st.hdrEnabled = !st.hdrEnabled
	if st.hdrEnabled {
		st.chroma444Enabled = false
	}
	if st.targetValid() && st.client != nil && st.target.Kind == "display" {
		a.startRemoteDesktopTarget(st.target, false)
		return
	}
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopToggleChroma444() {
	st := a.remoteDesktopState()
	st.chroma444Enabled = !st.chroma444Enabled
	if st.chroma444Enabled {
		st.hdrEnabled = false
	}
	if st.targetValid() && st.client != nil && st.target.Kind == "display" {
		a.startRemoteDesktopTarget(st.target, false)
		return
	}
	a.invalidateAllWindows()
}

func remoteDesktopEffectiveCursorScale(scale float64) float64 {
	if scale <= 0 {
		return 1.0
	}
	if scale < 0.75 {
		return 0.75
	}
	if scale > 2.5 {
		return 2.5
	}
	return scale
}

func (a *app) remoteDesktopSetCursorScale(scale float64) {
	st := a.remoteDesktopState()
	st.cursorScale = remoteDesktopEffectiveCursorScale(scale)
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopStartPiP() {
	st := a.remoteDesktopState()
	if st.svc == nil || st.phase != remoteDesktopStreaming {
		return
	}
	st.pipArmed = true
	_ = st.svc.SetPiPEnabled(true)
	_ = st.svc.StartPiP()
	a.invalidateAllWindows()
}

// remoteDesktopVirtualDisplayLogicalSize computes an aspect-matched logical
// resolution for Kong's virtual display (modeled after Apple Screen Sharing /
// open-screen-sharing: >=800pt long side, >=525pt short side, HiDPI 2x capped
// cleanly within 2560px so text stays crisp on phones, tablets, and desktops).
func remoteDesktopVirtualDisplayLogicalSize(viewW, viewH float64) (int, int) {
	if viewW <= 0 || viewH <= 0 {
		return 1280, 800
	}
	longSide := viewW
	shortSide := viewH
	if shortSide > longSide {
		longSide, shortSide = shortSide, longSide
	}
	grow := 1.0
	if longSide < 800 {
		if g := 800.0 / longSide; g > grow {
			grow = g
		}
	}
	if shortSide < 525 {
		if g := 525.0 / shortSide; g > grow {
			grow = g
		}
	}
	w := viewW * grow
	h := viewH * grow
	maxLogical := 1280.0
	if w > maxLogical || h > maxLogical {
		shrink := maxLogical / max(w, h)
		w *= shrink
		h *= shrink
	}
	iw := int(w) &^ 1
	ih := int(h) &^ 1
	if iw < 480 {
		iw = 480
	}
	if ih < 480 {
		ih = 480
	}
	return iw, ih
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (a *app) remoteDesktopToggleVirtualDisplay() {
	st := a.remoteDesktopState()
	if st.client == nil || st.busy {
		return
	}
	gen := st.gen
	client := st.client
	if st.virtualDisplayOn || st.virtualDisplayID != 0 {
		oldID := st.virtualDisplayID
		st.virtualDisplayOn = false
		st.virtualDisplayID = 0
		st.virtualDisplayW = 0
		st.virtualDisplayH = 0
		var fallback kongd.HostCapTarget
		filtered := make([]kongd.HostCapDisplay, 0, len(st.displays))
		for _, d := range st.displays {
			if d.ID == oldID {
				continue
			}
			filtered = append(filtered, d)
			if fallback.Kind == "" || d.IsMain {
				fallback = kongd.HostCapTarget{Kind: "display", DisplayID: d.ID}
			}
		}
		st.displays = filtered
		a.remoteDesktopShowToast(a.msg().RemoteDesktopToastVirtualDisplayOff())
		if fallback.Kind != "" {
			a.startRemoteDesktopTarget(fallback, false)
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			_, _ = client.Call(ctx, "hostcap.display.virtual.destroy", map[string]any{}, nil)
		}()
		return
	}
	w, h := remoteDesktopVirtualDisplayLogicalSize(float64(st.lastCanvasW), float64(st.lastCanvasH))
	st.busy = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out struct {
			Display kongd.HostCapDisplay `json:"display"`
		}
		if _, err := client.Call(ctx, "hostcap.display.virtual.ensure", map[string]any{
			"width": w, "height": h, "hidpi": true,
		}, &out); err != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.busy = false
				cur.errText = err.Error()
			})
			return
		}
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			cur.busy = false
			cur.virtualDisplayOn = true
			cur.virtualDisplayID = out.Display.ID
			cur.virtualDisplayW = w
			cur.virtualDisplayH = h
			replaced := false
			for i := range cur.displays {
				if cur.displays[i].ID == out.Display.ID {
					cur.displays[i] = out.Display
					replaced = true
					break
				}
			}
			if !replaced {
				cur.displays = append(cur.displays, out.Display)
			}
			a.remoteDesktopShowToast(a.msg().RemoteDesktopToastVirtualDisplayOn())
			a.startRemoteDesktopTarget(kongd.HostCapTarget{Kind: "display", DisplayID: out.Display.ID}, false)
		})
	}()
}

func (a *app) remoteDesktopResizeVirtualDisplay(gen, resizeGen uint64, w, h int) {
	var client *kongd.Client
	var active bool
	a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if cur.virtualDisplayOn && cur.virtualDisplayID != 0 && cur.virtualResizeGen == resizeGen && cur.client != nil && !cur.busy {
			client = cur.client
			active = true
		}
	})
	if !active || client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var out struct {
		Display kongd.HostCapDisplay `json:"display"`
	}
	if _, err := client.Call(ctx, "hostcap.display.virtual.ensure", map[string]any{
		"width": w, "height": h, "hidpi": true,
	}, &out); err != nil {
		return
	}
	a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if !cur.virtualDisplayOn || cur.virtualResizeGen != resizeGen {
			return
		}
		cur.virtualDisplayID = out.Display.ID
		cur.virtualDisplayW = w
		cur.virtualDisplayH = h
		for i := range cur.displays {
			if cur.displays[i].ID == out.Display.ID {
				cur.displays[i] = out.Display
			}
		}
		a.startRemoteDesktopTarget(kongd.HostCapTarget{Kind: "display", DisplayID: out.Display.ID}, false)
	})
}

func (a *app) remoteDesktopFetchDisplayModes(gen uint64, client *kongd.Client, displayID uint32) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var out struct {
		Modes []kongd.HostCapDisplayMode `json:"modes"`
	}
	if _, err := client.Call(ctx, "hostcap.display.modes", map[string]any{"display_id": displayID}, &out); err != nil {
		return
	}
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		if st.target.Kind == "display" && st.target.DisplayID == displayID {
			st.displayModes = out.Modes
			st.displayModesID = displayID
		}
	})
}

func (a *app) remoteDesktopSetDisplayMode(displayID uint32, w, h int, hidpi bool) {
	st := a.remoteDesktopState()
	if st.client == nil || displayID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, "hostcap.display.set_mode", map[string]any{
			"display_id": displayID, "width": w, "height": h, "hidpi": hidpi,
		}, nil); err == nil {
			a.remoteDesktopFetchDisplayModes(gen, client, displayID)
		}
	}()
}

func (a *app) remoteDesktopRestoreDisplayModes() {
	st := a.remoteDesktopState()
	if st.client == nil {
		return
	}
	client := st.client
	gen := st.gen
	displayID := st.target.DisplayID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := client.Call(ctx, "hostcap.display.restore_modes", map[string]any{}, nil); err == nil && displayID != 0 {
			a.remoteDesktopFetchDisplayModes(gen, client, displayID)
		}
	}()
}

func (a *app) remoteDesktopUploadDroppedFiles(paths []string) {
	st := a.remoteDesktopState()
	if st.client == nil || st.sessionID == "" || st.leaseID == "" || len(paths) == 0 {
		return
	}
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	gen := st.gen
	go func() {
		sent := 0
		for _, p := range paths {
			info, err := os.Stat(p)
			if err != nil || info.IsDir() || info.Size() > 100<<20 {
				continue
			}
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			upPath, uErr := client.UploadAttachmentBytes(ctx, filepath.Base(p), "application/octet-stream", data)
			if uErr == nil && upPath != "" {
				if _, sErr := client.Call(ctx, "hostcap.file.save_desktop", map[string]any{
					"session_id":  sessionID,
					"lease_id":    leaseID,
					"upload_path": upPath,
					"filename":    filepath.Base(p),
				}, nil); sErr == nil {
					sent++
				}
			}
			cancel()
		}
		a.remoteDesktopApply(gen, func(_ *remoteDesktopState) {
			if sent > 0 {
				a.remoteDesktopShowToast(fmt.Sprintf(a.msg().RemoteDesktopDropSent(), sent))
			} else {
				a.remoteDesktopShowToast(a.msg().RemoteDesktopDropFailed())
			}
		})
	}()
}

func (a *app) remoteDesktopPullClipboardFromHost() {
	st := a.remoteDesktopState()
	if st.stream == nil {
		return
	}
	stream := st.stream
	go func() { _ = stream.RequestClipboard() }()
}

func (a *app) remoteDesktopSendRightClickAtCursor() {
	st := a.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" {
		return
	}
	st.lastClickAt = time.Now()
	mods := remoteDesktopEventModifiers(st, 0)
	a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{
		{Kind: "mouse_down", DisplayID: st.target.DisplayID, X: st.cursorNX, Y: st.cursorNY, Button: "right", Clicks: 1, Modifiers: mods},
		{Kind: "mouse_up", DisplayID: st.target.DisplayID, X: st.cursorNX, Y: st.cursorNY, Button: "right", Clicks: 1, Modifiers: mods},
	})
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopSendKeyTap(key string, extraMods ...string) {
	st := a.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" || key == "" {
		return
	}
	mods := remoteDesktopEventModifiers(st, 0)
	seen := make(map[string]bool, len(mods)+len(extraMods))
	for _, m := range mods {
		seen[m] = true
	}
	for _, m := range extraMods {
		if !seen[m] {
			mods = append(mods, m)
			seen[m] = true
		}
	}
	if key == "v" && seen["cmd"] && !st.clipboardSyncDisabled {
		a.remoteDesktopSyncClipboardToHost()
	}
	a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{
		{Kind: "key_down", DisplayID: st.target.DisplayID, Key: key, Modifiers: mods},
		{Kind: "key_up", DisplayID: st.target.DisplayID, Key: key, Modifiers: mods},
	})
	a.remoteDesktopConsumeStickyModifiers()
	if (key == "c" || key == "x") && seen["cmd"] && !st.clipboardSyncDisabled {
		go func() {
			time.Sleep(150 * time.Millisecond)
			a.remoteDesktopPullClipboardFromHost()
		}()
	}
}

func (a *app) remoteDesktopDispatchVirtualText(text string) {
	st := a.remoteDesktopState()
	if st.leaseID == "" || st.target.Kind != "display" || text == "" {
		return
	}
	hasSticky := st.modifiers["cmd"] || st.modifiers["ctrl"] || st.modifiers["alt"]
	if hasSticky && utf8.RuneCountInString(text) == 1 {
		r, _ := utf8.DecodeRuneInString(text)
		lower := strings.ToLower(string(r))
		if len(lower) == 1 && ((lower[0] >= 'a' && lower[0] <= 'z') || (lower[0] >= '0' && lower[0] <= '9') || strings.ContainsRune("-=[]\\;',./` ", r)) {
			key := lower
			if key == " " {
				key = "space"
			}
			a.remoteDesktopSendKeyTap(key)
			a.invalidateAllWindows()
			return
		}
	}
	a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
		Kind:      "text",
		DisplayID: st.target.DisplayID,
		Text:      text,
	}})
	a.remoteDesktopConsumeStickyModifiers()
}

func (a *app) remoteDesktopStepZoom(delta float64) {
	st := a.remoteDesktopState()
	if st.svc != nil && st.codec.IsVideo() {
		factor := 1.25
		if delta < 0 {
			factor = 0.8
		}
		_ = st.svc.StepZoom(factor)
		a.invalidateAllWindows()
		return
	}
	z := st.zoom
	if z < 1 {
		z = 1
	}
	a.remoteDesktopSetViewport(z+delta, st.panX, st.panY)
	a.invalidateAllWindows()
}

func (a *app) remoteDesktopSetQuality(q string) {
	st := a.remoteDesktopState()
	if q == "" || st.quality == q {
		return
	}
	st.quality = q
	st.preferJPEG = false
	if st.targetValid() && st.client != nil {
		a.startRemoteDesktopTarget(st.target, false)
	} else {
		a.invalidateAllWindows()
	}
}

func remoteDesktopModifierList(mods ui.Modifiers) []string {
	out := make([]string, 0, 4)
	if mods&ui.Super != 0 {
		out = append(out, "cmd")
	}
	if mods&ui.Ctrl != 0 {
		out = append(out, "ctrl")
	}
	if mods&ui.Alt != 0 {
		out = append(out, "alt")
	}
	if mods&ui.Shift != 0 {
		out = append(out, "shift")
	}
	return out
}

func remoteDesktopEventModifiers(st *remoteDesktopState, mods ui.Modifiers) []string {
	out := remoteDesktopModifierList(mods)
	seen := make(map[string]bool, len(out)+len(st.modifiers))
	for _, name := range out {
		seen[name] = true
	}
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if st.modifiers[name] && !seen[name] {
			out = append(out, name)
			seen[name] = true
		}
	}
	return out
}

var remoteDesktopKeyNames = map[ui.Key]string{
	ui.KeyEnter:        "return",
	ui.KeyEscape:       "escape",
	ui.KeyBackspace:    "backspace",
	ui.KeyTab:          "tab",
	ui.KeySpace:        "space",
	ui.KeyDelete:       "delete",
	ui.KeyHome:         "home",
	ui.KeyEnd:          "end",
	ui.KeyPageUp:       "pageup",
	ui.KeyPageDown:     "pagedown",
	ui.KeyLeft:         "arrowleft",
	ui.KeyRight:        "arrowright",
	ui.KeyUp:           "arrowup",
	ui.KeyDown:         "arrowdown",
	ui.KeyF1:           "f1",
	ui.KeyF2:           "f2",
	ui.KeyF3:           "f3",
	ui.KeyF4:           "f4",
	ui.KeyF5:           "f5",
	ui.KeyF6:           "f6",
	ui.KeyF7:           "f7",
	ui.KeyF8:           "f8",
	ui.KeyF9:           "f9",
	ui.KeyF10:          "f10",
	ui.KeyF11:          "f11",
	ui.KeyF12:          "f12",
	ui.KeyMinus:        "-",
	ui.KeyEqual:        "=",
	ui.KeyBracketLeft:  "[",
	ui.KeyBracketRight: "]",
	ui.KeyBackslash:    "\\",
	ui.KeySemicolon:    ";",
	ui.KeyQuote:        "'",
	ui.KeyComma:        ",",
	ui.KeyPeriod:       ".",
	ui.KeySlash:        "/",
	ui.KeyBackquote:    "`",
}

func remoteDesktopKeyName(key ui.Key) string {
	if name, ok := remoteDesktopKeyNames[key]; ok {
		return name
	}
	if key >= ui.KeyA && key <= ui.KeyZ {
		return string(rune('a' + (key - ui.KeyA)))
	}
	if key >= ui.Key0 && key <= ui.Key9 {
		return string(rune('0' + (key - ui.Key0)))
	}
	return ""
}

// ---------------------------------------------------------------------------
// Palette & Chrome Helpers (Obsidian Dark Cinema Surface)
// ---------------------------------------------------------------------------

type rdChromePalette struct {
	stageBg      ui.Color
	barBg        ui.Color
	pillBg       ui.Color
	pillHover    ui.Color
	pillBorder   ui.Color
	popBg        ui.Color
	popBorder    ui.Color
	fgPrimary    ui.Color
	fgMuted      ui.Color
	fgFaint      ui.Color
	emerald      ui.Color
	emeraldBg    ui.Color
	emeraldRim   ui.Color
	amber        ui.Color
	info         ui.Color
	accent       ui.Color
	danger       ui.Color
	dangerBg     ui.Color
	dangerBorder ui.Color
}

func remoteDesktopChrome(p uiPalette) rdChromePalette {
	return rdChromePalette{
		stageBg:      ui.Hex("#07080C"),
		barBg:        ui.Hex("#11131B"),
		pillBg:       ui.RGBA(255, 255, 255, 0.07),
		pillHover:    ui.RGBA(255, 255, 255, 0.13),
		pillBorder:   ui.RGBA(255, 255, 255, 0.11),
		popBg:        ui.Hex("#171A24"),
		popBorder:    ui.RGBA(255, 255, 255, 0.14),
		fgPrimary:    ui.Hex("#F3F5FA"),
		fgMuted:      ui.RGBA(243, 245, 250, 0.66),
		fgFaint:      ui.RGBA(243, 245, 250, 0.42),
		emerald:      ui.Hex("#34D399"),
		emeraldBg:    ui.RGBA(52, 211, 153, 0.14),
		emeraldRim:   ui.RGBA(52, 211, 153, 0.36),
		amber:        ui.Hex("#FBBF24"),
		info:         ui.Hex("#60A5FA"),
		accent:       p.Accent,
		danger:       ui.Hex("#F87171"),
		dangerBg:     ui.RGBA(248, 113, 113, 0.14),
		dangerBorder: ui.RGBA(248, 113, 113, 0.36),
	}
}

func (a *app) remoteDesktopUseMobileStage(c *ui.Context) bool {
	if !a.isDesktopPlatform() {
		return true
	}
	vp := a.viewport
	if vp.WindowW == 0 || vp.WindowH == 0 {
		vp = a.updateViewportProfile(c)
	}
	return vp.IsCompactOrShort()
}

func remoteDesktopWindowLabel(w kongd.HostCapWindow, fallback string) string {
	appName := strings.TrimSpace(w.AppName)
	title := strings.TrimSpace(w.Title)
	switch {
	case appName != "" && title != "" && appName != title:
		return appName + " · " + title
	case appName != "":
		return appName
	case title != "":
		return title
	default:
		return fallback
	}
}

func (a *app) remoteDesktopActiveTargetLabel(tx locales.Messages) string {
	st := a.remoteDesktopState()
	switch st.target.Kind {
	case "display":
		for _, d := range st.displays {
			if d.ID == st.target.DisplayID {
				if d.Name != "" {
					return d.Name
				}
				return tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(d.ID), 10))
			}
		}
		if st.target.DisplayID != 0 {
			return tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(st.target.DisplayID), 10))
		}
	case "window":
		for _, w := range st.windows {
			if w.ID == st.target.WindowID {
				return remoteDesktopWindowLabel(w, tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(w.ID), 10)))
			}
		}
	}
	return tx.RemoteDesktopSwitchTarget()
}

func (a *app) remoteDesktopTelemetrySummary(tx locales.Messages) string {
	st := a.remoteDesktopState()
	var parts []string
	if st.codec != "" {
		parts = append(parts, strings.ToUpper(string(st.codec)))
	}
	if st.frameW > 0 && st.frameH > 0 {
		parts = append(parts, fmt.Sprintf("%d×%d", st.frameW, st.frameH))
	}
	fps := st.measuredFPS
	if fps <= 0 {
		fps = st.streamFPS
	}
	if fps > 0 {
		parts = append(parts, fmt.Sprintf("%dfps", fps))
	}
	return strings.Join(parts, " · ")
}

func (a *app) remoteDesktopRouteSummary(tx locales.Messages) string {
	st := a.remoteDesktopState()
	if st.transportName == "iroh_rtp" {
		if conn, ok := a.remoteConnSnapshot(st.recordID); ok && strings.Contains(strings.ToLower(conn.activeEndpoint), "p2p://") {
			return tx.RemoteDesktopRouteDirect()
		}
		return tx.RemoteDesktopRouteRelay()
	}
	return tx.RemoteDesktopRouteWS()
}

func (a *app) remoteDesktopRetryConnect() {
	st := a.remoteDesktopState()
	rec := a.remoteHostRecord(st.recordID)
	st.phase = remoteDesktopConnecting
	st.detail = ""
	st.closeMenus()
	gen := st.gen
	a.invalidateAllWindows()
	go a.remoteDesktopConnectAsync(gen, a.desktopEndpointFor(rec), rec, a.server.cfg.StateDir)
}

// ---------------------------------------------------------------------------
// Host Picker Dialog (for Local Sessions with Multiple Paired Macs)
// ---------------------------------------------------------------------------

func (a *app) remoteDesktopHostPickerDialog(c *ui.Context, p uiPalette) {
	st := a.remoteDesktopState()
	if !st.pickerOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := settingsSurfacesFor(t)
	hosts := a.enabledRemoteHosts()

	ui.DialogBase(c.Key("remote-desktop-picker"), &st.pickerOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(10).Clip()
		closePicker := func() {
			st.pickerOpen = false
			a.invalidateAllWindows()
		}
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 13, 14, 16, 14)
		if a.bindAdaptiveSheetGesture(c, "remote-desktop-picker", sheet, &st.pickerOpen, closePicker, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closePicker)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				wsRemoteDesktopIcon.standardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.RemoteDesktopPickHostTitle()).Grow(1).MinWidth(0).FontSize(14).FontWeight(600).TextColor(p.Text).SingleLine()
				settingsButton(c, "rd-picker-close", p, tx.RemoteDesktopClose()).OnClick(closePicker)
			})
			rowH := a.touchControlSize(c, 42)
			ui.Scroll(c.Key("rd-picker-scroll")).FillWidth().MaxHeight(max(160, bodyMaxH)).Children(func() {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					for _, rec := range hosts {
						hostRec := rec
						conn, _ := a.remoteConnSnapshot(hostRec.ID)
						label := displayHostLabel(hostRec.Label)
						if label == "" {
							label = hostRec.ID
						}
						sub := ""
						if conn.activeEndpoint != "" {
							sub = conn.activeEndpoint
						} else if len(hostRec.Endpoints) > 0 {
							sub = hostRec.Endpoints[0]
						}
						btn := ui.ButtonBase(c.Key("rd-pick-host-"+hostRec.ID)).
							FillWidth().MinHeight(rowH).Padding(8, 12).Radius(10).
							Background(trackColor).Border(0.5, p.Border).
							AlignItems(ui.Center).Label(label)
						if btn.Pressed() {
							btn.Background(p.Pressed)
						} else if btn.Hovered() {
							btn.Background(p.Hover)
						}
						btn.Children(func() {
							ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
								dotColor := p.Muted
								if conn.connected {
									dotColor = p.Success
								} else if conn.connecting {
									dotColor = p.Accent
								}
								ui.Box(c).Size(8, 8).Radius(4).Background(dotColor).Shrink(0)
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
									if sub != "" {
										ui.Text(c, sub).FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")
									}
								})
								wsChevronRightIcon.standardView(c, p.Muted).Shrink(0)
							})
						})
						btn.OnClick(func() {
							playTouchHapticLight(c)
							st.pickerOpen = false
							a.openRemoteDesktopHostInWindow(hostRec, false)
						})
					}
				})
			})
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				settingsButton(c, "rd-picker-manage", p, tx.RemoteDesktopManageDevices()).MinHeight(a.touchControlSize(c, 30)).OnClick(func() {
					st.pickerOpen = false
					a.openSettingsCategory("devices")
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Dedicated Native Desktop Window View + Adaptive Dialog Entry
// ---------------------------------------------------------------------------

// remoteDesktopWindowView renders the dedicated macOS Remote Desktop window
// (Apple Screen Sharing / Parsec style: 40pt dark toolbar + edge-to-edge video).
func (a *app) remoteDesktopWindowView(c *ui.Context) {
	st := a.remoteDesktopState()
	if !st.open {
		return
	}
	p := a.themePalette(c.Theme().Dark, uiColors(c.Theme().Dark))
	tx := a.tx(c)
	services := c.Services()
	st.readClipboard = services.ReadClipboard
	st.writeClipboard = services.WriteClipboard
	a.remoteDesktopDesktopStage(c, p, tx, true, func() { a.closeRemoteDesktop(true) })
}

// remoteDesktopDialog renders the remote desktop viewer inside the current
// window when no dedicated OS window is used (iOS/mobile, or headless tests).
func (a *app) remoteDesktopDialog(c *ui.Context, p uiPalette) {
	st := a.remoteDesktopState()
	if !st.open {
		if st.needsCleanup() {
			a.closeRemoteDesktopWith(true, false)
		}
		return
	}
	tx := a.tx(c)
	services := c.Services()
	st.readClipboard = services.ReadClipboard
	st.writeClipboard = services.WriteClipboard
	closePanel := func() { a.closeRemoteDesktop(true) }

	if a.remoteDesktopUseMobileStage(c) {
		a.remoteDesktopMobileStage(c, p, tx, closePanel)
		return
	}

	ui.DialogBase(c.Key("remote-desktop"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.Hex("#07080C")).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
		panel.Column().Fill().Background(ui.Hex("#07080C")).Padding(0).Gap(0).Clip()
		panel.Children(func() {
			a.remoteDesktopDesktopStage(c, p, tx, false, closePanel)
		})
	})
}

// ---------------------------------------------------------------------------
// 10/10 Desktop Stage: 40pt Obsidian Titlebar + Edge-to-Edge Video Canvas
// ---------------------------------------------------------------------------

func (a *app) remoteDesktopDesktopStage(c *ui.Context, p uiPalette, tx locales.Messages, nativeWindow bool, closePanel func()) {
	st := a.remoteDesktopState()
	ch := remoteDesktopChrome(p)
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != ""
	a.syncRemoteDesktopNativeInteraction()

	// Never hijack Escape while actively controlling the remote Mac.
	if !controlling {
		c.OnShortcut(0, ui.KeyEscape, func() {
			if st.infoMenuOpen || st.targetMenuOpen || st.clipMenuOpen || st.cmdMenuOpen {
				st.closeMenus()
				a.invalidateAllWindows()
				return
			}
			closePanel()
		})
	}

	leftInset := float32(12)
	if nativeWindow && !a.isRemoteDesktopFullScreen() {
		leftInset = 78 // Clear macOS traffic lights cleanly.
	}

	ui.Column(c.Key("rd-desktop-root")).Fill().Background(ch.stageBg).Gap(0).Children(func() {
		// 1. Single unified 40pt dark chrome bar ABOVE the video so y=0 of the
		// remote Mac's Menu Bar is 100% reachable and never occluded.
		var infoAnchor, targetAnchor, clipAnchor, cmdAnchor ui.Element
		var hasInfoAnchor, hasTargetAnchor, hasClipAnchor, hasCmdAnchor bool
		hdr := ui.Row(c.Key("rd-desktop-bar")).FillWidth().Height(40).Shrink(0).
			Padding(0, 12, 0, leftInset).Gap(7).AlignItems(ui.Center).
			Background(ch.barBg).BorderWidth(0, 0, 0.5, 0).BorderColor(ch.pillBorder)
		hdr.Children(func() {
			// Host & live telemetry pill (opens Connection & Quality popover).
			dotColor := ch.fgFaint
			switch {
			case controlling:
				dotColor = ch.emerald
			case st.phase == remoteDesktopStreaming:
				dotColor = ch.info
			case st.phase == remoteDesktopConnecting:
				dotColor = ch.amber
			case st.phase == remoteDesktopError || st.phase == remoteDesktopPermissionNeeded || st.phase == remoteDesktopRemoteDisabled:
				dotColor = ch.danger
			}
			hostTitle := st.label
			if hostTitle == "" {
				hostTitle = tx.RemoteDesktopTitle()
			}
			infoAnchor = ui.ButtonBase(c.Key("rd-info-btn")).
				Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
				Background(ch.pillBg).Border(0.5, ch.pillBorder).
				Label(tx.RemoteDesktopConnectionInfo()).Tooltip(tx.RemoteDesktopConnectionInfo()).
				AccessSelected(st.infoMenuOpen)
			hasInfoAnchor = true
			if st.infoMenuOpen || infoAnchor.Hovered() {
				infoAnchor.Background(ch.pillHover)
			}
			infoAnchor.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(dotColor).Shrink(0)
					ui.Text(c, hostTitle).FontSize(12.5).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().MaxWidth(180).Ellipsis("…")
					if st.phase == remoteDesktopStreaming {
						fps := st.measuredFPS
						if fps <= 0 {
							fps = st.streamFPS
						}
						shortMeta := ""
						if st.codec != "" && fps > 0 {
							shortMeta = fmt.Sprintf("%s %dfps", strings.ToUpper(string(st.codec)), fps)
						} else if fps > 0 {
							shortMeta = fmt.Sprintf("%dfps", fps)
						}
						if shortMeta != "" {
							ui.Text(c, "· "+shortMeta).FontSize(11).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
						}
					} else if st.phase == remoteDesktopConnecting {
						ui.Text(c, "· "+tx.RemoteDesktopConnecting()).FontSize(11).TextColor(ch.amber).SingleLine().MaxWidth(150).Ellipsis("…")
					}
					wsChevronDownIcon.standardView(c, ch.fgMuted).Shrink(0)
				})
			})
			infoAnchor.OnClick(func() {
				next := !st.infoMenuOpen
				st.closeMenus()
				st.infoMenuOpen = next
				a.invalidateAllWindows()
			})

			// Single compact Display/Window dropdown pill (never dumps 20 wrapped buttons).
			if (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) && (len(st.displays) > 0 || len(st.windows) > 0) {
				targetLbl := a.remoteDesktopActiveTargetLabel(tx)
				targetAnchor = ui.ButtonBase(c.Key("rd-target-btn")).
					Height(26).MaxWidth(210).Padding(0, 9).Radius(13).Center().Shrink(0).
					Background(ch.pillBg).Border(0.5, ch.pillBorder).
					Label(tx.RemoteDesktopSwitchTarget()).Tooltip(tx.RemoteDesktopSwitchTarget()).
					AccessSelected(st.targetMenuOpen)
				hasTargetAnchor = true
				if st.targetMenuOpen || targetAnchor.Hovered() {
					targetAnchor.Background(ch.pillHover)
				}
				targetAnchor.Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						rdTargetIcon.standardView(c, ch.fgMuted).Shrink(0)
						ui.Text(c, targetLbl).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
						wsChevronDownIcon.standardView(c, ch.fgMuted).Shrink(0)
					})
				})
				targetAnchor.OnClick(func() {
					next := !st.targetMenuOpen
					st.closeMenus()
					st.targetMenuOpen = next
					a.invalidateAllWindows()
				})
			}

			// Draggable middle spacer.
			spacer := ui.Box(c).Grow(1).FillHeight().MinWidth(12)
			if nativeWindow {
				spacer.DragWindow()
			}

			// Right-side clean native Screen Sharing action cluster.
			if st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady {
				// 1. Control / View-only status toggle pill.
				if st.target.Kind == "window" {
					ui.Box(c).Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							rdEyeIcon.standardView(c, ch.fgMuted)
							ui.Text(c, tx.RemoteDesktopViewOnly()).FontSize(11.5).FontWeight(500).TextColor(ch.fgMuted).SingleLine()
						})
					})
				} else if st.leaseID != "" {
					relBtn := ui.ButtonBase(c.Key("remote-desktop-release")).
						Height(26).Padding(0, 10).Radius(13).Center().Shrink(0).
						Background(ch.emeraldBg).Border(0.5, ch.emeraldRim).
						Label(tx.RemoteDesktopRelease()).Tooltip(tx.RemoteDesktopRelease())
					if relBtn.Hovered() {
						relBtn.Background(ch.dangerBg).Border(0.5, ch.dangerBorder)
					}
					relBtn.Children(func() {
						fg := ch.emerald
						lbl := tx.RemoteDesktopControlling()
						if relBtn.Hovered() {
							fg = ch.danger
							lbl = tx.RemoteDesktopRelease()
						}
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(6, 6).Radius(3).Background(fg).Shrink(0)
							ui.Text(c, lbl).FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
						})
					})
					relBtn.OnClick(func() { a.remoteDesktopReleaseControl() })
				} else {
					acqBtn := ui.ButtonBase(c.Key("remote-desktop-acquire")).
						Height(26).Padding(0, 11).Radius(13).Center().Shrink(0).
						Background(ch.accent).Label(tx.RemoteDesktopAcquire()).Tooltip(tx.RemoteDesktopAcquire()).
						Disabled(st.busy || st.sessionID == "")
					acqBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopAcquire()).FontSize(11.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					acqBtn.OnClick(func() { a.remoteDesktopAcquireControl() })
				}

				// 2. Scale button (Fit <-> Actual Size 1:1 + fine zoom pill when zoomed).
				if !a.isRDToolbarItemHidden("scale") {
					if st.zoom > 1.01 {
						pct := strconv.Itoa(int(st.zoom*100 + 0.5))
						ui.Row(c).Height(26).Radius(13).Background(ch.pillBg).Border(0.5, ch.pillBorder).
							AlignItems(ui.Center).Shrink(0).Clip().Children(func() {
							zOut := ui.ButtonBase(c.Key("rd-zoom-out")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomOut()).Tooltip(tx.RemoteDesktopZoomOut())
							if zOut.Hovered() {
								zOut.Background(ch.pillHover)
							}
							zOut.Children(func() { rdZoomOutIcon.standardView(c, ch.fgPrimary) })
							zOut.OnClick(func() { a.remoteDesktopStepZoom(-0.25) })

							zReset := ui.ButtonBase(c.Key("remote-desktop-reset-zoom")).Height(26).Padding(0, 7).Center().
								Label(tx.RemoteDesktopResetZoom(pct)).Tooltip(tx.RemoteDesktopFitWindow())
							if zReset.Hovered() {
								zReset.Background(ch.pillHover)
							}
							zReset.Children(func() {
								ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
									rdScaleFitIcon.standardView(c, ch.fgMuted)
									ui.Text(c, pct+"%").FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
								})
							})
							zReset.OnClick(func() { a.remoteDesktopToggleScale() })

							zIn := ui.ButtonBase(c.Key("rd-zoom-in")).Size(24, 26).Center().Label(tx.RemoteDesktopZoomIn()).Tooltip(tx.RemoteDesktopZoomIn()).Disabled(st.zoom >= 3.99)
							if zIn.Hovered() {
								zIn.Background(ch.pillHover)
							}
							zIn.Children(func() { rdZoomInIcon.standardView(c, ch.fgPrimary) })
							zIn.OnClick(func() { a.remoteDesktopStepZoom(0.25) })
						})
					} else {
						a.rdChromeIconBtn(c, "rd-scale-btn", ch, rdScaleActualIcon, tx.RemoteDesktopActualSize(), false, false, func() {
							a.remoteDesktopToggleScale()
						})
					}
				}

				// 2b. Zoom Mode toggle (open-screen-sharing: drag to pan, double-click Fit<->2x, wheel to zoom).
				if !a.isRDToolbarItemHidden("zoom_mode") {
					a.rdChromeIconBtn(c, "rd-zoom-mode-btn", ch, rdZoomInIcon, tx.RemoteDesktopZoomMode(), st.zoomMode, false, func() {
						st.zoomMode = !st.zoomMode
						a.syncRemoteDesktopNativeInteraction()
						a.invalidateAllWindows()
					})
				}

				// 2c. Pointer Lock toggle (macOS native CGAssociateMouseAndMouseCursorPosition + Ctrl+Option release).
				if !a.isRDToolbarItemHidden("pointer_lock") && runtime.GOOS == "darwin" && controlling && st.target.Kind == "display" {
					a.rdChromeIconBtn(c, "rd-pointer-lock-btn", ch, rdPointerLockIcon, tx.RemoteDesktopPointerLock(), st.pointerLockDesired, false, func() {
						st.pointerLockDesired = !st.pointerLockDesired
						if st.pointerLockDesired {
							st.zoomMode = false
						}
						a.syncRemoteDesktopNativeInteraction()
						a.invalidateAllWindows()
					})
				}

				// 2d. Real-time Remote System Audio toggle.
				if !a.isRDToolbarItemHidden("audio") && st.target.Kind == "display" {
					auIcon := rdAudioOffIcon
					auTip := tx.RemoteDesktopAudioOff()
					if st.audioEnabled {
						auIcon = rdAudioOnIcon
						auTip = tx.RemoteDesktopAudioOn()
					}
					a.rdChromeIconBtn(c, "rd-audio-btn", ch, auIcon, auTip, st.audioEnabled, false, func() {
						a.remoteDesktopToggleAudio()
					})
				}

				// 3. Unified Clipboard Popover button (Auto-sync toggle + Send / Receive).
				if !a.isRDToolbarItemHidden("clipboard") {
					clipAnchor = a.rdChromeIconBtn(c, "rd-clip-btn", ch, rdClipboardIcon, tx.RemoteDesktopClipboard(), st.clipMenuOpen, false, func() {
						next := !st.clipMenuOpen
						st.closeMenus()
						st.clipMenuOpen = next
						a.invalidateAllWindows()
					})
					hasClipAnchor = true
				}

				// 4. Mac Commands, IME & Quick Input Popover button (⌘).
				if !a.isRDToolbarItemHidden("commands") {
					cmdAnchor = a.rdChromeIconBtn(c, "rd-cmd-btn", ch, rdCommandIcon, tx.RemoteDesktopCommands(), st.cmdMenuOpen, false, func() {
						next := !st.cmdMenuOpen
						st.closeMenus()
						st.cmdMenuOpen = next
						a.invalidateAllWindows()
					})
					hasCmdAnchor = true
				}

				// 5. Toggleable Performance / Debug HUD (open-screen-sharing style).
				if !a.isRDToolbarItemHidden("debug") {
					a.rdChromeIconBtn(c, "rd-debug-hud-btn", ch, rdGaugeIcon, tx.RemoteDesktopDebugPanel(), st.showDebugHUD, false, func() {
						st.showDebugHUD = !st.showDebugHUD
						a.invalidateAllWindows()
					})
				}
			}

			// 6. Native Fullscreen button when in dedicated macOS window.
			// Do NOT render a redundant Windows-style close (×) button on a native
			// macOS window; the macOS traffic lights own Close/Minimize/Zoom.
			if nativeWindow {
				fsIcon := rdFullScreenIcon
				fsTip := tx.RemoteDesktopFullScreen()
				if a.isRemoteDesktopFullScreen() {
					fsIcon = rdExitFullIcon
					fsTip = tx.RemoteDesktopExitFullScreen()
				}
				a.rdChromeIconBtn(c, "rd-fullscreen-btn", ch, fsIcon, fsTip, false, false, func() {
					a.toggleRemoteDesktopFullScreen()
				})
			} else {
				// Close / Disconnect button only when embedded inside a dialog.
				a.rdChromeIconBtn(c, "remote-desktop-close", ch, closeIcon, tx.RemoteDesktopClose(), false, true, closePanel)
			}
		})

		// Anchored crisp dark popovers for Info/Quality, Display/Window, Clipboard, and Mac Commands.
		if hasInfoAnchor {
			a.renderDesktopInfoPopover(c, ch, tx, infoAnchor)
		}
		if hasTargetAnchor {
			a.renderDesktopTargetPopover(c, ch, tx, targetAnchor)
		}
		if hasClipAnchor {
			a.renderDesktopClipboardPopover(c, ch, tx, clipAnchor)
		}
		if hasCmdAnchor {
			a.renderDesktopCommandsPopover(c, ch, tx, cmdAnchor)
		}

		// 2. Main edge-to-edge stage (95%+ of the entire window!).
		a.renderDesktopMainStage(c, p, ch, tx, closePanel)
	})
}

func (a *app) rdChromeIconBtn(c *ui.Context, key string, ch rdChromePalette, icon iconRef, tip string, active, dangerHover bool, onClick func()) ui.Element {
	btn := ui.ButtonBase(c.Key(key)).Size(28, 28).Radius(7).Center().Shrink(0).
		Label(tip).Tooltip(tip).AccessSelected(active)
	fg := ch.fgMuted
	if active {
		btn.Background(ch.pillHover).Border(0.5, ch.pillBorder)
		fg = ch.fgPrimary
	} else if btn.Pressed() {
		btn.Background(ch.pillHover)
		fg = ch.fgPrimary
	} else if btn.Hovered() {
		if dangerHover {
			btn.Background(ch.dangerBg)
			fg = ch.danger
		} else {
			btn.Background(ch.pillBg)
			fg = ch.fgPrimary
		}
	}
	btn.Children(func() { icon.standardView(c, fg) })
	btn.OnClick(onClick)
	return btn
}

func (a *app) renderDesktopInfoPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	ui.PopoverBase(c, anchor, &st.infoMenuOpen, func(panel ui.Element) {
		panel.Margin(6, 0, 0, 0).Width(284).Padding(12).Gap(10).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(func() {
			// Header & status.
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				wsRemoteDesktopIcon.standardView(c, ch.accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, st.label).FontSize(13).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					ui.Text(c, a.remoteDesktopRouteSummary(tx)).FontSize(11).TextColor(ch.fgMuted).SingleLine()
				})
				statusLbl := tx.RemoteDesktopWatching()
				statusCol := ch.info
				if st.leaseID != "" {
					statusLbl = tx.RemoteDesktopControlling()
					statusCol = ch.emerald
				}
				ui.Text(c, statusLbl).FontSize(11).FontWeight(600).TextColor(statusCol).SingleLine()
			})

			// Structured 2-column telemetry card.
			ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(9).Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
				renderMetricRow := func(label, val string) {
					if val == "" {
						return
					}
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, label).Grow(1).FontSize(11).TextColor(ch.fgMuted).SingleLine()
						ui.Text(c, val).FontSize(11.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
					})
				}
				renderMetricRow(tx.RemoteDesktopMetricRoute(), a.remoteDesktopRouteSummary(tx))
				fps := st.measuredFPS
				if fps <= 0 {
					fps = st.streamFPS
				}
				videoVal := strings.ToUpper(string(st.codec))
				if fps > 0 {
					if videoVal != "" {
						videoVal += fmt.Sprintf(" · %d fps", fps)
					} else {
						videoVal = fmt.Sprintf("%d fps", fps)
					}
				}
				renderMetricRow(tx.RemoteDesktopMetricVideo(), videoVal)
				if st.frameW > 0 && st.frameH > 0 {
					renderMetricRow(tx.RemoteDesktopMetricResolution(), fmt.Sprintf("%d × %d", st.frameW, st.frameH))
				}
			})

			// Quality tier segmented selector.
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopQualityLabel()).FontSize(11).FontWeight(500).TextColor(ch.fgMuted)
				ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(9).Background(ch.pillBg).Children(func() {
					for _, q := range []struct{ id, label string }{
						{rdQualityHigh, tx.RemoteDesktopQualityHigh()},
						{rdQualityBalanced, tx.RemoteDesktopQualityBalanced()},
						{rdQualityLow, tx.RemoteDesktopQualityLow()},
					} {
						opt := q
						sel := st.quality == opt.id || (st.quality == "" && opt.id == rdQualityHigh)
						btn := ui.ButtonBase(c.Key("rd-qual-"+opt.id)).Grow(1).Height(26).Radius(6).Center().Label(opt.label).AccessSelected(sel)
						fg := ch.fgMuted
						if sel {
							btn.Background(ch.accent)
							fg = ui.Hex("#FFFFFF")
						} else if btn.Hovered() {
							btn.Background(ch.pillHover)
							fg = ch.fgPrimary
						}
						btn.Children(func() {
							ui.Text(c, opt.label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
						})
						btn.OnClick(func() {
							st.infoMenuOpen = false
							a.remoteDesktopSetQuality(opt.id)
						})
					}
				})
			})

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Stream toggles: Remote Audio & 10-bit HDR.
			renderPopSwitch := func(key, label string, on bool, onToggle func()) {
				row := ui.ButtonBase(c.Key(key)).FillWidth().Height(28).Padding(0, 6).Radius(7).
					AlignItems(ui.Center).Label(label).AccessSelected(on)
				if row.Hovered() {
					row.Background(ch.pillHover)
				}
				row.Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, label).Grow(1).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
						trackCol := ch.pillBg
						knobAlign := ui.Start
						if on {
							trackCol = ch.emerald
							knobAlign = ui.End
						}
						ui.Row(c).Size(28, 16).Padding(2).Radius(8).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
							ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex("#FFFFFF"))
						})
					})
				})
				row.OnClick(onToggle)
			}
			if st.target.Kind == "display" {
				renderPopSwitch("rd-info-audio", tx.RemoteDesktopAudioLabel(), st.audioEnabled, func() {
					a.remoteDesktopToggleAudio()
				})
				renderPopSwitch("rd-info-hdr", tx.RemoteDesktopHDR(), st.hdrEnabled, func() {
					st.infoMenuOpen = false
					a.remoteDesktopToggleHDR()
				})
				renderPopSwitch("rd-info-chroma444", tx.RemoteDesktopChroma444(), st.chroma444Enabled, func() {
					st.infoMenuOpen = false
					a.remoteDesktopToggleChroma444()
				})
			}

			// Collapsible Customize Toolbar section.
			custBtn := ui.ButtonBase(c.Key("rd-info-customize-toggle")).FillWidth().Height(26).Padding(0, 6).Radius(7).
				AlignItems(ui.Center).Label(tx.RemoteDesktopCustomizeToolbar())
			if custBtn.Hovered() {
				custBtn.Background(ch.pillHover)
			}
			custBtn.Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					rdSlidersIcon.standardView(c, ch.fgMuted).Shrink(0)
					ui.Text(c, tx.RemoteDesktopCustomizeToolbar()).Grow(1).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					if st.toolbarCustomOpen {
						rdChevronUpIcon.standardView(c, ch.fgMuted)
					} else {
						rdChevronDownIcon.standardView(c, ch.fgMuted)
					}
				})
			})
			custBtn.OnClick(func() {
				st.toolbarCustomOpen = !st.toolbarCustomOpen
				a.invalidateAllWindows()
			})
			if st.toolbarCustomOpen {
				ui.Column(c).FillWidth().Padding(4, 6).Gap(2).Radius(8).Background(ch.pillBg).Children(func() {
					for _, item := range []struct{ id, lbl string }{
						{"scale", tx.RemoteDesktopToolbarScale()},
						{"zoom_mode", tx.RemoteDesktopToolbarZoomMode()},
						{"pointer_lock", tx.RemoteDesktopToolbarPointerLock()},
						{"audio", tx.RemoteDesktopToolbarAudio()},
						{"clipboard", tx.RemoteDesktopToolbarClipboard()},
						{"commands", tx.RemoteDesktopToolbarCommands()},
						{"debug", tx.RemoteDesktopToolbarDebug()},
					} {
						it := item
						vis := !a.isRDToolbarItemHidden(it.id)
						renderPopSwitch("rd-tb-vis-"+it.id, it.lbl, vis, func() {
							a.toggleRDToolbarItemHidden(it.id)
							a.invalidateAllWindows()
						})
					}
				})
			}

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Quick recovery actions.
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "rd-info-keyframe", ch, tx.RemoteDesktopKeyframeRefresh(), st.stream == nil, func() {
					if st.stream != nil {
						stream := st.stream
						go func() { _ = stream.RequestKeyframe() }()
					}
					st.infoMenuOpen = false
				})
				a.rdPopActionBtn(c, "rd-info-reconnect", ch, tx.RemoteDesktopReconnect(), false, func() {
					st.infoMenuOpen = false
					a.remoteDesktopRetryConnect()
				})
			})
		})
	})
}

func (a *app) renderDesktopTargetPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	ui.PopoverBase(c, anchor, &st.targetMenuOpen, func(panel ui.Element) {
		panel.Margin(6, 0, 0, 0).Width(280).MaxHeight(380).Padding(8).Gap(6).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(func() {
			ui.Scroll(c.Key("rd-target-pop-scroll")).FillWidth().MaxHeight(350).Children(func() {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					if len(st.displays) > 0 {
						ui.Text(c, tx.RemoteDesktopDisplays()).Padding(2, 6).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
						if st.status.RemoteDesktopControl && st.status.AccessibilityReady {
							vdLabel := tx.RemoteDesktopVirtualDisplay()
							vdSub := ""
							if st.virtualDisplayOn {
								vdLabel = tx.RemoteDesktopVirtualDisplayOff()
								if st.virtualDisplayW > 0 && st.virtualDisplayH > 0 {
									vdSub = fmt.Sprintf("%d×%d", st.virtualDisplayW, st.virtualDisplayH)
								}
							}
							a.rdTargetRow(c, "rd-virtual-display-toggle", ch, vdLabel, vdSub, st.virtualDisplayOn, st.busy, func() {
								st.targetMenuOpen = false
								a.remoteDesktopToggleVirtualDisplay()
							})
						}
						for _, d := range st.displays {
							disp := d
							name := disp.Name
							if name == "" {
								name = tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(disp.ID), 10))
							}
							sub := ""
							if disp.Width > 0 && disp.Height > 0 {
								sub = fmt.Sprintf("%d×%d", disp.Width, disp.Height)
							}
							selected := st.target.Kind == "display" && st.target.DisplayID == disp.ID
							a.rdTargetRow(c, "remote-desktop-display-"+itoa(uint64(disp.ID)), ch, name, sub, selected, st.busy, func() {
								st.targetMenuOpen = false
								a.startRemoteDesktopTarget(kongd.HostCapTarget{Kind: "display", DisplayID: disp.ID}, false)
							})
						}
					}
					if st.target.Kind == "display" && len(st.displayModes) > 0 && st.leaseID != "" {
						ui.Box(c).FillWidth().Height(0.5).Margin(4, 4).Background(ch.pillBorder)
						ui.Row(c).FillWidth().Padding(2, 6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.RemoteDesktopResolution()).Grow(1).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
							rst := ui.ButtonBase(c.Key("rd-res-reset")).Padding(2, 6).Radius(5).Label(tx.RemoteDesktopResolutionReset())
							if rst.Hovered() {
								rst.Background(ch.pillHover)
							}
							rst.Children(func() {
								ui.Text(c, tx.RemoteDesktopResolutionReset()).FontSize(10).TextColor(ch.accent).SingleLine()
							})
							rst.OnClick(func() {
								st.targetMenuOpen = false
								a.remoteDesktopRestoreDisplayModes()
							})
						})
						for idx, m := range st.displayModes {
							mode := m
							lbl := fmt.Sprintf("%d × %d", mode.Width, mode.Height)
							sub := ""
							if mode.HiDPI {
								sub = "HiDPI"
							}
							if mode.RefreshRate > 0 {
								if sub != "" {
									sub += " · "
								}
								sub += fmt.Sprintf("%.0fHz", mode.RefreshRate)
							}
							a.rdTargetRow(c, fmt.Sprintf("rd-res-mode-%d", idx), ch, lbl, sub, mode.Current, st.busy, func() {
								st.targetMenuOpen = false
								a.remoteDesktopSetDisplayMode(st.target.DisplayID, mode.Width, mode.Height, mode.HiDPI)
							})
						}
					}
					if len(st.windows) > 0 {
						if len(st.displays) > 0 {
							ui.Box(c).FillWidth().Height(0.5).Margin(4, 4).Background(ch.pillBorder)
						}
						ui.Text(c, tx.RemoteDesktopWindows()+" · "+tx.RemoteDesktopViewOnly()).Padding(2, 6).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
						for _, w := range st.windows {
							win := w
							name := remoteDesktopWindowLabel(win, tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(win.ID), 10)))
							selected := st.target.Kind == "window" && st.target.WindowID == win.ID
							a.rdTargetRow(c, "remote-desktop-window-"+itoa(uint64(win.ID)), ch, name, "", selected, st.busy, func() {
								st.targetMenuOpen = false
								a.startRemoteDesktopTarget(kongd.HostCapTarget{Kind: "window", WindowID: win.ID, PID: win.PID}, false)
							})
						}
					}
					if len(st.displays) == 0 && len(st.windows) == 0 {
						ui.Text(c, tx.RemoteDesktopNoTargets()).Padding(8).FontSize(12).TextColor(ch.fgMuted)
					}
				})
			})
		})
	})
}

func (a *app) rdTargetRow(c *ui.Context, key string, ch rdChromePalette, title, subtitle string, selected, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(34).Padding(6, 8).Radius(8).
		AlignItems(ui.Center).Label(title).Disabled(disabled).AccessSelected(selected)
	if selected {
		btn.Background(ch.pillHover)
	} else if btn.Hovered() {
		btn.Background(ch.pillBg)
	}
	btn.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				if subtitle != "" {
					ui.Text(c, subtitle).FontSize(10.5).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
				}
			})
			if selected {
				ui.Box(c).Size(7, 7).Radius(3.5).Background(ch.emerald).Shrink(0)
			}
		})
	})
	btn.OnClick(onClick)
}

func (a *app) renderDesktopClipboardPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	ui.PopoverBase(c, anchor, &st.clipMenuOpen, func(panel ui.Element) {
		panel.Margin(6, 0, 0, 0).Width(240).Padding(10).Gap(8).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(func() {
			ui.Text(c, tx.RemoteDesktopClipboard()).Padding(0, 4).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)

			// Auto-sync clipboard toggle row.
			autoOn := !st.clipboardSyncDisabled
			syncRow := ui.ButtonBase(c.Key("rd-clip-auto-toggle")).FillWidth().Height(32).Padding(0, 8).Radius(8).
				AlignItems(ui.Center).Label(tx.RemoteDesktopClipboardAutoSync()).AccessSelected(autoOn)
			if syncRow.Hovered() {
				syncRow.Background(ch.pillHover)
			}
			syncRow.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.RemoteDesktopClipboardAutoSync()).Grow(1).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					trackCol := ch.pillBg
					knobAlign := ui.Start
					if autoOn {
						trackCol = ch.emerald
						knobAlign = ui.End
					}
					ui.Row(c).Size(30, 17).Padding(2).Radius(8.5).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
						ui.Box(c).Size(13, 13).Radius(6.5).Background(ui.Hex("#FFFFFF"))
					})
				})
			})
			syncRow.OnClick(func() {
				st.clipboardSyncDisabled = !st.clipboardSyncDisabled
				a.invalidateAllWindows()
			})

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			ui.Column(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "rd-clip-send", ch, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
					st.clipMenuOpen = false
					a.remoteDesktopSyncClipboardToHost()
				})
				a.rdPopActionBtn(c, "rd-clip-pull", ch, tx.RemoteDesktopPullClipboard(), st.stream == nil, func() {
					st.clipMenuOpen = false
					a.remoteDesktopPullClipboardFromHost()
				})
			})
		})
	})
}

func (a *app) renderDesktopCommandsPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	ui.PopoverBase(c, anchor, &st.cmdMenuOpen, func(panel ui.Element) {
		panel.Margin(6, 0, 0, 0).Width(284).Padding(10).Gap(7).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(func() {
			ui.Text(c, tx.RemoteDesktopCommands()).Padding(0, 4).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
			for _, cmd := range []struct {
				id, label, badge, key string
				mods                  []string
			}{
				{"spotlight", tx.RemoteDesktopCmdSpotlight(), "⌘Space", "space", []string{"cmd"}},
				{"switch-app", tx.RemoteDesktopCmdSwitchApp(), "⌘Tab", "tab", []string{"cmd"}},
				{"mission", tx.RemoteDesktopCmdMissionControl(), "⌃↑", "arrowup", []string{"ctrl"}},
				{"app-windows", tx.RemoteDesktopCmdAppWindows(), "⌃↓", "arrowdown", []string{"ctrl"}},
				{"show-desktop", tx.RemoteDesktopCmdShowDesktop(), "F11", "f11", nil},
				{"lock", tx.RemoteDesktopCmdLockScreen(), "⌃⌘Q", "q", []string{"ctrl", "cmd"}},
				{"force-quit", tx.RemoteDesktopCmdForceQuit(), "⌘⌥Esc", "escape", []string{"cmd", "alt"}},
			} {
				item := cmd
				row := ui.ButtonBase(c.Key("rd-cmd-"+item.id)).FillWidth().Height(28).Padding(0, 8).Radius(7).
					AlignItems(ui.Center).Disabled(!controlling).Label(item.label)
				if row.Hovered() {
					row.Background(ch.pillHover)
				}
				row.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						fg := ch.fgPrimary
						if !controlling {
							fg = ch.fgFaint
						}
						ui.Text(c, item.label).Grow(1).FontSize(12).TextColor(fg).SingleLine()
						ui.Box(c).Padding(2, 6).Radius(5).Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
							ui.Text(c, item.badge).FontSize(10.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
						})
					})
				})
				row.OnClick(func() {
					st.cmdMenuOpen = false
					a.remoteDesktopSendKeyTap(item.key, item.mods...)
				})
			}

			// 3-state Sticky/Locked modifiers + Esc/Tab + F1–F12.
			if controlling {
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
				ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
					if st.modifiers == nil {
						st.modifiers = map[string]bool{}
					}
					for _, m := range []struct{ id, key, label string }{
						{"cmd", "command", tx.RemoteDesktopKeyCmd()},
						{"ctrl", "control", tx.RemoteDesktopKeyCtrl()},
						{"alt", "alt", tx.RemoteDesktopKeyOpt()},
						{"shift", "shift", tx.RemoteDesktopKeyShift()},
					} {
						mod := m
						active := st.modifiers[mod.id]
						locked := st.modLocked[mod.id]
						btn := ui.ButtonBase(c.Key("remote-desktop-mod-"+mod.id)).Height(24).Padding(0, 8).Radius(6).Center().
							Background(ch.pillBg).Label(mod.label).AccessSelected(active)
						fg := ch.fgPrimary
						if active {
							btn.Background(ch.accent)
							fg = ui.Hex("#FFFFFF")
						} else if btn.Hovered() {
							btn.Background(ch.pillHover)
						}
						btn.Children(func() {
							ui.Column(c).AlignItems(ui.Center).Gap(1).Children(func() {
								ui.Text(c, mod.label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
								if locked {
									ui.Box(c).Size(12, 1.5).Radius(1).Background(ui.Hex("#FFFFFF"))
								}
							})
						})
						btn.OnClick(func() {
							a.remoteDesktopTapModifier(mod.id, mod.key, time.Now())
							a.invalidateAllWindows()
						})
					}
					for _, tap := range []struct{ id, key, label string }{
						{"esc", "escape", tx.RemoteDesktopKeyEsc()},
						{"tab", "tab", tx.RemoteDesktopKeyTab()},
					} {
						entry := tap
						btn := ui.ButtonBase(c.Key("remote-desktop-tap-"+entry.id)).Height(24).Padding(0, 8).Radius(6).Center().
							Background(ch.pillBg).Label(entry.label)
						if btn.Hovered() {
							btn.Background(ch.pillHover)
						}
						btn.Children(func() {
							ui.Text(c, entry.label).FontSize(11).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
						})
						btn.OnClick(func() {
							st.cmdMenuOpen = false
							a.remoteDesktopSendKeyTap(entry.key)
						})
					}
				})

				// Compact F1–F12 function keys grid.
				ui.Text(c, tx.RemoteDesktopFunctionKeys()).Padding(2, 4, 0, 4).FontSize(10).FontWeight(600).TextColor(ch.fgFaint)
				ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
					for i := 1; i <= 12; i++ {
						fnIdx := i
						lbl := fmt.Sprintf("F%d", fnIdx)
						key := fmt.Sprintf("f%d", fnIdx)
						btn := ui.ButtonBase(c.Key("rd-cmd-fn-"+lbl)).Width(40).Height(22).Radius(5).Center().
							Background(ch.pillBg).Label(lbl)
						if btn.Hovered() {
							btn.Background(ch.pillHover)
						}
						btn.Children(func() {
							ui.Text(c, lbl).FontSize(10.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
						})
						btn.OnClick(func() {
							st.cmdMenuOpen = false
							a.remoteDesktopSendKeyTap(key)
						})
					}
				})
			}

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Local Input Method (IME) toggle so macOS Pinyin/Japanese candidate
			// window pops up locally and commits text to the remote Mac.
			if runtime.GOOS == "darwin" {
				imeRow := ui.ButtonBase(c.Key("rd-cmd-local-ime")).FillWidth().Height(28).Padding(0, 8).Radius(7).
					AlignItems(ui.Center).Label(tx.RemoteDesktopLocalIME()).AccessSelected(st.localIME)
				if imeRow.Hovered() {
					imeRow.Background(ch.pillHover)
				}
				imeRow.Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						rdIMEIcon.standardView(c, ch.fgMuted).Shrink(0)
						ui.Text(c, tx.RemoteDesktopLocalIME()).Grow(1).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
						trackCol := ch.pillBg
						knobAlign := ui.Start
						if st.localIME {
							trackCol = ch.emerald
							knobAlign = ui.End
						}
						ui.Row(c).Size(28, 16).Padding(2).Radius(8).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
							ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex("#FFFFFF"))
						})
					})
				})
				imeRow.OnClick(func() {
					st.localIME = !st.localIME
					a.syncRemoteDesktopNativeInteraction()
					a.invalidateAllWindows()
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
			}

			// Quick Input custom macros (1-tap typing, persisted in preferences).
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopQuickInput()).Padding(0, 4).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
				if len(a.prefs.RemoteDesktop.QuickInputs) == 0 {
					ui.Text(c, tx.RemoteDesktopQuickInputEmpty()).Padding(0, 4).FontSize(10.5).TextColor(ch.fgFaint)
				} else {
					for _, qi := range a.prefs.RemoteDesktop.QuickInputs {
						item := qi
						lbl := item.Label
						if lbl == "" {
							lbl = item.Text
						}
						ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
							sendBtn := ui.ButtonBase(c.Key("rd-qi-send-"+item.ID)).Grow(1).Height(26).Padding(0, 8).Radius(6).
								Background(ch.pillBg).AlignItems(ui.Center).Justify(ui.Start).Disabled(!controlling).Label(lbl)
							if sendBtn.Hovered() {
								sendBtn.Background(ch.pillHover)
							}
							sendBtn.Children(func() {
								ui.Text(c, lbl).FontSize(11.5).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
							})
							sendBtn.OnClick(func() {
								st.cmdMenuOpen = false
								a.remoteDesktopDispatchVirtualText(item.Text)
							})
							delBtn := ui.ButtonBase(c.Key("rd-qi-del-"+item.ID)).Size(24, 24).Radius(6).Center().Shrink(0).Label(tx.RemoteDesktopClose())
							if delBtn.Hovered() {
								delBtn.Background(ch.dangerBg)
							}
							delBtn.Children(func() { closeIcon.standardView(c, ch.fgMuted) })
							delBtn.OnClick(func() {
								a.removeRDQuickInput(item.ID)
								a.invalidateAllWindows()
							})
						})
					}
				}
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c.Key("rd-qi-text"), &st.quickInputText).
						Grow(1).Height(26).Padding(0, 8).Radius(6).
						Background(ch.pillBg).Border(0.5, ch.pillBorder).
						FontSize(11).TextColor(ch.fgPrimary).PlaceholderColor(ch.fgFaint).
						Placeholder(tx.RemoteDesktopQuickInputTextPlaceholder()).
						OnSubmit(func() {
							if strings.TrimSpace(st.quickInputText) != "" {
								a.addRDQuickInput(st.quickInputLabel, st.quickInputText)
								st.quickInputLabel = ""
								st.quickInputText = ""
								a.invalidateAllWindows()
							}
						})
					addBtn := ui.ButtonBase(c.Key("rd-qi-add")).Height(26).Padding(0, 10).Radius(6).Center().Shrink(0).
						Background(ch.accent).Label(tx.RemoteDesktopQuickInputAdd()).
						Disabled(strings.TrimSpace(st.quickInputText) == "")
					addBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopQuickInputAdd()).FontSize(11).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					addBtn.OnClick(func() {
						if strings.TrimSpace(st.quickInputText) != "" {
							a.addRDQuickInput(st.quickInputLabel, st.quickInputText)
							st.quickInputLabel = ""
							st.quickInputText = ""
							a.invalidateAllWindows()
						}
					})
				})
			})

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Clipboard push/pull + snapshot.
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "remote-desktop-sync-clipboard", ch, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
					st.cmdMenuOpen = false
					a.remoteDesktopSyncClipboardToHost()
				})
				a.rdPopActionBtn(c, "remote-desktop-pull-clipboard", ch, tx.RemoteDesktopPullClipboard(), st.stream == nil, func() {
					st.cmdMenuOpen = false
					a.remoteDesktopPullClipboardFromHost()
				})
			})
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "remote-desktop-snapshot", ch, tx.RemoteDesktopSnapshot(), st.busy, func() {
					st.cmdMenuOpen = false
					a.startRemoteDesktopTarget(st.target, true)
				})
				a.rdPopActionBtn(c, "rd-cmd-scale", ch, tx.RemoteDesktopScaleToggle(), false, func() {
					st.cmdMenuOpen = false
					a.remoteDesktopToggleScale()
				})
			})
		})
	})
}

func (a *app) rdPopActionBtn(c *ui.Context, key string, ch rdChromePalette, label string, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(28).Padding(0, 8).Radius(7).Center().
		Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(label).Disabled(disabled)
	fg := ch.fgPrimary
	if disabled {
		fg = ch.fgFaint
	} else if btn.Hovered() {
		btn.Background(ch.pillHover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
	})
	btn.OnClick(onClick)
}

func (a *app) renderDesktopMainStage(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := a.remoteDesktopState()
	switch st.phase {
	case remoteDesktopConnecting:
		a.renderRDConnectingStage(c, p, ch, tx, closePanel)
	case remoteDesktopUnsupported:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopUnsupported(), "", nil, closePanel)
	case remoteDesktopNeedsEncryption:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopNeedsEncryptionTitle(), tx.RemoteDesktopNeedsEncryptionDetail(), nil, closePanel)
	case remoteDesktopPermissionNeeded:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopPermissionDetail(), a.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopNeedsRestart:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopNeedsRestart(), a.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopRemoteDisabled:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopRemoteDisabledTitle(), tx.RemoteDesktopRemoteDisabledDetail(), a.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopNeedsPairing:
		a.renderRDPairingStage(c, ch, tx)
	case remoteDesktopError:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopTitle(), st.detail, a.remoteDesktopRetryConnect, closePanel)
	default:
		a.renderRDVideoCanvas(c, p, ch, tx, false)
	}
}

func (a *app) renderRDConnectingStage(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := a.remoteDesktopState()
	stageMsg := tx.RemoteDesktopStageConnecting()
	if st.client != nil {
		stageMsg = tx.RemoteDesktopStageStarting()
	}
	ui.Box(c.Key("rd-connecting-stage")).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(360).FillWidth().Padding(24, 24).Gap(14).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).AlignItems(ui.Center).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			darkP := uiColors(true)
			renderPixelOrbitSpinner(c, 26, true, darkP, a.agentMotionDisabled(c))
			ui.Column(c).Gap(4).AlignItems(ui.Center).Children(func() {
				title := st.label
				if title == "" {
					title = tx.RemoteDesktopTitle()
				}
				ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(ch.fgPrimary).SingleLine()
				ui.Text(c, stageMsg).FontSize(12.5).TextColor(ch.fgMuted).TextAlign(ui.Center)
			})
			ui.ButtonBase(c.Key("rd-connecting-cancel")).Height(32).Padding(0, 16).Radius(8).Center().
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.ServerCancel()).
				OnClick(closePanel).Children(func() {
				ui.Text(c, tx.ServerCancel()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
			})
		})
	})
}

func (a *app) renderRDNoticeStage(c *ui.Context, ch rdChromePalette, tx locales.Messages, title, detail string, retry, closePanel func()) {
	ui.Box(c.Key("remote-desktop-notice")).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(420).FillWidth().Padding(22, 24).Gap(12).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).AlignItems(ui.Start).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				wsRemoteDesktopIcon.standardView(c, ch.accent).Shrink(0)
				ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(ch.fgPrimary)
			})
			if detail != "" {
				ui.Text(c, detail).FontSize(12.5).LineHeight(1.5).TextColor(ch.fgMuted)
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Margin(4, 0, 0, 0).Children(func() {
				if closePanel != nil {
					btn := ui.ButtonBase(c.Key("rd-notice-close")).Height(32).Padding(0, 14).Radius(8).Center().
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopClose())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopClose()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					})
					btn.OnClick(closePanel)
				}
				if retry != nil {
					btn := ui.ButtonBase(c.Key("remote-desktop-retry")).Height(32).Padding(0, 16).Radius(8).Center().
						Background(ch.accent).Label(tx.RemoteDesktopRetry())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopRetry()).FontSize(12).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(retry)
				}
			})
		})
	})
}

func (a *app) renderRDPairingStage(c *ui.Context, ch rdChromePalette, tx locales.Messages) {
	st := a.remoteDesktopState()
	darkP := uiColors(true)
	ui.Box(c.Key("remote-desktop-pairing")).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(440).FillWidth().Padding(22, 24).Gap(12).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).AlignItems(ui.Start).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			ui.Text(c, tx.RemoteDesktopPairingTitle()).FontSize(14.5).FontWeight(600).TextColor(ch.fgPrimary)
			ui.Text(c, tx.RemoteDesktopPairingDetail()).FontSize(12.5).LineHeight(1.5).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				settingsTextField(c, "remote-desktop-pin", &st.pin, tx.RemoteDesktopPairingPIN(), tx.RemoteDesktopPairingPINPlaceholder(), 180)
				settingsPrimaryButton(c, "remote-desktop-pair-pin", darkP, tx.RemoteDesktopPairButton()).
					Disabled(st.pairingBusy).
					OnClick(func() { a.pairRemoteDesktopPIN() })
			})
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				settingsTextField(c, "remote-desktop-code", &st.code, tx.RemoteDesktopPairingCode(), tx.RemoteDesktopPairingCodePlaceholder(), 280)
				settingsButton(c, "remote-desktop-pair-code", darkP, tx.RemoteDesktopPairButton()).
					Disabled(st.pairingBusy).
					OnClick(func() { a.pairRemoteDesktopCode() })
			})
			if st.errText != "" {
				ui.Text(c, st.errText).FontSize(11.5).TextColor(ch.danger)
			}
		})
	})
}

func (a *app) renderRDVideoCanvas(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, showVirtualCursor bool) {
	st := a.remoteDesktopState()
	a.syncRemoteDesktopNativeInteraction()
	surface := ui.Box(c.Key("remote-desktop-surface")).
		Bind(&st.canvasHandle).
		Grow(1).FillWidth().MinHeight(120).
		Background(ui.Hex("#000000")).Clip().
		Cursor(remoteDesktopUICursor(st.cursorShape)).
		Focusable().Label(tx.RemoteDesktopSurfaceLabel())
	if st.canvasPendingFocus && st.phase == remoteDesktopStreaming && !st.keyboardOpen {
		st.canvasPendingFocus = false
		st.canvasHandle.Focus(c)
		if st.svc != nil && st.codec.IsVideo() {
			_ = st.svc.Focus()
		}
	}
	surface.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			if st.infoMenuOpen || st.targetMenuOpen || st.clipMenuOpen || st.cmdMenuOpen {
				st.closeMenus()
				a.invalidateAllWindows()
			}
			// Tapping the picture while the mobile overlay toolbar is open
			// dismisses it immediately and returns focus to the remote Mac.
			if showVirtualCursor && st.mobileToolbarExpanded {
				st.mobileToolbarExpanded = false
				a.invalidateAllWindows()
			}
			if !st.keyboardOpen {
				st.canvasHandle.Focus(c)
			}
			// Seamlessly re-acquire control when clicking the display after an
			// idle lease timeout, unless the user explicitly chose View-Only.
			if st.leaseID == "" && !st.userViewOnly && st.target.Kind == "display" &&
				st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.busy && st.sessionID != "" {
				a.remoteDesktopAcquireControl()
			}
		}
		return a.remoteDesktopInput(ev, st.canvasHandle.Bounds(c))
	})
	surface.Children(func() {
		bounds := st.canvasHandle.Bounds(c)
		if bounds.W > 0 && bounds.H > 0 {
			st.lastCanvasW, st.lastCanvasH = bounds.W, bounds.H
		}
		switch {
		case st.surface != nil && st.codec.IsVideo():
			// Embed the native open-screen-sharing RemoteSurface directly so AppKit
			// (macOS) and UIKit (iOS) receive raw pointer, scroll, magnify, touch,
			// pointer-lock, and hardware keyboard events natively, while MyGo
			// overlays rendered below sit in Covers above it.
			ui.NativeView(c, st.surface).Fill()
		case st.jpeg != nil:
			ui.Image(c, st.jpeg).Fill().Fit(ui.Contain)
		default:
			ui.Box(c).Fill().Center().Children(func() {
				if st.phase == remoteDesktopReady && !st.busy && st.targetValid() {
					btn := ui.ButtonBase(c.Key("remote-desktop-resume")).Height(38).Padding(0, 18).Radius(19).Center().
						Background(ch.accent).Label(tx.RemoteDesktopRetry())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopRetry()).FontSize(13).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(func() { a.startRemoteDesktopTarget(st.target, false) })
					return
				}
				ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
					renderPixelOrbitSpinner(c, 22, true, uiColors(true), a.agentMotionDisabled(c))
					ui.Text(c, tx.RemoteDesktopStageStarting()).FontSize(12).TextColor(ch.fgMuted)
				})
			})
		}

		// Dimmed seamless transition overlay while switching display or quality
		// so the previous frame stays subtly visible instead of flashing black.
		if st.switching {
			ui.Box(c.Key("rd-switching-overlay")).Absolute().Fill().
				Background(ui.RGBA(0, 0, 0, 0.55)).Center().Children(func() {
				ui.Row(c).Padding(10, 16).Gap(10).Radius(14).AlignItems(ui.Center).
					Background(ui.RGBA(17, 19, 27, 0.88)).Border(0.5, ch.pillBorder).Children(func() {
					renderPixelOrbitSpinner(c, 16, true, uiColors(true), a.agentMotionDisabled(c))
					ui.Text(c, tx.RemoteDesktopSwitching()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		}

		// High-contrast virtual cursor reticle fallback ONLY for JPEG/headless
		// mode. Native video renders a crisp macOS vector cursor at 120Hz via
		// CursorOverlayLayer + PointerLoupeView directly in CoreAnimation.
		if showVirtualCursor && st.surface == nil && st.trackpadMode && st.leaseID != "" && st.target.Kind == "display" {
			fw, fh := st.frameW, st.frameH
			if fw <= 0 || fh <= 0 {
				fw, fh = 1920, 1080
			}
			if cx, cy, ok := remoteDesktopPointToView(st.cursorNX, st.cursorNY, bounds, fw, fh, max(1, st.zoom), st.panX, st.panY); ok {
				// Subtle tap ripple ring on click (200ms, zero idle timers).
				if !st.lastClickAt.IsZero() {
					age := time.Since(st.lastClickAt)
					if age < 200*time.Millisecond && !a.agentMotionDisabled(c) {
						tFrac := float32(age.Seconds() / 0.2)
						ringR := 10 + tFrac*14
						ui.Box(c.Key("rd-cursor-ripple")).Absolute().IgnoreInput(true).
							Left(cx-ringR).Top(cy-ringR).Size(ringR*2, ringR*2).Radius(ringR).
							Border(1.5, ch.accent.Alpha(1-tFrac))
						c.AnimationFrame()
					}
				}
				// Crisp obsidian-center + white-ring pointer indicator.
				ui.Box(c.Key("rd-virtual-cursor")).Absolute().IgnoreInput(true).
					Left(cx-7).Top(cy-7).Size(14, 14).Radius(7).
					Background(ui.RGBA(17, 19, 27, 0.85)).Border(2, ui.Hex("#FFFFFF")).
					Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.7)).Center().Children(func() {
					ui.Box(c).Size(4, 4).Radius(2).Background(ch.accent)
				})
			}
		}

		// Tactile long-press circular progress ring (fallback for JPEG/headless
		// mode; native iOS video renders PressIndicatorView directly in UIKit).
		if showVirtualCursor && st.surface == nil && st.pressActive && st.pressTouch && !st.pressDragged && !st.trackpadDrag && !st.pressAt.IsZero() {
			elapsed := time.Since(st.pressAt)
			const holdDelay = 150 * time.Millisecond
			if elapsed >= holdDelay {
				prog := float32((elapsed - holdDelay).Seconds() / (remoteDesktopLongPress - holdDelay).Seconds())
				if prog > 1 {
					prog = 1
				}
				ix, iy := st.pressX, st.pressY
				if st.trackpadMode {
					fw, fh := st.frameW, st.frameH
					if fw <= 0 || fh <= 0 {
						fw, fh = 1920, 1080
					}
					if cx, cy, ok := remoteDesktopPointToView(st.cursorNX, st.cursorNY, bounds, fw, fh, max(1, st.zoom), st.panX, st.panY); ok {
						ix, iy = cx, cy
					}
				}
				outerR := float32(22)
				innerD := 10 + prog*(outerR*2-10)
				ringAlpha := float32(0.35) + prog*0.65
				fillAlpha := float32(0.06) + prog*0.22
				ui.Box(c.Key("rd-press-indicator")).Absolute().IgnoreInput(true).
					Left(ix-outerR).Top(iy-outerR).Size(outerR*2, outerR*2).Radius(outerR).
					Background(ui.RGBA(0, 0, 0, 0.28)).Border(2.5, ui.RGBA(255, 255, 255, ringAlpha)).
					Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.45)).Center().Children(func() {
					ui.Box(c).Size(innerD, innerD).Radius(innerD/2).Background(ui.RGBA(255, 255, 255, fillAlpha))
				})
				if prog < 1 && !a.agentMotionDisabled(c) {
					c.AnimationFrame()
				}
			} else if !a.agentMotionDisabled(c) {
				c.AnimationFrame()
			}
		}

		// In mobile Portrait Trackpad mode, gently etch the empty lower letterbox
		// region as a dedicated MacBook Trackpad zone so the user's thumb never
		// blocks the remote Mac screen.
		if showVirtualCursor && st.trackpadMode && st.leaseID != "" && st.target.Kind == "display" && !st.keyboardOpen && st.zoom <= 1.01 {
			fw, fh := st.frameW, st.frameH
			if fw <= 0 || fh <= 0 {
				fw, fh = 1920, 1080
			}
			_, ly, _, lh := remoteDesktopLetterbox(bounds.W, bounds.H, fw, fh)
			emptyBottom := bounds.H - (ly + lh)
			if bounds.H > bounds.W && emptyBottom >= 170 {
				padTop := ly + lh + 14
				padH := emptyBottom - 86
				if padH >= 96 {
					ui.Box(c.Key("rd-portrait-trackpad-zone")).Absolute().IgnoreInput(true).
						Left(16).Right(16).Top(padTop).Height(padH).Radius(18).
						Background(ui.RGBA(255, 255, 255, 0.025)).Border(0.5, ui.RGBA(255, 255, 255, 0.08)).
						Center().Padding(12).Children(func() {
						ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
							rdCursorIcon.standardView(c, ui.RGBA(243, 245, 250, 0.24))
							ui.Text(c, tx.RemoteDesktopTrackpadGuide()).FontSize(11).TextColor(ui.RGBA(243, 245, 250, 0.34)).TextAlign(ui.Center)
						})
					})
				}
			}
		}

		// Native Drag-and-Drop "Send to remote Desktop" visual overlay.
		if st.dropHover {
			ui.Box(c.Key("rd-drop-overlay")).Absolute().Fill().IgnoreInput(true).
				Padding(12).Background(ui.RGBA(12, 16, 28, 0.56)).Center().Children(func() {
				ui.Box(c).Fill().Radius(14).Border(2, ch.accent).Center().Children(func() {
					ui.Row(c).Padding(12, 20).Gap(10).Radius(16).AlignItems(ui.Center).
						Background(ui.RGBA(17, 19, 27, 0.92)).Border(1, ch.accent.Alpha(0.65)).
						Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.6)).Children(func() {
						rdDropFileIcon.standardView(c, ch.accent).Shrink(0)
						ui.Text(c, tx.RemoteDesktopDropOverlay()).FontSize(13.5).FontWeight(600).TextColor(ch.fgPrimary).SingleLine()
					})
				})
			})
		}

		// Toggleable monospace Performance / Debug HUD (open-screen-sharing style).
		if st.showDebugHUD && st.phase == remoteDesktopStreaming {
			a.renderRDDebugHUD(c, ch, tx, showVirtualCursor)
		}

		// Pointer Lock 3-second floating release hint (open-screen-sharing style).
		if st.pointerLocked && time.Now().Before(st.pointerLockHintUntil) {
			ui.Row(c.Key("rd-pointer-lock-hint")).Absolute().IgnoreInput(true).Top(14).Left(16).Right(16).Justify(ui.Center).Children(func() {
				ui.Box(c).Padding(7, 14).Radius(16).
					Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
					Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
					ui.Text(c, tx.RemoteDesktopPointerLockHint()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		}

		// Ephemeral non-blocking HUD toast (e.g. clipboard synced).
		if st.toastText != "" && time.Now().Before(st.toastUntil) {
			ui.Row(c.Key("rd-hud-toast-row")).Absolute().IgnoreInput(true).Bottom(18).Left(16).Right(16).Justify(ui.Center).Children(func() {
				ui.Box(c).Padding(7, 14).Radius(16).
					Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
					Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
					ui.Text(c, st.toastText).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		}

		// Subtle dismissible transient status banner (e.g. window read-only, accessibility needed, or lease conflict).
		if st.detail != "" {
			ui.Row(c.Key("rd-detail-banner")).Absolute().Bottom(14).Left(14).MaxWidth(520).
				Padding(6, 8, 6, 12).Gap(8).Radius(10).AlignItems(ui.Center).
				Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
				Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
				ui.Text(c, a.remoteDesktopDetailText(tx)).FontSize(12).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				dis := ui.ButtonBase(c.Key("rd-detail-dismiss")).Size(20, 20).Radius(10).Center().Shrink(0).
					Label(tx.RemoteDesktopClose())
				if dis.Hovered() {
					dis.Background(ch.pillHover)
				}
				dis.Children(func() { closeIcon.standardView(c, ch.fgMuted) })
				dis.OnClick(func() {
					st.detail = ""
					a.invalidateAllWindows()
				})
			})
		}
	})
}

func formatRDBitrate(bps float64) string {
	if bps <= 0 {
		return "—"
	}
	if bps >= 1_000_000 {
		return fmt.Sprintf("%.1f Mbps", bps/1_000_000)
	}
	return fmt.Sprintf("%.0f kbps", bps/1_000)
}

func (a *app) renderRDDebugHUD(c *ui.Context, ch rdChromePalette, tx locales.Messages, mobile bool) {
	st := a.remoteDesktopState()
	topOff := float32(10)
	if mobile {
		topOff = 60
	}
	route := a.remoteDesktopRouteSummary(tx)
	routeCol := ch.fgPrimary
	if st.transportName == "iroh_rtp" {
		routeCol = ch.emerald
	}
	codec := strings.ToUpper(string(st.codec))
	if codec == "" {
		codec = "—"
	}
	if st.hdrEnabled && st.codec == kongd.HostCapCodecHEVC {
		codec += " HDR"
	} else if st.chroma444Enabled && st.codec == kongd.HostCapCodecHEVC {
		codec += " 4:4:4"
	}
	res := "—"
	if st.frameW > 0 && st.frameH > 0 {
		res = fmt.Sprintf("%dx%d", st.frameW, st.frameH)
	}
	fps := int(st.shownFPS + 0.5)
	if fps <= 0 {
		fps = st.measuredFPS
	}
	if fps <= 0 {
		fps = st.streamFPS
	}
	fpsText := "—"
	fpsCol := ch.fgPrimary
	if fps > 0 {
		fpsText = fmt.Sprintf("%d fps", fps)
		if fps < 20 {
			fpsCol = ch.amber
		}
	}
	rttText := "—"
	rttCol := ch.fgPrimary
	if st.rttMs > 0 {
		rttText = fmt.Sprintf("%d ms", st.rttMs)
		if st.rttMs >= 100 {
			rttCol = ch.danger
		} else if st.rttMs >= 45 {
			rttCol = ch.amber
		}
	}
	decodeText := "—"
	if st.decodeMs > 0 {
		decodeText = fmt.Sprintf("%.1f ms", st.decodeMs)
	}
	bitrateText := formatRDBitrate(st.bitrateBps)
	scaleLbl := tx.RemoteDesktopFitWindow()
	if st.zoom > 1.01 {
		pct := strconv.Itoa(int(st.zoom*100 + 0.5))
		if st.scaleActual {
			scaleLbl = "1:1 · " + pct + "%"
		} else {
			scaleLbl = pct + "%"
		}
	}
	inputLbl := tx.RemoteDesktopWatching()
	inputCol := ch.info
	if st.leaseID != "" {
		inputLbl = tx.RemoteDesktopControlling()
		inputCol = ch.emerald
	}

	ui.Column(c.Key("rd-debug-hud")).Absolute().Top(topOff).Right(10).Width(232).
		Padding(8, 10).Gap(3).Radius(10).
		Background(ui.RGBA(0, 0, 0, 0.84)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
		Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.52)).Children(func() {
		pair := func(left string, leftCol ui.Color, right string, rightCol ui.Color) {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, left).Grow(1).FontSize(11).FontFeatures("tnum").TextColor(leftCol).SingleLine().Ellipsis("…")
				ui.Text(c, right).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(rightCol).SingleLine()
			})
		}
		pair(route, routeCol, codec, ch.fgPrimary)
		pair(res, ch.fgMuted, fpsText, fpsCol)
		ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(ui.RGBA(255, 255, 255, 0.12))
		pair(tx.RemoteDesktopDebugRTT(), ch.fgMuted, rttText, rttCol)
		pair(tx.RemoteDesktopDebugDecode(), ch.fgMuted, decodeText, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugBitrate(), ch.fgMuted, bitrateText, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugScale(), ch.fgMuted, scaleLbl, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugInput(), ch.fgMuted, inputLbl, inputCol)
		if st.frameDecoded > 0 || st.frameDrops > 0 || st.stutters > 0 {
			dropCol := ch.fgPrimary
			if st.frameDrops > 0 {
				dropCol = ch.amber
			}
			stutterCol := ch.fgPrimary
			if st.stutters > 0 {
				stutterCol = ch.danger
			}
			pair(tx.RemoteDesktopDebugFrames(), ch.fgMuted, strconv.FormatInt(st.frameDecoded, 10), ch.fgPrimary)
			pair(tx.RemoteDesktopDebugDropped(), ch.fgMuted, strconv.FormatInt(st.frameDrops, 10), dropCol)
			pair(tx.RemoteDesktopDebugStutters(), ch.fgMuted, strconv.FormatInt(st.stutters, 10), stutterCol)
		}
		// 40-bar StutterTimeline chart (open-screen-sharing style: blue < 50ms, red >= 50ms, 50ms threshold line).
		if len(st.stutterTimeline) > 0 {
			ui.Box(c).FillWidth().Height(0.5).Margin(3, 0, 2, 0).Background(ui.RGBA(255, 255, 255, 0.12))
			const chartH = float32(32)
			ui.Box(c.Key("rd-stutter-chart")).FillWidth().Height(chartH).Clip().Children(func() {
				// 50ms stutter threshold hairline at 25% height (50/200ms).
				ui.Box(c).Absolute().Left(0).Right(0).Bottom(chartH * 0.25).Height(0.5).
					Background(ui.RGBA(248, 113, 113, 0.35))
				ui.Row(c).Fill().Gap(1.5).AlignItems(ui.End).Children(func() {
					n := len(st.stutterTimeline)
					start := 0
					if n > 40 {
						start = n - 40
					}
					for i := start; i < n; i++ {
						ms := st.stutterTimeline[i]
						frac := float32(ms / 200.0)
						if frac < 0.08 {
							frac = 0.08
						}
						if frac > 1.0 {
							frac = 1.0
						}
						col := ch.info.Alpha(0.85)
						if ms >= 50.0 {
							col = ch.danger
						}
						ui.Box(c).Grow(1).Height(chartH * frac).Radius(1).Background(col)
					}
				})
			})
		}
	})
}

func (a *app) remoteDesktopDetailText(tx locales.Messages) string {
	st := a.remoteDesktopState()
	switch st.detail {
	case "control_lease_conflict":
		return tx.RemoteDesktopLeaseConflict()
	case "accessibility_required":
		return tx.RemoteDesktopAccessibilityNeeded()
	case "needs_restart":
		return tx.RemoteDesktopNeedsRestart()
	case "window":
		return tx.RemoteDesktopReadOnly()
	}
	return st.detail
}

// ---------------------------------------------------------------------------
// 10/10 Mobile Stage (open-screen-sharing Letterbox-Aware ToolbarDock Craft)
// Full-Bleed Canvas + Smart Letterbox-Docked / Pull-Handle Glass Capsule Bar
// + Virtual Cursor + Portrait Trackpad Zone + 4-Capsule Keyboard Accessory Bar
// ---------------------------------------------------------------------------

type rdMobileDockMode int

const (
	rdDockOverlay rdMobileDockMode = iota // Video fills edge-to-edge -> 34x14 chevron pull-handle
	rdDockTop                             // Generous top black letterbox (Portrait) -> dock horizontally in letterbox
	rdDockLeft                            // Generous left black pillarbox -> dock vertically in letterbox
)

func remoteDesktopMobileDockMode(viewW, viewH, safeTop, safeLeft float32, frameW, frameH int, zoom float64) (rdMobileDockMode, float32, float32) {
	if viewW <= 0 || viewH <= 0 || zoom > 1.01 {
		return rdDockOverlay, 0, 0
	}
	if frameW <= 0 || frameH <= 0 {
		frameW, frameH = 1920, 1080
	}
	lx, ly, _, _ := remoteDesktopLetterbox(viewW, viewH, frameW, frameH)
	if lx-safeLeft >= 56 {
		return rdDockLeft, lx, ly
	}
	if ly-safeTop >= 62 {
		return rdDockTop, lx, ly
	}
	return rdDockOverlay, lx, ly
}

func (a *app) remoteDesktopMobileStage(c *ui.Context, p uiPalette, tx locales.Messages, closePanel func()) {
	st := a.remoteDesktopState()
	ch := remoteDesktopChrome(p)
	top, right, bottom, left := c.SafeArea()
	imeOpen := bottom >= keyboardIMEThreshold
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != ""

	vp := a.viewport
	if vp.WindowW <= 0 || vp.WindowH <= 0 {
		vp = a.updateViewportProfile(c)
	}
	viewW, viewH := vp.WindowW, vp.WindowH
	if st.lastCanvasW > 0 && st.lastCanvasH > 0 {
		viewW, viewH = st.lastCanvasW, st.lastCanvasH
	}
	dockMode, letterX, letterY := remoteDesktopMobileDockMode(viewW, viewH, top, left, st.frameW, st.frameH, max(1, st.zoom))
	if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
		dockMode = rdDockTop
		letterY = max(float32(96), top+80)
	}

	ui.DialogBase(c.Key("remote-desktop"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ch.stageBg).Padding(0).AlignItems(ui.Stretch).Justify(ui.Start)
		panel.Column().Fill().Background(ch.stageBg).Padding(0).Gap(0).Clip()
		panel.Children(func() {
			if !controlling {
				c.OnShortcut(0, ui.KeyEscape, closePanel)
			}

			// 1. Main full-bleed stage. On iOS with native RemoteSurface, ViewIOS.swift
			// uses keyboardLayoutGuide + liftAboveKeyboard() so the remote screen shifts
			// smoothly without squishing; non-native fallback shrinks above the keyboard.
			nativeIOSLift := runtime.GOOS == "ios" && st.surface != nil && st.codec.IsVideo()
			stageBottomPad := float32(0)
			if imeOpen && !nativeIOSLift {
				stageBottomPad = bottom
			}
			ui.Box(c.Key("rd-mobile-stage-wrap")).Grow(1).FillWidth().MinHeight(0).
				Padding(0, 0, stageBottomPad, 0).Children(func() {
				ui.Column(c).Fill().Children(func() {
					if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
						a.renderDesktopMainStage(c, p, ch, tx, closePanel)
					} else {
						a.renderRDVideoCanvas(c, p, ch, tx, true)
					}

					// Hidden native iOS soft-keyboard text bridge + 4-capsule Mac accessory bar.
					if controlling && st.keyboardOpen && st.target.Kind == "display" && !nativeIOSLift {
						kbIn := ui.TextInputBase(c.Key("rd-mobile-kb-input"), &st.kbInput).
							Bind(&st.kbHandle).FocusBind(&st.kbFocusBind, true).
							FillWidth().Height(2).Padding(0).Opacity(0).
							FontSize(14).TextColor(ch.fgPrimary).
							Label(tx.RemoteDesktopKeyboardInput()).
							ReturnKey(ui.ReturnSend).
							OnPaste(func(text string) bool {
								if text != "" {
									a.remoteDesktopDispatchVirtualText(text)
								}
								return true
							}).
							OnTextKey(func(k ui.TextKey) bool {
								name := remoteDesktopKeyName(k.Key)
								if name == "" {
									return false
								}
								a.remoteDesktopSendKeyTap(name, remoteDesktopModifierList(k.Mods)...)
								return true
							}).
							OnChange(func() {
								txt := st.kbInput
								st.kbInput = ""
								if txt != "" {
									a.remoteDesktopDispatchVirtualText(txt)
								}
							}).
							OnSubmit(func() {
								a.remoteDesktopSendKeyTap("return")
							})
						_ = kbIn
						if st.kbPendingFocus {
							st.kbPendingFocus = false
							st.kbFocusBind = true
							st.kbHandle.Focus(c)
						}
						a.remoteDesktopMobileShortcutBar(c, ch, tx)
					}
				})

				// On iOS native surface, float the 4-capsule Mac accessory bar directly
				// above the keyboard without shrinking the video frame.
				if controlling && st.keyboardOpen && st.target.Kind == "display" && nativeIOSLift {
					kbBot := float32(0)
					if imeOpen {
						kbBot = bottom
					}
					ui.Box(c.Key("rd-mobile-kb-float")).Absolute().Left(0).Right(0).Bottom(kbBot).Children(func() {
						a.remoteDesktopMobileShortcutBar(c, ch, tx)
					})
				}

				// 2. Letterbox-Aware Smart Glass Capsule Toolbar (open-screen-sharing style).
				if !st.mobileSheetOpen {
					a.renderMobileSmartToolbar(c, ch, tx, dockMode, top, right, left, letterX, letterY, controlling, closePanel)
				}

				// 3. Floating Ergonomic Thumb Controls (hidden while keyboard or sheet is up).
				if st.phase == remoteDesktopStreaming && !st.keyboardOpen && !st.mobileSheetOpen {
					safeBot := max(float32(16), bottom+10)
					if st.target.Kind == "display" && st.leaseID == "" {
						// Floating primary "Take control" pill at bottom center.
						ui.Row(c).Absolute().Bottom(safeBot).Left(16).Right(16).Justify(ui.Center).Children(func() {
							acq := ui.ButtonBase(c.Key("remote-desktop-acquire")).
								Height(44).Padding(0, 22).Radius(22).Center().
								Background(ch.accent).Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).
								Label(tx.RemoteDesktopAcquire()).Disabled(st.busy || st.sessionID == "")
							acq.Children(func() {
								ui.Text(c, tx.RemoteDesktopAcquire()).FontSize(14).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
							})
							acq.OnClick(func() {
								playTouchHapticLight(c)
								a.remoteDesktopAcquireControl()
							})
						})
					} else if controlling && st.target.Kind == "display" {
						// Bottom-left compact zoom pill ONLY when zoomed.
						if st.zoom > 1.01 {
							pct := strconv.Itoa(int(st.zoom*100 + 0.5))
							ui.Row(c.Key("rd-mobile-zoom-pill")).Absolute().Bottom(safeBot).Left(max(12, left+12)).
								Height(40).Padding(0, 4).Radius(20).AlignItems(ui.Center).
								Background(ui.RGBA(17, 19, 27, 0.84)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
								Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
								zOut := ui.ButtonBase(c.Key("rd-mobile-zoom-out")).Size(34, 34).Radius(17).Center().Label(tx.RemoteDesktopZoomOut())
								zOut.Children(func() { rdZoomOutIcon.standardView(c, ch.fgPrimary) })
								zOut.OnClick(func() { a.remoteDesktopStepZoom(-0.5) })

								zReset := ui.ButtonBase(c.Key("remote-desktop-reset-zoom")).Height(34).Padding(0, 6).Center().Label(tx.RemoteDesktopResetZoom(pct))
								zReset.Children(func() {
									ui.Text(c, pct+"%").FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
								})
								zReset.OnClick(func() { a.remoteDesktopToggleScale() })

								zIn := ui.ButtonBase(c.Key("rd-mobile-zoom-in")).Size(34, 34).Radius(17).Center().Label(tx.RemoteDesktopZoomIn()).Disabled(st.zoom >= 3.99)
								zIn.Children(func() { rdZoomInIcon.standardView(c, ch.fgPrimary) })
								zIn.OnClick(func() { a.remoteDesktopStepZoom(0.5) })
							})
						}

						// Bottom-right sleek floating thumb capsule: Right-click + explicit 2-segment Trackpad/Direct toggle.
						ui.Row(c.Key("rd-mobile-thumb-capsule")).Absolute().Bottom(safeBot).Right(max(12, right+12)).
							Height(44).Padding(4, 5).Gap(5).Radius(22).AlignItems(ui.Center).
							Background(ui.RGBA(17, 19, 27, 0.86)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
							Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
							rcBtn := ui.ButtonBase(c.Key("rd-mobile-right-click")).
								Height(36).Padding(0, 12).Radius(18).Center().KeepFocus().
								Background(ch.pillBg).Label(tx.RemoteDesktopRightClick())
							rcBtn.Children(func() {
								ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
									rdRightClickIcon.standardView(c, ch.fgPrimary)
									ui.Text(c, tx.RemoteDesktopRightClick()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
								})
							})
							rcBtn.OnClick(func() {
								playTouchHapticLight(c)
								a.remoteDesktopSendRightClickAtCursor()
							})

							// Unambiguous 2-segment mode pill: active icon is clearly highlighted.
							ui.Row(c).Height(36).Padding(2).Gap(2).Radius(18).Background(ch.pillBg).AlignItems(ui.Center).Children(func() {
								tpBtn := ui.ButtonBase(c.Key("rd-thumb-trackpad")).
									Size(34, 32).Radius(16).Center().KeepFocus().
									Label(tx.RemoteDesktopTrackpad()).AccessSelected(st.trackpadMode)
								tpFg := ch.fgMuted
								if st.trackpadMode {
									tpBtn.Background(ch.accent)
									tpFg = ui.Hex("#FFFFFF")
								}
								tpBtn.Children(func() { rdCursorIcon.standardView(c, tpFg) })
								tpBtn.OnClick(func() {
									playTouchHapticSelection(c)
									st.trackpadMode = true
									st.trackpadDrag = false
									a.invalidateAllWindows()
								})

								dirBtn := ui.ButtonBase(c.Key("rd-thumb-direct")).
									Size(34, 32).Radius(16).Center().KeepFocus().
									Label(tx.RemoteDesktopDirectTouch()).AccessSelected(!st.trackpadMode)
								dirFg := ch.fgMuted
								if !st.trackpadMode {
									dirBtn.Background(ch.accent)
									dirFg = ui.Hex("#FFFFFF")
								}
								dirBtn.Children(func() { rdTouchIcon.standardView(c, dirFg) })
								dirBtn.OnClick(func() {
									playTouchHapticSelection(c)
									st.trackpadMode = false
									st.trackpadDrag = false
									a.invalidateAllWindows()
								})
							})
						})
					}
				}
			})

			// 4. Apple Control-Center Style Quick Control Sheet overlay.
			if st.mobileSheetOpen {
				a.renderMobileControlSheet(c, ch, tx, bottom)
			}
		})
	})
}

func (a *app) renderMobileSmartToolbar(c *ui.Context, ch rdChromePalette, tx locales.Messages, dockMode rdMobileDockMode, safeTop, safeRight, safeLeft, letterX, letterY float32, controlling bool, closePanel func()) {
	st := a.remoteDesktopState()
	glassBg := ui.RGBA(24, 27, 38, 0.84)
	glassBorder := ui.RGBA(255, 255, 255, 0.17)
	glassShadow := ui.RGBA(0, 0, 0, 0.55)

	dotColor := ch.fgFaint
	switch {
	case controlling:
		dotColor = ch.emerald
	case st.phase == remoteDesktopStreaming:
		dotColor = ch.info
	case st.phase == remoteDesktopConnecting:
		dotColor = ch.amber
	}
	hostLabel := st.label
	if hostLabel == "" {
		hostLabel = tx.RemoteDesktopTitle()
	}

	// Render one 38pt icon button inside the segmented glass capsule.
	capsuleBtn := func(key string, icon iconRef, label string, active, disabled bool, onClick func()) {
		btn := ui.ButtonBase(c.Key(key)).Size(38, 34).Radius(17).Center().Shrink(0).
			Label(label).Disabled(disabled).AccessSelected(active)
		fg := ch.fgPrimary
		if disabled {
			fg = ch.fgFaint
		} else if active {
			btn.Background(ch.accent)
			fg = ui.Hex("#FFFFFF")
		} else if btn.Pressed() {
			btn.Background(ch.pillHover)
		}
		btn.Children(func() { icon.standardView(c, fg) })
		btn.OnClick(onClick)
	}

	renderSegmentedBar := func(vertical bool) {
		// 1. Standalone Close circle button ([×]).
		cls := ui.ButtonBase(c.Key("remote-desktop-close")).Size(40, 40).Radius(20).Center().Shrink(0).
			Background(glassBg).Border(0.5, glassBorder).Shadow(0, 8, 22, 0, glassShadow).
			Label(tx.RemoteDesktopClose())
		cls.Children(func() { closeIcon.standardView(c, ch.fgPrimary) })
		cls.OnClick(closePanel)

		// 2. Unified frosted glass command capsule:
		// [Displays | Control/Observe | Scale (Fit↔1:1) | Keyboard | Clipboard]
		var capBox ui.Element
		if vertical {
			capBox = ui.Column(c.Key("rd-mobile-glass-capsule")).Padding(5, 3).Gap(4).Radius(20).
				AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).
				Shadow(0, 8, 24, 0, glassShadow)
		} else {
			capBox = ui.Row(c.Key("rd-mobile-glass-capsule")).Height(40).Padding(3, 5).Gap(3).Radius(20).
				AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).
				Shadow(0, 8, 24, 0, glassShadow)
		}
		capBox.Children(func() {
			// Displays / Target switcher (opens sheet to displays).
			if len(st.displays) > 0 || len(st.windows) > 0 {
				capsuleBtn("rd-mob-bar-displays", rdTargetIcon, tx.RemoteDesktopDisplays(), false, false, func() {
					playTouchHapticSelection(c)
					st.mobileSheetOpen = true
					a.invalidateAllWindows()
				})
			}

			// Control / Observe toggle.
			if st.target.Kind == "display" {
				obsIcon := rdEyeIcon
				obsTip := tx.RemoteDesktopViewOnly()
				obsActive := !controlling
				if controlling {
					obsTip = tx.RemoteDesktopRelease()
				} else {
					obsTip = tx.RemoteDesktopAcquire()
				}
				capsuleBtn("rd-mob-bar-mode", obsIcon, obsTip, obsActive, st.busy || st.sessionID == "", func() {
					playTouchHapticSelection(c)
					if controlling {
						a.remoteDesktopReleaseControl()
					} else {
						a.remoteDesktopAcquireControl()
					}
				})
			}

			// Fit <-> 1:1 Actual Size toggle.
			scaleIcon := rdScaleActualIcon
			scaleTip := tx.RemoteDesktopActualSize()
			if st.zoom > 1.01 {
				scaleIcon = rdScaleFitIcon
				scaleTip = tx.RemoteDesktopFitWindow()
			}
			capsuleBtn("rd-mob-bar-scale", scaleIcon, scaleTip, st.zoom > 1.01, false, func() {
				playTouchHapticSelection(c)
				a.remoteDesktopToggleScale()
			})

			// Soft keyboard toggle.
			if st.target.Kind == "display" {
				capsuleBtn("rd-mobile-keyboard", rdKeyboardIcon, tx.RemoteDesktopKeyboard(), st.keyboardOpen, !controlling, func() {
					playTouchHapticSelection(c)
					st.keyboardOpen = !st.keyboardOpen
					if st.keyboardOpen {
						st.mobileSheetOpen = false
						st.mobileToolbarExpanded = false
						if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
							_ = st.svc.SetKeyboardVisible(true)
						} else {
							st.kbPendingFocus = true
							st.kbFocusBind = true
						}
					} else {
						st.kbFocusBind = false
						if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
							_ = st.svc.SetKeyboardVisible(false)
						} else {
							a.blurFocusedInputs(c)
						}
					}
					a.invalidateAllWindows()
				})
			}

			// Quick Clipboard push/sync.
			capsuleBtn("rd-mob-bar-clip", rdClipboardIcon, tx.RemoteDesktopClipboard(), false, !controlling, func() {
				playTouchHapticLight(c)
				a.remoteDesktopSyncClipboardToHost()
			})
		})

		// 3. Standalone More / Control Sheet circle button ([⋯]).
		more := ui.ButtonBase(c.Key("rd-mobile-more")).Size(40, 40).Radius(20).Center().Shrink(0).
			Background(glassBg).Border(0.5, glassBorder).Shadow(0, 8, 22, 0, glassShadow).
			Label(tx.RemoteDesktopMoreControls()).AccessSelected(st.mobileSheetOpen)
		more.Children(func() { rdMoreIcon.standardView(c, ch.fgPrimary) })
		more.OnClick(func() {
			playTouchHapticSelection(c)
			st.mobileSheetOpen = !st.mobileSheetOpen
			a.invalidateAllWindows()
		})
	}

	switch dockMode {
	case rdDockLeft:
		// Docked vertically inside the left black letterbox — zero overlap on picture!
		dockLeft := max(float32(8), safeLeft+(letterX-safeLeft-40)/2)
		ui.Column(c.Key("rd-mobile-dock-left")).Absolute().Left(dockLeft).Top(max(12, safeTop+8)).Bottom(12).
			Justify(ui.Center).AlignItems(ui.Center).Gap(10).Children(func() {
			renderSegmentedBar(true)
		})

	case rdDockTop:
		// Docked horizontally inside the top black letterbox (iPhone Portrait!) — zero overlap on picture!
		barTop := max(float32(10), safeTop+6)
		if letterY-barTop >= 88 {
			barTop = safeTop + (letterY-safeTop-68)/2
		}
		ui.Column(c.Key("rd-mobile-dock-top")).Absolute().Top(barTop).Left(max(8, safeLeft+8)).Right(max(8, safeRight+8)).
			AlignItems(ui.Center).Gap(8).Children(func() {
			// Subtle centered host & live badge above the glass capsule bar.
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dotColor).Shrink(0)
				ui.Text(c, hostLabel).FontSize(12).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().MaxWidth(170).Ellipsis("…")
				if meta := a.remoteDesktopTelemetrySummary(tx); meta != "" && st.phase == remoteDesktopStreaming {
					ui.Text(c, "· "+meta).FontSize(11).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				renderSegmentedBar(false)
			})
		})

	default:
		// Edge-to-edge video (Landscape / Zoomed): open-screen-sharing's iconic
		// 34x14pt translucent chevron pull-handle (88x44pt hit area) at top-center!
		if !st.mobileToolbarExpanded {
			pullTop := max(float32(0), safeTop)
			ui.Row(c.Key("rd-mobile-pull-row")).Absolute().Top(pullTop).Left(0).Right(0).Justify(ui.Center).Children(func() {
				handle := ui.ButtonBase(c.Key("rd-mobile-pull-handle")).Size(88, 44).
					AlignItems(ui.Center).Justify(ui.Start).Padding(4, 0, 0, 0).
					Label(tx.RemoteDesktopExpandHUD())
				handle.Children(func() {
					ui.Row(c).Size(44, 16).Radius(8).Center().Gap(4).
						Background(ui.RGBA(20, 23, 32, 0.72)).Border(0.5, ui.RGBA(255, 255, 255, 0.20)).
						Shadow(0, 3, 10, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(dotColor)
						rdChevronDownIcon.standardView(c, ui.RGBA(255, 255, 255, 0.85))
					})
				})
				handle.OnClick(func() {
					playTouchHapticSelection(c)
					st.mobileToolbarExpanded = true
					a.invalidateAllWindows()
				})
			})
			return
		}
		// Expanded floating glass toolbar over edge-to-edge video + compact collapse chevron.
		pillTop := max(float32(8), safeTop+6)
		ui.Column(c.Key("rd-mobile-overlay-bar")).Absolute().Top(pillTop).Left(max(8, safeLeft+8)).Right(max(8, safeRight+8)).
			AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				renderSegmentedBar(false)
			})
			colBtn := ui.ButtonBase(c.Key("rd-mobile-toolbar-collapse")).Size(44, 18).Radius(9).Center().
				Background(ui.RGBA(20, 23, 32, 0.76)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
				Label(tx.RemoteDesktopCollapseHUD())
			colBtn.Children(func() { rdChevronUpIcon.standardView(c, ch.fgMuted) })
			colBtn.OnClick(func() {
				playTouchHapticSelection(c)
				st.mobileToolbarExpanded = false
				a.invalidateAllWindows()
			})
		})
	}
}

func (a *app) renderMobileControlSheet(c *ui.Context, ch rdChromePalette, tx locales.Messages, safeBottom float32) {
	st := a.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	ui.Box(c.Key("rd-mobile-sheet-backdrop")).Absolute().Fill().
		Background(ui.RGBA(0, 0, 0, 0.45)).Justify(ui.End).AlignItems(ui.Stretch).
		OnClick(func() {
			st.mobileSheetOpen = false
			a.invalidateAllWindows()
		}).Children(func() {
		sheet := ui.Column(c.Key("rd-mobile-sheet")).FillWidth().MaxHeightPercent(78).
			Padding(12, 16, max(16, safeBottom+12), 16).Gap(14).
			Radius(22, 22, 0, 0).Background(ch.popBg).
			BorderWidth(1, 0, 0, 0).BorderColor(ch.popBorder).
			Shadow(0, -12, 36, 0, ui.RGBA(0, 0, 0, 0.6))
		// Stop backdrop tap from closing when tapping inside the sheet.
		sheet.OnClick(func() {})
		sheet.Children(func() {
			// Grabber + live telemetry header.
			ui.Box(c).FillWidth().Center().Children(func() {
				ui.Box(c).Size(36, 4).Radius(2).Background(ui.RGBA(255, 255, 255, 0.22))
			})
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				wsRemoteDesktopIcon.standardView(c, ch.accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, st.label).FontSize(15).FontWeight(600).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					sub := a.remoteDesktopRouteSummary(tx)
					if meta := a.remoteDesktopTelemetrySummary(tx); meta != "" {
						sub += " · " + meta
					}
					ui.Text(c, sub).FontSize(11.5).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine().Ellipsis("…")
				})
				cls := ui.ButtonBase(c.Key("rd-mobile-sheet-close")).Size(34, 34).Radius(17).Center().
					Background(ch.pillBg).Label(tx.RemoteDesktopClose())
				cls.Children(func() { closeIcon.standardView(c, ch.fgPrimary) })
				cls.OnClick(func() {
					st.mobileSheetOpen = false
					a.invalidateAllWindows()
				})
			})

			ui.Scroll(c.Key("rd-mobile-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Gap(14).Children(func() {
					// 1. Interaction Mode Segmented Control (Trackpad | Direct | View-only).
					if st.target.Kind == "display" {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteDesktopControlMode()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
								a.rdMobileSegment(c, "rd-mode-trackpad", ch, tx.RemoteDesktopTrackpad(), controlling && st.trackpadMode, func() {
									st.trackpadMode = true
									if st.leaseID == "" {
										a.remoteDesktopAcquireControl()
									}
									a.invalidateAllWindows()
								})
								a.rdMobileSegment(c, "rd-mode-direct", ch, tx.RemoteDesktopDirectTouch(), controlling && !st.trackpadMode, func() {
									st.trackpadMode = false
									if st.leaseID == "" {
										a.remoteDesktopAcquireControl()
									}
									a.invalidateAllWindows()
								})
								a.rdMobileSegment(c, "rd-mode-view", ch, tx.RemoteDesktopViewOnly(), st.leaseID == "", func() {
									if st.leaseID != "" {
										a.remoteDesktopReleaseControl()
									}
									a.invalidateAllWindows()
								})
							})
							hint := tx.RemoteDesktopTouchHintDirect()
							if st.trackpadMode {
								hint = tx.RemoteDesktopTouchHintTrackpad()
							}
							ui.Text(c, hint).FontSize(11).TextColor(ch.fgFaint)
						})
					}

					// 2. Quality Segmented Control.
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, tx.RemoteDesktopQualityLabel()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
						ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
							a.rdMobileSegment(c, "rd-mq-high", ch, tx.RemoteDesktopQualityHigh(), st.quality == rdQualityHigh || st.quality == "", func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSetQuality(rdQualityHigh)
							})
							a.rdMobileSegment(c, "rd-mq-bal", ch, tx.RemoteDesktopQualityBalanced(), st.quality == rdQualityBalanced, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSetQuality(rdQualityBalanced)
							})
							a.rdMobileSegment(c, "rd-mq-low", ch, tx.RemoteDesktopQualityLow(), st.quality == rdQualityLow, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSetQuality(rdQualityLow)
							})
						})
					})

					// 2b. Pointer Size Segmented Control (1x / 1.5x / 2x) for small mobile screens.
					if st.target.Kind == "display" {
						cScale := remoteDesktopEffectiveCursorScale(st.cursorScale)
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteDesktopCursorScale()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							ui.Row(c).FillWidth().Padding(3).Gap(3).Radius(12).Background(ch.pillBg).Children(func() {
								a.rdMobileSegment(c, "rd-mc-1x", ch, "1×", cScale < 1.25, func() {
									a.remoteDesktopSetCursorScale(1.0)
								})
								a.rdMobileSegment(c, "rd-mc-15x", ch, "1.5×", cScale >= 1.25 && cScale < 1.75, func() {
									a.remoteDesktopSetCursorScale(1.5)
								})
								a.rdMobileSegment(c, "rd-mc-2x", ch, "2×", cScale >= 1.75, func() {
									a.remoteDesktopSetCursorScale(2.0)
								})
							})
						})
					}

					// 3. Screens & Windows list.
					if len(st.displays) > 0 || len(st.windows) > 0 {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteDesktopDisplays()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							if st.status.RemoteDesktopControl && st.status.AccessibilityReady {
								vdLabel := tx.RemoteDesktopVirtualDisplay()
								vdSub := ""
								if st.virtualDisplayOn {
									vdLabel = tx.RemoteDesktopVirtualDisplayOff()
									if st.virtualDisplayW > 0 && st.virtualDisplayH > 0 {
										vdSub = fmt.Sprintf("%d×%d", st.virtualDisplayW, st.virtualDisplayH)
									}
								}
								a.rdTargetRow(c, "rd-m-virtual-display", ch, vdLabel, vdSub, st.virtualDisplayOn, st.busy, func() {
									st.mobileSheetOpen = false
									a.remoteDesktopToggleVirtualDisplay()
								})
							}
							for _, d := range st.displays {
								disp := d
								name := disp.Name
								if name == "" {
									name = tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(disp.ID), 10))
								}
								sub := ""
								if disp.Width > 0 && disp.Height > 0 {
									sub = fmt.Sprintf("%d×%d", disp.Width, disp.Height)
								}
								selected := st.target.Kind == "display" && st.target.DisplayID == disp.ID
								a.rdTargetRow(c, "remote-desktop-display-"+itoa(uint64(disp.ID)), ch, name, sub, selected, st.busy, func() {
									st.mobileSheetOpen = false
									a.startRemoteDesktopTarget(kongd.HostCapTarget{Kind: "display", DisplayID: disp.ID}, false)
								})
							}
							if len(st.windows) > 0 {
								ui.Text(c, tx.RemoteDesktopWindows()+" · "+tx.RemoteDesktopViewOnly()).Margin(6, 0, 0, 0).FontSize(11).FontWeight(600).TextColor(ch.fgFaint)
								for _, w := range st.windows {
									win := w
									name := remoteDesktopWindowLabel(win, tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(win.ID), 10)))
									selected := st.target.Kind == "window" && st.target.WindowID == win.ID
									a.rdTargetRow(c, "remote-desktop-window-"+itoa(uint64(win.ID)), ch, name, "", selected, st.busy, func() {
										st.mobileSheetOpen = false
										a.startRemoteDesktopTarget(kongd.HostCapTarget{Kind: "window", WindowID: win.ID, PID: win.PID}, false)
									})
								}
							}
						})
					}

					// 3b. Resolution selector when viewing a display under control.
					if st.target.Kind == "display" && len(st.displayModes) > 0 && controlling {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
								ui.Text(c, tx.RemoteDesktopResolution()).Grow(1).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
								rst := ui.ButtonBase(c.Key("rd-m-res-reset")).Padding(4, 8).Radius(6).Label(tx.RemoteDesktopResolutionReset())
								rst.Children(func() {
									ui.Text(c, tx.RemoteDesktopResolutionReset()).FontSize(11).TextColor(ch.accent).SingleLine()
								})
								rst.OnClick(func() {
									st.mobileSheetOpen = false
									a.remoteDesktopRestoreDisplayModes()
								})
							})
							for idx, m := range st.displayModes {
								mode := m
								lbl := fmt.Sprintf("%d × %d", mode.Width, mode.Height)
								sub := ""
								if mode.HiDPI {
									sub = "HiDPI"
								}
								a.rdTargetRow(c, fmt.Sprintf("rd-m-res-%d", idx), ch, lbl, sub, mode.Current, st.busy, func() {
									st.mobileSheetOpen = false
									a.remoteDesktopSetDisplayMode(st.target.DisplayID, mode.Width, mode.Height, mode.HiDPI)
								})
							}
						})
					}

					// 3c. Quick Input custom macros (1-tap typing).
					if len(a.prefs.RemoteDesktop.QuickInputs) > 0 && controlling {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteDesktopQuickInput()).FontSize(11.5).FontWeight(600).TextColor(ch.fgMuted)
							ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
								for _, qi := range a.prefs.RemoteDesktop.QuickInputs {
									item := qi
									lbl := item.Label
									if lbl == "" {
										lbl = item.Text
									}
									chip := ui.ButtonBase(c.Key("rd-m-qi-"+item.ID)).Height(34).Padding(0, 12).Radius(17).
										Background(ch.pillBg).Border(0.5, ch.pillBorder).Center().Label(lbl)
									chip.Children(func() {
										ui.Text(c, lbl).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine().MaxWidth(160).Ellipsis("…")
									})
									chip.OnClick(func() {
										playTouchHapticLight(c)
										st.mobileSheetOpen = false
										a.remoteDesktopDispatchVirtualText(item.Text)
									})
								}
							})
						})
					}

					// 4. 2-Column 44pt Quick Action Tiles.
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						if st.target.Kind == "display" {
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								auIc := rdAudioOffIcon
								auLbl := tx.RemoteDesktopAudioOff()
								if st.audioEnabled {
									auIc = rdAudioOnIcon
									auLbl = tx.RemoteDesktopAudioOn()
								}
								a.rdMobileActionTile(c, "rd-m-audio", ch, auIc, auLbl, false, func() {
									a.remoteDesktopToggleAudio()
								})
								a.rdMobileActionTile(c, "rd-m-hdr", ch, rdHDRIcon, tx.RemoteDesktopHDR(), false, func() {
									st.mobileSheetOpen = false
									a.remoteDesktopToggleHDR()
								})
							})
							ui.Row(c).FillWidth().Gap(8).Children(func() {
								a.rdMobileActionTile(c, "rd-m-chroma444", ch, rdChroma444Icon, tx.RemoteDesktopChroma444(), false, func() {
									st.mobileSheetOpen = false
									a.remoteDesktopToggleChroma444()
								})
								if runtime.GOOS == "ios" {
									pipLbl := tx.RemoteDesktopPiP()
									if st.pipActive {
										pipLbl = tx.RemoteDesktopPiPActive()
									}
									a.rdMobileActionTile(c, "rd-m-pip", ch, rdPiPIcon, pipLbl, st.phase != remoteDesktopStreaming, func() {
										st.mobileSheetOpen = false
										a.remoteDesktopStartPiP()
									})
								}
							})
						}
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							a.rdMobileActionTile(c, "remote-desktop-sync-clipboard", ch, rdClipboardIcon, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSyncClipboardToHost()
							})
							a.rdMobileActionTile(c, "rd-mobile-pull-clip", ch, rdClipboardIcon, tx.RemoteDesktopPullClipboard(), st.stream == nil, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopPullClipboardFromHost()
							})
						})
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							a.rdMobileActionTile(c, "rd-m-spotlight", ch, rdCommandIcon, tx.RemoteDesktopCmdSpotlight(), !controlling, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSendKeyTap("space", "cmd")
							})
							a.rdMobileActionTile(c, "rd-m-lock", ch, rdLockIcon, tx.RemoteDesktopCmdLockScreen(), !controlling, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopSendKeyTap("q", "ctrl", "cmd")
							})
						})
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							a.rdMobileActionTile(c, "rd-m-zoom-mode", ch, rdZoomInIcon, tx.RemoteDesktopZoomMode(), false, func() {
								st.zoomMode = !st.zoomMode
								st.mobileSheetOpen = false
								a.syncRemoteDesktopNativeInteraction()
								a.invalidateAllWindows()
							})
							a.rdMobileActionTile(c, "rd-m-debug", ch, rdGaugeIcon, tx.RemoteDesktopDebugPanel(), false, func() {
								st.showDebugHUD = !st.showDebugHUD
								st.mobileSheetOpen = false
								a.invalidateAllWindows()
							})
						})
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							scaleLbl := tx.RemoteDesktopActualSize()
							scaleIc := rdScaleActualIcon
							if st.zoom > 1.01 {
								scaleLbl = tx.RemoteDesktopFitWindow()
								scaleIc = rdScaleFitIcon
							}
							a.rdMobileActionTile(c, "rd-m-scale", ch, scaleIc, scaleLbl, false, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopToggleScale()
							})
							a.rdMobileActionTile(c, "remote-desktop-snapshot", ch, rdTargetIcon, tx.RemoteDesktopSnapshot(), st.busy, func() {
								st.mobileSheetOpen = false
								a.startRemoteDesktopTarget(st.target, true)
							})
						})
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							a.rdMobileActionTile(c, "rd-m-reconnect", ch, refreshIcon, tx.RemoteDesktopReconnect(), false, func() {
								st.mobileSheetOpen = false
								a.remoteDesktopRetryConnect()
							})
						})
					})
				})
			})
		})
	})
}

func (a *app) rdMobileSegment(c *ui.Context, key string, ch rdChromePalette, label string, active bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(36).Radius(9).Center().Label(label).AccessSelected(active)
	fg := ch.fgMuted
	if active {
		btn.Background(ch.accent)
		fg = ui.Hex("#FFFFFF")
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(600).TextColor(fg).SingleLine()
	})
	btn.OnClick(onClick)
}

func (a *app) rdMobileActionTile(c *ui.Context, key string, ch rdChromePalette, icon iconRef, label string, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(44).Padding(0, 14).Radius(12).
		Background(ch.pillBg).Border(0.5, ch.pillBorder).AlignItems(ui.Center).Justify(ui.Start).
		Label(label).Disabled(disabled)
	fg := ch.fgPrimary
	if disabled {
		fg = ch.fgFaint
	} else if btn.Pressed() {
		btn.Background(ch.pillHover)
	}
	btn.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			icon.standardView(c, fg).Shrink(0)
			ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
		})
	})
	btn.OnClick(onClick)
}

func (a *app) remoteDesktopMobileShortcutBar(c *ui.Context, ch rdChromePalette, tx locales.Messages) {
	st := a.remoteDesktopState()
	if st.modifiers == nil {
		st.modifiers = map[string]bool{}
	}
	refocusKB := func() {
		if st.keyboardOpen {
			st.kbFocusBind = true
			st.kbHandle.Focus(c)
		}
	}
	glassBg := ui.RGBA(26, 29, 41, 0.90)
	glassBorder := ui.RGBA(255, 255, 255, 0.16)

	ui.Column(c.Key("rd-mobile-kb-wrap")).FillWidth().Shrink(0).
		Background(ui.RGBA(12, 14, 20, 0.94)).BorderWidth(0.5, 0, 0, 0).BorderColor(ch.pillBorder).
		Padding(5, 0, 5, 0).Gap(5).Children(func() {
		// Optional expandable F1–F12 glass capsule row.
		if st.fnKeysOpen {
			ui.ScrollHorizontal(c.Key("rd-mobile-fn-bar")).FillWidth().Height(36).Children(func() {
				ui.Row(c).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Height(34).Padding(2, 5).Gap(2).Radius(17).AlignItems(ui.Center).
						Background(glassBg).Border(0.5, glassBorder).Children(func() {
						for i := 1; i <= 12; i++ {
							fnIdx := i
							lbl := fmt.Sprintf("F%d", fnIdx)
							key := fmt.Sprintf("f%d", fnIdx)
							btn := ui.ButtonBase(c.Key("rd-kb-fn-"+lbl)).MinWidth(34).Height(28).Padding(0, 8).Radius(14).
								Center().Shrink(0).KeepFocus().Label(lbl)
							if btn.Pressed() {
								btn.Background(ch.pillHover)
							}
							btn.Children(func() {
								ui.Text(c, lbl).FontSize(11.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
							})
							btn.OnClick(func() {
								playTouchHapticLight(c)
								a.remoteDesktopSendKeyTap(key)
								refocusKB()
							})
						}
					})
				})
			})
		}

		// Main 4-group frosted glass-capsule Keyboard Accessory Bar (open-screen-sharing style).
		ui.ScrollHorizontal(c.Key("rd-mobile-kb-bar")).FillWidth().Height(44).Children(func() {
			ui.Row(c).Padding(0, 10).Gap(9).AlignItems(ui.Center).Children(func() {
				renderCapBtn := func(key, label string, minW float32, active, locked bool, onClick func()) {
					btn := ui.ButtonBase(c.Key(key)).MinWidth(minW).Height(34).Padding(0, 9).Radius(17).
						Center().Shrink(0).KeepFocus().Label(label).AccessSelected(active)
					fg := ch.fgPrimary
					if active {
						btn.Background(ch.accent)
						fg = ui.Hex("#FFFFFF")
					} else if btn.Pressed() {
						btn.Background(ch.pillHover)
					}
					btn.Children(func() {
						ui.Column(c).AlignItems(ui.Center).Gap(1.5).Children(func() {
							ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
							if locked {
								// Crisp white underline indicator bar for double-tap locked modifier!
								ui.Box(c).Size(12, 2).Radius(1).Background(ui.Hex("#FFFFFF"))
							}
						})
					})
					btn.OnClick(onClick)
				}

				// Capsule 1: Esc + Tab + 3-state Modifiers (⌃ ⌥ ⇧ ⌘).
				ui.Row(c.Key("rd-kb-cap-mods")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					renderCapBtn("remote-desktop-tap-esc", tx.RemoteDesktopKeyEsc(), 38, false, false, func() {
						playTouchHapticLight(c)
						a.remoteDesktopSendKeyTap("escape")
						refocusKB()
					})
					renderCapBtn("remote-desktop-tap-tab", tx.RemoteDesktopKeyTab(), 36, false, false, func() {
						playTouchHapticLight(c)
						a.remoteDesktopSendKeyTap("tab")
						refocusKB()
					})
					for _, m := range []struct{ id, key, symbol string }{
						{"ctrl", "control", "⌃"},
						{"alt", "alt", "⌥"},
						{"shift", "shift", "⇧"},
						{"cmd", "command", "⌘"},
					} {
						mod := m
						active := st.modifiers[mod.id]
						locked := st.modLocked[mod.id]
						btn := ui.ButtonBase(c.Key("remote-desktop-mod-"+mod.id)).MinWidth(34).Height(34).Padding(0, 9).Radius(17).
							Center().Shrink(0).KeepFocus().Label(mod.symbol).AccessSelected(active)
						fg := ch.fgPrimary
						if active {
							btn.Background(ch.accent)
							fg = ui.Hex("#FFFFFF")
						} else if btn.Pressed() {
							btn.Background(ch.pillHover)
						}
						btn.Children(func() {
							ui.Column(c).AlignItems(ui.Center).Gap(1.5).Children(func() {
								ui.Text(c, mod.symbol).FontSize(12.5).FontWeight(500).TextColor(fg).SingleLine()
								if locked {
									ui.Box(c).Size(12, 2).Radius(1).Background(ui.Hex("#FFFFFF"))
								}
							})
						})
						btn.HandleInput(func(ev ui.InputEvent) bool {
							switch ev.Kind {
							case ui.InputPointerDown:
								playTouchHapticSelection(c)
								a.remoteDesktopModifierPressDown(mod.id, mod.key, ev.Time)
								refocusKB()
								a.invalidateAllWindows()
								return true
							case ui.InputPointerUp:
								a.remoteDesktopModifierPressUp(mod.id, mod.key, ev.Time)
								refocusKB()
								a.invalidateAllWindows()
								return true
							}
							return false
						})
						// Keep OnClick wired for keyboard/accessibility/ui.Tester activation.
						btn.OnClick(func() {
							if _, pending := st.modHoldStart[mod.id]; pending {
								return
							}
							playTouchHapticSelection(c)
							a.remoteDesktopTapModifier(mod.id, mod.key, time.Now())
							refocusKB()
							a.invalidateAllWindows()
						})
					}
				})

				// Capsule 2: Arrow keys (◀ ▲ ▼ ▶).
				ui.Row(c.Key("rd-kb-cap-arrows")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					for _, ar := range []struct{ id, lbl, key string }{
						{"left", "◀", "arrowleft"},
						{"up", "▲", "arrowup"},
						{"down", "▼", "arrowdown"},
						{"right", "▶", "arrowright"},
					} {
						arrow := ar
						renderCapBtn("rd-kb-"+arrow.id, arrow.lbl, 32, false, false, func() {
							playTouchHapticLight(c)
							a.remoteDesktopSendKeyTap(arrow.key)
							refocusKB()
						})
					}
				})

				// Capsule 3: Quick Mac shortcuts + Fn toggle.
				ui.Row(c.Key("rd-kb-cap-quick")).Height(40).Padding(3, 5).Gap(2).Radius(20).
					AlignItems(ui.Center).Background(glassBg).Border(0.5, glassBorder).Children(func() {
					for _, sc := range []struct {
						id, lbl, key string
						mods         []string
					}{
						{"cmd-space", "⌘Space", "space", []string{"cmd"}},
						{"cmd-tab", "⌘Tab", "tab", []string{"cmd"}},
						{"cmd-c", "⌘C", "c", []string{"cmd"}},
						{"cmd-v", "⌘V", "v", []string{"cmd"}},
						{"cmd-z", "⌘Z", "z", []string{"cmd"}},
						{"cmd-w", "⌘W", "w", []string{"cmd"}},
					} {
						item := sc
						renderCapBtn("rd-kb-"+item.id, item.lbl, 40, false, false, func() {
							playTouchHapticLight(c)
							a.remoteDesktopSendKeyTap(item.key, item.mods...)
							refocusKB()
						})
					}
					renderCapBtn("rd-kb-fn-toggle", "Fn", 36, st.fnKeysOpen, false, func() {
						playTouchHapticSelection(c)
						st.fnKeysOpen = !st.fnKeysOpen
						refocusKB()
						a.invalidateAllWindows()
					})
				})

				// Capsule 4: Dismiss keyboard button.
				dis := ui.ButtonBase(c.Key("rd-kb-dismiss")).Size(40, 40).Radius(20).Center().Shrink(0).
					Background(glassBg).Border(0.5, glassBorder).Label(tx.RemoteDesktopHideKeyboard())
				dis.Children(func() { rdKeyboardHideIcon.standardView(c, ch.fgPrimary) })
				dis.OnClick(func() {
					st.keyboardOpen = false
					st.fnKeysOpen = false
					st.kbFocusBind = false
					if runtime.GOOS == "ios" && st.svc != nil && st.codec.IsVideo() {
						_ = st.svc.SetKeyboardVisible(false)
					} else {
						a.blurFocusedInputs(c)
					}
					a.invalidateAllWindows()
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Input Event Routing (Desktop 1:1 Pointer/Keyboard + Mobile Trackpad/Direct)
// ---------------------------------------------------------------------------

func remoteDesktopButtonName(btn int) string {
	switch btn {
	case 1:
		return "right"
	case 2:
		return "middle"
	default:
		return "left"
	}
}

func (a *app) remoteDesktopInput(ev ui.InputEvent, view ui.Rect) bool {
	st := a.remoteDesktopState()
	if st.phase != remoteDesktopStreaming || st.stream == nil {
		return false
	}
	controlling := st.leaseID != ""
	displayID := st.target.DisplayID
	zoom := st.zoom
	if zoom < 1 {
		zoom = 1
	}

	switch ev.Kind {
	case ui.InputZoom:
		if view.W <= 0 || view.H <= 0 || ev.Scale <= 0 {
			return false
		}
		nextZoom := zoom * float64(ev.Scale)
		if nextZoom < 1 {
			nextZoom = 1
		} else if nextZoom > 4 {
			nextZoom = 4
		}
		cx := float64(view.W) / 2
		cy := float64(view.H) / 2
		relX := (float64(ev.X) - cx) / float64(view.W)
		relY := (float64(ev.Y) - cy) / float64(view.H)
		ratio := nextZoom / zoom
		nextPanX := relX - (relX-st.panX)*ratio
		nextPanY := relY - (relY-st.panY)*ratio
		a.remoteDesktopSetViewport(nextZoom, nextPanX, nextPanY)
		a.invalidateAllWindows()
		return true

	case ui.InputPointerDown:
		if !controlling || st.target.Kind != "display" {
			return false
		}
		if st.trackpadMode {
			st.pressActive = true
			st.pressTouch = true
			st.pressX, st.pressY = ev.X, ev.Y
			st.lastDragX, st.lastDragY = ev.X, ev.Y
			st.pressAt = ev.Time
			st.pressDragged = false
			if !ev.Time.IsZero() && !st.lastTapAt.IsZero() && ev.Time.Sub(st.lastTapAt) <= 300*time.Millisecond {
				st.trackpadDrag = true
				st.lastClickAt = time.Now()
				a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
					Kind: "mouse_down", DisplayID: displayID,
					X: st.cursorNX, Y: st.cursorNY, Button: "left", Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
				}})
				a.invalidateAllWindows()
			}
			return true
		}
		if ev.Button < 0 || ev.Button > 2 {
			return false
		}
		x, y, ok := remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY)
		if !ok {
			return false
		}
		btn := remoteDesktopButtonName(ev.Button)
		clicks := ev.Clicks
		if clicks < 1 {
			clicks = 1
		}
		st.pressActive = true
		st.pressButton = btn
		st.pressClicks = clicks
		st.pressTouch = ev.Pointer == ui.PointerTouch
		st.pressX, st.pressY = ev.X, ev.Y
		st.lastDragX, st.lastDragY = ev.X, ev.Y
		st.pressNX, st.pressNY = x, y
		st.cursorNX, st.cursorNY = x, y
		st.pressAt = ev.Time
		st.pressDragged = false
		if !st.pressTouch {
			a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
				Kind: "mouse_down", DisplayID: displayID,
				X: x, Y: y, Button: btn, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
		}
		return true

	case ui.InputPointerMove:
		if !controlling || st.target.Kind != "display" {
			return false
		}
		if st.trackpadMode {
			if !st.pressActive {
				return false
			}
			dx := float64(ev.X - st.lastDragX)
			dy := float64(ev.Y - st.lastDragY)
			st.lastDragX, st.lastDragY = ev.X, ev.Y
			if !st.pressDragged && (absF(ev.X-st.pressX) > remoteDesktopPressSlop || absF(ev.Y-st.pressY) > remoteDesktopPressSlop) {
				st.pressDragged = true
			}
			if !st.pressDragged || view.W <= 0 || view.H <= 0 {
				return true
			}
			// Gentle macOS-like acceleration curve so slow moves are pixel-accurate
			// and fast flicks cross the full Retina screen in one swipe.
			speed := absF(float32(dx)) + absF(float32(dy))
			gain := 1.25
			if speed > 14 {
				gain = 1.95
			} else if speed > 6 {
				gain = 1.55
			}
			accel := gain / zoom
			st.cursorNX = remoteDesktopClamp01(st.cursorNX + (dx/float64(view.W))*accel)
			st.cursorNY = remoteDesktopClamp01(st.cursorNY + (dy/float64(view.H))*accel)
			a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
				Kind: "mouse_move", DisplayID: displayID,
				X: st.cursorNX, Y: st.cursorNY,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			a.invalidateAllWindows()
			return true
		}
		if !st.pressActive {
			if ev.Pointer == ui.PointerTouch {
				return false
			}
			now := time.Now()
			if now.Sub(st.lastHoverAt) < 16*time.Millisecond {
				return true
			}
			x, y, ok := remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY)
			if !ok {
				return false
			}
			st.lastHoverAt = now
			st.cursorNX, st.cursorNY = x, y
			a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
				Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		if st.pressTouch {
			deltaX := ev.X - st.pressX
			deltaY := ev.Y - st.pressY
			if !st.pressDragged && (absF(deltaX) > remoteDesktopPressSlop || absF(deltaY) > remoteDesktopPressSlop) {
				st.pressDragged = true
				a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
					Kind: "mouse_down", DisplayID: displayID,
					X: st.pressNX, Y: st.pressNY, Button: "left", Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
				}})
			}
			if st.pressDragged {
				if x, y, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY); ok {
					st.cursorNX, st.cursorNY = x, y
					a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
						Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
						Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
					}})
				}
			}
			return true
		}
		if x, y, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY); ok {
			st.cursorNX, st.cursorNY = x, y
			a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
				Kind: "mouse_move", DisplayID: displayID, X: x, Y: y,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
		}
		return true

	case ui.InputPointerUp:
		if !controlling || !st.pressActive {
			return false
		}
		st.pressActive = false
		if st.trackpadMode {
			if st.trackpadDrag {
				st.trackpadDrag = false
				a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
					Kind: "mouse_up", DisplayID: displayID,
					X: st.cursorNX, Y: st.cursorNY, Button: "left", Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
				}})
				return true
			}
			if st.pressDragged {
				st.pressDragged = false
				return true
			}
			button := "left"
			if !ev.Time.IsZero() && ev.Time.Sub(st.pressAt) >= remoteDesktopLongPress {
				button = "right"
			}
			st.lastTapAt = ev.Time
			st.lastClickAt = time.Now()
			a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{
				{Kind: "mouse_down", DisplayID: displayID, X: st.cursorNX, Y: st.cursorNY, Button: button, Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
				{Kind: "mouse_up", DisplayID: displayID, X: st.cursorNX, Y: st.cursorNY, Button: button, Clicks: 1,
					Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
			})
			a.invalidateAllWindows()
			return true
		}
		if !st.pressTouch {
			x, y := st.pressNX, st.pressNY
			if px, py, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY); ok {
				x, y = px, py
			}
			btn := st.pressButton
			if btn == "" {
				btn = "left"
			}
			clicks := st.pressClicks
			if clicks < 1 {
				clicks = 1
			}
			a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
				Kind: "mouse_up", DisplayID: displayID, X: x, Y: y, Button: btn, Clicks: clicks,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		if st.pressDragged {
			st.pressDragged = false
			x, y := st.pressNX, st.pressNY
			if px, py, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY); ok {
				x, y = px, py
			}
			a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
				Kind: "mouse_up", DisplayID: displayID, X: x, Y: y, Button: "left", Clicks: 1,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
			}})
			return true
		}
		button := "left"
		if !ev.Time.IsZero() && ev.Time.Sub(st.pressAt) >= remoteDesktopLongPress {
			button = "right"
		}
		a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{
			{Kind: "mouse_down", DisplayID: displayID, X: st.pressNX, Y: st.pressNY, Button: button, Clicks: 1,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
			{Kind: "mouse_up", DisplayID: displayID, X: st.pressNX, Y: st.pressNY, Button: button, Clicks: 1,
				Modifiers: remoteDesktopEventModifiers(st, ev.Mods)},
		})
		return true

	case ui.InputScroll:
		if !controlling || st.target.Kind != "display" {
			if zoom > 1.01 && view.W > 0 && view.H > 0 {
				a.remoteDesktopSetViewport(zoom, st.panX+float64(ev.DX)/float64(view.W), st.panY+float64(ev.DY)/float64(view.H))
				a.invalidateAllWindows()
				return true
			}
			return false
		}
		var x, y float64
		if st.trackpadMode {
			x, y = st.cursorNX, st.cursorNY
		} else {
			var ok bool
			x, y, ok = remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, view, st.frameW, st.frameH, zoom, st.panX, st.panY)
			if !ok {
				return false
			}
		}
		scale := float64(10)
		if !ev.Precise {
			scale = 40
		}
		a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
			Kind: "scroll", DisplayID: displayID, X: x, Y: y,
			DeltaX: float64(ev.DX) * scale, DeltaY: float64(ev.DY) * scale,
			Modifiers: remoteDesktopEventModifiers(st, ev.Mods),
		}})
		return true

	case ui.InputText:
		if !controlling || st.target.Kind != "display" || ev.Text == "" {
			return false
		}
		if ev.Mods&(ui.Super|ui.Ctrl) != 0 || st.modifiers["cmd"] || st.modifiers["ctrl"] {
			return false
		}
		a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
			Kind: "text", DisplayID: displayID, Text: ev.Text,
		}})
		return true

	case ui.InputKeyDown, ui.InputKeyUp:
		if !controlling || st.target.Kind != "display" {
			return false
		}
		name := remoteDesktopKeyName(ev.Key)
		if name == "" {
			return false
		}
		mods := remoteDesktopEventModifiers(st, ev.Mods)
		hasCmd := false
		for _, m := range mods {
			if m == "cmd" {
				hasCmd = true
				break
			}
		}
		if ev.Kind == ui.InputKeyDown && hasCmd && name == "v" && !st.clipboardSyncDisabled {
			a.remoteDesktopSyncClipboardToHost()
		}
		kind := "key_down"
		if ev.Kind == ui.InputKeyUp {
			kind = "key_up"
		}
		a.sendRemoteDesktopInput([]kongd.HostCapInputEvent{{
			Kind: kind, DisplayID: displayID, Key: name,
			Modifiers: mods,
		}})
		if ev.Kind == ui.InputKeyUp && hasCmd && (name == "c" || name == "x") && !st.clipboardSyncDisabled {
			go func() {
				time.Sleep(150 * time.Millisecond)
				a.remoteDesktopPullClipboardFromHost()
			}()
		}
		return true
	}
	return false
}

func absF(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func itoa(v uint64) string {
	return strconv.FormatUint(v, 10)
}
