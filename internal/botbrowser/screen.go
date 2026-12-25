//go:build !ios && !android

package botbrowser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxNotes   = 20
	settleTime = 10 * time.Second
)

// Errors a bot can act on.
var (
	ErrUserHasIt = errors.New("the user has the browser now. Wait until they are done")
	ErrEnded     = errors.New("the user closed your pages in their browser, which means stop. Do not go on with this until they write to you")
	errNoPage    = errors.New("no page is open here yet. Open one with an address")
)

// Screen is what one chat has in the browser: its tabs, one of them in front.
type Screen struct {
	b      *Browser
	id     string
	glance bool // of Glance, for one page

	// acting lets one action run at a time.
	acting sync.Mutex

	steps userSteps

	mu      sync.Mutex
	tabs    []*tab
	active  *tab
	last    string // the address to open again after the browser ended
	user    bool   // the user has the pointer and the keyboard
	away    bool   // they took them in the browser itself, so Kong cannot act
	used    time.Time
	notes   []string
	files   []string // downloaded, until TakeFiles
	refs    map[string]nodeRef
	names   map[nodeRef]string
	count   int
	before  []string // the page as the bot saw it last
	beforeT *tab
	fetch   *fetch // the download Fetch waits for

	view view
}

// Tab is an open page, for the user and for the bot.
type Tab struct {
	Title  string
	URL    string
	Active bool
}

// State is where a screen stands.
type State struct {
	Open    bool
	Tabs    []Tab
	URL     string
	Title   string
	Loading bool
	User    bool // the user has taken over
	Away    bool // in the browser itself, where Kong shows nothing new
	Dialog  *Dialog
	Used    time.Time // when the bot or the user did something there
}

// State says what the screen shows.
func (s *Screen) State() State {
	s.mu.Lock()
	st := State{User: s.user, Away: s.away, Used: s.used, URL: s.last, Open: s.last != "" || len(s.tabs) > 0}
	tabs, active := slices.Clone(s.tabs), s.active
	s.mu.Unlock()
	for _, t := range tabs {
		t.mu.Lock()
		st.Tabs = append(st.Tabs, Tab{Title: t.title, URL: t.url, Active: t == active})
		if t == active {
			st.URL, st.Title, st.Loading = t.url, t.title, t.loading
			if t.dialog != nil {
				d := *t.dialog
				st.Dialog = &d
			}
		}
		t.mu.Unlock()
	}
	return st
}

func (s *Screen) lastUsed() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used
}

func (s *Screen) note(text string) {
	s.mu.Lock()
	s.notes = append(s.notes, text)
	s.notes = s.notes[max(0, len(s.notes)-maxNotes):]
	s.mu.Unlock()
}

func (s *Screen) keep(file string) {
	s.mu.Lock()
	s.files = append(s.files, file)
	s.mu.Unlock()
}

// TakeFiles lists what was downloaded since it was last called.
func (s *Screen) TakeFiles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.files
	s.files = nil
	return out
}

func (s *Screen) takeNotes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.notes
	s.notes = nil
	return out
}

// add puts a tab in front: one the bot opened, or one a page opened.
func (s *Screen) add(t *tab) {
	t.mu.Lock()
	t.screen = s
	t.mu.Unlock()
	s.mu.Lock()
	known := slices.Contains(s.tabs, t)
	if !known {
		s.tabs = append(s.tabs, t)
	}
	s.active = t
	s.mu.Unlock()
	if known {
		return
	}
	if t.opener != "" {
		s.note("The page opened a new tab, which is in front now.")
	}
	s.view.show(t)
	s.b.changed(s.id)
}

func (s *Screen) removed(t *tab) {
	s.mu.Lock()
	i := slices.Index(s.tabs, t)
	if i < 0 {
		s.mu.Unlock()
		return
	}
	s.tabs = remove(s.tabs, t)
	if s.active == t {
		s.active = nil
		if n := len(s.tabs); n > 0 {
			s.active = s.tabs[min(i, n-1)]
		}
	}
	next := s.active
	s.mu.Unlock()
	s.view.show(next)
	s.b.changed(s.id)
}

// drop forgets the tabs of a run of the browser that ended, but for the
// address in front. It reports whether there were any.
func (s *Screen) drop(p *process) bool {
	s.mu.Lock()
	had := len(s.tabs) > 0
	if t := s.active; t != nil && t.p == p {
		t.mu.Lock()
		if webAddress(t.url) {
			s.last = t.url
		}
		t.mu.Unlock()
	}
	s.tabs = slices.DeleteFunc(slices.Clone(s.tabs), func(t *tab) bool { return t.p == p })
	s.active, s.user, s.away = nil, false, false
	clear(s.refs)
	clear(s.names)
	s.before, s.beforeT = nil, nil
	s.mu.Unlock()
	s.view.show(nil)
	return had
}

// CloseAll closes the screen's tabs, as when its chat is gone.
func (s *Screen) CloseAll() {
	s.mu.Lock()
	var targets []string
	for _, t := range s.tabs {
		targets = append(targets, t.target)
	}
	s.last = ""
	s.mu.Unlock()
	s.b.mu.Lock()
	p := s.b.run
	s.b.mu.Unlock()
	if p != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		p.link.closeScreen(ctx, s, targets)
	}
	s.b.mu.Lock()
	delete(s.b.screens, s.id)
	s.b.mu.Unlock()
	s.b.changed(s.id)
}

// Take gives the screen to the user, or back to the bot.
func (s *Screen) Take(ctx context.Context, user bool) error {
	if user {
		if opened, err := s.b.openWindow(s); opened || err != nil {
			return err
		}
	}
	if !user && s.isAway() {
		s.b.mu.Lock()
		p := s.b.run
		s.b.mu.Unlock()
		if p != nil {
			if err := p.link.takeBack(ctx, s); err != nil {
				return err
			}
		}
		s.b.closeWindow(s)
	}
	s.take(user, false)
	return nil
}

// take notes who has the screen, and whether they took it in the browser
// itself. It reports whether that is news.
func (s *Screen) take(user, away bool) bool {
	s.mu.Lock()
	news, came := s.user != user || s.away != away, s.away && !away
	s.user, s.away, s.used = user, away, time.Now()
	s.mu.Unlock()
	if came {
		s.view.restart()
	}
	if news {
		s.b.touch()
		s.b.changed(s.id)
	}
	return news
}

// current is the tab in front, if any.
func (s *Screen) current() *tab {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

func (s *Screen) isAway() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.away
}

// front returns the page in front, opening the last address again after the
// browser ended meanwhile.
func (s *Screen) front(ctx context.Context) (*tab, error) {
	s.b.touch()
	s.mu.Lock()
	t, last := s.active, s.last
	s.used = time.Now()
	s.mu.Unlock()
	if t != nil {
		return t, nil
	}
	if last == "" {
		return nil, errNoPage
	}
	t, err := s.newTab(ctx)
	if err != nil {
		return nil, err
	}
	return t, t.navigate(ctx, last)
}

func (s *Screen) newTab(ctx context.Context) (*tab, error) {
	p, err := s.b.running(ctx, s.glance)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	n := len(s.tabs)
	s.mu.Unlock()
	if n >= p.link.tabLimit() {
		return nil, fmt.Errorf("%d tabs are open already. Close one first", n)
	}
	target, err := p.link.openTab(ctx, s)
	if err != nil {
		return nil, err
	}
	// The tab may have reported itself before the answer came, or not yet.
	p.mu.Lock()
	t := p.loose[target]
	delete(p.loose, target)
	if t == nil {
		p.waiting[target] = s
	}
	p.mu.Unlock()
	if t != nil {
		s.add(t)
	}
	for t == nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-p.link.closed():
			return nil, errGone
		case <-time.After(10 * time.Millisecond):
		}
		s.mu.Lock()
		for _, o := range s.tabs {
			if o.target == target {
				t = o
			}
		}
		s.mu.Unlock()
	}
	select {
	case <-t.ready:
		return t, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// webAddress reports an address bots may open: pages of the web, also of this
// computer, but not its files or the browser's own pages.
func webAddress(address string) bool {
	u, err := url.Parse(address)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// CleanAddress completes what a bot or the user typed, such as "example.com".
func CleanAddress(address string) (string, error) {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") {
		host, _, _ := strings.Cut(address, "/")
		if host, _, _ = strings.Cut(host, ":"); host == "localhost" || strings.HasPrefix(host, "127.") {
			address = "http://" + address
		} else {
			address = "https://" + address
		}
	}
	if !webAddress(address) {
		return "", errors.New("only http and https addresses can be opened. Read a file of this computer with a command instead")
	}
	return address, nil
}

func (t *tab) navigate(ctx context.Context, address string) error {
	select {
	case <-t.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	t.mu.Lock()
	t.idle, t.loading = false, true
	t.mu.Unlock()
	var got struct {
		ErrorText  string `json:"errorText"`
		IsDownload bool   `json:"isDownload"`
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	err := t.call(ctx, "Page.navigate", map[string]any{"url": address}, &got)
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("the website did not answer")
	}
	if err == nil && got.ErrorText != "" && !got.IsDownload && got.ErrorText != "net::ERR_ABORTED" {
		err = fmt.Errorf("the page did not open: %s", strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(got.ErrorText, "net::ERR_"), "_", " ")))
	}
	if err != nil || got.IsDownload || got.ErrorText != "" {
		t.mu.Lock()
		t.loading, t.idle = false, true
		t.mu.Unlock()
	}
	return err
}

// settle waits until the page came to rest after an action: until a
// navigation that began has loaded, or a moment when none did.
func (t *tab) settle(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, settleTime)
	defer cancel()
	start := time.Now()
	quiet := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.p.link.closed():
			return
		case <-time.After(50 * time.Millisecond):
		}
		t.mu.Lock()
		busy, waits := t.loading, t.dialog != nil || t.closed
		idle := t.idle
		t.mu.Unlock()
		if waits {
			return
		}
		if busy {
			quiet = time.Time{}
			continue
		}
		if quiet.IsZero() {
			quiet = time.Now()
		}
		// A page that loaded often fetches its content afterwards.
		rest := 350 * time.Millisecond
		if !idle {
			rest = 1500 * time.Millisecond
		}
		if time.Since(quiet) >= rest && time.Since(start) >= 350*time.Millisecond {
			return
		}
	}
}
