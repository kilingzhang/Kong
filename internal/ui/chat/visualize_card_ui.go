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

	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/genui"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

const (
	// agentVisualCardRadius rounds the card's web view and placeholder.
	agentVisualCardRadius = 12
	// agentVisualCardLoadingHeight is the card's height before its page
	// measured itself.
	agentVisualCardLoadingHeight = 84
	// agentVisualCardMinHeight keeps a measured card visible.
	agentVisualCardMinHeight = 24
	// agentVisualCardLoadTimeout bounds reading a fragment from its executor.
	agentVisualCardLoadTimeout = 20 * time.Second
)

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
}

// agentVisualCardState is what a card keeps while its element stays built:
// the fragment it shows, the web view showing it, and the height its page
// last reported.
type agentVisualCardState struct {
	mu      sync.Mutex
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

// begin reports whether the card should start loading, once.
func (s *agentVisualCardState) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.closed {
		return false
	}
	s.started = true
	return true
}

func (s *agentVisualCardState) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *agentVisualCardState) fail() {
	s.mu.Lock()
	s.failed = true
	s.mu.Unlock()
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

// attachView adopts the web view and served page of the fragment.
func (s *agentVisualCardState) attachView(view *mygo.WebView, card *genui.Card) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = view.Close()
		_ = card.Close()
		return
	}
	s.view, s.card = view, card
	s.mu.Unlock()
}

func (s *agentVisualCardState) noteHeight(height int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.height == height {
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

// agentVisualToolRef reports whether a completed step is Kong's built-in
// render tool and, if so, the fragment it saved. Any provider that reaches
// the ctrlmcp gateway can call the tool, so the card no longer depends on a
// provider's own visual answer format.
func agentVisualToolRef(it *AgentRenderItem) (genui.Ref, bool) {
	if it == nil || it.Kind != "mcp_tool" || !it.Completed || it.Status == "running" {
		return genui.Ref{}, false
	}
	switch strings.ToLower(strings.TrimSpace(it.Status)) {
	case "failed", "declined", "interrupted", "canceled", "cancelled", "error":
		return genui.Ref{}, false
	}
	name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName)
	if !ok || name != "render_html" {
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
	var saved struct {
		Path  string `json:"path"`
		Title string `json:"title"`
		Mode  string `json:"mode"`
	}
	if err := json.Unmarshal(payload, &saved); err != nil {
		return genui.Ref{}, false
	}
	ref := genui.Ref{
		Path:  strings.TrimSpace(saved.Path),
		Title: strings.TrimSpace(saved.Title),
		Mode:  saved.Mode,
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
		Path: ref.Path, Title: title, Mode: ref.Mode,
	})
	return true
}

// renderAgentVisualAnswer shows an answer that references fragments: its
// text runs as Markdown, and each fragment as a card where its reference
// stood.
func (a *Controller) renderAgentVisualAnswer(c *ui.Context, args agentCitationCardArgs, segments []genui.Segment, animate bool) ui.Element {
	itemKey := agentchat.ItemKey(args.Item)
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
					Path: ref.Path, Title: title, Mode: ref.Mode,
				})
				cardIdx++
				continue
			}
			if strings.TrimSpace(seg.Text) == "" {
				continue
			}
			a.renderAgentAnswerRun(c, args, seg.Text, animate,
				fmt.Sprintf("%s-run-%d", itemKey, runIdx))
			runIdx++
		}
	})
	return body
}

// renderAgentAnswerRun shows one run of an answer's text, with the
// citations it carries.
func (a *Controller) renderAgentAnswerRun(c *ui.Context, args agentCitationCardArgs, text string, animate bool, key string) {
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

// renderAgentVisualCard shows one fragment a settled or streaming answer
// references. The card reads the fragment from the executor that wrote it
// and shows it in a sandboxed page of its own.
func (a *Controller) renderAgentVisualCard(c *ui.Context, args agentVisualCardArgs) {
	box := ui.Column(c.Key(args.Key)).FillWidth().MinWidth(0)
	st := ui.Local(box, "agent-visual:"+args.Path+":"+args.Mode, func() agentVisualCardState {
		serverID := pathfmt.NormalizeServerID(a.Host.BlockWorkspaceServerIDByID(args.BlockID))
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
	if st.begin() {
		a.startAgentVisualCardLoad(st)
	}
	view, height, failed := st.snapshot()
	switch {
	case failed:
		a.renderAgentVisualCardNotice(c, args, st, args.Tx.AgentVisualizeFailed())
	case view == nil:
		a.renderAgentVisualCardNotice(c, args, st, args.Tx.AgentVisualizeLoading())
	default:
		if height <= 0 {
			height = agentVisualCardLoadingHeight
		}
		frame := ui.Box(c.Key(args.Key+"-frame")).FillWidth().MinWidth(0).
			Height(float32(max(height, agentVisualCardMinHeight))).
			Radius(agentVisualCardRadius).Border(0.5, args.Tones.CardBorder).
			Clip().Background(args.Tones.CardBg)
		frame.Children(func() {
			ui.WebView(c.Key(args.Key+"-wv"), view).Fill()
		})
	}
}

// renderAgentVisualCardNotice shows a card's title with what the card is
// doing, before its page shows or instead of it.
func (a *Controller) renderAgentVisualCardNotice(c *ui.Context, args agentVisualCardArgs, st *agentVisualCardState, note string) {
	row := ui.Row(c.Key(args.Key+"-notice")).FillWidth().MinWidth(0).
		Height(agentVisualCardLoadingHeight).Padding(14, 16).Gap(12).
		AlignItems(ui.Center).Background(args.Tones.CardBg).
		Border(0.5, args.Tones.CardBorder).Radius(agentVisualCardRadius)
	row.Children(func() {
		ui.Column(c.Key(args.Key + "-notice-text")).Grow(1).MinWidth(0).Gap(3).Children(func() {
			title := st.title
			if strings.TrimSpace(title) == "" {
				title = args.Tx.AgentVisualizeTitle()
			}
			ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(args.P.Text).
				SingleLine().Ellipsis("…")
			ui.Text(c, note).FontSize(11).TextColor(args.Tones.Secondary).SingleLine()
		})
	})
}

// startAgentVisualCardLoad reads the fragment off the UI thread and, on the
// main thread, attaches the page that shows it.
func (a *Controller) startAgentVisualCardLoad(st *agentVisualCardState) {
	go func() {
		fragment, err := a.readAgentVisualFragment(st.serverID, st.path)
		var doc *genui.Document
		if err == nil {
			doc, err = genui.BuildDocumentThemed(fragment, st.title, st.isDark())
		}
		a.Host.AgentRunOnMain(func() {
			if st.isClosed() {
				return
			}
			if err != nil {
				st.fail()
				a.Host.InvalidateAllWindows()
				return
			}
			a.attachAgentVisualCard(st, doc)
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
func (a *Controller) attachAgentVisualCard(st *agentVisualCardState, doc *genui.Document) {
	window := a.Host.MainWindow()
	if window == nil {
		st.fail()
		a.Host.InvalidateAllWindows()
		return
	}
	card := genui.Default.Add(doc, genui.Handlers{
		Height: func(height int) {
			if st.noteHeight(height) {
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
		BackgroundColor:   agentVisualCardBackground(st.dark),
		ScrollToContainer: true,
	})
	if err != nil {
		_ = card.Close()
		st.fail()
		a.Host.InvalidateAllWindows()
		return
	}
	st.attachView(view, card)
	a.Host.InvalidateAllWindows()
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
