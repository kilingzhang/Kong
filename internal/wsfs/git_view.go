//go:build !ios && !android

package wsfs

import (
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"

	"kong/internal/kongproto"
)

// The runner sees two files of the Git folder and none of the rest. Programs
// look for them all the time: to find the top of the project, its branch and
// where it came from.

// gitViewFiles are the files of the Git folder that the runner sees.
var gitViewFiles = []string{"HEAD", "config"}

// gitFolder finds the folder that Git keeps for a checkout. A worktree has a
// file in its place that names it (`gitdir: ...`).
func gitFolder(root string) (string, bool) {
	dotGit := filepath.Join(root, ".git")
	if isDir(dotGit) {
		return dotGit, true
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(string(raw))
	const prefix = "gitdir:"
	if len(line) <= len(prefix) || !strings.EqualFold(line[:len(prefix)], prefix) {
		return "", false
	}
	target := strings.TrimSpace(line[len(prefix):])
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	target = filepath.Clean(target)
	return target, isDir(target)
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// gitViewOnDisk tells where the files the runner sees really are. It returns nil
// for a folder without a repository.
func gitViewOnDisk(root string) map[string]string {
	gitDir, ok := gitFolder(root)
	if !ok {
		return nil
	}
	files := make(map[string]string, len(gitViewFiles))
	for _, name := range gitViewFiles {
		files[name] = filepath.Join(gitDir, name)
	}
	if _, err := os.Stat(files["config"]); err != nil {
		// A worktree shares the config of the repository it belongs to.
		if raw, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
			common := strings.TrimSpace(string(raw))
			if !filepath.IsAbs(common) {
				common = filepath.Join(gitDir, common)
			}
			files["config"] = filepath.Join(common, "config")
		}
	}
	return files
}

func (l *Lease) virtualGitStat(sub string) (kongproto.WSFSStat, error) {
	if sub != "." {
		_, st, err := l.virtualGitRead(sub)
		return st, err
	}
	files := gitViewOnDisk(l.RootPath)
	if files == nil {
		return kongproto.WSFSStat{}, os.ErrNotExist
	}
	// The real folder gets a new date with nearly every Git command. This one
	// has the date of the newest file the runner sees in it.
	st := kongproto.WSFSStat{Name: ".git", Kind: kongproto.WSFSKindDir, Mode: 0555, ReadOnly: true}
	for _, file := range files {
		if info, err := os.Stat(file); err == nil {
			st.ModTimeUnixMs = max(st.ModTimeUnixMs, info.ModTime().UnixMilli())
		}
	}
	return st, nil
}

func (l *Lease) virtualGitReaddir(sub string) ([]kongproto.WSFSDirEntry, error) {
	if _, err := l.virtualGitStat("."); sub != "." || err != nil {
		return nil, os.ErrNotExist
	}
	var out []kongproto.WSFSDirEntry
	for _, name := range gitViewFiles {
		if st, err := l.virtualGitStat(name); err == nil {
			out = append(out, kongproto.WSFSDirEntry{Name: name, Stat: st})
		}
	}
	return out, nil
}

func (l *Lease) virtualGitRead(sub string) ([]byte, kongproto.WSFSStat, error) {
	file := gitViewOnDisk(l.RootPath)[sub]
	info, err := os.Stat(file)
	if err != nil {
		return nil, kongproto.WSFSStat{}, os.ErrNotExist
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, kongproto.WSFSStat{}, os.ErrNotExist
	}
	if sub == "config" {
		raw = sanitizeGitConfig(raw)
	}
	return raw, kongproto.WSFSStat{
		Name:          sub,
		Kind:          kongproto.WSFSKindFile,
		Size:          int64(len(raw)),
		Mode:          0444,
		ModTimeUnixMs: info.ModTime().UnixMilli(),
		ReadOnly:      true,
	}, nil
}

// sanitizeGitConfig takes the names and passwords out of the addresses in a Git
// config.
func sanitizeGitConfig(raw []byte) []byte {
	lines := strings.Split(string(raw), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(trimmed), "url =") || strings.HasPrefix(strings.ToLower(trimmed), "url=") {
			k, v, ok := strings.Cut(line, "=")
			if ok {
				val := strings.TrimSpace(v)
				if u, err := url.Parse(val); err == nil && u.User != nil {
					u.User = nil
					line = k + "= " + u.String()
				}
			}
		}
		out = append(out, line)
	}
	return []byte(strings.Join(out, "\n"))
}

// gitWatch finds the changes of what the runner sees of the Git folder, so that
// it can keep that like the other files of the workspace. The files can be
// outside of the workspace: a worktree has them in the repository it belongs to.
// The watcher is one of its own, because Git makes and removes files next to
// these all the time, and a file that is gone too soon counts as trouble.
type gitWatch struct {
	root    string
	watcher *fsnotify.Watcher
	queue   *eventQueue

	mu sync.Mutex
	// folders are the watched ones, and whole tells that these are all that
	// hold files of the view.
	folders map[string]struct{}
	whole   bool
	// seen is what the runner could see at the last look.
	seen map[string]pathState
}

func newGitWatch(root string) (*gitWatch, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	g := &gitWatch{root: root, watcher: w, queue: newEventQueue(), folders: make(map[string]struct{})}
	go g.queue.fill(w)
	g.look()
	return g, nil
}

// look watches the folders that hold the files now, and returns the paths of the
// workspace that are not what they were at the last look.
func (g *gitWatch) look() (changed []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	files := gitViewOnDisk(g.root)
	hold := make(map[string]struct{}, len(files))
	for _, file := range files {
		hold[filepath.Dir(file)] = struct{}{}
	}
	for dir := range g.folders {
		if _, still := hold[dir]; !still {
			g.unwatchLocked(dir)
		}
	}
	for dir := range hold {
		if _, watched := g.folders[dir]; !watched && g.watcher.Add(dir) == nil {
			g.folders[dir] = struct{}{}
		}
	}
	g.whole = len(hold) > 0 && len(g.folders) == len(hold)
	// Only what is seen after the watch began cannot change unnoticed.
	now := gitViewStates(files)
	for rel, state := range now {
		if g.seen[rel] != state {
			changed = append(changed, rel)
		}
	}
	for rel := range g.seen {
		if _, still := now[rel]; !still {
			changed = append(changed, rel)
		}
	}
	g.seen = now
	return changed
}

// unwatchLocked ends the watch of a folder. The caller holds the lock.
func (g *gitWatch) unwatchLocked(dir string) {
	_ = g.watcher.Remove(dir)
	delete(g.folders, dir)
}

func gitViewStates(files map[string]string) map[string]pathState {
	states := make(map[string]pathState, len(files)+1)
	if files != nil {
		states[".git"] = pathState{mode: fs.ModeDir}
	}
	for name, file := range files {
		if info, err := os.Stat(file); err == nil {
			states[".git/"+name] = pathState{mode: info.Mode(), size: info.Size(), modTime: info.ModTime().UnixNano()}
		}
	}
	return states
}

// reported takes in what the system reported and returns what the runner sees
// otherwise since.
func (g *gitWatch) reported() (changed []string) {
	events, lost, troubled := g.queue.take()
	again := lost || troubled
	g.mu.Lock()
	for _, ev := range events {
		if _, watched := g.folders[ev.Name]; watched && ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
			// Another folder of its name has to be watched anew.
			g.unwatchLocked(ev.Name)
			again = true
		}
		again = again || slices.Contains(gitViewFiles, filepath.Base(ev.Name))
	}
	g.mu.Unlock()
	if !again {
		return nil
	}
	return g.look()
}

// missed returns what changed without a report of the system. The watches are
// then of no use any more and begin anew.
func (g *gitWatch) missed() (changed []string) {
	g.mu.Lock()
	same := maps.Equal(gitViewStates(gitViewOnDisk(g.root)), g.seen)
	if !same {
		for dir := range g.folders {
			g.unwatchLocked(dir)
		}
	}
	g.mu.Unlock()
	if same {
		return nil
	}
	return g.look()
}

// complete tells whether every change of the view is noticed.
func (g *gitWatch) complete() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.whole
}
