package projectsetup

import (
	"maps"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"kong/internal/kongproto"
)

// Server is a tool server as the project wrote it, with the values of this
// computer filled in.
type Server struct {
	Name    string
	Command []string
	Env     map[string]string
	Dir     string

	URL     string
	SSE     bool
	Headers map[string]string
	// HeadersHelper is a command that prints the headers as JSON.
	HeadersHelper string

	// Options are the agent's settings for the server.
	Options map[string]any
}

// Direct tells that the agent can reach the server from any computer: it is on
// the internet, and nothing has to run here first.
func (s Server) Direct() bool {
	u, err := url.Parse(s.URL)
	if err != nil || u.Scheme != "https" || s.HeadersHelper != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if addr, err := netip.ParseAddr(host); err == nil {
		return !addr.IsLoopback() && !addr.IsPrivate() && !addr.IsLinkLocalUnicast()
	}
	for _, suffix := range []string{"localhost", ".local", ".internal", ".lan", ".home.arpa", ".test"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return strings.Contains(host, ".")
}

// Wire is the server as the chat's computer sees it.
func (s Server) Wire() kongproto.ProjectServer {
	out := kongproto.ProjectServer{Name: s.Name, Options: s.Options}
	if s.Direct() {
		out.URL, out.SSE, out.Headers = s.URL, s.SSE, s.Headers
	}
	return out
}

// take removes the fields a server is made of from entry, so what is left are
// the agent's own settings for it.
func take(entry map[string]any, fields ...string) map[string]any {
	rest := maps.Clone(entry)
	for _, field := range fields {
		delete(rest, field)
	}
	if len(rest) == 0 {
		return nil
	}
	return rest
}

func (p Project) command(entry map[string]any) []string {
	name := text(entry, "command")
	if name == "" {
		return nil
	}
	return append([]string{name}, texts(entry, "args")...)
}

func (p Project) dir(entry map[string]any) string {
	dir := text(entry, "cwd")
	switch {
	case dir == "":
		return p.Root
	case strings.HasPrefix(dir, "~/"):
		return filepath.Join(p.Home, dir[2:])
	case filepath.IsAbs(dir):
		return dir
	}
	return filepath.Join(p.Root, dir)
}

// servers reads a map of servers by name. Entries that start nothing are left out.
func servers(all map[string]any, read func(entry map[string]any) (Server, bool)) []Server {
	var out []Server
	for _, name := range slices.Sorted(maps.Keys(all)) {
		entry, _ := all[name].(map[string]any)
		s, ok := read(entry)
		if !ok || len(s.Command) == 0 && s.URL == "" {
			continue
		}
		s.Name = name
		out = append(out, s)
	}
	return out
}

func (p Project) claudeServer(entry map[string]any) (Server, bool) {
	entry, _ = expand(entry, func(s string) string { return p.expandShell(s) }).(map[string]any)
	return Server{
		Command: p.command(entry), Env: textMap(entry, "env"), Dir: p.dir(entry),
		URL: text(entry, "url"), SSE: text(entry, "type") == "sse", Headers: textMap(entry, "headers"),
		HeadersHelper: text(entry, "headersHelper"),
		Options:       take(entry, "type", "command", "args", "env", "cwd", "url", "headers", "headersHelper"),
	}, text(entry, "type") != "ws"
}

func (p Project) codexServer(entry map[string]any) (Server, bool) {
	s := Server{
		Command: p.command(entry), Env: textMap(entry, "env"), Dir: p.dir(entry),
		URL: text(entry, "url"), Headers: textMap(entry, "http_headers"),
		Options: take(entry, "command", "args", "env", "env_vars", "cwd", "url",
			"bearer_token_env_var", "http_headers", "env_http_headers", "enabled"),
	}
	addHeader := func(name, value string) {
		if value == "" {
			return
		}
		if s.Headers == nil {
			s.Headers = make(map[string]string)
		}
		s.Headers[name] = value
	}
	for name, variable := range textMap(entry, "env_http_headers") {
		addHeader(name, p.env(variable))
	}
	if token := p.env(text(entry, "bearer_token_env_var")); token != "" {
		addHeader("Authorization", "Bearer "+token)
	}
	on, set := entry["enabled"].(bool)
	return s, on || !set
}

func (p Project) openCodeServer(entry map[string]any) (Server, bool) {
	entry, _ = expand(entry, p.expandBraces).(map[string]any)
	on, set := entry["enabled"].(bool)
	off, _ := entry["disabled"].(bool)
	return Server{
		Command: texts(entry, "command"), Env: textMap(entry, "environment"), Dir: p.dir(entry),
		URL: text(entry, "url"), Headers: textMap(entry, "headers"),
	}, (on || !set) && !off
}

func (p Project) antigravityServer(entry map[string]any) (Server, bool) {
	address := text(entry, "serverUrl")
	if address == "" {
		address = text(entry, "url")
	}
	off, _ := entry["disabled"].(bool)
	return Server{
		Command: p.command(entry), Env: textMap(entry, "env"), Dir: p.dir(entry),
		URL: address, Headers: textMap(entry, "headers"),
	}, !off
}

// expand applies fill to every text in v.
func expand(v any, fill func(string) string) any {
	switch v := v.(type) {
	case string:
		return fill(v)
	case []any:
		out := make([]any, len(v))
		for i, one := range v {
			out[i] = expand(one, fill)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, one := range v {
			out[key] = expand(one, fill)
		}
		return out
	}
	return v
}

var (
	shellVariable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:-([^}]*))?\}`)
	braceVariable = regexp.MustCompile(`\{(env|file):([^}]+)\}`)
)

// expandShell fills in ${NAME} and ${NAME:-otherwise}.
func (p Project) expandShell(s string) string {
	return shellVariable.ReplaceAllStringFunc(s, func(found string) string {
		parts := shellVariable.FindStringSubmatch(found)
		if value := p.env(parts[1]); value != "" {
			return value
		}
		if parts[2] != "" {
			return parts[3]
		}
		return found
	})
}

// expandBraces fills in {env:NAME} and {file:path}.
func (p Project) expandBraces(s string) string {
	return braceVariable.ReplaceAllStringFunc(s, func(found string) string {
		parts := braceVariable.FindStringSubmatch(found)
		if parts[1] == "env" {
			return p.env(parts[2])
		}
		file := parts[2]
		if rest, ok := strings.CutPrefix(file, "~/"); ok {
			file = filepath.Join(p.Home, rest)
		} else if !filepath.IsAbs(file) {
			file = filepath.Join(p.Root, file)
		}
		raw, _ := os.ReadFile(file)
		return strings.TrimSpace(string(raw))
	})
}
