//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/projectsetup"
)

// A project on another computer asks its agent here for hooks, tool servers and
// rules, as it would ask an agent there. That computer reads what it asks for
// and runs its programs. This file hands both to the agent
// (docs/specs/chat-home.md, section 6).

// BorrowedProject is what the project of a session sets up for its agent, when
// another computer holds the project.
type BorrowedProject struct {
	Setup     kongproto.ProjectSetup
	SessionID string
	ProjectID string
	Engine    string
	MountRoot string
	// OS is that of the project's computer.
	OS string

	// kong is the program the agent starts to reach the project's programs,
	// and env what that program needs to find Kong.
	kong string
	env  map[string]string
	// choices are what the user decided about the hooks.
	choices map[string]agentproto.HookChoice

	// changed tells that the project no longer has what Setup says.
	changed atomic.Bool
	mu      sync.Mutex
	// before are the shell lines each hook left for later commands.
	before map[string]string
}

type borrowedProjects struct {
	mu   sync.Mutex
	byID map[string]*BorrowedProject
}

// borrowProjectSetup gets what the project sets up for the agent that starts
// now. It came along with the folder, or the project's computer is asked. It
// returns nil for a project on this computer.
func (s *Service) borrowProjectSetup(ctx context.Context, sess agentproto.Session, engine string) (*BorrowedProject, error) {
	ask := s.attachedHooks().ProjectSetup
	if sess.ProjectHost == "" || ask == nil {
		return nil, nil
	}
	setup := s.takeProjectSetup(sess.ID, engine)
	if setup == nil {
		asked, err := ask(ctx, sess.ID, engine)
		if err != nil {
			return nil, fmt.Errorf("The settings of the project could not be read from its computer: %w", err)
		}
		setup = &asked
	}
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	out := &BorrowedProject{Setup: *setup, SessionID: sess.ID, ProjectID: sess.ProjectID, Engine: engine, MountRoot: sess.MountRoot(), kong: program, env: make(map[string]string)}
	if ref, ok := s.store.ProjectReference(sess.ProjectID); ok {
		out.choices = ref.Host.Hooks
	}
	if att := sess.AttachedWorkspace.ToWire(); att != nil {
		out.OS = att.HostOS
	}
	for name, value := range s.sessionToolEnvironment(sess.ID) {
		if strings.HasPrefix(name, "KONG_") {
			out.env[name] = value
		}
	}
	s.elsewhere.borrowed.mu.Lock()
	defer s.elsewhere.borrowed.mu.Unlock()
	if s.elsewhere.borrowed.byID == nil {
		s.elsewhere.borrowed.byID = make(map[string]*BorrowedProject)
	}
	s.elsewhere.borrowed.byID[sess.ID] = out
	return out, nil
}

// ensureBorrowedProject is for work an agent does outside a turn. The setup of
// the project is asked for unless the agent has it already.
func (s *Service) ensureBorrowedProject(ctx context.Context, sess agentproto.Session) error {
	if engine := sess.ActiveEngine(); s.BorrowedProjectOf(sess.ID, engine) == nil {
		_, err := s.borrowProjectSetup(ctx, sess, engine)
		return err
	}
	return nil
}

// BorrowedProjectOf is what engine got for a session from its project on
// another computer, or nil.
func (s *Service) BorrowedProjectOf(sessionID, engine string) *BorrowedProject {
	if p := s.borrowedProject(sessionID); p != nil && p.Engine == engine {
		return p
	}
	return nil
}

func (s *Service) borrowedProject(sessionID string) *BorrowedProject {
	s.elsewhere.borrowed.mu.Lock()
	defer s.elsewhere.borrowed.mu.Unlock()
	return s.elsewhere.borrowed.byID[sessionID]
}

func (s *Service) forgetBorrowedProject(sessionID string) {
	s.elsewhere.borrowed.mu.Lock()
	defer s.elsewhere.borrowed.mu.Unlock()
	delete(s.elsewhere.borrowed.byID, sessionID)
}

// ProjectCommandSetup is what the project of a session on another computer sets
// up for the commands its agent runs there: variables, and shell lines that run
// before each command.
func (s *Service) ProjectCommandSetup(sessionID string) (env map[string]string, before string) {
	p := s.borrowedProject(sessionID)
	if p == nil {
		return nil, ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var lines []string
	for _, h := range p.Setup.Hooks {
		if left := p.before[h.ID]; left != "" {
			lines = append(lines, left)
		}
	}
	return maps.Clone(p.Setup.Env), strings.Join(lines, "\n")
}

// Changed tells that the project no longer has the hooks the agent has.
func (p *BorrowedProject) Changed() bool { return p != nil && p.changed.Load() }

// Signature changes when the agent has to start again to have what the project
// sets up for it now.
func (p *BorrowedProject) Signature() string {
	if p == nil {
		return ""
	}
	raw, _ := json.Marshal([]any{p.Setup, p.choices})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Instructions tell the agent what it cannot see in the mounted folder.
func (p *BorrowedProject) Instructions() string {
	if p == nil {
		return ""
	}
	var parts []string
	if len(p.Setup.Withheld) > 0 {
		names := make([]string, len(p.Setup.Withheld))
		for i, name := range p.Setup.Withheld {
			names[i] = "`" + name + "`"
		}
		parts = append(parts, "These files of the project can start programs, so they exist only on the Workspace Host and are missing in your mounted folder: "+
			strings.Join(names, ", ")+". Read or change them with `workspace_exec`. The hooks and tool servers they name are already connected to you.")
	}
	if p.Setup.Rules != "" {
		parts = append(parts, "Instructions from the folders above the project:\n\n"+p.Setup.Rules)
	}
	return strings.Join(parts, "\n\n")
}

// Settings are the project's other settings, for the agent to use as they are.
func (p *BorrowedProject) Settings() map[string]any {
	out := make(map[string]any, len(p.Setup.Settings))
	for key, raw := range p.Setup.Settings {
		var value any
		if json.Unmarshal(raw, &value) == nil {
			out[key] = value
		}
	}
	if out["permissions"] == nil {
		return out
	}
	rules := ProjectRulesOf(p.Setup.Settings)
	moved := make(map[string]any)
	for name, list := range map[string][]string{"allow": rules.Allow, "ask": rules.Ask, "deny": rules.Deny} {
		for _, rule := range list {
			before, _ := moved[name].([]string)
			moved[name] = append(before, atMount(rule, p.MountRoot))
		}
	}
	out["permissions"] = moved
	return out
}

// Decide says what the project's permission rules make of a call of one of the
// workspace tools: "deny", "ask", "allow", or "" when they leave it open.
func (p *BorrowedProject) Decide(tool string, input map[string]any) (decision, rule string) {
	call, ok := p.Call(tool, input)
	if !ok {
		return "", ""
	}
	switch p.Engine {
	case agentproto.EngineClaude:
		return ProjectRulesOf(p.Setup.Settings).Decide(call)
	case agentproto.EngineOpenCode:
		return decideOpenCode(openCodeRules(p.Setup.Settings), call)
	}
	return "", ""
}

// Call reads a call of one of the workspace tools.
func (p *BorrowedProject) Call(tool string, input map[string]any) (ProjectCall, bool) {
	if p == nil {
		return ProjectCall{}, false
	}
	call, ok := ProjectCallOf(tool, input)
	call.OS = p.OS
	return call, ok
}

// OwnTool tells that tool is one of Kong's, which Kong checks by itself.
func OwnTool(tool string) bool { return kongTool(tool) != "" }

// ProjectToolServer is a tool server of the project as an agent starts it.
type ProjectToolServer struct {
	Name string
	// Command starts the Kong program that connects to the server.
	Command string
	Args    []string
	Env     map[string]string
	// URL is set instead for a server the agent reaches by itself.
	URL     string
	SSE     bool
	Headers map[string]string
	Options map[string]any
}

// Servers are the tool servers of the project.
func (p *BorrowedProject) Servers() []ProjectToolServer {
	if p == nil {
		return nil
	}
	var out []ProjectToolServer
	for _, one := range p.Setup.Servers {
		server := ProjectToolServer{Name: one.Name, URL: one.URL, SSE: one.SSE, Headers: one.Headers, Options: one.Options}
		if one.URL == "" {
			server.Command = p.kong
			server.Args = []string{"__internal", "project-server", "--session", p.SessionID, "--name", one.Name}
			server.Env = p.env
		}
		out = append(out, server)
	}
	return out
}

// Hooks are the hooks of the project as the agent's settings name them, with a
// Kong program in place of each of the project's. Codex runs only those the user
// approved.
func (p *BorrowedProject) Hooks() map[string]any {
	if p == nil || p.Setup.HooksOff {
		return nil
	}
	events := make(map[string]any)
	add := func(h kongproto.ProjectHook, matcher string, handler map[string]any) {
		group := map[string]any{"hooks": []any{handler}}
		if matcher != "" {
			group["matcher"] = matcher
		}
		before, _ := events[h.Event].([]any)
		events[h.Event] = append(before, group)
	}
	for _, h := range p.Setup.Hooks {
		if choice := p.choices[h.ID]; p.Engine == agentproto.EngineCodex && (!choice.Approved || choice.Off) {
			continue
		}
		handler := maps.Clone(h.Handler)
		if handler == nil {
			handler = make(map[string]any)
		}
		if h.Program {
			handler["type"] = "command"
			maps.Copy(handler, p.hookProgram(h.ID))
		}
		add(h, h.Matcher, handler)
		// The same hook for the tools that do on the project's computer what
		// its own tools do here. RunProjectHook checks its condition.
		if tools := p.stoodFor(h); tools != "" && h.Program {
			handler = maps.Clone(handler)
			delete(handler, "if")
			add(h, tools, handler)
		}
	}
	if len(events) == 0 {
		return nil
	}
	return events
}

// projectHookCommand is in every command that stands for a project's hook.
const projectHookCommand = " __internal project-hook --session "

// hookProgram is the command that runs a hook through Kong.
func (p *BorrowedProject) hookProgram(id string) map[string]any {
	args := projectHookCommand + p.SessionID + " --hook " + id
	if runtime.GOOS != "windows" {
		return map[string]any{"command": shellWord(p.kong) + args}
	}
	program := filepath.ToSlash(p.kong)
	if strings.Contains(program, " ") {
		program = `"` + program + `"`
	}
	if p.Engine == agentproto.EngineClaude && projectsetup.GitBash(os.Environ()) == "" {
		return map[string]any{"command": "& " + program + args, "shell": "powershell"}
	}
	return map[string]any{"command": program + args}
}

// toolEvents are the events that are about one tool call.
var toolEvents = []string{"PreToolUse", "PostToolUse", "PostToolUseFailure", "PermissionRequest", "PermissionDenied"}

// stoodFor is a matcher for the workspace tools a hook has to hear of as well,
// because it asks for the tools they stand for.
func (p *BorrowedProject) stoodFor(h kongproto.ProjectHook) string {
	if !slices.Contains(toolEvents, h.Event) {
		return ""
	}
	name := func(tool string) string {
		if p.Engine == agentproto.EngineCodex {
			return "mcp__kong_ctrlmcp__" + tool
		}
		return "mcp__kong__" + tool
	}
	var out []string
	for tool, for_ := range map[string][]string{
		agentproto.CtrlMCPToolWorkspaceExec:   {"Bash"},
		agentproto.CtrlMCPToolWorkspaceGit:    {"Bash"},
		agentproto.CtrlMCPToolWorkspaceSearch: {"Grep", "Glob"},
	} {
		wanted := slices.ContainsFunc(for_, func(own string) bool { return hookMatches(h.Matcher, own) })
		// The first group hears of it already, unless its condition names the
		// tool it does not find in the call.
		heard := hookMatches(h.Matcher, name(tool)) && h.Handler["if"] == nil
		if wanted && !heard {
			out = append(out, name(tool))
		}
	}
	slices.Sort(out)
	return strings.Join(out, "|")
}

var listMatcher = regexp.MustCompile(`^[A-Za-z0-9_|, -]*$`)

// hookMatches tells whether the matcher of a hook names tool: nothing or "*"
// for all, a list of names, or a pattern.
func hookMatches(matcher, tool string) bool {
	matcher = strings.TrimSpace(matcher)
	if matcher == "" || matcher == "*" {
		return true
	}
	if listMatcher.MatchString(matcher) {
		return slices.Contains(strings.FieldsFunc(matcher, func(r rune) bool { return strings.ContainsRune("|, ", r) }), tool)
	}
	matched, _ := regexp.MatchString(matcher, tool)
	return matched
}
