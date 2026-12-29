//go:build !ios && !android

// Package ledger notes which chat changed which file, and finds the commits and
// the pull or merge requests that came of it, for the tasks the chats work on
// (docs/specs/tasks.md 3.4). It runs on the computer that has the files.
package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/gitfacts"
	"kong/internal/codehost"
	"kong/internal/kongdb"
)

const (
	// keepChanges is how long a change waits for its commit, and is known after.
	keepChanges = 90 * 24 * time.Hour
	// lookEvery is how often the repositories are looked at outside turns.
	lookEvery = time.Minute
	// recheckEvery is how often what is not committed is compared again: a
	// change taken back by hand leaves no trace in Git's logs.
	recheckEvery = 10 * time.Minute

	// notRead stands for the content of a file that changed again before Kong
	// looked.
	notRead = "?"

	stateNS  = "issue_code"
	stateKey = "state"
)

// Options are what the ledger needs of Kong.
type Options struct {
	DB     *kongdb.DB
	Device func() string
	Now    func() time.Time
	// Top finds the top of the working folder a folder is in, or "".
	Top func(dir string) string
	// Folders are the user's projects here. A commit in one of them can name a
	// task without any chat's work in it.
	Folders func() []string
	// Title is what a chat is called.
	Title func(Chat) string
	// Named finds the tasks that the message of a commit names. asked is false
	// when the message holds no name.
	Named func(ctx context.Context, message string) (refs []agentproto.IssueRef, asked bool)
	// Requests lists the requests of a branch, the newest first.
	Requests func(ctx context.Context, repo codehost.Repo, branch string) ([]agentproto.ResourceLink, error)
	// Pushed hears of a branch that was pushed from here.
	Pushed func(branch string)
	// Tell sends a task what was found.
	Tell func(ref agentproto.IssueRef, records ...agentproto.IssueRecord)
	// Report hears of what went wrong.
	Report func(step string, err error)
}

// Chat is a chat on any of the user's computers.
type Chat struct{ Device, ID string }

func (c Chat) via() string { return c.Device + "/" + c.ID }

// Ledger is the change ledger of this computer.
type Ledger struct {
	o Options

	// mu is held while files and rows are compared, one repository at a time.
	mu    sync.Mutex
	state state
	// asking is held while code hosts are asked.
	asking sync.Mutex
	checked,
	cleaned time.Time
}

// state is what the ledger remembers beside its rows. It is stored.
type state struct {
	// Looked is until when the logs of a repository were read.
	Looked map[string]int64 `json:"looked,omitempty"`
	// Pushed are the branches whose request is not known yet.
	Pushed []pushed `json:"pushed,omitempty"`
	// Open is what the tasks were last told is not committed.
	Open []open `json:"open,omitempty"`
}

// open are the files of a working folder that a task's chats changed and nobody
// committed.
type open struct {
	Folder string              `json:"folder"`
	Issue  agentproto.IssueRef `json:"issue"`
	Files  []string            `json:"files"`
}

// New reads what the ledger remembers.
func New(o Options) *Ledger {
	l := &Ledger{o: o}
	if raw, _, ok, err := o.DB.GetEngineSessionState(stateNS, stateKey); err != nil {
		l.report("load", err)
	} else if ok {
		l.report("load", json.Unmarshal([]byte(raw), &l.state))
	}
	if l.state.Looked == nil {
		l.state.Looked = map[string]int64{}
	}
	return l
}

func (l *Ledger) report(step string, err error) {
	if err != nil && !errors.Is(err, context.Canceled) {
		l.o.Report(step, err)
	}
}

func (l *Ledger) saveLocked() {
	raw, err := json.Marshal(l.state)
	if err == nil {
		err = l.o.DB.PutEngineSessionState(stateNS, stateKey, string(raw), l.o.Now().UnixMilli())
	}
	l.report("save", err)
}

func (l *Ledger) nowMs() int64 { return l.o.Now().UnixMilli() }

// edit is a file a turn changed, and when it did so for the first time.
type edit struct {
	agentproto.FileEdit
	first int64
}

// Work is what a chat did in a turn.
type Work struct {
	Chat   Chat
	TurnID string
	// Issue is the task the chat works on, if any.
	Issue agentproto.IssueRef
	// Edits are the files its agent changed with its own tools, by full path.
	Edits []agentproto.FileEdit
	// Folder is the working folder that only this chat uses, and Changed what
	// is not the same in it as when the turn began at StartedMs.
	Folder    string
	Changed   []string
	StartedMs int64
}

// Record notes what a turn changed, and looks for commits of it. noted says that
// it changed files of a repository.
func (l *Ledger) Record(ctx context.Context, w Work) (noted bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var rows []kongdb.IssueChangeRow
	var folders, stores []string
	add := func(top string, edits []edit) error {
		if len(edits) == 0 {
			return nil
		}
		repo, err := gitfacts.Open(ctx, top)
		if err != nil {
			return err
		}
		var paths []string
		for _, e := range edits {
			paths = append(paths, e.Path)
		}
		now, err := gitfacts.Now(ctx, repo.Root, paths)
		if err != nil {
			return err
		}
		for _, f := range now {
			e := edits[slices.IndexFunc(edits, func(e edit) bool { return e.Path == f.Path })]
			row := kongdb.IssueChangeRow{
				Repo: repo.Store, Folder: repo.Root, Path: f.Path, Blob: f.Blob, SessionDevice: w.Chat.Device, SessionID: w.Chat.ID, TurnID: w.TurnID,
				AtMs: e.AtMs, IssueDevice: w.Issue.Device, IssueID: w.Issue.ID,
			}
			rows = append(rows, row)
			if e.first != 0 && e.first < e.AtMs { // it may have been committed in between
				row.Blob, row.AtMs = notRead, e.first
				rows = append(rows, row)
			}
		}
		folders = append(folders, repo.Root)
		if !slices.Contains(stores, repo.Store) {
			stores = append(stores, repo.Store)
		}
		return nil
	}
	edited, tops := l.byFolder(w.Edits)
	if w.Folder != "" {
		own, err := l.ownWork(ctx, w)
		if err != nil {
			return false, err
		}
		if edited[w.Folder] == nil {
			tops = append(tops, w.Folder)
		}
		for _, e := range own {
			if !slices.ContainsFunc(edited[w.Folder], func(o edit) bool { return o.Path == e.Path }) {
				edited[w.Folder] = append(edited[w.Folder], e)
			}
		}
	}
	for _, top := range tops {
		if err := add(top, edited[top]); err != nil {
			return false, err
		}
	}
	if len(rows) == 0 {
		return false, nil
	}
	if err := l.o.DB.AddIssueChanges(rows); err != nil {
		return false, err
	}
	for _, store := range stores {
		// A look during the turn did not know of these changes yet.
		if first := l.firstOf(rows, store); l.state.Looked[store] == 0 || first < l.state.Looked[store] {
			l.state.Looked[store] = first
		}
		if err := l.lookLocked(ctx, store); err != nil {
			return true, err
		}
	}
	return true, l.tellOpenLocked(ctx, folders)
}

// Committed looks for commits after a turn in folder that changed no files. Such
// a turn may have committed what a task still shows as not committed.
func (l *Ledger) Committed(ctx context.Context, folder string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if folder == "" || len(l.state.Open) == 0 {
		return nil
	}
	store, ok := gitfacts.StoreOf(folder)
	if !ok { // not the top of a repository
		repo, err := gitfacts.Open(ctx, folder)
		if err != nil {
			return nil
		}
		store = repo.Store
	}
	if !slices.ContainsFunc(l.state.Open, func(o open) bool {
		waits, ok := gitfacts.StoreOf(o.Folder)
		return ok && waits == store
	}) {
		return nil
	}
	return l.lookLocked(ctx, store)
}

func (l *Ledger) firstOf(rows []kongdb.IssueChangeRow, store string) int64 {
	first := l.nowMs()
	for _, r := range rows {
		if r.Repo == store && r.AtMs > 0 {
			first = min(first, r.AtMs)
		}
	}
	return first
}

// byFolder sorts edits by the working folder they are in, one for each file, and
// makes their paths begin there. What is in no repository is left out.
func (l *Ledger) byFolder(edits []agentproto.FileEdit) (map[string][]edit, []string) {
	out, tops := map[string][]edit{}, []string{}
	of := map[string]string{}
	for _, e := range edits {
		dir := realDir(filepath.Dir(e.Path))
		top, known := of[dir]
		if !known {
			top = l.o.Top(dir)
			of[dir] = top
		}
		rel, err := filepath.Rel(top, filepath.Join(dir, filepath.Base(e.Path)))
		if top == "" || err != nil || !filepath.IsLocal(rel) {
			continue
		}
		e.Path = filepath.ToSlash(rel)
		if out[top] == nil {
			tops = append(tops, top)
		}
		if at := slices.IndexFunc(out[top], func(o edit) bool { return o.Path == e.Path }); at >= 0 {
			o := &out[top][at]
			o.AtMs, o.first = max(o.AtMs, e.AtMs), min(o.first, e.AtMs)
			continue
		}
		out[top] = append(out[top], edit{FileEdit: e, first: e.AtMs})
	}
	return out, tops
}

// realDir is a folder without the links on the way to it. It can be deleted.
func realDir(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	up := filepath.Dir(dir)
	if up == dir {
		return dir
	}
	return filepath.Join(realDir(up), filepath.Base(dir))
}

// ownWork tells what a chat did in its own working folder from what only came
// in with a pull or another branch: it is not committed yet, or in a commit made
// there since.
func (l *Ledger) ownWork(ctx context.Context, w Work) ([]edit, error) {
	if len(w.Changed) == 0 {
		return nil, nil
	}
	open, err := gitfacts.Uncommitted(ctx, w.Folder, w.Changed)
	if err != nil {
		return nil, err
	}
	if store, ok := gitfacts.StoreOf(w.Folder); ok && len(open) < len(w.Changed) {
		moves, err := gitfacts.Moves(store, w.StartedMs)
		if err != nil {
			return nil, err
		}
		made := madeIn(store, moves)
		commits, err := gitfacts.Commits(ctx, store, moves)
		if err != nil {
			return nil, err
		}
		for _, c := range commits {
			if m, ok := made[c.ID]; ok && samePath(m.folder, w.Folder) {
				for _, f := range c.Files {
					open[f.Path] = true
				}
			}
		}
	}
	var out []edit
	for _, p := range w.Changed {
		if open[p] {
			out = append(out, edit{FileEdit: agentproto.FileEdit{Path: p, AtMs: w.StartedMs}})
		}
	}
	return out, nil
}

func samePath(a, b string) bool {
	if real, err := filepath.EvalSymlinks(b); err == nil {
		b = real
	}
	return a == b || strings.EqualFold(a, b) && filepath.VolumeName(a) != ""
}

// Of returns what is noted of a chat.
func (l *Ledger) Of(c Chat) ([]kongdb.IssueChangeRow, error) {
	return l.o.DB.IssueChanges(kongdb.IssueChangeQuery{SessionDevice: c.Device, SessionID: c.ID})
}

// Run looks at the repositories until ctx ends.
func (l *Ledger) Run(ctx context.Context) {
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	for {
		l.Look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Look finds what happened in the repositories since the last look, and asks
// for the requests of branches that were pushed.
func (l *Ledger) Look(ctx context.Context) {
	l.look(ctx)
	l.Ask(ctx, false)
}

func (l *Ledger) look(ctx context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := l.o.Now(); now.Sub(l.cleaned) > 24*time.Hour {
		l.cleaned = now
		l.report("clean_up", l.o.DB.ForgetIssueChanges(now.Add(-keepChanges).UnixMilli()))
	}
	repos, err := l.o.DB.IssueChangeRepos()
	if err != nil {
		l.report("look", err)
		return
	}
	for _, folder := range l.o.Folders() {
		if store, ok := gitfacts.StoreOf(folder); ok {
			repos = append(repos, store)
		}
	}
	slices.Sort(repos)
	for _, store := range slices.Compact(repos) {
		if ctx.Err() != nil {
			return
		}
		l.report("look", l.lookLocked(ctx, store))
	}
	if now := l.o.Now(); now.Sub(l.checked) >= recheckEvery {
		l.checked = now
		var folders []string
		for _, o := range l.state.Open {
			folders = append(folders, o.Folder)
		}
		l.report("recheck", l.tellOpenLocked(ctx, folders))
	}
}

// tellOpenLocked tells the tasks of these working folders what is not committed
// in them, where that changed.
func (l *Ledger) tellOpenLocked(ctx context.Context, folders []string) error {
	slices.Sort(folders)
	changed := false
	for _, folder := range slices.Compact(folders) {
		now, err := l.openIn(ctx, folder)
		if err != nil {
			return err
		}
		was := l.state.Open
		l.state.Open = slices.DeleteFunc(slices.Clone(was), func(o open) bool { return o.Folder == folder })
		for _, o := range now {
			l.state.Open = append(l.state.Open, o.open)
			if !slices.ContainsFunc(was, func(w open) bool { return w.Folder == folder && w.Issue.Is(o.Issue) && slices.Equal(w.Files, o.Files) }) {
				l.o.Tell(o.Issue, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: l.openLink(o)})
				changed = true
			}
		}
		for _, w := range was {
			if w.Folder == folder && !slices.ContainsFunc(now, func(o openWork) bool { return o.Issue.Is(w.Issue) }) {
				l.o.Tell(w.Issue, unlink(agentproto.Resource{Kind: agentproto.ResourceWorktree, Device: l.o.Device(), ID: folder}))
				changed = true
			}
		}
	}
	if changed {
		l.saveLocked()
	}
	return nil
}

type openWork struct {
	open
	chats []Chat
}

// openIn lists what the chats of each task changed in a working folder and
// nobody committed.
func (l *Ledger) openIn(ctx context.Context, folder string) ([]openWork, error) {
	rows, err := l.o.DB.IssueChanges(kongdb.IssueChangeQuery{Folder: folder, Open: true})
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(r kongdb.IssueChangeRow) bool { return r.IssueID == "" })
	if _, ok := gitfacts.StoreOf(folder); !ok || len(rows) == 0 {
		return nil, nil // the working folder is gone, or nobody works on a task in it
	}
	var paths []string
	for _, r := range rows {
		if !slices.Contains(paths, r.Path) {
			paths = append(paths, r.Path)
		}
	}
	differs, err := gitfacts.Uncommitted(ctx, folder, paths)
	if err != nil {
		return nil, err
	}
	var out []openWork
	for _, r := range rows {
		if !differs[r.Path] {
			continue
		}
		at := slices.IndexFunc(out, func(o openWork) bool { return o.Issue.ID == r.IssueID })
		if at < 0 {
			at = len(out)
			out = append(out, openWork{open: open{Folder: folder, Issue: issueOf(r)}})
		}
		if o := &out[at]; !slices.Contains(o.Files, r.Path) {
			o.Files = append(o.Files, r.Path)
		}
		out[at].chats = withChat(out[at].chats, r)
	}
	for i := range out {
		slices.Sort(out[i].Files)
	}
	return out, nil
}

func (l *Ledger) openLink(o openWork) *agentproto.ResourceLink {
	return &agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceWorktree, Device: l.o.Device(), ID: o.Folder},
		Relation: agentproto.RelationProduced, From: agentproto.LinkFromFact, Why: l.changed(o.chats, len(o.Files)), Via: vias(o.chats),
		Files:        some(o.Files),
		ResourceSeen: agentproto.ResourceSeen{Title: filepath.Base(o.Folder), State: agentproto.SeenUncommitted, SeenAtMs: l.nowMs()},
	}
}

func issueOf(r kongdb.IssueChangeRow) agentproto.IssueRef {
	return agentproto.IssueRef{Device: r.IssueDevice, ID: r.IssueID}
}

func withChat(chats []Chat, r kongdb.IssueChangeRow) []Chat {
	c := Chat{Device: r.SessionDevice, ID: r.SessionID}
	if c.ID == "" || slices.Contains(chats, c) {
		return chats
	}
	return append(chats, c)
}

func vias(chats []Chat) []string {
	var out []string
	for _, c := range chats {
		out = append(out, c.via())
	}
	return out
}

func unlink(r agentproto.Resource) agentproto.IssueRecord {
	return agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{Resource: &r}}
}

// some keeps a link's list of files short.
func some(files []string) []string { return files[:min(len(files), agentproto.MaxLinkFiles)] }
