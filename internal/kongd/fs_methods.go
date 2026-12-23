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
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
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

// resolveFSPathForCaller resolves a path named through the file API on behalf
// of p. The local owner may name any path. Anyone else may reach only the
// folders of the daemon's state directory that hold what the user made in
// Kong. The rest of the directory is this computer's alone: kong.db there
// holds its device key and a token for every other computer, which would let
// that caller act as this one everywhere. The exceptions are a Bot's own
// notes and the folder bots work in, for one of the user's devices.
func (s *Server) resolveFSPathForCaller(p kongproto.Principal, raw string) (string, string, *kongproto.APIError) {
	target, home, err := resolveFSPath(raw)
	if err != nil {
		return "", home, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if !isPrincipalLocal(p) && s.fsPathInStateDir(target) && !(isYourDevice(p) && (s.fsPathIsBotFile(target) || s.fsPathIsBotWork(target))) {
		return "", home, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Kong's own files stay on this computer and are not available to other devices.")
	}
	return target, home, nil
}

// resolveFSReadPathForCaller is resolveFSPathForCaller for the calls that
// only read one file. The user's devices also read there what an agent made
// inside Kong's state directory, so a picture in a chat opens on all of them.
func (s *Server) resolveFSReadPathForCaller(p kongproto.Principal, raw string) (string, *kongproto.APIError) {
	target, _, apiErr := s.resolveFSPathForCaller(p, raw)
	if apiErr == nil {
		return target, nil
	}
	if isYourDevice(p) {
		if target, _, err := resolveFSPath(raw); err == nil && s.fsPathIsAgentArtifact(target) {
			return target, nil
		}
	}
	return "", apiErr
}

// fsSharedStateEntries are the top-level folders of the daemon's state
// directory that hold what the user made in Kong: attachments, pasted
// images, cards, session worktrees and Creation projects.
// The user's other devices upload to them and read them back through the
// app, so they stay open to those devices. Every other entry of the
// directory belongs to this computer alone.
var fsSharedStateEntries = map[string]bool{
	"attachments":             true,
	"cards":                   true,
	"creation":                true,
	"fake-demo-assets":        true,
	"mcpapps":                 true,
	"pasted-images":           true,
	"uploads":                 true,
	"voice-dictation":         true,
	"workshop":                true,
	"worktree-checkout-cache": true,
	"worktrees":               true,
}

// fsPathInStateDir reports whether path is the daemon's state directory or
// lies in it outside the folders other devices may reach. It compares
// directory identity from the path upward and then again with the symbolic
// links on the way resolved, so a link to the directory, or a differently
// cased spelling of it, is caught as well.
func (s *Server) fsPathInStateDir(path string) bool {
	stateStat, ok := s.fsStateStat()
	if !ok {
		return false
	}
	inside := func(target string) bool {
		entry := ""
		for dir := target; ; dir = filepath.Dir(dir) {
			if st, statErr := os.Stat(dir); statErr == nil && os.SameFile(st, stateStat) {
				// The directory itself names Kong's files. Inside it, only the
				// shared folders are open.
				return entry == "" || !fsSharedStateEntries[strings.ToLower(entry)]
			}
			entry = filepath.Base(dir)
			if parent := filepath.Dir(dir); parent == dir {
				return false
			}
		}
	}
	if inside(path) {
		return true
	}
	return inside(fsResolveSymlinks(path))
}

// fsPathIsBotFile reports whether path is one of the Markdown files a Bot
// keeps. The user opens and edits them from the Bot's page on every device. A
// link that leads anywhere else is not one.
func (s *Server) fsPathIsBotFile(path string) bool {
	is := func(target string) bool {
		dir, name := filepath.Dir(target), filepath.Base(target)
		if filepath.Base(dir) == agentproto.BotNotesDir {
			dir, name = filepath.Dir(dir), agentproto.BotNotesDir+"/"+name
		}
		bots := filepath.Dir(dir)
		return agentproto.IsBotFile(filepath.Base(dir), name) && filepath.Base(bots) == "bots" && s.fsDirIsStateDir(filepath.Dir(bots))
	}
	return is(path) && is(fsResolveSymlinks(path))
}

// fsPathIsAgentArtifact reports whether path lies in the folder an agent keeps
// for one conversation: what it screenshots, draws and writes for the user.
// Antigravity is the one harness whose home is inside the state directory
// (providers/antigravity/<instance>/antigravity-acp/brain/<conversation>).
// The logins and databases beside that folder stay private, and a link that
// leads out of it is not one.
func (s *Server) fsPathIsAgentArtifact(path string) bool {
	is := func(target string) bool {
		below := s.fsBelowStateDir(target)
		return len(below) > 6 &&
			strings.EqualFold(below[0], "providers") && strings.EqualFold(below[1], "antigravity") &&
			strings.EqualFold(below[3], "antigravity-acp") && strings.EqualFold(below[4], "brain")
	}
	return is(path) && is(fsResolveSymlinks(path))
}

// fsPathIsBotWork reports whether path is the folder bots work in, or lies in
// it, so the files a Bot names in its chat open on every device. The sealed
// logins and the browser profiles beside that folder stay private, and a link
// that leads out of it is not in it.
func (s *Server) fsPathIsBotWork(path string) bool {
	is := func(target string) bool {
		below := s.fsBelowStateDir(target)
		return len(below) >= 2 && strings.EqualFold(below[0], "bots") && strings.EqualFold(below[1], agentproto.BotWorkspaceDir)
	}
	return is(path) && is(fsResolveSymlinks(path))
}

// fsBelowStateDir returns the names on the way from the daemon's state
// directory down to path, or none when path is not inside it.
func (s *Server) fsBelowStateDir(path string) []string {
	var below []string // nearest first
	for dir := path; !s.fsDirIsStateDir(dir); {
		below = append(below, filepath.Base(dir))
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
	slices.Reverse(below)
	return below
}

// fsStateStat returns the identity of the daemon's state directory.
func (s *Server) fsStateStat() (os.FileInfo, bool) {
	stateDir := strings.TrimSpace(s.cfg.StateDir)
	if stateDir == "" {
		return nil, false
	}
	st, err := os.Stat(stateDir)
	if err != nil {
		return nil, false
	}
	return st, true
}

// fsDirIsStateDir reports whether dir is the daemon's state directory.
func (s *Server) fsDirIsStateDir(dir string) bool {
	stateStat, ok := s.fsStateStat()
	if !ok {
		return false
	}
	st, err := os.Stat(dir)
	return err == nil && os.SameFile(st, stateStat)
}

// fsResolveSymlinks resolves the symbolic links on the way to path, as far as
// the path exists.
func fsResolveSymlinks(path string) string {
	resolved, rest := path, ""
	for {
		if real, err := filepath.EvalSymlinks(resolved); err == nil {
			if rest == "" {
				return real
			}
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(resolved)
		if parent == resolved {
			return path
		}
		rest = filepath.Join(filepath.Base(resolved), rest)
		resolved = parent
	}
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
	daemonctl.HideCmdWindow(cmd)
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
	s.RegisterMethod("fs.list", s.handleFSList)
	s.RegisterMethod("fs.stat", s.handleFSStat)
	s.RegisterMethod("fs.read", s.handleFSRead)
	s.RegisterMethod("fs.search", s.handleFSSearch)
	s.RegisterMethod("fs.write", s.handleFSWrite)
	s.RegisterMethod("fs.rename", s.handleFSRename)
	s.RegisterMethod("fs.delete", s.handleFSDelete)
	s.RegisterMethod("fs.git_info", s.handleFSGitInfo)
	s.RegisterMethod("fs.git_diff", s.handleFSGitDiff)
	s.RegisterMethod("fs.git_summary", s.handleFSGitSummary)
	s.RegisterMethod("fs.git_branches", s.handleFSGitBranches)
	s.RegisterMethod("fs.git_checkout", s.handleFSGitCheckout)
	s.RegisterMethod("fs.git.checkout_pr", s.handleFSGitCheckoutPR)
	s.RegisterMethod("fs.git_action", s.handleFSGitAction)
	s.RegisterMethod("fs.git_prs", s.handleFSGitPRs)
	s.RegisterMethod("fs.mkdir", s.handleFSMkdir)
}

func (s *Server) handleFSList(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if apiErr := yourDeviceRequired(p); apiErr != nil {
		return nil, apiErr
	}
	var in kongrpc.FSListInput
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid fs.list payload")
		}
	}
	dirPath, home, apiErr := s.resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	st, err := os.Stat(dirPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("directory does not exist: %s", dirPath))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if !st.IsDir() {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, fmt.Sprintf("not a directory: %s", dirPath))
	}

	dirEntries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}

	entries := make([]kongrpc.FSEntry, 0, min(len(dirEntries), maxFSListEntries))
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
		entries = append(entries, kongrpc.FSEntry{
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
	return kongrpc.FSListOutput{
		Path:      dirPath,
		Parent:    parent,
		HomeDir:   home,
		Entries:   entries,
		Truncated: truncated,
	}, nil
}

func (s *Server) handleFSStat(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if apiErr := yourDeviceRequired(p); apiErr != nil {
		return nil, apiErr
	}
	var in kongrpc.FSStatInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, apiErr := s.resolveFSReadPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}

	lst, err := os.Lstat(targetPath)
	if err != nil {
		if isFSStatMissingErr(err) {
			return kongrpc.FSStatOutput{
				Path:   targetPath,
				Name:   filepath.Base(targetPath),
				Exists: false,
				Kind:   "missing",
			}, nil
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}

	out := kongrpc.FSStatOutput{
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
}

func (s *Server) handleFSRead(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if apiErr := yourDeviceRequired(p); apiErr != nil {
		return nil, apiErr
	}
	var in kongrpc.FSReadInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	if in.Offset < 0 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "offset must be >= 0")
	}
	targetPath, apiErr := s.resolveFSReadPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}

	st, err := os.Stat(targetPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("file does not exist: %s", targetPath))
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if st.IsDir() {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "cannot fs.read a directory")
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
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	defer f.Close()

	var head [8192]byte
	hn, _ := f.ReadAt(head[:], 0)
	kind, mime := classifyFileSample(filepath.Base(targetPath), head[:hn])

	totalSize := st.Size()
	if in.Offset >= totalSize {
		return kongrpc.FSReadOutput{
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
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}

	buf := make([]byte, limit+1)
	n, readErr := io.ReadFull(f, buf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, readErr.Error())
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

	return kongrpc.FSReadOutput{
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
}

func (s *Server) handleFSGitCheckout(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongrpc.FSGitCheckoutInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "path is required")
	}
	targetPath, _, apiErr := s.resolveFSPathForCaller(p, in.Path)
	if apiErr != nil {
		return nil, apiErr
	}
	if apiErr := s.assertCheckoutIdle(ctx, targetPath); apiErr != nil {
		return nil, apiErr
	}
	in.Path = targetPath
	out, err := GitCheckout(ctx, in)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if s.agent != nil {
		agentsvc.NewWorktreeBranchSync(s.agent).SyncWorktree(targetPath)
	}
	return out, nil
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

// isFSStatMissingErr treats non-existent path components (including ENOTDIR
// through regular files, ENAMETOOLONG, EINVAL, and ELOOP) as a missing file
// rather than HTTP 400 so markdown code-link probes can negative-cache cleanly.
func isFSStatMissingErr(err error) bool {
	return os.IsNotExist(err) ||
		errors.Is(err, syscall.ENOTDIR) ||
		errors.Is(err, syscall.ENAMETOOLONG) ||
		errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.ELOOP)
}
