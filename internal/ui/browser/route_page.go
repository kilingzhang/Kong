package browser

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/egoist/mygo"

	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	"kong/internal/transport/portfwd"
	"kong/internal/ui/kit"
	"kong/locales"
)

// routeFailure is why a navigation could not go through the other computer.
type routeFailure struct {
	// port is the localhost port the navigation needed here.
	port int
	// site is the address that did not load, "" when the route never started.
	site string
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
	case f.site != "":
		return f.siteText(tx, host)
	}
	return tx.RpBrowserRouteUnreachable(host)
}

func (f *routeFailure) siteText(tx locales.Messages, host string) string {
	switch portfwd.BrowseReasonOf(f.err) {
	case portfwd.BrowseOffline:
		return tx.RpBrowserRouteUnreachable(host)
	case portfwd.BrowseTimeout:
		return tx.RpBrowserRouteSiteTimeout(host, f.site)
	case portfwd.BrowseRefused:
		return tx.RpBrowserRouteSiteRefused(host, f.site)
	case portfwd.BrowseNotFound:
		return tx.RpBrowserRouteSiteNotFound(host, f.site)
	case portfwd.BrowseProxy:
		return tx.RpBrowserRouteSiteProxy(host, f.site)
	case portfwd.BrowseBlocked:
		return tx.RpBrowserRouteSiteBlocked(f.site)
	case portfwd.BrowseNoAnswer:
		return tx.RpBrowserRouteSiteNoAnswer(host, f.site)
	}
	return tx.RpBrowserRouteSiteFailed(host, f.site)
}

// loadFailed records why s did not load: what the route knows when it is to
// blame, otherwise what the web engine says.
func (c *Controller) loadFailed(s *PageSurface, loadErr *mygo.LoadError) {
	s.Loading = false
	s.BrowserErr = kit.FirstNonEmptyString(strings.TrimSpace(loadErr.Description), "Failed to load page.")
	fields := map[string]any{"engine_code": loadErr.Code}
	if s.route != nil {
		rawURL := kit.FirstNonEmptyString(strings.TrimSpace(loadErr.URL), s.BrowserURL)
		fields["through"] = s.route.r.nodeID
		if err := s.route.takeFailure(rawURL); err != nil {
			site := rawURL
			if u, uErr := url.Parse(rawURL); uErr == nil && u.Host != "" {
				site = u.Host
			}
			s.routeFailure = &routeFailure{site: site, err: err}
			fields["reason"] = string(portfwd.BrowseReasonOf(err))
		}
	}
	// The log leaves the site out: it may be shared in a bug report.
	c.host.RecordDiag("browser", "page_load_failed", fields)
}

// errorText is what went wrong with the page, "" if nothing did.
func (s *PageSurface) errorText(tx locales.Messages) string {
	if s.routeFailure != nil && s.route != nil {
		return s.routeFailure.text(tx, s.route.Label())
	}
	return s.BrowserErr
}

// errorDetail is the technical cause behind errorText, "" when the message
// already says all there is.
func (s *PageSurface) errorDetail() string {
	if s == nil || s.routeFailure == nil || s.routeFailure.err == nil {
		return ""
	}
	err := s.routeFailure.err
	if errors.Is(err, nodebridge.ErrPortInUse) || errors.Is(err, nodebridge.ErrPortReserved) || errors.Is(err, kongrpc.ErrBrowseUnsupported) {
		return ""
	}
	return err.Error()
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
	s.Loading = true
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
			s.Loading = false
			s.routeFailure = &routeFailure{port: port, err: err}
		} else {
			if !c.loadRouted(s, opts, norm) {
				s.Loading = false
			}
		}
		c.host.InvalidateAllWindows()
	}
	lease.when(local, func(opts mygo.PageOptions, err error) {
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

// loadRouted loads rawURL in the page's view, making one on the route first,
// and reports whether the load started.
func (c *Controller) loadRouted(s *PageSurface, opts mygo.PageOptions, rawURL string) bool {
	window := c.host.MainWindow()
	if !c.host.RuntimeReady() || window == nil || window.IsDestroyed() {
		return false
	}
	if s.BrowserView == nil || s.BrowserView.IsDestroyed() {
		wv, err := window.NewWebView(mygo.WebViewOptions{BackgroundColor: c.pageBackground(), Page: c.swipePages(s, opts)})
		if err != nil {
			s.BrowserErr = err.Error()
			return false
		}
		s.BrowserView = wv
		c.bindBrowserPageHandlers(s, wv)
		s.route.Attach(wv)
	}
	if err := s.BrowserView.Page().LoadURL(rawURL); err != nil {
		s.BrowserErr = err.Error()
		return false
	}
	s.Loading = true
	return true
}
