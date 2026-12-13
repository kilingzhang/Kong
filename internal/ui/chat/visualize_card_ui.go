package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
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

const (
	// agentVisualCardRadius rounds the card's web view and placeholder.
	agentVisualCardRadius = 12
	// agentVisualCardBorder is the card frame's border thickness in content DIPs.
	agentVisualCardBorder = 0.5
	// agentVisualCardLoadingHeight is the card's height before its page
	// measured itself.
	agentVisualCardLoadingHeight = 84
	// agentVisualCardMinHeight keeps a measured card visible.
	agentVisualCardMinHeight = 24
	// agentVisualCardLoadTimeout bounds reading a fragment from its executor.
	agentVisualCardLoadTimeout = 20 * time.Second
)

// agentVisualCardFrameHeight converts a card page's measured height (in
// window DIPs, unscaled by UI zoom) into the outer card box's height in
// content DIPs, accounting for its top and bottom border.
func agentVisualCardFrameHeight(c *ui.Context, pageHeight int) float32 {
	return agentVisualCardContentHeight(c, pageHeight) + 2*agentVisualCardBorder
}

// agentVisualCardContentHeight converts a card page's measured height (in
// window DIPs, unscaled by UI zoom) into the inner content box's height in
// content DIPs.
func agentVisualCardContentHeight(c *ui.Context, pageHeight int) float32 {
	h := max(pageHeight, agentVisualCardMinHeight)
	zoom := c.Zoom()
	if zoom <= 0 {
		zoom = 1
	}
	return float32(h) / zoom
}

// agentVisualCardArgs describe one card an answer references.
type agentVisualCardArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	BlockID     string
	ProjectRoot string
	Key         string
	Path        string
	Title       string
	Mode        string
	Kind        string
	MdOpts      *markdown.Options
}

// agentVisualCardState is what a card keeps while its element stays built:
// the fragment it shows, the web view showing it, and the height its page
// last reported.
type agentVisualCardState struct {
	mu      sync.Mutex
	gen     uint64
	started bool
	closed  bool
	failed  bool
	height  int
	view    *mygo.WebView
	card    *genui.Card

	blockID     string
	projectRoot string
	serverID    string
	path        string
	title       string
	dark        bool
}

// Close destroys the card's web view and stops serving its page, as its
// element goes or its window closes.
func (s *agentVisualCardState) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.gen++
	view, card := s.view, s.card
	s.view, s.card = nil, nil
	s.mu.Unlock()
	if view != nil {
		_ = view.Close()
	}
	if card != nil {
		_ = card.Close()
	}
	return nil
}

// begin reports whether the card should start loading, once per generation.
func (s *agentVisualCardState) begin() (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.closed {
		return 0, false
	}
	s.started = true
	return s.gen, true
}

func (s *agentVisualCardState) isCurrent(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.gen == gen
}

func (s *agentVisualCardState) fail(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.gen != gen {
		return false
	}
	s.failed = true
	return true
}

// noteTheme records Kong's current appearance and reports whether it changed,
// so the card can reload under the matching color scheme.
func (s *agentVisualCardState) noteTheme(dark bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dark == dark {
		return false
	}
	s.dark = dark
	return true
}

func (s *agentVisualCardState) isDark() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dark
}

// reloadForTheme drops the served page so the next frame loads the fragment
// again with the new appearance.
func (s *agentVisualCardState) reloadForTheme() {
	s.mu.Lock()
	s.gen++
	view, card := s.view, s.card
	s.view, s.card = nil, nil
	s.started = false
	s.failed = false
	s.height = 0
	s.mu.Unlock()
	if view != nil {
		_ = view.Close()
	}
	if card != nil {
		_ = card.Close()
	}
}

// attachView adopts the web view and served page of the fragment for gen.
// If the card closed or moved to a newer generation while loading, the new
// view and card are closed immediately.
func (s *agentVisualCardState) attachView(gen uint64, view *mygo.WebView, card *genui.Card) bool {
	s.mu.Lock()
	if s.closed || s.gen != gen {
		s.mu.Unlock()
		_ = view.Close()
		_ = card.Close()
		return false
	}
	prevView, prevCard := s.view, s.card
	s.view, s.card = view, card
	s.mu.Unlock()
	if prevView != nil {
		_ = prevView.Close()
	}
	if prevCard != nil {
		_ = prevCard.Close()
	}
	return true
}

func (s *agentVisualCardState) noteHeight(gen uint64, height int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.gen != gen || s.height == height {
		return false
	}
	s.height = height
	return true
}

// snapshot is what the card shows this frame.
func (s *agentVisualCardState) snapshot() (view *mygo.WebView, height int, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.view, s.height, s.failed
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
		Mode  string `json:"mode"`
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
		Mode:  chosen.Mode,
		Kind:  genui.InferFragmentKind(kindHint, chosen.Path),
	}
	if ref.Path == "" || strings.ContainsRune(ref.Path, 0) {
		return genui.Ref{}, false
	}
	if ref.Mode != genui.FragmentModeWide {
		ref.Mode = ""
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
		T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
		BlockID: args.BlockID, ProjectRoot: args.ProjectRoot,
		Key:  "trace-viz-" + agentchat.ItemKey(args.Item),
		Path: ref.Path, Title: title, Mode: ref.Mode, Kind: ref.Kind,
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
					T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
					BlockID: args.BlockID, ProjectRoot: args.ProjectRoot,
					Key:  fmt.Sprintf("%s-viz-%d", itemKey, cardIdx),
					Path: ref.Path, Title: title, Mode: ref.Mode, Kind: ref.Kind,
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
	box := ui.Column(c.Key(args.Key)).FillWidth().MinWidth(0)
	serverID := a.visualCardServerID(args.BlockID)
	st := ui.Local(box, "agent-visual:"+args.Path+":"+args.Mode, func() agentVisualCardState {
		return agentVisualCardState{
			blockID: args.BlockID, projectRoot: args.ProjectRoot,
			serverID: serverID, path: args.Path, title: args.Title, dark: args.T.Dark,
		}
	})
	if st == nil {
		return
	}
	if st.noteTheme(args.T.Dark) {
		st.reloadForTheme()
	}
	if gen, ok := st.begin(); ok {
		a.startAgentVisualCardLoad(st, gen)
	}
	view, height, failed := st.snapshot()
	box.Children(func() {
		switch {
		case failed:
			a.renderAgentVisualCardNotice(c, args, st, args.Tx.AgentVisualizeFailed())
		case view == nil:
			a.renderAgentVisualCardNotice(c, args, st, args.Tx.AgentVisualizeLoading())
		default:
			if height <= 0 {
				height = agentVisualCardLoadingHeight
			}
			frame := ui.Column(c.Key(args.Key+"-frame")).FillWidth().MinWidth(0).
				Radius(agentVisualCardRadius).Border(agentVisualCardBorder, args.Tones.CardBorder).
				Clip().Background(agentVisualCardBackgroundColor(args.T.Dark))
			frame.Children(func() {
				a.renderAgentVisualCardHeader(c, agentVisualHeaderArgs{
					T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
					Key:   args.Key + "-hdr",
					Title: st.title,
					Mode:  args.Mode,
					OnAction: func() {
						a.openExpandedCard(agentVisualExpandedOpenOpts{
							BlockID:     args.BlockID,
							ProjectRoot: args.ProjectRoot,
							ServerID:    serverID,
							Path:        args.Path,
							Title:       st.title,
							Mode:        args.Mode,
							Kind:        genui.FragmentKindHTML,
							Dark:        args.T.Dark,
						})
					},
				})
				ui.Box(c).FillWidth().Height(1).Background(args.Tones.CardBorder)
				ui.Box(c.Key(args.Key+"-wv-wrap")).FillWidth().MinWidth(0).
					Height(agentVisualCardContentHeight(c, height)).
					Children(func() {
						ui.WebView(c.Key(args.Key+"-wv"), view).Fill()
					})
			})
		}
	})
}

// renderAgentVisualCardNotice shows a card's title with what the card is
// doing, before its page shows or instead of it.
func (a *Controller) renderAgentVisualCardNotice(c *ui.Context, args agentVisualCardArgs, st *agentVisualCardState, note string) {
	title := ""
	if st != nil {
		title = st.title
	}
	if strings.TrimSpace(title) == "" {
		title = args.Title
	}
	a.renderAgentVisualNoticeBody(c, args.Key+"-notice", title, note, args.P, args.Tones, args.Tx)
}

func (a *Controller) renderAgentVisualNoticeBody(c *ui.Context, key, title, note string, p kit.Palette, tones kit.AgentTones, tx locales.Messages) {
	row := ui.Row(c.Key(key)).FillWidth().MinWidth(0).
		Height(agentVisualCardLoadingHeight).Padding(14, 16).Gap(12).
		AlignItems(ui.Center).Background(tones.CardBg).
		Border(0.5, tones.CardBorder).Radius(agentVisualCardRadius)
	row.Children(func() {
		ui.Column(c.Key(key + "-text")).Grow(1).MinWidth(0).Gap(3).Children(func() {
			if strings.TrimSpace(title) == "" {
				title = tx.AgentVisualizeTitle()
			}
			ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).
				SingleLine().Ellipsis("…")
			ui.Text(c, note).FontSize(11).TextColor(tones.Secondary).SingleLine()
		})
	})
}

// startAgentVisualCardLoad reads the fragment off the UI thread and, on the
// main thread, attaches the page that shows it.
func (a *Controller) startAgentVisualCardLoad(st *agentVisualCardState, gen uint64) {
	dark := st.isDark()
	go func() {
		fragment, err := a.readAgentVisualFragment(st.serverID, st.path)
		var doc *genui.Document
		if err == nil {
			doc, err = genui.BuildDocumentThemed(fragment, st.title, dark)
		}
		a.Host.AgentRunOnMain(func() {
			if !st.isCurrent(gen) {
				return
			}
			if err != nil {
				if st.fail(gen) {
					a.Host.InvalidateAllWindows()
				}
				return
			}
			a.attachAgentVisualCard(st, gen, dark, doc)
		})
	}()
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

// attachAgentVisualCard serves the card's page and shows it in a web view
// that follows the card's measurements and asks the app to open links.
func (a *Controller) attachAgentVisualCard(st *agentVisualCardState, gen uint64, dark bool, doc *genui.Document) {
	window := a.Host.MainWindow()
	if window == nil {
		if st.fail(gen) {
			a.Host.InvalidateAllWindows()
		}
		return
	}
	card := genui.Default.Add(doc, genui.Handlers{
		Height: func(height int) {
			if st.noteHeight(gen, height) {
				a.Host.PostHubUIUpdate(a.Host.InvalidateAllWindows)
			}
		},
		Open: func(href string) {
			a.Host.AgentRunOnMain(func() { _ = mygo.Shell.OpenExternal(href) })
		},
		FollowUp: func(prompt, title string) {
			a.Host.AgentRunOnMain(func() { a.fillAgentVisualFollowup(st.blockID, prompt) })
		},
	})
	view, err := window.NewWebView(mygo.WebViewOptions{
		URL:               card.URL(),
		Page:              mygo.PageOptions{Untrusted: true},
		BackgroundColor:   agentVisualCardBackground(dark),
		ScrollToContainer: true,
	})
	if err != nil {
		_ = card.Close()
		if st.fail(gen) {
			a.Host.InvalidateAllWindows()
		}
		return
	}
	if st.attachView(gen, view, card) {
		a.Host.InvalidateAllWindows()
	}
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

// agentVisualCardBackground is the page background of a card, matching the
// --background token of the card styles for the appearance it shows in.
func agentVisualCardBackground(dark bool) string {
	if dark {
		return "#181818"
	}
	return "#ffffff"
}

func agentVisualCardBackgroundColor(dark bool) ui.Color {
	if dark {
		return ui.RGB(24, 24, 24)
	}
	return ui.RGB(255, 255, 255)
}
