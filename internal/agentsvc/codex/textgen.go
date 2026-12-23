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
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return out, err
	}
	if proc == nil || proc.Client == nil {
		return out, errors.New("codex process unavailable")
	}
	dir, err := os.MkdirTemp("", "kong-codex-text-*")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(dir)
	config, err := json.Marshal(bareThreadConfig(ctx, proc))
	if err != nil {
		return out, err
	}
	var never appserver.AskForApproval = protocol.ApprovalPolicyNever
	opts := appserver.RunOptions{
		Prompt:           req.Prompt,
		BaseInstructions: protocol.Ptr("Answer the message directly. Use no tools."),
		Cwd:              &dir,
		ApprovalPolicy:   &never,
		Sandbox:          protocol.Ptr(protocol.SandboxModeReadOnly),
		Config:           config,
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		opts.Model = &model
	}
	if effort := strings.TrimSpace(req.Effort); effort != "" {
		opts.Effort = protocol.Ptr(protocol.ReasoningEffort(effort))
	}
	res, err := proc.Run(ctx, opts)
	if err != nil {
		return out, err
	}
	out.Kind, out.Text = req.Kind, strings.TrimSpace(res.Response)
	if out.Text == "" {
		return out, errors.New("codex gave no answer")
	}
	return out, nil
}

// bareThreadConfig switches off what a thread would otherwise start with:
// the MCP servers of the user's own Codex setup, and web search.
func bareThreadConfig(ctx context.Context, proc *appserver.Process) map[string]any {
	cfg := map[string]any{"web_search": "disabled"}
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
