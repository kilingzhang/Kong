//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// Workspace-host routed control tools exposed only to remote attached workspace sessions.
const (
	ToolWorkspaceExec   = agentproto.CtrlMCPToolWorkspaceExec
	ToolWorkspaceSearch = agentproto.CtrlMCPToolWorkspaceSearch
	ToolWorkspaceGit    = agentproto.CtrlMCPToolWorkspaceGit
)

var (
	schemaWorkspaceExec = json.RawMessage(`{"type":"object","properties":{"command":{"type":"string","description":"Shell command to execute natively on the Workspace Host (uses host OS shell)."},"argv":{"type":"array","items":{"type":"string"},"description":"Optional direct executable + argument list (skips host shell parsing when provided)."},"cwd":{"type":"string","description":"Working directory relative to workspace root or mount path (defaults to workspace root)."},"env":{"type":"object","additionalProperties":{"type":"string"},"description":"Optional extra environment variables for the command."},"timeout_ms":{"type":"integer","minimum":1000,"maximum":600000,"description":"Timeout in milliseconds."},"max_bytes":{"type":"integer","minimum":1024,"maximum":8388608,"description":"Maximum combined output bytes."}},"additionalProperties":false}`)

	schemaWorkspaceSearch = json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["content","files"],"description":"content searches file contents with ripgrep (default); files lists matching filenames with fd."},"query":{"type":"string","description":"Search query or pattern."},"root_alias":{"type":"string","description":"Optional authorized extra_root alias (or \"*\")."},"path":{"type":"string","description":"Sub-path to scope the search."},"glob":{"type":"string","description":"Optional glob filter (e.g. \"*.go\", \"*.cpp\")."},"max_results":{"type":"integer","minimum":1,"maximum":1000},"ignore_case":{"type":"boolean"},"regex":{"type":"boolean","description":"Interpret query as regular expression."}},"required":["query"],"additionalProperties":false}`)

	schemaWorkspaceGit = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["status","diff","summary","branches","log","stage","commit","checkout"],"description":"Git operation to execute directly on the Workspace Host repository."},"base_ref":{"type":"string"},"file":{"type":"string"},"paths":{"type":"array","items":{"type":"string"}},"message":{"type":"string"},"branch":{"type":"string"},"create":{"type":"boolean"},"limit":{"type":"integer","minimum":1,"maximum":100}},"required":["action"],"additionalProperties":false}`)
)

func exposeWorkspaceTool(sess *agentproto.Session) bool {
	return sess != nil && sess.BorrowsProject()
}

func resolveWorkspaceGitRisk(_ *agentproto.Session, rawArgs json.RawMessage) agentproto.CapabilityRisk {
	var in struct {
		Action string `json:"action"`
	}
	if len(rawArgs) == 0 || json.Unmarshal(rawArgs, &in) != nil {
		return agentproto.CapabilityRiskWrite
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "status", "diff", "summary", "branches", "log":
		return agentproto.CapabilityRiskRead
	default:
		return agentproto.CapabilityRiskWrite
	}
}

// resolveWorkspaceExecRisk lets a command that only looks run where a chat may
// only read, as the agent's own shell does.
func resolveWorkspaceExecRisk(sess *agentproto.Session, rawArgs json.RawMessage) agentproto.CapabilityRisk {
	var in struct {
		Command string            `json:"command"`
		Argv    []string          `json:"argv"`
		Env     map[string]string `json:"env"`
	}
	if sess == nil || json.Unmarshal(rawArgs, &in) != nil || len(in.Argv) > 0 || len(in.Env) > 0 {
		return agentproto.CapabilityRiskWrite
	}
	if att := sess.AttachedWorkspace.ToWire(); att != nil && agentsvc.SafeCommand(att.HostOS, in.Command) {
		return agentproto.CapabilityRiskRead
	}
	return agentproto.CapabilityRiskWrite
}

func builtInWorkspaceToolDecls() []ToolDecl {
	return []ToolDecl{
		{
			Name:          ToolWorkspaceExec,
			Domain:        "workspace",
			Action:        "exec",
			Description:   "Run a build, test, linter, or shell command directly on the Workspace Host where project source code and SDKs live, without streaming files over the network mount.",
			Risk:          agentproto.CapabilityRiskWrite,
			ResolveRisk:   resolveWorkspaceExecRisk,
			CLIExposed:    false,
			InputSchema:   schemaWorkspaceExec,
			ExposeToModel: exposeWorkspaceTool,
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolWorkspaceSearch,
			Domain:        "workspace",
			Action:        "search",
			Description:   "Search file contents (ripgrep) or filenames (fd) directly on the Workspace Host, including authorized extra_roots.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    false,
			InputSchema:   schemaWorkspaceSearch,
			ExposeToModel: exposeWorkspaceTool,
			TargetCheck:   TargetSessionCapability,
		},
		{
			Name:          ToolWorkspaceGit,
			Domain:        "workspace",
			Action:        "git",
			Description:   "Run Git operations (status, diff, summary, branches, log, stage, commit, checkout) directly against the real repository on the Workspace Host.",
			Risk:          agentproto.CapabilityRiskWrite,
			ResolveRisk:   resolveWorkspaceGitRisk,
			CLIExposed:    false,
			InputSchema:   schemaWorkspaceGit,
			ExposeToModel: exposeWorkspaceTool,
			TargetCheck:   TargetSessionCapability,
		},
	}
}
