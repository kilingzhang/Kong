//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// setupTimeout is how long a new page may take to be set up.
const setupTimeout = 15 * time.Second

// tab is one page of a screen. Frames of other websites inside it run as
// sessions of their own.
type tab struct {
	p       *process
	target  string
	session string
	opener  string
	ready   chan struct{} // closed when it is set up

	mu      sync.Mutex
	screen  *Screen
	url     string
	title   string
	loading bool
	idle    bool // the network came to rest after the last navigation
	visits  int  // counts navigations
	crashed bool
	closed  bool
	frames  map[string]frameSession // by frame
	docs    map[string]int          // counts the pages of each session
	dialog  *Dialog
	chooser nodeRef // the file field a page wants files for
}

type frameSession struct{ session, parent string }

// Dialog is a question a page asks in a box of its own.
type Dialog struct {
	Kind string // "confirm", "prompt", or "beforeunload"
	Text string
}

type targetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	OpenerID string `json:"openerId"`
}

func (t *tab) call(ctx context.Context, method string, params, out any) error {
	return t.p.call(ctx, t.session, method, params, out)
}

// event handles what the browser reports. It runs on one goroutine, in order.
func (p *process) event(session, method string, params json.RawMessage) {
	switch method {
	case "Target.attachedToTarget":
		var e struct {
			SessionID  string     `json:"sessionId"`
			TargetInfo targetInfo `json:"targetInfo"`
		}
		if json.Unmarshal(params, &e) == nil {
			p.attached(session, e.SessionID, e.TargetInfo)
		}
		return
	case "Target.detachedFromTarget":
		var e struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(params, &e) == nil {
			p.detached(e.SessionID)
		}
		return
	case "Browser.downloadWillBegin", "Browser.downloadProgress":
		p.download(method, params)
		return
	}
	p.mu.Lock()
	t := p.tabs[session]
	p.mu.Unlock()
	if t != nil {
		t.event(session, method, params)
	}
}

func (p *process) attached(parent, session string, info targetInfo) {
	switch info.Type {
	case "page":
		t := &tab{p: p, target: info.TargetID, session: session, opener: info.OpenerID, ready: make(chan struct{}), url: info.URL, title: info.Title, frames: map[string]frameSession{}, docs: map[string]int{}}
		// What a page opens goes on to its address in a moment.
		t.loading = info.OpenerID != ""
		p.mu.Lock()
		p.tabs[session] = t
		screen := p.waiting[info.TargetID]
		delete(p.waiting, info.TargetID)
		if screen == nil && info.OpenerID != "" {
			for _, o := range p.tabs {
				if o.target == info.OpenerID {
					screen = o.owner()
				}
			}
		}
		if screen == nil {
			p.loose[info.TargetID] = t
		}
		p.mu.Unlock()
		if screen != nil {
			screen.add(t)
		}
		go t.setUp()
	case "iframe":
		p.mu.Lock()
		t := p.tabs[parent]
		if t != nil {
			p.tabs[session] = t
		}
		p.mu.Unlock()
		if t != nil {
			t.mu.Lock()
			t.frames[info.TargetID] = frameSession{session: session, parent: parent}
			t.mu.Unlock()
		}
		go p.setUp(session)
	default:
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
			defer cancel()
			_ = p.call(ctx, session, "Runtime.runIfWaitingForDebugger", nil, nil)
			_ = p.call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": session}, nil)
		}()
	}
}

var attachFrames = map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}

type setupCall struct {
	method string
	params any
}

// setUp readies a page. A page its opener started answers some calls only
// once it runs, so they are all sent before the first answer.
func (p *process) setUp(session string, calls ...setupCall) {
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	calls = append([]setupCall{{"Page.enable", nil}, {"DOM.enable", nil}, {"Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}}}, calls...)
	calls = append(calls, setupCall{"Target.setAutoAttach", attachFrames}, setupCall{"Runtime.runIfWaitingForDebugger", nil})
	answers := make([]func(context.Context, any) error, len(calls))
	for i, c := range calls {
		answers[i] = p.link.send(session, c.method, c.params)
	}
	for _, wait := range answers {
		_ = wait(ctx, nil)
	}
}

func (t *tab) setUp() {
	defer close(t.ready)
	t.p.setUp(t.session,
		setupCall{"Page.setLifecycleEventsEnabled", map[string]any{"enabled": true}},
		setupCall{"Emulation.setDeviceMetricsOverride", map[string]any{"width": ScreenWidth, "height": ScreenHeight, "deviceScaleFactor": 1, "mobile": false}},
		setupCall{"Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}})
	if t.opener != "" {
		time.AfterFunc(3*time.Second, func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.visits == 0 { // its opener writes it instead
				t.loading, t.idle = false, true
			}
		})
	}
}

func (p *process) detached(session string) {
	p.mu.Lock()
	t := p.tabs[session]
	delete(p.tabs, session)
	if t != nil && t.session == session {
		delete(p.loose, t.target)
		for s, o := range p.tabs {
			if o == t {
				delete(p.tabs, s)
			}
		}
	}
	p.mu.Unlock()
	switch {
	case t == nil:
	case t.session == session:
		t.mu.Lock()
		t.closed = true
		screen := t.screen
		t.mu.Unlock()
		if screen != nil {
			screen.removed(t)
		}
	default:
		t.mu.Lock()
		for id, f := range t.frames {
			if f.session == session {
				delete(t.frames, id)
			}
		}
		t.mu.Unlock()
	}
}

func (t *tab) owner() *Screen {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.screen
}

func (t *tab) event(session, method string, params json.RawMessage) {
	var e struct {
		FrameID string `json:"frameId"`
		Name    string `json:"name"`
		URL     string `json:"url"`
		Type    string `json:"type"`
		Message string `json:"message"`
		Node    int64  `json:"backendNodeId"`
		Frame   struct {
			ID       string `json:"id"`
			ParentID string `json:"parentId"`
			URL      string `json:"url"`
			Fragment string `json:"urlFragment"`
		} `json:"frame"`
	}
	if method == "Page.screencastFrame" {
		if s := t.owner(); s != nil {
			s.view.frame(t, params)
		}
		return
	}
	if json.Unmarshal(params, &e) != nil {
		return
	}
	main := e.FrameID == t.target
	note, changed := "", false
	t.mu.Lock()
	switch method {
	case "Page.frameNavigated":
		if e.Frame.ID == t.target || t.frames[e.Frame.ID].session == session {
			t.docs[session]++
		}
		if e.Frame.ID == t.target && e.Frame.ParentID == "" {
			t.url, t.crashed, t.chooser = e.Frame.URL+e.Frame.Fragment, false, nodeRef{}
			t.idle = e.Type == "BackForwardCacheRestore" // a page that was kept as it was
			t.visits++
			changed = true
		}
	case "Page.navigatedWithinDocument":
		if main {
			t.url, changed = e.URL, true
		}
	case "Page.frameStartedLoading":
		if main {
			t.loading, t.idle, changed = true, false, true
		}
	case "Page.frameStoppedLoading":
		if main {
			t.loading, changed = false, true
		}
	case "Page.lifecycleEvent":
		if main && e.Name == "networkAlmostIdle" {
			t.idle = true
		}
	case "Page.javascriptDialogOpening":
		switch e.Type {
		case "alert":
			note = "The page showed a message: " + quote(short(e.Message, 500))
			fallthrough
		case "beforeunload":
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = t.call(ctx, "Page.handleJavaScriptDialog", map[string]any{"accept": true}, nil)
			}()
		default:
			t.dialog = &Dialog{Kind: e.Type, Text: short(e.Message, 1000)}
		}
	case "Page.javascriptDialogClosed":
		t.dialog = nil
	case "Page.fileChooserOpened":
		t.chooser = nodeRef{session: session, id: e.Node, doc: t.docs[session]}
	case "Inspector.targetCrashed":
		t.crashed = true
	}
	screen := t.screen
	t.mu.Unlock()
	if screen == nil {
		return
	}
	if note != "" {
		screen.note(note)
	}
	if changed {
		screen.b.changed(screen.id)
	}
	if method == "Page.frameStoppedLoading" && main || method == "Page.navigatedWithinDocument" && main {
		// The browser does not report titles, and a page may set its own late.
		for _, wait := range []time.Duration{0, time.Second} {
			time.AfterFunc(wait, func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				t.refresh(ctx)
			})
		}
	}
}

// refresh reads the page's title.
func (t *tab) refresh(ctx context.Context) {
	var got struct {
		TargetInfo targetInfo `json:"targetInfo"`
	}
	if t.p.call(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": t.target}, &got) != nil {
		return
	}
	t.mu.Lock()
	if t.title != got.TargetInfo.Title {
		t.title = got.TargetInfo.Title
		if t.screen != nil {
			defer t.screen.b.changed(t.screen.id)
		}
	}
	t.mu.Unlock()
}

// downloads are files on their way, by the browser's ID.
type download struct {
	screen    *Screen
	name, url string
}

// downloadElsewhere is the state of a file that is where the user's own
// downloads go, so that Kong does not know its path.
const downloadElsewhere = "elsewhere"

var downloads sync.Map // ID -> download

func (p *process) download(method string, params json.RawMessage) {
	var e struct {
		FrameID string `json:"frameId"`
		GUID    string `json:"guid"`
		URL     string `json:"url"`
		Name    string `json:"suggestedFilename"`
		State   string `json:"state"`
	}
	if json.Unmarshal(params, &e) != nil || e.GUID == "" || strings.ContainsAny(e.GUID, `/\`) {
		return
	}
	if method == "Browser.downloadWillBegin" {
		if s := p.screenOfFrame(e.FrameID); s != nil {
			downloads.Store(e.GUID, download{screen: s, name: e.Name, url: e.URL})
			if !s.fetchBegan(e.GUID) {
				s.note("A download of " + quote(e.Name) + " has started.")
			}
		}
		return
	}
	if e.State != "completed" && e.State != "canceled" && e.State != downloadElsewhere {
		return
	}
	v, ok := downloads.LoadAndDelete(e.GUID)
	if !ok {
		return
	}
	d, from := v.(download), filepath.Join(p.downloads, e.GUID)
	if e.State == downloadElsewhere {
		if d.screen.fetchEnded(e.GUID, fetched{file: File{Name: d.name}}) {
			return
		}
		d.screen.note(quote(d.name) + " was saved in the user's Downloads folder.")
		return
	}
	if e.State == "canceled" {
		_ = os.Remove(from)
		if d.screen.fetchEnded(e.GUID, fetched{err: errors.New("the download of " + quote(d.name) + " was stopped")}) {
			return
		}
		d.screen.note("The download of " + quote(d.name) + " was stopped.")
		return
	}
	to, err := keepFile(from, p.b.opts.FilesDir, d.name)
	if d.screen.fetchEnded(e.GUID, fetched{File{Name: d.name, Path: to}, err}) {
		return
	}
	if err != nil {
		d.screen.note("The download of " + quote(d.name) + " could not be saved: " + err.Error())
		return
	}
	d.screen.keep(to)
	d.screen.note("Downloaded " + to)
}

// keepFile moves a download to dir under a name that is free there.
func keepFile(from, dir, name string) (string, error) {
	name = filepath.Base(filepath.Clean("/" + strings.ReplaceAll(name, `\`, "/")))
	if name == "/" || name == "." || strings.HasPrefix(name, ".") {
		name = "download" + strings.TrimPrefix(name, "/")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ext := filepath.Ext(name)
	for i := range 1000 {
		to := filepath.Join(dir, name)
		if i > 0 {
			to = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i+1, ext))
		}
		// Linking fails when the name is taken, unlike renaming.
		if err := os.Link(from, to); os.IsExist(err) {
			continue
		} else if err != nil {
			return to, os.Rename(from, to)
		}
		return to, os.Remove(from)
	}
	return "", fmt.Errorf("too many files are named %s", name)
}

func (p *process) screenOfFrame(frame string) *Screen {
	p.mu.Lock()
	defer p.mu.Unlock()
	var newest *Screen
	for _, t := range p.tabs {
		t.mu.Lock()
		_, inside := t.frames[frame]
		s := t.screen
		t.mu.Unlock()
		if s == nil {
			continue
		}
		if t.target == frame || inside {
			return s
		}
		if newest == nil || s.lastUsed().After(newest.lastUsed()) {
			newest = s
		}
	}
	// A frame of the same website as its page has no session of its own.
	return newest
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, "\n", " ") + `"` }

func short(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}

func remove[T comparable](list []T, v T) []T {
	return slices.DeleteFunc(slices.Clone(list), func(o T) bool { return o == v })
}
