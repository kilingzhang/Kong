package chat

import (
	"math"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
)

const (
	// agentHTMLCardLoadingHeight is a card page's height before it measured
	// itself.
	agentHTMLCardLoadingHeight = 84
	// agentHTMLCardMinHeight keeps a measured card visible.
	agentHTMLCardMinHeight = 24
	// agentChatDefaultFontSize is the chat text size the card styles'
	// genui.DefaultFontSize goes with.
	agentChatDefaultFontSize = 14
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
	h := max(pageHeight, agentHTMLCardMinHeight)
	zoom := c.Zoom()
	if zoom <= 0 {
		zoom = 1
	}
	return float32(h) / zoom
}

// agentHTMLCardStyle is how a card's page was built: Kong's appearance and
// its chat text size. A change rebuilds the page.
type agentHTMLCardStyle struct {
	dark     bool
	fontSize int
}

// agentHTMLCardStyleFor is the page style matching Kong's appearance and
// chat text size: the card's base text grows with the chat's.
func (a *Controller) agentHTMLCardStyleFor(dark bool) agentHTMLCardStyle {
	style := agentHTMLCardStyle{dark: dark}
	if fs := a.Host.ContentFontSize(); fs > 0 {
		style.fontSize = int(math.Round(float64(fs) * genui.DefaultFontSize / agentChatDefaultFontSize))
	}
	return style
}

// agentHTMLCardState is what an HTML card keeps while its element stays
// built: the fragment it shows, the web view showing it, and the heights its
// page reported. Opening the card full screen moves that same page into the
// viewer, so what the user did in the card stays as it was.
type agentHTMLCardState struct {
	mu      sync.Mutex
	gen     uint64
	started bool
	closed  bool
	failed  bool
	// height is the page's height at the conversation's width; fullHeight
	// its height while it shows full screen.
	height     int
	fullHeight int
	fullscreen bool
	// orphaned records that the card's element went while the card showed
	// full screen: the viewer keeps the page until it closes.
	orphaned bool
	style    agentHTMLCardStyle
	view     *mygo.WebView
	card     *genui.Card

	blockID     string
	projectRoot string
	serverID    string
	path        string
	title       string
}

// agentHTMLCardSnapshot is what a card shows this frame.
type agentHTMLCardSnapshot struct {
	view       *mygo.WebView
	height     int
	fullHeight int
	failed     bool
	fullscreen bool
}

// Close destroys the card's web view and stops serving its page, as its
// element goes or its window closes. While the card shows full screen the
// viewer still holds the page, so closing waits for the viewer to close.
func (s *agentHTMLCardState) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	if s.fullscreen {
		s.orphaned = true
		s.mu.Unlock()
		return nil
	}
	s.closeLocked()
	return nil
}

// closeLocked closes the card's resources; s.mu is held and released.
func (s *agentHTMLCardState) closeLocked() {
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
}

// begin reports whether the card should start loading, once per generation,
// and the style to build its page with.
func (s *agentHTMLCardState) begin() (uint64, agentHTMLCardStyle, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.closed {
		return 0, s.style, false
	}
	s.started = true
	return s.gen, s.style, true
}

func (s *agentHTMLCardState) isCurrent(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.gen == gen
}

func (s *agentHTMLCardState) fail(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.gen != gen {
		return false
	}
	s.failed = true
	return true
}

// retry loads a card that could not load again.
func (s *agentHTMLCardState) retry() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.failed {
		return
	}
	s.gen++
	s.started = false
	s.failed = false
}

// restyle records Kong's current page style. When it changed, it drops the
// page so the next frame builds it again in the new style, keeping the last
// height so the conversation does not jump while it reloads.
func (s *agentHTMLCardState) restyle(style agentHTMLCardStyle) bool {
	s.mu.Lock()
	if s.style == style {
		s.mu.Unlock()
		return false
	}
	s.style = style
	s.gen++
	view, card := s.view, s.card
	s.view, s.card = nil, nil
	s.started = false
	s.failed = false
	s.mu.Unlock()
	if view != nil {
		_ = view.Close()
	}
	if card != nil {
		_ = card.Close()
	}
	return true
}

// attach adopts the web view and served page of the fragment for gen. If
// the card closed or moved to a newer generation while loading, the new
// view and card are closed immediately.
func (s *agentHTMLCardState) attach(gen uint64, view *mygo.WebView, card *genui.Card) bool {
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

// noteHeight records the height the page reported, as the full screen
// height while the card shows full screen.
func (s *agentHTMLCardState) noteHeight(gen uint64, height int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.gen != gen {
		return false
	}
	target := &s.height
	if s.fullscreen {
		target = &s.fullHeight
	}
	if *target == height {
		return false
	}
	*target = height
	return true
}

func (s *agentHTMLCardState) snapshot() agentHTMLCardSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return agentHTMLCardSnapshot{
		view: s.view, height: s.height, fullHeight: s.fullHeight,
		failed: s.failed, fullscreen: s.fullscreen,
	}
}

// enterFullscreen hands the card's page to the full screen viewer.
func (s *agentHTMLCardState) enterFullscreen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.fullscreen = true
	s.fullHeight = 0
	return true
}

// exitFullscreen gives the page back to the card in the conversation, or
// closes it when that card's element went meanwhile.
func (s *agentHTMLCardState) exitFullscreen() {
	s.mu.Lock()
	if !s.fullscreen {
		s.mu.Unlock()
		return
	}
	s.fullscreen = false
	s.fullHeight = 0
	if s.orphaned && !s.closed {
		s.closeLocked()
		return
	}
	s.mu.Unlock()
}

// syncAgentHTMLCard keeps a card's page in Kong's current style and starts
// loading it when it has none. Both the card and the full screen viewer
// call it, so a card whose element went still reloads while it shows full
// screen.
func (a *Controller) syncAgentHTMLCard(st *agentHTMLCardState, style agentHTMLCardStyle) {
	st.restyle(style)
	if gen, style, ok := st.begin(); ok {
		a.startAgentHTMLCardLoad(st, gen, style)
	}
}

// renderAgentHTMLCard shows an HTML fragment in a sandboxed web view that
// follows the page's measured height.
func (a *Controller) renderAgentHTMLCard(c *ui.Context, args agentVisualCardArgs) {
	box := ui.Column(c.Key(args.Key)).FillWidth().MinWidth(0)
	serverID := a.visualCardServerID(args.BlockID)
	st := ui.Local(box, "agent-html-card:"+args.Path, func() agentHTMLCardState {
		return agentHTMLCardState{
			blockID: args.BlockID, projectRoot: args.ProjectRoot,
			serverID: serverID, path: args.Path, title: args.Title,
		}
	})
	if st == nil {
		return
	}
	a.syncAgentHTMLCard(st, a.agentHTMLCardStyleFor(args.T.Dark))
	snap := st.snapshot()
	pageBg := agentVisualCardBackgroundColor(args.T.Dark)
	box.Children(func() {
		switch {
		case snap.failed:
			a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
				T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Key: args.Key + "-notice",
				Title: st.title, Note: args.Tx.AgentVisualizeFailed(), Failed: true,
				OnRetry: func() {
					st.retry()
					a.Host.InvalidateAllWindows()
				},
			})
		case snap.view == nil && snap.height <= 0 && !snap.fullscreen:
			a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
				T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Key: args.Key + "-notice",
				Title: st.title, Note: args.Tx.AgentVisualizeLoading(),
			})
		default:
			height := snap.height
			if height <= 0 {
				height = agentHTMLCardLoadingHeight
			}
			frame := ui.Column(c.Key(args.Key+"-frame")).FillWidth().MinWidth(0).
				Radius(agentVisualCardRadius).Border(agentVisualCardBorder, args.Tones.CardBorder).
				Clip().Background(pageBg)
			frame.Children(func() {
				a.renderAgentVisualCardHeader(c, agentVisualHeaderArgs{
					T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx,
					Key: args.Key + "-hdr", Title: st.title, Bg: pageBg,
					OnFullscreen: func() {
						a.openCardFullscreen(&agentCardFullscreen{
							blockID: args.BlockID, projectRoot: args.ProjectRoot,
							title: st.title, html: st,
						})
					},
				})
				ui.Box(c).FillWidth().Height(1).Background(args.Tones.CardBorder)
				contentH := agentVisualCardContentHeight(c, height)
				switch {
				case snap.fullscreen:
					a.renderAgentVisualFullscreenPlaceholder(c, args.Key+"-away", contentH, args.P, args.Tones, args.Tx)
				case snap.view == nil:
					// The page is being built again in a new style.
					ui.Box(c.Key(args.Key + "-wv-wrap")).FillWidth().MinWidth(0).Height(contentH)
				default:
					ui.Box(c.Key(args.Key + "-wv-wrap")).FillWidth().MinWidth(0).Height(contentH).
						Children(func() {
							ui.WebView(c.Key(args.Key+"-wv"), snap.view).Fill()
						})
				}
			})
		}
	})
}

// startAgentHTMLCardLoad reads the fragment off the UI thread and, on the
// main thread, attaches the page that shows it.
func (a *Controller) startAgentHTMLCardLoad(st *agentHTMLCardState, gen uint64, style agentHTMLCardStyle) {
	go func() {
		fragment, err := a.readAgentVisualFragment(st.serverID, st.path)
		var doc *genui.Document
		if err == nil {
			doc, err = genui.BuildDocument(fragment, genui.DocumentOptions{
				Title: st.title, Dark: style.dark, FontSize: style.fontSize,
			})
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
			a.attachAgentHTMLCard(st, gen, style, doc)
		})
	}()
}

// attachAgentHTMLCard serves the card's page and shows it in a web view
// that follows the card's measurements and asks the app to open links.
func (a *Controller) attachAgentHTMLCard(st *agentHTMLCardState, gen uint64, style agentHTMLCardStyle, doc *genui.Document) {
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
		FollowUp: func(prompt, _ string) {
			a.Host.AgentRunOnMain(func() {
				a.fillAgentVisualFollowup(st.blockID, prompt)
				a.closeCardFullscreen()
			})
		},
	})
	view, err := window.NewWebView(mygo.WebViewOptions{
		URL:               card.URL(),
		Page:              mygo.PageOptions{Untrusted: true},
		BackgroundColor:   agentVisualCardBackground(style.dark),
		ScrollToContainer: true,
	})
	if err != nil {
		_ = card.Close()
		if st.fail(gen) {
			a.Host.InvalidateAllWindows()
		}
		return
	}
	if st.attach(gen, view, card) {
		a.Host.InvalidateAllWindows()
	}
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
