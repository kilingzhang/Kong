//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// An agent that works in the folder of another computer runs commands with
// Kong's workspace tools. What its project says about commands names the tools
// the agent has of its own. This file tells which of those a call stands for
// (docs/specs/chat-home.md, 6.2 and 6.4).

// ProjectCall is a tool call as the agent makes it on one computer.
type ProjectCall struct {
	Tool  string // "Bash", "Grep" or "Glob"
	Input map[string]any
	// Cwd is where the command runs, when the call says so.
	Cwd string
	// OS is that of the computer the command runs on.
	OS string
	// looks marks a call of the Git tool that only reads.
	looks bool
}

// OnlyLooks tells that the call changes nothing.
func (c ProjectCall) OnlyLooks() bool {
	return c.looks || c.Tool != "Bash" || SafeCommand(c.OS, c.Command())
}

// Command is the shell command of the call.
func (c ProjectCall) Command() string {
	command, _ := c.Input["command"].(string)
	return command
}

// kongTool is the name Kong has for a tool that an agent names, or "".
func kongTool(name string) string {
	server, tool, ok := strings.Cut(strings.TrimPrefix(name, "mcp__"), "__")
	if !ok || !strings.HasPrefix(name, "mcp__") || server != "kong" && !strings.HasPrefix(server, "kong-ctrlmcp") && !strings.HasPrefix(server, "kong_ctrlmcp") {
		return ""
	}
	return tool
}

// ProjectCallOf reads a call of one of the workspace tools.
func ProjectCallOf(tool string, input map[string]any) (ProjectCall, bool) {
	textOf := func(key string) string {
		s, _ := input[key].(string)
		return strings.TrimSpace(s)
	}
	set := func(out map[string]any, key, value string) {
		if value != "" {
			out[key] = value
		}
	}
	switch kongTool(tool) {
	case agentproto.CtrlMCPToolWorkspaceExec:
		command := textOf("command")
		if argv, _ := input["argv"].([]any); len(argv) > 0 {
			var words []string
			for _, one := range argv {
				word, _ := one.(string)
				words = append(words, shellWord(word))
			}
			command = strings.Join(words, " ")
		}
		env, _ := input["env"].(map[string]any)
		for _, name := range slices.Backward(slices.Sorted(maps.Keys(env))) {
			value, _ := env[name].(string)
			command = name + "=" + shellWord(value) + " " + command
		}
		out := map[string]any{"command": command}
		if ms, ok := input["timeout_ms"]; ok {
			out["timeout"] = ms
		}
		return ProjectCall{Tool: "Bash", Input: out, Cwd: textOf("cwd")}, true
	case agentproto.CtrlMCPToolWorkspaceGit:
		looks := slices.Contains([]string{"status", "diff", "summary", "branches", "log"}, textOf("action"))
		return ProjectCall{Tool: "Bash", Input: map[string]any{"command": gitCommand(input)}, looks: looks}, true
	case agentproto.CtrlMCPToolWorkspaceSearch:
		out := map[string]any{"pattern": textOf("query")}
		set(out, "path", textOf("path"))
		if textOf("kind") == "files" {
			return ProjectCall{Tool: "Glob", Input: out}, true
		}
		out["output_mode"] = "content"
		set(out, "glob", textOf("glob"))
		if on, _ := input["ignore_case"].(bool); on {
			out["-i"] = true
		}
		return ProjectCall{Tool: "Grep", Input: out}, true
	}
	return ProjectCall{}, false
}

// gitCommand is what a call of the Git tool runs.
func gitCommand(input map[string]any) string {
	textOf := func(key string) string {
		s, _ := input[key].(string)
		return strings.TrimSpace(s)
	}
	words := []string{"git"}
	add := func(more ...string) {
		for _, word := range more {
			if word != "" {
				words = append(words, shellWord(word))
			}
		}
	}
	switch action := textOf("action"); action {
	case "summary":
		add("diff", "--stat", textOf("base_ref"))
	case "branches":
		add("branch", "--list")
	case "diff":
		add("diff", textOf("base_ref"))
		if file := textOf("file"); file != "" {
			add("--", file)
		}
	case "stage":
		add("add")
		paths, _ := input["paths"].([]any)
		if len(paths) == 0 {
			add("-A")
		} else {
			add("--")
		}
		for _, one := range paths {
			file, _ := one.(string)
			add(file)
		}
	case "commit":
		add("commit", "-m", textOf("message"))
	case "checkout":
		add("checkout")
		if on, _ := input["create"].(bool); on {
			add("-b")
		}
		add(textOf("branch"))
	default:
		add(action)
	}
	return strings.Join(words, " ")
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellWord quotes s for a shell if it has to be.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var betweenCommands = regexp.MustCompile("[;|&\\n(){}`]+")

// commandParts are the commands a shell command is made of, without the
// variables set in front of them. ok is false when they are only a guess.
func commandParts(goos, command string) (parts []string, ok bool) {
	command = unwrapShellWrapper(strings.TrimSpace(command))
	segments, ok := splitShellSegments(command)
	// Quotes and escapes mean something else to the shell of Windows.
	if !ok || goos == "windows" && strings.ContainsAny(command, `'^`) {
		segments, ok = betweenCommands.Split(command, -1), false
	}
	for _, segment := range segments {
		segment = strings.TrimSpace(segment)
		for {
			word, rest, more := strings.Cut(segment, " ")
			if !more || !isShellEnvAssignment(word) || strings.ContainsAny(word, `"'`) {
				break
			}
			segment = strings.TrimSpace(rest)
		}
		if segment != "" {
			parts = append(parts, segment)
		}
	}
	return parts, ok
}

// commandRule matches the part of a permission rule between its brackets, such
// as "npm run *" or "git push:*", with a command.
func commandRule(rule, command string) bool {
	rule = strings.TrimSpace(rule)
	if rule == "" || rule == "*" {
		return true
	}
	if prefix, ok := strings.CutSuffix(rule, ":*"); ok {
		rest, found := strings.CutPrefix(command, prefix)
		return found && (rest == "" || rest[0] == ' ')
	}
	pieces := strings.Split(rule, "*")
	for i := range pieces {
		pieces[i] = regexp.QuoteMeta(pieces[i])
	}
	pattern := strings.Join(pieces, `(?s:.*)`)
	if start, ok := strings.CutSuffix(pattern, ` (?s:.*)`); ok && strings.Count(rule, "*") == 1 {
		// "git push *" is also "git push" alone.
		pattern = start + `(?: (?s:.*))?`
	}
	matched, _ := regexp.MatchString("^"+pattern+"$", command)
	return matched
}

// splitRule takes a permission rule such as "Bash(npm test)" apart.
func splitRule(rule string) (tool, about string) {
	tool, about, ok := strings.Cut(strings.TrimSpace(rule), "(")
	if !ok {
		return tool, ""
	}
	return tool, strings.TrimSuffix(about, ")")
}

// Matches tells whether a permission rule of the project, or the condition of
// a hook, is about this call. unsure is what counts when the command is too
// involved to tell.
func (c ProjectCall) Matches(rule string, unsure bool) bool {
	tool, about := splitRule(rule)
	if tool != c.Tool {
		return false
	}
	if about == "" || c.Tool != "Bash" {
		return true
	}
	parts, ok := commandParts(c.OS, c.Command())
	if !ok && unsure {
		return true
	}
	return slices.ContainsFunc(append(parts, c.Command()), func(part string) bool { return commandRule(about, part) })
}

// allowed tells whether the rules let every part of the command run.
func (c ProjectCall) allowed(rules []string) bool {
	about := make([]string, 0, len(rules))
	for _, rule := range rules {
		if tool, what := splitRule(rule); tool == c.Tool {
			about = append(about, what)
		}
	}
	if len(about) == 0 {
		return false
	}
	if c.Tool != "Bash" {
		return true
	}
	parts, ok := commandParts(c.OS, c.Command())
	if !ok || len(parts) == 0 {
		return slices.ContainsFunc(about, func(rule string) bool { return rule == "" || rule == "*" })
	}
	for _, part := range parts {
		// A rule allows a command, not what the command writes over.
		_, onlyRuns := parseReadOnlySegmentArgs(part)
		if !slices.ContainsFunc(about, func(rule string) bool {
			return commandRule(rule, part) && (onlyRuns || rule == "" || rule == "*")
		}) && !SafeCommand(c.OS, part) {
			return false
		}
	}
	return true
}

// ProjectRules are the permission rules of a project.
type ProjectRules struct {
	Allow, Ask, Deny []string
}

// ProjectRulesOf reads the rules from the settings of a project.
func ProjectRulesOf(settings map[string]json.RawMessage) ProjectRules {
	var out ProjectRules
	_ = json.Unmarshal(settings["permissions"], &out)
	return out
}

// Decide says what the rules of the project make of a call: "deny", "ask",
// "allow", or "" when they say nothing. rule is the one that decided.
func (r ProjectRules) Decide(c ProjectCall) (decision, rule string) {
	for _, one := range r.Deny {
		if c.Matches(one, false) {
			return "deny", one
		}
	}
	for _, one := range r.Ask {
		if c.Matches(one, true) {
			return "ask", one
		}
	}
	if c.allowed(r.Allow) {
		return "allow", ""
	}
	return "", ""
}

// safeCommands only look, whatever they are told.
var safeCommands = []string{
	"[", "basename", "cat", "cd", "cmp", "cut", "df", "diff", "dirname", "du", "echo", "egrep", "false", "fgrep",
	"grep", "head", "ls", "pwd", "readlink", "realpath", "stat", "tail", "test", "tr", "true", "wc", "which",
}

var safeGit = []string{"blame", "cat-file", "describe", "diff", "log", "ls-files", "ls-tree", "merge-base", "rev-list", "rev-parse", "shortlog", "show", "status"}

// SafeCommand tells that a command changes nothing and starts nothing else, so
// it may run without a question and under a loan that only reads. goos is that
// of the computer the command runs on.
func SafeCommand(goos, command string) bool {
	if goos == "windows" && strings.ContainsAny(command, `'^%`) {
		return false
	}
	segments, ok := splitShellSegments(strings.TrimSpace(command))
	if !ok || len(segments) == 0 {
		return false
	}
	for _, segment := range segments {
		if strings.TrimSpace(segment) == "" {
			continue
		}
		if first, _, _ := strings.Cut(strings.TrimSpace(segment), " "); isShellEnvAssignment(first) {
			return false
		}
		words, ok := parseReadOnlySegmentArgs(segment)
		if !ok || len(words) == 0 {
			return false
		}
		if words[0] != "git" {
			if !slices.Contains(safeCommands, words[0]) {
				return false
			}
			continue
		}
		// Where Git looks, and that it does not page, changes nothing.
		for len(words) > 2 && (words[1] == "-C" || words[1] == "--no-pager") {
			drop := 1
			if words[1] == "-C" {
				drop = 2
			}
			words = append([]string{"git"}, words[1+drop:]...)
		}
		if listsBranches(words) {
			continue
		}
		if len(words) < 2 || !slices.Contains(safeGit, words[1]) || slices.ContainsFunc(words[2:], func(word string) bool {
			return strings.HasPrefix(word, "--output") || word == "--ext-diff" || word == "--textconv" || strings.HasPrefix(word, "-O")
		}) {
			return false
		}
	}
	return true
}

// listsBranches reports a "git branch" that only lists. Any other word may name
// a branch to make, move or delete.
func listsBranches(words []string) bool {
	return len(words) >= 2 && words[1] == "branch" && !slices.ContainsFunc(words[2:], func(word string) bool {
		return !slices.Contains([]string{"-a", "--all", "-r", "--remotes", "-v", "-vv", "-av", "-avv", "-rv", "--list", "--show-current", "--no-color"}, word)
	})
}

// atMount rewrites a rule about files, whose path starts at the project, to one
// that starts at the folder where the project is mounted.
func atMount(rule, mountRoot string) string {
	tool, about := splitRule(rule)
	if about == "" || !slices.Contains([]string{"Read", "Edit", "Write", "MultiEdit", "NotebookEdit"}, tool) ||
		!strings.HasPrefix(about, "/") || strings.HasPrefix(about, "//") {
		return rule
	}
	root := filepath.ToSlash(mountRoot)
	if drive, rest, ok := strings.Cut(root, ":"); ok && len(drive) == 1 {
		root = "/" + strings.ToLower(drive) + rest
	}
	return tool + "(/" + path.Join(root, about) + ")"
}

// AllowProjectCall applies the rules of the project to a call of one of the
// workspace tools. Claude is told of them itself and applies them before it
// makes the call.
func (s *Service) AllowProjectCall(ctx context.Context, sessionID, tool string, args json.RawMessage) error {
	p := s.borrowedProject(sessionID)
	if p == nil || p.Engine == agentproto.EngineClaude {
		return nil
	}
	var input map[string]any
	_ = json.Unmarshal(args, &input)
	call, _ := p.Call("mcp__kong__"+tool, input)
	decision, rule := p.Decide("mcp__kong__"+tool, input)
	if decision == "deny" {
		return fmt.Errorf("The project's permission rule %q does not allow this.", rule)
	}
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if decision != "ask" || !ok || sess.RuntimeModeFor("") == agentproto.RuntimeModeFullAccess {
		return nil
	}
	yes, err := s.WaitPendingRequest(ctx, agentproto.PendingRequest{
		Kind:      agentproto.PendingRequestCommandExecution,
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
		Command:   firstNonEmptyString(call.Command(), tool+" "+string(args)),
		Cwd:       firstNonEmptyString(call.Cwd, p.MountRoot),
		Reason:    fmt.Sprintf("The project's permission rule %q asks for this.", rule),
	}, false, func(dec agentproto.RequestDecision) (any, string, error) {
		switch strings.ToLower(strings.TrimSpace(dec.Action)) {
		case "accept", "acceptforsession", "allow":
			return true, "accepted", nil
		}
		return false, "declined", nil
	})
	if err != nil {
		return err
	}
	if yes != true {
		return errors.New("The user declined this command.")
	}
	return nil
}
