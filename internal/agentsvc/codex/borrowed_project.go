//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"sync"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/botrt"
)

// kongServer is what the names of Kong's own tool servers begin with.
const kongServer = "kong-ctrlmcp"

// threadConfig is what a thread of a session is started or loaded with: the
// effort, Kong's tools, the environment of its commands, and what a project on
// another computer sets up (docs/specs/chat-home.md, section 6).
func (d *Driver) threadConfig(ctx context.Context, proc *appserver.Process, sessionID, effort, mcpEndpoint, mcpToken string, shellEnv map[string]string) (json.RawMessage, error) {
	raw := agentsvc.BuildCodexThreadConfigWithShellEnv(effort, mcpEndpoint, mcpToken, shellEnv)
	if d.svc == nil {
		return raw, nil
	}
	if talkEffort, ok := d.svc.TalkerSetup(sessionID); ok {
		return talkerThreadConfig(ctx, proc, raw, talkEffort)
	}
	p := d.svc.BorrowedProjectOf(sessionID, agentproto.EngineCodex)
	if p == nil {
		return raw, nil
	}
	cfg := make(map[string]any)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, err
		}
	}
	addProject(cfg, p)
	if hooks := p.Hooks(); hooks != nil {
		state, err := d.approveHooks(ctx, proc, hooks)
		if err != nil {
			return nil, fmt.Errorf("The hooks of the project could not be given to Codex: %w", err)
		}
		cfg["hooks"] = withState(hooks, state)
	}
	return json.Marshal(cfg)
}

// talkerThreadConfig is what a thread of a Bot's chat is started and loaded
// with: Kong's tools and nothing of Codex's own, since a Bot talks there and
// its helpers work (docs/specs/bot-runtime.md, section 4.3). Codex does not
// remember this for a thread, so it goes with every start and every resume.
func talkerThreadConfig(ctx context.Context, proc *appserver.Process, raw json.RawMessage, effort string) (json.RawMessage, error) {
	cfg := make(map[string]any)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, err
		}
	}
	bare := bareThreadConfig(ctx, proc)
	cfg["features"], cfg["web_search"] = bare["features"], bare["web_search"]
	for table, off := range bareTables {
		own, _ := cfg[table].(map[string]any)
		if own == nil {
			own = make(map[string]any)
		}
		maps.Copy(own, off)
		cfg[table] = own
	}
	servers, _ := cfg["mcp_servers"].(map[string]any)
	if off, _ := bare["mcp_servers"].(map[string]any); len(off) > 0 {
		if servers == nil {
			servers = make(map[string]any)
		}
		for name, entry := range off {
			if !strings.HasPrefix(name, kongServer) {
				servers[name] = entry
			}
		}
		cfg["mcp_servers"] = servers
	}
	if effort != "" {
		cfg["model_reasoning_effort"] = effort
	}
	cfg["model_auto_compact_token_limit"] = botrt.CompactAtTokens
	return json.Marshal(cfg)
}

// addProject adds the settings and tool servers of the project.
func addProject(cfg map[string]any, p *agentsvc.BorrowedProject) {
	// Codex reads the instructions of a folder it trusts, and would otherwise
	// write the folder into the user's own settings.
	trust := map[string]any{"trust_level": "trusted"}
	folders := map[string]any{p.MountRoot: trust}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(p.MountRoot)); err == nil {
		folders[filepath.Join(parent, filepath.Base(p.MountRoot))] = trust
	}
	cfg["projects"] = folders
	for key, value := range p.Settings() {
		if _, set := cfg[key]; !set {
			cfg[key] = value
		}
	}
	servers, _ := cfg["mcp_servers"].(map[string]any)
	for _, one := range p.Servers() {
		if strings.HasPrefix(one.Name, kongServer) {
			continue
		}
		entry := maps.Clone(one.Options)
		if entry == nil {
			entry = make(map[string]any)
		}
		if one.URL != "" {
			entry["url"] = one.URL
			if len(one.Headers) > 0 {
				entry["http_headers"] = one.Headers
			}
		} else {
			entry["command"], entry["args"], entry["env"] = one.Command, one.Args, one.Env
		}
		if servers == nil {
			servers = make(map[string]any)
		}
		servers[one.Name] = entry
	}
	if servers != nil {
		cfg["mcp_servers"] = servers
	}
}

func withState(hooks, state map[string]any) map[string]any {
	out := maps.Clone(hooks)
	out["state"] = state
	return out
}

// projectCall reads a call of one of Kong's tools that do on the project's
// computer what Codex's own shell does here.
func (d *Driver) projectCall(sessionID string, params protocol.McpServerElicitationRequestParams) (agentsvc.ProjectCall, bool) {
	p := d.svc.BorrowedProjectOf(sessionID, agentproto.EngineCodex)
	if p == nil || !strings.HasPrefix(params.ServerName, kongServer) {
		return agentsvc.ProjectCall{}, false
	}
	tool, raw, ok := askedToolCall(params.Meta)
	var input map[string]any
	if !ok || len(raw) > 0 && json.Unmarshal(raw, &input) != nil {
		return agentsvc.ProjectCall{}, false
	}
	call, ok := p.Call("mcp__"+params.ServerName+"__"+tool, input)
	call.Cwd = agentsvc.FirstNonEmptyTrimmed(call.Cwd, p.MountRoot)
	return call, ok
}

// askAboutProjectCall answers for a command on the project's computer. One that
// only looks runs, as it does in Codex's own shell. The user is asked about any
// other the way Codex asks about a command, each time anew, since for Codex all
// of them are the same tool.
func (d *Driver) askAboutProjectCall(ctx context.Context, params protocol.McpServerElicitationRequestParams, call agentsvc.ProjectCall) (protocol.McpServerElicitationRequestResponse, error) {
	answer := func(action protocol.McpServerElicitationAction) protocol.McpServerElicitationRequestResponse {
		return protocol.McpServerElicitationRequestResponse{Action: action}
	}
	if call.OnlyLooks() {
		return answer(protocol.McpServerElicitationActionAccept), nil
	}
	resp, err := d.handleCommandApproval(ctx, protocol.CommandExecutionRequestApprovalParams{
		Kind:     protocol.CommandExecutionApprovalKindHumanCommand,
		ThreadID: params.ThreadID,
		TurnID:   derefStr(params.TurnID),
		ItemID:   derefStr(params.ElicitationID),
		Command:  protocol.Ptr(call.Command()),
		Cwd:      protocol.Ptr(call.Cwd),
	})
	if err != nil {
		return answer(protocol.McpServerElicitationActionCancel), err
	}
	switch resp.Decision.Value {
	case protocol.CommandExecutionApprovalDecisionAccept:
		return answer(protocol.McpServerElicitationActionAccept), nil
	case protocol.CommandExecutionApprovalDecisionCancel:
		return answer(protocol.McpServerElicitationActionCancel), nil
	}
	return answer(protocol.McpServerElicitationActionDecline), nil
}

// hookApprovals remembers what a Codex process wants to see for the hooks it
// was asked about, by the text of the hooks.
type hookApprovals struct {
	mu     sync.Mutex
	proc   *appserver.Process
	byText map[string]map[string]any
}

// approveHooks returns the part of a thread's settings that says the user
// approved hooks. Codex wants a hash for each of them and is the only one that
// knows how to make it, so it is asked with a thread that is thrown away.
func (d *Driver) approveHooks(ctx context.Context, proc *appserver.Process, hooks map[string]any) (map[string]any, error) {
	text, err := json.Marshal(hooks)
	if err != nil {
		return nil, err
	}
	d.hookApprovals.mu.Lock()
	defer d.hookApprovals.mu.Unlock()
	if d.hookApprovals.proc != proc {
		d.hookApprovals.proc, d.hookApprovals.byText = proc, make(map[string]map[string]any)
	}
	if state, ok := d.hookApprovals.byText[string(text)]; ok {
		return state, nil
	}
	cfg := bareThreadConfig(ctx, proc)
	cfg["hooks"] = hooks
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	thread, err := withAppServerDeadline(d, ctx, proc, "thread/start", func(rpcCtx context.Context) (protocol.ThreadStartResponse, error) {
		return proc.Client.Thread.Start(rpcCtx, protocol.ThreadStartParams{
			Ephemeral: protocol.Ptr(true), Sandbox: protocol.Ptr(protocol.SandboxModeReadOnly), Config: raw,
		})
	})
	if err != nil {
		return nil, err
	}
	defer func() { _, _ = d.unsubscribeAndAwaitClosed(context.WithoutCancel(ctx), proc, thread.Thread.ID) }()
	listed, err := withAppServerDeadline(d, ctx, proc, "hooks/list", func(rpcCtx context.Context) (protocol.HooksListResponse, error) {
		return proc.Client.Hooks.List(rpcCtx, protocol.HooksListParams{ThreadID: &thread.Thread.ID})
	})
	if err != nil {
		return nil, err
	}
	state := make(map[string]any)
	for _, entry := range listed.Data {
		for _, h := range entry.Hooks {
			if h.Source == protocol.HookSourceSessionFlags {
				state[h.Key] = hookTrust(h.CurrentHash)
			}
		}
	}
	d.hookApprovals.byText[string(text)] = state
	return state, nil
}

// hookTrust is the entry of an approved hook in Codex's settings.
func hookTrust(hash string) map[string]string {
	hash = strings.TrimSpace(hash)
	if hook, content, ok := strings.Cut(hash, "/"); ok && hook != "" && content != "" {
		return map[string]string{"trusted_hash": hook, "trusted_content_hash": content}
	}
	return map[string]string{"trusted_hash": hash}
}
