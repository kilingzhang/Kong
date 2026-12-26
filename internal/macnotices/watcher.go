//go:build !ios && !android

package macnotices

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"kong/internal/agentproto"
	"kong/internal/childproc"
)

const (
	pollEvery = 30 * time.Second
	// perApp is how many notifications of an app one look hands on.
	perApp = 10
	// maxRows ends a flood; what is past it is dropped.
	maxRows  = 300
	maxApps  = 60
	maxChats = 40
)

// Watcher looks for new notifications while it is wanted.
type Watcher struct {
	Dir     string // where the private copy goes
	OnBatch func(Batch)
	// OnChange is called when Status or Apps changed.
	OnChange func()
	// Paths are the databases to look for; nil means the system's.
	Paths []string

	pollMu sync.Mutex // one look at a time
	mu     sync.Mutex
	on     bool
	wake   chan struct{}
	status string
	apps   []agentproto.NoticeApp
	last   int64 // the newest notification seen, -1 before the first look
	stamp  string
}

// SetApps gives the watcher the apps it knew before a restart.
func (w *Watcher) SetApps(apps []agentproto.NoticeApp) {
	w.mu.Lock()
	w.apps = slices.Clone(apps)
	w.mu.Unlock()
}

// State is how the watching goes and the apps notifications came from, the
// busiest first.
func (w *Watcher) State() (status string, apps []agentproto.NoticeApp) {
	w.mu.Lock()
	defer w.mu.Unlock()
	apps = make([]agentproto.NoticeApp, len(w.apps))
	for i, a := range w.apps {
		a.Chats = slices.Clone(a.Chats)
		slices.SortStableFunc(a.Chats, func(x, y agentproto.NoticeChat) int { return y.Count - x.Count })
		apps[i] = a
	}
	slices.SortStableFunc(apps, func(x, y agentproto.NoticeApp) int {
		return cmp.Or(y.Count-x.Count, cmp.Compare(y.LastMs, x.LastMs))
	})
	return cmp.Or(w.status, agentproto.NoticesOff), apps
}

// Set turns the watching on or off. What comes in while it is off is not news
// later.
func (w *Watcher) Set(on bool) {
	w.mu.Lock()
	w.on = on
	if w.wake != nil {
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
	w.mu.Unlock()
}

// Run looks until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	w.mu.Lock()
	w.wake = make(chan struct{}, 1)
	wake := w.wake
	w.mu.Unlock()
	for {
		w.Poll()
		w.mu.Lock()
		on := w.on
		w.mu.Unlock()
		var next <-chan time.Time // off, it sleeps until it is turned on
		if on {
			next = time.After(pollEvery)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-next:
		}
	}
}

// Poll looks once.
func (w *Watcher) Poll() {
	w.pollMu.Lock()
	defer w.pollMu.Unlock()
	w.mu.Lock()
	on := w.on
	if !on {
		w.last, w.stamp = -1, ""
	}
	w.mu.Unlock()
	if !on {
		w.setStatus(agentproto.NoticesOff)
		return
	}
	paths := w.Paths
	if paths == nil {
		paths = databases()
	}
	for _, path := range paths {
		_, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = w.look(path)
		}
		switch {
		case err == nil:
			w.setStatus(agentproto.NoticesOK)
		case errors.Is(err, fs.ErrPermission):
			w.setStatus(agentproto.NoticesNeedAccess)
		default:
			w.setStatus(agentproto.NoticesFailed)
		}
		return
	}
	w.setStatus(agentproto.NoticesUnsupported)
}

func (w *Watcher) setStatus(status string) {
	w.mu.Lock()
	changed := w.status != status
	w.status = status
	w.mu.Unlock()
	if changed && w.OnChange != nil {
		w.OnChange()
	}
}

// databases are where Notification Center keeps its database: since macOS 15,
// and before.
func databases() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	home, _ := os.UserHomeDir()
	out := []string{filepath.Join(home, "Library", "Group Containers", "group.com.apple.usernoted", "db2", "db")}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if dir, err := childproc.Command(ctx, "/usr/bin/getconf", "DARWIN_USER_DIR").Output(); err == nil && len(dir) > 1 {
		out = append(out, filepath.Join(strings.TrimSpace(string(dir)), "com.apple.notificationcenter", "db2", "db"))
	}
	return out
}

// look reads what is new in a database.
func (w *Watcher) look(path string) error {
	stamp, err := fileStamp(path)
	if err != nil {
		return err
	}
	w.mu.Lock()
	last, same := w.last, stamp == w.stamp
	w.mu.Unlock()
	if same {
		return nil
	}
	private, err := w.copy(path)
	if err != nil {
		return err
	}
	defer os.Remove(private)
	list, newest, known, err := read(private, last)
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.last, w.stamp = newest, stamp
	changed := len(list) > 0
	for _, id := range known {
		if id = strings.ToLower(strings.TrimSpace(id)); id != "" && !systemApps.MatchString(id) && w.appLocked(id) == nil {
			w.apps, changed = append(w.apps, agentproto.NoticeApp{ID: id, Name: AppName(id)}), true
		}
	}
	now := time.Now().UnixMilli()
	for _, n := range list {
		w.countLocked(n, now)
	}
	w.mu.Unlock()
	if changed && w.OnChange != nil {
		w.OnChange()
	}
	for _, b := range batches(list, perApp) {
		w.OnBatch(b)
	}
	return nil
}

func (w *Watcher) appLocked(id string) *agentproto.NoticeApp {
	if i := slices.IndexFunc(w.apps, func(a agentproto.NoticeApp) bool { return a.ID == id }); i >= 0 {
		return &w.apps[i]
	}
	return nil
}

func (w *Watcher) countLocked(n Notice, now int64) {
	app := w.appLocked(n.BundleID)
	if app == nil {
		if len(w.apps) >= maxApps {
			slices.SortStableFunc(w.apps, func(x, y agentproto.NoticeApp) int { return cmp.Compare(y.LastMs, x.LastMs) })
			w.apps = w.apps[:maxApps-1]
		}
		w.apps = append(w.apps, agentproto.NoticeApp{ID: n.BundleID, Name: n.App})
		app = &w.apps[len(w.apps)-1]
	}
	app.Count, app.LastMs = app.Count+1, now
	if n.Title == "" {
		return
	}
	i := slices.IndexFunc(app.Chats, func(c agentproto.NoticeChat) bool { return strings.EqualFold(c.Name, n.Title) })
	if i >= 0 {
		app.Chats = slices.Clone(app.Chats)
		app.Chats[i].Count++
	} else if len(app.Chats) < maxChats {
		app.Chats = append(slices.Clone(app.Chats), agentproto.NoticeChat{Name: n.Title, Count: 1})
	}
}

// fileStamp changes whenever the database does.
func fileStamp(path string) (string, error) {
	var out strings.Builder
	for _, f := range []string{path, path + "-wal"} {
		st, err := os.Stat(f)
		if errors.Is(err, fs.ErrPermission) {
			return "", err
		}
		if err == nil {
			fmt.Fprintf(&out, "%d:%d|", st.Size(), st.ModTime().UnixNano())
		}
	}
	return out.String(), nil
}

// copy makes the private copy, with what is not in the main file yet.
func (w *Watcher) copy(path string) (string, error) {
	if err := os.MkdirAll(w.Dir, 0o700); err != nil {
		return "", err
	}
	to := filepath.Join(w.Dir, "notifications.db")
	for _, ending := range []string{"", "-wal", "-shm", "-journal"} {
		if err := os.Remove(to + ending); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	if err := copyFile(path, to); err != nil {
		return "", err
	}
	if err := copyFile(path+"-wal", to+"-wal"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return to, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// read lists the notifications after last. The first look, with last -1, only
// takes stock: it names the apps there are.
func read(path string, last int64) (list []Notice, newest int64, apps []string, err error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, 0, nil, err
	}
	defer db.Close()
	var top sql.NullInt64
	if err := db.QueryRow(`SELECT MAX(rec_id) FROM record`).Scan(&top); err != nil {
		return nil, 0, nil, err
	}
	newest = top.Int64
	if last < 0 {
		rows, err := db.Query(`SELECT a.identifier FROM record r JOIN app a ON a.app_id = r.app_id GROUP BY a.app_id ORDER BY COUNT(*) DESC LIMIT ?`, maxApps)
		if err != nil {
			return nil, 0, nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id sql.NullString
			if err := rows.Scan(&id); err != nil {
				return nil, 0, nil, err
			}
			apps = append(apps, id.String)
		}
		return nil, newest, apps, rows.Err()
	}
	rows, err := db.Query(`SELECT r.rec_id, a.identifier, r.data FROM record r JOIN app a ON a.app_id = r.app_id WHERE r.rec_id > ? ORDER BY r.rec_id LIMIT ?`, last, maxRows)
	if err != nil {
		return nil, 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var app sql.NullString
		var data []byte
		if err := rows.Scan(&id, &app, &data); err != nil {
			return nil, 0, nil, err
		}
		if n, ok := decode(id, app.String, data); ok && !systemApps.MatchString(app.String) && !systemApps.MatchString(n.BundleID) {
			list = append(list, n)
		}
	}
	return list, newest, nil, rows.Err()
}
