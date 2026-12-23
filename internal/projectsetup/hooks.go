package projectsetup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"kong/internal/kongproto"
)

// Hook is one hook as the project wrote it.
type Hook struct {
	Event   string
	Matcher string
	Handler map[string]any
}

// started are the fields that say what a hook starts. They stay on the
// project's computer.
var started = []string{"command", "commandWindows", "command_windows", "args", "shell", "url", "headers", "allowedEnvVars", "env", "cwd"}

// ID names the hook by what it says, so both computers find the same hook, and
// a hook that was changed since is not run in its place.
func (h Hook) ID() string {
	raw, _ := json.Marshal([]any{h.Event, h.Matcher, h.Handler})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func (h Hook) kind() string {
	if kind := text(h.Handler, "type"); kind != "" {
		return kind
	}
	return "command"
}

// Program tells that the hook starts a program or calls an address.
func (h Hook) Program() bool { return h.kind() == "command" || h.kind() == "http" }

// Wire is the hook as the chat's computer sees it.
func (h Hook) Wire() kongproto.ProjectHook {
	out := kongproto.ProjectHook{ID: h.ID(), Event: h.Event, Matcher: h.Matcher, Program: h.Program(), Handler: maps.Clone(h.Handler)}
	if out.Program {
		out.Shows = h.command()
		if out.Shows == "" {
			out.Shows = text(h.Handler, "url")
		}
		if args := texts(h.Handler, "args"); len(args) > 0 {
			out.Shows += " " + strings.Join(args, " ")
		}
		for _, field := range started {
			delete(out.Handler, field)
		}
	}
	return out
}

// HooksIn reads the hooks of a settings file, a hooks file, or the head of a
// skill: a list of groups for each event, each with a matcher and its hooks.
func HooksIn(raw any) []Hook {
	events, _ := plain(raw).(map[string]any)
	var out []Hook
	delete(events, "")
	for _, event := range slices.Sorted(maps.Keys(events)) {
		groups, _ := events[event].([]any)
		for _, g := range groups {
			group, _ := g.(map[string]any)
			handlers, _ := group["hooks"].([]any)
			for _, one := range handlers {
				if handler, ok := one.(map[string]any); ok && len(handler) > 0 {
					out = append(out, Hook{Event: event, Matcher: text(group, "matcher"), Handler: handler})
				}
			}
		}
	}
	return out
}

// plain turns what a TOML, YAML or JSON reader made into the same few types.
func plain(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func text(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

func texts(m map[string]any, key string) []string {
	list, _ := m[key].([]any)
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func textMap(m map[string]any, key string) map[string]string {
	in, _ := m[key].(map[string]any)
	out := make(map[string]string, len(in))
	for k, v := range in {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
