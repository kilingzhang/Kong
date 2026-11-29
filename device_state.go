package main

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

	"kong/internal/devicesvc"
	"kong/internal/nodebridge"

	"kong/internal/client/viewerhtml"
	"kong/internal/kongrpc"
)

type (
	deviceViewerEvent   = nodebridge.DeviceViewerEvent
	deviceEventLogEntry = nodebridge.DeviceEventLogEntry
)

type deviceTargetRef struct {
	ServerID string
	HostID   string
	DeviceID string
	Platform devicesvc.Platform
	Name     string
}

func (r *deviceTargetRef) key() string {
	if r == nil {
		return ""
	}
	return normalizeServerID(r.ServerID) + "\x00" + r.HostID + "\x00" + r.DeviceID
}

type deviceViewerLiveState struct {
	Status         string // "connecting" | "streaming" | "error"
	Detail         string
	MjpegMode      bool
	InputConnected bool
	ScreenWidth    int
	ScreenHeight   int
	Orientation    string
}

type serverDeviceClientState struct {
	loaded          bool
	loading         bool
	loadErr         string
	state           devicesvc.ServiceState
	pendingOp       string // "hub" | "agent" | "check" | "complete" | "list" | "update-hub" | "update-agent"
	pendingDeviceID string
	opErr           string
	updateErr       string
	updateErrTool   string

	// Setup wizard step (0=hub, 1=simulators, 2=agent)
	wizardStep int

	// Dismissed discovery warning causes by hostID
	dismissedWarn map[string]string
	warnPopoverID string

	// Cached live device detail & actions (keyed by hostID+"\x00"+deviceID)
	details       map[string]*devicesvc.DeviceDetail
	detailLoading map[string]bool
	actionBusy    map[string]bool
	actionErr     map[string]string
	foregrounds   map[string]*devicesvc.ForegroundApp
	eventLogs     map[string][]deviceEventLogEntry

	// Settings SSH host editor & connection test
	sshEditorOpen    bool
	sshEditingID     string
	sshDraftLabel    string
	sshDraftTarget   string
	sshDraftIdentity string
	sshDraftPort     string
	sshDraftErr      string
	sshSaveBusy      bool
	sshTestBusyID    string
	sshTestResults   map[string]*devicesvc.HostSummary
	sshTestErrors    map[string]string
}

type deviceFloatingState struct {
	open           bool
	serverID       string
	threadID       string
	anchorBlockID  string
	target         deviceTargetRef
	viewID         string
	webView        *mygo.WebView
	webViewURL     string
	webViewTheme   string
	x, y           float32
	w, h           float32
	positioned     bool
	dragging       bool
	dragBaseX      float32
	dragBaseY      float32
	resizing       bool
	resizeBaseW    float32
	resizeBaseH    float32
	screenshotBusy bool
}

type deviceUIState struct {
	servers            map[string]*serverDeviceClientState
	bridgeInited       bool
	viewerState        map[string]deviceViewerLiveState // viewID -> live state
	viewerTargetByID   map[string]deviceTargetRef       // viewID -> target
	knownAgentSessions map[string]bool                  // serverID+"\x00"+threadID+"\x00"+hostID+"\x00"+deviceID
	floating           deviceFloatingState
	nextViewSeq        int
}

func (a *app) autoShowFloatingDevicePreview() bool {
	if a == nil || a.prefs.Interface.AutoShowFloatingDevicePreview == nil {
		return true
	}
	return *a.prefs.Interface.AutoShowFloatingDevicePreview
}

func (a *app) ensureDeviceUIState(serverID string) *serverDeviceClientState {
	sid := normalizeServerID(serverID)
	if a.subsystems.deviceUI.servers == nil {
		a.subsystems.deviceUI.servers = make(map[string]*serverDeviceClientState)
	}
	if a.subsystems.deviceUI.viewerState == nil {
		a.subsystems.deviceUI.viewerState = make(map[string]deviceViewerLiveState)
	}
	if a.subsystems.deviceUI.viewerTargetByID == nil {
		a.subsystems.deviceUI.viewerTargetByID = make(map[string]deviceTargetRef)
	}
	if a.subsystems.deviceUI.knownAgentSessions == nil {
		a.subsystems.deviceUI.knownAgentSessions = make(map[string]bool)
	}
	if !a.subsystems.deviceUI.bridgeInited {
		a.subsystems.deviceUI.bridgeInited = true
		a.nodeBridge.ConfigureDeviceViewer(viewerhtml.PageHTML, func(evNodeID string, ev deviceViewerEvent) {
			evServerID := normalizeServerID(evNodeID)
			a.postHubUIUpdate(func() {
				a.handleDeviceViewerEvent(evServerID, ev)
			})
		})
	}
	st, ok := a.subsystems.deviceUI.servers[sid]
	if !ok || st == nil {
		st = &serverDeviceClientState{
			dismissedWarn:  make(map[string]string),
			details:        make(map[string]*devicesvc.DeviceDetail),
			detailLoading:  make(map[string]bool),
			actionBusy:     make(map[string]bool),
			actionErr:      make(map[string]string),
			foregrounds:    make(map[string]*devicesvc.ForegroundApp),
			eventLogs:      make(map[string][]deviceEventLogEntry),
			sshTestResults: make(map[string]*devicesvc.HostSummary),
			sshTestErrors:  make(map[string]string),
		}
		a.subsystems.deviceUI.servers[sid] = st
	}
	return st
}

func (a *app) handleDeviceViewerEvent(serverID string, ev deviceViewerEvent) {
	if ev.ViewID == "" {
		return
	}
	st := a.ensureDeviceUIState(serverID)
	cur := a.subsystems.deviceUI.viewerState[ev.ViewID]
	target, hasTarget := a.subsystems.deviceUI.viewerTargetByID[ev.ViewID]
	devKey := target.HostID + "\x00" + target.DeviceID

	switch ev.Type {
	case "status":
		cur.Status = ev.Status
		cur.Detail = ev.Detail
		if ev.MjpegMode != nil {
			cur.MjpegMode = *ev.MjpegMode
		}
		a.subsystems.deviceUI.viewerState[ev.ViewID] = cur
	case "input":
		if ev.InputConnected != nil {
			cur.InputConnected = *ev.InputConnected
		}
		a.subsystems.deviceUI.viewerState[ev.ViewID] = cur
	case "screen":
		cur.ScreenWidth = ev.Width
		cur.ScreenHeight = ev.Height
		cur.Orientation = ev.Orientation
		a.subsystems.deviceUI.viewerState[ev.ViewID] = cur
	case "foreground":
		if hasTarget {
			st.foregrounds[devKey] = ev.ForegroundApp
		}
	case "eventLog":
		if hasTarget {
			if ev.EventLogReset {
				st.eventLogs[devKey] = append([]deviceEventLogEntry(nil), ev.EventLogItems...)
			} else {
				merged := append(st.eventLogs[devKey], ev.EventLogItems...)
				if len(merged) > 100 {
					merged = merged[len(merged)-100:]
				}
				st.eventLogs[devKey] = merged
			}
		}
	}
	a.invalidateAllWindows()
}

func (a *app) handleDeviceStateChangedEvent(serverID string, raw json.RawMessage) {
	var snap devicesvc.ServiceState
	if json.Unmarshal(raw, &snap) != nil {
		return
	}
	a.applyDeviceServiceState(serverID, snap)
}

func (a *app) applyDeviceServiceState(serverID string, snap devicesvc.ServiceState) {
	sid := normalizeServerID(serverID)
	st := a.ensureDeviceUIState(sid)
	if st.loaded && snap.Revision > 0 && snap.Revision < st.state.Revision {
		return
	}
	wasLoaded := st.loaded
	var prevSessions []devicesvc.DeviceSession
	if wasLoaded {
		prevSessions = append([]devicesvc.DeviceSession(nil), st.state.Sessions...)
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
			// Close floating preview if it matches the ended session.
			f := &a.subsystems.deviceUI.floating
			if f.open && normalizeServerID(f.serverID) == sid &&
				f.target.HostID == prev.HostID && f.target.DeviceID == prev.DeviceID &&
				(f.threadID == prev.ThreadID || !remainingByDevice[dk]) {
				a.closeFloatingDevice()
			}
			// Return matching right-panel workspace surface cleanly to the picker.
			if a.paneMaps.rightPanels != nil {
				for rpID, rp := range a.paneMaps.rightPanels {
					if rp == nil {
						continue
					}
					ownerThread := ""
					if a.layout != nil {
						if rpBlk := a.layout.Blocks[rpID]; rpBlk != nil {
							if owner := a.resolveRightPanelOwnerChat(a.layout, rpBlk); owner != nil {
								ownerThread = strings.TrimSpace(owner.SessionID)
							}
						}
					}
					for _, surf := range rp.surfaces {
						if surf == nil || surf.Kind != rpKindDevice || surf.devView.DeviceTarget == nil {
							continue
						}
						if normalizeServerID(surf.devView.DeviceTarget.ServerID) != sid ||
							surf.devView.DeviceTarget.HostID != prev.HostID ||
							surf.devView.DeviceTarget.DeviceID != prev.DeviceID {
							continue
						}
						if ownerThread == prev.ThreadID || !remainingByDevice[dk] {
							a.detachSurfaceDeviceView(surf)
							surf.devView.DeviceTarget = nil
							surf.Title = a.msg().RpSurfaceDevice()
						}
					}
				}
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
		if !a.subsystems.deviceUI.knownAgentSessions[k] {
			a.subsystems.deviceUI.knownAgentSessions[k] = true
			a.onAgentOpenedDeviceSession(sid, sess, snap)
		}
	}
	for k := range a.subsystems.deviceUI.knownAgentSessions {
		if strings.HasPrefix(k, sid+"\x00") && !activeAgentKeys[k] {
			delete(a.subsystems.deviceUI.knownAgentSessions, k)
		}
	}
}

func (a *app) onAgentOpenedDeviceSession(serverID string, sess devicesvc.DeviceSession, snap devicesvc.ServiceState) {
	devName := sess.DeviceID
	for _, d := range snap.Devices {
		if d.HostID == sess.HostID && d.ID == sess.DeviceID {
			devName = d.Name
			break
		}
	}
	target := deviceTargetRef{
		ServerID: serverID,
		HostID:   sess.HostID,
		DeviceID: sess.DeviceID,
		Platform: sess.Platform,
		Name:     devName,
	}
	anchorID := a.findChatBlockIDForSession(serverID, sess.ThreadID)
	if a.autoShowFloatingDevicePreview() && a.isDesktopPlatform() {
		a.openFloatingDevice(target, sess.ThreadID, anchorID)
		return
	}
	if anchorID != "" {
		a.openRightPanelDeviceTarget(anchorID, target)
	}
}

func (a *app) findChatBlockIDForSession(serverID, sessionID string) string {
	if a == nil || a.layout == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	wantSID := normalizeServerID(serverID)
	for id, blk := range a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		blkServer := normalizeServerID(blk.ServerID)
		if blkServer == wantSID && (blk.SessionID == sessionID || strings.HasSuffix(blk.SessionID, "::"+sessionID)) {
			return id
		}
	}
	if win := a.layout.activeWindow(); win != nil && win.FocusedBlockID != "" {
		return win.FocusedBlockID
	}
	return ""
}

func (a *app) ensureDeviceStateLoaded(serverID string, force bool) {
	sid := normalizeServerID(serverID)
	st := a.ensureDeviceUIState(sid)
	if !force && (st.loaded || st.loading) {
		return
	}
	if !a.hasControlBackendFor(sid) {
		return
	}
	st.loading = true
	st.loadErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var snap devicesvc.ServiceState
		_, err := a.callServerNode(ctx, sid, "device.state", nil, &snap)
		a.postHubUIUpdate(func() {
			cur := a.ensureDeviceUIState(sid)
			cur.loading = false
			if err != nil {
				cur.loadErr = err.Error()
			} else {
				a.applyDeviceServiceState(sid, snap)
				// If device support is already enabled & idle, probe devices automatically once.
				if snap.HostStatus != devicesvc.HostStatusDisabled && len(snap.Devices) == 0 && cur.pendingOp == "" {
					a.refreshDeviceListAsync(sid, devicesvc.ListInput{})
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) refreshDeviceListAsync(serverID string, in devicesvc.ListInput) {
	sid := normalizeServerID(serverID)
	st := a.ensureDeviceUIState(sid)
	if !a.hasControlBackendFor(sid) {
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
		var snap devicesvc.ServiceState
		_, err := a.callServerNode(ctx, sid, "device.list", in, &snap)
		a.postHubUIUpdate(func() {
			cur := a.ensureDeviceUIState(sid)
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
				a.applyDeviceServiceState(sid, snap)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) configureDeviceAsync(serverID, kind string, in devicesvc.ConfigureInput, onDone func(ok bool)) {
	sid := normalizeServerID(serverID)
	st := a.ensureDeviceUIState(sid)
	if !a.hasControlBackendFor(sid) {
		return
	}
	st.pendingOp = kind
	st.opErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var snap devicesvc.ServiceState
		_, err := a.callServerNode(ctx, sid, "device.configure", in, &snap)
		a.postHubUIUpdate(func() {
			cur := a.ensureDeviceUIState(sid)
			if cur.pendingOp == kind {
				cur.pendingOp = ""
			}
			if err != nil {
				cur.opErr = err.Error()
				if onDone != nil {
					onDone(false)
				}
			} else {
				a.applyDeviceServiceState(sid, snap)
				if onDone != nil {
					onDone(true)
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) openDeviceForSurfaceAsync(rpID string, surf *rightPanelSurface, serverID, threadID string, dev devicesvc.DeviceSummary) {
	sid := normalizeServerID(serverID)
	st := a.ensureDeviceUIState(sid)
	if !a.hasControlBackendFor(sid) {
		st.opErr = a.msg().TrayServerDisconnected()
		a.invalidateAllWindows()
		return
	}
	st.pendingDeviceID = dev.HostID + "\x00" + dev.ID
	st.opErr = ""
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		var sess devicesvc.DeviceSession
		_, err := a.callServerNode(ctx, sid, "device.open", devicesvc.OpenInput{
			ThreadID: threadID,
			HostID:   dev.HostID,
			DeviceID: dev.ID,
			Platform: dev.Platform,
		}, &sess)
		a.postHubUIUpdate(func() {
			cur := a.ensureDeviceUIState(sid)
			cur.pendingDeviceID = ""
			if err != nil {
				cur.opErr = err.Error()
			} else if surf != nil {
				surf.devView.DeviceTarget = &deviceTargetRef{
					ServerID: sid,
					HostID:   sess.HostID,
					DeviceID: sess.DeviceID,
					Platform: sess.Platform,
					Name:     dev.Name,
				}
				surf.Title = dev.Name
				surf.devView.DeviceToolsOpen = false
				surf.devView.DeviceAxOverlay = false
				a.refreshDeviceDetailAsync(sid, sess.HostID, sess.DeviceID, true)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) closeDeviceSessionAsync(serverID, threadID, hostID, deviceID string, shutdown bool, onDone func()) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone()
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, sid, "device.close", devicesvc.CloseInput{
			ThreadID: threadID,
			HostID:   hostID,
			DeviceID: deviceID,
			Shutdown: shutdown,
		}, nil)
		a.postHubUIUpdate(func() {
			cur := a.ensureDeviceUIState(sid)
			if err != nil {
				cur.opErr = err.Error()
			} else if onDone != nil {
				onDone()
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) refreshDeviceDetailAsync(serverID, hostID, deviceID string, force bool) {
	sid := normalizeServerID(serverID)
	st := a.ensureDeviceUIState(sid)
	key := hostID + "\x00" + deviceID
	if !force && (st.detailLoading[key] || st.details[key] != nil) {
		return
	}
	if !a.hasControlBackendFor(sid) {
		return
	}
	st.detailLoading[key] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var det devicesvc.DeviceDetail
		_, err := a.callServerNode(ctx, sid, "device.detail", devicesvc.DetailInput{HostID: hostID, DeviceID: deviceID}, &det)
		a.postHubUIUpdate(func() {
			cur := a.ensureDeviceUIState(sid)
			cur.detailLoading[key] = false
			if err == nil {
				d := det
				cur.details[key] = &d
				if d.ForegroundApp != nil {
					cur.foregrounds[key] = d.ForegroundApp
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) runDeviceActionAsync(serverID, hostID, deviceID string, in devicesvc.ActionInput) {
	sid := normalizeServerID(serverID)
	st := a.ensureDeviceUIState(sid)
	key := hostID + "\x00" + deviceID
	if !a.hasControlBackendFor(sid) {
		return
	}
	in.HostID = hostID
	in.DeviceID = deviceID
	st.actionBusy[key] = true
	st.actionErr[key] = ""
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var det devicesvc.DeviceDetail
		_, err := a.callServerNode(ctx, sid, "device.action", in, &det)
		a.postHubUIUpdate(func() {
			cur := a.ensureDeviceUIState(sid)
			cur.actionBusy[key] = false
			if err != nil {
				cur.actionErr[key] = err.Error()
			} else {
				d := det
				cur.details[key] = &d
				if d.ForegroundApp != nil {
					cur.foregrounds[key] = d.ForegroundApp
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

var reScreenshotSanitize = regexp.MustCompile(`[^a-zA-Z0-9-]+`)

func (a *app) saveDeviceScreenshotAsync(serverID, hostID, deviceID, deviceName string, onDone func()) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		if onDone != nil {
			onDone()
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		var out devicesvc.ScreenshotOutput
		_, err := a.callServerNode(ctx, sid, "device.screenshot", devicesvc.ScreenshotInput{HostID: hostID, DeviceID: deviceID}, &out)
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
		a.postHubUIUpdate(func() {
			if onDone != nil {
				onDone()
			}
			tx := a.msg()
			if err != nil {
				a.queueToast("error", tx.DevScreenshotFailed(), err.Error())
			} else {
				a.queueToast("success", tx.DevScreenshotSaved(), filepath.Base(savedPath))
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) evalDeviceWebView(wv *mygo.WebView, js string) {
	if wv == nil || wv.IsDestroyed() {
		return
	}
	page := wv.Page()
	if page == nil {
		return
	}
	go func() { _, _ = page.Eval(js) }()
}

type ensureDeviceWebViewOpts struct {
	cur       **mygo.WebView
	curURL    *string
	curTheme  *string
	viewID    string
	target    deviceTargetRef
	dark      bool
	accentHex string
	floating  bool
}

func (a *app) ensureDeviceWebView(win *mygo.Window, o ensureDeviceWebViewOpts) *mygo.WebView {
	cur, curURL, curTheme, viewID, target, dark, accentHex, floating :=
		o.cur, o.curURL, o.curTheme, o.viewID, o.target, o.dark, o.accentHex, o.floating
	if !a.winLifecycle.runtimeReady || win == nil || win.IsDestroyed() {
		return nil
	}
	themeStr := "light"
	if dark {
		themeStr = "dark"
	}
	a.ensureDeviceUIState(target.ServerID)
	wantURL, err := a.nodeBridge.EnsureDeviceViewerURL(
		func() *kongrpc.Client {
			return a.activeKongdClient()
		},
		nodebridge.DeviceViewerParams{
			NodeID:    a.targetNodeID(target.ServerID),
			ViewID:    viewID,
			HostID:    target.HostID,
			DeviceID:  target.DeviceID,
			Platform:  target.Platform,
			Name:      target.Name,
			Dark:      dark,
			AccentHex: accentHex,
			Floating:  floating,
		},
	)
	if err != nil {
		return nil
	}
	a.subsystems.deviceUI.viewerTargetByID[viewID] = target
	if *cur != nil && !(*cur).IsDestroyed() {
		if *curURL != wantURL {
			if *curTheme != themeStr && sameDeviceViewerIdentity(*curURL, wantURL) {
				*curTheme = themeStr
				*curURL = wantURL
				a.evalDeviceWebView(*cur, fmt.Sprintf("window.__kongDevice && window.__kongDevice.setTheme(%q, %q)", themeStr, accentHex))
				return *cur
			}
			(*cur).Destroy()
			*cur = nil
		} else {
			return *cur
		}
	}
	bg := "#f6f7fb"
	if dark {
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

func sameDeviceViewerIdentity(aURL, bURL string) bool {
	pa, errA := parseDeviceViewerKey(aURL)
	pb, errB := parseDeviceViewerKey(bURL)
	return errA == nil && errB == nil && pa == pb
}

func parseDeviceViewerKey(raw string) (string, error) {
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

func deviceHubReadiness(st devicesvc.ServiceState) (ready bool, busy bool) {
	if st.HostStatus == devicesvc.HostStatusReady {
		ready = true
	}
	for _, hs := range st.HostStatuses {
		if hs.Status == devicesvc.HostStatusReady {
			ready = true
		}
	}
	if !ready {
		if st.HostStatus == devicesvc.HostStatusInstalling || st.HostStatus == devicesvc.HostStatusStarting {
			busy = true
		}
		for _, hs := range st.HostStatuses {
			if hs.Status == devicesvc.HostStatusInstalling || hs.Status == devicesvc.HostStatusStarting {
				busy = true
			}
		}
	}
	return ready, busy
}

func deviceIncompletePlatforms(hs devicesvc.HostStatusEntry) []devicesvc.Platform {
	if hs.Status != devicesvc.HostStatusReady {
		return nil
	}
	var out []devicesvc.Platform
	for _, p := range []devicesvc.Platform{devicesvc.PlatformIOS, devicesvc.PlatformAndroid} {
		inc := false
		for _, ip := range hs.IncompletePlatforms {
			if ip == p {
				inc = true
				break
			}
		}
		if !inc && p == devicesvc.PlatformAndroid && hs.AndroidDiscoveryIncomplete {
			inc = true
		}
		if inc {
			out = append(out, p)
		}
	}
	return out
}

func uiColorHex(c ui.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}
