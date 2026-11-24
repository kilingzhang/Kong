//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/agentsvc"
)

const (
	maxFSListEntries   = 2000
	defaultFSReadLimit = 256 << 10 // 256 KiB
	maxFSReadLimit     = 512 << 10 // 512 KiB (comfortably below 1 MiB MaxMessageBytes after JSON/base64)
	maxGitOutputBytes  = 384 << 10 // 384 KiB
	sqliteHeaderMagic  = "SQLite format 3\x00"
)

func resolveFSPath(raw string) (string, string, error) {
	home, _ := os.UserHomeDir()
	p := strings.TrimSpace(raw)
	if p == "" || p == "~" {
		if home == "" {
			return "", "", errors.New("cannot resolve user home directory")
		}
		return filepath.Clean(home), home, nil
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home == "" {
			return "", "", errors.New("cannot resolve user home directory")
		}
		p = filepath.Join(home, p[2:])
	}
	if !filepath.IsAbs(p) {
		return "", home, errors.New("path must be absolute or start with ~")
	}
	if strings.ContainsRune(p, '\x00') {
		return "", home, errors.New("invalid NUL byte in path")
	}
	return filepath.Clean(p), home, nil
}

func classifyFileSample(name string, sample []byte) (kind string, mime string) {
	if len(sample) >= len(sqliteHeaderMagic) && string(sample[:len(sqliteHeaderMagic)]) == sqliteHeaderMagic {
		return "sqlite", "application/vnd.sqlite3"
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".db", ".sqlite", ".sqlite3":
		if len(sample) == 0 {
			return "sqlite", "application/vnd.sqlite3"
		}
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".svg":
		if ext == ".svg" && utf8.Valid(sample) {
			return "image", "image/svg+xml"
		}
		return "image", http.DetectContentType(sample)
	case ".pdf":
		return "pdf", "application/pdf"
	}
	detected := http.DetectContentType(sample)
	if strings.HasPrefix(detected, "image/") {
		return "image", detected
	}
	if detected == "application/pdf" {
		return "pdf", detected
	}
	if bytes.IndexByte(sample, 0) < 0 && utf8.Valid(sample) {
		return "text", "text/plain; charset=utf-8"
	}
	return "binary", detected
}

func sanitizeUploadFilename(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return "attachment.bin"
	}
	var b strings.Builder
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._")
	if out == "" {
		return "attachment.bin"
	}
	if len(out) > 96 {
		ext := filepath.Ext(out)
		if len(ext) > 16 {
			ext = ext[:16]
		}
		out = out[:80] + ext
	}
	return out
}

func isHexUploadID(s string) bool {
	if len(s) < 16 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func runBoundedGit(ctx context.Context, dir string, args ...string) ([]byte, bool, error) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return nil, false, err
	}
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	fullArgs := make([]string, 0, len(args)+3)
	fullArgs = append(fullArgs, "--no-optional-locks", "-C", dir)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(runCtx, gitBin, fullArgs...)
	hideCmdWindow(cmd)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, maxGitOutputBytes+1))
	truncated := len(data) > maxGitOutputBytes
	if truncated {
		data = data[:maxGitOutputBytes]
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, readErr
	}
	if waitErr != nil && !truncated {
		return nil, false, fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), waitErr, strings.TrimSpace(stderr.String()))
	}
	return data, truncated, nil
}

func parseGitStatusPorcelain(raw string) (branch string, files map[string]string) {
	files = make(map[string]string)
	for i, line := range strings.Split(raw, "\n") {
		if line == "" {
			continue
		}
		if i == 0 && strings.HasPrefix(line, "## ") {
			hdr := strings.TrimPrefix(line, "## ")
			if idx := strings.Index(hdr, "..."); idx >= 0 {
				branch = hdr[:idx]
			} else if idx := strings.IndexByte(hdr, ' '); idx >= 0 {
				branch = hdr[:idx]
			} else {
				branch = hdr
			}
			continue
		}
		if len(line) < 4 {
			continue
		}
		xy := line[:2]
		rel := strings.TrimSpace(line[3:])
		if arrow := strings.Index(rel, " -> "); arrow >= 0 {
			rel = strings.TrimSpace(rel[arrow+4:])
		}
		rel = strings.Trim(rel, `"`)
		if rel == "" {
			continue
		}
		status := "M"
		switch {
		case xy == "??":
			status = "?"
		case strings.ContainsRune(xy, 'U'):
			status = "U"
		case strings.ContainsRune(xy, 'A'):
			status = "A"
		case strings.ContainsRune(xy, 'D'):
			status = "D"
		case strings.ContainsRune(xy, 'R'):
			status = "R"
		}
		files[filepath.ToSlash(rel)] = status
	}
	return branch, files
}

func (s *Server) registerFSMethods() {
	s.RegisterMethod("fs.list", "List directory entries on this host (supports ~ expansion and max 2000 entries).", false, func(_ context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSListInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid fs.list payload")
			}
		}
		dirPath, home, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		st, err := os.Stat(dirPath)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, NewAPIError(ErrCodeNotFound, 404, fmt.Sprintf("directory does not exist: %s", dirPath))
			}
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if !st.IsDir() {
			return nil, NewAPIError(ErrCodeBadRequest, 400, fmt.Sprintf("not a directory: %s", dirPath))
		}

		dirEntries, err := os.ReadDir(dirPath)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}

		entries := make([]FSEntry, 0, min(len(dirEntries), maxFSListEntries))
		truncated := false
		for _, de := range dirEntries {
			name := de.Name()
			if !in.IncludeHidden && strings.HasPrefix(name, ".") {
				continue
			}
			fullPath := filepath.Join(dirPath, name)
			isSym := de.Type()&os.ModeSymlink != 0
			isDir := de.IsDir()
			var size int64
			var modTime string
			if info, iErr := de.Info(); iErr == nil {
				size = info.Size()
				modTime = info.ModTime().UTC().Format(time.RFC3339)
			}
			if isSym {
				if targetInfo, tErr := os.Stat(fullPath); tErr == nil {
					isDir = targetInfo.IsDir()
					size = targetInfo.Size()
				}
			}
			if in.DirsOnly && !isDir {
				continue
			}
			if len(entries) >= maxFSListEntries {
				truncated = true
				break
			}
			entries = append(entries, FSEntry{
				Name:      name,
				Path:      fullPath,
				IsDir:     isDir,
				IsSymlink: isSym,
				Size:      size,
				ModTime:   modTime,
			})
		}

		sort.Slice(entries, func(i, j int) bool {
			if entries[i].IsDir != entries[j].IsDir {
				return entries[i].IsDir
			}
			li := strings.ToLower(entries[i].Name)
			lj := strings.ToLower(entries[j].Name)
			if li != lj {
				return li < lj
			}
			return entries[i].Name < entries[j].Name
		})

		parent := filepath.Dir(dirPath)
		if parent == dirPath {
			parent = ""
		}
		return FSListOutput{
			Path:      dirPath,
			Parent:    parent,
			HomeDir:   home,
			Entries:   entries,
			Truncated: truncated,
		}, nil
	})

	s.RegisterMethod("fs.mkdir", "Create a directory (and any missing parents) on this host.", false, func(_ context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSMkdirInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		dirPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if err := os.MkdirAll(dirPath, 0755); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return map[string]any{"path": dirPath}, nil
	})

	s.RegisterMethod("fs.stat", "Inspect file or directory metadata, symlink status, and content kind.", false, func(_ context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSStatInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}

		lst, err := os.Lstat(targetPath)
		if err != nil {
			if os.IsNotExist(err) {
				return FSStatOutput{
					Path:   targetPath,
					Name:   filepath.Base(targetPath),
					Exists: false,
					Kind:   "missing",
				}, nil
			}
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}

		out := FSStatOutput{
			Path:      targetPath,
			Name:      filepath.Base(targetPath),
			Exists:    true,
			IsSymlink: lst.Mode()&os.ModeSymlink != 0,
			Size:      lst.Size(),
			Mode:      lst.Mode().String(),
			ModTime:   lst.ModTime().UTC().Format(time.RFC3339),
		}

		st := lst
		if out.IsSymlink {
			if resolved, rErr := filepath.EvalSymlinks(targetPath); rErr == nil {
				out.RealPath = resolved
			}
			if targetSt, sErr := os.Stat(targetPath); sErr == nil {
				st = targetSt
				out.Size = st.Size()
				out.Mode = st.Mode().String()
				out.ModTime = st.ModTime().UTC().Format(time.RFC3339)
			} else {
				out.BrokenSymlink = true
				out.Kind = "missing"
				return out, nil
			}
		}

		if st.IsDir() {
			out.IsDir = true
			out.Kind = "directory"
			return out, nil
		}

		f, err := os.Open(targetPath)
		if err != nil {
			out.Kind = "binary"
			return out, nil
		}
		var sample [8192]byte
		n, _ := f.Read(sample[:])
		_ = f.Close()
		out.Kind, out.Mime = classifyFileSample(out.Name, sample[:n])
		return out, nil
	})

	s.RegisterMethod("fs.read", "Read a bounded chunk (<= 512 KiB) of a file on this host.", false, func(_ context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSReadInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		if in.Offset < 0 {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "offset must be >= 0")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}

		st, err := os.Stat(targetPath)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, NewAPIError(ErrCodeNotFound, 404, fmt.Sprintf("file does not exist: %s", targetPath))
			}
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if st.IsDir() {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "cannot fs.read a directory")
		}

		limit := in.Limit
		if limit <= 0 {
			limit = defaultFSReadLimit
		}
		if limit > maxFSReadLimit {
			limit = maxFSReadLimit
		}

		f, err := os.Open(targetPath)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		defer f.Close()

		var head [8192]byte
		hn, _ := f.ReadAt(head[:], 0)
		kind, mime := classifyFileSample(filepath.Base(targetPath), head[:hn])

		totalSize := st.Size()
		if in.Offset >= totalSize {
			return FSReadOutput{
				Path:     targetPath,
				Size:     totalSize,
				Offset:   in.Offset,
				EOF:      true,
				Encoding: "utf8",
				Kind:     kind,
				Mime:     mime,
			}, nil
		}
		if _, err := f.Seek(in.Offset, io.SeekStart); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}

		buf := make([]byte, limit+1)
		n, readErr := io.ReadFull(f, buf)
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			return nil, NewAPIError(ErrCodeInternal, 500, readErr.Error())
		}
		truncated := n > limit
		if truncated {
			n = limit
		}
		chunk := buf[:n]
		eof := !truncated && (in.Offset+int64(n) >= totalSize)

		encoding := "base64"
		content := ""
		if kind == "text" && bytes.IndexByte(chunk, 0) < 0 && utf8.Valid(chunk) {
			encoding = "utf8"
			content = string(chunk)
		} else {
			content = base64.StdEncoding.EncodeToString(chunk)
		}

		return FSReadOutput{
			Path:      targetPath,
			Size:      totalSize,
			Offset:    in.Offset,
			BytesRead: n,
			EOF:       eof,
			Truncated: truncated,
			Encoding:  encoding,
			Content:   content,
			Kind:      kind,
			Mime:      mime,
		}, nil
	})

	s.RegisterMethod("fs.git_info", "Query read-only Git branch and porcelain file statuses for a workspace path.", false, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSGitInfoInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		st, err := os.Stat(targetPath)
		if err != nil {
			return FSGitInfoOutput{IsRepo: false}, nil
		}
		dir := targetPath
		if !st.IsDir() {
			dir = filepath.Dir(targetPath)
		}
		if in.BranchOnly {
			root, branch, isRepo := resolveGitBranchFast(dir)
			return FSGitInfoOutput{
				IsRepo: isRepo,
				Root:   root,
				Branch: branch,
			}, nil
		}
		topRaw, _, err := runBoundedGit(ctx, dir, "rev-parse", "--show-toplevel")
		if err != nil {
			return FSGitInfoOutput{IsRepo: false}, nil
		}
		root := strings.TrimSpace(string(topRaw))
		if root == "" {
			return FSGitInfoOutput{IsRepo: false}, nil
		}
		porcelain, _, err := runBoundedGit(ctx, root, "status", "--porcelain=v1", "-b", "-uall")
		if err != nil {
			return FSGitInfoOutput{IsRepo: true, Root: root}, nil
		}
		branch, files := parseGitStatusPorcelain(string(porcelain))
		return FSGitInfoOutput{
			IsRepo: true,
			Root:   root,
			Branch: branch,
			Files:  files,
		}, nil
	})

	s.RegisterMethod("fs.git_diff", "Query read-only Git diff for a workspace or single file.", false, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSGitDiffInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		in.Path = targetPath
		out, err := GitDiff(ctx, in)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("fs.git_summary", "Query Git branch, ahead/behind, and changed file statistics for a workspace path.", false, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSGitSummaryInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		out, err := GitSummary(ctx, targetPath, in.BaseRef)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("fs.git_branches", "List local and remote Git branches for a workspace path.", false, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSGitBranchesInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		out, err := GitBranches(ctx, targetPath)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("fs.git_checkout", "Switch or create a Git branch in a workspace repository.", true, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSGitCheckoutInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if apiErr := s.assertCheckoutIdle(ctx, targetPath); apiErr != nil {
			return nil, apiErr
		}
		in.Path = targetPath
		out, err := GitCheckout(ctx, in)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if s.agent != nil {
			agentsvc.NewWorktreeBranchSync(s.agent).SyncWorktree(targetPath)
		}
		return out, nil
	})

	s.RegisterMethod("fs.git.checkout_pr", "Fetch and check out a GitHub pull request into a reused or new worktree.", true, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSGitCheckoutPRInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" || strings.TrimSpace(in.PRRef) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path and pr_ref are required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if sid := strings.TrimSpace(in.SessionID); sid != "" && s.agent != nil {
			if sess, _, ok := s.agent.FindSession(sid); ok && sess.HasActiveWork() {
				return nil, NewAPIError(ErrCodeConflict, 409, "cannot switch session to PR worktree while a turn is running")
			}
		}
		if !in.CreateWorktree {
			if apiErr := s.assertCheckoutIdle(ctx, targetPath); apiErr != nil {
				return nil, apiErr
			}
		} else if prNum, ok := ParsePRReference(in.PRRef); ok {
			if root, _, isRepo := findGitRepoRoot(ctx, targetPath); isRepo {
				if existingWT := mapWorktreesByBranch(ctx, root)[fmt.Sprintf("pr/%d", prNum)]; existingWT != "" {
					if apiErr := s.assertCheckoutIdle(ctx, existingWT); apiErr != nil {
						return nil, apiErr
					}
				}
			}
		}
		in.Path = targetPath
		var wtMgr agentsvc.WorktreeManager
		if s.agent != nil {
			wtMgr = s.agent.Worktrees()
		}
		out, err := GitCheckoutPR(ctx, in, wtMgr)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if sid := strings.TrimSpace(in.SessionID); sid != "" && s.agent != nil && out.WorktreePath != "" {
			wt := out.WorktreePath
			br := out.Branch
			_, _, _ = s.agent.UpdateSessionWorkspace(sid, agentsvc.SessionWorkspacePatch{
				WorktreePath: &wt,
				Branch:       &br,
			})
		}
		return out, nil
	})

	s.RegisterMethod("fs.git_action", "Execute Git commit, push, pull, fetch, commit message generation, or PR creation in a workspace repository.", true, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSGitActionInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		in.Path = targetPath
		out, err := GitAction(ctx, in, nil)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})

	s.RegisterMethod("fs.git_prs", "List GitHub pull requests for a workspace repository and identify the active branch PR.", false, func(ctx context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSGitPullRequestsInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		out, err := GitPullRequests(ctx, targetPath)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		// Opportunistically trigger worktreeOnMerge cleanup when a MERGED PR is observed.
		if s.agent != nil && out.CurrentPR != nil && strings.EqualFold(out.CurrentPR.State, "MERGED") && strings.TrimSpace(out.CurrentPR.HeadRefName) != "" {
			go func(headBranch, dir string) {
				snap := s.agent.Index()
				for _, p := range snap.Projects {
					if strings.TrimSpace(p.RootPath) != "" && (filepath.Clean(p.RootPath) == filepath.Clean(dir) || strings.HasPrefix(filepath.Clean(dir), filepath.Clean(p.RootPath)+string(filepath.Separator))) {
						agentsvc.NewWorktreeCleanupService(s.agent).OnPRMerged(context.Background(), p.ID, headBranch)
						break
					}
				}
			}(out.CurrentPR.HeadRefName, targetPath)
		}
		return out, nil
	})

	s.RegisterMethod("fs.upload_attachment", "Upload a local screenshot or attachment chunk into <StateDir>/uploads/ for remote Codex sessions.", false, func(_ context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSUploadAttachmentInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid fs.upload_attachment payload")
		}
		if in.Offset < 0 {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "offset must be >= 0")
		}
		rawBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.DataB64))
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid base64 data")
		}
		if len(rawBytes) > maxUploadChunkBytes {
			return nil, NewAPIError(ErrCodeTooLarge, 413, fmt.Sprintf("chunk exceeds %d bytes", maxUploadChunkBytes))
		}
		if in.Offset+int64(len(rawBytes)) > maxUploadTotalBytes {
			return nil, NewAPIError(ErrCodeTooLarge, 413, fmt.Sprintf("attachment exceeds %d MiB limit", maxUploadTotalBytes>>20))
		}

		uploadID := strings.TrimSpace(in.UploadID)
		if uploadID == "" {
			if in.Offset != 0 {
				return nil, NewAPIError(ErrCodeBadRequest, 400, "upload_id is required when offset > 0")
			}
			uploadID = time.Now().UTC().Format("20060102") + randomHex(12)
		} else if !isHexUploadID(uploadID) {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid upload_id")
		}

		dayBucket := uploadID[:8]
		uploadsDir := filepath.Join(s.cfg.StateDir, "uploads", dayBucket)
		if err := os.MkdirAll(uploadsDir, 0700); err != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		safeName := sanitizeUploadFilename(in.Filename)
		dstPath := filepath.Join(uploadsDir, uploadID+"-"+safeName)

		var f *os.File
		if in.Offset == 0 {
			f, err = os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		} else {
			st, stErr := os.Stat(dstPath)
			if stErr != nil {
				return nil, NewAPIError(ErrCodeNotFound, 404, "upload session not found")
			}
			if st.Size() != in.Offset {
				return nil, NewAPIError(ErrCodeConflict, 409, fmt.Sprintf("offset mismatch: expected %d, got %d", st.Size(), in.Offset))
			}
			f, err = os.OpenFile(dstPath, os.O_APPEND|os.O_WRONLY, 0600)
		}
		if err != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, err.Error())
		}
		_, writeErr := f.Write(rawBytes)
		closeErr := f.Close()
		if writeErr != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, writeErr.Error())
		}
		if closeErr != nil {
			return nil, NewAPIError(ErrCodeInternal, 500, closeErr.Error())
		}

		totalSize := in.Offset + int64(len(rawBytes))
		return FSUploadAttachmentOutput{
			UploadID:  uploadID,
			Path:      dstPath,
			Size:      totalSize,
			Completed: in.EOF,
		}, nil
	})

	s.RegisterMethod("fs.mkdir", "Create a directory (and missing parents) on the remote workspace filesystem.", true, func(_ context.Context, _ Principal, payload json.RawMessage) (any, *APIError) {
		var in FSMkdirInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "path is required")
		}
		targetPath, _, err := resolveFSPath(in.Path)
		if err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		if err := os.MkdirAll(targetPath, 0755); err != nil {
			return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
		}
		return map[string]any{"path": targetPath, "created": true}, nil
	})
}

// resolveGitBranchFast resolves the repository root and current branch directly
// from .git/HEAD without spawning git subprocesses or scanning untracked files.
func resolveGitBranchFast(startDir string) (root, branch string, isRepo bool) {
	dir := filepath.Clean(startDir)
	for range 16 {
		dotGit := filepath.Join(dir, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			gitDir := dotGit
			if !info.IsDir() {
				raw, readErr := readSmallFileHeadFS(dotGit, 4096)
				if readErr != nil {
					return "", "", false
				}
				line := strings.TrimSpace(raw)
				const prefix = "gitdir:"
				if !strings.HasPrefix(strings.ToLower(line), prefix) {
					return "", "", false
				}
				target := strings.TrimSpace(line[len(prefix):])
				if target == "" {
					return "", "", false
				}
				if !filepath.IsAbs(target) {
					target = filepath.Clean(filepath.Join(dir, target))
				}
				gitDir = target
			}
			headRaw, headErr := readSmallFileHeadFS(filepath.Join(gitDir, "HEAD"), 4096)
			if headErr != nil {
				return dir, "", true
			}
			headLine := strings.TrimSpace(headRaw)
			if strings.HasPrefix(headLine, "ref:") {
				ref := strings.TrimSpace(strings.TrimPrefix(headLine, "ref:"))
				if strings.HasPrefix(ref, "refs/heads/") {
					return dir, strings.TrimPrefix(ref, "refs/heads/"), true
				}
				if ref != "" {
					return dir, filepath.Base(ref), true
				}
				return dir, "", true
			}
			if len(headLine) >= 7 {
				return dir, headLine[:7], true
			}
			return dir, "", true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", "", false
}

func readSmallFileHeadFS(p string, limit int64) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return "", err
	}
	return string(buf), nil
}
