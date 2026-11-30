//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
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
	daemonctl.HideCmdWindow(cmd)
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

type parsedGitPorcelain struct {
	branch   string
	detached bool
	unborn   bool
	upstream string
	ahead    int
	behind   int
	files    []kongrpc.FSGitFileChange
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
			res.files = append(res.files, kongrpc.FSGitFileChange{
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
			res.files = append(res.files, kongrpc.FSGitFileChange{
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
			res.files = append(res.files, kongrpc.FSGitFileChange{
				Path:     filepath.ToSlash(fields[10]),
				Status:   "C",
				Staged:   true,
				Unstaged: true,
			})
		case strings.HasPrefix(tok, "? "):
			path := filepath.ToSlash(tok[2:])
			if path != "" {
				res.files = append(res.files, kongrpc.FSGitFileChange{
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
func GitSummary(ctx context.Context, workspacePath, baseRef string) (kongrpc.FSGitSummaryOutput, error) {
	cleanDir, dirErr := resolveGitWorkspaceDir(workspacePath)
	var fileScripts []kongrpc.FSFileScriptItem
	if dirErr == nil {
		fileScripts = DiscoverWorkspaceFileScripts(cleanDir)
	}
	root, _, ok := findGitRepoRoot(ctx, workspacePath)
	if !ok {
		return kongrpc.FSGitSummaryOutput{IsRepo: false, FileScripts: fileScripts}, nil
	}
	if len(fileScripts) == 0 && root != "" && root != cleanDir {
		fileScripts = DiscoverWorkspaceFileScripts(root)
	}

	porcelain, _, err := runBoundedGit(ctx, root, "status", "--porcelain=v2", "--branch", "-uall", "-z")
	if err != nil {
		return kongrpc.FSGitSummaryOutput{IsRepo: true, Root: root, FileScripts: fileScripts}, nil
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

	filesByPath := make(map[string]*kongrpc.FSGitFileChange, len(st.files))
	files := make([]kongrpc.FSGitFileChange, 0, len(st.files))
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
				fc := kongrpc.FSGitFileChange{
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

	return kongrpc.FSGitSummaryOutput{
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
func GitBranches(ctx context.Context, workspacePath string) (kongrpc.FSGitBranchesOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, workspacePath)
	if !ok {
		return kongrpc.FSGitBranchesOutput{IsRepo: false}, nil
	}
	curOut, _, _ := runGitWithTimeout(ctx, 2*time.Second, root, "", "branch", "--show-current")
	current := strings.TrimSpace(curOut)
	defaultBranch := detectGitDefaultBranch(ctx, root, current)
	wtByBranch := mapWorktreesByBranch(ctx, root)

	raw, _, err := runBoundedGit(ctx, root, "for-each-ref", "--sort=-committerdate",
		"--format=%(refname:short)%09%(HEAD)%09%(upstream:short)%09%(committerdate:unix)%09%(refname)%09%(contents:subject)",
		"refs/heads", "refs/remotes")
	if err != nil {
		return kongrpc.FSGitBranchesOutput{IsRepo: true, Root: root, Current: current}, nil
	}

	var branches []kongrpc.FSGitBranchItem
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
		branches = append(branches, kongrpc.FSGitBranchItem{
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
	return kongrpc.FSGitBranchesOutput{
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

// checkoutPR checks the checkout it will actually refresh or switch, not the caller's starting directory.
func (s *Server) checkoutPR(ctx context.Context, in kongrpc.FSGitCheckoutPRInput) (kongrpc.FSGitCheckoutPROutput, error) {
	root, _, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return kongrpc.FSGitCheckoutPROutput{}, errors.New("not a git repository")
	}
	prNum, ok := pathfmt.ParsePRReference(in.PRRef)
	if !ok {
		return kongrpc.FSGitCheckoutPROutput{}, fmt.Errorf("invalid pull request reference %q", in.PRRef)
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
			return kongrpc.FSGitCheckoutPROutput{}, fmt.Errorf("fetch PR #%d: %s", prNum, msg)
		}
	}

	// Reuse existing worktree if branch is already checked out in one.
	wtByBranch := mapWorktreesByBranch(ctx, root)
	if existingWT := wtByBranch[branch]; existingWT != "" {
		if err := s.assertCheckoutIdle(ctx, existingWT); err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, err
		}
		refreshed, err := safeRefreshWorktreeToRef(ctx, existingWT, branch, remoteRef)
		if err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, err
		}
		return kongrpc.FSGitCheckoutPROutput{
			PRNumber:     prNum,
			Branch:       branch,
			WorktreePath: existingWT,
			Reused:       true,
			Refreshed:    refreshed,
		}, nil
	}

	if !in.CreateWorktree {
		if err := s.assertCheckoutIdle(ctx, root); err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, err
		}
		if _, stderr, err := runGitWithTimeout(ctx, 20*time.Second, root, "", "checkout", "-B", branch, remoteRef); err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, fmt.Errorf("checkout PR #%d: %s", prNum, strings.TrimSpace(stderr))
		}
		return kongrpc.FSGitCheckoutPROutput{
			PRNumber:     prNum,
			Branch:       branch,
			WorktreePath: root,
		}, nil
	}

	if s.agent != nil && s.agent.Worktrees() != nil {
		lease, err := s.agent.Worktrees().Acquire(ctx, agentsvc.WorktreeAcquireOptions{
			ProjectID:         strings.TrimSpace(in.ProjectID),
			ProjectRoot:       root,
			SessionID:         strings.TrimSpace(in.SessionID),
			Origin:            agentproto.WorktreeOriginSession,
			Branch:            branch,
			BaseRef:           remoteRef,
			UseBranchHashPath: true,
		})
		if err != nil {
			return kongrpc.FSGitCheckoutPROutput{}, err
		}
		return kongrpc.FSGitCheckoutPROutput{
			PRNumber:     prNum,
			Branch:       lease.Branch,
			WorktreePath: lease.Path,
		}, nil
	}

	return kongrpc.FSGitCheckoutPROutput{}, errors.New("worktree manager is unavailable")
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
func GitCheckout(ctx context.Context, in kongrpc.FSGitCheckoutInput) (kongrpc.FSGitCheckoutOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return kongrpc.FSGitCheckoutOutput{}, errors.New("not a git repository")
	}
	branch := strings.TrimSpace(in.Branch)
	if branch == "" {
		return kongrpc.FSGitCheckoutOutput{}, errors.New("branch name is required")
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
			return kongrpc.FSGitCheckoutOutput{}, errors.New(stderr)
		}
		return kongrpc.FSGitCheckoutOutput{}, fmt.Errorf("invalid branch name: %s", branch)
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
		return kongrpc.FSGitCheckoutOutput{}, errors.New(msg)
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
	return kongrpc.FSGitCheckoutOutput{Branch: finalBranch, Output: outMsg}, nil
}

// GitDiff returns unified diff for a workspace or file, optionally against a BaseRef or synthesizing untracked files.
func GitDiff(ctx context.Context, in kongrpc.FSGitDiffInput) (kongrpc.FSGitDiffOutput, error) {
	root, targetPath, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return kongrpc.FSGitDiffOutput{IsRepo: false}, nil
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
					return kongrpc.FSGitDiffOutput{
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
		return kongrpc.FSGitDiffOutput{}, err
	}
	return kongrpc.FSGitDiffOutput{
		IsRepo:    true,
		Root:      root,
		Diff:      string(diffBytes),
		Truncated: truncated,
	}, nil
}
