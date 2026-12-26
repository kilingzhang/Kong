//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"kong/internal/kongproto"
)

// The searches of a computer without rg and fd. Like those they leave out what
// Git ignores: the builds of a project can be a thousand times its sources.

const (
	// maxSearchedFile is the largest file whose contents are searched.
	maxSearchedFile = 2 << 20
	// maxSearchedLine is how much of a matching line is shown, in bytes. A
	// minified file or a data file is one line.
	maxSearchedLine = 500
	// searchBatch is how many files are read before the matches are counted.
	searchBatch = 256
)

func searchContentWithoutRg(ctx context.Context, req hostSearchRequest) ([]kongproto.WorkspaceSearchMatch, bool, string, error) {
	pattern := req.query
	if !req.useRegex {
		pattern = regexp.QuoteMeta(req.query)
	}
	if req.ignoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, false, "go", err
	}
	wanted, err := searchGlob(req.glob)
	if err != nil {
		return nil, false, "go", err
	}

	var matches []kongproto.WorkspaceSearchMatch
	batch := make([]string, 0, searchBatch)
	search := func() bool {
		for _, found := range searchFiles(ctx, req, re, batch) {
			matches = append(matches, found...)
		}
		batch = batch[:0]
		return len(matches) < req.maxResults
	}
	eachProjectFile(ctx, req.baseDir, func(rel string) bool {
		if !wanted(rel) {
			return true
		}
		batch = append(batch, rel)
		return len(batch) < searchBatch || search()
	})
	if len(batch) > 0 && len(matches) < req.maxResults {
		search()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, "go", err
	}
	truncated := len(matches) >= req.maxResults
	return matches[:min(len(matches), req.maxResults)], truncated, "go", nil
}

// searchFiles searches some files at the same time and returns the matches of
// each, in the order of the files.
func searchFiles(ctx context.Context, req hostSearchRequest, re *regexp.Regexp, files []string) [][]kongproto.WorkspaceSearchMatch {
	found := make([][]kongproto.WorkspaceSearchMatch, len(files))
	next := make(chan int)
	var readers sync.WaitGroup
	for range min(max(runtime.NumCPU()/2, 2), 8, len(files)) {
		readers.Go(func() {
			for i := range next {
				found[i] = searchFile(req, re, files[i])
			}
		})
	}
	for i := range files {
		if ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	readers.Wait()
	return found
}

func searchFile(req hostSearchRequest, re *regexp.Regexp, rel string) []kongproto.WorkspaceSearchMatch {
	raw, err := readSearchedFile(filepath.Join(req.baseDir, filepath.FromSlash(rel)))
	if err != nil {
		return nil
	}
	var matches []kongproto.WorkspaceSearchMatch
	number := 0
	for line := range strings.Lines(string(raw)) {
		number++
		line = strings.TrimRight(line, "\r\n")
		loc := re.FindStringIndex(line)
		if loc == nil {
			continue
		}
		matches = append(matches, kongproto.WorkspaceSearchMatch{
			RootAlias: req.rootAlias, Path: rel, Line: number, Column: loc[0] + 1, Text: searchedLine(line, loc[0]),
		})
		if len(matches) >= req.maxResults {
			break
		}
	}
	return matches
}

// readSearchedFile reads a text. A link is not followed: it may lead out of the
// folder that is shared.
func readSearchedFile(name string) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSearchedFile {
		return nil, errors.New("not a file to search")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, 8<<10)
	n, err := io.ReadFull(f, head)
	if bytes.IndexByte(head[:n], 0) >= 0 {
		return nil, errors.New("binary file")
	}
	if err != nil {
		return head[:n], nil
	}
	rest, err := io.ReadAll(io.LimitReader(f, maxSearchedFile))
	return append(head, rest...), err
}

// searchedLine is what is shown of a matching line: all of it, or the part
// around the match at the given byte.
func searchedLine(line string, match int) string {
	line = strings.TrimRight(line, "\r\n")
	if len(line) <= maxSearchedLine {
		return line
	}
	from := max(min(match-maxSearchedLine/4, len(line)-maxSearchedLine), 0)
	to := from + maxSearchedLine
	for from > 0 && !utf8.RuneStart(line[from]) {
		from--
	}
	for to < len(line) && !utf8.RuneStart(line[to]) {
		to++
	}
	shown := line[from:to]
	if from > 0 {
		shown = "…" + shown
	}
	if to < len(line) {
		shown += "…"
	}
	return shown
}

func searchFilesWithoutFd(ctx context.Context, baseDir, rootAlias, query, glob string, maxResults int) ([]kongproto.WorkspaceSearchMatch, bool, string, error) {
	wanted, err := searchGlob(glob)
	if err != nil {
		return nil, false, "go", err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	var matches []kongproto.WorkspaceSearchMatch
	eachProjectFile(ctx, baseDir, func(rel string) bool {
		if !wanted(rel) || !strings.Contains(strings.ToLower(rel), query) {
			return true
		}
		// Git still lists a file that was deleted and not committed.
		if info, err := os.Lstat(filepath.Join(baseDir, filepath.FromSlash(rel))); err != nil || info.IsDir() {
			return true
		}
		matches = append(matches, kongproto.WorkspaceSearchMatch{RootAlias: rootAlias, Path: rel})
		return len(matches) < maxResults
	})
	if err := ctx.Err(); err != nil {
		return nil, false, "go", err
	}
	return matches, len(matches) >= maxResults, "go", nil
}

// eachProjectFile visits the files below dir until visit returns false: in a
// repository those that Git does not ignore, elsewhere all of them.
func eachProjectFile(ctx context.Context, dir string, visit func(rel string) bool) {
	listed, _, err := runGitWithTimeout(ctx, gitReadTimeout, dir, "", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	// Nothing is listed below a folder that is ignored itself. Whoever
	// searches there wants what is in it.
	if err != nil || listed == "" {
		walkFiles(ctx, dir, "", visit)
		return
	}
	names := strings.Split(strings.TrimSuffix(listed, "\x00"), "\x00")
	slices.Sort(names)
	for _, rel := range slices.Compact(names) {
		if ctx.Err() != nil {
			return
		}
		// Another repository inside this one is listed as a folder.
		inner := strings.TrimSuffix(rel, "/")
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(inner))); err == nil && info.IsDir() {
			if !walkFiles(ctx, dir, inner, visit) {
				return
			}
			continue
		}
		if !visit(rel) {
			return
		}
	}
}

// walkFiles visits all files of a folder below dir, and reports whether visit
// wants more.
func walkFiles(ctx context.Context, dir, below string, visit func(rel string) bool) bool {
	more := true
	_ = filepath.WalkDir(filepath.Join(dir, filepath.FromSlash(below)), func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		if more = visit(filepath.ToSlash(rel)); !more {
			return fs.SkipAll
		}
		return nil
	})
	return more
}

// searchGlob reads a glob the way rg does: without a slash it is about the
// name of a file in any folder, "**" stands for any folders, "{a,b}" for either,
// and "!" in front leaves out what matches.
func searchGlob(glob string) (func(rel string) bool, error) {
	glob = strings.TrimSpace(glob)
	if glob == "" {
		return func(string) bool { return true }, nil
	}
	glob, leaveOut := strings.CutPrefix(glob, "!")
	byName := !strings.Contains(glob, "/")
	glob = strings.TrimPrefix(glob, "/")
	var re strings.Builder
	re.WriteString("^")
	if runtime.GOOS == "windows" {
		re.WriteString("(?i)")
	}
	braces := 0
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; {
		case strings.HasPrefix(glob[i:], "**/"):
			re.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(glob[i:], "**"):
			re.WriteString(".*")
			i++
		case c == '*':
			re.WriteString("[^/]*")
		case c == '?':
			re.WriteString("[^/]")
		case c == '{':
			re.WriteString("(?:")
			braces++
		case c == '}' && braces > 0:
			re.WriteString(")")
			braces--
		case c == ',' && braces > 0:
			re.WriteString("|")
		case c == '[' && strings.IndexByte(glob[i:], ']') > 1:
			end := i + strings.IndexByte(glob[i:], ']')
			set := strings.ReplaceAll(glob[i+1:end], `\`, `\\`)
			if rest, not := strings.CutPrefix(set, "!"); not {
				set = "^" + rest
			}
			re.WriteString("[" + set + "]")
			i = end
		case c < utf8.RuneSelf:
			re.WriteString(regexp.QuoteMeta(string(c)))
		default:
			re.WriteByte(c)
		}
	}
	re.WriteString("$")
	compiled, err := regexp.Compile(re.String())
	if err != nil {
		return nil, err
	}
	return func(rel string) bool {
		if byName {
			rel = path.Base(rel)
		}
		return compiled.MatchString(rel) != leaveOut
	}, nil
}
