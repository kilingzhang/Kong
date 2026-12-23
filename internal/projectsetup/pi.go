package projectsetup

import (
	"path/filepath"
	"regexp"
	"strings"
)

// pi reads what a project asks of Pi, which uses it only when the user trusts
// the folder.
func (p Project) pi() Setup {
	if !p.piTrusts() {
		return Setup{}
	}
	all, _ := readJSON(p.file(".pi/mcp.json"))["mcpServers"].(map[string]any)
	return Setup{Trusted: true, Servers: servers(all, p.piServer)}
}

// piTrusts reads the answers Pi keeps in the user's home folder. The one for the
// closest folder counts.
func (p Project) piTrusts() bool {
	folder := p.env("PI_CODING_AGENT_DIR")
	if rest, ok := strings.CutPrefix(folder, "~/"); ok {
		folder = filepath.Join(p.Home, rest)
	} else if folder == "" {
		folder = filepath.Join(p.Home, ".pi", "agent")
	}
	answers := readJSON(filepath.Join(folder, "trust.json"))
	root := p.Root
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	for dir := root; ; {
		for key, answer := range answers {
			if yes, ok := answer.(bool); ok && samePath(key, dir) {
				return yes
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return text(readJSON(filepath.Join(folder, "settings.json")), "defaultProjectTrust") == "always"
}

// piOptions are the settings of a tool server that start nothing.
var piOptions = []string{"description", "exposure", "protocol", "timeout", "toolExposure"}

func (p Project) piServer(entry map[string]any) (Server, bool) {
	on, set := entry["enabled"].(bool)
	s := Server{
		Command: p.command(entry), Env: textMap(entry, "env"), Dir: p.dir(entry),
		URL: text(entry, "url"), Headers: textMap(entry, "headers"),
	}
	for _, key := range piOptions {
		if value, ok := entry[key]; ok {
			if s.Options == nil {
				s.Options = make(map[string]any)
			}
			s.Options[key] = value
		}
	}
	for i, word := range s.Command {
		if rest, ok := strings.CutPrefix(word, "~/"); ok {
			s.Command[i] = filepath.Join(p.Home, rest)
		}
	}
	for _, values := range []map[string]string{s.Env, s.Headers} {
		for name, value := range values {
			// Pi gets such a value from a command. It is not run here just to
			// tell what the project has.
			if strings.HasPrefix(value, "!") {
				return Server{}, false
			}
			values[name] = p.expandDollar(value)
		}
	}
	return s, on || !set
}

var dollar = regexp.MustCompile(`\$(?:[$!]|\{[A-Za-z_][A-Za-z0-9_]*\}|[A-Za-z_][A-Za-z0-9_]*)`)

// expandDollar fills in $NAME and ${NAME}. "$$" and "$!" stand for the signs
// themselves.
func (p Project) expandDollar(s string) string {
	return dollar.ReplaceAllStringFunc(s, func(found string) string {
		if found == "$$" || found == "$!" {
			return found[1:]
		}
		return p.env(strings.Trim(found[1:], "{}"))
	})
}
