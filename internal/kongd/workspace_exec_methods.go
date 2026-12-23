//go:build !ios && !android

package kongd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/mountpath"
	"kong/internal/wsfs"
	"kong/internal/wsfsclient"
)

const (
	defaultWorkspaceSearchMax = 200
	hardWorkspaceSearchMax    = 1000
	defaultWorkspaceGitLimit  = 30
)

func (s *Server) registerWorkspaceExecMethods() {
	s.RegisterMethod("workspace.exec", s.handleWorkspaceExec)
	s.RegisterMethod("workspace.search", s.handleWorkspaceSearch)
	s.RegisterMethod("workspace.git", s.handleWorkspaceGit)
	s.RegisterMethod("workspace.capability", s.handleWorkspaceCapability)
}

func (s *Server) authorizeWorkspaceAction(ctx context.Context, p kongproto.Principal, auth kongproto.WSFSAuth, minWriteSeq uint64, requireWrite bool) (*wsfs.Lease, *kongproto.APIError) {
	if !isYourDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "workspace operation is only for your devices")
	}
	store, apiErr := s.wsfsStore()
	if apiErr != nil {
		return nil, apiErr
	}
	lease, err := store.WaitWriteSeq(ctx, auth.AttachmentID, auth.CapabilityToken, minWriteSeq)
	if err != nil {
		return nil, mapWSFSError(err)
	}
	if requireWrite && lease.ReadOnly() {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "workspace lease is read-only")
	}
	return lease, nil
}

// resolveRunnerPathToHost translates either a relative workspace path or a
// Runner mount path (starting with mountRoot) into a validated Host path inside lease.
func resolveRunnerPathToHost(lease *wsfs.Lease, rootAlias, rawPath, mountRoot string) (string, error) {
	p := strings.TrimSpace(rawPath)
	mr := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(mountRoot), `\`, "/"), "/")
	if mr != "" && p != "" {
		pSlash := strings.ReplaceAll(p, `\`, "/")
		if pSlash == mr {
			p = "."
		} else if strings.HasPrefix(pSlash, mr+"/") {
			p = strings.TrimPrefix(pSlash, mr+"/")
		}
	}
	// A folder shared from outside the workspace shows inside the mount.
	if rootAlias == "" && strings.HasPrefix(strings.ReplaceAll(p, `\`, "/"), wsfsclient.VirtualExtraDir+"/") {
		rootAlias, p, _ = wsfsclient.ParseVirtualPath(p)
	}
	return lease.ResolveHostPath(rootAlias, p)
}

func (s *Server) handleWorkspaceExec(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.WorkspaceExecInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	// Under a loan that only reads, a command that only looks may run. The
	// variables are the project's: the chat's computer takes none from the
	// agent then.
	looks := len(in.Argv) == 0 && agentsvc.SafeCommand(runtime.GOOS, in.Command)
	lease, apiErr := s.authorizeWorkspaceAction(ctx, p, in.WSFSAuth, in.MinWriteSeq, !looks)
	if apiErr != nil {
		return nil, apiErr
	}

	hostCwd, err := resolveRunnerPathToHost(lease, "", in.Cwd, in.MountRoot)
	if err != nil {
		return nil, mapWSFSError(err)
	}
	extras := lease.SharedRoots()
	toHost := mountpath.ToHost(in.MountRoot, lease.RootPath, extras)
	toMount := mountpath.ToMount(in.MountRoot, lease.RootPath, extras)
	cmd := toHost.Text(in.Command)
	argv := mountpath.Value(toHost, in.Argv)
	env := mountpath.Value(toHost, in.Env)

	var rawExec kongproto.RemoteExecInput
	if len(argv) > 0 {
		rawExec = kongproto.RemoteExecInput{
			Command:        argv,
			Cwd:            hostCwd,
			Env:            env,
			TimeoutMs:      in.TimeoutMs,
			MaxOutputBytes: in.MaxBytes,
		}
	} else {
		cmd, env = withLinesBefore(cmd, env, in.Before)
		rawExec = kongproto.RemoteExecInput{
			Command:        []string{cmd},
			Shell:          kongproto.RemoteExecDefaultShell,
			Cwd:            hostCwd,
			Env:            env,
			TimeoutMs:      in.TimeoutMs,
			MaxOutputBytes: in.MaxBytes,
		}
	}
	resolved, err := rawExec.Resolve(kongproto.RemoteExecSessionDefaultOutputBytes)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}

	var execOut kongproto.RemoteExecOutput
	var execErr *kongproto.APIError
	started := time.Now()
	changed, gen, _ := lease.CaptureChangesDuring(func() error {
		execOut, execErr = s.runRemoteExecHere(ctx, newRemoteExecCaller(p, lease.Attachment.SessionID), resolved)
		if execErr != nil {
			return execErr
		}
		return nil
	})
	if execErr != nil {
		return nil, execErr
	}

	durationMs := execOut.DurationMs
	if durationMs <= 0 {
		durationMs = time.Since(started).Milliseconds()
	}
	return kongproto.WorkspaceExecOutput{
		ExitCode:     execOut.ExitCode,
		Stdout:       toMount.Text(execOut.Stdout),
		Stderr:       toMount.Text(execOut.Stderr),
		Output:       toMount.Text(execOut.Stdout + execOut.Stderr),
		TimedOut:     execOut.TimedOut,
		Truncated:    execOut.Truncated,
		DurationMs:   durationMs,
		WorkspaceGen: gen,
		ChangedPaths: changed,
	}, nil
}

var exportLine = regexp.MustCompile(`(?m)^\s*export\s+([A-Za-z_][A-Za-z0-9_]*)=(.*?)\s*$`)

// withLinesBefore runs the shell lines that hooks of the project left before a
// command. They are written for a Unix shell, so on Windows only the variables
// they set count.
func withLinesBefore(command string, env map[string]string, lines string) (string, map[string]string) {
	if lines == "" {
		return command, env
	}
	if runtime.GOOS != "windows" {
		return lines + "\n" + command, env
	}
	out := make(map[string]string)
	for _, line := range exportLine.FindAllStringSubmatch(lines, -1) {
		value := strings.Trim(line[2], `"'`)
		if !strings.HasPrefix(line[2], "'") {
			value = os.Expand(value, func(name string) string {
				if known, ok := out[name]; ok {
					return known
				}
				return os.Getenv(name)
			})
		}
		out[line[1]] = value
	}
	maps.Copy(out, env)
	return command, out
}

func (s *Server) handleWorkspaceSearch(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.WorkspaceSearchInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	lease, apiErr := s.authorizeWorkspaceAction(ctx, p, in.WSFSAuth, in.MinWriteSeq, false)
	if apiErr != nil {
		return nil, apiErr
	}

	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" {
		kind = "content"
	}
	searchDir, err := resolveRunnerPathToHost(lease, in.RootAlias, in.Path, in.MountRoot)
	if err != nil {
		return nil, mapWSFSError(err)
	}
	maxResults := in.MaxResults
	if maxResults <= 0 {
		maxResults = defaultWorkspaceSearchMax
	}
	if maxResults > hardWorkspaceSearchMax {
		maxResults = hardWorkspaceSearchMax
	}

	var matches []kongproto.WorkspaceSearchMatch
	var truncated bool
	var engine string

	switch kind {
	case "files":
		matches, truncated, engine, err = searchFilesOnHost(ctx, searchDir, in.RootAlias, in.Query, in.Glob, maxResults)
	case "content":
		matches, truncated, engine, err = searchContentOnHost(ctx, hostSearchRequest{
			baseDir:    searchDir,
			rootAlias:  in.RootAlias,
			query:      in.Query,
			glob:       in.Glob,
			ignoreCase: in.IgnoreCase,
			useRegex:   in.Regex,
			maxResults: maxResults,
		})
	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, fmt.Sprintf("unsupported workspace.search kind %q", in.Kind))
	}
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	_, gen, _ := lease.CaptureChangesDuring(func() error { return nil })
	return kongproto.WorkspaceSearchOutput{
		Matches:      matches,
		Truncated:    truncated,
		Engine:       engine,
		WorkspaceGen: gen,
	}, nil
}

type hostSearchRequest struct {
	baseDir    string
	rootAlias  string
	query      string
	glob       string
	ignoreCase bool
	useRegex   bool
	maxResults int
}

func searchContentOnHost(ctx context.Context, req hostSearchRequest) ([]kongproto.WorkspaceSearchMatch, bool, string, error) {
	if strings.TrimSpace(req.query) == "" {
		return nil, false, "", fmt.Errorf("query is required for content search")
	}
	if rgBin, err := exec.LookPath("rg"); err == nil {
		args := []string{"--json", "--no-heading"}
		if req.ignoreCase {
			args = append(args, "-i")
		}
		if !req.useRegex {
			args = append(args, "-F")
		}
		if g := strings.TrimSpace(req.glob); g != "" {
			args = append(args, "--glob", g)
		}
		args = append(args, "--", req.query, ".")
		cmd := exec.CommandContext(ctx, rgBin, args...)
		cmd.Dir = req.baseDir
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		_ = cmd.Run()

		var matches []kongproto.WorkspaceSearchMatch
		sc := bufio.NewScanner(&stdout)
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		truncated := false
		for sc.Scan() {
			var lineObj struct {
				Type string `json:"type"`
				Data struct {
					Path struct {
						Text string `json:"text"`
					} `json:"path"`
					Lines struct {
						Text string `json:"text"`
					} `json:"lines"`
					LineNumber int `json:"line_number"`
					Submatches []struct {
						Start int `json:"start"`
					} `json:"submatches"`
				} `json:"data"`
			}
			if json.Unmarshal(sc.Bytes(), &lineObj) != nil || lineObj.Type != "match" {
				continue
			}
			col := 0
			if len(lineObj.Data.Submatches) > 0 {
				col = lineObj.Data.Submatches[0].Start + 1
			}
			relPath := strings.TrimPrefix(filepath.ToSlash(lineObj.Data.Path.Text), "./")
			matches = append(matches, kongproto.WorkspaceSearchMatch{
				RootAlias: req.rootAlias,
				Path:      relPath,
				Line:      lineObj.Data.LineNumber,
				Column:    col,
				Text:      strings.TrimRight(lineObj.Data.Lines.Text, "\r\n"),
			})
			if len(matches) >= req.maxResults {
				truncated = true
				break
			}
		}
		return matches, truncated, "rg", nil
	}

	// Pure-Go fallback when rg is unavailable on host.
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

	var matches []kongproto.WorkspaceSearchMatch
	truncated := false
	_ = filepath.WalkDir(req.baseDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		rel, rErr := filepath.Rel(req.baseDir, p)
		if rErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if req.glob != "" {
			if ok, _ := filepath.Match(req.glob, d.Name()); !ok {
				if okFull, _ := filepath.Match(req.glob, relSlash); !okFull {
					return nil
				}
			}
		}
		info, iErr := d.Info()
		if iErr != nil || info.Size() > 2<<20 {
			return nil
		}
		raw, rErr := execReadTextFile(p)
		if rErr != nil {
			return nil
		}
		lines := strings.Split(string(raw), "\n")
		for idx, line := range lines {
			if loc := re.FindStringIndex(line); loc != nil {
				matches = append(matches, kongproto.WorkspaceSearchMatch{
					RootAlias: req.rootAlias,
					Path:      relSlash,
					Line:      idx + 1,
					Column:    loc[0] + 1,
					Text:      strings.TrimRight(line, "\r"),
				})
				if len(matches) >= req.maxResults {
					truncated = true
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	return matches, truncated, "go", nil
}

func searchFilesOnHost(ctx context.Context, baseDir, rootAlias, query, glob string, maxResults int) ([]kongproto.WorkspaceSearchMatch, bool, string, error) {
	if fdBin, err := exec.LookPath("fd"); err == nil {
		args := []string{"--type", "f"}
		if g := strings.TrimSpace(glob); g != "" {
			args = append(args, "--glob", g)
		}
		if q := strings.TrimSpace(query); q != "" {
			args = append(args, q)
		}
		args = append(args, ".")
		cmd := exec.CommandContext(ctx, fdBin, args...)
		cmd.Dir = baseDir
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		_ = cmd.Run()

		var matches []kongproto.WorkspaceSearchMatch
		sc := bufio.NewScanner(&stdout)
		truncated := false
		for sc.Scan() {
			relPath := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(sc.Text())), "./")
			if relPath == "" {
				continue
			}
			matches = append(matches, kongproto.WorkspaceSearchMatch{
				RootAlias: rootAlias,
				Path:      relPath,
			})
			if len(matches) >= maxResults {
				truncated = true
				break
			}
		}
		return matches, truncated, "fd", nil
	}

	var matches []kongproto.WorkspaceSearchMatch
	truncated := false
	qLower := strings.ToLower(strings.TrimSpace(query))
	_ = filepath.WalkDir(baseDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(baseDir, p)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if glob != "" {
			if ok, _ := filepath.Match(glob, d.Name()); !ok {
				if okFull, _ := filepath.Match(glob, relSlash); !okFull {
					return nil
				}
			}
		}
		if qLower != "" && !strings.Contains(strings.ToLower(relSlash), qLower) {
			return nil
		}
		matches = append(matches, kongproto.WorkspaceSearchMatch{
			RootAlias: rootAlias,
			Path:      relSlash,
		})
		if len(matches) >= maxResults {
			truncated = true
			return fs.SkipAll
		}
		return nil
	})
	return matches, truncated, "go", nil
}

func execReadTextFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, 2<<20)
	n, _ := f.Read(buf)
	data := buf[:n]
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, fmt.Errorf("binary file")
	}
	return data, nil
}

func (s *Server) handleWorkspaceGit(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.WorkspaceGitInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	isWrite := action == "stage" || action == "commit" || action == "checkout"
	lease, apiErr := s.authorizeWorkspaceAction(ctx, p, in.WSFSAuth, in.MinWriteSeq, isWrite)
	if apiErr != nil {
		return nil, apiErr
	}

	// Git takes files of the workspace by their paths below it, and the rest as
	// the runner wrote them.
	in.File = workspaceRelative(in.File, in.MountRoot)
	for i := range in.Paths {
		in.Paths[i] = workspaceRelative(in.Paths[i], in.MountRoot)
	}
	in.Message = mountpath.ToHost(in.MountRoot, lease.RootPath, lease.SharedRoots()).Text(in.Message)

	var result any
	changed, gen, runErr := lease.CaptureChangesDuring(func() error {
		switch action {
		case "status":
			out, err := runGitCommand(ctx, lease.RootPath, "status", "--porcelain=v1", "-b")
			if err != nil {
				return err
			}
			result = map[string]any{"output": out}
		case "summary":
			out, err := GitSummary(ctx, lease.RootPath, in.BaseRef)
			if err != nil {
				return err
			}
			result = out
		case "diff":
			out, err := GitDiff(ctx, kongrpc.FSGitDiffInput{
				Path:             lease.RootPath,
				File:             in.File,
				BaseRef:          in.BaseRef,
				IncludeUntracked: true,
			})
			if err != nil {
				return err
			}
			result = out
		case "branches":
			out, err := GitBranches(ctx, lease.RootPath)
			if err != nil {
				return err
			}
			result = out
		case "log":
			limit := in.Limit
			if limit <= 0 || limit > 100 {
				limit = defaultWorkspaceGitLimit
			}
			out, err := runGitCommand(ctx, lease.RootPath, "log", "-n", strconv.Itoa(limit), "--oneline")
			if err != nil {
				return err
			}
			result = map[string]any{"output": out}
		case "stage":
			args := []string{"add"}
			if len(in.Paths) > 0 {
				args = append(args, "--")
				args = append(args, in.Paths...)
			} else {
				args = append(args, "-A")
			}
			out, err := runGitCommand(ctx, lease.RootPath, args...)
			if err != nil {
				return err
			}
			result = map[string]any{"output": out}
		case "commit":
			out, err := GitAction(ctx, kongrpc.FSGitActionInput{
				Path:    lease.RootPath,
				Action:  "commit",
				Message: in.Message,
				Files:   in.Paths,
			}, nil)
			if err != nil {
				return err
			}
			result = out
		case "checkout":
			out, err := GitCheckout(ctx, kongrpc.FSGitCheckoutInput{
				Path:   lease.RootPath,
				Branch: in.Branch,
				Create: in.Create,
			})
			if err != nil {
				return err
			}
			result = out
		default:
			return fmt.Errorf("unsupported workspace.git action %q", in.Action)
		}
		return nil
	})
	if runErr != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, runErr.Error())
	}
	return kongproto.WorkspaceGitOutput{
		Action:       action,
		Result:       result,
		WorkspaceGen: gen,
		ChangedPaths: changed,
	}, nil
}

// workspaceRelative is file relative to the workspace when the runner named it
// inside its mount.
func workspaceRelative(file, mountRoot string) string {
	slashed := func(p string) string {
		return strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"), "/")
	}
	mount := slashed(mountRoot)
	rest, ok := strings.CutPrefix(slashed(file), mount)
	switch {
	case mount == "" || !ok || rest != "" && rest[0] != '/':
		return file
	case rest == "":
		return "."
	}
	return rest[1:]
}

func runGitCommand(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", msg)
	}
	return stdout.String(), nil
}

func (s *Server) handleWorkspaceCapability(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.WorkspaceCapabilityInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	lease, apiErr := s.authorizeWorkspaceAction(ctx, p, in.WSFSAuth, in.MinWriteSeq, false)
	if apiErr != nil {
		return nil, apiErr
	}
	name := strings.TrimSpace(in.Name)
	if !ctrlmcp.LentFolderTool(name) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, fmt.Sprintf("capability %q cannot be invoked via workspace.capability", name))
	}
	if s.sched == nil || s.sched.Gateway == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "control gateway unavailable")
	}
	extras := lease.SharedRoots()
	toMount := mountpath.ToMount(in.MountRoot, lease.RootPath, extras)
	args := mountpath.Value(mountpath.ToHost(in.MountRoot, lease.RootPath, extras), json.RawMessage(in.Args))
	resJSON, err := s.sched.Gateway.CallTool(ctx, lease.Attachment.SessionID, name, args)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, toMount.Text(err.Error()))
	}
	resJSON = mountpath.Value(toMount, json.RawMessage(resJSON))
	var parsed any
	if json.Unmarshal(resJSON, &parsed) == nil {
		return parsed, nil
	}
	return json.RawMessage(resJSON), nil
}
