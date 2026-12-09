//go:build !ios && !android

package main

import (
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/client/hostsys"
	"kong/internal/client/screenapp"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/remotedesktop"
)

// A screen app is one computer's screen running as an app of its own, so that
// it has its own window and Dock icon and Cmd+Tab reaches it. The main app
// starts it (screen_app_host.go), gives it what it needs and keeps everything
// that is saved; the screen app holds only the connection and its window.

const (
	screenAppReportInterval = time.Second
	screenAppReleaseWait    = 2 * time.Second
)

type screenApp struct {
	a    *app
	link *screenapp.Link
	rec  kongproto.HostRecord
	// routes is read by connecting goroutines, so it is swapped, not edited.
	routes atomic.Pointer[map[string]string]
}

func runScreenApp() int {
	link := screenapp.Connect()
	defer link.Close()
	first, ok := <-link.Commands()
	if !ok || first.Kind != screenapp.CommandOpen || first.Host == nil || first.Context == nil {
		log.Print("screen app: the main app sent no computer to show")
		return 1
	}
	if err := useScreenAppDataDir(*first.Host); err != nil {
		log.Printf("screen app: %v", err)
		return 1
	}
	s := newScreenApp(link, *first.Host, *first.Context)
	s.configureLifecycle()
	mygo.App.WhenReady(s.ready)
	if err := mygo.App.Run(); err != nil {
		log.Printf("screen app runtime error: %v", err)
		return 1
	}
	return 0
}

// useScreenAppDataDir gives each computer's app a directory of its own, for its
// window position and its network identity. Sharing the main app's identity
// would take the relay connection away from it.
func useScreenAppDataDir(rec kongproto.HostRecord) error {
	base, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return err
	}
	name := kongproto.Sha256Hex(kit.FirstNonEmptyString(rec.HostID, rec.ID, rec.Label))[:16]
	dir := filepath.Join(base, "screen-apps", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	mygo.App.SetPath(mygo.PathUserData, dir)
	gateway.EnsureClientIrohIdentity(dir)
	return nil
}

func newScreenApp(link *screenapp.Link, rec kongproto.HostRecord, ctx screenapp.Context) *screenApp {
	a := newApp()
	s := &screenApp{a: a, link: link, rec: rec}
	a.subsystems.screenApps.child = true
	a.subsystems.remoteDesktop = remotedesktop.New(&screenAppHost{remoteDesktopHost: &remoteDesktopHost{a: a}, s: s})
	s.apply(ctx)
	return s
}

// route is the endpoint the main app reaches a computer over, or "".
func (s *screenApp) route(recordID string) string {
	if routes := s.routes.Load(); routes != nil {
		return (*routes)[recordID]
	}
	return ""
}

// apply takes the main app's current settings and computers.
func (s *screenApp) apply(ctx screenapp.Context) {
	a := s.a
	prevRec, prevRoute := s.rec, s.route(s.rec.ID)
	a.server.Cfg.StateDir = ctx.StateDir
	a.prefs = ctx.Preferences
	a.material = a.prefs.Interface.EffectiveMaterial(kit.PlatformDesktop)
	a.density = a.prefs.Interface.Density
	a.motion = a.prefs.Interface.Motion
	a.gw.Mu.Lock()
	a.gw.Hosts = ctx.Hosts
	a.gw.Mu.Unlock()
	s.routes.Store(&ctx.Routes)
	a.invalidateThemeCache()
	a.subsystems.devices.ApplyPersonalIrohRelaysToClient()
	if i := slices.IndexFunc(ctx.Hosts, s.isOwnComputer); i >= 0 {
		s.rec = ctx.Hosts[i]
	}
	if a.winLifecycle.runtimeReady {
		a.syncNativeAppearance()
		a.remoteDesktop().FollowRoute(prevRec, s.rec, prevRoute, s.route(s.rec.ID))
		a.invalidateAllWindows()
	}
}

func (s *screenApp) isOwnComputer(rec kongproto.HostRecord) bool {
	return (s.rec.ID != "" && strings.EqualFold(rec.ID, s.rec.ID)) ||
		(s.rec.HostID != "" && strings.EqualFold(rec.HostID, s.rec.HostID))
}

func (s *screenApp) configureLifecycle() {
	a := s.a
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { a.allowQuit = true })
	mygo.App.OnQuitCanceled(func() { a.allowQuit = false })
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		a.remoteDesktop().CloseAll(true)
		a.remoteDesktop().WaitForReleases(screenAppReleaseWait)
	})
	mygo.App.OnWindowAllClosed(s.quitIfDisconnected)
	// Cmd+Tab and the Dock bring back a window sent to the background.
	mygo.App.OnActivate(func(bool) { s.showIfHidden() })
	mygo.App.OnDidBecomeActive(s.showIfHidden)
}

func (s *screenApp) quitIfDisconnected() {
	if !s.a.remoteDesktop().IsOpen() {
		s.quit()
	}
}

func (s *screenApp) quit() {
	s.a.allowQuit = true
	mygo.App.Quit()
}

func (s *screenApp) showIfHidden() {
	a := s.a
	if a.allowQuit || !a.winLifecycle.runtimeReady || !a.remoteDesktop().IsOpen() {
		return
	}
	w := a.winLifecycle.desktopWin
	if w == nil || w.IsDestroyed() || !w.IsVisible() {
		a.remoteDesktop().ShowWindow()
	}
}

func (s *screenApp) ready() {
	a := s.a
	a.winLifecycle.runtimeReady = true
	if a.prefs.Interface.Language != "" {
		mygo.App.SetLocale(a.prefs.Interface.Language)
	}
	a.syncNativeAppearance()
	s.nameInDock()
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu}, {Role: mygo.RoleFileMenu}, {Role: mygo.RoleEditMenu},
		{Role: mygo.RoleViewMenu}, {Role: mygo.RoleWindowMenu},
	}))
	mygo.Power.OnResume(func() { a.remoteDesktop().NotifyNetworkOrHostReady("") })
	mygo.Network.OnChanged(func(st mygo.NetworkStatus) {
		if st.Online {
			a.remoteDesktop().NotifyNetworkOrHostReady("")
		}
	})
	a.remoteDesktop().OpenInWindow(s.rec)
	s.link.Send(screenapp.Event{Kind: screenapp.EventReady})
	go s.serve()
}

// nameInDock names this process after its computer, in the Dock and in Cmd+Tab.
func (s *screenApp) nameInDock() {
	label := kit.FirstDisplayHostLabel(s.rec.Label, s.rec.HostID, s.rec.ID)
	if err := hostsys.SetAppName(label); err != nil {
		log.Printf("screen app: name: %v", err)
	}
	icon, err := remotedesktop.ScreenAppIcon(kit.FirstNonEmptyString(s.rec.HostID, s.rec.ID), label)
	if err == nil {
		err = mygo.App.Dock.SetIcon(icon)
	}
	if err != nil {
		log.Printf("screen app: icon: %v", err)
	}
}

// serve follows the main app until it closes the link or is gone, and keeps it
// told about the session.
func (s *screenApp) serve() {
	tick := time.NewTicker(screenAppReportInterval)
	defer tick.Stop()
	var last screenapp.Report
	for {
		select {
		case command, ok := <-s.link.Commands():
			if !ok {
				mygo.RunOnMain(s.quit)
				return
			}
			mygo.RunOnMain(func() { s.handle(command) })
		case <-tick.C:
			mygo.RunOnMain(func() {
				if report, ok := s.a.remoteDesktop().ScreenReport(); ok && report != last {
					last = report
					s.link.Send(screenapp.Event{Kind: screenapp.EventReport, Report: &report})
				}
			})
		}
	}
}

func (s *screenApp) handle(command screenapp.Command) {
	switch {
	case command.Kind == screenapp.CommandContext && command.Context != nil:
		s.apply(*command.Context)
	case command.Kind == screenapp.CommandShow:
		s.a.remoteDesktop().ShowWindow()
	case command.Kind == screenapp.CommandMiniMonitor:
		s.a.remoteDesktop().ToggleMiniMonitor()
	case command.Kind == screenapp.CommandClose:
		s.quit()
	}
}

// drawScreenAppWindow draws a screen app's window: with no main window beside
// it, it also carries the sign-in prompts and notices.
func (a *app) drawScreenAppWindow(c *ui.Context) {
	a.wsCtrl().UpdateViewportProfile(c)
	p := a.themePalette(c.Theme().Dark, kit.Colors(c.Theme().Dark))
	a.remoteDesktop().WindowView(c)
	a.subsystems.devices.RenderSSHPromptOverlay(c, p)
	a.shell().RenderWindowPillToasts(c, p)
}
