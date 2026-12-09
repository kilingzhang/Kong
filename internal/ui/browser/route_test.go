package browser

import (
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeEngine struct{}

func (fakeEngine) Session(string, string, string, string) (*mygo.Session, error) { return nil, nil }
func (fakeEngine) Rules(string, string) (*mygo.ContentRules, error)              { return nil, nil }

type fakeTunnel struct {
	mu      sync.Mutex
	busy    map[int]bool
	ports   []int
	syncErr error
	closed  bool
}

func (t *fakeTunnel) Proxy() (string, string, string) { return "127.0.0.1:1", "kong", "pw" }
func (t *fakeTunnel) Forward(port int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.busy[port] {
		return nodebridge.ErrPortInUse
	}
	t.ports = append(t.ports, port)
	return nil
}
func (t *fakeTunnel) Forwarded() []int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.ports)
}
func (t *fakeTunnel) Sync(context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.syncErr
}
func (t *fakeTunnel) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
}

// routeHost has one other computer, Studio, and holds background results until
// the test runs them, so they land as they would on the UI thread.
type routeHost struct {
	*fakeHost
	ui      chan func()
	tunnels []*fakeTunnel
	next    fakeTunnel
}

func (h *routeHost) PostUIUpdate(fn func()) { h.ui <- fn }

// settle runs UI updates until done reports true.
func (h *routeHost) settle(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !done() {
		select {
		case fn := <-h.ui:
			fn()
		case <-deadline:
			t.Fatal("the route never settled")
		}
	}
}

func newRouteController() (*Controller, *routeHost) {
	host := &routeHost{fakeHost: newFakeHost(), ui: make(chan func(), 64)}
	host.hasActiveKongd = true
	host.blockServer["blk-1"] = "host:mac"
	host.computer = func(serverID string) (string, string, bool) {
		if serverID != "host:mac" {
			return "", "", false
		}
		return "host:mac", "Studio", true
	}
	host.openTunnel = func(string) (RouteTunnel, error) {
		tunnel := &fakeTunnel{busy: host.next.busy, syncErr: host.next.syncErr}
		host.tunnels = append(host.tunnels, tunnel)
		return tunnel, nil
	}
	return New(host), host
}

func openRouted(t *testing.T, c *Controller, host *routeHost, rawURL string) *PageSurface {
	t.Helper()
	if !c.Open("blk-1", "", rawURL) {
		t.Fatal("not opened")
	}
	page := host.openedBrowserPages[len(host.openedBrowserPages)-1].page
	host.settle(t, func() bool { return !page.routePending })
	return page
}

func TestPagesOfAnotherComputerShareOneRoute(t *testing.T) {
	c, host := newRouteController()
	web := openRouted(t, c, host, "https://claude.ai/new")
	local := openRouted(t, c, host, "http://localhost:5173/app")
	if web.route == nil || local.route == nil || len(host.tunnels) != 1 {
		t.Fatalf("routes: %v %v, tunnels %d", web.route, local.route, len(host.tunnels))
	}
	tunnel := host.tunnels[0]
	if got := tunnel.Forwarded(); !slices.Equal(got, []int{5173}) {
		t.Fatalf("forwarded = %v", got)
	}
	// The address stays the real one: no stand-in port, no bridge.
	if local.BrowserURL != "http://localhost:5173/app" || len(host.bridgedPorts) != 0 {
		t.Fatalf("url %q, bridged %v", local.BrowserURL, host.bridgedPorts)
	}
	anyAddress := openRouted(t, c, host, "http://0.0.0.0:3000/")
	if anyAddress.BrowserURL != "http://localhost:3000/" {
		t.Fatalf("0.0.0.0 opened as %q", anyAddress.BrowserURL)
	}
	c.Destroy(web)
	c.Destroy(local)
	if tunnel.closed {
		t.Fatal("closed while a page still uses it")
	}
	c.Destroy(anyAddress)
	if !tunnel.closed || len(c.routes) != 0 {
		t.Fatal("the last page left the route open")
	}
}

func TestPagesOfThisComputerNeedNoRoute(t *testing.T) {
	c, host := newRouteController()
	host.blockServer["blk-1"] = kit.LocalServerID
	c.Open("blk-1", "", "https://claude.ai/")
	if page := host.openedBrowserPages[0].page; page.route != nil || len(host.tunnels) != 0 {
		t.Fatal("a local page took a route")
	}
}

func renderRoutePanel(c *Controller, page *PageSurface, dark bool) *ui.Tester {
	return ui.NewTesterWith(func(uc *ui.Context) {
		p := kit.Colors(uc.Theme().Dark)
		c.RenderPanel(uc, page, PanelOpts{
			Theme: uc.Theme(), Palette: p, SecondaryTone: p.Muted, TertiaryTone: p.Muted,
			PopoverBorder: p.Border, HeaderHairline: p.Border, SegmentTrackBg: p.SurfaceSubtle,
			Tx: locales.In("en"), SurfaceID: "rp-route", ServerID: "host:mac", AnchorBlockID: "blk-1",
		})
	}, 640, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Dark: dark})
}

func saveRender(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestRouteTabShowsItsComputerAndWhatWentWrong(t *testing.T) {
	c, host := newRouteController()
	c.Open("blk-1", "", "https://claude.ai/new")
	page := host.openedBrowserPages[0].page
	tester := renderRoutePanel(c, page, false)
	tester.Frame()
	saveRender(t, tester, "route-connecting.png")
	for _, want := range []string{"Studio", "Connecting through Studio…"} {
		if !tester.HasText(want) {
			t.Fatalf("missing %q; texts=%v", want, tester.Texts())
		}
	}
	host.settle(t, func() bool { return !page.routePending })
	c.Destroy(page)
	host.rpPages = nil

	host.next.busy = map[int]bool{5173: true}
	for _, dark := range []bool{false, true} {
		page = openRouted(t, c, host, "http://localhost:5173/")
		tester = renderRoutePanel(c, page, dark)
		tester.Frame()
		name := "route-port-in-use-light.png"
		if dark {
			name = "route-port-in-use-dark.png"
		}
		saveRender(t, tester, name)
		msg := page.errorText(locales.In("en"))
		if !strings.Contains(msg, "already using port 5173") || !strings.Contains(msg, "Studio") || !tester.HasText("Retry") {
			t.Fatalf("message %q; texts=%v", msg, tester.Texts())
		}
		// Quitting what used the port and retrying forwards it.
		host.tunnels[len(host.tunnels)-1].busy = nil
		c.Reload(page)
		host.settle(t, func() bool { return !page.routePending })
		if page.errorText(locales.In("en")) != "" || !page.route.Forwards(5173) {
			t.Fatalf("retry left %q", page.errorText(locales.In("en")))
		}
		c.Destroy(page)
		host.rpPages = nil // the tab closed
		host.next.busy = map[int]bool{5173: true}
	}
}

func TestRouteFailureNamesTheComputerAndRetryStartsOver(t *testing.T) {
	c, host := newRouteController()
	host.next.syncErr = kongrpc.ErrBrowseUnsupported
	page := openRouted(t, c, host, "https://claude.ai/")
	if got := page.errorText(locales.In("en")); got != "Update Kong on Studio to browse through it." {
		t.Fatalf("outdated = %q", got)
	}
	host.next.syncErr = nil
	c.Reload(page)
	host.settle(t, func() bool { return !page.routePending })
	if page.errorText(locales.In("en")) != "" || len(host.tunnels) != 2 || !host.tunnels[0].closed {
		t.Fatalf("retry: %q, %d tunnels", page.errorText(locales.In("en")), len(host.tunnels))
	}
}

func TestLocalhostRulesBlockAllButForwardedPorts(t *testing.T) {
	var rules []struct {
		Trigger struct {
			URLFilter string `json:"url-filter"`
		} `json:"trigger"`
		Action struct {
			Type string `json:"type"`
		} `json:"action"`
	}
	if err := json.Unmarshal([]byte(localhostRules([]int{3000})), &rules); err != nil {
		t.Fatal(err)
	}
	blocked := func(rawURL string) bool {
		out := false
		for _, r := range rules {
			if regexp.MustCompile("(?i)" + r.Trigger.URLFilter).MatchString(rawURL) {
				out = r.Action.Type == "block"
			}
		}
		return out
	}
	for rawURL, want := range map[string]bool{
		"http://localhost:3000/":        false,
		"ws://127.0.0.1:3000/socket":    false,
		"http://[::1]:3000/":            false,
		"http://localhost:5000/":        true,
		"http://localhost/":             true,
		"http://localhost.:5000/":       true,
		"http://LocalHost:5000/":        true,
		"http://user:pw@localhost:9/":   true,
		"ws://127.0.0.1:5000/":          true,
		"http://127.0.0.2:3000/":        true,
		"http://[::1]:5000/":            true,
		"http://0.0.0.0:3000/":          true,
		"https://localhostile.com/":     false,
		"https://127.example.com/":      false,
		"https://example.com/localhost": false,
		"http://192.168.1.4:5000/":      false,
	} {
		if got := blocked(rawURL); got != want {
			t.Errorf("%s: blocked=%v, want %v", rawURL, got, want)
		}
	}
}
