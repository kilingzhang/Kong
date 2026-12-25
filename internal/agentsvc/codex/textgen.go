//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// GenerateText answers one prompt in a throwaway thread. The thread is never
// saved, works in an empty folder it cannot write to, has none of the user's
// tools, and may ask for nothing.
func (d *Driver) GenerateText(ctx context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	var out agentproto.ProviderTextGenResult
	if strings.TrimSpace(req.Prompt) == "" {
		return out, errors.New("prompt is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	opts := appserver.RunOptions{Prompt: req.Prompt, BaseInstructions: protocol.Ptr("Answer the message directly. Use no tools.")}
	change := func(map[string]any) {}
	if req.WebSearch {
		opts.BaseInstructions = protocol.Ptr("Answer the message directly. Search the web for what it asks you to look up, and use no other tool.")
		change = func(cfg map[string]any) { cfg["web_search"] = "live" }
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		opts.Model = &model
	}
	if effort := strings.TrimSpace(req.Effort); effort != "" {
		opts.Effort = protocol.Ptr(protocol.ReasoningEffort(effort))
	}
	res, err := d.runBare(ctx, opts, change)
	if err != nil {
		return out, err
	}
	out.Kind, out.Text = req.Kind, strings.TrimSpace(res.Response)
	if out.Text == "" {
		return out, errors.New("codex gave no answer")
	}
	return out, nil
}

// runBare runs one turn in a throwaway thread: never saved, in an empty folder
// it cannot write to, and with nothing it may ask for. change sets what the
// thread needs beyond the bare one.
func (d *Driver) runBare(ctx context.Context, opts appserver.RunOptions, change func(cfg map[string]any)) (*appserver.RunResult, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return nil, err
	}
	if proc == nil || proc.Client == nil {
		return nil, errors.New("codex process unavailable")
	}
	dir, err := os.MkdirTemp("", "kong-codex-text-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	cfg := bareThreadConfig(ctx, proc)
	change(cfg)
	if opts.Config, err = json.Marshal(cfg); err != nil {
		return nil, err
	}
	var never appserver.AskForApproval = protocol.ApprovalPolicyNever
	opts.Cwd, opts.ApprovalPolicy, opts.Sandbox = &dir, &never, protocol.Ptr(protocol.SandboxModeReadOnly)
	return proc.Run(ctx, opts)
}

// bareThreadConfig switches off what a thread would otherwise start with:
// the MCP servers of the user's own Codex setup, web search, and the tools a
// single answer never uses. Describing those took a third of its tokens.
func bareThreadConfig(ctx context.Context, proc *appserver.Process) map[string]any {
	features := map[string]bool{}
	for _, name := range []string{"shell_tool", "unified_exec", "apps", "plugins", "image_generation", "multi_agent", "tool_search", "skills", "memories"} {
		features[name] = false
	}
	cfg := map[string]any{"web_search": "disabled", "features": features}
	if resp, err := proc.Client.Config.Read(ctx, protocol.ConfigReadParams{}); err == nil && resp.Config != nil {
		off := map[string]any{}
		for name := range resp.Config.McpServers {
			off[name] = map[string]bool{"enabled": false}
		}
		if len(off) > 0 {
			cfg["mcp_servers"] = off
		}
	}
	return cfg
}

var _ agentsvc.TextGeneratorProvider = (*Driver)(nil)
