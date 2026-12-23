package chat

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/client/agentchat"
	"kong/internal/genui"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// agentVisualCardLoadTimeout bounds reading a fragment from its executor.
const agentVisualCardLoadTimeout = 20 * time.Second

// agentVisualCardArgs describe one card an answer references.
type agentVisualCardArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	Pv          *PaneView
	BlockID     string
	ProjectRoot string
	Key         string
	Path        string
	Title       string
	Kind        string
	MdOpts      *markdown.Options
}

func isExternalHTMLRenderTool(rawToolName string) bool {
	name := strings.ToLower(strings.TrimSpace(rawToolName))
	if name == "html_render" {
		return true
	}
	for _, sep := range []string{"__", ":", "/", "."} {
		if strings.HasSuffix(name, sep+"html_render") {
			return true
		}
	}
	return false
}

// agentVisualToolRef reports whether a completed step is a visual card render
// tool (render_html, render_ui, or external html_render) and, if so, the
// fragment or native UI spec it saved.
func agentVisualToolRef(it *AgentRenderItem) (genui.Ref, bool) {
	if it == nil || it.Kind != "mcp_tool" || !it.Completed || it.Status == "running" {
		return genui.Ref{}, false
	}
	switch strings.ToLower(strings.TrimSpace(it.Status)) {
	case "failed", "declined", "interrupted", "canceled", "cancelled", "error":
		return genui.Ref{}, false
	}
	name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName)
	switch {
	case ok && (name == "render_html" || name == "render_ui"):
	case isExternalHTMLRenderTool(it.ToolName):
		name = "html_render"
	default:
		return genui.Ref{}, false
	}
	// Codex reports the result as content text; Claude and ACP report it as
	// the tool's output. Either can carry the saved fragment's JSON.
	payload := unwrapControlMCPPayload(it.Text)
	if len(payload) == 0 {
		payload = unwrapControlMCPPayload(it.Output)
	}
	if len(payload) == 0 {
		return genui.Ref{}, false
	}
	type rawRef struct {
		Path  string `json:"path"`
		Title string `json:"title"`
		Kind  string `json:"kind"`
	}
	var saved struct {
		rawRef
		HTMLRender *rawRef `json:"htmlRender"`
	}
	if err := json.Unmarshal(payload, &saved); err != nil {
		return genui.Ref{}, false
	}
	chosen := saved.rawRef
	if strings.TrimSpace(chosen.Path) == "" && saved.HTMLRender != nil {
		chosen = *saved.HTMLRender
	}
	kindHint := strings.TrimSpace(chosen.Kind)
	if kindHint == "" && name == "render_ui" {
		kindHint = genui.FragmentKindUI
	}
	ref := genui.Ref{
		Path:  strings.TrimSpace(chosen.Path),
		Title: strings.TrimSpace(chosen.Title),
		Kind:  genui.InferFragmentKind(kindHint, chosen.Path),
	}
	if ref.Path == "" || strings.ContainsRune(ref.Path, 0) {
		return genui.Ref{}, false
	}
	return ref, true
}

// renderAgentVisualToolStep shows a built-in render tool step as the card it
// produced instead of as a tool row. It reports whether the step was one.
func (a *Controller) renderAgentVisualToolStep(c *ui.Context, args AgentTraceToolStepArgs) bool {
	ref, ok := agentVisualToolRef(args.Item)
	if !ok {
		return false
	}
	title := ref.Title
	if title == "" {
		title = args.Tx.AgentVisualizeTitle()
	}
	a.renderAgentVisualCard(c, agentVisualCardArgs{
		T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Pv: args.Pv,
		BlockID: args.BlockID, ProjectRoot: args.ProjectRoot,
		Key:  "trace-viz-" + agentchat.ItemKey(args.Item),
		Path: ref.Path, Title: title, Kind: ref.Kind,
	})
	return true
}

// visualCardServerID resolves the executor node hosting fragments for blockID,
// falling back to a connected remote host on mobile when no local daemon runs.
func (a *Controller) visualCardServerID(blockID string) string {
	sid := pathfmt.NormalizeServerID(a.Host.BlockWorkspaceServerIDByID(blockID))
	if a.Host != nil && !a.Host.IsDesktopPlatform() {
		if sid == "" || (a.gwMgr != nil && !a.gwMgr.HasControlBackendFor(sid)) {
			if fallback := pathfmt.NormalizeServerID(a.connectedProjectPickerServer(blockID)); fallback != "" {
				return fallback
			}
		}
	}
	return sid
}

// renderAgentVisualCard shows one fragment a settled or streaming answer
// references. Native JSON specs render with mygo/ui primitives; HTML
// fragments run inside a sandboxed web view.
func (a *Controller) renderAgentVisualCard(c *ui.Context, args agentVisualCardArgs) {
	if genui.InferFragmentKind(args.Kind, args.Path) == genui.FragmentKindUI {
		a.renderAgentNativeCard(c, args)
		return
	}
	a.renderAgentHTMLCard(c, args)
}

// readAgentVisualFragment reads the fragment an agent wrote, through the
// gateway when its executor is another machine, or from the local file
// system when it ran here.
func (a *Controller) readAgentVisualFragment(serverID, path string) (string, error) {
	if a.gwMgr != nil && a.gwMgr.UsesGatewayFS(serverID) {
		ctx, cancel := context.WithTimeout(context.Background(), agentVisualCardLoadTimeout)
		defer cancel()
		raw, _, truncated, err := a.gwMgr.ReadNodeFileBytes(ctx, serverID, path, genui.MaxFragmentBytes)
		if err != nil {
			return "", err
		}
		if truncated {
			return "", genui.ErrFragmentTooLarge
		}
		return string(raw), nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// fillAgentVisualFollowup puts what a card asked to send into the composer
// of the conversation that showed it, for the user to review and send.
func (a *Controller) fillAgentVisualFollowup(blockID, prompt string) {
	prompt = strings.TrimSpace(prompt)
	if blockID == "" || prompt == "" {
		return
	}
	pv := a.State.Panes[blockID]
	if pv == nil {
		return
	}
	pv.Draft = prompt
	a.Host.InvalidateAllWindows()
}
