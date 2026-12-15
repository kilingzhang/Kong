//go:build !ios && !android

// Package autoreview judges what a bot wants to do before it happens: run it,
// ask the user, or stop it. It holds the judgement only. Agentsvc finds out
// what the bot wants, asks a model, and shows the card.
package autoreview

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"kong/internal/agentproto"
)

// What an action is.
const (
	KindCommand    = "command"    // a shell command
	KindFiles      = "files"      // changes to files
	KindTool       = "tool"       // a tool call
	KindPermission = "permission" // more access for the engine
)

// maxInputRunes caps the command or the tool inputs the reviewer reads.
const maxInputRunes = 20000

// Action is one thing a bot wants to do.
type Action struct {
	Kind    string
	Command string // for a command
	Cwd     string
	Tool    string // for a tool call: its name, with its server when it has one
	Inputs  string // for a tool call and a permission: what it gets, as JSON
	Files   []agentproto.FileChangeMeta
	Reason  string // what the engine or the bot says about it
	Reads   bool   // it only looks at things
	InPlace bool   // it only changes files in folders the bot works in
}

// FromRequest describes an engine's approval request. ok is false for a
// request only the user can answer, such as a question.
func FromRequest(req agentproto.PendingRequest) (a Action, ok bool) {
	a = Action{Cwd: strings.TrimSpace(req.Cwd), Reason: strings.TrimSpace(req.Reason)}
	switch req.Kind {
	case agentproto.PendingRequestUserInput:
		return Action{}, false
	case agentproto.PendingRequestCommandExecution:
		a.Kind, a.Command = KindCommand, strings.TrimSpace(req.Command)
		if req.NetworkHost != "" {
			a.Inputs = mustJSON(map[string]string{"network_host": req.NetworkHost, "protocol": req.NetworkProtocol})
		}
		_, reason, _, _ := agentproto.ClassifyApprovalRisk(req)
		a.Reads = reason == agentproto.RiskReasonReadOnly && a.Inputs == ""
	case agentproto.PendingRequestFileChange:
		a.Kind, a.Files = KindFiles, req.Changes
		if req.GrantRoot != "" {
			a.Inputs = mustJSON(map[string]string{"write_access_to": req.GrantRoot})
		}
	case agentproto.PendingRequestPermissions:
		a.Kind = KindPermission
		a.Inputs = mustJSON(map[string]any{"permissions": req.Permissions, "tool": req.ToolName, "arguments": req.ToolArguments})
	case agentproto.PendingRequestMcpElicitation:
		if len(req.ElicitationFields) > 0 || req.ElicitationURL != "" {
			// A form or a sign-in page wants something only the user has.
			return Action{}, false
		}
		fallthrough
	default:
		a.Kind, a.Tool, a.Inputs = KindTool, toolName(req), strings.TrimSpace(req.ToolArguments)
		if req.Command != "" {
			a.Command = strings.TrimSpace(req.Command)
		}
		// A tool's name is no proof that it only reads, so a.Reads stays unset.
	}
	return a, true
}

func toolName(req agentproto.PendingRequest) string {
	server := strings.TrimSpace(req.ServerName)
	if server == "" {
		server = strings.TrimSpace(req.ToolNamespace)
	}
	name := strings.TrimSpace(req.ToolName)
	switch {
	case server == "" || server == name:
		return name
	case name == "":
		return server
	}
	return server + ": " + name
}

// Key names an action, so the same one is recognized when it comes again.
func (a Action) Key() string {
	sum := sha256.Sum256([]byte(mustJSON([]any{a.Kind, a.Command, a.Cwd, a.Tool, a.Inputs, a.Files})))
	return hex.EncodeToString(sum[:])
}

// Detail is the action in one line or a few: the command, the files, or the tool.
func (a Action) Detail() string {
	switch {
	case a.Command != "":
		return a.Command
	case len(a.Files) > 0:
		paths := make([]string, 0, len(a.Files))
		for _, f := range a.Files {
			paths = append(paths, f.Path)
		}
		return strings.Join(paths, "\n")
	case a.Tool != "":
		return a.Tool
	}
	return a.Reason
}

// cut reports whether the action is too long for the reviewer to read in full.
func (a Action) cut() bool {
	size := utf8.RuneCountInString(a.Command) + utf8.RuneCountInString(a.Inputs)
	for _, f := range a.Files {
		size += utf8.RuneCountInString(f.Diff)
	}
	return size > maxInputRunes
}

// Harmless reports an action that needs no reviewer: it only looks at
// things, or changes the bot's own work. With an Ask first rule nothing is
// harmless by itself, because the rule may be about exactly this.
func (a Action) Harmless(set agentproto.BotReviewSettings) bool {
	if len(set.RulesFor(agentproto.BotReviewAskFirst)) > 0 {
		return false
	}
	return a.Reads || (a.Kind == KindFiles && a.InPlace && a.Inputs == "")
}

// FilesInside reports whether every changed file stays in one of roots, and
// out of a repository's own .git folder. Links are followed.
func FilesInside(roots []string, cwd string, files []agentproto.FileChangeMeta) bool {
	if len(files) == 0 {
		return false
	}
	real := make([]string, 0, len(roots))
	for _, r := range roots {
		if r = strings.TrimSpace(r); filepath.IsAbs(r) {
			real = append(real, resolve(r))
		}
	}
	inside := func(path string) bool {
		if path = strings.TrimSpace(path); path == "" {
			return false
		}
		if !filepath.IsAbs(path) {
			if !filepath.IsAbs(cwd) {
				return false
			}
			path = filepath.Join(cwd, path)
		}
		path = resolve(path)
		if slices.Contains(strings.Split(path, string(filepath.Separator)), ".git") {
			return false
		}
		return slices.ContainsFunc(real, func(root string) bool {
			rel, err := filepath.Rel(root, path)
			return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		})
	}
	for _, f := range files {
		if !inside(f.Path) || (f.MovePath != "" && !inside(f.MovePath)) {
			return false
		}
	}
	return true
}

// resolve follows the links in the part of path that exists.
func resolve(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for dir := path; ; {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		} else if _, lerr := os.Lstat(dir); lerr == nil {
			// A link that leads nowhere yet: a write would follow it.
			if target, rerr := os.Readlink(dir); rerr == nil {
				if !filepath.IsAbs(target) {
					target = filepath.Join(filepath.Dir(dir), target)
				}
				return filepath.Join(target, rest)
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
