//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/mountpath"
	"kong/internal/projectsetup"
	"kong/internal/wsfs"
)

// The hooks and tool servers of a project run on the computer that holds it,
// also when the agent runs on another one (docs/specs/chat-home.md, section 6).
// This file is the project's side.

const (
	hookSeconds  = 600
	hookMaxBytes = 1 << 20
)

func (s *Server) registerProjectProgramMethods() {
	s.RegisterMethod("workspace.setup", s.handleProjectSetup)
	s.RegisterMethod("workspace.hook", s.handleProjectHook)
	s.RegisterMethod("session.hook", s.handleSessionHook)
}

// lentProject is the project of a lent folder, and its folder as each of the
// two computers writes it.
type lentProject struct {
	projectsetup.Project
	lease           *wsfs.Lease
	toHost, toMount *mountpath.Rewriter
}

func (s *Server) lentProject(ctx context.Context, p kongproto.Principal, auth kongproto.WSFSAuth, minWriteSeq uint64, mountRoot string) (lentProject, *kongproto.APIError) {
	// The project chose what runs, not the agent, so this goes on under a
	// lease that only reads.
	lease, apiErr := s.authorizeWorkspaceAction(ctx, p, auth, minWriteSeq, false)
	if apiErr != nil {
		return lentProject{}, apiErr
	}
	return s.projectOfLease(ctx, lease, mountRoot), nil
}

func (s *Server) projectOfLease(ctx context.Context, lease *wsfs.Lease, mountRoot string) lentProject {
	home, _ := os.UserHomeDir()
	extras := lease.SharedRoots()
	return lentProject{
		Project: projectsetup.Project{Root: lease.RootPath, Home: home, Env: s.remoteExecBaseEnv(ctx)},
		lease:   lease,
		toHost:  mountpath.ToHost(mountRoot, lease.RootPath, extras),
		toMount: mountpath.ToMount(mountRoot, lease.RootPath, extras),
	}
}

// setup is what the project asks of an agent of engine that works in the mount.
func (p lentProject) setup(engine string) kongproto.ProjectSetup {
	out := p.Read(engine).Wire()
	// These are for commands that run here.
	env := out.Env
	out = mountpath.Value(p.toMount, out)
	out.Env = env
	out.Rules = p.toMount.Text(p.Rules(engine))
	out.Withheld = projectsetup.HeldBack(p.Root)
	return out
}

func (s *Server) handleProjectSetup(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.ProjectSetupInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	project, apiErr := s.lentProject(ctx, p, in.WSFSAuth, in.MinWriteSeq, in.MountRoot)
	if apiErr != nil {
		return nil, apiErr
	}
	return project.setup(in.Engine), nil
}

func (s *Server) handleProjectHook(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.ProjectHookInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	project, apiErr := s.lentProject(ctx, p, in.WSFSAuth, in.MinWriteSeq, in.MountRoot)
	if apiErr != nil {
		return nil, apiErr
	}
	setup := project.Read(in.Engine)
	hook, ok := setup.Hook(in.ID)
	if !ok || !hook.Program() {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "the project has changed or removed this hook since the chat started")
	}
	var event struct {
		Cwd string `json:"cwd"`
	}
	_ = json.Unmarshal([]byte(in.Input), &event)
	cwd, err := resolveRunnerPathToHost(project.lease, "", event.Cwd, in.MountRoot)
	if err != nil {
		cwd = project.Root
	}
	input := project.hookInput(in.Input)
	var out kongproto.ProjectHookOutput
	run := func() error {
		if hook.HTTP() {
			out = project.callHook(ctx, hook, input)
			return nil
		}
		out, apiErr = s.runProjectHook(ctx, newRemoteExecCaller(p, project.lease.Attachment.SessionID), hookRun{
			project: project.Project, engine: in.Engine, hook: hook, env: setup.Env, cwd: cwd, input: input,
		})
		return nil
	}
	changed, gen, _ := project.lease.CaptureChangesDuring(run)
	if apiErr != nil {
		return nil, apiErr
	}
	out.Stdout, out.Stderr = project.toMount.Text(out.Stdout), project.toMount.Text(out.Stderr)
	out.ChangedPaths, out.WorkspaceGen = changed, gen
	return out, nil
}

// handleSessionHook runs a hook for an agent on this computer, whose project is
// on another one. The Kong command that the agent starts calls it.
func (s *Server) handleSessionHook(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.SessionHookInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if !isPrincipalLocal(p) || s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "a session's hooks are only for its own computer")
	}
	out, err := s.agent.RunProjectHook(ctx, in.SessionID, in.ID, in.Input)
	if err != nil {
		return nil, mapAgentError(err)
	}
	return out, nil
}

// hookInput is what the agent wrote to a hook, with the paths of this computer.
func (p lentProject) hookInput(input string) string {
	raw := json.RawMessage(input)
	if !json.Valid(raw) {
		return p.toHost.Text(input)
	}
	raw = mountpath.Value(p.toHost, raw)
	if runtime.GOOS == "windows" {
		raw = windowsPaths(raw)
	}
	return string(raw)
}

// windowsPaths writes the paths in a hook's input with backslashes, as an agent
// on Windows does. A hook may compare one with the project's folder.
func windowsPaths(raw json.RawMessage) json.RawMessage {
	var tree any
	if json.Unmarshal(raw, &tree) != nil {
		return raw
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, one := range v {
				walk(one)
			}
		case map[string]any:
			for key, one := range v {
				path, isText := one.(string)
				if isText && len(path) > 2 && path[1] == ':' && (key == "cwd" || key == "path" || strings.HasSuffix(key, "_path")) {
					v[key] = strings.ReplaceAll(path, "/", `\`)
				} else {
					walk(one)
				}
			}
		}
	}
	walk(tree)
	if out, err := json.Marshal(tree); err == nil {
		return out
	}
	return raw
}

// leavesCommands are the events of Claude Code whose hooks may leave shell
// lines for the commands that come later.
var leavesCommands = []string{"SessionStart", "Setup", "CwdChanged", "FileChanged"}

// hookRun is one run of a hook that starts a program.
type hookRun struct {
	project projectsetup.Project
	engine  string
	hook    projectsetup.Hook
	// env is what the project sets for all its programs.
	env        map[string]string
	cwd, input string
}

func (s *Server) runProjectHook(ctx context.Context, caller remoteExecCaller, run hookRun) (kongproto.ProjectHookOutput, *kongproto.APIError) {
	env := make(map[string]string, len(run.env)+2)
	for name, value := range run.env {
		env[name] = value
	}
	left := ""
	if run.engine == agentproto.EngineClaude {
		env["CLAUDE_PROJECT_DIR"] = run.project.Root
		if slices.Contains(leavesCommands, run.hook.Event) {
			dir, err := os.MkdirTemp("", "kong-hook-")
			if err != nil {
				return kongproto.ProjectHookOutput{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
			}
			defer os.RemoveAll(dir)
			left = filepath.Join(dir, "env.sh")
			env["CLAUDE_ENV_FILE"] = left
		}
	}
	start := run.project.Start(run.engine, run.hook)
	done, apiErr := s.runRemoteExecHere(ctx, caller, kongproto.ResolvedRemoteExec{
		Command:        start.Command,
		Shell:          start.Shell,
		Cwd:            run.cwd,
		Env:            env,
		Stdin:          run.input,
		Timeout:        time.Duration(run.hook.Seconds(hookSeconds) * float64(time.Second)),
		MaxOutputBytes: hookMaxBytes,
	}, nil)
	if apiErr != nil {
		// The agent gets it as from a hook that did not start.
		if ctx.Err() != nil {
			return kongproto.ProjectHookOutput{}, apiErr
		}
		return kongproto.ProjectHookOutput{ExitCode: 1, Stderr: apiErr.Message}, nil
	}
	out := kongproto.ProjectHookOutput{ExitCode: done.ExitCode, Stdout: done.Stdout, Stderr: done.Stderr}
	if done.TimedOut {
		out.ExitCode, out.Stderr = 1, strings.TrimSpace(out.Stderr+"\nThe hook ran out of time.")
	}
	if left != "" {
		lines, _ := os.ReadFile(left)
		out.Before = strings.TrimSpace(string(lines))
	}
	return out, nil
}

// callHook sends the input to the hook's address. An answer that is not a
// success never stops the agent, as when it calls the address itself.
func (p lentProject) callHook(ctx context.Context, hook projectsetup.Hook, input string) kongproto.ProjectHookOutput {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(hook.Seconds(hookSeconds)*float64(time.Second)))
	defer cancel()
	url, headers := p.Address(hook)
	fail := func(err error) kongproto.ProjectHookOutput {
		return kongproto.ProjectHookOutput{ExitCode: 1, Stderr: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(input))
	if err != nil {
		return fail(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fail(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, hookMaxBytes))
	if err != nil && !errors.Is(err, io.EOF) {
		return fail(err)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fail(fmt.Errorf("%s answered %s", url, res.Status))
	}
	return kongproto.ProjectHookOutput{Stdout: string(body)}
}
