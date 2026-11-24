//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/agentsvc"
)

const (
	gitUntrackedInspectCap   = 200
	gitUntrackedFileMaxBytes = 256 << 10
	gitActionTimeout         = 45 * time.Second
	gitMsgDiffSampleMaxBytes = 6144
)

// GitCommitMessageGenerator optionally produces a commit message using an available runtime.
type GitCommitMessageGenerator func(ctx context.Context, root, stat, diffSample string) string

func resolveGitWorkspaceDir(raw string) (string, error) {
	home, _ := os.UserHomeDir()
	p := strings.TrimSpace(raw)
	if p == "" || p == "~" {
		if home == "" {
			return "", errors.New("cannot resolve user home directory")
		}
		p = filepath.Clean(home)
	} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home == "" {
			return "", errors.New("cannot resolve user home directory")
		}
		p = filepath.Join(home, p[2:])
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("path must be absolute or start with ~")
	}
	if strings.ContainsRune(p, '\x00') {
		return "", errors.New("invalid NUL byte in path")
	}
	p = filepath.Clean(p)
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return filepath.Dir(p), nil
	}
	return p, nil
}

func runGitWithTimeout(ctx context.Context, timeout time.Duration, dir, stdinText string, args ...string) (string, string, error) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return "", "", err
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	fullArgs := make([]string, 0, len(args)+3)
	fullArgs = append(fullArgs, "--no-optional-locks", "-C", dir)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(runCtx, gitBin, fullArgs...)
	hideCmdWindow(cmd)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}

func findGitRepoRoot(ctx context.Context, workspacePath string) (root string, targetPath string, ok bool) {
	clean, err := resolveGitWorkspaceDir(workspacePath)
	if err != nil {
		return "", "", false
	}
	out, _, err := runGitWithTimeout(ctx, 4*time.Second, clean, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", false
	}
	top := strings.TrimSpace(out)
	if top == "" {
		return "", "", false
	}
	return filepath.Clean(top), clean, true
}

func detectGitDefaultBranch(ctx context.Context, root, current string) string {
	if out, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		ref := strings.TrimSpace(out)
		ref = strings.TrimPrefix(ref, "origin/")
		if ref != "" {
			return ref
		}
	}
	if out, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "for-each-ref", "--format=%(refname:short)",
		"refs/heads/main", "refs/heads/master", "refs/remotes/origin/main", "refs/remotes/origin/master"); err == nil {
		var hasMain, hasMaster bool
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			switch line {
			case "main", "origin/main":
				hasMain = true
			case "master", "origin/master":
				hasMaster = true
			}
		}
		if hasMain {
			return "main"
		}
		if hasMaster {
			return "master"
		}
	}
	return current
}

func detectGitRemote(ctx context.Context, root string) (hasRemote bool, preferredRemote string) {
	out, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "remote")
	if err != nil {
		return false, ""
	}
	var remotes []string
	for _, line := range strings.Split(out, "\n") {
		if r := strings.TrimSpace(line); r != "" {
			remotes = append(remotes, r)
		}
	}
	if len(remotes) == 0 {
		return false, ""
	}
	for _, r := range remotes {
		if r == "origin" {
			return true, "origin"
		}
	}
	return true, remotes[0]
}

type parsedPorcelainV2 struct {
	branch   string
	detached bool
	unborn   bool
	upstream string
	ahead    int
	behind   int
	files    []FSGitFileChange
}

func parseGitStatusPorcelainV2Z(raw []byte) parsedPorcelainV2 {
	res := parsedPorcelainV2{}
	tokens := bytes.Split(raw, []byte{0})
	for i := 0; i < len(tokens); i++ {
		tok := string(tokens[i])
		if tok == "" {
			continue
		}
		switch {
		case strings.HasPrefix(tok, "# branch.oid "):
			if strings.TrimSpace(strings.TrimPrefix(tok, "# branch.oid ")) == "(initial)" {
				res.unborn = true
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
			res.files = append(res.files, FSGitFileChange{
				Path:     path,
				Status:   st,
				Staged:   staged,
				Unstaged: unstaged,
			})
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
			res.files = append(res.files, FSGitFileChange{
				Path:     path,
				OldPath:  origPath,
				Status:   st,
				Staged:   staged,
				Unstaged: unstaged,
			})
		case strings.HasPrefix(tok, "u "):
			fields := strings.SplitN(tok, " ", 11)
			if len(fields) < 11 {
				continue
			}
			res.files = append(res.files, FSGitFileChange{
				Path:     filepath.ToSlash(fields[10]),
				Status:   "C",
				Staged:   true,
				Unstaged: true,
			})
		case strings.HasPrefix(tok, "? "):
			path := filepath.ToSlash(tok[2:])
			if path != "" {
				res.files = append(res.files, FSGitFileChange{
					Path:     path,
					Status:   "U",
					Unstaged: true,
				})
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

type numstatEntry struct {
	additions int
	deletions int
	binary    bool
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

func resolveEffectiveDiffBase(ctx context.Context, root, requestedBase string, unborn bool) (effectiveBase, diffTarget string) {
	base := strings.TrimSpace(requestedBase)
	if unborn {
		return "", ""
	}
	if base == "" || base == "HEAD" {
		return "HEAD", "HEAD"
	}
	if _, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
		return "HEAD", "HEAD"
	}
	if mb, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "merge-base", base, "HEAD"); err == nil {
		if sha := strings.TrimSpace(mb); sha != "" {
			return base, sha
		}
	}
	return base, base
}

// GitSummary returns branch, ahead/behind, per-file status/numstat, and total line delta for a repo.
func GitSummary(ctx context.Context, workspacePath, baseRef string) (FSGitSummaryOutput, error) {
	cleanDir, dirErr := resolveGitWorkspaceDir(workspacePath)
	var fileScripts []FSFileScriptItem
	if dirErr == nil {
		fileScripts = DiscoverWorkspaceFileScripts(cleanDir)
	}
	root, _, ok := findGitRepoRoot(ctx, workspacePath)
	if !ok {
		return FSGitSummaryOutput{IsRepo: false, FileScripts: fileScripts}, nil
	}
	if len(fileScripts) == 0 && root != "" && root != cleanDir {
		fileScripts = DiscoverWorkspaceFileScripts(root)
	}

	porcelain, _, err := runBoundedGit(ctx, root, "status", "--porcelain=v2", "--branch", "-uall", "-z")
	if err != nil {
		return FSGitSummaryOutput{IsRepo: true, Root: root, FileScripts: fileScripts}, nil
	}
	st := parseGitStatusPorcelainV2Z(porcelain)
	defBranch := detectGitDefaultBranch(ctx, root, st.branch)
	hasRemote := st.upstream != ""
	if !hasRemote {
		hasRemote, _ = detectGitRemote(ctx, root)
	}
	_, ghErr := exec.LookPath("gh")

	effectiveBase, diffTarget := resolveEffectiveDiffBase(ctx, root, baseRef, st.unborn)

	numstats := make(map[string]numstatEntry)
	if st.unborn {
		if ns, _, err := runBoundedGit(ctx, root, "diff", "--cached", "--numstat", "-z"); err == nil {
			numstats = parseGitNumstatZ(ns)
		}
	} else if diffTarget != "" {
		if ns, _, err := runBoundedGit(ctx, root, "diff", "--numstat", "--no-ext-diff", "-z", diffTarget); err == nil {
			numstats = parseGitNumstatZ(ns)
		}
	}

	filesByPath := make(map[string]*FSGitFileChange, len(st.files))
	files := make([]FSGitFileChange, 0, len(st.files))
	untrackedInspected := 0

	for _, f := range st.files {
		entry := f
		if entry.Status == "U" {
			if untrackedInspected < gitUntrackedInspectCap {
				untrackedInspected++
				lines, bin := countUntrackedFileLines(filepath.Join(root, filepath.FromSlash(entry.Path)))
				entry.Additions = lines
				entry.Binary = bin
			}
		} else if ns, ok := numstats[entry.Path]; ok {
			entry.Additions = ns.additions
			entry.Deletions = ns.deletions
			entry.Binary = ns.binary
		}
		files = append(files, entry)
		filesByPath[entry.Path] = &files[len(files)-1]
	}

	// Include committed branch diffs when comparing against a base ref other than HEAD.
	if diffTarget != "" && effectiveBase != "" && effectiveBase != "HEAD" {
		if nsRaw, _, err := runBoundedGit(ctx, root, "diff", "--name-status", "--no-ext-diff", "-z", diffTarget); err == nil {
			tokens := bytes.Split(nsRaw, []byte{0})
			for i := 0; i < len(tokens); i++ {
				code := string(tokens[i])
				if code == "" || i+1 >= len(tokens) {
					continue
				}
				i++
				p := filepath.ToSlash(string(tokens[i]))
				var oldP string
				if (strings.HasPrefix(code, "R") || strings.HasPrefix(code, "C")) && i+1 < len(tokens) {
					i++
					oldP = p
					p = filepath.ToSlash(string(tokens[i]))
				}
				if _, exists := filesByPath[p]; exists {
					continue
				}
				status := "M"
				switch {
				case strings.HasPrefix(code, "A"):
					status = "A"
				case strings.HasPrefix(code, "D"):
					status = "D"
				case strings.HasPrefix(code, "R"):
					status = "R"
				}
				ns := numstats[p]
				fc := FSGitFileChange{
					Path:      p,
					OldPath:   oldP,
					Status:    status,
					Additions: ns.additions,
					Deletions: ns.deletions,
					Binary:    ns.binary,
				}
				files = append(files, fc)
				filesByPath[p] = &files[len(files)-1]
			}
		}
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})

	totalAdd, totalDel := 0, 0
	hasStaged := false
	for _, f := range files {
		totalAdd += f.Additions
		totalDel += f.Deletions
		if f.Staged {
			hasStaged = true
		}
	}

	branchLabel := st.branch
	if st.detached && branchLabel == "" {
		if short, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "rev-parse", "--short", "HEAD"); err == nil {
			branchLabel = "detached@" + strings.TrimSpace(short)
		} else {
			branchLabel = "HEAD"
		}
	}

	return FSGitSummaryOutput{
		IsRepo:         true,
		Root:           root,
		Branch:         branchLabel,
		Detached:       st.detached,
		Upstream:       st.upstream,
		Ahead:          st.ahead,
		Behind:         st.behind,
		DefaultBranch:  defBranch,
		EffectiveBase:  effectiveBase,
		TotalAdditions: totalAdd,
		TotalDeletions: totalDel,
		ChangedFiles:   len(files),
		HasStaged:      hasStaged,
		HasRemote:      hasRemote,
		HasGH:          ghErr == nil,
		Files:          files,
		FileScripts:    fileScripts,
	}, nil
}

// GitBranches lists local and remote branches sorted by most recent commit.
func GitBranches(ctx context.Context, workspacePath string) (FSGitBranchesOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, workspacePath)
	if !ok {
		return FSGitBranchesOutput{IsRepo: false}, nil
	}
	curOut, _, _ := runGitWithTimeout(ctx, 2*time.Second, root, "", "branch", "--show-current")
	current := strings.TrimSpace(curOut)
	defaultBranch := detectGitDefaultBranch(ctx, root, current)
	wtByBranch := mapWorktreesByBranch(ctx, root)

	raw, _, err := runBoundedGit(ctx, root, "for-each-ref", "--sort=-committerdate",
		"--format=%(refname:short)%09%(HEAD)%09%(upstream:short)%09%(committerdate:unix)%09%(refname)%09%(contents:subject)",
		"refs/heads", "refs/remotes")
	if err != nil {
		return FSGitBranchesOutput{IsRepo: true, Root: root, Current: current}, nil
	}

	var branches []FSGitBranchItem
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 6)
		if len(parts) < 5 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		fullRef := strings.TrimSpace(parts[4])
		if name == "" || strings.HasSuffix(fullRef, "/HEAD") || name == "origin/HEAD" {
			continue
		}
		isRemote := strings.HasPrefix(fullRef, "refs/remotes/")
		isCurr := strings.TrimSpace(parts[1]) == "*" || (!isRemote && name == current)
		ts, _ := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
		subj := ""
		if len(parts) >= 6 {
			subj = strings.TrimSpace(parts[5])
		}
		wtPath := ""
		isDef := false
		if !isRemote {
			wtPath = wtByBranch[name]
			isDef = defaultBranch != "" && name == defaultBranch
		}
		branches = append(branches, FSGitBranchItem{
			Name:         name,
			Current:      isCurr,
			Remote:       isRemote,
			IsDefault:    isDef,
			WorktreePath: wtPath,
			Upstream:     strings.TrimSpace(parts[2]),
			Subject:      subj,
			UpdatedAt:    ts,
		})
	}
	return FSGitBranchesOutput{
		IsRepo:   true,
		Root:     root,
		Current:  current,
		Branches: branches,
	}, nil
}

func mapWorktreesByBranch(ctx context.Context, root string) map[string]string {
	out := make(map[string]string)
	raw, _, err := runGitWithTimeout(ctx, 3*time.Second, root, "", "worktree", "list", "--porcelain")
	if err != nil {
		return out
	}
	var curPath string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			curPath = ""
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			curPath = filepath.Clean(strings.TrimSpace(strings.TrimPrefix(line, "worktree ")))
			continue
		}
		if strings.HasPrefix(line, "branch ") && curPath != "" {
			ref := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			br := strings.TrimPrefix(ref, "refs/heads/")
			if br != "" {
				out[br] = curPath
			}
		}
	}
	return out
}

// ParsePRReference parses "#123", "123", or GitHub PR URLs into a positive PR number.
func ParsePRReference(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if strings.HasPrefix(s, "#") {
		n, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
		return n, err == nil && n > 0
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n, true
	}
	if idx := strings.Index(s, "/pull/"); idx >= 0 {
		rest := s[idx+len("/pull/"):]
		for i, r := range rest {
			if r < '0' || r > '9' {
				rest = rest[:i]
				break
			}
		}
		n, err := strconv.Atoi(rest)
		return n, err == nil && n > 0
	}
	return 0, false
}

// GitCheckoutPR fetches a pull request ref and checks it out into a reused or new worktree
// (or directly in the repo if CreateWorktree is false).
func GitCheckoutPR(ctx context.Context, in FSGitCheckoutPRInput, wtMgr agentsvc.WorktreeManager) (FSGitCheckoutPROutput, error) {
	root, _, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return FSGitCheckoutPROutput{}, errors.New("not a git repository")
	}
	prNum, ok := ParsePRReference(in.PRRef)
	if !ok {
		return FSGitCheckoutPROutput{}, fmt.Errorf("invalid pull request reference %q", in.PRRef)
	}
	branch := fmt.Sprintf("pr/%d", prNum)
	remoteRef := fmt.Sprintf("refs/remotes/origin/pr/%d", prNum)
	fetchSpec := fmt.Sprintf("refs/pull/%d/head:%s", prNum, remoteRef)

	// Fetch PR head from origin (works with local bare remotes too).
	if _, stderr, err := runGitWithTimeout(ctx, 25*time.Second, root, "", "fetch", "--force", "origin", fetchSpec); err != nil {
		if _, _, verifyErr := runGitWithTimeout(ctx, 2*time.Second, root, "", "show-ref", "--verify", "--quiet", remoteRef); verifyErr != nil {
			msg := strings.TrimSpace(stderr)
			if msg == "" {
				msg = err.Error()
			}
			return FSGitCheckoutPROutput{}, fmt.Errorf("fetch PR #%d: %s", prNum, msg)
		}
	}

	// Reuse existing worktree if branch is already checked out in one.
	wtByBranch := mapWorktreesByBranch(ctx, root)
	if existingWT, exists := wtByBranch[branch]; exists && existingWT != "" {
		refreshed, err := safeRefreshWorktreeToRef(ctx, existingWT, branch, remoteRef)
		if err != nil {
			return FSGitCheckoutPROutput{}, err
		}
		return FSGitCheckoutPROutput{
			PRNumber:     prNum,
			Branch:       branch,
			WorktreePath: existingWT,
			Reused:       true,
			Refreshed:    refreshed,
		}, nil
	}

	if !in.CreateWorktree {
		if _, stderr, err := runGitWithTimeout(ctx, 20*time.Second, root, "", "checkout", "-B", branch, remoteRef); err != nil {
			return FSGitCheckoutPROutput{}, fmt.Errorf("checkout PR #%d: %s", prNum, strings.TrimSpace(stderr))
		}
		return FSGitCheckoutPROutput{
			PRNumber:     prNum,
			Branch:       branch,
			WorktreePath: root,
		}, nil
	}

	if wtMgr != nil {
		lease, err := wtMgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{
			ProjectID:         strings.TrimSpace(in.ProjectID),
			ProjectRoot:       root,
			SessionID:         strings.TrimSpace(in.SessionID),
			Origin:            agentsvc.WorktreeOriginSession,
			Branch:            branch,
			BaseRef:           remoteRef,
			UseBranchHashPath: true,
		})
		if err != nil {
			return FSGitCheckoutPROutput{}, err
		}
		return FSGitCheckoutPROutput{
			PRNumber:     prNum,
			Branch:       lease.Branch,
			WorktreePath: lease.Path,
		}, nil
	}

	return FSGitCheckoutPROutput{}, errors.New("worktree manager is unavailable")
}

// safeRefreshWorktreeToRef tries fast-forward merge first; if diverged, verifies the worktree
// has no staged/dirty changes, saves a backup ref refs/kong/pre-refresh/<branch>-<ts>, and applies git reset --merge.
func safeRefreshWorktreeToRef(ctx context.Context, wtPath, branch, targetRef string) (bool, error) {
	headBefore, _, _ := runGitWithTimeout(ctx, 2*time.Second, wtPath, "", "rev-parse", "HEAD")
	targetSHA, _, err := runGitWithTimeout(ctx, 2*time.Second, wtPath, "", "rev-parse", targetRef)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(headBefore) == strings.TrimSpace(targetSHA) {
		return false, nil
	}
	if _, _, err := runGitWithTimeout(ctx, 10*time.Second, wtPath, "", "merge", "--ff-only", targetRef); err == nil {
		return true, nil
	}
	// Refuse non-FF reset --merge if the worktree has uncommitted or staged edits so work is never discarded.
	if stOut, _, stErr := runGitWithTimeout(ctx, 3*time.Second, wtPath, "", "status", "--porcelain", "--untracked-files=no"); stErr == nil && strings.TrimSpace(stOut) != "" {
		return false, fmt.Errorf("cannot refresh diverged PR worktree %s with uncommitted tracked/staged changes", wtPath)
	}
	backupRef := fmt.Sprintf("refs/kong/pre-refresh/%s-%d", strings.ReplaceAll(branch, "/", "-"), time.Now().Unix())
	_, _, _ = runGitWithTimeout(ctx, 2*time.Second, wtPath, "", "update-ref", backupRef, "HEAD")
	if _, stderr, err := runGitWithTimeout(ctx, 10*time.Second, wtPath, "", "reset", "--merge", targetRef); err != nil {
		return false, fmt.Errorf("cannot safely refresh worktree %s (backup saved at %s): %s", wtPath, backupRef, strings.TrimSpace(stderr))
	}
	return true, nil
}

// GitCheckout switches to an existing branch or creates a new branch in the repository.
func GitCheckout(ctx context.Context, in FSGitCheckoutInput) (FSGitCheckoutOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return FSGitCheckoutOutput{}, errors.New("not a git repository")
	}
	branch := strings.TrimSpace(in.Branch)
	if branch == "" {
		return FSGitCheckoutOutput{}, errors.New("branch name is required")
	}
	targetCheck := branch
	if !in.Create && strings.Contains(branch, "/") {
		// Remote tracking branch checkout maps origin/foo -> foo if checking out local branch.
		if _, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "show-ref", "--verify", "--quiet", "refs/remotes/"+branch); err == nil {
			if _, short, ok := strings.Cut(branch, "/"); ok && short != "" {
				targetCheck = short
			}
		}
	}
	if _, stderr, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "check-ref-format", "--branch", targetCheck); err != nil {
		if stderr != "" {
			return FSGitCheckoutOutput{}, errors.New(stderr)
		}
		return FSGitCheckoutOutput{}, fmt.Errorf("invalid branch name: %s", branch)
	}

	var args []string
	if in.Create {
		args = []string{"checkout", "-b", branch}
		if sp := strings.TrimSpace(in.StartPoint); sp != "" {
			args = append(args, sp)
		}
	} else if targetCheck != branch {
		// Check if local branch already exists; if so, check it out directly.
		if _, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "show-ref", "--verify", "--quiet", "refs/heads/"+targetCheck); err == nil {
			args = []string{"checkout", targetCheck}
		} else {
			args = []string{"checkout", "--track", branch}
		}
	} else {
		args = []string{"checkout", branch}
	}

	stdout, stderr, err := runGitWithTimeout(ctx, 20*time.Second, root, "", args...)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = strings.TrimSpace(stdout)
		}
		if msg == "" {
			msg = err.Error()
		}
		return FSGitCheckoutOutput{}, errors.New(msg)
	}
	curOut, _, _ := runGitWithTimeout(ctx, 2*time.Second, root, "", "branch", "--show-current")
	finalBranch := strings.TrimSpace(curOut)
	if finalBranch == "" {
		finalBranch = targetCheck
	}
	outMsg := strings.TrimSpace(stdout)
	if outMsg == "" {
		outMsg = strings.TrimSpace(stderr)
	}
	return FSGitCheckoutOutput{Branch: finalBranch, Output: outMsg}, nil
}

// GitDiff returns unified diff for a workspace or file, optionally against a BaseRef or synthesizing untracked files.
func GitDiff(ctx context.Context, in FSGitDiffInput) (FSGitDiffOutput, error) {
	root, targetPath, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return FSGitDiffOutput{IsRepo: false}, nil
	}

	relFile := strings.TrimSpace(in.File)
	if relFile == "" && targetPath != root {
		if st, err := os.Stat(in.Path); err == nil && !st.IsDir() {
			relFile = in.Path
		}
	}
	if relFile != "" {
		if filepath.IsAbs(relFile) {
			canonRoot := root
			if r, e := filepath.EvalSymlinks(root); e == nil {
				canonRoot = r
			}
			canonFile := relFile
			if r, e := filepath.EvalSymlinks(relFile); e == nil {
				canonFile = r
			} else if rDir, eDir := filepath.EvalSymlinks(filepath.Dir(relFile)); eDir == nil {
				canonFile = filepath.Join(rDir, filepath.Base(relFile))
			}
			if r, rErr := filepath.Rel(canonRoot, canonFile); rErr == nil && !strings.HasPrefix(r, "..") {
				relFile = r
			}
		}
		relFile = filepath.ToSlash(relFile)
	}

	baseRef := strings.TrimSpace(in.BaseRef)
	if baseRef != "" || in.IncludeUntracked {
		// Check if the specific requested file is untracked and synthesize a unified diff.
		if relFile != "" && in.IncludeUntracked && !in.Staged {
			if _, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "ls-files", "--error-unmatch", "--", relFile); err != nil {
				if synth, synthOK := synthesizeUntrackedUnifiedDiff(root, relFile); synthOK {
					return FSGitDiffOutput{
						IsRepo: true,
						Root:   root,
						Diff:   synth,
					}, nil
				}
			}
		}
	}

	unborn := false
	if _, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		unborn = true
	}

	args := []string{"diff", "--no-color", "--no-ext-diff"}
	if in.Staged {
		args = append(args, "--cached")
	} else if baseRef != "" {
		if unborn {
			args = append(args, "--cached")
		} else {
			_, diffTarget := resolveEffectiveDiffBase(ctx, root, baseRef, false)
			if diffTarget != "" {
				args = append(args, diffTarget)
			}
		}
	}
	if relFile != "" {
		args = append(args, "--", relFile)
	}

	diffBytes, truncated, err := runBoundedGit(ctx, root, args...)
	if err != nil {
		return FSGitDiffOutput{}, err
	}
	return FSGitDiffOutput{
		IsRepo:    true,
		Root:      root,
		Diff:      string(diffBytes),
		Truncated: truncated,
	}, nil
}

func synthesizeUntrackedUnifiedDiff(root, relPath string) (string, bool) {
	abs := filepath.Join(root, filepath.FromSlash(relPath))
	st, err := os.Stat(abs)
	if err != nil || st.IsDir() {
		return "", false
	}
	f, err := os.Open(abs)
	if err != nil {
		return "", false
	}
	defer f.Close()

	limit := min(maxGitOutputBytes, gitUntrackedFileMaxBytes)
	buf := make([]byte, limit+1)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", false
	}
	truncated := n > limit
	if truncated {
		n = limit
	}
	data := buf[:n]

	var b strings.Builder
	b.WriteString("diff --git a/")
	b.WriteString(relPath)
	b.WriteString(" b/")
	b.WriteString(relPath)
	b.WriteString("\nnew file mode 100644\n")
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		b.WriteString("Binary files /dev/null and b/")
		b.WriteString(relPath)
		b.WriteString(" differ\n")
		return b.String(), true
	}
	b.WriteString("--- /dev/null\n+++ b/")
	b.WriteString(relPath)
	b.WriteByte('\n')
	if len(data) == 0 {
		return b.String(), true
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
	for _, line := range lines {
		b.WriteByte('+')
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String(), true
}

// BuildDeterministicCommitMessage synthesizes a concise Conventional Commit message from changed files.
func BuildDeterministicCommitMessage(summary FSGitSummaryOutput, _ string) string {
	if len(summary.Files) == 0 {
		return ""
	}
	allAdded := true
	allDeleted := true
	hasTest := false
	hasDocs := false
	hasLocale := false
	areas := make([]string, 0, 4)
	areaSeen := make(map[string]struct{})
	for _, f := range summary.Files {
		if f.Status != "A" && f.Status != "U" {
			allAdded = false
		}
		if f.Status != "D" {
			allDeleted = false
		}
		lower := strings.ToLower(f.Path)
		if strings.Contains(lower, "_test.") || strings.Contains(lower, "/test") {
			hasTest = true
		}
		if strings.HasSuffix(lower, ".md") || strings.HasPrefix(lower, "docs/") {
			hasDocs = true
		}
		if strings.HasPrefix(lower, "locales/") {
			hasLocale = true
		}
		area := filepath.Dir(f.Path)
		if area == "." {
			area = strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path))
		} else {
			parts := strings.Split(area, "/")
			if len(parts) > 2 {
				area = strings.Join(parts[:2], "/")
			}
		}
		if _, ok := areaSeen[area]; !ok && area != "" {
			areaSeen[area] = struct{}{}
			areas = append(areas, area)
		}
	}

	kind := "chore"
	switch {
	case hasTest && len(areas) == 1:
		kind = "test"
	case hasDocs && len(areas) == 1:
		kind = "docs"
	case allAdded:
		kind = "feat"
	default:
		kind = "chore"
	}

	if len(summary.Files) == 1 {
		f := summary.Files[0]
		verb := "update"
		switch f.Status {
		case "A", "U":
			verb = "add"
		case "D":
			verb = "remove"
		case "R":
			verb = "rename"
		}
		return fmt.Sprintf("%s: %s %s", kind, verb, f.Path)
	}

	verb := "update"
	if allAdded {
		verb = "add"
	} else if allDeleted {
		verb = "remove"
	}
	scope := strings.Join(areas[:min(2, len(areas))], ", ")
	if hasLocale && len(areas) > 2 {
		scope += " and locales"
	}
	subject := fmt.Sprintf("%s: %s %s (%d files)", kind, verb, scope, len(summary.Files))
	if len(subject) > 72 && len(areas) > 0 {
		subject = fmt.Sprintf("%s: %s %s (%d files)", kind, verb, areas[0], len(summary.Files))
	}
	return subject
}

// GitAction executes repository mutations (generate_message, commit, commit_push, push, pull, fetch, create_pr).
func GitAction(ctx context.Context, in FSGitActionInput, msgGen GitCommitMessageGenerator) (FSGitActionOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return FSGitActionOutput{}, errors.New("not a git repository")
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action == "" {
		return FSGitActionOutput{}, errors.New("action is required")
	}

	summary, err := GitSummary(ctx, root, "HEAD")
	if err != nil {
		return FSGitActionOutput{}, err
	}

	switch action {
	case "generate_message":
		var statB strings.Builder
		for i, f := range summary.Files {
			if i >= 40 {
				fmt.Fprintf(&statB, "...and %d more files\n", len(summary.Files)-i)
				break
			}
			fmt.Fprintf(&statB, "%s %s (+%d -%d)\n", f.Status, f.Path, f.Additions, f.Deletions)
		}
		var diffSample string
		if raw, _, dErr := runBoundedGit(ctx, root, "diff", "--no-color", "--no-ext-diff", "HEAD"); dErr == nil {
			diffSample = string(raw)
			if len(diffSample) > gitMsgDiffSampleMaxBytes {
				diffSample = diffSample[:gitMsgDiffSampleMaxBytes]
			}
		}
		msg := ""
		if msgGen != nil {
			msg = strings.TrimSpace(msgGen(ctx, root, statB.String(), diffSample))
		}
		if msg == "" {
			msg = BuildDeterministicCommitMessage(summary, diffSample)
		}
		return FSGitActionOutput{
			Action:           action,
			Branch:           summary.Branch,
			GeneratedMessage: msg,
		}, nil

	case "commit":
		sha, branch, usedMsg, err := executeGitCommitExt(ctx, root, summary, in.Message, in.StageAll, in.Files, in.FeatureBranch, msgGen)
		if err != nil {
			return FSGitActionOutput{}, err
		}
		return FSGitActionOutput{
			Action:           action,
			Branch:           branch,
			CommitSHA:        sha,
			GeneratedMessage: usedMsg,
			Summary:          fmt.Sprintf("Committed %s", sha),
		}, nil

	case "commit_push":
		var sha, usedMsg string
		branch := summary.Branch
		if len(summary.Files) > 0 {
			sha, branch, usedMsg, err = executeGitCommitExt(ctx, root, summary, in.Message, in.StageAll || !summary.HasStaged, in.Files, in.FeatureBranch, msgGen)
			if err != nil {
				return FSGitActionOutput{}, err
			}
			if branch != summary.Branch {
				summary.Branch = branch
				summary.Upstream = ""
				summary.Detached = false
			}
		} else if summary.Ahead == 0 && summary.Upstream != "" {
			return FSGitActionOutput{}, errors.New("working tree is clean and branch is up to date")
		}
		pushOut, err := executeGitPush(ctx, root, summary)
		if err != nil {
			return FSGitActionOutput{}, err
		}
		sumText := "Pushed to remote"
		if sha != "" {
			sumText = fmt.Sprintf("Committed %s and pushed", sha)
		}
		return FSGitActionOutput{
			Action:           action,
			Branch:           branch,
			CommitSHA:        sha,
			GeneratedMessage: usedMsg,
			Summary:          sumText,
			Output:           pushOut,
		}, nil

	case "push":
		pushOut, err := executeGitPush(ctx, root, summary)
		if err != nil {
			return FSGitActionOutput{}, err
		}
		return FSGitActionOutput{
			Action:  action,
			Branch:  summary.Branch,
			Summary: "Pushed to remote",
			Output:  pushOut,
		}, nil

	case "pull":
		stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, "", "pull")
		if err != nil {
			return FSGitActionOutput{}, errors.New(firstNonEmptyGitErr(stderr, stdout, err))
		}
		return FSGitActionOutput{
			Action:  action,
			Branch:  summary.Branch,
			Summary: "Pulled latest changes",
			Output:  firstNonEmptyGitErr(stdout, stderr, nil),
		}, nil

	case "fetch":
		stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, "", "fetch", "--prune")
		if err != nil {
			return FSGitActionOutput{}, errors.New(firstNonEmptyGitErr(stderr, stdout, err))
		}
		return FSGitActionOutput{
			Action:  action,
			Branch:  summary.Branch,
			Summary: "Fetched remote refs",
			Output:  firstNonEmptyGitErr(stdout, stderr, nil),
		}, nil

	case "create_pr":
		ghBin, ghErr := exec.LookPath("gh")
		if ghErr != nil {
			return FSGitActionOutput{}, errors.New("GitHub CLI (gh) is not installed")
		}
		var sha string
		if len(summary.Files) > 0 && strings.TrimSpace(in.Message) != "" {
			sha, err = executeGitCommit(ctx, root, summary, in.Message, in.StageAll || !summary.HasStaged)
			if err != nil {
				return FSGitActionOutput{}, err
			}
			if updated, sErr := GitSummary(ctx, root, "HEAD"); sErr == nil {
				summary = updated
			}
		}
		if _, err := executeGitPush(ctx, root, summary); err != nil {
			return FSGitActionOutput{}, err
		}
		title := strings.TrimSpace(in.PRTitle)
		if title == "" {
			if msgLine, _, _ := strings.Cut(strings.TrimSpace(in.Message), "\n"); msgLine != "" {
				title = strings.TrimSpace(msgLine)
			} else if subj, _, sErr := runGitWithTimeout(ctx, 2*time.Second, root, "", "log", "-1", "--format=%s"); sErr == nil {
				title = strings.TrimSpace(subj)
			}
		}
		if title == "" {
			title = summary.Branch
		}
		body := strings.TrimSpace(in.PRBody)
		ghArgs := []string{"pr", "create", "--title", title, "--body", body}
		if base := strings.TrimSpace(in.PRBase); base != "" {
			ghArgs = append(ghArgs, "--base", base)
		}
		if in.PRDraft {
			ghArgs = append(ghArgs, "--draft")
		}
		ghCtx, cancel := context.WithTimeout(ctx, gitActionTimeout)
		defer cancel()
		cmd := exec.CommandContext(ghCtx, ghBin, ghArgs...)
		hideCmdWindow(cmd)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		var outB, errB bytes.Buffer
		cmd.Stdout = &outB
		cmd.Stderr = &errB
		if err := cmd.Run(); err != nil {
			errMsg := strings.TrimSpace(errB.String())
			if errMsg == "" {
				errMsg = strings.TrimSpace(outB.String())
			}
			// If a PR already exists for this branch, surface its URL if readable.
			if strings.Contains(strings.ToLower(errMsg), "already exists") {
				viewCmd := exec.CommandContext(ghCtx, ghBin, "pr", "view", "--json", "url", "-q", ".url")
				hideCmdWindow(viewCmd)
				viewCmd.Dir = root
				viewCmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
				if viewOut, vErr := viewCmd.Output(); vErr == nil {
					if u := strings.TrimSpace(string(viewOut)); u != "" {
						return FSGitActionOutput{
							Action:    action,
							Branch:    summary.Branch,
							CommitSHA: sha,
							PRURL:     u,
							Summary:   "Opened existing pull request",
						}, nil
					}
				}
			}
			if errMsg == "" {
				errMsg = err.Error()
			}
			return FSGitActionOutput{}, errors.New(errMsg)
		}
		prURL := extractFirstURL(outB.String())
		if prURL == "" {
			prURL = extractFirstURL(errB.String())
		}
		return FSGitActionOutput{
			Action:    action,
			Branch:    summary.Branch,
			CommitSHA: sha,
			PRURL:     prURL,
			Summary:   "Created pull request",
			Output:    strings.TrimSpace(outB.String()),
		}, nil

	default:
		return FSGitActionOutput{}, fmt.Errorf("unsupported git action: %s", action)
	}
}

func executeGitCommit(ctx context.Context, root string, summary FSGitSummaryOutput, rawMsg string, stageAll bool) (string, error) {
	msg := strings.TrimSpace(rawMsg)
	if msg == "" {
		return "", errors.New("commit message is required")
	}
	if stageAll || !summary.HasStaged {
		if _, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, "", "add", "-A"); err != nil {
			return "", errors.New(firstNonEmptyGitErr(stderr, "", err))
		}
	}
	if _, _, err := runGitWithTimeout(ctx, 4*time.Second, root, "", "diff", "--cached", "--quiet"); err == nil {
		return "", errors.New("no staged changes to commit")
	}
	stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, msg+"\n", "commit", "-F", "-")
	if err != nil {
		return "", errors.New(firstNonEmptyGitErr(stderr, stdout, err))
	}
	shaOut, _, _ := runGitWithTimeout(ctx, 2*time.Second, root, "", "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(shaOut), nil
}

func executeGitPush(ctx context.Context, root string, summary FSGitSummaryOutput) (string, error) {
	args := []string{"push"}
	if summary.Upstream == "" {
		hasRemote, remote := detectGitRemote(ctx, root)
		if !hasRemote || remote == "" {
			return "", errors.New("no git remote configured")
		}
		branch := strings.TrimSpace(summary.Branch)
		if branch == "" || summary.Detached {
			return "", errors.New("cannot push from detached HEAD without upstream")
		}
		args = []string{"push", "-u", remote, branch}
	}
	stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, "", args...)
	if err != nil {
		return "", errors.New(firstNonEmptyGitErr(stderr, stdout, err))
	}
	return firstNonEmptyGitErr(stdout, stderr, nil), nil
}

func firstNonEmptyGitErr(a, b string, err error) string {
	if s := strings.TrimSpace(a); s != "" {
		return s
	}
	if s := strings.TrimSpace(b); s != "" {
		return s
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func extractFirstURL(text string) string {
	for _, field := range strings.Fields(text) {
		if strings.HasPrefix(field, "https://") || strings.HasPrefix(field, "http://") {
			return strings.TrimRight(field, ".,;)")
		}
	}
	return ""
}

func cleanCommitFileList(files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	for _, raw := range files {
		p := filepath.ToSlash(strings.TrimSpace(raw))
		p = strings.TrimPrefix(p, "./")
		if p == "" {
			continue
		}
		if filepath.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") || strings.ContainsRune(p, '\x00') {
			return nil, fmt.Errorf("invalid relative file path: %q", raw)
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out, nil
}

func deriveFeatureBranchName(ctx context.Context, root, msg string) string {
	subj, _, _ := strings.Cut(strings.TrimSpace(msg), "\n")
	if idx := strings.IndexByte(subj, ':'); idx > 0 && idx < 20 {
		subj = strings.TrimSpace(subj[idx+1:])
	}
	subj = strings.ToLower(subj)
	var slugB strings.Builder
	prevDash := false
	for _, r := range subj {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			slugB.WriteRune(r)
			prevDash = false
		default:
			if slugB.Len() > 0 && !prevDash {
				slugB.WriteByte('-')
				prevDash = true
			}
		}
		if slugB.Len() >= 36 {
			break
		}
	}
	slug := strings.Trim(slugB.String(), "-")
	if slug == "" {
		slug = "changes"
	}
	base := "feat/" + slug
	candidate := base
	for suffix := 2; suffix <= 20; suffix++ {
		if _, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "show-ref", "--verify", "--quiet", "refs/heads/"+candidate); err != nil {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, suffix)
	}
	return fmt.Sprintf("%s-%d", base, time.Now().Unix()%1000)
}

func executeGitCommitExt(
	ctx context.Context,
	root string,
	summary FSGitSummaryOutput,
	rawMsg string,
	stageAll bool,
	rawFiles []string,
	featureBranch bool,
	msgGen GitCommitMessageGenerator,
) (sha, branch, usedMsg string, err error) {
	selectedFiles, err := cleanCommitFileList(rawFiles)
	if err != nil {
		return "", "", "", err
	}

	effSummary := summary
	if len(selectedFiles) > 0 {
		selSet := make(map[string]struct{}, len(selectedFiles))
		for _, p := range selectedFiles {
			selSet[p] = struct{}{}
		}
		filtered := make([]FSGitFileChange, 0, len(selectedFiles))
		for _, f := range summary.Files {
			if _, ok := selSet[f.Path]; ok {
				filtered = append(filtered, f)
			} else if f.OldPath != "" {
				if _, okOld := selSet[f.OldPath]; okOld {
					filtered = append(filtered, f)
				}
			}
		}
		if len(filtered) > 0 {
			effSummary.Files = filtered
			effSummary.ChangedFiles = len(filtered)
		}
	}

	msg := strings.TrimSpace(rawMsg)
	if msg == "" {
		if msgGen != nil {
			var statB strings.Builder
			for i, f := range effSummary.Files {
				if i >= 40 {
					break
				}
				fmt.Fprintf(&statB, "%s %s (+%d -%d)\n", f.Status, f.Path, f.Additions, f.Deletions)
			}
			msg = strings.TrimSpace(msgGen(ctx, root, statB.String(), ""))
		}
		if msg == "" {
			msg = BuildDeterministicCommitMessage(effSummary, "")
		}
		if msg == "" {
			msg = "chore: update workspace files"
		}
	}

	branch = summary.Branch
	if featureBranch {
		newBranch := deriveFeatureBranchName(ctx, root, msg)
		if _, stderr, coErr := runGitWithTimeout(ctx, gitActionTimeout, root, "", "checkout", "-b", newBranch); coErr != nil {
			return "", "", "", errors.New(firstNonEmptyGitErr(stderr, "", coErr))
		}
		branch = newBranch
	}

	if len(selectedFiles) > 0 {
		if summary.HasStaged {
			if _, _, headErr := runGitWithTimeout(ctx, 2*time.Second, root, "", "rev-parse", "--verify", "--quiet", "HEAD"); headErr == nil {
				_, _, _ = runGitWithTimeout(ctx, gitActionTimeout, root, "", "reset", "-q", "HEAD", "--", ".")
			} else {
				_, _, _ = runGitWithTimeout(ctx, gitActionTimeout, root, "", "rm", "--cached", "-q", "-r", "--", ".")
			}
		}
		addArgs := make([]string, 0, len(selectedFiles)+3)
		addArgs = append(addArgs, "add", "-A", "--")
		addArgs = append(addArgs, selectedFiles...)
		if _, stderr, addErr := runGitWithTimeout(ctx, gitActionTimeout, root, "", addArgs...); addErr != nil {
			return "", "", "", errors.New(firstNonEmptyGitErr(stderr, "", addErr))
		}
	} else if stageAll || !summary.HasStaged {
		if _, stderr, addErr := runGitWithTimeout(ctx, gitActionTimeout, root, "", "add", "-A"); addErr != nil {
			return "", "", "", errors.New(firstNonEmptyGitErr(stderr, "", addErr))
		}
	}

	if _, _, qErr := runGitWithTimeout(ctx, 4*time.Second, root, "", "diff", "--cached", "--quiet"); qErr == nil {
		return "", "", "", errors.New("no staged changes to commit")
	}
	stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, msg+"\n", "commit", "-F", "-")
	if err != nil {
		return "", "", "", errors.New(firstNonEmptyGitErr(stderr, stdout, err))
	}
	shaOut, _, _ := runGitWithTimeout(ctx, 2*time.Second, root, "", "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(shaOut), branch, msg, nil
}

const maxWorkspaceScriptFileBytes = 128 << 10

func detectNodeScriptRunner(dir string) string {
	switch {
	case gitFileExistsRegular(filepath.Join(dir, "pnpm-lock.yaml")):
		return "pnpm run"
	case gitFileExistsRegular(filepath.Join(dir, "bun.lockb")) || gitFileExistsRegular(filepath.Join(dir, "bun.lock")):
		return "bun run"
	case gitFileExistsRegular(filepath.Join(dir, "yarn.lock")):
		return "yarn"
	default:
		return "npm run"
	}
}

func gitFileExistsRegular(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func readBoundedConfigFile(path string) ([]byte, bool) {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > maxWorkspaceScriptFileBytes {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return data, true
}

// DiscoverWorkspaceFileScripts inspects t3.json and package.json in dir without spawning subprocesses.
func DiscoverWorkspaceFileScripts(dir string) []FSFileScriptItem {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	var out []FSFileScriptItem
	const maxDiscovered = 24

	// 1. t3.json
	if raw, ok := readBoundedConfigFile(filepath.Join(dir, "t3.json")); ok {
		var parsed struct {
			Scripts json.RawMessage `json:"scripts"`
		}
		if json.Unmarshal(raw, &parsed) == nil && len(parsed.Scripts) > 0 {
			var listForm []struct {
				Name    string `json:"name"`
				Command string `json:"command"`
				Icon    string `json:"icon"`
			}
			if json.Unmarshal(parsed.Scripts, &listForm) == nil && len(listForm) > 0 {
				for _, item := range listForm {
					name := strings.TrimSpace(item.Name)
					cmd := strings.TrimSpace(item.Command)
					if name == "" || cmd == "" {
						continue
					}
					icon := strings.TrimSpace(item.Icon)
					if icon == "" {
						icon = agentsvc.InferProjectScriptIcon(name, cmd)
					} else {
						icon = agentsvc.NormalizeProjectScriptIcon(icon)
					}
					out = append(out, FSFileScriptItem{
						Name:    name,
						Command: cmd,
						Icon:    icon,
						Source:  "t3.json",
					})
					if len(out) >= maxDiscovered {
						return out
					}
				}
			} else {
				var mapForm map[string]string
				if json.Unmarshal(parsed.Scripts, &mapForm) == nil && len(mapForm) > 0 {
					keys := make([]string, 0, len(mapForm))
					for k := range mapForm {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					for _, k := range keys {
						name := strings.TrimSpace(k)
						cmd := strings.TrimSpace(mapForm[k])
						if name == "" || cmd == "" {
							continue
						}
						out = append(out, FSFileScriptItem{
							Name:    name,
							Command: cmd,
							Icon:    agentsvc.InferProjectScriptIcon(name, cmd),
							Source:  "t3.json",
						})
						if len(out) >= maxDiscovered {
							return out
						}
					}
				}
			}
		}
	}

	// 2. package.json
	if raw, ok := readBoundedConfigFile(filepath.Join(dir, "package.json")); ok {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(raw, &pkg) == nil && len(pkg.Scripts) > 0 {
			runner := detectNodeScriptRunner(dir)
			keys := make([]string, 0, len(pkg.Scripts))
			for k := range pkg.Scripts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				name := strings.TrimSpace(k)
				rawCmd := strings.TrimSpace(pkg.Scripts[k])
				if name == "" || rawCmd == "" {
					continue
				}
				runCmd := runner + " " + name
				out = append(out, FSFileScriptItem{
					Name:    name,
					Command: runCmd,
					Icon:    agentsvc.InferProjectScriptIcon(name, rawCmd),
					Source:  "package.json",
				})
				if len(out) >= maxDiscovered {
					return out
				}
			}
		}
	}

	return out
}

// GitPullRequests queries GitHub CLI (gh) on demand for repository pull requests and active branch PR.
func GitPullRequests(ctx context.Context, workspacePath string) (FSGitPullRequestsOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, workspacePath)
	if !ok {
		return FSGitPullRequestsOutput{IsRepo: false}, nil
	}
	ghBin, err := exec.LookPath("gh")
	if err != nil {
		return FSGitPullRequestsOutput{IsRepo: true, Available: false}, nil
	}
	hasRemote, _ := detectGitRemote(ctx, root)
	if !hasRemote {
		return FSGitPullRequestsOutput{IsRepo: true, Available: false}, nil
	}
	curOut, _, _ := runGitWithTimeout(ctx, 2*time.Second, root, "", "branch", "--show-current")
	currentBranch := strings.TrimSpace(curOut)

	ghCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ghCtx, ghBin,
		"pr", "list",
		"--limit", "20",
		"--state", "all",
		"--json", "number,title,state,isDraft,url,headRefName,baseRefName,author,updatedAt,additions,deletions,body",
	)
	hideCmdWindow(cmd)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GIT_TERMINAL_PROMPT=0")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return FSGitPullRequestsOutput{IsRepo: true, Available: false}, nil
	}

	var rawItems []struct {
		Number      int    `json:"number"`
		Title       string `json:"title"`
		State       string `json:"state"`
		IsDraft     bool   `json:"isDraft"`
		URL         string `json:"url"`
		HeadRefName string `json:"headRefName"`
		BaseRefName string `json:"baseRefName"`
		UpdatedAt   string `json:"updatedAt"`
		Additions   int    `json:"additions"`
		Deletions   int    `json:"deletions"`
		Body        string `json:"body"`
		Author      struct {
			Login string `json:"login"`
		} `json:"author"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &rawItems); err != nil {
		return FSGitPullRequestsOutput{IsRepo: true, Available: false}, nil
	}

	items := make([]FSGitPullRequestItem, 0, len(rawItems))
	var currentPR *FSGitPullRequestItem
	for _, r := range rawItems {
		body := r.Body
		if len(body) > 4096 {
			body = body[:4096]
		}
		item := FSGitPullRequestItem{
			Number:      r.Number,
			Title:       strings.TrimSpace(r.Title),
			State:       strings.ToUpper(strings.TrimSpace(r.State)),
			IsDraft:     r.IsDraft,
			URL:         strings.TrimSpace(r.URL),
			HeadRefName: strings.TrimSpace(r.HeadRefName),
			BaseRefName: strings.TrimSpace(r.BaseRefName),
			Author:      strings.TrimSpace(r.Author.Login),
			UpdatedAt:   strings.TrimSpace(r.UpdatedAt),
			Additions:   r.Additions,
			Deletions:   r.Deletions,
			Body:        body,
		}
		items = append(items, item)
		if currentBranch != "" && item.HeadRefName == currentBranch {
			if currentPR == nil || (currentPR.State != "OPEN" && item.State == "OPEN") {
				cp := item
				currentPR = &cp
			}
		}
	}

	return FSGitPullRequestsOutput{
		IsRepo:       true,
		Available:    true,
		CurrentPR:    currentPR,
		PullRequests: items,
	}, nil
}
