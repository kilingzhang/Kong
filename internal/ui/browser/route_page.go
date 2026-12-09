package browser

import (
	"errors"
	"strconv"
	"strings"

	"github.com/egoist/mygo"

	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	"kong/locales"
)

// routeFailure is why a navigation could not go through the other computer.
type routeFailure struct {
	// port is the localhost port the navigation needed here.
	port int
	err  error
}

func (f *routeFailure) text(tx locales.Messages, host string) string {
	switch {
	case errors.Is(f.err, nodebridge.ErrPortInUse):
		return tx.RpBrowserRoutePortInUse(strconv.Itoa(f.port), host)
	case errors.Is(f.err, nodebridge.ErrPortReserved):
		return tx.RpBrowserRoutePortReserved(strconv.Itoa(f.port), host)
	case errors.Is(f.err, kongrpc.ErrBrowseUnsupported):
		return tx.RpBrowserRouteOutdated(host)
	}
	return tx.RpBrowserRouteUnreachable(host, f.err.Error())
}

// errorText is what went wrong with the page, "" if nothing did.
func (s *PageSurface) errorText(tx locales.Messages) string {
	if s.routeFailure != nil && s.route != nil {
		return s.routeFailure.text(tx, s.route.Label())
	}
	return s.BrowserErr
}

// loopbackPort returns the port of a localhost address.
func loopbackPort(rawURL string) (int, bool) {
	port, _, ok := nodebridge.ParseLocalhostURL(rawURL)
	return port, ok
}

// navigateThroughRoute loads norm through the computer the page's session runs
// on; false when the page loads from this one.
func (c *Controller) navigateThroughRoute(s *PageSurface, norm string) bool {
	if s.route == nil {
		lease, ok := c.OpenRoute(s.BrowserNodeID)
		if !ok {
			return false
		}
		s.route = lease
		c.releaseLoopbackBridge(s)
	}
	// A server bound to every address is reached as localhost.
	norm = strings.Replace(norm, "://0.0.0.0", "://localhost", 1)
	s.BrowserURL, s.BrowserDraft = norm, norm
	s.routeSeq++
	s.routePending, s.routeFailure = true, nil
	lease, seq := s.route, s.routeSeq
	superseded := func() bool { return s.route != lease || s.routeSeq != seq }
	port, local := loopbackPort(norm)
	load := func(opts mygo.PageOptions, err error) {
		if superseded() {
			return
		}
		s.routePending = false
		if err != nil {
			s.routeFailure = &routeFailure{port: port, err: err}
		} else {
			c.loadRouted(s, opts, norm)
		}
		c.host.InvalidateAllWindows()
	}
	lease.WhenReady(func(opts mygo.PageOptions, err error) {
		if superseded() {
			return
		}
		if err == nil && local {
			lease.Forward(port, load)
			return
		}
		load(opts, err)
	})
	return true
}

// loadRouted loads rawURL in the page's view, making one on the route first.
func (c *Controller) loadRouted(s *PageSurface, opts mygo.PageOptions, rawURL string) {
	window := c.host.MainWindow()
	if !c.host.RuntimeReady() || window == nil || window.IsDestroyed() {
		return
	}
	if s.BrowserView == nil || s.BrowserView.IsDestroyed() {
		wv, err := window.NewWebView(mygo.WebViewOptions{BackgroundColor: c.pageBackground(), Page: opts})
		if err != nil {
			s.BrowserErr = err.Error()
			return
		}
		s.BrowserView = wv
		c.bindBrowserPageHandlers(s, wv)
		s.route.Attach(wv)
	}
	if err := s.BrowserView.Page().LoadURL(rawURL); err != nil {
		s.BrowserErr = err.Error()
	}
}
