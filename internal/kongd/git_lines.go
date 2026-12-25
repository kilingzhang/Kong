//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"kong/internal/kongrpc"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	gitUntrackedInspectCap   = 200
	gitUntrackedFileMaxBytes = 256 << 10
	// filesAtOnce is how many files are looked at or read at the same time.
	filesAtOnce = 8
	// linesKept bounds how many counts are remembered.
	linesKept = 16 << 10
	// commandPathBytes is how many bytes of paths one Git command gets:
	// Windows cuts a command line at 32,767 characters.
	commandPathBytes = 16 << 10
	// namedPathBytes is the point from which one command that goes through
	// all files is quicker than several that name theirs.
	namedPathBytes = 4 * commandPathBytes
)

// gitLines remembers how many lines the changed files of a project have or
// gained and lost, so that a look at the project counts only those that
// changed since the last one. Counting all of them is by far the slowest part
// of a look: Git reads and hashes every changed asset that Git LFS keeps.
var gitLines lineCounts

type lineCounts struct {
	mu    sync.Mutex
	known map[countedFile]countedLines
}

type countedFile struct {
	path  string
	since string // the commit the lines are compared with, empty for HEAD
}

type countedLines struct {
	record  string // what Git says about the file
	size    int64  // negative for a file that is gone
	changed time.Time
	lines   numstatEntry
}

type numstatEntry struct {
	additions int
	deletions int
	binary    bool
}

func (e numstatEntry) putInto(f *kongrpc.FSGitFileChange) {
	f.Additions, f.Deletions, f.Binary = e.additions, e.deletions, e.binary
}

// lookAt returns what tells whether a file is still the one that was counted.
func lookAt(path, record string) countedLines {
	now := countedLines{record: record, size: -1}
	if info, err := os.Lstat(path); err == nil {
		now.size, now.changed = info.Size(), info.ModTime()
	}
	return now
}

func (c *lineCounts) get(file countedFile, now countedLines) (numstatEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	then, ok := c.known[file]
	if !ok || then.record != now.record || then.size != now.size || !then.changed.Equal(now.changed) {
		return numstatEntry{}, false
	}
	return then.lines, true
}

func (c *lineCounts) put(file countedFile, counted countedLines) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known == nil || len(c.known) >= linesKept {
		c.known = make(map[countedFile]countedLines)
	}
	c.known[file] = counted
}

// countNew fills in how many lines the first new files of a list have.
func (c *lineCounts) countNew(top string, files []gitFileState) {
	var fresh []*gitFileState
	for i := range files {
		if files[i].Status == "U" && len(fresh) < gitUntrackedInspectCap {
			fresh = append(fresh, &files[i])
		}
	}
	inParallel(len(fresh), filesAtOnce, func(i int) {
		f := fresh[i]
		file := countedFile{path: filepath.Join(top, filepath.FromSlash(f.Path))}
		now := lookAt(file.path, f.record)
		lines, ok := c.get(file, now)
		if !ok {
			lines.additions, lines.binary = countUntrackedFileLines(file.path)
			now.lines = lines
			c.put(file, now)
		}
		lines.putInto(&f.FSGitFileChange)
	})
}

// countChanged fills in how many lines the changed files of a list gained and
// lost since a commit. Since is empty when that commit is HEAD.
func (c *lineCounts) countChanged(ctx context.Context, top, commit, since string, files []gitFileState) error {
	type toCount struct {
		state *gitFileState
		file  countedFile
		now   countedLines
	}
	looks := make([]*toCount, len(files))
	inParallel(len(files), filesAtOnce, func(i int) {
		f := &files[i]
		if f.Status == "U" {
			return
		}
		file := countedFile{path: filepath.Join(top, filepath.FromSlash(f.Path)), since: since}
		now := lookAt(file.path, f.record)
		if lines, ok := c.get(file, now); ok {
			lines.putInto(&f.FSGitFileChange)
			return
		}
		looks[i] = &toCount{f, file, now}
	})
	var paths []string
	for _, look := range looks {
		if look != nil {
			paths = append(paths, look.state.Path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	assets, err := lfsFiles(ctx, top, paths)
	if err != nil {
		return err
	}
	var named []string
	for _, look := range looks {
		if look == nil || assets[look.state.Path] {
			continue
		}
		if look.state.OldPath != "" {
			named = append(named, look.state.OldPath)
		}
		named = append(named, look.state.Path)
	}
	counted, err := countGitLines(ctx, top, commit, named)
	if err != nil {
		return err
	}
	for _, look := range looks {
		if look == nil {
			continue
		}
		look.now.lines = counted[look.state.Path]
		if assets[look.state.Path] {
			look.now.lines = numstatEntry{binary: true}
		}
		c.put(look.file, look.now)
		look.now.lines.putInto(&look.state.FSGitFileChange)
	}
	return nil
}

// countGitLines asks Git how many lines files gained and lost since a commit.
func countGitLines(ctx context.Context, top, commit string, files []string) (map[string]numstatEntry, error) {
	var parts [][]string
	size, all := 0, 0
	for _, file := range files {
		if size += len(file) + 1; len(parts) == 0 || size > commandPathBytes {
			parts, size = append(parts, nil), len(file)+1
		}
		parts[len(parts)-1] = append(parts[len(parts)-1], file)
		all += len(file) + 1
	}
	if all > namedPathBytes {
		parts = [][]string{nil}
	}
	var mu sync.Mutex
	var failed error
	lines := make(map[string]numstatEntry, len(files))
	inParallel(len(parts), filesAtOnce, func(i int) {
		args := []string{"--literal-pathspecs", "diff", "--numstat", "--no-ext-diff", "-z", commit, "--"}
		raw, err := readGitRecords(ctx, top, append(args, parts[i]...)...)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			failed = err
			return
		}
		for path, entry := range parseGitNumstatZ(raw) {
			lines[path] = entry
		}
	})
	return lines, failed
}

// lfsFiles tells which files Git LFS keeps. In the repository they are short
// notes that point to an asset: Git would read and hash the whole asset to say
// that two lines of its note changed.
func lfsFiles(ctx context.Context, top string, files []string) (map[string]bool, error) {
	out, _, err := runGitWithTimeout(ctx, gitReadTimeout, top, strings.Join(files, "\x00")+"\x00", "check-attr", "-z", "--stdin", "filter")
	if err != nil {
		return nil, err
	}
	assets := make(map[string]bool)
	for said := strings.Split(out, "\x00"); len(said) >= 3; said = said[3:] {
		if said[2] == "lfs" {
			assets[said[0]] = true
		}
	}
	return assets, nil
}

func parseGitNumstatZ(raw []byte) map[string]numstatEntry {
	out := make(map[string]numstatEntry)
	tokens := bytes.Split(raw, []byte{0})
	for i := 0; i < len(tokens); i++ {
		tok := string(tokens[i])
		if tok == "" {
			continue
		}
		parts := strings.SplitN(tok, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		var entry numstatEntry
		if parts[0] == "-" || parts[1] == "-" {
			entry.binary = true
		} else {
			entry.additions, _ = strconv.Atoi(parts[0])
			entry.deletions, _ = strconv.Atoi(parts[1])
		}
		path := filepath.ToSlash(parts[2])
		if path == "" && i+2 < len(tokens) {
			// -z rename format: "<add>\t<del>\t\0<oldPath>\0<newPath>\0"
			i += 2
			path = filepath.ToSlash(string(tokens[i]))
		}
		if path != "" {
			out[path] = entry
		}
	}
	return out
}

func countUntrackedFileLines(absPath string) (lines int, binary bool) {
	if info, err := os.Stat(absPath); err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	f, err := os.Open(absPath)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	buf := make([]byte, gitUntrackedFileMaxBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return 0, false
	}
	data := buf[:n]
	if len(data) == 0 {
		return 0, false
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return 0, true
	}
	c := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		c++
	}
	return c, false
}
