package remotedesktop

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
)

// rdDockSize is how many apps the phone's bar holds beside the whole computer
// and all apps.
const rdDockSize = 3

// rdDockApp is one app on the phone's bar. It keeps its place there: a newly
// opened app takes the place of the one used longest ago.
type rdDockApp struct {
	key  string
	name string
	used time.Time
	// window is the one the user looked at last.
	window uint32
}

// rdAppKey names the app a window belongs to, as rdGroupRunningWindowsOrdered
// does.
func rdAppKey(bundleID string, pid int) string {
	if key := strings.ToLower(strings.TrimSpace(bundleID)); key != "" {
		return key
	}
	return fmt.Sprintf("pid:%d", pid)
}

// rdOpenApps lists the computer's apps that have a window, front to back.
func rdOpenApps(st *remoteDesktopState) []rdRunningAppGroup {
	groups := rdGroupRunningWindowsOrdered(st.windows, st.appLib.remoteApps, "", nil, nil, false)
	return slices.DeleteFunc(groups, func(g rdRunningAppGroup) bool { return len(g.windows) == 0 })
}

// size is how many apps fit on the bar.
func (p *rdPhoneState) size() int {
	if p.room > 0 {
		return p.room
	}
	return rdDockSize
}

// syncDock fills the bar from the apps open on the computer. An app that has
// gone leaves its place to the next one.
func (p *rdPhoneState) syncDock(open []rdRunningAppGroup) {
	if len(open) == 0 {
		return // nothing read yet, or the computer is away for a moment
	}
	onBar := func(key string) bool {
		return slices.ContainsFunc(p.dock, func(a rdDockApp) bool { return a.key == key })
	}
	next := func() (rdDockApp, bool) {
		for _, g := range open {
			if !onBar(g.key) {
				return rdDockApp{key: g.key, name: g.appName}, true
			}
		}
		return rdDockApp{}, false
	}
	p.dock = p.dock[:min(len(p.dock), p.size())]
	for i := 0; i < len(p.dock); {
		if slices.ContainsFunc(open, func(g rdRunningAppGroup) bool { return g.key == p.dock[i].key }) {
			i++
			continue
		}
		if app, ok := next(); ok {
			p.dock[i] = app
			i++
			continue
		}
		p.dock = slices.Delete(p.dock, i, i+1)
	}
	for len(p.dock) < p.size() {
		app, ok := next()
		if !ok {
			return
		}
		p.dock = append(p.dock, app)
	}
}

// useDockApp notes that the user opened a window of an app, and puts the app
// on the bar.
func (p *rdPhoneState) useDockApp(key, name string, window uint32, now time.Time) {
	app := rdDockApp{key: key, name: name, used: now, window: window}
	if i := slices.IndexFunc(p.dock, func(a rdDockApp) bool { return a.key == key }); i >= 0 {
		p.dock[i] = app
		return
	}
	if len(p.dock) < p.size() {
		p.dock = append(p.dock, app)
		return
	}
	oldest := 0
	for i := range p.dock {
		if p.dock[i].used.Before(p.dock[oldest].used) {
			oldest = i
		}
	}
	p.dock[oldest] = app
}

// rdDockWindow is the window an app on the bar opens: the one looked at last,
// else the front one.
func rdDockWindow(app rdDockApp, g rdRunningAppGroup) kongproto.RemoteHostWindow {
	for _, w := range g.windows {
		if w.ID == app.window {
			return w
		}
	}
	return g.windows[0]
}

// rdWindowOn reports whether the middle of a window lies on a display.
func rdWindowOn(w kongproto.RemoteHostWindow, d kongproto.RemoteHostDisplay) bool {
	x, y := w.X+float64(w.Width)/2, w.Y+float64(w.Height)/2
	return x >= d.X && y >= d.Y && x < d.X+float64(d.Width) && y < d.Y+float64(d.Height)
}

func rdDisplayByID(displays []kongproto.RemoteHostDisplay, id uint32) (kongproto.RemoteHostDisplay, bool) {
	for _, d := range displays {
		if d.ID == id {
			return d, true
		}
	}
	return kongproto.RemoteHostDisplay{}, false
}

// rdAskingWindow finds a question open on the computer that the phone's
// picture does not show at a size to read.
func rdAskingWindow(st *remoteDesktopState) (kongproto.RemoteHostWindow, bool) {
	shown, known := rdDisplayByID(st.displays, st.target.DisplayID)
	for _, w := range st.windows {
		if !w.Asking || w.Minimized {
			continue
		}
		if active := st.appLib.activeAppWindow; active != nil && active.ID == w.ID {
			continue
		}
		if known && !st.appLib.appModeHome && rdWindowOn(w, shown) &&
			(st.phone.lookKey == "" || st.phone.askingSeen == w.ID) {
			continue
		}
		return w, true
	}
	return kongproto.RemoteHostWindow{}, false
}

// remoteDesktopShowComputer shows the whole computer, at the question it asks
// when there is one.
func (r *Controller) remoteDesktopShowComputer() {
	st := r.remoteDesktopState()
	_, asking := rdAskingWindow(st)
	if r.remoteDesktopIsAppMode(st) {
		r.remoteDesktopSetViewMode(rdViewModeDesktop)
		if asking && st.client != nil {
			r.remoteDesktopRefreshAppLibrarySession(st)
		}
	}
	if st.target.Kind == "window" && st.client != nil {
		// Only one window was watched.
		if d, ok := kongproto.MainRemoteHostDisplay(st.displays, 0); ok {
			r.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "display", DisplayID: d.ID}, false)
		}
	}
	if asking {
		st.phone.lookAtAsking = time.Now().Add(rdLookAtAskingFor)
		r.lookAtAskingWindow(st)
	}
	r.host.InvalidateAllWindows()
}

// rdLookAtAskingFor is how long after the whole computer came up the part
// shown at reading size still goes to the question: its window moves back to
// the computer's own screen first.
const rdLookAtAskingFor = 6 * time.Second

func (r *Controller) lookAtAskingWindow(st *remoteDesktopState) {
	if st.phone.lookAtAsking.IsZero() || r.remoteDesktopIsAppMode(st) {
		return
	}
	if time.Now().After(st.phone.lookAtAsking) {
		st.phone.lookAtAsking = time.Time{}
		return
	}
	shown, ok := rdDisplayByID(st.displays, st.target.DisplayID)
	if !ok || shown.MadeByKong() || shown.Width <= 0 || shown.Height <= 0 {
		return
	}
	for _, w := range st.windows {
		if w.Asking && !w.Minimized && rdWindowOn(w, shown) {
			st.phone.lookAtAsking, st.phone.askingSeen = time.Time{}, w.ID
			r.remoteDesktopLookAt(st,
				(w.X+float64(w.Width)/2-shown.X)/float64(shown.Width),
				(w.Y+float64(w.Height)/2-shown.Y)/float64(shown.Height))
			return
		}
	}
}

// remoteDesktopShowApp opens a window of an app in the phone's shape.
func (r *Controller) remoteDesktopShowApp(w kongproto.RemoteHostWindow) {
	st := r.remoteDesktopState()
	r.remoteDesktopLeaveComputerView(st)
	r.remoteDesktopFocusAppWindow(w)
}

// remoteDesktopLeaveComputerView goes from the whole computer to its apps,
// without the list of all apps in between.
func (r *Controller) remoteDesktopLeaveComputerView(st *remoteDesktopState) {
	if r.host.IsDesktopPlatform() || r.remoteDesktopIsAppMode(st) {
		return
	}
	st.appLib.viewMode = rdViewModeApp
	st.appLib.appModeHome = false
	st.closeMenus()
	r.remoteDesktopSetViewport(1, 0, 0)
	r.remoteDesktopEnsureAppLibraryRefreshLoopSession(st)
	r.syncRemoteDesktopNativeInteraction()
}
