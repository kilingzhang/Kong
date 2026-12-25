//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	claudeSDK "github.com/kilingzhang/claude-sdk-go/claude"
	"github.com/kilingzhang/claude-sdk-go/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// This file gives Claude Code what a project on another computer sets up for it
// (docs/specs/chat-home.md, section 6).

// localOnlyTools run commands or search files on this computer. With the
// project on another one, Kong's workspace tools do that there.
var localOnlyTools = []string{"Bash", "PowerShell", "Monitor", "Grep", "Glob"}

const (
	projectRulesHook = "kong-project-rules"
	// projectServersWait is how long a start waits for the tool servers of
	// the project. A slower one joins the conversation later.
	projectServersWait = 15 * time.Second
)

// settingsDir is the folder whose `.claude` settings count for the agent. The
// folder of a borrowed project does not show them: they came with the project.
func (s *Session) settingsDir() string {
	if s.attachedWorkspace {
		return ""
	}
	return s.cwd
}

// borrowedSettings are the project's settings for `--settings`.
func (s *Session) borrowedSettings() map[string]any {
	if s.project == nil {
		return nil
	}
	out := s.project.Settings()
	if hooks := s.project.Hooks(); hooks != nil {
		out["hooks"] = hooks
	}
	if s.project.Setup.HooksOff {
		out["disableAllHooks"] = true
	}
	// A skill's own commands would run on this computer while it loads.
	out["disableSkillShellExecution"] = true
	return out
}

// borrowedServers are the tool servers of the project, as `mcp_set_servers` has
// them.
func (s *Session) borrowedServers() map[string]any {
	out := make(map[string]any)
	for _, one := range s.project.Servers() {
		if strings.EqualFold(one.Name, "kong") {
			continue
		}
		server := maps.Clone(one.Options)
		if server == nil {
			server = make(map[string]any)
		}
		switch {
		case one.URL == "":
			server["type"], server["command"], server["args"], server["env"] = "stdio", one.Command, one.Args, one.Env
		case one.SSE:
			server["type"], server["url"] = "sse", one.URL
		default:
			server["type"], server["url"] = "http", one.URL
		}
		if len(one.Headers) > 0 {
			server["headers"] = one.Headers
		}
		out[one.Name] = server
	}
	return out
}

// addBorrowedServers connects the project's tool servers next to Kong's own.
func (s *Session) addBorrowedServers(ctx context.Context, proc *claudeSDK.Session, own map[string]any) {
	all := s.borrowedServers()
	if len(all) == 0 {
		return
	}
	maps.Copy(all, own)
	done := make(chan struct{})
	go func() {
		defer close(done)
		longer, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		failed, err := proc.SetMCPServersWithErrors(longer, all)
		if err != nil && proc.Alive() {
			failed = append(failed, err.Error())
		}
		if len(failed) > 0 {
			s.emitEvent(agentproto.SessionEvent{
				Type: "warning", SessionID: s.sessionID, ThreadID: s.NativeThreadID(),
				Text: "Tool servers of the project that did not start: " + strings.Join(failed, ", "),
			})
		}
	}()
	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(projectServersWait):
	}
}

// ruleHooks has Claude ask Kong about each call of a workspace tool, so what the
// project's rules say about its own shell counts for those as well.
func (s *Session) ruleHooks() map[string]any {
	if s.project == nil || s.project.Setup.Settings["permissions"] == nil {
		return nil
	}
	return map[string]any{"PreToolUse": []any{map[string]any{
		"matcher":         "mcp__kong__workspace_exec|mcp__kong__workspace_git|mcp__kong__workspace_search",
		"hookCallbackIds": []string{projectRulesHook},
		"onFailure":       "block",
	}}}
}

// answerControlRequest answers what Claude asks Kong apart from permissions.
func (s *Session) answerControlRequest(_ context.Context, env protocol.ControlRequestEnvelope) (map[string]any, error) {
	var req struct {
		Subtype    string `json:"subtype"`
		CallbackID string `json:"callback_id"`
		Input      struct {
			ToolName  string         `json:"tool_name"`
			ToolInput map[string]any `json:"tool_input"`
		} `json:"input"`
	}
	if json.Unmarshal(env.Request, &req) != nil || req.Subtype != protocol.ControlSubtypeHookCallback || req.CallbackID != projectRulesHook {
		return map[string]any{"continue": true}, nil
	}
	decision, rule := s.project.Decide(req.Input.ToolName, req.Input.ToolInput)
	if decision == "" {
		return map[string]any{}, nil
	}
	reason := "The project's permission rules allow it."
	if rule != "" {
		reason = fmt.Sprintf("The project's permission rule %q says so.", rule)
	}
	return map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       decision,
		"permissionDecisionReason": reason,
	}}, nil
}

// kongToolsAllowed are the Kong tools that run without a question: all but
// those that do on the project's computer what Claude's own shell does here.
func (s *Session) kongToolsAllowed() []string {
	if s.project == nil {
		return []string{"mcp__kong__*"}
	}
	var out []string
	for _, name := range s.kongTools {
		if name != agentproto.CtrlMCPToolWorkspaceExec && name != agentproto.CtrlMCPToolWorkspaceGit {
			out = append(out, "mcp__kong__"+name)
		}
	}
	return out
}

// runsWithoutAsking tells that Kong lets a call of one of its own tools run.
// Claude asks about those that kongToolsAllowed leaves out.
func (s *Session) runsWithoutAsking(tool string, input map[string]any, bypass bool) bool {
	if s.project == nil || !agentsvc.OwnTool(tool) {
		return false
	}
	call, ok := s.project.Call(tool, input)
	if !ok {
		return true
	}
	if decision, _ := s.project.Decide(tool, input); decision == "ask" || decision == "deny" {
		return false
	}
	return bypass || call.OnlyLooks()
}

func toolNames(tools []agentproto.ToolDescriptor) []string {
	out := make([]string, len(tools))
	for i, tool := range tools {
		out[i] = tool.Name
	}
	return out
}
