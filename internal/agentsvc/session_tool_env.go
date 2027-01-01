//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"maps"
	"sort"
	"strings"

	"kong/internal/agentproto"
)

// buildCodexThreadConfigWithShellEnv serializes reasoning effort, MCP config,
// optional Tier 1 AI proxy model provider config, and per-session shell env
// into Codex thread config JSON.
func buildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken string, shellEnv map[string]string) json.RawMessage {
	cfg := make(map[string]any, 4)
	if eff := strings.TrimSpace(effort); eff != "" {
		cfg["model_reasoning_effort"] = eff
	}
	if ep := strings.TrimSpace(mcpEndpoint); ep != "" && strings.TrimSpace(mcpToken) != "" {
		tok := strings.TrimSpace(mcpToken)
		directTools := agentproto.CtrlMCPDirectToolNames()
		cfg["mcp_servers"] = map[string]any{
			"kong-ctrlmcp": map[string]any{
				"url":              ep,
				"tool_timeout_sec": 3900,
				"disabled_tools":   directTools,
				"http_headers": map[string]string{
					"Authorization":               "Bearer " + tok,
					"X-Kong-Exclude-Direct-Tools": "1",
				},
			},
			"kong-ctrlmcp-direct": map[string]any{
				"url":              ep,
				"tool_timeout_sec": 3900,
				"enabled_tools":    directTools,
				"omit_tools_from":  []string{"code_mode", "deferred"},
				"http_headers": map[string]string{
					"Authorization":       "Bearer " + tok,
					"X-Kong-Direct-Tools": "1",
				},
			},
		}
	}
	if len(shellEnv) > 0 {
		if proxyBase := strings.TrimSpace(shellEnv["KONG_AI_PROXY_BASE_URL"]); proxyBase != "" {
			if proxyTok := strings.TrimSpace(shellEnv["KONG_AI_PROXY_TOKEN"]); proxyTok != "" {
				cfg["model_provider"] = "kong_ai_proxy"
				cfg["model_providers"] = map[string]any{
					"kong_ai_proxy": map[string]any{
						"name":     "Kong Remote Model Proxy",
						"base_url": strings.TrimRight(proxyBase, "/") + "/v1",
						"wire_api": "responses",
						"http_headers": map[string]string{
							"Authorization": "Bearer " + proxyTok,
						},
					},
				}
			}
		}
		set := make(map[string]string, len(shellEnv))
		for k, v := range shellEnv {
			set[k] = v
		}
		cfg["shell_environment_policy"] = map[string]any{"set": set}
	}
	if len(cfg) == 0 {
		return nil
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil
	}
	return b
}

// sessionToolEnvironment resolves the environment overrides for one session.
func (s *Service) sessionToolEnvironment(sessionID string) map[string]string {
	sid := strings.TrimSpace(sessionID)
	out := make(map[string]string, 12)
	if sid != "" {
		out["KONG_SESSION_ID"] = sid
		session, proj, ok := s.store.FindSessionAny(sid)
		if !ok {
			session, proj, ok = s.folderUser(sid)
		}
		if ok {
			if strings.TrimSpace(proj.RootPath) != "" {
				out["KONG_PROJECT_ID"] = proj.ID
				out["KONG_PROJECT_ROOT"] = s.resolveSessionCwd(session, proj)
			}
			for k, v := range s.resolveSessionExtraEnv(context.Background(), session, session.UserSelection) {
				out[k] = v
			}
		}
	}
	if s.stateDir != "" {
		out["KONG_STATE_DIR"] = s.stateDir
	}
	if s.endpoints.socketPath != "" {
		out["KONG_SERVER_SOCK"] = s.endpoints.socketPath
	}
	if s.endpoints.endpoint != "" {
		out["KONG_SERVER"] = s.endpoints.endpoint
	}
	if lock := s.StepLock(sid); lock != nil {
		maps.Copy(out, lock.Env())
	}
	return out
}

func (s *Service) sessionToolConfig(sessionID string) (map[string]string, string) {
	out := s.sessionToolEnvironment(sessionID)
	s.addCodexResourceMarker(out, strings.TrimSpace(sessionID))
	if len(out) == 0 {
		return nil, ""
	}
	keys := make([]string, 0, len(out))
	for k := range out {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(out[k])
		b.WriteByte(0)
	}
	b.WriteString(s.borrowedProject(strings.TrimSpace(sessionID)).Signature())
	return out, b.String()
}
