package simdevices

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/viewerhtml"
	"kong/internal/kongproto"
	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
)

// ViewerLiveState captures the latest stream status reported by viewerhtml.
type ViewerLiveState struct {
	Status         string // "connecting" | "streaming" | "error"
	Detail         string
	MjpegMode      bool
	InputConnected bool
	ScreenWidth    int
	ScreenHeight   int
	Orientation    string
}

// ServerClientState stores cached device inventory, setup wizard progress, and
// per-device actions for one Kong server node.
type ServerClientState struct {
	loaded          bool
	loading         bool
	loadErr         string
	state           kongproto.ServiceState
	pendingOp       string // "hub" | "agent" | "check" | "complete" | "list" | "update-hub" | "update-agent"
	pendingDeviceID string
	opErr           string
	updateErr       string
	updateErrTool   string

	// WizardStep tracks setup wizard step (0=hub, 1=simulators, 2=agent).
	WizardStep int

	dismissedWarn map[string]string
	warnPopoverID string

	// Cached live device detail & actions (keyed by hostID+"\x00"+deviceID).
	Details       map[string]*kongproto.DeviceDetail
	detailLoading map[string]bool
	actionBusy    map[string]bool
	actionErr     map[string]string
	foregrounds   map[string]*kongproto.ForegroundApp
	eventLogs     map[string][]nodebridge.DeviceEventLogEntry
}

type floatingDragMode uint8

const (
	floatingDragNone floatingDragMode = iota
	floatingDragMove
	floatingDragResize
)

// FloatingState stores desktop floating device mini-player geometry and view state.
type FloatingState struct {
	Open             bool
	serverID         string
	threadID         string
	anchorBlockID    string
	target           TargetRef
	viewID           string
	webView          *mygo.WebView
	webViewURL       string
	webViewTheme     string
	x, y             float32
	w, h             float32
	positioned       bool
	dragMode         floatingDragMode
	dragBase         ui.Point
	dragStart        ui.Point
	resizeLastPtr    ui.Point
	resizeLastMoveAt time.Time
	resizeMoving     bool
	screenshotBusy   bool
}

// Controller manages simulator/emulator discovery, setup wizard state,
// right-panel device workspaces, floating mini-player, and settings sections.
type Controller struct {
	host               Host
	Servers            map[string]*ServerClientState
	bridgeInited       bool
	viewerState        map[string]ViewerLiveState // viewID -> live state
	viewerTargetByID   map[string]TargetRef       // viewID -> target
	knownAgentSessions map[string]bool            // serverID+"\x00"+threadID+"\x00"+hostID+"\x00"+deviceID
	Floating           FloatingState
	nextViewSeq        int
}

// New constructs a Controller backed by host.
func New(host Host) *Controller {
	return &Controller{
		host:               host,
		Servers:            make(map[string]*ServerClientState),
		viewerState:        make(map[string]ViewerLiveState),
		viewerTargetByID:   make(map[string]TargetRef),
		knownAgentSessions: make(map[string]bool),
	}
}

func (c *Controller) ensureServerState(serverID string) *ServerClientState {
	sid := kit.NormalizeServerID(serverID)
	if c.Servers == nil {
		c.Servers = make(map[string]*ServerClientState)
	}
	if c.viewerState == nil {
		c.viewerState = make(map[string]ViewerLiveState)
	}
	if c.viewerTargetByID == nil {
		c.viewerTargetByID = make(map[string]TargetRef)
	}
	if c.knownAgentSessions == nil {
		c.knownAgentSessions = make(map[string]bool)
	}
	if !c.bridgeInited && c.host != nil {
		c.bridgeInited = true
		c.host.ConfigureDeviceViewerBridge(viewerhtml.PageHTML, func(evNodeID string, ev nodebridge.DeviceViewerEvent) {
			evServerID := kit.NormalizeServerID(evNodeID)
			c.host.PostUIUpdate(func() {
				c.handleViewerEvent(evServerID, ev)
			})
		})
	}
	st, ok := c.Servers[sid]
	if !ok || st == nil {
		st = &ServerClientState{
			dismissedWarn: make(map[string]string),
			Details:       make(map[string]*kongproto.DeviceDetail),
			detailLoading: make(map[string]bool),
			actionBusy:    make(map[string]bool),
			actionErr:     make(map[string]string),
			foregrounds:   make(map[string]*kongproto.ForegroundApp),
			eventLogs:     make(map[string][]nodebridge.DeviceEventLogEntry),
		}
		c.Servers[sid] = st
	}
	return st
}

func (c *Controller) handleViewerEvent(serverID string, ev nodebridge.DeviceViewerEvent) {
	if ev.ViewID == "" {
		return
	}
	st := c.ensureServerState(serverID)
	cur := c.viewerState[ev.ViewID]
	target, hasTarget := c.viewerTargetByID[ev.ViewID]
	devKey := target.HostID + "\x00" + target.DeviceID

	switch ev.Type {
	case "status":
		cur.Status = ev.Status
		cur.Detail = ev.Detail
		if ev.MjpegMode != nil {
			cur.MjpegMode = *ev.MjpegMode
		}
		c.viewerState[ev.ViewID] = cur
	case "input":
		if ev.InputConnected != nil {
			cur.InputConnected = *ev.InputConnected
		}
		c.viewerState[ev.ViewID] = cur
	case "screen":
		cur.ScreenWidth = ev.Width
		cur.ScreenHeight = ev.Height
		cur.Orientation = ev.Orientation
		c.viewerState[ev.ViewID] = cur
	case "foreground":
		if hasTarget {
			st.foregrounds[devKey] = ev.ForegroundApp
		}
	case "eventLog":
		if hasTarget {
			if ev.EventLogReset {
				st.eventLogs[devKey] = append([]nodebridge.DeviceEventLogEntry(nil), ev.EventLogItems...)
			} else {
				merged := append(st.eventLogs[devKey], ev.EventLogItems...)
				if len(merged) > 100 {
					merged = merged[len(merged)-100:]
				}
				st.eventLogs[devKey] = merged
			}
		}
	}
	if c.host != nil {
		c.host.InvalidateAllWindows()
	}
}

// HandleStateChangedEvent unmarshals a server device_state_changed payload and
// reconciles local caches, active workspaces, and floating mini-players.
func (c *Controller) HandleStateChangedEvent(serverID string, raw json.RawMessage) {
	if c == nil {
		return
	}
	var snap kongproto.ServiceState
	if json.Unmarshal(raw, &snap) != nil {
		return
	}
	c.applyServiceState(serverID, snap)
}

func (c *Controller) applyServiceState(serverID string, snap kongproto.ServiceState) {
	sid := kit.NormalizeServerID(serverID)
	st := c.ensureServerState(sid)
	if st.loaded && snap.Revision > 0 && snap.Revision < st.state.Revision {
		return
	}
	wasLoaded := st.loaded
	var prevSessions []kongproto.DeviceSession
	if wasLoaded {
		prevSessions = append([]kongproto.DeviceSession(nil), st.state.Sessions...)
	}
	st.loaded = true
	st.loading = false
	st.loadErr = ""
	st.state = snap

	// Reconcile open device workspaces & floating mini-player when a previously active
	// session disappears externally (e.g. via agent device_close or device shutdown).
	if wasLoaded && len(prevSessions) > 0 {
		remainingByThread := make(map[string]bool, len(snap.Sessions))
		remainingByDevice := make(map[string]bool, len(snap.Sessions))
		for _, s := range snap.Sessions {
			remainingByThread[s.ThreadID+"\x00"+s.HostID+"\x00"+s.DeviceID] = true
			remainingByDevice[s.HostID+"\x00"+s.DeviceID] = true
		}
		for _, prev := range prevSessions {
			tk := prev.ThreadID + "\x00" + prev.HostID + "\x00" + prev.DeviceID
			dk := prev.HostID + "\x00" + prev.DeviceID
			if remainingByThread[tk] {
				continue
			}
			f := &c.Floating
			if f.Open && kit.NormalizeServerID(f.serverID) == sid &&
				f.target.HostID == prev.HostID && f.target.DeviceID == prev.DeviceID &&
				(f.threadID == prev.ThreadID || !remainingByDevice[dk]) {
				c.closeFloating()
			}
			if c.host != nil {
				c.host.ReconcileClosedSession(sid, prev.ThreadID, prev.HostID, prev.DeviceID, remainingByDevice[dk], c.DetachSurfaceView)
			}
		}
	}

	// Detect newly agent-opened device sessions and auto-show floating preview or right-panel tab.
	activeAgentKeys := make(map[string]bool, len(snap.Sessions))
	for _, sess := range snap.Sessions {
		if !sess.OpenedByAgent {
			continue
		}
		k := sid + "\x00" + sess.ThreadID + "\x00" + sess.HostID + "\x00" + sess.DeviceID
		activeAgentKeys[k] = true
		if !c.knownAgentSessions[k] {
			c.knownAgentSessions[k] = true
			c.onAgentOpenedSession(sid, sess, snap)
		}
	}
	for k := range c.knownAgentSessions {
		if strings.HasPrefix(k, sid+"\x00") && !activeAgentKeys[k] {
			delete(c.knownAgentSessions, k)
		}
	}
}

func (c *Controller) onAgentOpenedSession(serverID string, sess kongproto.DeviceSession, snap kongproto.ServiceState) {
	if c.host == nil {
		return
	}
	devName := sess.DeviceID
	for _, d := range snap.Devices {
		if d.HostID == sess.HostID && d.ID == sess.DeviceID {
			devName = d.Name
			break
		}
	}
	target := TargetRef{
		ServerID: serverID,
		HostID:   sess.HostID,
		DeviceID: sess.DeviceID,
		Platform: sess.Platform,
		Name:     devName,
	}
	anchorID := c.host.FindChatBlockIDForSession(serverID, sess.ThreadID)
	if c.host.AutoShowFloatingPreview() && c.host.DesktopPlatform() {
		c.openFloating(target, sess.ThreadID, anchorID)
		return
	}
	if anchorID != "" {
		c.host.OpenRightPanelDeviceTarget(anchorID, target)
	}
}

// EnsureStateLoaded fetches initial device state from serverID when unloaded or forced.
func (c *Controller) EnsureStateLoaded(serverID string, force bool) {
	if c == nil || c.host == nil {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	st := c.ensureServerState(sid)
	if !force && (st.loaded || st.loading) {
		return
	}
	if !c.host.HasControlBackendFor(sid) {
		return
	}
	st.loading = true
	st.loadErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var snap kongproto.ServiceState
		_, err := c.host.CallServerNode(ctx, sid, "device.state", nil, &snap)
		c.host.PostUIUpdate(func() {
			cur := c.ensureServerState(sid)
			cur.loading = false
			if err != nil {
				cur.loadErr = err.Error()
			} else {
				c.applyServiceState(sid, snap)
				// If device support is already enabled & idle, probe devices automatically once.
				if snap.HostStatus != kongproto.HostStatusDisabled && len(snap.Devices) == 0 && cur.pendingOp == "" {
					c.refreshListAsync(sid, kongproto.ListInput{})
				}
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

func (c *Controller) refreshListAsync(serverID string, in kongproto.ListInput) {
	if c.host == nil {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	st := c.ensureServerState(sid)
	if !c.host.HasControlBackendFor(sid) {
		return
	}
	op := "list"
	if in.InspectOnly {
		op = "check"
	} else if in.UpdateTool != "" {
		op = "update-" + in.UpdateTool
		st.updateErr = ""
		st.updateErrTool = ""
	}
	st.pendingOp = op
	st.opErr = ""
	go func() {
		timeout := 60 * time.Second
		if in.UpdateTool != "" {
			timeout = 10 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var snap kongproto.ServiceState
		_, err := c.host.CallServerNode(ctx, sid, "device.list", in, &snap)
		c.host.PostUIUpdate(func() {
			cur := c.ensureServerState(sid)
			if cur.pendingOp == op {
				cur.pendingOp = ""
			}
			if err != nil {
				if in.UpdateTool != "" {
					cur.updateErr = err.Error()
					cur.updateErrTool = in.UpdateTool
				} else {
					cur.opErr = err.Error()
				}
			} else {
				c.applyServiceState(sid, snap)
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

func (c *Controller) configureAsync(serverID, kind string, in kongproto.ConfigureInput, onDone func(ok bool)) {
	if c.host == nil {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	st := c.ensureServerState(sid)
	if !c.host.HasControlBackendFor(sid) {
		return
	}
	st.pendingOp = kind
	st.opErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var snap kongproto.ServiceState
		_, err := c.host.CallServerNode(ctx, sid, "device.configure", in, &snap)
		c.host.PostUIUpdate(func() {
			cur := c.ensureServerState(sid)
			if cur.pendingOp == kind {
				cur.pendingOp = ""
			}
			if err != nil {
				cur.opErr = err.Error()
				if onDone != nil {
					onDone(false)
				}
			} else {
				c.applyServiceState(sid, snap)
				if onDone != nil {
					onDone(true)
				}
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

func (c *Controller) openForSurfaceAsync(title *string, view *SurfaceViewerState, serverID, threadID string, dev kongproto.DeviceSummary) {
	if c.host == nil {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	st := c.ensureServerState(sid)
	if !c.host.HasControlBackendFor(sid) {
		st.opErr = c.host.Msg().TrayServerDisconnected()
		c.host.InvalidateAllWindows()
		return
	}
	st.pendingDeviceID = dev.HostID + "\x00" + dev.ID
	st.opErr = ""
	c.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		var sess kongproto.DeviceSession
		_, err := c.host.CallServerNode(ctx, sid, "device.open", kongproto.OpenInput{
			ThreadID: threadID,
			HostID:   dev.HostID,
			DeviceID: dev.ID,
			Platform: dev.Platform,
		}, &sess)
		c.host.PostUIUpdate(func() {
			cur := c.ensureServerState(sid)
			cur.pendingDeviceID = ""
			if err != nil {
				cur.opErr = err.Error()
			} else if view != nil {
				view.DeviceTarget = &TargetRef{
					ServerID: sid,
					HostID:   sess.HostID,
					DeviceID: sess.DeviceID,
					Platform: sess.Platform,
					Name:     dev.Name,
				}
				if title != nil {
					*title = dev.Name
				}
				view.DeviceToolsOpen = false
				view.DeviceAxOverlay = false
				c.RefreshDetailAsync(sid, sess.HostID, sess.DeviceID, true)
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

func (c *Controller) closeSessionAsync(serverID, threadID, hostID, deviceID string, shutdown bool, onDone func()) {
	if c.host == nil {
		if onDone != nil {
			onDone()
		}
		return
	}
	sid := kit.NormalizeServerID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		if onDone != nil {
			onDone()
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := c.host.CallServerNode(ctx, sid, "device.close", kongproto.CloseInput{
			ThreadID: threadID,
			HostID:   hostID,
			DeviceID: deviceID,
			Shutdown: shutdown,
		}, nil)
		c.host.PostUIUpdate(func() {
			cur := c.ensureServerState(sid)
			if err != nil {
				cur.opErr = err.Error()
			} else if onDone != nil {
				onDone()
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

// RefreshDetailAsync loads live settings and foreground app details for one device.
func (c *Controller) RefreshDetailAsync(serverID, hostID, deviceID string, force bool) {
	if c == nil || c.host == nil {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	st := c.ensureServerState(sid)
	key := hostID + "\x00" + deviceID
	if !force && (st.detailLoading[key] || st.Details[key] != nil) {
		return
	}
	if !c.host.HasControlBackendFor(sid) {
		return
	}
	st.detailLoading[key] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var det kongproto.DeviceDetail
		_, err := c.host.CallServerNode(ctx, sid, "device.detail", kongproto.DetailInput{HostID: hostID, DeviceID: deviceID}, &det)
		c.host.PostUIUpdate(func() {
			cur := c.ensureServerState(sid)
			cur.detailLoading[key] = false
			if err == nil {
				d := det
				cur.Details[key] = &d
				if d.ForegroundApp != nil {
					cur.foregrounds[key] = d.ForegroundApp
				}
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

func (c *Controller) runActionAsync(serverID, hostID, deviceID string, in kongproto.ActionInput) {
	if c.host == nil {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	st := c.ensureServerState(sid)
	key := hostID + "\x00" + deviceID
	if !c.host.HasControlBackendFor(sid) {
		return
	}
	in.HostID = hostID
	in.DeviceID = deviceID
	st.actionBusy[key] = true
	st.actionErr[key] = ""
	c.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var det kongproto.DeviceDetail
		_, err := c.host.CallServerNode(ctx, sid, "device.action", in, &det)
		c.host.PostUIUpdate(func() {
			cur := c.ensureServerState(sid)
			cur.actionBusy[key] = false
			if err != nil {
				cur.actionErr[key] = err.Error()
			} else {
				d := det
				cur.Details[key] = &d
				if d.ForegroundApp != nil {
					cur.foregrounds[key] = d.ForegroundApp
				}
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

var reScreenshotSanitize = regexp.MustCompile(`[^a-zA-Z0-9-]+`)

func (c *Controller) saveScreenshotAsync(serverID, hostID, deviceID, deviceName string, onDone func()) {
	if c.host == nil {
		if onDone != nil {
			onDone()
		}
		return
	}
	sid := kit.NormalizeServerID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		if onDone != nil {
			onDone()
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		var out kongproto.ScreenshotOutput
		_, err := c.host.CallServerNode(ctx, sid, "device.screenshot", kongproto.ScreenshotInput{HostID: hostID, DeviceID: deviceID}, &out)
		var savedPath string
		if err == nil {
			pngBytes, decErr := base64.StdEncoding.DecodeString(out.Data)
			if decErr != nil {
				err = decErr
			} else {
				home, _ := os.UserHomeDir()
				dir := filepath.Join(home, "Downloads")
				if info, sErr := os.Stat(dir); sErr != nil || !info.IsDir() {
					dir = os.TempDir()
				}
				safeName := strings.Trim(reScreenshotSanitize.ReplaceAllString(deviceName, "-"), "-")
				if safeName == "" {
					safeName = "device"
				}
				savedPath = filepath.Join(dir, fmt.Sprintf("%s-%d.png", safeName, time.Now().Unix()))
				err = os.WriteFile(savedPath, pngBytes, 0o644)
			}
		}
		c.host.PostUIUpdate(func() {
			if onDone != nil {
				onDone()
			}
			tx := c.host.Msg()
			if err != nil {
				c.host.QueueToast("error", tx.DevScreenshotFailed(), err.Error())
			} else {
				c.host.QueueToast("success", tx.DevScreenshotSaved(), filepath.Base(savedPath))
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

// EvalWebView asynchronously executes js inside wv if it is still alive.
func (c *Controller) EvalWebView(wv *mygo.WebView, js string) {
	if wv == nil || wv.IsDestroyed() {
		return
	}
	page := wv.Page()
	if page == nil {
		return
	}
	go func() { _, _ = page.Eval(js) }()
}

type ensureWebViewOpts struct {
	cur       **mygo.WebView
	curURL    *string
	curTheme  *string
	viewID    string
	target    TargetRef
	dark      bool
	accentHex string
	floating  bool
}

func (c *Controller) ensureWebView(win *mygo.Window, o ensureWebViewOpts) *mygo.WebView {
	if c.host == nil || !c.host.RuntimeReady() || win == nil || win.IsDestroyed() {
		return nil
	}
	themeStr := "light"
	if o.dark {
		themeStr = "dark"
	}
	c.ensureServerState(o.target.ServerID)
	wantURL, err := c.host.EnsureDeviceViewerURL(nodebridge.DeviceViewerParams{
		NodeID:    c.host.TargetNodeID(o.target.ServerID),
		ViewID:    o.viewID,
		HostID:    o.target.HostID,
		DeviceID:  o.target.DeviceID,
		Platform:  o.target.Platform,
		Name:      o.target.Name,
		Dark:      o.dark,
		AccentHex: o.accentHex,
		Floating:  o.floating,
	})
	if err != nil {
		return nil
	}
	c.viewerTargetByID[o.viewID] = o.target
	cur, curURL, curTheme := o.cur, o.curURL, o.curTheme
	if *cur != nil && !(*cur).IsDestroyed() {
		if *curURL != wantURL {
			if *curTheme != themeStr && sameViewerIdentity(*curURL, wantURL) {
				*curTheme = themeStr
				*curURL = wantURL
				c.EvalWebView(*cur, fmt.Sprintf("window.__kongDevice && window.__kongDevice.setTheme(%q, %q)", themeStr, o.accentHex))
				return *cur
			}
			(*cur).Destroy()
			*cur = nil
		} else {
			return *cur
		}
	}
	bg := "#f6f7fb"
	if o.dark {
		bg = "#10131e"
	}
	wv, wErr := win.NewWebView(mygo.WebViewOptions{
		URL:             wantURL,
		BackgroundColor: bg,
		Page: mygo.PageOptions{
			Autoplay:             mygo.AutoplayAllow,
			BackgroundThrottling: mygo.ThrottlingOff,
		},
	})
	if wErr != nil {
		return nil
	}
	*cur = wv
	*curURL = wantURL
	*curTheme = themeStr
	return wv
}

func sameViewerIdentity(aURL, bURL string) bool {
	pa, errA := parseViewerKey(aURL)
	pb, errB := parseViewerKey(bURL)
	return errA == nil && errB == nil && pa == pb
}

func parseViewerKey(raw string) (string, error) {
	idx := strings.IndexByte(raw, '?')
	if idx < 0 {
		return "", fmt.Errorf("no query")
	}
	q := raw[idx+1:]
	var viewId, hostId, deviceId, platform string
	for _, part := range strings.Split(q, "&") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch k {
		case "viewId":
			viewId = v
		case "hostId":
			hostId = v
		case "deviceId":
			deviceId = v
		case "platform":
			platform = v
		}
	}
	return viewId + "\x00" + hostId + "\x00" + deviceId + "\x00" + platform, nil
}

func hubReadiness(st kongproto.ServiceState) (ready bool, busy bool) {
	if st.HostStatus == kongproto.HostStatusReady {
		ready = true
	}
	for _, hs := range st.HostStatuses {
		if hs.Status == kongproto.HostStatusReady {
			ready = true
		}
	}
	if !ready {
		if st.HostStatus == kongproto.HostStatusInstalling || st.HostStatus == kongproto.HostStatusStarting {
			busy = true
		}
		for _, hs := range st.HostStatuses {
			if hs.Status == kongproto.HostStatusInstalling || hs.Status == kongproto.HostStatusStarting {
				busy = true
			}
		}
	}
	return ready, busy
}

func incompletePlatforms(hs kongproto.HostStatusEntry) []kongproto.Platform {
	if hs.Status != kongproto.HostStatusReady {
		return nil
	}
	var out []kongproto.Platform
	for _, p := range []kongproto.Platform{kongproto.PlatformIOS, kongproto.PlatformAndroid} {
		inc := false
		for _, ip := range hs.IncompletePlatforms {
			if ip == p {
				inc = true
				break
			}
		}
		if !inc && p == kongproto.PlatformAndroid && hs.AndroidDiscoveryIncomplete {
			inc = true
		}
		if inc {
			out = append(out, p)
		}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func uiColorHex(c ui.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}
