//go:build !ios && !android

package acp

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/kilingzhang/acp-sdk-go/protocol"

	"kong/internal/agentsvc"
)

// openCodeSettingsEnv holds settings that OpenCode reads after all others.
const openCodeSettingsEnv = "OPENCODE_CONFIG_CONTENT"

// projectSettings are the settings of a project on another computer, for
// OpenCode, which does not find their file in the folder it works in
// (docs/specs/chat-home.md, 6.4). What the user set in the same place counts
// more.
func projectSettings(backend string, env []string, project *agentsvc.BorrowedProject) string {
	if backend != BackendOpenCode || project == nil || len(project.Setup.Settings) == 0 {
		return ""
	}
	if len(env) == 0 {
		env = os.Environ()
	}
	own := ""
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, openCodeSettingsEnv+"="); ok {
			own = value
		}
	}
	all := maps.Clone(project.Setup.Settings)
	if own != "" {
		var users map[string]json.RawMessage
		if json.Unmarshal([]byte(own), &users) != nil {
			return ""
		}
		maps.Copy(all, users)
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return ""
	}
	return string(raw)
}

// projectServersLocked are the tool servers of a project on another computer.
func (s *Session) projectServersLocked() []any {
	servers := []any{}
	for _, one := range s.project.Servers() {
		if strings.EqualFold(one.Name, "kong") {
			continue
		}
		if one.URL == "" {
			env := []MCPServerEnvVar{}
			for _, name := range slices.Sorted(maps.Keys(one.Env)) {
				env = append(env, MCPServerEnvVar{Name: name, Value: one.Env[name]})
			}
			servers = append(servers, MCPServerStdio{Type: "stdio", Name: one.Name, Command: one.Command, Args: one.Args, Env: env})
			continue
		}
		if s.client == nil || !s.client.SupportsHTTPMCP() {
			continue
		}
		server, _ := protocol.BuildHTTPMCPServer(one.Name, one.URL, "")
		headers := []map[string]string{}
		for _, name := range slices.Sorted(maps.Keys(one.Headers)) {
			headers = append(headers, map[string]string{"name": name, "value": one.Headers[name]})
		}
		server["headers"] = headers
		servers = append(servers, server)
	}
	return servers
}
