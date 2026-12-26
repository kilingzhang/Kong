//go:build !ios && !android

package kongd

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// Finding a file or folder by its name.

const (
	defaultFSSearchMaxResults = 200
	maxFSSearchMaxResults     = 500
	// maxFSSearchVisited is how many names one search looks at in the folders.
	maxFSSearchVisited = 200_000
	// maxFSSearchTimeout ends the looking; what was found by then is returned.
	maxFSSearchTimeout = 3 * time.Second
	// fsSearchReaders is how many folders are read at the same time.
	fsSearchReaders = 8
)

var heavySearchSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".build":       true,
	"dist":         true,
	"target":       true,
	".next":        true,
	"vendor":       true,
	"__pycache__":  true,
	".venv":        true,
}

type fsSearchCandidate struct {
	name, rel string // rel with slashes, below the folder searched
	score     int
	depth     int
}

func shouldSkipSearchDir(name string, includeHidden bool, queryLower string) bool {
	lower := strings.ToLower(name)
	if heavySearchSkipDirs[lower] {
		return !strings.Contains(queryLower, lower)
	}
	if !includeHidden && strings.HasPrefix(name, ".") {
		return !strings.Contains(queryLower, lower)
	}
	return false
}

func scoreFSSearchMatch(name, relSlash, queryLower string) (int, bool) {
	nameLower := strings.ToLower(name)
	relLower := strings.ToLower(relSlash)
	switch {
	case nameLower == queryLower:
		return 500, true
	case strings.HasPrefix(nameLower, queryLower):
		return 400, true
	case strings.Contains(nameLower, queryLower):
		return 300, true
	case strings.Contains(relLower, queryLower):
		return 200, true
	case isSubsequenceMatch(nameLower, queryLower):
		return 150, true
	case isSubsequenceMatch(relLower, queryLower):
		return 100, true
	default:
		return 0, false
	}
}

func isSubsequenceMatch(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	nr := []rune(needle)
	ni := 0
	for _, r := range haystack {
		if r == nr[ni] {
			ni++
			if ni == len(nr) {
				return true
			}
		}
	}
	return false
}

func (s *Server) handleFSSearch(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSSearchInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid fs.search payload")
	}
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "query is required")
	}
	rootPath, _, apiErr := resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	st, err := os.Stat(rootPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("directory does not exist: %s", rootPath))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if !st.IsDir() {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, fmt.Sprintf("not a directory: %s", rootPath))
	}

	maxRes := in.MaxResults
	if maxRes <= 0 {
		maxRes = defaultFSSearchMaxResults
	}
	if maxRes > maxFSSearchMaxResults {
		maxRes = maxFSSearchMaxResults
	}

	search := &fileSearch{root: rootPath, query: strings.ToLower(query), hidden: in.IncludeHidden, limit: maxFSSearchVisited}
	found, truncated := search.run(ctx)
	entries := make([]kongrpc.FSSearchEntry, 0, min(len(found), maxRes))
	for _, c := range found {
		if len(entries) == maxRes {
			truncated = true
			break
		}
		// Git still lists a file that was deleted and not committed.
		if entry, ok := search.entry(c); ok {
			entries = append(entries, entry)
		}
	}
	return kongrpc.FSSearchOutput{Root: rootPath, Entries: entries, Truncated: truncated}, nil
}

// fileSearch looks in two ways at the same time. Git knows every file of a
// project at once, however deep it lies. The folders are read as well, those
// near the top first, for all that Git does not list: folders without a
// repository, and what a project ignores.
type fileSearch struct {
	root   string
	query  string // in lower case
	hidden bool
	limit  int

	mu        sync.Mutex
	over      bool // what comes now is too late
	seen      map[string]bool
	found     []fsSearchCandidate
	truncated bool
}

// run returns what was found, the best first, and whether there may be more. A
// folder that does not answer does not hold it up.
func (f *fileSearch) run(ctx context.Context) ([]fsSearchCandidate, bool) {
	ctx, cancel := context.WithTimeout(ctx, maxFSSearchTimeout)
	defer cancel()
	f.seen = make(map[string]bool)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var both sync.WaitGroup
		both.Go(func() { f.askGit(ctx) })
		both.Go(func() { f.readFolders(ctx) })
		both.Wait()
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.over = true
	select {
	case <-done:
	default:
		f.truncated = true
	}
	slices.SortFunc(f.found, func(a, b fsSearchCandidate) int {
		return cmp.Or(
			cmp.Compare(b.score, a.score),
			cmp.Compare(a.depth, b.depth),
			cmp.Compare(len(a.name), len(b.name)),
			cmp.Compare(strings.ToLower(a.rel), strings.ToLower(b.rel)),
			cmp.Compare(a.rel, b.rel),
		)
	})
	return f.found, f.truncated
}

// consider keeps the ones of these names below the root that match.
func (f *fileSearch) consider(rels []string) {
	var matched []fsSearchCandidate
	for _, rel := range rels {
		name := path.Base(rel)
		if score, ok := scoreFSSearchMatch(name, rel, f.query); ok {
			matched = append(matched, fsSearchCandidate{name: name, rel: rel, score: score, depth: strings.Count(rel, "/")})
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.over {
		return
	}
	for _, c := range matched {
		if !f.seen[c.rel] {
			f.seen[c.rel] = true
			f.found = append(f.found, c)
		}
	}
}

func (f *fileSearch) stopped() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.truncated = true
}

// askGit considers the files of a repository and the folders they are in.
func (f *fileSearch) askGit(ctx context.Context) {
	listed, _, err := runGitWithTimeout(ctx, maxFSSearchTimeout, f.root, "", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return // no repository, or too slow: the folders are read anyway
	}
	folders := map[string]bool{".": true} // whether what is in it is searched
	var rels []string
	var searched func(folder string) bool
	searched = func(folder string) bool {
		if known, ok := folders[folder]; ok {
			return known
		}
		ok := searched(path.Dir(folder)) && !shouldSkipSearchDir(path.Base(folder), f.hidden, f.query)
		folders[folder] = ok
		if ok {
			rels = append(rels, folder)
		}
		return ok
	}
	for rel := range strings.SplitSeq(listed, "\x00") {
		// Another repository inside this one is listed as a folder.
		folder, isFolder := strings.CutSuffix(rel, "/")
		switch {
		case rel == "":
		case isFolder:
			searched(folder)
		case searched(path.Dir(rel)) && (f.hidden || !strings.HasPrefix(path.Base(rel), ".")):
			rels = append(rels, rel)
		}
	}
	f.consider(rels)
}

// readFolders considers what is in the folders, level by level.
func (f *fileSearch) readFolders(ctx context.Context) {
	level := []string{""}
	visited := 0
	for len(level) > 0 {
		var mu sync.Mutex
		var next []string
		var readers sync.WaitGroup
		folders := make(chan string)
		for range min(fsSearchReaders, len(level)) {
			readers.Go(func() {
				for folder := range folders {
					inside, names := f.readFolder(folder)
					mu.Lock()
					next = append(next, inside...)
					visited += names
					mu.Unlock()
				}
			})
		}
		for _, folder := range level {
			mu.Lock()
			enough := visited >= f.limit
			mu.Unlock()
			if enough || ctx.Err() != nil {
				f.stopped()
				close(folders)
				readers.Wait()
				return
			}
			select {
			case folders <- folder:
			case <-ctx.Done():
			}
		}
		close(folders)
		readers.Wait()
		slices.Sort(next)
		level = next
	}
}

// readFolder considers what is in one folder, and returns the folders in it
// that are searched too and how many names it holds.
func (f *fileSearch) readFolder(folder string) (inside []string, names int) {
	entries, _ := os.ReadDir(filepath.Join(f.root, filepath.FromSlash(folder)))
	rels := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if shouldSkipSearchDir(name, f.hidden, f.query) {
				continue
			}
			inside = append(inside, path.Join(folder, name))
		} else if !f.hidden && strings.HasPrefix(name, ".") {
			continue
		}
		rels = append(rels, path.Join(folder, name))
	}
	f.consider(rels)
	return inside, len(entries)
}

// entry describes what was found, if it is still there.
func (f *fileSearch) entry(c fsSearchCandidate) (kongrpc.FSSearchEntry, bool) {
	full := filepath.Join(f.root, filepath.FromSlash(c.rel))
	info, err := os.Lstat(full)
	if err != nil {
		return kongrpc.FSSearchEntry{}, false
	}
	entry := kongrpc.FSSearchEntry{
		Name: c.name, RelPath: c.rel, Path: full,
		IsDir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime().UTC().Format(time.RFC3339),
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if target, err := os.Stat(full); err == nil {
			entry.IsDir, entry.Size = target.IsDir(), target.Size()
		}
	}
	return entry, true
}
