package browser

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/kongproto"
)

type fakePageEnv struct {
	displays []mygo.Display
	now      time.Time
	timers   []func()
	windows  []*fakePageWindow
	failNew  error
}

func (e *fakePageEnv) Displays() []mygo.Display { return e.displays }
func (e *fakePageEnv) Now() time.Time           { return e.now }
func (e *fakePageEnv) After(_ time.Duration, fn func()) {
	e.timers = append(e.timers, fn)
}
func (e *fakePageEnv) NewPageWindow(rawURL string, events PageWindowEvents) (PageWindow, error) {
	if e.failNew != nil {
		return nil, e.failNew
	}
	w := &fakePageWindow{url: rawURL, events: events}
	e.windows = append(e.windows, w)
	return w, nil
}

// fire runs the pending timers, as the UI thread would once they are due.
func (e *fakePageEnv) fire() {
	timers := e.timers
	e.timers = nil
	for _, fn := range timers {
		fn()
	}
}

type fakePageWindow struct {
	url     string
	events  PageWindowEvents
	placed  []mygo.Rectangle
	hidden  int
	closed  bool
	history []string
	back    bool
}

func (w *fakePageWindow) LoadURL(rawURL string) error {
	w.history = append(w.history, w.url)
	w.url = rawURL
	return nil
}
func (w *fakePageWindow) GoBack()                     { w.back = true }
func (w *fakePageWindow) GoForward()                  {}
func (w *fakePageWindow) Reload()                     {}
func (w *fakePageWindow) Stop()                       {}
func (w *fakePageWindow) CanGoBack() bool             { return len(w.history) > 0 }
func (w *fakePageWindow) CanGoForward() bool          { return false }
func (w *fakePageWindow) IsLoading() bool             { return false }
func (w *fakePageWindow) URL() string                 { return w.url }
func (w *fakePageWindow) Place(bounds mygo.Rectangle) { w.placed = append(w.placed, bounds) }
func (w *fakePageWindow) Hide()                       { w.hidden++ }
func (w *fakePageWindow) Close()                      { w.closed = true }

func newFakePageEnv() *fakePageEnv {
	return &fakePageEnv{
		now: time.Unix(1_800_000_000, 0),
		displays: []mygo.Display{
			{ID: 1, Bounds: mygo.Rectangle{Width: 1512, Height: 982}},
			{ID: 77, Bounds: mygo.Rectangle{X: 1512, Width: 1280, Height: 800}},
		},
	}
}

func openPage(t *testing.T, h *PageHost, rawURL string, display uint32) kongproto.BrowserHostPageState {
	t.Helper()
	st, err := h.Handle(kongproto.BrowserHostRequest{Open: &kongproto.BrowserHostOpenInput{URL: rawURL, DisplayID: display}})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestPageHostOpensPageFillingRequestedDisplay(t *testing.T) {
	env := newFakePageEnv()
	h := NewPageHost(env)
	st := openPage(t, h, "https://claude.ai/new", 77)
	if st.PageID == "" || st.URL != "https://claude.ai/new" || st.DisplayID != 77 {
		t.Fatalf("state = %+v", st)
	}
	w := env.windows[0]
	if len(w.placed) != 1 || w.placed[0] != env.displays[1].Bounds {
		t.Fatalf("placed = %+v, want the whole of display 77", w.placed)
	}
	if len(env.timers) != 1 {
		t.Fatalf("idle sweep not scheduled: %d timers", len(env.timers))
	}
}

func TestPageHostRefusesWhatItCannotShowSafely(t *testing.T) {
	env := newFakePageEnv()
	h := NewPageHost(env)
	for name, in := range map[string]kongproto.BrowserHostOpenInput{
		"file":       {URL: "file:///Users/dev/.ssh/id_ed25519", DisplayID: 77},
		"javascript": {URL: "javascript:alert(1)", DisplayID: 77},
		"no display": {URL: "https://claude.ai/"},
		"gone":       {URL: "https://claude.ai/", DisplayID: 5},
	} {
		if _, err := h.Handle(kongproto.BrowserHostRequest{Open: &in}); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if len(env.windows) != 0 {
		t.Fatalf("windows opened: %d", len(env.windows))
	}
	st := openPage(t, h, "https://claude.ai/", 77)
	_, err := h.Handle(kongproto.BrowserHostRequest{Command: &kongproto.BrowserHostCommandInput{PageID: st.PageID, Command: kongproto.BrowserHostCmdNavigate, URL: "file:///etc/hosts"}})
	if err == nil || env.windows[0].url != "https://claude.ai/" {
		t.Fatalf("navigated to a file: %v, %q", err, env.windows[0].url)
	}
}

func TestPageHostCommands(t *testing.T) {
	env := newFakePageEnv()
	h := NewPageHost(env)
	st := openPage(t, h, "https://claude.ai/", 77)
	cmd := func(c kongproto.BrowserHostCommandInput) kongproto.BrowserHostPageState {
		t.Helper()
		c.PageID = st.PageID
		out, err := h.Handle(kongproto.BrowserHostRequest{Command: &c})
		if err != nil {
			t.Fatalf("%s: %v", c.Command, err)
		}
		return out
	}
	w := env.windows[0]

	if out := cmd(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdNavigate, URL: "https://claude.ai/settings"}); out.URL != "https://claude.ai/settings" || !out.CanGoBack {
		t.Fatalf("navigate = %+v", out)
	}
	cmd(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdBack})
	if !w.back {
		t.Fatal("back not sent")
	}
	cmd(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdHide})
	if w.hidden != 1 {
		t.Fatal("hide not sent")
	}
	if out := cmd(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdPlace, DisplayID: 1}); out.DisplayID != 1 || w.placed[len(w.placed)-1] != env.displays[0].Bounds {
		t.Fatalf("place = %+v, %+v", out, w.placed)
	}
	cmd(kongproto.BrowserHostCommandInput{Command: kongproto.BrowserHostCmdClose})
	if !w.closed || h.Len() != 0 {
		t.Fatal("close left the page open")
	}
	_, err := h.Handle(kongproto.BrowserHostRequest{State: &kongproto.BrowserHostStateInput{PageID: st.PageID}})
	if err == nil || err.Error() != kongproto.ErrCodeBrowserHostPageGone {
		t.Fatalf("state of closed page: %v", err)
	}
}

func TestPageHostStateCarriesTitleErrorsAndPopupsOnce(t *testing.T) {
	env := newFakePageEnv()
	h := NewPageHost(env)
	st := openPage(t, h, "https://claude.ai/", 77)
	w := env.windows[0]
	w.events.OnTitle("  Claude  ")
	w.events.OnLoadError("The Internet connection appears to be offline.")
	w.events.OnPopup("https://accounts.google.com/o/oauth2")
	w.events.OnPopup("javascript:void(0)")

	state := func() kongproto.BrowserHostPageState {
		out, err := h.Handle(kongproto.BrowserHostRequest{State: &kongproto.BrowserHostStateInput{PageID: st.PageID}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := state()
	if got.Title != "Claude" || got.Error == "" || len(got.Popups) != 1 || got.Popups[0] != "https://accounts.google.com/o/oauth2" {
		t.Fatalf("state = %+v", got)
	}
	if again := state(); len(again.Popups) != 0 {
		t.Fatalf("popups repeated: %+v", again.Popups)
	}
	w.events.OnNavigated()
	if got := state(); got.Error != "" {
		t.Fatalf("error kept after navigating: %q", got.Error)
	}
}

func TestPageHostClosesPagesNobodyAsksAbout(t *testing.T) {
	env := newFakePageEnv()
	h := NewPageHost(env)
	kept := openPage(t, h, "https://claude.ai/", 77)
	openPage(t, h, "https://example.com/", 77)

	env.now = env.now.Add(pageHostIdleTimeout / 2)
	if _, err := h.Handle(kongproto.BrowserHostRequest{State: &kongproto.BrowserHostStateInput{PageID: kept.PageID}}); err != nil {
		t.Fatal(err)
	}
	env.now = env.now.Add(pageHostIdleTimeout/2 + time.Second)
	env.fire()
	if h.Len() != 1 || env.windows[0].closed || !env.windows[1].closed {
		t.Fatalf("after sweep: %d pages, closed = %v/%v", h.Len(), env.windows[0].closed, env.windows[1].closed)
	}
	if len(env.timers) != 1 {
		t.Fatal("sweep stopped while a page is still open")
	}
}

func TestPageHostHidesPagesWhenTheirDisplayGoes(t *testing.T) {
	env := newFakePageEnv()
	h := NewPageHost(env)
	openPage(t, h, "https://claude.ai/", 77)
	env.displays = env.displays[:1]
	h.DisplaysChanged()
	if env.windows[0].hidden != 1 {
		t.Fatal("page left showing after its display went away")
	}
	h.DisplaysChanged()
	if env.windows[0].hidden != 1 {
		t.Fatal("page hidden twice")
	}
}

func TestPageHostLimitsOpenPages(t *testing.T) {
	env := newFakePageEnv()
	h := NewPageHost(env)
	for range pageHostMaxPages {
		openPage(t, h, "https://claude.ai/", 77)
	}
	if _, err := h.Handle(kongproto.BrowserHostRequest{Open: &kongproto.BrowserHostOpenInput{URL: "https://claude.ai/", DisplayID: 77}}); err == nil {
		t.Fatal("opened past the limit")
	}
	env.failNew = errors.New("no window")
	h.CloseAll()
	if h.Len() != 0 {
		t.Fatal("CloseAll left pages")
	}
	if _, err := h.Handle(kongproto.BrowserHostRequest{Open: &kongproto.BrowserHostOpenInput{URL: "https://claude.ai/", DisplayID: 77}}); err == nil || h.Len() != 0 {
		t.Fatal("a failed window counted as a page")
	}
}

func TestHostedPagesStayOnTheWeb(t *testing.T) {
	page := "https://app.example.com/doc"
	for raw, blocked := range map[string]bool{
		"https://accounts.example.com/login": false,
		"http://localhost:3000/":             false,
		"about:blank":                        false,
		"blob:https://app.example.com/1234":  false,
		"blob:https://evil.example.net/1234": true,
		"file:///Users/dev/site/about.html":  true,
		"mailto:someone@example.com":         true,
		"zoommtg://zoom.us/join?confno=1":    true,
		"file:///Users/dev/.ssh/id_ed25519":  true,
		"javascript:alert(1)":                true,
	} {
		if got := blocksHostedNavigation(raw, page); got != blocked {
			t.Errorf("%s: blocked=%v, want %v", raw, got, blocked)
		}
	}
}

func TestPageHostOpensHTMLFilesWithTheirFolder(t *testing.T) {
	env := newFakePageEnv()
	h := NewPageHost(env)
	st := openPage(t, h, "file:///Users/dev/site/index.html", 77)
	if env.windows[0].url != "file:///Users/dev/site/index.html" || st.URL != "file:///Users/dev/site/index.html" {
		t.Fatalf("opened %q, state %q", env.windows[0].url, st.URL)
	}
	for _, bad := range []string{"file:///Users/dev/.ssh/id_ed25519", "file://otherhost/Users/dev/site/index.html", "file:index.html"} {
		if _, err := h.Handle(kongproto.BrowserHostRequest{Open: &kongproto.BrowserHostOpenInput{URL: bad, DisplayID: 77}}); err == nil {
			t.Errorf("%s: opened", bad)
		}
	}
	if blocksHostedNavigation("file:///Users/dev/site/about.html", "file:///Users/dev/site/index.html") {
		t.Fatal("a file page could not follow a link to the file beside it")
	}
}
