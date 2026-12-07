package browser

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/kongproto"
)

// PageHost keeps the web pages this device opens for paired devices to
// stream. Each page is a window of this app, so it is signed in with this
// device's sign-ins, and fills a display the streaming device asked for:
// Kong's virtual display, which no one sees here. All methods run on the UI
// thread.
type PageHost struct {
	env   PageHostEnv
	pages map[string]*hostedPage
	seq   uint64
	sweep bool
}

// PageHostEnv is what PageHost needs from the app and the platform.
type PageHostEnv interface {
	Displays() []mygo.Display
	// NewPageWindow opens rawURL in a hidden window, reporting its events to
	// events on the UI thread.
	NewPageWindow(rawURL string, events PageWindowEvents) (PageWindow, error)
	Now() time.Time
	// After runs fn on the UI thread once d has passed.
	After(d time.Duration, fn func())
}

// PageWindow is one hosted page's window and web page.
type PageWindow interface {
	LoadURL(rawURL string) error
	GoBack()
	GoForward()
	Reload()
	Stop()
	CanGoBack() bool
	CanGoForward() bool
	IsLoading() bool
	URL() string
	// Place makes the window fill bounds, above the menu bar there, and shows
	// it in front of other windows without taking the keyboard.
	Place(bounds mygo.Rectangle)
	Hide()
	Close()
}

// PageWindowEvents receives a hosted page's events.
type PageWindowEvents struct {
	OnTitle     func(title string)
	OnNavigated func()
	OnLoadError func(description string)
	// OnPopup gets the addresses the page tries to open in new windows,
	// which the window does not open itself.
	OnPopup func(rawURL string)
	// OnGone reports that the page's web process ended for good.
	OnGone func(reason string)
}

type hostedPage struct {
	id        string
	win       PageWindow
	displayID uint32
	title     string
	loadErr   string
	popups    []string
	seenAt    time.Time
}

// Hosted pages nobody asked about for this long are closed: the streaming
// device went away without closing them.
const (
	pageHostIdleTimeout = 90 * time.Second
	pageHostSweepEvery  = 20 * time.Second
	pageHostMaxPages    = 12
	pageHostMaxPopups   = 8
)

// errPageGone carries kongproto.ErrCodeBrowserHostPageGone so kongd can tell
// the streaming device the page no longer exists.
var errPageGone = errors.New(kongproto.ErrCodeBrowserHostPageGone)

// NewPageHost makes a PageHost on env.
func NewPageHost(env PageHostEnv) *PageHost {
	return &PageHost{env: env, pages: make(map[string]*hostedPage)}
}

// Handle runs one browserhost request.
func (h *PageHost) Handle(req kongproto.BrowserHostRequest) (kongproto.BrowserHostPageState, error) {
	if h == nil || h.env == nil {
		return kongproto.BrowserHostPageState{}, errors.New("pages cannot be opened on this device")
	}
	switch {
	case req.Open != nil:
		return h.open(*req.Open)
	case req.Command != nil:
		return h.command(*req.Command)
	case req.State != nil:
		p := h.pages[req.State.PageID]
		if p == nil {
			return kongproto.BrowserHostPageState{}, errPageGone
		}
		p.seenAt = h.env.Now()
		return h.state(p, true), nil
	}
	return kongproto.BrowserHostPageState{}, errors.New("empty browser host request")
}

func (h *PageHost) open(in kongproto.BrowserHostOpenInput) (kongproto.BrowserHostPageState, error) {
	rawURL, ok := hostedPageURL(in.URL)
	if !ok {
		return kongproto.BrowserHostPageState{}, errors.New("only http:// and https:// addresses and HTML files can be opened")
	}
	bounds, ok := h.displayBounds(in.DisplayID)
	if !ok {
		return kongproto.BrowserHostPageState{}, fmt.Errorf("display %d is not connected", in.DisplayID)
	}
	h.closeIdle()
	if len(h.pages) >= pageHostMaxPages {
		return kongproto.BrowserHostPageState{}, errors.New("too many pages are open for other devices")
	}
	h.seq++
	p := &hostedPage{id: fmt.Sprintf("page-%d-%d", h.env.Now().UnixMilli(), h.seq), displayID: in.DisplayID, seenAt: h.env.Now()}
	win, err := h.env.NewPageWindow(rawURL, h.eventsFor(p))
	if err != nil {
		return kongproto.BrowserHostPageState{}, err
	}
	p.win = win
	h.pages[p.id] = p
	win.Place(bounds)
	h.scheduleSweep()
	return h.state(p, false), nil
}

func (h *PageHost) command(in kongproto.BrowserHostCommandInput) (kongproto.BrowserHostPageState, error) {
	p := h.pages[in.PageID]
	if p == nil {
		return kongproto.BrowserHostPageState{}, errPageGone
	}
	p.seenAt = h.env.Now()
	switch in.Command {
	case kongproto.BrowserHostCmdNavigate:
		rawURL, ok := parseWebHTTPURL(in.URL)
		if !ok {
			return kongproto.BrowserHostPageState{}, errors.New("only http:// and https:// addresses can be opened")
		}
		p.loadErr = ""
		if err := p.win.LoadURL(rawURL); err != nil {
			return kongproto.BrowserHostPageState{}, err
		}
	case kongproto.BrowserHostCmdBack:
		p.win.GoBack()
	case kongproto.BrowserHostCmdForward:
		p.win.GoForward()
	case kongproto.BrowserHostCmdReload:
		p.loadErr = ""
		p.win.Reload()
	case kongproto.BrowserHostCmdStop:
		p.win.Stop()
	case kongproto.BrowserHostCmdPlace:
		bounds, ok := h.displayBounds(in.DisplayID)
		if !ok {
			return kongproto.BrowserHostPageState{}, fmt.Errorf("display %d is not connected", in.DisplayID)
		}
		p.displayID = in.DisplayID
		p.win.Place(bounds)
	case kongproto.BrowserHostCmdHide:
		p.win.Hide()
	case kongproto.BrowserHostCmdClose:
		h.closePage(p)
		return kongproto.BrowserHostPageState{PageID: p.id}, nil
	default:
		return kongproto.BrowserHostPageState{}, fmt.Errorf("unsupported command %q", in.Command)
	}
	return h.state(p, false), nil
}

// DisplaysChanged hides every page whose display went away, before macOS
// moves it onto a screen someone here can see.
func (h *PageHost) DisplaysChanged() {
	if h == nil {
		return
	}
	for _, p := range h.pages {
		if p.displayID == 0 {
			continue
		}
		if _, ok := h.displayBounds(p.displayID); !ok {
			p.displayID = 0
			p.win.Hide()
		}
	}
}

// CloseAll closes every hosted page, as when the app quits.
func (h *PageHost) CloseAll() {
	if h == nil {
		return
	}
	for _, p := range h.pages {
		h.closePage(p)
	}
}

// Len reports how many pages are open.
func (h *PageHost) Len() int {
	if h == nil {
		return 0
	}
	return len(h.pages)
}

func (h *PageHost) state(p *hostedPage, drainPopups bool) kongproto.BrowserHostPageState {
	st := kongproto.BrowserHostPageState{
		PageID:       p.id,
		URL:          strings.TrimSpace(p.win.URL()),
		Title:        p.title,
		Loading:      p.win.IsLoading(),
		CanGoBack:    p.win.CanGoBack(),
		CanGoForward: p.win.CanGoForward(),
		Error:        p.loadErr,
		DisplayID:    p.displayID,
	}
	if drainPopups && len(p.popups) > 0 {
		st.Popups = p.popups
		p.popups = nil
	}
	return st
}

func (h *PageHost) eventsFor(p *hostedPage) PageWindowEvents {
	live := func() bool { return h.pages[p.id] == p }
	return PageWindowEvents{
		OnTitle: func(title string) {
			if live() {
				p.title = strings.TrimSpace(title)
			}
		},
		OnNavigated: func() {
			if live() {
				p.loadErr = ""
			}
		},
		OnLoadError: func(description string) {
			if live() {
				p.loadErr = strings.TrimSpace(description)
			}
		},
		OnPopup: func(rawURL string) {
			if !live() {
				return
			}
			if norm, ok := parseWebHTTPURL(rawURL); ok && len(p.popups) < pageHostMaxPopups {
				p.popups = append(p.popups, norm)
			}
		},
		OnGone: func(reason string) {
			if live() {
				p.loadErr = strings.TrimSpace(reason)
			}
		},
	}
}

// hostedPageURL normalizes what a page may open with: a web address, or an
// HTML file on this Mac.
func hostedPageURL(raw string) (string, bool) {
	if web, ok := parseWebHTTPURL(raw); ok {
		return web, true
	}
	if p, ok := kongproto.BrowserHostFilePath(raw); ok {
		return (&url.URL{Scheme: "file", Path: p}).String(), true
	}
	return "", false
}

func (h *PageHost) displayBounds(id uint32) (mygo.Rectangle, bool) {
	if id == 0 {
		return mygo.Rectangle{}, false
	}
	for _, d := range h.env.Displays() {
		if uint32(d.ID) == id && d.Bounds.Width > 0 && d.Bounds.Height > 0 {
			return d.Bounds, true
		}
	}
	return mygo.Rectangle{}, false
}

func (h *PageHost) closePage(p *hostedPage) {
	if h.pages[p.id] != p {
		return
	}
	delete(h.pages, p.id)
	p.win.Close()
}

func (h *PageHost) closeIdle() {
	now := h.env.Now()
	for _, p := range h.pages {
		if now.Sub(p.seenAt) > pageHostIdleTimeout {
			h.closePage(p)
		}
	}
}

func (h *PageHost) scheduleSweep() {
	if h.sweep || len(h.pages) == 0 {
		return
	}
	h.sweep = true
	h.env.After(pageHostSweepEvery, func() {
		h.sweep = false
		h.closeIdle()
		h.scheduleSweep()
	})
}
