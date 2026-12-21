package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/genui"
	"kong/internal/pathfmt"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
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

// agentVisualizeSegments cuts answer text into text runs and the fragment
// references among them, and reports whether it holds any.
func agentVisualizeSegments(text string) ([]genui.Segment, bool) {
	segments, _ := genui.SplitAnswer(text)
	return segments, genui.HasReferences(segments)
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

// mergeVisualSegments extracts card references from renderText and restores any
// card references present in origText that a translation pass removed.
func mergeVisualSegments(renderText, origText string) ([]genui.Segment, bool) {
	origSegs, origHas := agentVisualizeSegments(origText)
	renderSegs, renderHas := agentVisualizeSegments(renderText)
	if !origHas && !renderHas {
		return nil, false
	}
	if !renderHas {
		out := make([]genui.Segment, 0, len(origSegs)+1)
		if strings.TrimSpace(renderText) != "" {
			out = append(out, genui.Segment{Text: renderText})
		}
		for _, seg := range origSegs {
			if seg.Ref != nil {
				cp := *seg.Ref
				out = append(out, genui.Segment{Ref: &cp})
			}
		}
		return out, genui.HasReferences(out)
	}
	if !origHas {
		return renderSegs, true
	}
	seen := make(map[string]struct{}, len(renderSegs))
	for _, seg := range renderSegs {
		if seg.Ref != nil {
			seen[seg.Ref.Path] = struct{}{}
		}
	}
	for _, seg := range origSegs {
		if seg.Ref == nil {
			continue
		}
		if _, ok := seen[seg.Ref.Path]; !ok {
			seen[seg.Ref.Path] = struct{}{}
			cp := *seg.Ref
			renderSegs = append(renderSegs, genui.Segment{Ref: &cp})
		}
	}
	return renderSegs, genui.HasReferences(renderSegs)
}

// renderAgentVisualAnswer shows an answer that references fragments: its
// text runs as Markdown (or bilingual Markdown), and each fragment as a card
// where its reference stood.
func (a *Controller) renderAgentVisualAnswer(c *ui.Context, args agentCitationCardArgs, segments []genui.Segment, animate bool) ui.Element {
	itemKey := agentchat.ItemKey(args.Item)
	enRunTotal := 0
	for _, seg := range segments {
		if seg.Ref == nil && strings.TrimSpace(seg.Text) != "" {
			enRunTotal++
		}
	}
	var snap translationui.ItemSnapshot
	var zhRuns []string
	var zhStatus string
	if args.Item != nil && args.Item.Completed && args.Item.Status != "running" {
		snap = a.TranslationSnapshotForBlock(args.BlockID, args.Item)
		if zhText, streamingZh, ok := a.Host.Translation().BilingualOverlayText(snap); ok {
			if streamingZh {
				zhStatus = "translating"
			} else {
				zhStatus = "ready"
			}
			zhSegs, _ := genui.SplitAnswer(zhText)
			for _, seg := range zhSegs {
				if seg.Ref == nil && strings.TrimSpace(seg.Text) != "" {
					zhRuns = append(zhRuns, seg.Text)
				}
			}
		}
	}
	body := ui.Column(c.Key("msg-genui-" + itemKey)).FillWidth().MinWidth(0).Gap(8)
	body.Children(func() {
		cardIdx, runIdx := 0, 0
		for _, seg := range segments {
			if seg.Ref != nil {
				ref := *seg.Ref
				title := strings.TrimSpace(ref.Title)
				if title == "" {
					title = genui.DefaultTitle(ref)
				}
				a.renderAgentVisualCard(c, agentVisualCardArgs{
					T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Pv: args.Pv,
					BlockID: args.BlockID, ProjectRoot: args.ProjectRoot,
					Key:  fmt.Sprintf("%s-viz-%d", itemKey, cardIdx),
					Path: ref.Path, Title: title, Kind: ref.Kind,
					MdOpts: args.mdOpts,
				})
				cardIdx++
				continue
			}
			if strings.TrimSpace(seg.Text) == "" {
				continue
			}
			zhRun := ""
			if len(zhRuns) == enRunTotal && runIdx < len(zhRuns) {
				zhRun = zhRuns[runIdx]
			} else if len(zhRuns) > 0 && runIdx == enRunTotal-1 {
				zhRun = strings.Join(zhRuns, "\n\n")
			}
			a.renderAgentAnswerRun(c, agentAnswerRunArgs{
				Args:     args,
				Text:     seg.Text,
				Animate:  animate,
				Key:      fmt.Sprintf("%s-run-%d", itemKey, runIdx),
				Snap:     snap,
				ZhRun:    zhRun,
				ZhStatus: zhStatus,
			})
			runIdx++
		}
	})
	return body
}

type agentAnswerRunArgs struct {
	Args     agentCitationCardArgs
	Text     string
	Animate  bool
	Key      string
	Snap     translationui.ItemSnapshot
	ZhRun    string
	ZhStatus string
}

// renderAgentAnswerRun shows one run of an answer's text, with the
// citations it carries or bilingual subtext when active.
func (a *Controller) renderAgentAnswerRun(c *ui.Context, run agentAnswerRunArgs) {
	args, text, animate, key := run.Args, run.Text, run.Animate, run.Key
	if strings.TrimSpace(text) == "" {
		return
	}
	matches := citpkg.Collect(text)
	standalone := make([]citpkg.Match, 0, len(matches))
	for _, match := range matches {
		if AssistantCitationStandalone(text, match) {
			standalone = append(standalone, match)
		}
	}
	if len(standalone) == 0 {
		if strings.TrimSpace(run.ZhRun) != "" && run.ZhStatus != "" {
			runSnap := run.Snap
			runSnap.Key = key
			runSnap.ExtensionOverlays = map[string]*agentproto.TurnItemOverlay{
				translationui.PluginID: {
					Status:      run.ZhStatus,
					Translated:  run.ZhRun,
					ReadingText: run.ZhRun,
				},
			}
			var paneTr *translationui.PaneState
			if args.Pv != nil {
				paneTr = &args.Pv.TransUI
			}
			el := a.Host.Translation().RenderBilingualMarkdown(c, translationui.BilingualOpts{
				T: args.T, P: args.P, Secondary: args.Tones.Secondary, Tertiary: args.Tones.Tertiary,
				CardBg: args.Tones.CardBg, CardBorder: args.Tones.CardBorder, BlockID: args.BlockID,
				Pane: paneTr, KeyPrefix: "msg-viz-bi-" + key, Item: runSnap,
				RenderText: text, MdOpts: args.mdOpts,
			})
			a.registerAgentCitationRoot(c, args.P, args.Pv, args.Item.ID, el, el)
			return
		}
		md := workbench.RenderMarkdown(c, citpkg.ReadableLinks(text), args.mdOpts, animate)
		a.registerAgentCitationRoot(c, args.P, args.Pv, args.Item.ID, md, md)
		return
	}
	col := ui.Column(c.Key("msg-run-" + key)).FillWidth().MinWidth(0).Gap(8)
	col.Children(func() {
		cursor := 0
		for i, match := range standalone {
			if match.Start > cursor {
				run := text[cursor:match.Start]
				if strings.TrimSpace(run) != "" {
					workbench.RenderMarkdown(c, citpkg.ReadableLinks(run), args.mdOpts, animate)
				}
			}
			a.renderAgentCitationCard(c, agentCitationCardArgs{
				T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
				BlockID: args.BlockID, Pv: args.Pv,
				cit: match.Citation, Key: fmt.Sprintf("%s-%d", key, i),
			})
			cursor = match.End
		}
		if cursor < len(text) {
			run := text[cursor:]
			if strings.TrimSpace(run) != "" {
				workbench.RenderMarkdown(c, citpkg.ReadableLinks(run), args.mdOpts, animate)
			}
		}
	})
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
