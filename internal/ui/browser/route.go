package browser

// Pages of a session on another computer load through that computer: their
// traffic, localhost included, leaves from there. Each computer keeps its own
// sign-ins here, and the browser tabs and file previews showing its content
// share one route.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const (
	routeSetupTimeout = 15 * time.Second
	routeSyncInterval = 4 * time.Second
)

// RouteTunnel is the network half of a route (nodebridge.Route).
type RouteTunnel interface {
	Proxy() (address, username, password string)
	// Forward makes localhost:port reach the other computer.
	Forward(port int) error
	Forwarded() []int
	// Sync forwards what the other computer serves now.
	Sync(ctx context.Context) error
	// TakeFailure returns and forgets why the last connection for rawURL
	// failed, nil when it did not.
	TakeFailure(rawURL string) error
	Close()
}

// RouteEngine is the web engine half of a route. Both calls may block and are
// made off the UI thread.
type RouteEngine interface {
	// Session returns the sign-ins kept for nodeID, connecting through the proxy,
	// which is the same for a computer as long as the app runs.
	Session(nodeID, address, username, password string) (*mygo.Session, error)
	// Rules compiles the content rules of nodeID's pages.
	Rules(nodeID, rules string) (*mygo.ContentRules, error)
}

// WebEngineRoutes is the RouteEngine of the system's web engine.
type WebEngineRoutes struct{}

// Session implements RouteEngine.
func (WebEngineRoutes) Session(nodeID, address, username, password string) (*mygo.Session, error) {
	return mygo.NewSessionWithOptions(mygo.SessionOptions{
		Name:  "kong-computer-" + nodeID,
		Proxy: &mygo.SessionProxyConfig{HTTPProxy: "http://" + address, Username: username, Password: password},
	})
}

// Rules implements RouteEngine.
func (WebEngineRoutes) Rules(nodeID, rules string) (*mygo.ContentRules, error) {
	sum := sha256.Sum256([]byte(nodeID))
	return mygo.CompileContentRules("kong-localhost-"+hex.EncodeToString(sum[:8]), rules)
}

// localhostRules blocks every request to this computer's own localhost but the
// forwarded ports, so a page of another computer never reaches this one's.
// The engine's rule language has no alternation, hence a rule per spelling.
func localhostRules(forwarded []int) string {
	type trigger struct {
		URLFilter string `json:"url-filter"`
	}
	type action struct {
		Type string `json:"type"`
	}
	type rule struct {
		Trigger trigger `json:"trigger"`
		Action  action  `json:"action"`
	}
	const origin = `^[a-z]+://([^/]*@)?`
	var rules []rule
	for _, host := range []string{`localhost[:/]`, `localhost\.[:/]`, `127\.[0-9.]*[:/]`, `\[::1\]`, `0\.0\.0\.0[:/]`} {
		rules = append(rules, rule{trigger{origin + host}, action{"block"}})
	}
	for _, port := range forwarded {
		for _, host := range []string{`localhost`, `127\.0\.0\.1`, `\[::1\]`} {
			rules = append(rules, rule{trigger{fmt.Sprintf("%s%s:%d/", origin, host, port)}, action{"ignore-previous-rules"}})
		}
	}
	raw, _ := json.Marshal(rules)
	return string(raw)
}

// route is the shared path to one computer.
type route struct {
	nodeID string
	engine RouteEngine
	tunnel RouteTunnel
	ctx    context.Context
	cancel context.CancelFunc

	// compileMu orders rule compiles, off the UI thread; compiled is what the
	// latest rules allow. mu guards latest and is never held across a call.
	compileMu sync.Mutex
	compiled  []int
	mu        sync.Mutex
	latest    *mygo.ContentRules

	// The rest belongs to the UI thread. An open route carries pages, but
	// keeps all of localhost from them until it is ready, which takes the list
	// of what the other computer serves.
	users   int
	open    bool
	ready   bool
	err     error
	session *mygo.Session
	rules   *mygo.ContentRules
	views   map[*mygo.WebView]bool
	waiting []routeWait
}

// routeWait is something to do once the route is open, or ready if it needs
// localhost.
type routeWait struct {
	localhost bool
	run       func()
}

// can reports whether what needs localhost, or does not, can go ahead.
func (r *route) can(localhost bool) bool { return r.err != nil || r.ready || r.open && !localhost }

// settle does what waited for the state the route is in now.
func (r *route) settle() {
	waiting := r.waiting
	r.waiting = nil
	for _, w := range waiting {
		if r.can(w.localhost) {
			w.run()
		} else {
			r.waiting = append(r.waiting, w)
		}
	}
}

// RouteLease is one web view's use of a route. It implements kit.WebRoute.
type RouteLease struct {
	c        *Controller
	r        *route
	label    string
	view     *mygo.WebView
	released bool
}

// OpenRoute leases the route to the computer serverID's sessions run on; false
// when their pages load from this one.
func (c *Controller) OpenRoute(serverID string) (*RouteLease, bool) {
	nodeID, label, ok := c.host.RemoteComputer(serverID)
	if !ok {
		return nil, false
	}
	r := c.routes[nodeID]
	if r == nil || r.err != nil {
		var err error
		if r, err = c.startRoute(nodeID); err != nil {
			r = &route{nodeID: nodeID, ready: true, err: err, cancel: func() {}}
		}
		if c.routes == nil {
			c.routes = map[string]*route{}
		}
		c.routes[nodeID] = r
	}
	r.users++
	return &RouteLease{c: c, r: r, label: label}, true
}

func (c *Controller) startRoute(nodeID string) (*route, error) {
	tunnel, err := c.host.OpenRouteTunnel(nodeID)
	if err != nil {
		return nil, err
	}
	r := &route{nodeID: nodeID, engine: c.host.RouteEngine(), tunnel: tunnel, views: map[*mygo.WebView]bool{}}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	reached := func(state *bool, err error) {
		r.useRules()
		*state, r.err = err == nil, err
		r.settle()
		c.host.InvalidateAllWindows()
	}
	go func() {
		session, err := r.openSession()
		c.host.PostUIUpdate(func() {
			r.session = session
			reached(&r.open, err)
		})
		if err != nil {
			return
		}
		listErr := r.listPorts()
		c.host.PostUIUpdate(func() { reached(&r.ready, listErr) })
		if listErr == nil {
			c.watchRoute(r)
		}
	}()
	return r, nil
}

// openSession lets pages load through the tunnel, with all of localhost out of
// their reach.
func (r *route) openSession() (*mygo.Session, error) {
	address, username, password := r.tunnel.Proxy()
	session, err := r.engine.Session(r.nodeID, address, username, password)
	if err != nil {
		return nil, err
	}
	return session, r.compileRules()
}

// listPorts opens what the other computer serves on localhost to the pages.
func (r *route) listPorts() error {
	ctx, cancel := context.WithTimeout(r.ctx, routeSetupTimeout)
	defer cancel()
	if err := r.tunnel.Sync(ctx); err != nil {
		return err
	}
	return r.compileRules()
}

// watchRoute keeps the forwarded ports matching what the other computer
// serves, until the route closes.
func (c *Controller) watchRoute(r *route) {
	ticker := time.NewTicker(routeSyncInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-ticker.C:
		}
		// A failed poll keeps the forwards of the last good one.
		if r.listPorts() == nil {
			c.host.PostUIUpdate(r.useRules)
		}
	}
}

// compileRules brings the rules up to date with the forwarded ports. It runs
// off the UI thread.
func (r *route) compileRules() error {
	r.compileMu.Lock()
	defer r.compileMu.Unlock()
	ports := r.tunnel.Forwarded()
	if r.compiled != nil && slices.Equal(ports, r.compiled) {
		return nil
	}
	rules, err := r.engine.Rules(r.nodeID, localhostRules(ports))
	if err != nil {
		return err
	}
	r.compiled = append([]int{}, ports...)
	r.mu.Lock()
	r.latest = rules
	r.mu.Unlock()
	return nil
}

// useRules puts the latest rules on the route's views. UI thread only.
func (r *route) useRules() {
	r.mu.Lock()
	rules := r.latest
	r.mu.Unlock()
	if rules == r.rules {
		return
	}
	r.rules = rules
	for view := range r.views {
		if !view.IsDestroyed() {
			view.Page().SetContentRules(rules)
		}
	}
}

// Label names the computer.
func (l *RouteLease) Label() string { return l.label }

// Err is why the route cannot carry pages, nil while it can or is starting.
func (l *RouteLease) Err() error { return l.r.err }

// WhenReady implements kit.WebRoute.
func (l *RouteLease) WhenReady(fn func(mygo.PageOptions, error)) { l.when(true, fn) }

// when runs fn once the route carries pages, with localhost if they need it. A
// public site does not wait for the list of ports, a trip to the other
// computer and more.
func (l *RouteLease) when(localhost bool, fn func(mygo.PageOptions, error)) {
	run := func() {
		if !l.released {
			fn(l.pageOptions(), l.r.err)
		}
	}
	if l.r.can(localhost) {
		run()
		return
	}
	l.r.waiting = append(l.r.waiting, routeWait{localhost: localhost, run: run})
}

func (l *RouteLease) pageOptions() mygo.PageOptions {
	opts := mygo.PageOptions{Untrusted: true, Session: l.r.session}
	if l.r.rules != nil {
		opts.ContentRules = []*mygo.ContentRules{l.r.rules}
	}
	return opts
}

// Forward makes localhost:port reach the other computer, then runs done on the
// UI thread with the options a view then needs.
func (l *RouteLease) Forward(port int, done func(mygo.PageOptions, error)) {
	r := l.r
	go func() {
		err := r.tunnel.Forward(port)
		if err == nil {
			err = r.compileRules()
		}
		l.c.host.PostUIUpdate(func() {
			r.useRules()
			if !l.released {
				done(l.pageOptions(), err)
			}
		})
	}()
}

// Forwards reports whether localhost:port reaches the other computer.
func (l *RouteLease) Forwards(port int) bool {
	return l.r.tunnel != nil && slices.Contains(l.r.tunnel.Forwarded(), port)
}

// takeFailure is why the page at rawURL could not load through the route, nil
// when the route is not to blame.
func (l *RouteLease) takeFailure(rawURL string) error {
	if l == nil || l.r.tunnel == nil {
		return nil
	}
	return l.r.tunnel.TakeFailure(rawURL)
}

// Attach implements kit.WebRoute.
func (l *RouteLease) Attach(view *mygo.WebView) {
	if l.released || l.r.views == nil {
		return
	}
	delete(l.r.views, l.view)
	l.view = view
	if view != nil {
		l.r.views[view] = true
		if l.r.rules != nil {
			view.Page().SetContentRules(l.r.rules)
		}
	}
}

// Release implements kit.WebRoute. The last release closes the route.
func (l *RouteLease) Release() {
	if l.released {
		return
	}
	l.released = true
	r := l.r
	delete(r.views, l.view)
	r.users--
	if r.users > 0 {
		return
	}
	r.cancel()
	if r.tunnel != nil {
		r.tunnel.Close()
	}
	if l.c.routes[r.nodeID] == r {
		delete(l.c.routes, r.nodeID)
	}
}
