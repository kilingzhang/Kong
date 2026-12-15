//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// keelBusy is how long a page counts as worked in after a call.
	keelBusy = 5 * time.Second
	// keelFast and keelSlow are the time between two looks at the events of a
	// page that is worked in, and of one at rest.
	keelFast = 60 * time.Millisecond
	keelSlow = 2 * time.Second
	// keelRest is when a page goes back to how the user sees it. Bots think
	// between two steps, and a page may close a menu when its size changes.
	keelRest = time.Minute
)

// watch brings what happens in Keel. Keel keeps the events of a page until
// somebody asks for them.
func (k *keelLink) watch() {
	var asked time.Time
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if time.Since(asked) >= keelSlow {
			k.controls(ctx)
			asked = time.Now()
		}
		k.mu.Lock()
		spaces := slices.Collect(maps.Values(k.spaces))
		k.mu.Unlock()
		wait := keelSlow
		for _, sp := range spaces {
			if k.look(ctx, sp) {
				wait = keelFast
			}
		}
		cancel()
		select {
		case <-k.c.done:
			return
		case <-k.wake:
		case <-time.After(wait):
		}
	}
}

// controls finds out who has the Spaces, and which of them are gone.
func (k *keelLink) controls(ctx context.Context) {
	k.mu.Lock()
	takes, spaces := k.takes, slices.Collect(maps.Values(k.spaces))
	k.mu.Unlock()
	if len(spaces) == 0 {
		return
	}
	open, err := k.list(ctx)
	k.mu.Lock()
	old := takes != k.takes
	k.mu.Unlock()
	if err != nil || old {
		return
	}
	for _, sp := range spaces {
		i := slices.IndexFunc(open, func(o keelOpen) bool { return o.ID == sp.id })
		if i < 0 || open[i].Ownership == "inactive" {
			k.gone(sp)
			continue
		}
		k.control(sp, open[i].Ownership != "agent")
	}
}

// look brings the events of a Space. It reports whether somebody works there.
func (k *keelLink) look(ctx context.Context, sp *keelSpace) (busy bool) {
	watched := ""
	if sp.screen.watched() {
		if t := sp.screen.current(); t != nil {
			watched = t.session
		}
	}
	for _, pg := range k.pagesOf(sp) {
		k.mu.Lock()
		rest, heard, dressed, away := time.Since(pg.used), time.Since(pg.heard), pg.dressed, sp.away
		k.mu.Unlock()
		active := rest < keelBusy || pg.session == watched
		busy = busy || active && !away
		if active && !away {
			k.arm(ctx, pg)
		}
		if active || heard >= keelSlow {
			k.hear(ctx, pg)
		}
		if dressed && !away && !active && rest > keelRest {
			k.undress(ctx, pg)
		}
	}
	every := keelSlow
	if busy {
		every = keelSlow / 4
	}
	k.mu.Lock()
	due := !sp.away && (time.Since(sp.listed) >= every || time.Since(sp.popup) < time.Second)
	k.mu.Unlock()
	if due {
		k.sync(ctx, sp)
	}
	return busy
}

// sync takes up the tabs pages opened, and forgets the ones that are closed.
func (k *keelLink) sync(ctx context.Context, sp *keelSpace) {
	if !sp.changing.TryLock() {
		return
	}
	defer sp.changing.Unlock()
	tabs, err := k.tabs(ctx, sp.id)
	if err != nil {
		return
	}
	k.mu.Lock()
	sp.listed = time.Now()
	k.mu.Unlock()
	known := k.pagesOf(sp)
	for _, pg := range known {
		if !slices.ContainsFunc(tabs, func(t keelTab) bool { return t.ID == pg.id }) {
			k.left(pg)
		}
	}
	for _, t := range tabs {
		// What the user opened there is theirs.
		if t.Label != nil || t.OpenedBy == "user" || slices.ContainsFunc(known, func(pg *keelPage) bool { return pg.id == t.ID }) {
			continue
		}
		opener := ""
		if from := k.adopt(ctx, sp, t, known); from != nil {
			opener = from.target
		} else {
			continue
		}
		_, _ = k.attach(ctx, sp, t.ID, opener)
	}
}

// adopt takes up a tab a page opened and returns that page. Keel closes the
// tab for us later only when it knows which page opened it.
func (k *keelLink) adopt(ctx context.Context, sp *keelSpace, t keelTab, from []*keelPage) *keelPage {
	front := sp.screen.current()
	slices.SortStableFunc(from, func(a, b *keelPage) int {
		first := func(pg *keelPage) int {
			if front != nil && pg.target == front.target {
				return 0
			}
			return 1
		}
		return first(a) - first(b)
	})
	for _, pg := range from {
		if k.c.call(ctx, "popupAdopt", map[string]any{"spaceId": sp.id, "pageId": pg.id, "popupId": t.Engine}, nil) == nil {
			return pg
		}
	}
	if len(from) > 0 && k.c.call(ctx, "adoptPage", map[string]any{"spaceId": sp.id, "targetId": t.ID}, nil) == nil {
		return from[0]
	}
	return nil
}

// hear brings the events of a page in order.
func (k *keelLink) hear(ctx context.Context, pg *keelPage) {
	var list []message
	err := k.c.call(ctx, "events.drain", map[string]any{"spaceId": pg.space.id, "pageId": pg.id}, &list)
	k.mu.Lock()
	pg.heard = time.Now()
	k.mu.Unlock()
	if err != nil {
		return
	}
	for _, m := range list {
		k.happened(pg, m)
	}
}

func (k *keelLink) happened(pg *keelPage, m message) {
	session := pg.session
	if m.Session != "" {
		session += "/" + m.Session
	}
	switch {
	case strings.HasPrefix(m.Method, "Network."), strings.HasPrefix(m.Method, "Runtime."), strings.HasPrefix(m.Method, "DOM."):
		return
	case m.Method == "Page.downloadWillBegin":
		k.put("", "Browser.downloadWillBegin", m.Params)
		return
	case m.Method == "Page.downloadProgress":
		k.downloaded(pg, m.Params)
		return
	case m.Method == "Page.windowOpen":
		k.mu.Lock()
		pg.space.popup = time.Now()
		k.mu.Unlock()
		return
	case m.Method == "Target.attachedToTarget", m.Method == "Target.detachedFromTarget":
		var e struct {
			SessionID  string     `json:"sessionId"`
			TargetInfo targetInfo `json:"targetInfo"`
		}
		if json.Unmarshal(m.Params, &e) != nil {
			return
		}
		k.mu.Lock()
		pg.frames = remove(pg.frames, e.SessionID)
		if m.Method == "Target.attachedToTarget" && e.TargetInfo.Type == "iframe" {
			pg.frames = append(pg.frames, e.SessionID)
		}
		k.mu.Unlock()
		k.put(session, m.Method, map[string]any{"sessionId": pg.session + "/" + e.SessionID, "targetInfo": e.TargetInfo})
		return
	case m.Method == "Page.frameNavigated":
		var e struct {
			Frame struct {
				ParentID string `json:"parentId"`
				Type     string `json:"mimeType"`
			} `json:"frame"`
		}
		if json.Unmarshal(m.Params, &e) == nil && e.Frame.ParentID == "" && m.Session == "" && e.Frame.Type == "application/pdf" {
			go k.savePDF(pg)
		}
	}
	k.put(session, m.Method, m.Params)
}

// savePDF downloads the file a page shows, so that the bot can read it. Keel
// shows PDF files, as the user wants it.
func (k *keelLink) savePDF(pg *keelPage) {
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	if k.dress(pg) != nil || k.arm(ctx, pg) != nil {
		return
	}
	_ = k.cdp(pg, "", "Runtime.evaluate", map[string]any{"userGesture": true, "expression": `(() => {
  const a = document.createElement('a');
  a.href = location.href;
  a.download = '';
  (document.body || document.documentElement).append(a);
  a.click();
  a.remove();
})()`})(ctx, nil)
}

// arm asks Keel to keep the next files of a page for us. Otherwise they go
// where the user's own go. Keel forgets it whenever the page begins to load
// something, and asking twice changes nothing, so a page that is worked in is
// asked for all the time.
func (k *keelLink) arm(ctx context.Context, pg *keelPage) error {
	err := k.c.call(ctx, "download.arm", map[string]any{"spaceId": pg.space.id, "pageId": pg.id}, nil)
	k.mu.Lock()
	pg.armed = time.Now()
	k.mu.Unlock()
	if err != nil {
		return k.refusal(pg.space, err)
	}
	return nil
}

// keelFile is a file Keel kept for us.
type keelFile struct{ page, url, name, path string }

// event handles the files Keel keeps. It runs where answers are read, so it
// must not wait for one.
func (k *keelLink) event(name string, data json.RawMessage) {
	var e struct {
		Page     string `json:"pageId"`
		ID       int64  `json:"downloadId"`
		URL      string `json:"url"`
		Name     string `json:"suggestedFilename"`
		Complete bool   `json:"complete"`
	}
	if name != "download" || json.Unmarshal(data, &e) != nil || !e.Complete {
		return
	}
	k.mu.Lock()
	var pg *keelPage
	for _, o := range k.pages {
		if o.id == e.Page {
			pg = o
		}
	}
	k.mu.Unlock()
	if pg == nil {
		return // another agent's
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		f := keelFile{page: e.Page, url: e.URL, name: e.Name, path: filepath.Join(k.p.downloads, fmt.Sprintf("%s-%d", pg.session, e.ID))}
		at := map[string]any{"spaceId": pg.space.id, "pageId": pg.id, "downloadId": e.ID}
		with := maps.Clone(at)
		with["path"] = f.path
		if os.MkdirAll(k.p.downloads, 0o700) != nil || k.c.call(ctx, "download.saveAs", with, nil) != nil {
			return
		}
		_ = k.c.call(ctx, "download.delete", at, nil)
		k.mu.Lock()
		k.files = append(k.files, f)
		k.mu.Unlock()
	}()
}

// downloaded reports the end of a download: kept for us, or gone to where the
// user's own files go.
func (k *keelLink) downloaded(pg *keelPage, params json.RawMessage) {
	var e struct {
		GUID  string `json:"guid"`
		State string `json:"state"`
	}
	if json.Unmarshal(params, &e) != nil || e.State == "" || e.State == "inProgress" || filepath.Base(e.GUID) != e.GUID {
		return
	}
	if e.State != "completed" {
		k.put("", "Browser.downloadProgress", params)
		return
	}
	go func() {
		state := downloadElsewhere
		for range 60 {
			v, _ := downloads.Load(e.GUID) // its start may still be on its way
			d, _ := v.(download)
			if path := k.takeFile(pg.id, d.url, d.name); path != "" {
				if os.Rename(path, filepath.Join(k.p.downloads, e.GUID)) == nil {
					state = "completed"
				}
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		k.put("", "Browser.downloadProgress", map[string]any{"guid": e.GUID, "state": state})
	}()
}

func (k *keelLink) takeFile(page, url, name string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	i := slices.IndexFunc(k.files, func(f keelFile) bool { return f.page == page && (f.url == url || f.name == name) })
	if i < 0 {
		return ""
	}
	path := k.files[i].path
	k.files = slices.Delete(k.files, i, i+1)
	return path
}
