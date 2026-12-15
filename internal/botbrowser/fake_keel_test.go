//go:build !ios && !android

package botbrowser

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeKeel answers on a socket the way Keel does, with a browser of its own
// behind it. Tests never reach the Keel of the user.
type fakeKeel struct {
	t      *testing.T
	chrome *conn
	files  string
	keel   *Keel

	mu     sync.Mutex
	conns  []net.Conn
	spaces []*fakeSpace
	pages  map[string]*fakePage // by session
	owner  map[string]*fakePage // also by the sessions of their frames
	next   int
	saved  map[string]string // downloads on their way: their file name, by GUID
	opened int
	moved  []string // tabs that were left in a closed Space: the user finds them among theirs
	slow   bool     // a closed Space stays in the list for a moment
	deaf   bool     // it keeps no files, as when a page is too quick for Kong
}

type fakeSpace struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	CreatedBy string `json:"createdBy"`
	Ownership string `json:"ownership"`
}

type fakePage struct {
	id, session, label string
	space              *fakeSpace
	by                 string
	url                string
	armed              bool
	kept               bool // Keel does not close it
	events             []message
	calls              []string
}

func startFakeKeel(t *testing.T) *fakeKeel {
	t.Helper()
	exe := os.Getenv("KONG_TEST_BROWSER")
	if exe == "" {
		t.Skip("KONG_TEST_BROWSER is not set")
	}
	dir, err := os.MkdirTemp("/tmp", "keel") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	k := &fakeKeel{t: t, files: filepath.Join(dir, "files"), pages: map[string]*fakePage{}, owner: map[string]*fakePage{}, saved: map[string]string{}}
	cmd, r, w, err := startPiped(exe, []string{"--headless", "--user-data-dir=" + filepath.Join(dir, "profile"), "--no-first-run", "--use-mock-keychain", "--window-size=1000,700", "about:blank"})
	if err != nil {
		t.Fatal(err)
	}
	k.chrome = newConn(r, w, k.event)
	k.do("", "Browser.setDownloadBehavior", map[string]any{"behavior": "allowAndName", "downloadPath": k.files, "eventsEnabled": true}, nil)
	k.do("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}, nil)
	socket := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			k.mu.Lock()
			k.conns = append(k.conns, c)
			k.mu.Unlock()
			go k.serve(c)
		}
	}()
	bridge := filepath.Join(dir, "agent-bridge.json")
	k.keel = &Keel{Bridge: bridge, Installed: func() bool { return true }, Open: func(context.Context) error {
		k.mu.Lock()
		k.opened++
		k.mu.Unlock()
		raw, _ := json.Marshal(map[string]any{"socketPath": socket, "pid": 1})
		return os.WriteFile(bridge, raw, 0o600)
	}}
	t.Cleanup(func() {
		_ = ln.Close()
		k.hangUp()
		_ = w.Close()
		killTree(cmd)
		_ = cmd.Wait()
		_ = os.RemoveAll(dir)
	})
	return k
}

func (k *fakeKeel) hangUp() {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, c := range k.conns {
		_ = c.Close()
	}
	k.conns = nil
}

func (k *fakeKeel) do(session, method string, params, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return k.chrome.send(session, method, params)(ctx, out)
}

// event keeps what the browser reports until it is drained.
func (k *fakeKeel) event(session, method string, params json.RawMessage) {
	var e struct {
		SessionID  string     `json:"sessionId"`
		TargetInfo targetInfo `json:"targetInfo"`
		GUID       string     `json:"guid"`
		Frame      string     `json:"frameId"`
		Name       string     `json:"suggestedFilename"`
		State      string     `json:"state"`
	}
	_ = json.Unmarshal(params, &e)
	k.mu.Lock()
	defer k.mu.Unlock()
	if method == "Target.attachedToTarget" {
		go func() {
			for _, m := range []string{"Page.enable", "DOM.enable"} {
				_ = k.do(e.SessionID, m, nil, nil)
			}
			_ = k.do(e.SessionID, "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}, nil)
		}()
		if session == "" {
			pg := &fakePage{id: "PAGE-" + e.TargetInfo.TargetID, session: e.SessionID, by: "agent"}
			for _, o := range k.pages {
				if o.id == "PAGE-"+e.TargetInfo.OpenerID {
					pg.space = o.space
				}
			}
			k.pages[e.SessionID], k.owner[e.SessionID] = pg, pg
			return
		}
		k.owner[e.SessionID] = k.owner[session]
	}
	switch method {
	case "Target.detachedFromTarget":
		delete(k.pages, e.SessionID)
	case "Browser.downloadWillBegin", "Browser.downloadProgress":
		k.download(method, e.GUID, e.Frame, e.Name, e.State, params)
		return
	}
	if pg := k.owner[session]; pg != nil {
		if session == pg.session {
			session = ""
			if method == "Page.frameStartedLoading" {
				pg.armed = false
			}
		}
		pg.events = append(pg.events, message{Session: session, Method: method, Params: params})
	}
}

func (k *fakeKeel) download(method, guid, frame, name, state string, params json.RawMessage) {
	var of *fakePage
	for _, pg := range k.pages {
		if pg.space != nil && (of == nil || pg.id == "PAGE-"+frame) {
			of = pg
		}
	}
	if of == nil {
		return
	}
	of.events = append(of.events, message{Method: strings.Replace(method, "Browser.", "Page.", 1), Params: params})
	if name != "" && of.armed && !k.deaf {
		k.saved[guid] = name
	}
	if state == "completed" && k.saved[guid] != "" {
		k.push("download", map[string]any{"pageId": of.id, "downloadId": len(k.saved), "suggestedFilename": k.saved[guid], "terminal": true, "complete": true})
	}
}

func (k *fakeKeel) push(event string, data any) {
	raw, _ := json.Marshal(map[string]any{"event": event, "data": data})
	for _, c := range k.conns {
		_, _ = c.Write(append(raw, '\n'))
	}
}

func (k *fakeKeel) serve(c net.Conn) {
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var q struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(line, &q) != nil {
			return
		}
		go func() {
			answer := map[string]any{"id": q.ID, "ok": true}
			if res, code := k.answer(q.Method, q.Params); code != "" {
				answer["ok"], answer["error"], answer["error_code"] = false, "refused: "+code, code
			} else {
				answer["result"] = res
			}
			raw, _ := json.Marshal(answer)
			k.mu.Lock()
			_, _ = c.Write(append(raw, '\n'))
			k.mu.Unlock()
		}()
	}
}

func (k *fakeKeel) find(params map[string]any) (sp *fakeSpace, pg *fakePage) {
	id, _ := params["spaceId"].(float64)
	for _, s := range k.spaces {
		if s.ID == int(id) {
			sp = s
		}
	}
	page, _ := params["pageId"].(string)
	if page == "" {
		page, _ = params["targetId"].(string)
	}
	for _, p := range k.pages {
		if p.id == page && p.space == sp {
			pg = p
		}
	}
	return sp, pg
}

func (k *fakeKeel) newPage(sp *fakeSpace, by string) *fakePage {
	var got struct {
		TargetID string `json:"targetId"`
	}
	_ = k.do("", "Target.createTarget", map[string]any{"url": "about:blank", "newWindow": true}, &got)
	for range 500 {
		k.mu.Lock()
		for _, pg := range k.pages {
			if pg.id == "PAGE-"+got.TargetID {
				k.next++
				pg.space, pg.by = sp, by
				if by == "agent" {
					pg.label = fmt.Sprintf("p%d", k.next)
				}
				k.mu.Unlock()
				return pg
			}
		}
		k.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	return &fakePage{}
}

func (k *fakeKeel) answer(method string, params map[string]any) (res any, code string) {
	if method == "createTaskSpace" {
		k.mu.Lock()
		k.next++
		sp := &fakeSpace{ID: k.next, Name: params["name"].(string), CreatedBy: "agent", Ownership: "agent"}
		k.spaces = append(k.spaces, sp)
		k.mu.Unlock()
		k.newPage(sp, "agent")
		return sp, ""
	}
	k.mu.Lock()
	sp, pg := k.find(params)
	if method == "listTaskSpaces" {
		defer k.mu.Unlock()
		return map[string]any{"taskSpaces": slices.Clone(k.spaces)}, ""
	}
	if method == "subscribe" {
		k.mu.Unlock()
		return map[string]any{}, ""
	}
	if sp == nil {
		k.mu.Unlock()
		return nil, "EGO_TASK_SPACE_NOT_FOUND"
	}
	user := sp.Ownership != "agent"
	k.mu.Unlock()
	switch method {
	case "listTabs":
		k.mu.Lock()
		defer k.mu.Unlock()
		tabs := []map[string]any{}
		for _, p := range k.pages {
			if p.space == sp {
				label := any(p.label)
				if p.label == "" {
					label = nil
				}
				tabs = append(tabs, map[string]any{"targetId": p.id, "enginePageId": "E-" + p.id, "label": label, "openedBy": p.by})
			}
		}
		return map[string]any{"tabs": tabs}, ""
	case "takeOverTaskSpace":
		k.own(sp.ID, "agent")
		return "taken", ""
	}
	if user && method != "events.drain" {
		return nil, keelUserHasIt
	}
	switch method {
	case "createTab":
		p := k.newPage(sp, "agent")
		return map[string]any{"targetId": p.id, "label": p.label}, ""
	case "closeTaskSpace":
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.slow {
			time.AfterFunc(300*time.Millisecond, func() {
				k.mu.Lock()
				defer k.mu.Unlock()
				k.spaces = remove(k.spaces, sp)
			})
		} else {
			k.spaces = remove(k.spaces, sp)
		}
		for _, p := range k.pages {
			if p.space == sp {
				k.moved = append(k.moved, p.id)
			}
		}
		return "closed", ""
	}
	if pg == nil {
		return nil, "EGO_INVALID_ARGUMENT"
	}
	return k.onPage(pg, method, params)
}

func (k *fakeKeel) onPage(pg *fakePage, method string, params map[string]any) (any, string) {
	switch method {
	case "popupAdopt":
		k.mu.Lock()
		defer k.mu.Unlock()
		for _, p := range k.pages {
			if "E-"+p.id == params["popupId"] && p.space == pg.space && p.label == "" {
				k.next++
				p.label = fmt.Sprintf("p%d", k.next)
				return map[string]any{}, ""
			}
		}
		return nil, "EGO_OPERATION_FAILED"
	case "adoptPage":
		k.mu.Lock()
		defer k.mu.Unlock()
		pg.kept = true
		k.next++
		pg.label = fmt.Sprintf("p%d", k.next)
		return map[string]any{}, ""
	case "closeTab":
		if pg.kept {
			return map[string]any{"state": "failed", "errorDetail": "cleanup-protected"}, ""
		}
		_ = k.do("", "Target.closeTarget", map[string]any{"targetId": strings.TrimPrefix(pg.id, "PAGE-")}, nil)
		k.mu.Lock()
		defer k.mu.Unlock()
		delete(k.pages, pg.session)
		return map[string]any{}, ""
	case "events.drain":
		k.mu.Lock()
		defer k.mu.Unlock()
		out := append([]message{}, pg.events...)
		pg.events = nil
		return out, ""
	case "download.arm":
		k.mu.Lock()
		defer k.mu.Unlock()
		pg.armed = true
		return map[string]any{}, ""
	case "download.saveAs":
		k.mu.Lock()
		defer k.mu.Unlock()
		for guid := range k.saved {
			if err := os.Rename(filepath.Join(k.files, guid), params["path"].(string)); err == nil {
				return map[string]any{}, ""
			}
		}
		return nil, "download-not-complete"
	case "dialog":
		return []any{}, ""
	case "sendCDPMessage":
		var m struct {
			Session string         `json:"sessionId"`
			Method  string         `json:"method"`
			Params  map[string]any `json:"params"`
		}
		_ = json.Unmarshal([]byte(params["message"].(string)), &m)
		session := pg.session
		if m.Session != "" {
			session = m.Session
		}
		k.mu.Lock()
		pg.calls = append(pg.calls, m.Method)
		k.mu.Unlock()
		var got json.RawMessage
		if err := k.do(session, m.Method, m.Params, &got); err != nil {
			return map[string]any{"error": map[string]any{"message": err.Error()}}, ""
		}
		return map[string]any{"result": got}, ""
	}
	return map[string]any{}, ""
}

// own gives a Space to the agent or to the user, as its button in Keel does.
func (k *fakeKeel) own(id int, who string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, sp := range k.spaces {
		if sp.ID == id {
			sp.Ownership = who
		}
	}
}

// last is the newest Space.
func (k *fakeKeel) last() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.spaces) == 0 {
		return 0
	}
	return k.spaces[len(k.spaces)-1].ID
}

// end closes a Space with its tabs, as the user's button in Keel does.
func (k *fakeKeel) end(id int) {
	k.mu.Lock()
	k.spaces = slices.DeleteFunc(k.spaces, func(sp *fakeSpace) bool { return sp.ID == id })
	var pages []*fakePage
	for session, pg := range k.pages {
		if pg.space != nil && pg.space.ID == id {
			pages = append(pages, pg)
			delete(k.pages, session)
		}
	}
	k.mu.Unlock()
	for _, pg := range pages {
		_ = k.do("", "Target.closeTarget", map[string]any{"targetId": strings.TrimPrefix(pg.id, "PAGE-")}, nil)
	}
}

func (k *fakeKeel) names() (out []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, sp := range k.spaces {
		out = append(out, sp.Name)
	}
	return out
}

func (k *fakeKeel) called(method string) (n int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, pg := range k.pages {
		for _, m := range pg.calls {
			if m == method {
				n++
			}
		}
	}
	return n
}
