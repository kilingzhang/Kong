//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// keelTabs is how many tabs Keel allows in one Space.
	keelTabs = 8
	// keelCleans is how long a Space is safe from Keel's own tidying up.
	keelCleans = 25 * time.Minute
)

// keelLink works in the user's own Keel. Every screen is a Space of its own
// there, in the background, which the user can look at and take over like
// any other. It answers as chrome does: a page is session "k1", and a frame
// of another website in it "k1/<its session in Keel>".
type keelLink struct {
	b    *Browser
	p    *process
	c    *keelConn
	pid  int
	news *mailbox
	wake chan struct{}

	making sync.Mutex // one Space at a time, so that names stay apart

	mu     sync.Mutex
	spaces map[*Screen]*keelSpace
	pages  map[string]*keelPage // by session
	next   int
	takes  int        // counts the times a Space was taken back
	files  []keelFile // kept for us, until their page reports them
}

// keelSpace is the Space of a screen. Its fields are guarded by keelLink.mu.
type keelSpace struct {
	id     int
	name   string
	screen *Screen
	away   bool      // the user controls it in Keel
	ending bool      // Kong closes it
	used   time.Time // when a bot worked in it last
	popup  time.Time // when a page opened another one last
	listed time.Time // when its pages were listed last

	changing sync.Mutex // held while its pages are listed, opened or closed
}

// keelPage is a tab in a Space. Its fields are guarded by keelLink.mu.
type keelPage struct {
	space       *keelSpace
	session     string
	id          string   // Keel's own
	target      string   // the browser's
	frames      []string // Keel's sessions of the frames from other websites
	used, heard time.Time
	armed       time.Time // when Keel was asked last to keep its downloads
	dressed     bool

	dressing sync.Mutex
}

// startKeel connects to Keel, and opens it when it is closed and open says so.
func (b *Browser) startKeel(ctx context.Context, p *process, open bool) error {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	p.downloads = filepath.Join(b.opts.ProfileDir, "Keel Downloads")
	if err := os.MkdirAll(p.downloads, 0o700); err != nil {
		return err
	}
	reach := b.opts.Keel.dial
	if open {
		reach = b.opts.Keel.connect
	}
	c, pid, err := reach(ctx)
	if err != nil {
		return err
	}
	k := &keelLink{b: b, p: p, pid: pid, news: newMailbox(), wake: make(chan struct{}, 1), spaces: map[*Screen]*keelSpace{}, pages: map[string]*keelPage{}}
	k.c = newKeelConn(c, k.event)
	p.link = k
	if err := k.c.call(ctx, "subscribe", map[string]any{"events": []string{"download"}}, nil); err != nil {
		k.kill()
		return fmt.Errorf("the user's browser Keel did not answer: %w", err)
	}
	k.sweep(ctx)
	go k.news.deliver(k.c.done, p.event)
	go k.watch()
	go func() {
		<-k.c.done
		b.ended(p)
	}()
	return nil
}

func (k *keelLink) closed() <-chan struct{} { return k.c.done }
func (k *keelLink) tabLimit() int           { return keelTabs }
func (k *keelLink) save(context.Context)    {} // the user's sign-ins are Keel's
func (k *keelLink) kill()                   { _ = k.c.c.Close() }
func nothing(context.Context, any) error    { return nil }
func failed(err error) func(context.Context, any) error {
	return func(context.Context, any) error { return err }
}

// keelDress makes a page the screen of a bot: of its size, working as if it
// had the focus, and asking Kong instead of the user for files. A page at
// rest goes without, so that it looks right when the user opens it.
var keelDress = []struct {
	method  string
	on, off any
}{
	{"Emulation.setDeviceMetricsOverride", map[string]any{"width": ScreenWidth, "height": ScreenHeight, "deviceScaleFactor": 1, "mobile": false}, nil},
	{"Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, map[string]any{"enabled": false}},
	{"Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}, map[string]any{"enabled": false}},
}

func (k *keelLink) send(session, method string, params any) func(context.Context, any) error {
	if session == "" {
		if method != "Target.getTargetInfo" {
			return nothing
		}
		asked, _ := params.(map[string]any)
		session, params = k.sessionOf(fmt.Sprint(asked["targetId"])), nil
	}
	root, frame, _ := strings.Cut(session, "/")
	k.mu.Lock()
	pg := k.pages[root]
	k.mu.Unlock()
	if pg == nil {
		return failed(errGone)
	}
	switch method {
	case "Target.setAutoAttach", "Runtime.runIfWaitingForDebugger":
		return nothing // Keel does so itself
	case "Page.bringToFront":
		return nothing // never in the user's way
	case "Emulation.setDeviceMetricsOverride", "Emulation.setFocusEmulationEnabled":
		return nothing // dress does
	case "Page.setInterceptFileChooserDialog":
		if frame == "" {
			return nothing
		}
	case "Page.handleJavaScriptDialog":
		k.use(pg)
		return k.answer(pg, params)
	case "Page.screencastFrameAck", "Page.stopScreencast":
		return k.cdp(pg, frame, method, params)
	}
	k.use(pg)
	if err := k.dress(pg); err != nil {
		return failed(err)
	}
	return k.cdp(pg, frame, method, params)
}

func (k *keelLink) sessionOf(target string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	for session, pg := range k.pages {
		if pg.target == target {
			return session
		}
	}
	return ""
}

// use notes that a page is worked in, so that its events come fast.
func (k *keelLink) use(pg *keelPage) {
	k.mu.Lock()
	rested := time.Since(pg.used) > keelBusy
	pg.used = time.Now()
	pg.space.used = pg.used
	k.mu.Unlock()
	if rested {
		k.poke()
	}
}

func (k *keelLink) poke() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// cdp sends a protocol call to a page, or to a frame in it.
func (k *keelLink) cdp(pg *keelPage, frame, method string, params any) func(context.Context, any) error {
	if params == nil {
		params = struct{}{}
	}
	asked := map[string]any{"id": 1, "method": method, "params": params}
	if frame != "" {
		asked["sessionId"] = frame
	}
	raw, err := json.Marshal(asked)
	if err != nil {
		return failed(err)
	}
	ask := func() func(context.Context, any) error {
		return k.c.ask("sendCDPMessage", map[string]any{"spaceId": pg.space.id, "pageId": pg.id, "pageScoped": true, "message": string(raw)})
	}
	wait := ask()
	return func(ctx context.Context, out any) error {
		var got struct {
			Result json.RawMessage `json:"result"`
			Error  *pageError      `json:"error"`
		}
		err := wait(ctx, &got)
		for try := 0; try < 8 && stale(err); try++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(120 * time.Millisecond):
			}
			err = ask()(ctx, &got)
		}
		if err != nil {
			return k.refusal(pg.space, err)
		}
		switch {
		case got.Error != nil:
			return fmt.Errorf("%s: %w", method, got.Error)
		case out == nil:
			return nil
		}
		return json.Unmarshal(got.Result, out)
	}
}

// stale reports that Keel did nothing, because the page went on to another
// document at that moment. The same call works a moment later.
func stale(err error) bool {
	var e *keelError
	return errors.As(err, &e) && (strings.Contains(e.code, "stale-") || strings.Contains(e.text, "stale-"))
}

// refusal notices that the user took a Space over.
func (k *keelLink) refusal(sp *keelSpace, err error) error {
	if !refused(err, keelUserHasIt) {
		return err
	}
	k.control(sp, true)
	return ErrUserHasIt
}

// control notes who has a Space, and tells its screen when that is news.
func (k *keelLink) control(sp *keelSpace, user bool) {
	k.mu.Lock()
	was := sp.away
	sp.away = user
	if user {
		for _, pg := range k.pages {
			if pg.space == sp {
				pg.dressed = false // Keel undoes some of it
			}
		}
	}
	k.mu.Unlock()
	if was == user {
		return
	}
	if sp.screen.take(user, user) && !user && k.b.opts.Returned != nil && sp.screen.id != "" {
		k.b.opts.Returned(sp.screen.id)
	}
}

func (k *keelLink) takeBack(ctx context.Context, s *Screen) error {
	k.mu.Lock()
	sp := k.spaces[s]
	k.mu.Unlock()
	if sp == nil {
		return nil
	}
	if err := k.c.call(ctx, "takeOverTaskSpace", map[string]any{"spaceId": sp.id}, nil); err != nil {
		return err
	}
	k.mu.Lock()
	sp.away = false
	k.takes++
	k.mu.Unlock()
	return nil
}

// dress readies a page for a bot, unless it is ready.
func (k *keelLink) dress(pg *keelPage) error {
	pg.dressing.Lock()
	defer pg.dressing.Unlock()
	k.mu.Lock()
	dressed, armed, frames := pg.dressed, time.Since(pg.armed) < time.Second, slices.Clone(pg.frames)
	k.mu.Unlock()
	if dressed && armed {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !armed {
		if err := k.arm(ctx, pg); errors.Is(err, ErrUserHasIt) || errors.Is(err, errGone) {
			return err
		}
	}
	if !dressed {
		for _, d := range keelDress {
			if err := k.cdp(pg, "", d.method, d.on)(ctx, nil); errors.Is(err, ErrUserHasIt) || errors.Is(err, errGone) {
				return err
			}
		}
		for _, frame := range frames {
			_ = k.cdp(pg, frame, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": true})(ctx, nil)
		}
	}
	k.mu.Lock()
	pg.dressed = true
	k.mu.Unlock()
	return nil
}

// undress gives a page back its size in Keel and the user's own file picker.
func (k *keelLink) undress(ctx context.Context, pg *keelPage) {
	pg.dressing.Lock()
	defer pg.dressing.Unlock()
	k.mu.Lock()
	frames := slices.Clone(pg.frames)
	pg.dressed = false
	k.mu.Unlock()
	_ = k.cdp(pg, "", "Emulation.clearDeviceMetricsOverride", nil)(ctx, nil)
	for _, d := range keelDress {
		if d.off != nil {
			_ = k.cdp(pg, "", d.method, d.off)(ctx, nil)
		}
	}
	for _, frame := range frames {
		_ = k.cdp(pg, frame, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": false})(ctx, nil)
	}
}

// answer closes a question of a page. Keel's own way comes first, because a
// call that waits for the question to close would hold up any other.
func (k *keelLink) answer(pg *keelPage, params any) func(context.Context, any) error {
	return func(ctx context.Context, _ any) error {
		said, _ := params.(map[string]any)
		do := map[string]any{"spaceId": pg.space.id, "pageId": pg.id, "action": "list"}
		var open []struct {
			ID string `json:"dialogId"`
		}
		if err := k.c.call(ctx, "dialog", do, &open); err != nil {
			return k.refusal(pg.space, err)
		}
		if len(open) > 0 {
			do["action"], do["dialogId"] = "dismiss", open[0].ID
			if yes, _ := said["accept"].(bool); yes {
				do["action"] = "accept"
			}
			if text, ok := said["promptText"]; ok {
				do["input"] = text
			}
			if k.c.call(ctx, "dialog", do, nil) == nil {
				return nil
			}
		}
		return k.cdp(pg, "", "Page.handleJavaScriptDialog", params)(ctx, nil)
	}
}

// keelOpen is a Space as Keel lists it.
type keelOpen struct {
	ID        int      `json:"id"`
	Name      string   `json:"name"`
	CreatedBy string   `json:"createdBy,omitempty"`
	Ownership string   `json:"ownership,omitempty"`
	Titles    []string `json:"recentTabTitles,omitempty"`
}

func (k *keelLink) list(ctx context.Context) ([]keelOpen, error) {
	var got struct {
		Spaces []keelOpen `json:"taskSpaces"`
	}
	err := k.c.call(ctx, "listTaskSpaces", nil, &got)
	return got.Spaces, err
}

// keelTab is a tab as Keel lists it. One that no agent has taken up has no label.
type keelTab struct {
	ID       string  `json:"targetId"`
	Engine   string  `json:"enginePageId"`
	Label    *string `json:"label"`
	OpenedBy string  `json:"openedBy"`
}

func (k *keelLink) tabs(ctx context.Context, space int) ([]keelTab, error) {
	var got struct {
		Tabs []keelTab `json:"tabs"`
	}
	err := k.c.call(ctx, "listTabs", map[string]any{"spaceId": space}, &got)
	return got.Tabs, err
}

// space returns the Space of a screen, and makes it when there is none.
func (k *keelLink) space(ctx context.Context, s *Screen) (sp *keelSpace, fresh bool, err error) {
	k.making.Lock()
	defer k.making.Unlock()
	k.mu.Lock()
	sp = k.spaces[s]
	k.mu.Unlock()
	if sp != nil {
		return sp, false, nil
	}
	base := ""
	if k.b.opts.Name != nil {
		base = strings.TrimSpace(k.b.opts.Name(s.id))
	}
	if base == "" {
		base = "Kong"
	}
	for {
		open, err := k.list(ctx)
		if err != nil {
			return nil, false, err
		}
		// Asking for a name an agent has already would give us its Space.
		name := base
		for n := 2; slices.ContainsFunc(open, func(o keelOpen) bool { return o.Name == name }); n++ {
			name = fmt.Sprintf("%s %d", base, n)
		}
		var got keelOpen
		err = k.c.call(ctx, "createTaskSpace", map[string]any{"name": name}, &got)
		if err == nil {
			sp = &keelSpace{id: got.ID, name: name, screen: s, used: time.Now()}
			break
		}
		if !refused(err, "EGO_BROWSER_UNAVAILABLE") {
			return nil, false, err
		}
		select { // it is still starting
		case <-ctx.Done():
			return nil, false, errors.New("the user's browser Keel has no window open")
		case <-time.After(300 * time.Millisecond):
		}
	}
	k.mu.Lock()
	k.spaces[s] = sp
	k.mu.Unlock()
	k.remember()
	return sp, true, nil
}

func (k *keelLink) openTab(ctx context.Context, s *Screen) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	for again := false; ; again = true {
		sp, fresh, err := k.space(ctx, s)
		if err != nil {
			return "", err
		}
		target, err := k.openIn(ctx, sp, fresh)
		if err == nil || again || errors.Is(err, ErrUserHasIt) {
			return target, err
		}
		if open, e := k.list(ctx); e != nil || slices.ContainsFunc(open, func(o keelOpen) bool { return o.ID == sp.id && o.Ownership != "inactive" }) {
			return "", err
		}
		if k.gone(sp) {
			return "", ErrEnded
		}
	}
}

func (k *keelLink) openIn(ctx context.Context, sp *keelSpace, fresh bool) (string, error) {
	sp.changing.Lock()
	defer sp.changing.Unlock()
	id := ""
	if fresh { // a new Space has an empty page
		tabs, err := k.tabs(ctx, sp.id)
		if err != nil {
			return "", err
		}
		if len(tabs) > 0 {
			id = tabs[0].ID
		}
	}
	if id == "" {
		var got keelTab
		if err := k.c.call(ctx, "createTab", map[string]any{"spaceId": sp.id}, &got); err != nil {
			return "", k.refusal(sp, err)
		}
		id = got.ID
	}
	return k.attach(ctx, sp, id, "")
}

// attach takes a tab up and reports it the way the protocol does.
func (k *keelLink) attach(ctx context.Context, sp *keelSpace, id, opener string) (string, error) {
	pg := &keelPage{space: sp, id: id, used: time.Now()}
	var got struct {
		TargetInfo targetInfo `json:"targetInfo"`
	}
	if err := k.cdp(pg, "", "Target.getTargetInfo", nil)(ctx, &got); err != nil {
		return "", err
	}
	info := got.TargetInfo
	if info.TargetID == "" {
		return "", errors.New("the page did not answer")
	}
	info.Type, info.OpenerID = "page", opener
	k.mu.Lock()
	k.next++
	pg.session, pg.target = fmt.Sprintf("k%d", k.next), info.TargetID
	k.pages[pg.session] = pg
	k.mu.Unlock()
	k.put("", "Target.attachedToTarget", map[string]any{"sessionId": pg.session, "targetInfo": info})
	k.poke()
	return pg.target, nil
}

// put reports an event.
func (k *keelLink) put(session, method string, params any) {
	raw, ok := params.(json.RawMessage)
	if !ok {
		raw, _ = json.Marshal(params)
	}
	k.news.put(message{Session: session, Method: method, Params: raw})
}

// left forgets a tab that is closed.
func (k *keelLink) left(pg *keelPage) {
	k.mu.Lock()
	_, known := k.pages[pg.session]
	delete(k.pages, pg.session)
	k.mu.Unlock()
	if known {
		k.put("", "Target.detachedFromTarget", map[string]any{"sessionId": pg.session})
	}
}

func (k *keelLink) pagesOf(sp *keelSpace) []*keelPage {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []*keelPage
	for _, pg := range k.pages {
		if pg.space == sp {
			out = append(out, pg)
		}
	}
	return out
}

// gone drops a Space that is not there anymore. It reports whether the user
// closed it, which means stop, as Keel's button for it says. Keel itself
// closes only a Space nobody has used for half an hour.
func (k *keelLink) gone(sp *keelSpace) (byUser bool) {
	k.mu.Lock()
	ours := k.spaces[sp.screen] != sp || sp.ending
	byUser = !ours && time.Since(sp.used) < keelCleans && sp.screen.id != ""
	k.mu.Unlock()
	if ours {
		return false
	}
	k.forget(sp)
	sp.screen.take(false, false)
	if byUser && k.b.opts.Ended != nil {
		k.b.opts.Ended(sp.screen.id)
	}
	return byUser
}

// forget drops a Space Kong is done with.
func (k *keelLink) forget(sp *keelSpace) {
	for _, pg := range k.pagesOf(sp) {
		k.left(pg)
	}
	k.mu.Lock()
	if k.spaces[sp.screen] == sp {
		delete(k.spaces, sp.screen)
	}
	k.mu.Unlock()
	k.remember()
}

func (k *keelLink) closeTab(ctx context.Context, target string) error {
	k.mu.Lock()
	pg := k.pages[k.sessionOfLocked(target)]
	k.mu.Unlock()
	if pg == nil {
		return nil
	}
	pg.space.changing.Lock()
	defer pg.space.changing.Unlock()
	if err := k.closePage(ctx, pg.space.id, pg.id); refused(err, "cleanup-protected") {
		return errors.New("the user worked in this tab, so it stays open. Open a new one instead")
	} else if err != nil {
		return k.refusal(pg.space, err)
	}
	k.left(pg)
	return nil
}

// closePage closes a tab. Keel refuses when the user worked in it.
func (k *keelLink) closePage(ctx context.Context, space int, id string) error {
	at := map[string]any{"spaceId": space, "pageId": id}
	var got struct {
		State  string `json:"state"`
		Detail string `json:"errorDetail"`
	}
	err := k.c.call(ctx, "closeTab", at, &got)
	if refused(err, "blockedByBeforeUnload") {
		// Leaving the page first answers its question whether to stay.
		_ = k.cdp(&keelPage{space: &keelSpace{id: space}, id: id}, "", "Page.navigate", map[string]any{"url": "about:blank"})(ctx, nil)
		err = k.c.call(ctx, "closeTab", at, &got)
	}
	if err == nil && got.State == "failed" {
		err = &keelError{code: got.Detail}
	}
	return err
}

func (k *keelLink) sessionOfLocked(target string) string {
	for session, pg := range k.pages {
		if pg.target == target {
			return session
		}
	}
	return ""
}

func (k *keelLink) closeScreen(ctx context.Context, s *Screen, _ []string) {
	k.mu.Lock()
	sp := k.spaces[s]
	k.mu.Unlock()
	if sp == nil {
		return
	}
	sp.changing.Lock()
	defer sp.changing.Unlock()
	k.mu.Lock()
	away := sp.away
	sp.ending = true
	k.mu.Unlock()
	if !away { // what the user took over stays theirs
		k.closeSpace(ctx, sp.id)
	}
	k.forget(sp)
}

// closeSpace closes a Space with what bots opened in it. Keel moves the tabs
// that are left, which the user opened or worked in, to a Space of theirs.
func (k *keelLink) closeSpace(ctx context.Context, id int) {
	tabs, err := k.tabs(ctx, id)
	if err != nil {
		return
	}
	for _, t := range tabs {
		if t.OpenedBy == "user" {
			continue
		}
		_ = k.closePage(ctx, id, t.ID)
	}
	_ = k.c.call(ctx, "closeTaskSpace", map[string]any{"spaceId": id}, nil)
}

// finish closes the Spaces of bots. Keel itself goes on.
func (k *keelLink) finish(ctx context.Context) {
	k.mu.Lock()
	screens := slices.Collect(maps.Keys(k.spaces))
	k.mu.Unlock()
	for _, s := range screens {
		k.closeScreen(ctx, s, nil)
	}
}

// keelLeft is what Kong has open in Keel, kept for a Kong that ended without
// closing it.
type keelLeft struct {
	PID    int        `json:"pid"` // of the Keel it is in
	Spaces []keelOpen `json:"spaces"`
}

func (k *keelLink) leftFile() string {
	return filepath.Join(k.b.opts.ProfileDir, "Keel Spaces.json")
}

func (k *keelLink) remember() {
	k.mu.Lock()
	defer k.mu.Unlock()
	left := keelLeft{PID: k.pid, Spaces: []keelOpen{}}
	for _, sp := range k.spaces {
		left.Spaces = append(left.Spaces, keelOpen{ID: sp.id, Name: sp.name})
	}
	raw, _ := json.Marshal(left)
	_ = os.WriteFile(k.leftFile(), raw, 0o600)
}

// sweep closes the Spaces a Kong that ended suddenly left behind.
func (k *keelLink) sweep(ctx context.Context) {
	raw, err := os.ReadFile(k.leftFile())
	var left keelLeft
	if err != nil || json.Unmarshal(raw, &left) != nil || len(left.Spaces) == 0 {
		return
	}
	open, err := k.list(ctx)
	if err != nil {
		return
	}
	var closed []int
	for _, o := range open {
		ours := slices.ContainsFunc(left.Spaces, func(l keelOpen) bool { return l.ID == o.ID && l.Name == o.Name })
		if !ours || o.CreatedBy != "agent" {
			continue
		}
		if o.Ownership != "agent" {
			if left.PID == k.pid {
				continue // the user took it over
			}
			// A Keel that started again gives every Space to the user first.
			if k.c.call(ctx, "takeOverTaskSpace", map[string]any{"spaceId": o.ID}, nil) != nil {
				continue
			}
		}
		k.closeSpace(ctx, o.ID)
		closed = append(closed, o.ID)
	}
	k.remember()
	// Keel lists a Space for a moment longer. Its name is free only then.
	still := func(o keelOpen) bool { return slices.Contains(closed, o.ID) }
	for end := time.Now().Add(2 * time.Second); len(closed) > 0 && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if open, err = k.list(ctx); err != nil || !slices.ContainsFunc(open, still) {
			return
		}
	}
}
