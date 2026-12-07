package browser

import (
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// MygoPageHostEnv hosts pages in windows of this app. Post runs a function
// on the UI thread, as page events can arrive from elsewhere.
type MygoPageHostEnv struct {
	Post func(fn func())
}

func (e MygoPageHostEnv) Displays() []mygo.Display { return mygo.Screen.Displays() }
func (e MygoPageHostEnv) Now() time.Time           { return time.Now() }
func (e MygoPageHostEnv) After(d time.Duration, fn func()) {
	time.AfterFunc(d, func() { e.Post(fn) })
}

// NewPageWindow opens rawURL in a hidden, frameless panel. A panel takes the
// keyboard when clicked without bringing this app forward, so a person
// working on this device keeps their front app.
func (e MygoPageHostEnv) NewPageWindow(rawURL string, events PageWindowEvents) (PageWindow, error) {
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:         "Kong",
		Width:         1024,
		Height:        768,
		Hidden:        true,
		Frameless:     true,
		Panel:         true,
		DisableShadow: true,
		SkipTaskbar:   true,
		Page:          mygo.PageOptions{Untrusted: true},
	})
	pw := &mygoPageWindow{win: w}
	post := func(fn func()) { e.Post(fn) }
	page := w.Page()
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		target := req.URL
		post(func() { events.OnPopup(target) })
		return nil
	})
	page.OnWillNavigate(func(ev *mygo.NavigateEvent) {
		if ev != nil && blocksHostedNavigation(ev.URL, page.URL()) {
			ev.PreventDefault()
		}
	})
	page.OnPageTitleUpdated(func(ev *mygo.TitleEvent) {
		if ev == nil {
			return
		}
		title := ev.Title
		post(func() { events.OnTitle(title) })
	})
	page.OnDidNavigate(func(string) {
		post(events.OnNavigated)
	})
	page.OnDidFinishLoad(func() {
		post(func() { pw.recoveries = 0 })
	})
	page.OnDidFailLoad(func(err *mygo.LoadError) {
		if err == nil || err.Code == -999 || err.Code == 102 {
			return
		}
		desc := kit.FirstNonEmptyString(strings.TrimSpace(err.Description), "Failed to load page.")
		post(func() { events.OnLoadError(desc) })
	})
	page.OnRenderProcessGone(func(reason string) {
		post(func() {
			if pw.closed {
				return
			}
			if pw.recoveries < 2 {
				pw.recoveries++
				page.Reload()
				return
			}
			events.OnGone(kit.FirstNonEmptyString(strings.TrimSpace(reason), "Web view process terminated."))
		})
	})
	load := func() error { return page.LoadURL(rawURL) }
	if p, isFile := kongproto.BrowserHostFilePath(rawURL); isFile {
		load = func() error { return page.LoadFile(p) }
	}
	if err := load(); err != nil {
		w.Destroy()
		return nil, err
	}
	return pw, nil
}

type mygoPageWindow struct {
	win        *mygo.Window
	recoveries int
	closed     bool
}

func (p *mygoPageWindow) LoadURL(rawURL string) error { return p.win.Page().LoadURL(rawURL) }
func (p *mygoPageWindow) GoBack()                     { p.win.Page().GoBack() }
func (p *mygoPageWindow) GoForward()                  { p.win.Page().GoForward() }
func (p *mygoPageWindow) Reload()                     { p.win.Page().Reload() }
func (p *mygoPageWindow) Stop()                       { p.win.Page().Stop() }
func (p *mygoPageWindow) CanGoBack() bool             { return p.win.Page().CanGoBack() }
func (p *mygoPageWindow) CanGoForward() bool          { return p.win.Page().CanGoForward() }
func (p *mygoPageWindow) IsLoading() bool             { return p.win.Page().IsLoading() }
func (p *mygoPageWindow) URL() string                 { return p.win.Page().URL() }

func (p *mygoPageWindow) Place(bounds mygo.Rectangle) {
	if p.closed {
		return
	}
	p.win.SetBounds(bounds)
	p.win.ShowInactive()
	raisePageWindow(p.win.NativeHandle())
}

func (p *mygoPageWindow) Hide() {
	if !p.closed {
		p.win.Hide()
	}
}

func (p *mygoPageWindow) Close() {
	if p.closed {
		return
	}
	p.closed = true
	p.win.Destroy()
}

// blocksHostedNavigation keeps a hosted page on the web, as the browser does
// here: an app link (mailto:, zoommtg:, file:) would act on a Mac no one is
// looking at. Links within the page's own origin, such as blob: URLs, pass,
// as do links between files when the page is a file itself.
func blocksHostedNavigation(rawURL, pageURL string) bool {
	target := strings.TrimSpace(rawURL)
	if target == "" {
		return false
	}
	if u, err := url.Parse(target); err == nil && strings.EqualFold(u.Scheme, "about") {
		return false
	}
	if _, ok := parseWebHTTPURL(target); ok {
		return false
	}
	// An HTML file may link to the files beside it; the web view only lets
	// it read its own folder.
	if isFileURL(target) && isFileURL(pageURL) {
		return false
	}
	origin := browserPageOrigin(target)
	return origin == "" || origin != browserPageOrigin(pageURL)
}

func isFileURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && strings.EqualFold(u.Scheme, "file")
}
