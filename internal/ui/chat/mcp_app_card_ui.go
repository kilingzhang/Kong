package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	srvapp "kong/internal/agentsvc/mcpapp"
	"kong/internal/client/agentchat"
	"kong/internal/genui"
	mcpappui "kong/internal/ui/chat/mcpapp"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// agentMcpAppLoadTimeout bounds fetching an app document from its server.
	agentMcpAppLoadTimeout = 20 * time.Second
	// agentMcpAppConfirmDetailBytes bounds the arguments a confirmation shows.
	agentMcpAppConfirmDetailBytes = 800
	// agentMcpAppExpandedMinHeight is the smallest height of an expanded card.
	agentMcpAppExpandedMinHeight = 400
	// agentMcpAppWindowInset keeps an expanded card under the window chrome.
	agentMcpAppWindowInset = 140
)

// agentMcpAppRef reports whether a completed step is an MCP tool call that
// produced an app card, and the reference it carries.
func agentMcpAppRef(it *AgentRenderItem) (*agentproto.McpAppMeta, bool) {
	if it == nil || it.Kind != "mcp_tool" || !it.Completed || it.Status == "running" {
		return nil, false
	}
	switch strings.ToLower(strings.TrimSpace(it.Status)) {
	case "failed", "declined", "interrupted", "canceled", "cancelled", "error":
		return nil, false
	}
	meta := it.McpApp
	if meta == nil || strings.TrimSpace(meta.Server) == "" {
		return nil, false
	}
	if !srvapp.ValidResourceURI(meta.ResourceURI) {
		return nil, false
	}
	return meta, true
}

// agentMcpAppItem is the deliverable predicate for app cards: such a step
// stays visible under a collapsed turn, as built-in visualizations do.
func agentMcpAppItem(it *AgentRenderItem) *agentproto.McpAppMeta {
	meta, _ := agentMcpAppRef(it)
	return meta
}

// agentMcpAppTitle names a card before its document says what it is.
func agentMcpAppTitle(meta *agentproto.McpAppMeta) string {
	if title := strings.TrimSpace(meta.Tool); title != "" {
		return title
	}
	return meta.Server
}

// agentMcpAppCardArgs describe one app card a trace step produced.
type agentMcpAppCardArgs struct {
	T     *ui.Theme
	P     kit.Palette
	Tones kit.AgentTones
	Tx    locales.Messages
	Key   string
	Item  *AgentRenderItem
	Meta  *agentproto.McpAppMeta
	// SessionID and BlockID tie the card to the conversation that shows it.
	SessionID string
	BlockID   string
}

// agentMcpAppCardState is what a card keeps while its element stays built:
// the loaded document, its web view, the host bridge, and the height the app
// last measured.
type agentMcpAppCardState struct {
	mu         sync.Mutex
	gen        uint64
	started    bool
	closed     bool
	failed     bool
	appClosed  bool
	fullscreen bool
	height     int
	view       *mygo.WebView
	card       *genui.Card
	host       *mcpappui.Host

	sessionID string
	itemID    string
	blockID   string
	ownerSID  string
	server    string
	envID     string
	title     string
	dark      bool
}

// Close destroys the card's web view and stops serving its page, as its
// element goes or its window closes.
func (s *agentMcpAppCardState) Close() error {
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
func (s *agentMcpAppCardState) begin() (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.closed || s.appClosed {
		return 0, false
	}
	s.started = true
	return s.gen, true
}

func (s *agentMcpAppCardState) isCurrent(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && !s.appClosed && s.gen == gen
}

func (s *agentMcpAppCardState) fail(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.gen != gen {
		return false
	}
	s.failed = true
	return true
}

// noteTheme records Kong's current appearance and reports whether it changed,
// so the app can reload under the matching color scheme.
func (s *agentMcpAppCardState) noteTheme(dark bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dark == dark {
		return false
	}
	s.dark = dark
	return true
}

func (s *agentMcpAppCardState) isDark() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dark
}

// reloadForTheme drops the served page so the app loads again with the new
// appearance. A closed app stays closed until the user shows it again, and a
// failed load keeps its notice.
func (s *agentMcpAppCardState) reloadForTheme() {
	s.mu.Lock()
	s.gen++
	view, card := s.view, s.card
	s.view, s.card, s.host = nil, nil, nil
	if !s.appClosed && !s.failed {
		s.started = false
		s.height = 0
	}
	s.mu.Unlock()
	if view != nil {
		_ = view.Close()
	}
	if card != nil {
		_ = card.Close()
	}
}

// closeByApp records that the app asked to be torn down. The document stays
// closed until the user asks to show it again.
func (s *agentMcpAppCardState) closeByApp() {
	s.mu.Lock()
	s.appClosed = true
	s.gen++
	s.mu.Unlock()
}

// closeAttached destroys the card's web view and served page, if any.
func (s *agentMcpAppCardState) closeAttached() {
	s.mu.Lock()
	view, card := s.view, s.card
	s.view, s.card, s.host = nil, nil, nil
	s.mu.Unlock()
	if view != nil {
		_ = view.Close()
	}
	if card != nil {
		_ = card.Close()
	}
}

// reopen clears the closed state so the next frame loads the app again.
func (s *agentMcpAppCardState) reopen() {
	s.closeAttached()
	s.mu.Lock()
	s.gen++
	s.appClosed = false
	s.started = false
	s.failed = false
	s.fullscreen = false
	s.height = 0
	s.mu.Unlock()
}

func (s *agentMcpAppCardState) setFullscreen(on bool) {
	s.mu.Lock()
	s.fullscreen = on
	s.mu.Unlock()
}

func (s *agentMcpAppCardState) isFullscreen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fullscreen
}

func (s *agentMcpAppCardState) exitFullscreen() (*mygo.WebView, *mcpappui.Host, bool) {
	s.mu.Lock()
	was := s.fullscreen
	s.fullscreen = false
	view, host := s.view, s.host
	s.mu.Unlock()
	return view, host, was
}

// attachView adopts the web view, served page, and host bridge of the app for
// gen. If the card closed or moved to a newer generation while loading, the
// new view and card are closed immediately.
func (s *agentMcpAppCardState) attachView(gen uint64, view *mygo.WebView, card *genui.Card, host *mcpappui.Host) bool {
	s.mu.Lock()
	if s.closed || s.appClosed || s.gen != gen {
		s.mu.Unlock()
		_ = view.Close()
		_ = card.Close()
		return false
	}
	prevView, prevCard := s.view, s.card
	s.view, s.card, s.host = view, card, host
	s.mu.Unlock()
	if prevView != nil {
		_ = prevView.Close()
	}
	if prevCard != nil {
		_ = prevCard.Close()
	}
	return true
}

func (s *agentMcpAppCardState) snapshotTitle() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.title
}

func (s *agentMcpAppCardState) noteHeight(gen uint64, height int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.gen != gen || s.height == height {
		return false
	}
	s.height = height
	return true
}

// snapshot is what the card shows this frame.
func (s *agentMcpAppCardState) snapshot() (view *mygo.WebView, height int, failed, appClosed, fullscreen bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.view, s.height, s.failed, s.appClosed, s.fullscreen
}

// renderAgentMcpAppStep shows a step that produced an MCP App as the app
// itself instead of as a tool row. It reports whether the step was one.
func (a *Controller) renderAgentMcpAppStep(c *ui.Context, args AgentTraceToolStepArgs) bool {
	meta, ok := agentMcpAppRef(args.Item)
	if !ok {
		return false
	}
	sessionID := ""
	if blk := a.Host.EnsureLayout().Blocks[args.BlockID]; blk != nil {
		sessionID = blk.SessionID
	}
	if sessionID == "" {
		return false
	}
	a.renderAgentMcpAppCard(c, agentMcpAppCardArgs{
		T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
		Key:  "trace-mcpapp-" + agentchat.ItemKey(args.Item),
		Item: args.Item, Meta: meta,
		SessionID: sessionID, BlockID: args.BlockID,
	})
	return true
}

// renderAgentMcpAppCard shows one app card. The card loads the document its
// tool call produced and lets the app talk to its MCP server and to the
// conversation through Kong.
func (a *Controller) renderAgentMcpAppCard(c *ui.Context, args agentMcpAppCardArgs) {
	box := ui.Column(c.Key(args.Key)).FillWidth().MinWidth(0)
	st := ui.Local(box, "agent-mcpapp:"+agentchat.ItemKey(args.Item), func() agentMcpAppCardState {
		ownerSID, _ := kit.SplitServerEntityID(args.SessionID)
		return agentMcpAppCardState{
			sessionID: args.SessionID, itemID: args.Item.ID, blockID: args.BlockID,
			ownerSID: ownerSID, server: args.Meta.Server, envID: args.Meta.EnvironmentID,
			title: agentMcpAppTitle(args.Meta), dark: args.T.Dark,
		}
	})
	if st == nil {
		return
	}
	if st.noteTheme(args.T.Dark) {
		st.reloadForTheme()
	}
	if gen, ok := st.begin(); ok {
		a.startAgentMcpAppLoad(st, gen, args.Meta)
	}
	view, height, failed, appClosed, fullscreen := st.snapshot()
	box.Children(func() {
		switch {
		case appClosed:
			a.renderAgentMcpAppClosed(c, args, st)
		case failed:
			a.renderAgentVisualCardNotice(c, agentVisualCardArgs{
				T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Key: args.Key,
			}, &agentVisualCardState{title: st.snapshotTitle()}, args.Tx.AgentVisualizeFailed())
		case view == nil:
			a.renderAgentVisualCardNotice(c, agentVisualCardArgs{
				T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Key: args.Key,
			}, &agentVisualCardState{title: st.snapshotTitle()}, args.Tx.AgentMcpAppLoading())
		default:
			if fullscreen {
				c.OnWindowShortcut(0, ui.KeyEscape, func() {
					a.exitMcpAppFullscreen(st)
				})
				height = agentMcpAppExpandedHeight(a.Host.MainWindow())
				frame := ui.Column(c.Key(args.Key+"-frame")).FillWidth().MinWidth(0).
					Radius(agentVisualCardRadius).Border(agentVisualCardBorder, args.Tones.CardBorder).
					Clip().Background(agentVisualCardBackgroundColor(args.T.Dark))
				frame.Children(func() {
					a.renderAgentMcpAppFullscreenBar(c, args, st)
					ui.Box(c).FillWidth().Height(1).Background(args.Tones.CardBorder)
					ui.Box(c.Key(args.Key+"-wv-wrap")).FillWidth().MinWidth(0).
						Height(agentVisualCardContentHeight(c, max(height-34, 160))).
						Children(func() {
							ui.WebView(c.Key(args.Key+"-wv"), view).Fill()
						})
				})
			} else {
				if height <= 0 {
					// The shell starts the frame at the protocol's default height, so
					// the box matches it until the app measures itself.
					height = srvapp.DefaultHeight
				}
				frame := ui.Box(c.Key(args.Key+"-frame")).FillWidth().MinWidth(0).
					Height(agentVisualCardFrameHeight(c, height)).
					Radius(agentVisualCardRadius).Border(agentVisualCardBorder, args.Tones.CardBorder).
					Clip().Background(args.Tones.CardBg)
				frame.Children(func() {
					ui.WebView(c.Key(args.Key+"-wv"), view).Fill()
				})
			}
		}
	})
}

func (a *Controller) exitMcpAppFullscreen(st *agentMcpAppCardState) {
	if st == nil {
		return
	}
	view, host, was := st.exitFullscreen()
	if !was {
		return
	}
	if host != nil {
		host.SetDisplayMode("inline")
	}
	if view != nil {
		if page := view.Page(); page != nil {
			_, _ = page.Eval("window.kongMcpSetDisplayMode && window.kongMcpSetDisplayMode('inline')")
		}
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) renderAgentMcpAppFullscreenBar(c *ui.Context, args agentMcpAppCardArgs, st *agentMcpAppCardState) {
	title := strings.TrimSpace(st.snapshotTitle())
	if title == "" {
		title = strings.TrimSpace(args.Meta.Server)
	}
	hdr := ui.Row(c.Key(args.Key+"-fs-bar")).FillWidth().MinWidth(0).Padding(7, 12).Gap(8).
		AlignItems(ui.Center).Background(args.Tones.CardBg)
	hdr.Children(func() {
		ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(args.P.Text).
			Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		exitLabel := args.Tx.AgentMcpAppExitFullscreen()
		btn := ui.ButtonBase(c.Key(args.Key+"-exit-fs")).Height(24).Padding(0, 9).
			Radius(6).Center().Shrink(0).Border(0.5, args.Tones.CardBorder).Label(exitLabel)
		switch {
		case btn.Pressed():
			btn.Background(args.P.Accent.Alpha(0.16))
		case kit.TouchHover(c, btn):
			btn.Background(args.P.Accent.Alpha(0.09))
		default:
			btn.Background(args.Tones.CardBg)
		}
		btn.Children(func() {
			ui.Text(c, exitLabel).FontSize(11).FontWeight(500).TextColor(args.P.Accent).SingleLine()
		})
		btn.OnClick(func() {
			a.exitMcpAppFullscreen(st)
		})
	})
}

// renderAgentMcpAppClosed replaces a torn-down app with a row that brings it
// back, as the protocol's teardown asks.
func (a *Controller) renderAgentMcpAppClosed(c *ui.Context, args agentMcpAppCardArgs, st *agentMcpAppCardState) {
	row := ui.Row(c.Key(args.Key+"-closed")).FillWidth().MinWidth(0).
		Padding(10, 14).Gap(12).AlignItems(ui.Center).
		Background(args.Tones.CardBg).Border(0.5, args.Tones.CardBorder).
		Radius(agentVisualCardRadius)
	row.Children(func() {
		ui.Text(c, args.Tx.AgentMcpAppClosedFmt(st.server)).FontSize(12).
			TextColor(args.Tones.Secondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		btn := ui.ButtonBase(c.Key(args.Key+"-show")).Height(26).Padding(0, 12).
			Radius(7).Center().Shrink(0).Border(0.5, args.Tones.CardBorder).
			Label(args.Tx.AgentMcpAppShow())
		switch {
		case btn.Pressed():
			btn.Background(args.P.Accent.Alpha(0.18))
		case kit.TouchHover(c, btn):
			btn.Background(args.P.Accent.Alpha(0.12))
		default:
			btn.Background(args.Tones.CardBg)
		}
		btn.Children(func() {
			ui.Text(c, args.Tx.AgentMcpAppShow()).FontSize(12).FontWeight(500).
				TextColor(args.P.Accent).SingleLine()
		})
		btn.OnClick(func() {
			st.reopen()
			a.Host.InvalidateAllWindows()
		})
	})
}

// agentMcpAppExpandedHeight is the height of a card the app asked to show
// fullscreen: as tall as the window allows, within the protocol's bounds.
func agentMcpAppExpandedHeight(window *mygo.Window) int {
	height := 1600
	if window != nil {
		if _, h := window.Size(); h > 0 {
			height = h - agentMcpAppWindowInset
		}
	}
	if height < agentMcpAppExpandedMinHeight {
		height = agentMcpAppExpandedMinHeight
	}
	return srvapp.ClampHeight(float64(height))
}

// startAgentMcpAppLoad fetches the app document off the UI thread and, on
// the main thread, attaches the page that runs it.
func (a *Controller) startAgentMcpAppLoad(st *agentMcpAppCardState, gen uint64, meta *agentproto.McpAppMeta) {
	dark := st.isDark()
	go func() {
		doc, err := a.fetchAgentMcpAppDocument(st, meta)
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
			a.attachAgentMcpAppCard(st, gen, dark, doc)
		})
	}()
}

// fetchAgentMcpAppDocument reads the document the app's tool call stored,
// through the server that owns the session.
func (a *Controller) fetchAgentMcpAppDocument(st *agentMcpAppCardState, meta *agentproto.McpAppMeta) (agentproto.McpAppDocument, error) {
	if a.gwMgr == nil {
		return agentproto.McpAppDocument{}, errors.New("no gateway")
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentMcpAppLoadTimeout)
	defer cancel()
	var doc agentproto.McpAppDocument
	_, err := a.gwMgr.CallAgentRPC(ctx, st.ownerSID, "agent.mcp_app.document", agentproto.McpAppDocumentInput{
		SessionID: st.sessionID, ItemID: st.itemID,
		Server: st.server, ResourceURI: meta.ResourceURI, EnvironmentID: meta.EnvironmentID,
	}, &doc)
	if err != nil {
		return agentproto.McpAppDocument{}, err
	}
	if strings.TrimSpace(doc.HTML) == "" {
		return agentproto.McpAppDocument{}, errors.New("the app document is empty")
	}
	return doc, nil
}

// attachAgentMcpAppCard serves the app's page and shows it in a web view
// that follows the app's measurements.
func (a *Controller) attachAgentMcpAppCard(st *agentMcpAppCardState, gen uint64, dark bool, doc agentproto.McpAppDocument) {
	window := a.Host.MainWindow()
	if window == nil {
		if st.fail(gen) {
			a.Host.InvalidateAllWindows()
		}
		return
	}
	proof := newMcpAppProof()
	csp := srvapp.ReadCSP(doc.CSP)
	permissions := srvapp.ReadPermissions(doc.Permissions)
	title := strings.TrimSpace(doc.Title)
	if title == "" {
		title = st.title
	}
	shell, err := genui.BuildMcpAppShell(genui.McpAppShellOptions{
		AppHTML: srvapp.DocumentHTML(doc.HTML, csp, proof),
		Title:   title,
		Proof:   proof,
		Allow:   srvapp.AllowAttribute(permissions),
		Dark:    dark,
	})
	if err != nil {
		if st.fail(gen) {
			a.Host.InvalidateAllWindows()
		}
		return
	}
	theme := "light"
	if dark {
		theme = "dark"
	}
	host := &mcpappui.Host{
		App: mcpappui.App{
			SessionID: st.sessionID, ItemID: st.itemID,
			Server: doc.Server, Tool: doc.Tool, Title: title,
			DisplayMode: doc.DisplayMode,
			ToolInput:   doc.ToolInput, ToolResult: doc.ToolResult,
			CSP: doc.CSP, Permissions: doc.Permissions,
			ReadOnly: doc.ReadOnly, PrefersBorder: doc.PrefersBorder,
			Theme: theme,
		},
		Client:   &agentMcpAppClient{a: a, st: st},
		Surface:  &agentMcpAppSurface{a: a, st: st, tx: a.Host.Msg(), sessionID: st.sessionID},
		Locale:   i18n.Locale(),
		Platform: a.mcpAppPlatform(),
	}
	card := genui.Default.Add(shell, genui.Handlers{
		MCP: host.Handle,
		Height: func(height int) {
			if st.noteHeight(gen, height) {
				a.Host.PostHubUIUpdate(a.Host.InvalidateAllWindows)
			}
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
	if st.attachView(gen, view, card, host) {
		a.Host.InvalidateAllWindows()
	}
}

// newMcpAppProof returns a per-card secret that binds the frame document to
// the shell that hosts it.
func newMcpAppProof() string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("kong-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(raw[:])
}

// agentMcpAppClient is the backend a card's app reaches through the server
// that owns its session.
type agentMcpAppClient struct {
	a  *Controller
	st *agentMcpAppCardState
}

func (c *agentMcpAppClient) CallTool(ctx context.Context, server, tool string, arguments json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	_, err := c.a.gwMgr.CallAgentRPC(ctx, c.st.ownerSID, "agent.mcp_app.call_tool", agentproto.McpAppCallToolInput{
		SessionID: c.st.sessionID, ItemID: c.st.itemID, Server: server,
		EnvironmentID: c.st.envID, Tool: tool, Arguments: arguments,
	}, &out)
	return out, err
}

func (c *agentMcpAppClient) ReadResource(ctx context.Context, server, uri string) (json.RawMessage, error) {
	var out json.RawMessage
	_, err := c.a.gwMgr.CallAgentRPC(ctx, c.st.ownerSID, "agent.mcp_app.read_resource", agentproto.McpAppReadResourceInput{
		SessionID: c.st.sessionID, ItemID: c.st.itemID, Server: server,
		EnvironmentID: c.st.envID, URI: uri,
	}, &out)
	return out, err
}

func (c *agentMcpAppClient) ToolInfo(ctx context.Context, server, name string) (agentproto.McpAppToolInfo, error) {
	var out agentproto.McpAppToolInfo
	_, err := c.a.gwMgr.CallAgentRPC(ctx, c.st.ownerSID, "agent.mcp_app.tool_info", agentproto.McpAppToolInfoInput{
		SessionID: c.st.sessionID, ItemID: c.st.itemID, Server: server, Name: name,
	}, &out)
	return out, err
}

func (c *agentMcpAppClient) UpdateModelContext(ctx context.Context, text string) error {
	_, err := c.a.gwMgr.CallAgentRPC(ctx, c.st.ownerSID, "agent.model_context.set", agentproto.ModelContextInput{
		SessionID: c.st.sessionID, Key: c.st.itemID, Text: text,
	}, nil)
	return err
}

// agentMcpAppSurface is the native side of an app card: dialogs, links,
// turns, files, and the app's display mode.
type agentMcpAppSurface struct {
	a         *Controller
	st        *agentMcpAppCardState
	tx        locales.Messages
	sessionID string
}

func (a *Controller) mcpAppPlatform() string {
	if a != nil && a.Host != nil && !a.Host.IsDesktopPlatform() {
		return "mobile"
	}
	return "desktop"
}

func (a *Controller) isMcpAppToolApproved(sessionID, server, tool string) bool {
	if a == nil || sessionID == "" || server == "" || tool == "" {
		return false
	}
	key := server + "\x00" + tool
	a.cardMu.Lock()
	defer a.cardMu.Unlock()
	return a.mcpAppApprovedTools[sessionID][key]
}

func (a *Controller) approveMcpAppToolForSession(sessionID, server, tool string) {
	if a == nil || sessionID == "" || server == "" || tool == "" {
		return
	}
	key := server + "\x00" + tool
	a.cardMu.Lock()
	if a.mcpAppApprovedTools == nil {
		a.mcpAppApprovedTools = make(map[string]map[string]bool)
	}
	if a.mcpAppApprovedTools[sessionID] == nil {
		a.mcpAppApprovedTools[sessionID] = make(map[string]bool)
	}
	a.mcpAppApprovedTools[sessionID][key] = true
	a.cardMu.Unlock()
}

func (s *agentMcpAppSurface) ConfirmToolCall(ctx context.Context, server, tool, title string, arguments json.RawMessage) bool {
	if s.a.isMcpAppToolApproved(s.sessionID, server, tool) {
		return true
	}
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent:        s.a.Host.MainWindow(),
		Type:          mygo.MessageQuestion,
		Title:         s.tx.AgentMcpAppToolConfirmTitle(),
		Message:       s.tx.AgentMcpAppToolConfirmMessageFmt(server, title),
		Detail:        mcpAppDetail(arguments),
		Buttons:       []string{s.tx.AgentMcpAppCancel(), s.tx.AgentMcpAppAllow(), s.tx.AgentMcpAppAllowSession()},
		DefaultButton: 0,
		CancelButton:  0,
	})
	if err != nil {
		return false
	}
	if res.Button == 2 {
		s.a.approveMcpAppToolForSession(s.sessionID, server, tool)
		return true
	}
	return res.Button == 1
}

func (s *agentMcpAppSurface) OpenLink(ctx context.Context, url string) error {
	return mygo.Shell.OpenExternal(url)
}

func (s *agentMcpAppSurface) SendMessage(ctx context.Context, text string) error {
	text = strings.TrimSpace(text)
	if text == "" || strings.TrimSpace(s.sessionID) == "" {
		return errors.New("the conversation is not available")
	}
	s.a.Host.AgentRunOnMain(func() {
		s.a.AgentQuickSendTurn(s.sessionID, text, "", "")
	})
	return nil
}

func (s *agentMcpAppSurface) SaveDownloads(ctx context.Context, files []mcpappui.Download) error {
	if len(files) == 0 {
		return nil
	}
	if s.a != nil && s.a.Host != nil && !s.a.Host.IsDesktopPlatform() {
		for _, file := range files {
			if err := saveMcpAppDownloadCopy(file); err != nil {
				return err
			}
		}
		return nil
	}
	if len(files) == 1 {
		file := files[0]
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      s.a.Host.MainWindow(),
			Title:       s.tx.AgentMcpAppSaveFileTitle(),
			DefaultPath: file.Name,
			Message:     s.tx.AgentMcpAppSaveFileMessageFmt(s.st.server),
		})
		if err != nil {
			return err
		}
		if strings.TrimSpace(path) == "" {
			return mcpappui.Decline("Declined by the user.")
		}
		return os.WriteFile(path, file.Bytes, 0o644)
	}
	dirs, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:    s.a.Host.MainWindow(),
		Title:     s.tx.AgentMcpAppSaveFilesTitle(),
		Message:   s.tx.AgentMcpAppSaveFileMessageFmt(s.st.server),
		Directory: true,
	})
	if err != nil {
		return err
	}
	if len(dirs) == 0 || strings.TrimSpace(dirs[0]) == "" {
		return mcpappui.Decline("Declined by the user.")
	}
	dir := dirs[0]
	for _, file := range files {
		if err := writeMcpAppDownload(dir, file); err != nil {
			return err
		}
	}
	return nil
}

func saveMcpAppDownloadCopy(file mcpappui.Download) error {
	name := strings.TrimSpace(file.Name)
	if name == "" {
		name = "download"
	}
	ext := filepath.Ext(name)
	tmp, err := os.CreateTemp("", "kong-mcp-*"+ext)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(file.Bytes); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	saved, err := mygo.Dialog.SaveCopy(tmpPath, name)
	if err != nil {
		return err
	}
	if strings.TrimSpace(saved) == "" {
		return mcpappui.Decline("Declined by the user.")
	}
	return nil
}

// writeMcpAppDownload saves one file into dir without replacing an existing
// one: a taken name gains a numbered suffix.
func writeMcpAppDownload(dir string, file mcpappui.Download) error {
	name := strings.TrimSpace(file.Name)
	if name == "" {
		name = "download"
	}
	path := filepath.Join(dir, name)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		_, err := os.Stat(path)
		if os.IsNotExist(err) {
			break
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		path = filepath.Join(dir, fmt.Sprintf("%s %d%s", base, i, ext))
	}
	return os.WriteFile(path, file.Bytes, 0o644)
}

func (s *agentMcpAppSurface) RequestDisplayMode(ctx context.Context, mode string) string {
	if mode != "fullscreen" {
		s.st.setFullscreen(false)
	} else {
		s.st.setFullscreen(true)
	}
	s.a.Host.PostHubUIUpdate(s.a.Host.InvalidateAllWindows)
	return mode
}

func (s *agentMcpAppSurface) RequestTeardown() {
	if s.st.isFullscreen() {
		s.st.setFullscreen(false)
	} else {
		s.st.closeByApp()
		s.a.Host.AgentRunOnMain(s.st.closeAttached)
	}
	s.a.Host.PostHubUIUpdate(s.a.Host.InvalidateAllWindows)
}

// mcpAppDetail is the arguments preview a confirmation shows.
func mcpAppDetail(arguments json.RawMessage) string {
	raw := strings.TrimSpace(string(arguments))
	if raw == "" || raw == "{}" {
		return ""
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, arguments); err != nil {
		compact.Reset()
		compact.WriteString(raw)
	}
	text := compact.String()
	if utf8.RuneCountInString(text) > agentMcpAppConfirmDetailBytes {
		runes := []rune(text)
		text = string(runes[:agentMcpAppConfirmDetailBytes]) + "…"
	}
	return text
}
