package browser

// A remote page is a web page that runs on another of the user's Macs. That
// Mac's Kong opens the page in its own browser, signed in with its own
// sign-ins, on Kong's virtual display, which no one sees there; this device
// only streams the display and sends back clicks, scrolling and keys, as
// remote desktop does.

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
)

// RemotePageHost is what remote pages need from the app.
type RemotePageHost interface {
	PostUIUpdate(fn func())
	InvalidateAllWindows()
	IsDesktopPlatform() bool
	// HostForServer returns the paired Mac behind a session's serverID.
	HostForServer(serverID string) (rec kongproto.HostRecord, label string, ok bool)
	// DialHost opens an encrypted control connection to rec.
	DialHost(ctx context.Context, rec kongproto.HostRecord) (*kongrpc.Client, error)
	// NewService makes the video decoder and native surface of one page.
	NewService() (remoteview.Service, error)
	ReadClipboard() string
	WriteClipboard(text string)
}

// RemotePageManager opens remote pages.
type RemotePageManager struct {
	host RemotePageHost
}

// NewRemotePageManager makes a RemotePageManager on host.
func NewRemotePageManager(host RemotePageHost) *RemotePageManager {
	return &RemotePageManager{host: host}
}

// Handles reports whether pages for serverID run on another Mac, and names it.
func (m *RemotePageManager) Handles(serverID string) (label string, ok bool) {
	if m == nil || m.host == nil {
		return "", false
	}
	_, label, ok = m.host.HostForServer(serverID)
	return label, ok
}

// RemotePageHooks tell the browser about a page's changes. They run on the UI thread.
type RemotePageHooks struct {
	// OnChange reports a new address, title or navigation state.
	OnChange func()
	// OnPopup gets an address the page opened in a new window.
	OnPopup func(rawURL string)
}

// Open starts showing rawURL on serverID's Mac. Call on the UI thread.
func (m *RemotePageManager) Open(serverID, rawURL string, hooks RemotePageHooks) *RemotePage {
	p := &RemotePage{
		host:     m.host,
		serverID: serverID,
		hooks:    hooks,
		wantURL:  rawURL,
		phase:    RemoteConnecting,
		state:    kongproto.BrowserHostPageState{URL: rawURL},
		openedAt: time.Now(),
	}
	if _, label, ok := m.host.HostForServer(serverID); ok {
		p.label = label
	}
	return p
}

// RemotePhase is where a page's connection stands.
type RemotePhase int

const (
	// RemoteConnecting means the page is opening or reconnecting.
	RemoteConnecting RemotePhase = iota
	// RemoteStreaming means the page is showing.
	RemoteStreaming
	// RemotePaused means the tab has been out of sight for a while, so the
	// stream stopped; it resumes when the tab shows again.
	RemotePaused
	// RemoteFailed means the page could not be shown; RemoteFailure says why.
	RemoteFailed
)

// RemoteFailure says why a page could not be shown.
type RemoteFailure int

const (
	RemoteFailNone RemoteFailure = iota
	// RemoteFailUnreachable means the Mac could not be reached.
	RemoteFailUnreachable
	// RemoteFailNeedsPairing means the Mac has not paired this device for
	// remote desktop.
	RemoteFailNeedsPairing
	// RemoteFailOutdated means Kong on the Mac cannot open pages for others.
	RemoteFailOutdated
	// RemoteFailAppClosed means Kong is not open on the Mac.
	RemoteFailAppClosed
	// RemoteFailScreenRecording means the Mac has not allowed Kong to record
	// its screen.
	RemoteFailScreenRecording
	// RemoteFailControl means the Mac does not let this device control it.
	RemoteFailControl
	// RemoteFailOther is any other error; Detail has the message.
	RemoteFailOther
)

// RemotePage is one remote page. Its fields belong to the UI thread; background
// work posts its results there and drops them once gen has moved on.
type RemotePage struct {
	host     RemotePageHost
	serverID string
	label    string
	hooks    RemotePageHooks

	phase    RemotePhase
	failure  RemoteFailure
	detail   string
	state    kongproto.BrowserHostPageState
	wantURL  string
	openedAt time.Time
	closed   bool
	// streamed is set once the page has shown, so a later reconnect keeps
	// the last picture up instead of a blank status.
	streamed           bool
	keyboardVisible    bool
	clipboardRequested bool

	// gen changes whenever the connection, capture or page is replaced.
	gen          uint64
	client       *kongrpc.Client
	pageID       string
	displayID    uint32
	displayW     int
	displayH     int
	sessionID    string
	leaseID      string
	acquiring    bool
	stream       *kongrpc.RemoteHostStream
	retries      int
	pollRunning  bool
	pendingNav   string
	pendingInput []kongproto.RemoteHostInputEvent

	svc         remoteview.Service
	surface     remoteview.Surface
	svcErr      error
	cursorShape string

	viewW, viewH float64
	sizeAt       time.Time
	sizeTimer    *time.Timer
	renderedAt   time.Time
	pauseTimer   *time.Timer
}

// RemotePage sizes on Kong's virtual display, in points.
const (
	minDisplaySide = 526
	maxDisplaySide = 3840
	// A tab out of sight this long stops streaming.
	pauseAfter = 20 * time.Second
	// The page follows the panel's size once it settles.
	resizeSettle = 500 * time.Millisecond
	// Without a size from the surface, the page opens at this size.
	fallbackSizeAfter = 1500 * time.Millisecond
	statePollEvery    = 700 * time.Millisecond
	// A tab not drawn for this long has been out of view.
	backInViewAfter = 300 * time.Millisecond
	maxRetries      = 3
)

// Label names the Mac the page runs on.
func (p *RemotePage) Label() string { return p.label }

// RemotePhase reports where the connection stands.
func (p *RemotePage) Phase() RemotePhase { return p.phase }

// RemoteFailure reports why the page could not be shown, and the error text.
func (p *RemotePage) Failure() (RemoteFailure, string) { return p.failure, p.detail }

// State is the page's last known address bar state.
func (p *RemotePage) State() kongproto.BrowserHostPageState { return p.state }

// Surface is the native view showing the page, nil until it exists.
func (p *RemotePage) Surface() remoteview.Surface { return p.surface }

// HasStreamed reports whether the page has shown at least once.
func (p *RemotePage) HasStreamed() bool { return p.streamed }

// ViewSized tells the page the size its tab has for it, in points, so it can
// open at that size before its surface is on screen to report it.
func (p *RemotePage) ViewSized(w, h float64) {
	if !p.closed {
		p.resizeTo(w, h)
	}
}

// Navigate loads rawURL in the page.
func (p *RemotePage) Navigate(rawURL string) {
	if p.closed {
		return
	}
	p.state.URL = rawURL
	p.state.Error = ""
	if p.pageID == "" {
		p.wantURL = rawURL
		if p.phase == RemoteFailed {
			p.Retry()
		}
		return
	}
	if p.client == nil {
		// Reconnecting: navigate once the page is back.
		p.pendingNav = rawURL
		return
	}
	p.command(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdNavigate, URL: rawURL})
}

// GoBack, GoForward and Reload act on the page.
func (p *RemotePage) GoBack() {
	p.command(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdBack})
}
func (p *RemotePage) GoForward() {
	p.command(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdForward})
}
func (p *RemotePage) Reload() {
	if p.phase == RemoteFailed {
		p.Retry()
		return
	}
	p.command(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdReload})
}

// Retry starts over after a failure.
func (p *RemotePage) Retry() {
	if p.closed {
		return
	}
	p.retries = 0
	p.failure, p.detail = RemoteFailNone, ""
	p.phase = RemoteConnecting
	p.start()
}

// Rendered tells the page its tab is on screen this frame: it starts or
// resumes streaming, and pauses once the tab has been out of sight a while.
func (p *RemotePage) Rendered() {
	if p.closed {
		return
	}
	now := time.Now()
	raise := p.needsRaise(now)
	p.renderedAt = now
	p.ensureService()
	if raise {
		p.command(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdPlace, DisplayID: p.displayID})
	}
	switch {
	case p.phase == RemotePaused:
		p.phase = RemoteConnecting
		p.start()
	case p.phase == RemoteConnecting && p.gen == 0:
		if p.viewW > 0 || time.Since(p.openedAt) > fallbackSizeAfter {
			p.start()
		} else {
			p.afterUI(fallbackSizeAfter, func() {
				if p.gen == 0 && p.phase == RemoteConnecting {
					p.start()
				}
			})
		}
	}
	if p.pauseTimer == nil {
		p.schedulePauseCheck()
	}
}

// needsRaise reports whether the tab is coming back into view while the page
// streams. Every page of one Mac fills the same virtual display, so the page
// must be raised over the others to be the one streamed.
func (p *RemotePage) needsRaise(now time.Time) bool {
	return p.phase == RemoteStreaming && p.displayID != 0 && now.Sub(p.renderedAt) > backInViewAfter
}

// Close ends the page here and on the Mac.
func (p *RemotePage) Close() {
	if p.closed {
		return
	}
	p.closed = true
	p.gen++
	if p.sizeTimer != nil {
		p.sizeTimer.Stop()
	}
	if p.pauseTimer != nil {
		p.pauseTimer.Stop()
	}
	client, pageID, sessionID, leaseID, stream := p.client, p.pageID, p.sessionID, p.leaseID, p.stream
	p.client, p.stream, p.sessionID, p.leaseID, p.pageID = nil, nil, "", "", ""
	if p.svc != nil {
		_ = p.svc.SetVisible(false)
		_ = p.svc.Close()
		p.svc, p.surface = nil, nil
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if stream != nil {
			_ = stream.Close()
		}
		if client == nil {
			return
		}
		if pageID != "" {
			_ = client.Call(ctx, "browserhost.command", kongproto.BrowserHostCommandInput{PageID: pageID, Command: kongproto.BrowserHostCmdClose}, nil)
		}
		stopCapture(ctx, client, sessionID, leaseID)
		client.Close(ctx)
	}()
}

func (p *RemotePage) afterUI(d time.Duration, fn func()) *time.Timer {
	return time.AfterFunc(d, func() { p.host.PostUIUpdate(fn) })
}

func (p *RemotePage) schedulePauseCheck() {
	p.pauseTimer = p.afterUI(pauseAfter/2, func() {
		p.pauseTimer = nil
		if p.closed {
			return
		}
		if time.Since(p.renderedAt) >= pauseAfter {
			if p.phase == RemoteStreaming || p.phase == RemoteConnecting {
				p.pause()
			}
			return
		}
		p.schedulePauseCheck()
	})
}

func (p *RemotePage) changed() {
	if p.hooks.OnChange != nil {
		p.hooks.OnChange()
	}
	p.host.InvalidateAllWindows()
}

func (p *RemotePage) fail(gen uint64, f RemoteFailure, detail string) {
	if gen != p.gen || p.closed {
		return
	}
	p.phase = RemoteFailed
	p.failure = f
	p.detail = detail
	p.gen++
	p.dropCapture()
	p.changed()
}

// ensureService makes the decoder and native surface the first time the tab
// shows, so the surface can report the panel's size before the page opens.
func (p *RemotePage) ensureService() {
	if p.svc != nil || p.svcErr != nil {
		return
	}
	svc, err := p.host.NewService()
	if err != nil {
		p.svcErr = err
		return
	}
	p.svc = svc
	_ = svc.OnInput(p.handleInput)
	if surface, err := svc.Surface(); err == nil {
		p.surface = surface
	}
	_ = svc.SetVisible(true)
	p.syncInteraction()
}

func (p *RemotePage) syncInteraction() {
	if p.svc == nil {
		return
	}
	_ = p.svc.SetInteraction(remoteview.InteractionState{
		Controlling:       p.leaseID != "",
		AppMode:           true,
		NaturalScrolling:  true,
		LocalIME:          true,
		ShowCursorOverlay: !p.host.IsDesktopPlatform(),
		CursorShape:       p.cursorShape,
		CursorScale:       1,
	})
}

// displaySize is the virtual display size for the panel: the panel's own
// size, so the page lays out for it and streams at one pixel per pixel.
func (p *RemotePage) displaySize() (int, int) {
	w, h := p.viewW, p.viewH
	if w <= 0 || h <= 0 {
		w, h = 1024, 768
	}
	scale := math.Max(1, math.Max(float64(minDisplaySide)/math.Min(w, h), 800/math.Max(w, h)))
	scale = math.Min(scale, float64(maxDisplaySide)/math.Max(w, h))
	w, h = w*scale, h*scale
	clamp := func(v float64) int {
		n := int(math.Round(v))
		n += n & 1
		return max(2, min(maxDisplaySide, n))
	}
	return clamp(w), clamp(h)
}

// start (re)connects: it keeps the client and the page on the Mac when they
// still work, so resuming a paused tab or following a resize is quick.
func (p *RemotePage) start() {
	if p.closed {
		return
	}
	p.gen++
	gen := p.gen
	p.dropCapture()
	rec, label, ok := p.host.HostForServer(p.serverID)
	if !ok {
		p.fail(gen, RemoteFailUnreachable, "")
		return
	}
	if label != "" {
		p.label = label
	}
	if p.svcErr != nil {
		p.fail(gen, RemoteFailOther, p.svcErr.Error())
		return
	}
	w, h := p.displaySize()
	wantURL := p.wantURL
	if wantURL == "" {
		wantURL = p.state.URL
	}
	job := connectJob{
		gen: gen, rec: rec, client: p.client, pageID: p.pageID, wantURL: wantURL,
		width: w, height: h, hevc: remoteview.SupportsHEVC(),
	}
	p.client = nil
	go p.connect(job)
}

type connectJob struct {
	gen           uint64
	rec           kongproto.HostRecord
	client        *kongrpc.Client
	pageID        string
	wantURL       string
	width, height int
	hevc          bool
}

type connectResult struct {
	client    *kongrpc.Client
	page      kongproto.BrowserHostPageState
	display   kongproto.RemoteHostDisplay
	start     kongproto.RemoteHostStartResult
	stream    *kongrpc.RemoteHostStream
	failure   RemoteFailure
	detail    string
	retryable bool
}

func (p *RemotePage) connect(job connectJob) {
	res := runConnect(job, p.host)
	p.host.PostUIUpdate(func() {
		if job.gen != p.gen || p.closed {
			res.release(job.pageID)
			return
		}
		if res.failure != RemoteFailNone {
			if res.client != nil {
				p.client = res.client
				if res.page.PageID != "" {
					p.pageID = res.page.PageID
				}
			}
			if res.retryable && p.retries < maxRetries {
				p.retries++
				delay := time.Duration(p.retries) * time.Second
				p.afterUI(delay, func() {
					if job.gen == p.gen && !p.closed {
						p.start()
					}
				})
				return
			}
			p.fail(job.gen, res.failure, res.detail)
			return
		}
		p.retries = 0
		p.client = res.client
		p.pageID = res.page.PageID
		p.wantURL = ""
		p.applyState(res.page)
		p.displayID = res.display.ID
		p.displayW, p.displayH = res.display.Width, res.display.Height
		p.sessionID = res.start.SessionID
		p.stream = res.stream
		p.phase = RemoteStreaming
		p.streamed = true
		p.failure, p.detail = RemoteFailNone, ""
		p.bindStream(job.gen, res.stream)
		p.acquireControl(job.gen)
		p.startPolling(job.gen)
		if nav := p.pendingNav; nav != "" {
			p.pendingNav = ""
			p.command(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdNavigate, URL: nav})
		}
		p.changed()
	})
}

// release undoes a connect the page no longer wants: its stream, capture,
// the page it opened (not one it was handed) and its client.
func (r connectResult) release(keepPageID string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if r.stream != nil {
			_ = r.stream.Close()
		}
		if r.client == nil {
			return
		}
		stopCapture(ctx, r.client, r.start.SessionID, "")
		if id := r.page.PageID; id != "" && id != keepPageID {
			_ = r.client.Call(ctx, "browserhost.command", kongproto.BrowserHostCommandInput{PageID: id, Command: kongproto.BrowserHostCmdClose}, nil)
		}
		r.client.Close(ctx)
	}()
}

func runConnect(job connectJob, host RemotePageHost) connectResult {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res := connectResult{client: job.client}
	if res.client == nil {
		client, err := host.DialHost(ctx, job.rec)
		if err != nil {
			res.failure, res.detail, res.retryable = dialFailure(err)
			return res
		}
		res.client = client
	}
	client := res.client
	for _, f := range []string{kongproto.FeatureRemoteHostStreamV1, kongproto.FeatureRemoteHostInputV1, kongproto.FeatureBrowserHostV1} {
		if !client.SupportsFeature(f) {
			res.failure = RemoteFailOutdated
			return res
		}
	}
	var status kongproto.RemoteHostStatus
	if err := client.Call(ctx, "remotehost.status", map[string]any{}, &status); err != nil {
		res.failure, res.detail, res.retryable = callFailure(err)
		return res
	}
	switch {
	case status.ScreenRecording != kongproto.RemoteHostPermissionGranted || status.NeedsRestart:
		res.failure = RemoteFailScreenRecording
		return res
	case !status.RemoteDesktopControl || !status.AccessibilityReady:
		res.failure = RemoteFailControl
		return res
	}
	var vd struct {
		Display kongproto.RemoteHostDisplay `json:"display"`
	}
	if err := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
		"width": job.width, "height": job.height, "hidpi": true,
	}, &vd); err != nil {
		res.failure, res.detail, res.retryable = callFailure(err)
		return res
	}
	res.display = vd.Display
	if job.pageID != "" {
		err := client.Call(ctx, "browserhost.command", kongproto.BrowserHostCommandInput{
			PageID: job.pageID, Command: kongproto.BrowserHostCmdPlace, DisplayID: vd.Display.ID,
		}, &res.page)
		if err != nil && !isAPICode(err, kongproto.ErrCodeBrowserHostPageGone) {
			res.failure, res.detail, res.retryable = callFailure(err)
			return res
		}
		if err != nil {
			job.pageID = ""
			res.page = kongproto.BrowserHostPageState{}
		}
	}
	if job.pageID == "" {
		if err := client.Call(ctx, "browserhost.open", kongproto.BrowserHostOpenInput{
			URL: job.wantURL, DisplayID: vd.Display.ID,
		}, &res.page); err != nil {
			res.failure, res.detail, res.retryable = callFailure(err)
			return res
		}
	}
	opts := captureOptions(vd.Display, job.hevc && client.SupportsFeature(kongproto.FeatureRemoteHostHEVCV1), client.ResolvedTransport() == "relay")
	if err := client.Call(ctx, "remotehost.capture.start", opts, &res.start); err != nil {
		res.failure, res.detail, res.retryable = callFailure(err)
		return res
	}
	stream, err := client.DialHostStream(ctx, res.start.SessionID, res.start.Ticket)
	if err != nil {
		stopCapture(ctx, client, res.start.SessionID, "")
		res.start = kongproto.RemoteHostStartResult{}
		res.failure, res.detail, res.retryable = RemoteFailOther, err.Error(), true
		return res
	}
	res.stream = stream
	return res
}

// captureOptions streams the whole virtual display at its full pixel size.
func captureOptions(d kongproto.RemoteHostDisplay, hevc, relay bool) kongproto.RemoteHostCaptureOptions {
	scale := d.Scale
	if scale <= 0 {
		scale = 2
	}
	opts := kongproto.RemoteHostCaptureOptions{
		Target:    kongproto.RemoteHostTarget{Kind: "display", DisplayID: d.ID},
		Mode:      kongproto.RemoteHostCaptureLive,
		Codec:     kongproto.RemoteHostCodecH264,
		Preset:    "high",
		MaxWidth:  min(3840, int(math.Ceil(float64(d.Width)*scale))),
		MaxHeight: min(3840, int(math.Ceil(float64(d.Height)*scale))),
		FPS:       60,
	}
	if hevc {
		opts.Codec = kongproto.RemoteHostCodecHEVC
	}
	if relay {
		opts.FPS = 30
	}
	return opts
}

func stopCapture(ctx context.Context, client *kongrpc.Client, sessionID, leaseID string) {
	if client == nil || sessionID == "" {
		return
	}
	if leaseID != "" {
		_ = client.Call(ctx, "remotehost.control.release", map[string]any{"session_id": sessionID, "lease_id": leaseID}, nil)
	}
	_ = client.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": sessionID}, nil)
}

// dropCapture forgets the current stream and stops it on the Mac. The page
// and the client stay.
func (p *RemotePage) dropCapture() {
	client, stream, sessionID, leaseID := p.client, p.stream, p.sessionID, p.leaseID
	p.stream, p.sessionID, p.leaseID, p.acquiring = nil, "", "", false
	p.pendingInput = nil
	p.clipboardRequested = false
	p.syncInteraction()
	if stream == nil && sessionID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if stream != nil {
			_ = stream.Close()
		}
		stopCapture(ctx, client, sessionID, leaseID)
	}()
}

// pause stops streaming a tab that is out of sight. The page is hidden on the
// Mac first, before its virtual display can go away with the last stream.
func (p *RemotePage) pause() {
	p.gen++
	client, pageID := p.client, p.pageID
	p.dropCapture()
	p.phase = RemotePaused
	if client != nil && pageID != "" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			_ = client.Call(ctx, "browserhost.command", kongproto.BrowserHostCommandInput{PageID: pageID, Command: kongproto.BrowserHostCmdHide}, nil)
		}()
	}
	p.host.InvalidateAllWindows()
}

func (p *RemotePage) startPolling(gen uint64) {
	if p.pollRunning {
		return
	}
	p.pollRunning = true
	var tick func()
	tick = func() {
		if gen != p.gen || p.closed || p.client == nil || p.pageID == "" {
			p.pollRunning = false
			return
		}
		client, pageID := p.client, p.pageID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			var st kongproto.BrowserHostPageState
			err := client.Call(ctx, "browserhost.state", kongproto.BrowserHostStateInput{PageID: pageID}, &st)
			p.host.PostUIUpdate(func() {
				if gen != p.gen || p.closed {
					p.pollRunning = false
					return
				}
				if err != nil && isAPICode(err, kongproto.ErrCodeBrowserHostPageGone) {
					// The Mac closed the page (it restarted, or quit): open it again.
					p.pollRunning = false
					p.pageID = ""
					p.wantURL = p.state.URL
					p.phase = RemoteConnecting
					p.start()
					p.host.InvalidateAllWindows()
					return
				}
				if err == nil {
					p.applyState(st)
				}
				p.afterUI(statePollEvery, tick)
			})
		}()
	}
	tick()
}

func (p *RemotePage) applyState(st kongproto.BrowserHostPageState) {
	popups := st.Popups
	st.Popups = nil
	if strings.TrimSpace(st.URL) == "" {
		st.URL = p.state.URL
	}
	if !sameState(st, p.state) {
		p.state = st
		p.changed()
	}
	if p.hooks.OnPopup != nil {
		for _, u := range popups {
			p.hooks.OnPopup(u)
		}
	}
}

func (p *RemotePage) command(in kongproto.BrowserHostCommandInput) {
	if p.closed || p.client == nil || p.pageID == "" {
		return
	}
	in.PageID = p.pageID
	client, gen := p.client, p.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var st kongproto.BrowserHostPageState
		err := client.Call(ctx, "browserhost.command", in, &st)
		p.host.PostUIUpdate(func() {
			if gen != p.gen || p.closed {
				return
			}
			if err != nil {
				p.state.Error = errText(err)
				p.changed()
				return
			}
			p.applyState(st)
		})
	}()
}

// resizeTo follows the panel's size once it settles: the virtual display and
// the page take the new size and the stream restarts.
func (p *RemotePage) resizeTo(w, h float64) {
	if w <= 0 || h <= 0 {
		return
	}
	first := p.viewW <= 0
	if !first && math.Abs(w-p.viewW) < 1 && math.Abs(h-p.viewH) < 1 {
		return
	}
	p.viewW, p.viewH = w, h
	if first {
		if p.gen == 0 && p.phase == RemoteConnecting {
			p.start()
		}
		return
	}
	if p.sizeTimer != nil {
		p.sizeTimer.Stop()
	}
	p.sizeTimer = p.afterUI(resizeSettle, func() {
		p.sizeTimer = nil
		if p.closed || p.phase != RemoteStreaming {
			return
		}
		nw, nh := p.displaySize()
		if abs(nw-p.displayW) <= 8 && abs(nh-p.displayH) <= 8 {
			return
		}
		p.phase = RemoteConnecting
		p.start()
		p.host.InvalidateAllWindows()
	})
}

func sameState(a, b kongproto.BrowserHostPageState) bool {
	return a.PageID == b.PageID && a.URL == b.URL && a.Title == b.Title && a.Loading == b.Loading &&
		a.CanGoBack == b.CanGoBack && a.CanGoForward == b.CanGoForward && a.Error == b.Error && a.DisplayID == b.DisplayID
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func dialFailure(err error) (RemoteFailure, string, bool) {
	switch {
	case errors.Is(err, ErrRemoteNeedsPairing):
		return RemoteFailNeedsPairing, "", false
	case errors.Is(err, ErrRemoteNoRoute):
		return RemoteFailUnreachable, "", true
	}
	return RemoteFailUnreachable, errText(err), true
}

func callFailure(err error) (RemoteFailure, string, bool) {
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case kongproto.ErrCodeBrowserHostAppUnavailable:
			return RemoteFailAppClosed, "", false
		case kongproto.ErrCodeBrowserHostAppOutdated, kongproto.ErrCodeMethodNotFound:
			return RemoteFailOutdated, "", false
		case kongproto.ErrCodePermissionRequired, kongproto.ErrCodePermissionDenied, kongproto.ErrCodePermissionNeedsRestart:
			return RemoteFailControl, apiErr.Message, false
		}
		return RemoteFailOther, apiErr.Message, false
	}
	return RemoteFailOther, errText(err), true
}

func isAPICode(err error, code string) bool {
	var apiErr *kongproto.APIError
	return errors.As(err, &apiErr) && apiErr.Code == code
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ErrRemoteNeedsPairing and ErrRemoteNoRoute are what RemotePageHost.DialHost wraps to say why it
// failed, so this package does not depend on remote desktop.
var (
	ErrRemoteNeedsPairing = errors.New("remote page: host needs pairing")
	ErrRemoteNoRoute      = errors.New("remote page: no encrypted route")
)
