//go:build !ios && !android

package pi

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"kong/internal/agentsvc"
)

// Pi has no tool that reaches the project's computer, so a small extension
// connects Kong's tools and the project's tool servers, and Pi's own shell and
// search are off (docs/specs/chat-home.md, section 6).

//go:embed kong_extension.js
var kongExtension []byte

const (
	// kongServer is the name Pi knows Kong's tools by.
	kongServer = "kong"
	// serversEnv holds the tool servers for the extension.
	serversEnv = "KONG_PI_SERVERS"
	// ownTools are the tools of Pi that run programs or read a whole project.
	ownTools = "bash,powershell,grep,find"
	// callTimeout is in seconds. Pi gives up after one minute by itself.
	callTimeout = 3900
)

var notInServerName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// addProject makes spec start Pi for a project on another computer.
func (d *Driver) addProject(spec *SpawnSpec, cfg agentsvc.ProviderSessionConfig) error {
	if cfg.Project == nil {
		return nil
	}
	if d.svc == nil || d.svc.StateDir() == "" {
		return errors.New("Kong has no folder to keep its Pi extension in")
	}
	file := filepath.Join(d.svc.StateDir(), "pi", "kong_extension.js")
	if err := keepExtension(file); err != nil {
		return err
	}
	raw, err := json.Marshal(projectServers(cfg))
	if err != nil {
		return err
	}
	// Pi asks once for each folder whether to use what it brings. The answer is
	// on the project's computer.
	trust := "--no-approve"
	if cfg.Project.Setup.Trusted {
		trust = "--approve"
	}
	spec.Args = append(spec.Args, "--extension", file, "--exclude-tools", ownTools, trust)
	spec.Env = agentsvc.ReplaceOrSetEnv(spec.Env, serversEnv, string(raw))
	return nil
}

func keepExtension(file string) error {
	if have, err := os.ReadFile(file); err == nil && bytes.Equal(have, kongExtension) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, kongExtension, 0o600)
}

// projectServers are Kong's tools and the project's tool servers the way Pi's
// mcp.json names them.
func projectServers(cfg agentsvc.ProviderSessionConfig) map[string]any {
	servers := make(map[string]any)
	for _, one := range cfg.Project.Servers() {
		server := map[string]any{}
		maps.Copy(server, one.Options)
		if one.URL != "" {
			if one.SSE {
				continue
			}
			server["url"], server["headers"] = one.URL, literals(one.Headers)
		} else {
			server["command"], server["args"], server["env"] = one.Command, one.Args, literals(one.Env)
		}
		servers[notInServerName.ReplaceAllString(one.Name, "_")] = server
	}
	delete(servers, kongServer)
	if endpoint := strings.TrimSpace(cfg.MCPEndpointURL); endpoint != "" {
		servers[kongServer] = map[string]any{
			"url":     endpoint,
			"headers": literals(map[string]string{"Authorization": "Bearer " + strings.TrimSpace(cfg.MCPBearerToken)}),
			"timeout": callTimeout,
			// Pi sees these like tools of its own, and finds the others by itself.
			"toolExposure": map[string]string{"workspace_*": "direct"},
		}
	}
	return servers
}

// literals keeps Pi from running a value that starts with "!" as a command, and
// from putting its own variables into one.
func literals(values map[string]string) map[string]string {
	out := make(map[string]string, len(values))
	for name, value := range values {
		value = strings.ReplaceAll(value, "$", "$$")
		if strings.HasPrefix(value, "!") {
			value = "$" + value
		}
		out[name] = value
	}
	return out
}
