package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"time"

	"kong/internal/client/hostsys"
	"kong/internal/client/screenapp"
	"kong/internal/kongproto"
	"kong/internal/ui/remotedesktop"
)

// The main app's side of the screen apps (screen_app.go): it starts one for
// each computer the user opens, tells it what changes, and does what it asks.

const (
	// screenAppSyncInterval is how often changed settings and computers reach
	// the screen apps.
	screenAppSyncInterval = 2 * time.Second
	// screenAppQuitWait is how long quitting waits for the screen apps.
	screenAppQuitWait = 3 * time.Second
)

type screenAppsState struct {
	// command builds the process of a new screen app; nil where screens stay
	// in this process.
	command func() (*exec.Cmd, error)
	// child marks a process that is itself a screen app.
	child bool
	live  []*screenAppProcess
	// sent is the context the screen apps last got.
	sent     []byte
	stopSync chan struct{}
}

// screenAppProcess is one running screen app.
type screenAppProcess struct {
	a      *app
	proc   *screenapp.Process
	report screenapp.Report
}

// screenAppCommand starts this same program as a screen app, so that it shares
// the app's signature, permissions and keychain.
func screenAppCommand(slot string) func() (*exec.Cmd, error) {
	return func() (*exec.Cmd, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return exec.Command(exe, screenapp.Arg, "--slot="+slot), nil
	}
}

func (h *remoteDesktopHost) ScreenAppsAvailable() bool {
	return h.a.subsystems.screenApps.command != nil
}

func (h *remoteDesktopHost) StartScreenApp(rec kongproto.HostRecord, onExit func()) (remotedesktop.ScreenApp, error) {
	a := h.a
	cmd, err := a.subsystems.screenApps.command()
	if err != nil {
		return nil, err
	}
	s := &screenAppProcess{a: a}
	s.proc, err = screenapp.Start(screenapp.StartOptions{
		Command: cmd,
		OnEvent: func(e screenapp.Event) { a.shell().RunOnMain(func() { s.handle(e) }) },
		OnExit: func() {
			a.shell().RunOnMain(func() {
				a.dropScreenApp(s)
				onExit()
			})
		},
	})
	if err != nil {
		return nil, err
	}
	ctx := a.screenAppContext()
	s.proc.Send(screenapp.Command{Kind: screenapp.CommandOpen, Host: &rec, Context: &ctx})
	a.subsystems.screenApps.live = append(a.subsystems.screenApps.live, s)
	a.startScreenAppSync()
	return s, nil
}

func (h *remoteDesktopHost) MainAppDock() func() { return nil }

func (h *remoteDesktopHost) OpensInPanel(key string) bool {
	return slices.Contains(h.a.prefs.RemoteDesktop.PanelHosts, key)
}

func (h *remoteDesktopHost) SetOpensInPanel(key string, inPanel bool) {
	if h.OpensInPanel(key) == inPanel {
		return
	}
	hosts := slices.Clone(h.a.prefs.RemoteDesktop.PanelHosts)
	if inPanel {
		hosts = append(hosts, key)
	} else {
		hosts = slices.DeleteFunc(hosts, func(k string) bool { return k == key })
	}
	h.a.prefs.RemoteDesktop.PanelHosts = hosts
	h.a.preferencesChanged()
}

func (s *screenAppProcess) Show() {
	s.proc.Send(screenapp.Command{Kind: screenapp.CommandShow})
	hostsys.ActivateProcess(s.proc.PID())
}

func (s *screenAppProcess) ToggleMiniMonitor() {
	s.proc.Send(screenapp.Command{Kind: screenapp.CommandMiniMonitor})
}

func (s *screenAppProcess) Close() { s.proc.Close() }

func (s *screenAppProcess) Report() screenapp.Report { return s.report }

// handle does what a screen app asked, on the UI thread.
func (s *screenAppProcess) handle(e screenapp.Event) {
	a := s.a
	host := &remoteDesktopHost{a: a}
	switch {
	case e.Kind == screenapp.EventReady:
		hostsys.ActivateProcess(s.proc.PID())
	case e.Kind == screenapp.EventReport && e.Report != nil:
		changed := s.report.Phase != e.Report.Phase
		s.report = *e.Report
		if changed {
			a.shell().SyncTrayMenu()
		}
		a.invalidateAllWindows()
	case e.Kind == screenapp.EventHostPrefs && e.Host != nil:
		host.SaveHostRemoteDesktopPrefs(*e.Host)
	case e.Kind == screenapp.EventWake && e.Host != nil:
		host.WakeHost(e.Host.ID)
	case e.Kind == screenapp.EventPrefs && e.Prefs != nil:
		next := *e.Prefs
		next.PanelHosts = a.prefs.RemoteDesktop.PanelHosts
		a.prefs.RemoteDesktop = next
		a.preferencesChanged()
	case e.Kind == screenapp.EventDock:
		a.wsCtrl().OpenMainWindow()
		a.remoteDesktop().TakeIntoPanel(s)
	case e.Kind == screenapp.EventSnapshot && e.Snapshot != nil:
		host.SendSnapshotToActiveSession(e.Snapshot.PNG, e.Snapshot.Title)
	case e.Kind == screenapp.EventSettings:
		a.wsCtrl().OpenMainWindow()
		host.OpenSettingsCategory(e.Section)
	case e.Kind == screenapp.EventDiagnostic && e.Diagnostic != nil:
		host.RecordDiagnostic(e.Diagnostic.Category, e.Diagnostic.Event, e.Diagnostic.Fields)
	}
}

func (a *app) screenAppContext() screenapp.Context {
	ctx := screenapp.Context{
		StateDir:    a.server.Cfg.StateDir,
		Preferences: a.prefs,
		Hosts:       a.remoteDesktop().DialableHosts(),
		Links:       map[string]screenapp.HostLink{},
	}
	for _, rec := range ctx.Hosts {
		if conn, ok := a.gwMgr().RemoteConnSnapshot(rec.ID); ok {
			ctx.Links[rec.ID] = screenapp.HostLink{
				Path: conn.LinkPath, Connected: conn.Connected, Connecting: conn.Connecting,
				LastSeenMs: conn.Presence.LastSeenMs, Wake: a.gwMgr().WakeStateOf(rec.ID),
			}
		}
	}
	return ctx
}

// syncScreenApps sends the screen apps the context if it has changed.
func (a *app) syncScreenApps() {
	state := &a.subsystems.screenApps
	if len(state.live) == 0 {
		return
	}
	ctx := a.screenAppContext()
	encoded, err := json.Marshal(ctx)
	if err != nil || bytes.Equal(encoded, state.sent) {
		return
	}
	state.sent = encoded
	for _, s := range state.live {
		s.proc.Send(screenapp.Command{Kind: screenapp.CommandContext, Context: &ctx})
	}
}

func (a *app) startScreenAppSync() {
	state := &a.subsystems.screenApps
	if state.stopSync != nil {
		return
	}
	stop := make(chan struct{})
	state.stopSync = stop
	go func() {
		tick := time.NewTicker(screenAppSyncInterval)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				a.shell().RunOnMain(a.syncScreenApps)
			}
		}
	}()
}

func (a *app) dropScreenApp(s *screenAppProcess) {
	state := &a.subsystems.screenApps
	state.live = slices.DeleteFunc(state.live, func(o *screenAppProcess) bool { return o == s })
	if len(state.live) == 0 && state.stopSync != nil {
		close(state.stopSync)
		state.stopSync, state.sent = nil, nil
	}
	a.shell().SyncTrayMenu()
}

// waitForScreenApps waits for closing screen apps to quit. One still running
// when this app exits would be what macOS brings forward instead of starting
// Kong again after an update.
func (a *app) waitForScreenApps(timeout time.Duration) {
	deadline := time.After(timeout)
	for _, s := range a.subsystems.screenApps.live {
		select {
		case <-s.proc.Done():
		case <-deadline:
			return
		}
	}
}
