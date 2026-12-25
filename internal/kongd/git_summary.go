//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"kong/internal/kongrpc"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Several devices show the same project, and a look at a large one takes its
// computer a while.
var (
	gitSummaries  sharedLooks[kongrpc.FSGitSummaryOutput]
	gitFileStates sharedLooks[kongrpc.FSGitInfoOutput]
)

// GitFileStates returns the state of every changed file of the repository dir
// belongs to, or only that of one file in dir when it names one.
func GitFileStates(ctx context.Context, dir, file string) (kongrpc.FSGitInfoOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, dir)
	if !ok {
		return kongrpc.FSGitInfoOutput{}, ctx.Err()
	}
	var state parsedGitPorcelain
	var err error
	if file != "" {
		state, err = readGitStatus(ctx, dir, "--", file)
	}
	if file == "" || slices.ContainsFunc(state.files, func(f gitFileState) bool { return f.Status == "A" }) {
		// A renamed file looks like a new one unless Git sees its old name too.
		state, err = readGitStatus(ctx, dir)
	}
	out := kongrpc.FSGitInfoOutput{IsRepo: true, Root: root}
	if err != nil {
		return out, ctx.Err()
	}
	out.Branch = state.branch
	if state.detached {
		_, out.Branch, _ = resolveGitBranchFast(dir)
	}
	out.Files = make(map[string]string, len(state.files))
	for _, f := range state.files {
		switch f.Status {
		case "U":
			out.Files[f.Path] = "?"
		case "C":
			out.Files[f.Path] = "U"
		default:
			out.Files[f.Path] = f.Status
		}
	}
	return out, nil
}

// GitSummary returns branch, ahead/behind, per-file status/numstat, and total
// line delta for a repo. What does not depend on each other is asked at the
// same time, and lines are counted only in files that changed since the last
// look.
func GitSummary(ctx context.Context, workspacePath, baseRef string) (kongrpc.FSGitSummaryOutput, error) {
	dir, err := resolveGitWorkspaceDir(workspacePath)
	if err != nil {
		return kongrpc.FSGitSummaryOutput{}, nil
	}
	top, _, held := resolveGitBranchFast(dir)
	if !held {
		// Hardly a repository: Git gets one question before all the others.
		if top, _, held = findGitRepoRoot(ctx, dir); !held {
			return kongrpc.FSGitSummaryOutput{FileScripts: DiscoverWorkspaceFileScripts(dir)}, ctx.Err()
		}
	}

	var (
		looks         sync.WaitGroup
		root          string
		isRepo        bool
		scripts       []kongrpc.FSFileScriptItem
		codeHost      string
		hasHostTool   bool
		state         gitWorkingState
		stateErr      error
		base          gitBase
		defaultBranch string
	)
	looks.Go(func() {
		root, _, isRepo = findGitRepoRoot(ctx, dir)
		if scripts = DiscoverWorkspaceFileScripts(dir); len(scripts) == 0 && isRepo && root != dir {
			scripts = DiscoverWorkspaceFileScripts(root)
		}
	})
	looks.Go(func() { codeHost, hasHostTool = gitCodeHost(ctx, top) })
	looks.Go(func() { state, stateErr = readGitWorkingState(ctx, top) })
	looks.Go(func() { base = resolveGitBase(ctx, top, baseRef) })
	looks.Go(func() { defaultBranch = detectGitDefaultBranch(ctx, top) })
	looks.Wait()

	if !isRepo {
		return kongrpc.FSGitSummaryOutput{FileScripts: scripts}, ctx.Err()
	}
	out := kongrpc.FSGitSummaryOutput{IsRepo: true, Root: root, FileScripts: scripts}
	if stateErr == nil {
		out.Files = changesSince(ctx, top, base, state.parsedGitPorcelain)
	}
	if err := ctx.Err(); err != nil || stateErr != nil {
		// Half an answer would show a project without its changes.
		return out, err
	}

	for _, f := range out.Files {
		out.TotalAdditions += f.Additions
		out.TotalDeletions += f.Deletions
		out.HasStaged = out.HasStaged || f.Staged
	}
	out.ChangedFiles = len(out.Files)
	out.Branch = state.label
	out.Detached = state.detached
	out.Upstream = state.upstream
	out.Ahead = state.ahead
	out.Behind = state.behind
	out.DefaultBranch = defaultBranch
	if defaultBranch == "" {
		out.DefaultBranch = state.branch
	}
	if !state.unborn {
		out.EffectiveBase = base.name
	}
	out.HasRemote = state.hasRemote
	out.CodeHost, out.HasHostTool = codeHost, hasHostTool
	return out, nil
}

// gitWorkingState is what git status says about a repository, with what is
// worth asking only once it is known.
type gitWorkingState struct {
	parsedGitPorcelain
	label     string // the branch, or the commit when none is checked out
	hasRemote bool
}

func readGitWorkingState(ctx context.Context, top string) (gitWorkingState, error) {
	parsed, err := readGitStatus(ctx, top)
	state := gitWorkingState{parsedGitPorcelain: parsed, label: parsed.branch, hasRemote: parsed.upstream != ""}
	if err != nil {
		return state, err
	}
	var more sync.WaitGroup
	more.Go(func() { gitLines.countNew(top, state.files) })
	if !state.hasRemote {
		more.Go(func() { state.hasRemote, _ = detectGitRemote(ctx, top) })
	}
	if state.detached && state.branch == "" {
		more.Go(func() {
			state.label = "HEAD"
			if short, err := readGit(ctx, top, "rev-parse", "--short", "HEAD"); err == nil {
				state.label = "detached@" + short
			}
		})
	}
	more.Wait()
	return state, nil
}

// gitBase is what the changes of a project are measured from.
type gitBase struct {
	name   string
	commit string // where the branch left the base, empty when the base is HEAD
}

func resolveGitBase(ctx context.Context, top, requested string) gitBase {
	name := strings.TrimSpace(requested)
	if name == "" || name == "HEAD" || strings.HasPrefix(name, "-") {
		return gitBase{name: "HEAD"}
	}
	if sha, err := readGit(ctx, top, "merge-base", name, "HEAD"); err == nil && sha != "" {
		return gitBase{name, sha}
	}
	sha, err := readGit(ctx, top, "rev-parse", "--verify", "--quiet", name+"^{commit}")
	if err != nil || sha == "" {
		return gitBase{name: "HEAD"}
	}
	return gitBase{name, sha}
}

// changesSince returns all files that differ from a base by path: those of the
// working tree, and those the branch committed since it left the base.
func changesSince(ctx context.Context, top string, base gitBase, state parsedGitPorcelain) []kongrpc.FSGitFileChange {
	var looks sync.WaitGroup
	var committed []kongrpc.FSGitFileChange
	switch {
	case state.unborn:
		looks.Go(func() { _ = gitLines.countChanged(ctx, top, "--cached", "", state.files) })
	case base.commit == "":
		looks.Go(func() { _ = gitLines.countChanged(ctx, top, state.head, "", state.files) })
	default:
		looks.Go(func() { _ = gitLines.countChanged(ctx, top, base.commit, base.commit, state.files) })
		looks.Go(func() { committed = gitCommitted.since(ctx, top, base.commit, state.head) })
	}
	looks.Wait()

	files := make([]kongrpc.FSGitFileChange, 0, len(state.files)+len(committed))
	listed := make(map[string]bool, len(state.files))
	for _, f := range state.files {
		listed[f.Path] = true
		files = append(files, f.FSGitFileChange)
	}
	for _, f := range committed {
		if !listed[f.Path] {
			files = append(files, f)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

// gitCommitted remembers what changed between two commits, which never
// changes itself.
var gitCommitted committedChanges

const committedKept = 32

type committedChanges struct {
	mu    sync.Mutex
	known map[[3]string][]kongrpc.FSGitFileChange
}

func (c *committedChanges) since(ctx context.Context, top, base, head string) []kongrpc.FSGitFileChange {
	key := [3]string{top, base, head}
	c.mu.Lock()
	files, ok := c.known[key]
	c.mu.Unlock()
	if ok {
		return files
	}
	var (
		looks    sync.WaitGroup
		names    []byte
		namesErr error
		counted  []byte
		countErr error
	)
	looks.Go(func() {
		names, namesErr = readGitRecords(ctx, top, "diff", "--name-status", "--no-ext-diff", "-z", base, head)
	})
	looks.Go(func() {
		counted, countErr = readGitRecords(ctx, top, "diff", "--numstat", "--no-ext-diff", "-z", base, head)
	})
	looks.Wait()
	if namesErr != nil || countErr != nil {
		return nil
	}
	files = parseGitNameStatusZ(names)
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	assets, err := lfsFiles(ctx, top, paths)
	if err != nil {
		return nil
	}
	lines := parseGitNumstatZ(counted)
	for i := range files {
		entry := lines[files[i].Path]
		if assets[files[i].Path] {
			entry = numstatEntry{binary: true}
		}
		entry.putInto(&files[i])
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known == nil || len(c.known) >= committedKept {
		c.known = make(map[[3]string][]kongrpc.FSGitFileChange)
	}
	c.known[key] = files
	return files
}

// readGitStatus asks Git for the state of all changed files, or with "--" and
// their names for that of some.
func readGitStatus(ctx context.Context, dir string, of ...string) (parsedGitPorcelain, error) {
	args := []string{"--literal-pathspecs", "status", "--porcelain=v2", "--branch", "-uall", "-z"}
	raw, err := readGitRecords(ctx, dir, append(args, of...)...)
	if err != nil {
		return parsedGitPorcelain{}, err
	}
	return parseGitStatusPorcelainV2Z(raw), nil
}

type parsedGitPorcelain struct {
	head     string // the commit that is checked out
	branch   string
	detached bool
	unborn   bool
	upstream string
	ahead    int
	behind   int
	files    []gitFileState
}

type gitFileState struct {
	kongrpc.FSGitFileChange
	record string // what Git says about the file besides its name
}

func parseGitStatusPorcelainV2Z(raw []byte) parsedGitPorcelain {
	res := parsedGitPorcelain{}
	tokens := bytes.Split(raw, []byte{0})
	for i := 0; i < len(tokens); i++ {
		tok := string(tokens[i])
		if tok == "" {
			continue
		}
		switch {
		case strings.HasPrefix(tok, "# branch.oid "):
			if res.head = strings.TrimSpace(strings.TrimPrefix(tok, "# branch.oid ")); res.head == "(initial)" {
				res.head, res.unborn = "", true
			}
		case strings.HasPrefix(tok, "# branch.head "):
			head := strings.TrimSpace(strings.TrimPrefix(tok, "# branch.head "))
			if head == "(detached)" {
				res.detached = true
			} else {
				res.branch = head
			}
		case strings.HasPrefix(tok, "# branch.upstream "):
			res.upstream = strings.TrimSpace(strings.TrimPrefix(tok, "# branch.upstream "))
		case strings.HasPrefix(tok, "# branch.ab "):
			ab := strings.TrimSpace(strings.TrimPrefix(tok, "# branch.ab "))
			for _, field := range strings.Fields(ab) {
				if strings.HasPrefix(field, "+") {
					if n, err := strconv.Atoi(field[1:]); err == nil {
						res.ahead = n
					}
				} else if strings.HasPrefix(field, "-") {
					if n, err := strconv.Atoi(field[1:]); err == nil {
						res.behind = n
					}
				}
			}
		case strings.HasPrefix(tok, "1 "):
			fields := strings.SplitN(tok, " ", 9)
			if len(fields) < 9 {
				continue
			}
			xy := fields[1]
			path := filepath.ToSlash(fields[8])
			st, staged, unstaged := classifyPorcelainXY(xy)
			res.files = append(res.files, gitFileState{kongrpc.FSGitFileChange{
				Path:     path,
				Status:   st,
				Staged:   staged,
				Unstaged: unstaged,
			}, strings.TrimSuffix(tok, fields[8])})
		case strings.HasPrefix(tok, "2 "):
			fields := strings.SplitN(tok, " ", 10)
			if len(fields) < 10 {
				continue
			}
			xy := fields[1]
			path := filepath.ToSlash(fields[9])
			var origPath string
			if i+1 < len(tokens) {
				i++
				origPath = filepath.ToSlash(string(tokens[i]))
			}
			st, staged, unstaged := classifyPorcelainXY(xy)
			if st == "M" && strings.HasPrefix(fields[8], "R") {
				st = "R"
			}
			res.files = append(res.files, gitFileState{kongrpc.FSGitFileChange{
				Path:     path,
				OldPath:  origPath,
				Status:   st,
				Staged:   staged,
				Unstaged: unstaged,
			}, strings.TrimSuffix(tok, fields[9]) + origPath})
		case strings.HasPrefix(tok, "u "):
			fields := strings.SplitN(tok, " ", 11)
			if len(fields) < 11 {
				continue
			}
			res.files = append(res.files, gitFileState{kongrpc.FSGitFileChange{
				Path:     filepath.ToSlash(fields[10]),
				Status:   "C",
				Staged:   true,
				Unstaged: true,
			}, strings.TrimSuffix(tok, fields[10])})
		case strings.HasPrefix(tok, "? "):
			path := filepath.ToSlash(tok[2:])
			if path != "" {
				res.files = append(res.files, gitFileState{kongrpc.FSGitFileChange{
					Path:     path,
					Status:   "U",
					Unstaged: true,
				}, "?"})
			}
		}
	}
	return res
}

func classifyPorcelainXY(xy string) (status string, staged, unstaged bool) {
	var x, y byte = '.', '.'
	if len(xy) >= 1 {
		x = xy[0]
	}
	if len(xy) >= 2 {
		y = xy[1]
	}
	staged = x != '.' && x != '?'
	unstaged = y != '.' && y != '?'
	switch {
	case x == 'U' || y == 'U' || (x == 'A' && y == 'A') || (x == 'D' && y == 'D'):
		status = "C"
	case x == 'R' || y == 'R':
		status = "R"
	case x == 'A' || y == 'A':
		status = "A"
	case x == 'D' || y == 'D':
		status = "D"
	default:
		status = "M"
	}
	return status, staged, unstaged
}

func parseGitNameStatusZ(raw []byte) []kongrpc.FSGitFileChange {
	var files []kongrpc.FSGitFileChange
	tokens := bytes.Split(raw, []byte{0})
	for i := 0; i+1 < len(tokens); i++ {
		code := string(tokens[i])
		if code == "" {
			continue
		}
		i++
		f := kongrpc.FSGitFileChange{Path: filepath.ToSlash(string(tokens[i])), Status: "M"}
		if (code[0] == 'R' || code[0] == 'C') && i+1 < len(tokens) {
			i++
			f.OldPath, f.Path = f.Path, filepath.ToSlash(string(tokens[i]))
		}
		switch code[0] {
		case 'A', 'D', 'R':
			f.Status = code[:1]
		}
		files = append(files, f)
	}
	return files
}
