//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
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
	out.Use = d.bareUse(res.Thread.ID)
	if out.Text == "" {
		return out, errors.New("codex gave no answer")
	}
	return out, nil
}

// GenerateSessionTitle answers a title prompt in a throwaway thread. The model
// of the session writes it: that one is known to work for the user, while the
// default of the engine may be slow or missing behind a gateway.
func (d *Driver) GenerateSessionTitle(ctx context.Context, sess agentproto.Session, prompt string) (string, error) {
	res, err := d.GenerateText(ctx, agentproto.ProviderTextGenRequest{
		Kind:   agentproto.ClaudeTextGenKindTitle,
		Prompt: prompt,
		Model:  sess.EffectiveUserSelection().Model,
		Effort: "low",
	})
	return res.Text, err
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

// bareUse is what a throwaway thread used. Its usage arrives beside the end of
// its turn, so a moment is given to it.
func (d *Driver) bareUse(threadID string) agentproto.ModelUse {
	if d.svc == nil {
		return agentproto.ModelUse{}
	}
	for range 5 {
		if use := d.svc.TakeThreadUse(threadID); use.Tokens > 0 {
			return use
		}
		time.Sleep(40 * time.Millisecond)
	}
	return agentproto.ModelUse{}
}

// bareFeaturesOff are the features of Codex that bring tools of its own: its
// shell, its sub-agents, waiting, looking at pictures on disk, goals, apps,
// plugins, and the rest. A live run on Codex 0.180 listed what a thread still
// had with a shorter list. What the model list of a provider asks for stays
// whatever is switched off here (sub-agents, patching, the clock): a bot's
// chat therefore also runs read only and asks nobody (buildTurnStartParams),
// and a sub-agent it starts gets this same setup.
var bareFeaturesOff = []string{
	"shell_tool", "unified_exec", "apps", "plugins", "image_generation", "multi_agent", "multi_agent_v2",
	"tool_search", "tool_suggest", "skills", "memories", "sleep_tool", "view_image", "goals",
}

// bareTables are the settings of Codex, by table, that keep its own texts out
// of a thread: tried on Codex 0.179 and 0.180 with a model list that asks for
// sub-agents.
var bareTables = map[string]map[string]any{
	"skills": {"include_instructions": false},
	"agents": {"enabled": false},
}

// bareThreadConfig switches off what a thread would otherwise start with:
// the MCP servers of the user's own Codex setup, web search, and the tools a
// single answer never uses. Describing those took a third of its tokens.
// Two things Codex writes into every thread whatever the features say go
// with their own settings (bareTables): the list of the user's skills, which
// nothing without a shell can open, and, for a model whose list asks for
// sub-agents, the text that makes it the head of a team.
//
// The user's global AGENTS.md of Codex stays: Codex 0.180 has no setting that
// leaves it out, and a home of its own for these threads would take the
// user's login with it.
func bareThreadConfig(ctx context.Context, proc *appserver.Process) map[string]any {
	features := map[string]bool{}
	for _, name := range bareFeaturesOff {
		features[name] = false
	}
	cfg := map[string]any{"web_search": "disabled", "features": features}
	for table, off := range bareTables {
		cfg[table] = maps.Clone(off)
	}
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

var (
	_ agentsvc.TextGeneratorProvider = (*Driver)(nil)
	_ agentsvc.SessionTitleGenerator = (*Driver)(nil)
)
