package chat

import (
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
	"kong/internal/ui/kit"
	"kong/locales"
)

const agentExpandedDesktopMaxW = 1040

// agentExpandedCardState holds the currently expanded visual card modal (HTML
// WebView or native UI block card).
type agentExpandedCardState struct {
	mu          sync.Mutex
	open        bool
	blockID     string
	projectRoot string
	serverID    string
	path        string
	title       string
	mode        string
	kind        string
	dark        bool

	nativeSpec *genui.UISpec

	gen     uint64
	started bool
	failed  bool
	height  int
	view    *mygo.WebView
	card    *genui.Card
}

func (s *agentExpandedCardState) closeWebResources() {
	s.mu.Lock()
	s.open = false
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

func (s *agentExpandedCardState) beginHTMLLoad() (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open || s.started {
		return 0, false
	}
	s.started = true
	return s.gen, true
}

func (s *agentExpandedCardState) reloadForTheme(dark bool) bool {
	s.mu.Lock()
	if s.dark == dark {
		s.mu.Unlock()
		return false
	}
	s.dark = dark
	s.gen++
	s.started = false
	s.failed = false
	s.height = 0
	view, card := s.view, s.card
	s.view, s.card = nil, nil
	s.mu.Unlock()
	if view != nil {
		_ = view.Close()
	}
	if card != nil {
		_ = card.Close()
	}
	return true
}

func (s *agentExpandedCardState) attachHTML(gen uint64, view *mygo.WebView, card *genui.Card) bool {
	s.mu.Lock()
	if !s.open || s.gen != gen {
		s.mu.Unlock()
		_ = view.Close()
		_ = card.Close()
		return false
	}
	prevV, prevC := s.view, s.card
	s.view, s.card = view, card
	s.mu.Unlock()
	if prevV != nil {
		_ = prevV.Close()
	}
	if prevC != nil {
		_ = prevC.Close()
	}
	return true
}

func (s *agentExpandedCardState) failHTML(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open || s.gen != gen {
		return false
	}
	s.failed = true
	return true
}

func (s *agentExpandedCardState) noteHTMLHeight(gen uint64, height int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open || s.gen != gen || s.height == height {
		return false
	}
	s.height = height
	return true
}

type agentVisualExpandedOpenOpts struct {
	BlockID     string
	ProjectRoot string
	ServerID    string
	Path        string
	Title       string
	Mode        string
	Kind        string
	Dark        bool
	Spec        *genui.UISpec
}

func (a *Controller) openExpandedCard(opts agentVisualExpandedOpenOpts) {
	if a == nil {
		return
	}
	st := &agentExpandedCardState{
		open:        true,
		blockID:     opts.BlockID,
		projectRoot: opts.ProjectRoot,
		serverID:    opts.ServerID,
		path:        opts.Path,
		title:       opts.Title,
		mode:        opts.Mode,
		kind:        genui.InferFragmentKind(opts.Kind, opts.Path),
		dark:        opts.Dark,
		nativeSpec:  opts.Spec,
	}
	a.cardMu.Lock()
	prev := a.expandedCard
	a.expandedCard = st
	a.cardMu.Unlock()
	if prev != nil {
		prev.closeWebResources()
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) closeExpandedCard() {
	if a == nil {
		return
	}
	a.cardMu.Lock()
	prev := a.expandedCard
	a.expandedCard = nil
	a.cardMu.Unlock()
	if prev != nil {
		prev.closeWebResources()
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) currentExpandedCardForBlock(blockID string) *agentExpandedCardState {
	if a == nil {
		return nil
	}
	a.cardMu.Lock()
	st := a.expandedCard
	a.cardMu.Unlock()
	if st == nil {
		return nil
	}
	st.mu.Lock()
	open := st.open && (st.blockID == "" || st.blockID == blockID)
	st.mu.Unlock()
	if !open {
		return nil
	}
	return st
}

// renderAgentExpandedCardOverlay renders the expanded wide card modal for
// either native block cards or sandboxed HTML cards inside the active pane.
func (a *Controller) renderAgentExpandedCardOverlay(c *ui.Context, rc *chatPaneRenderCtx) {
	if a == nil || rc == nil || rc.Blk == nil {
		return
	}
	st := a.currentExpandedCardForBlock(rc.Blk.ID)
	if st == nil {
		return
	}
	t, p, tones, tx := rc.T, rc.P, rc.Tones, rc.Tx
	st.mu.Lock()
	open, title, mode, kind := st.open, st.title, st.mode, st.kind
	blockID, serverID, path, spec := st.blockID, st.serverID, st.path, st.nativeSpec
	st.mu.Unlock()
	if !open {
		return
	}
	if kind != genui.FragmentKindUI {
		st.reloadForTheme(t.Dark)
		if gen, ok := st.beginHTMLLoad(); ok {
			a.startExpandedHTMLCardLoad(st, gen, t.Dark)
		}
	}

	vp := a.Host.Viewport()
	winW, winH := max(vp.WindowW, 320), max(vp.WindowH, 320)
	insetL, insetR := max(float32(12), vp.SafeLeft+10), max(float32(12), vp.SafeRight+10)
	insetT, insetB := max(float32(14), vp.SafeTop+10), max(float32(14), vp.HWBottom+10)
	modalW := max(260, winW-insetL-insetR)
	if a.Host.IsDesktopPlatform() {
		modalW = min(modalW, agentExpandedDesktopMaxW)
	}
	modalH := max(260, winH-insetT-insetB)
	surf := a.Host.AgentSurfaces(t, p)
	modalBg := surf.PopoverBg
	modalBg.A = 255
	modalBorder := surf.PopoverBorder

	dialogOpen := true
	dialog := ui.DialogBase(c.Key("agent-expanded-card-dialog"), &dialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.54)).Center().
			Padding(insetT, insetR, insetB, insetL)
		panel.Column().Width(modalW).MaxWidthPercent(98).MaxHeight(modalH).
			Background(modalBg).Border(1, modalBorder).Radius(14).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.30)).Clip()
		panel.Children(func() {
			subtitle := ""
			if spec != nil {
				subtitle = spec.Subtitle
			}
			a.renderAgentVisualCardHeader(c, agentVisualHeaderArgs{
				T: t, P: p, Tones: tones, Tx: tx,
				Key: "expanded-card-hdr", Title: title, Subtitle: subtitle,
				Mode: mode, Expanded: true, Bg: modalBg, OnAction: func() { a.closeExpandedCard() },
			})
			ui.Box(c).FillWidth().Height(1).Background(modalBorder)

			if kind == genui.FragmentKindUI {
				if spec == nil {
					a.renderAgentVisualNoticeBody(c, "expanded-native-loading", title, tx.AgentNativeCardLoading(), p, tones, tx)
					return
				}
				compact := !a.Host.IsDesktopPlatform() || modalW < 540
				scr := ui.Scroll(c.Key("expanded-native-scroll")).FillWidth().Grow(1).MinHeight(0).Clip()
				scr.Children(func() {
					ui.Column(c.Key("expanded-native-body")).FillWidth().MinWidth(0).Padding(14, 16).Gap(12).Children(func() {
						bodySt := a.ensureNativeCardState(c, panel, path, mode, blockID, serverID, title)
						a.renderNativeBlocks(c, nativeRenderCtx{
							T: t, P: p, Tones: tones, Tx: tx,
							BlockID: blockID, Compact: compact,
							KeyPfx: "expanded-nb", State: bodySt,
						}, spec.Blocks, "exp", 0)
					})
				})
				return
			}
			a.renderExpandedHTMLModalBody(c, st, title, t.Dark, p, tones, tx)
		})
	})
	if dialog.Dismissed() || !dialogOpen {
		a.closeExpandedCard()
	}
}

func (a *Controller) renderExpandedHTMLModalBody(
	c *ui.Context, st *agentExpandedCardState, title string, dark bool,
	p kit.Palette, tones kit.AgentTones, tx locales.Messages,
) {
	st.mu.Lock()
	view, htmlH, failed := st.view, st.height, st.failed
	st.mu.Unlock()
	switch {
	case failed:
		a.renderAgentVisualNoticeBody(c, "expanded-html-fail", title, tx.AgentVisualizeFailed(), p, tones, tx)
	case view == nil:
		a.renderAgentVisualNoticeBody(c, "expanded-html-load", title, tx.AgentVisualizeLoading(), p, tones, tx)
	default:
		if htmlH <= 0 {
			htmlH = 320
		}
		frameH := agentVisualCardContentHeight(c, max(htmlH, 160))
		scr := ui.Scroll(c.Key("expanded-html-scroll")).FillWidth().Grow(1).MinHeight(0)
		scr.Children(func() {
			ui.Box(c.Key("expanded-html-wv-box")).FillWidth().MinWidth(0).Height(frameH).
				Background(agentVisualCardBackgroundColor(dark)).Children(func() {
				ui.WebView(c.Key("expanded-html-wv"), view).Fill()
			})
		})
	}
}

func (a *Controller) startExpandedHTMLCardLoad(st *agentExpandedCardState, gen uint64, dark bool) {
	st.mu.Lock()
	sid, path, title, blockID := st.serverID, st.path, st.title, st.blockID
	st.mu.Unlock()
	go func() {
		fragment, err := a.readAgentVisualFragment(sid, path)
		var doc *genui.Document
		if err == nil {
			doc, err = genui.BuildDocumentThemed(fragment, title, dark)
		}
		a.Host.AgentRunOnMain(func() {
			window := a.Host.MainWindow()
			if err != nil || window == nil {
				if st.failHTML(gen) {
					a.Host.InvalidateAllWindows()
				}
				return
			}
			card := genui.Default.Add(doc, genui.Handlers{
				Height: func(height int) {
					if st.noteHTMLHeight(gen, height) {
						a.Host.PostHubUIUpdate(a.Host.InvalidateAllWindows)
					}
				},
				Open: func(href string) {
					a.Host.AgentRunOnMain(func() { _ = mygo.Shell.OpenExternal(href) })
				},
				FollowUp: func(prompt, _ string) {
					a.Host.AgentRunOnMain(func() {
						a.fillAgentVisualFollowup(blockID, prompt)
						a.closeExpandedCard()
					})
				},
			})
			view, viewErr := window.NewWebView(mygo.WebViewOptions{
				URL: card.URL(), Page: mygo.PageOptions{Untrusted: true},
				BackgroundColor: agentVisualCardBackground(dark), ScrollToContainer: true,
			})
			if viewErr != nil {
				_ = card.Close()
				if st.failHTML(gen) {
					a.Host.InvalidateAllWindows()
				}
				return
			}
			if st.attachHTML(gen, view, card) {
				a.Host.InvalidateAllWindows()
			}
		})
	}()
}

type agentVisualHeaderArgs struct {
	T        *ui.Theme
	P        kit.Palette
	Tones    kit.AgentTones
	Tx       locales.Messages
	Key      string
	Title    string
	Subtitle string
	Mode     string
	Expanded bool
	Bg       ui.Color
	OnAction func()
}

func (a *Controller) renderAgentVisualCardHeader(c *ui.Context, args agentVisualHeaderArgs) {
	title := strings.TrimSpace(args.Title)
	if title == "" {
		title = args.Tx.AgentVisualizeTitle()
	}
	sub := strings.TrimSpace(args.Subtitle)
	padV := float32(7)
	if sub != "" {
		padV = 9
	}
	hdrBg := args.Tones.CardBg
	if args.Bg.A != 0 {
		hdrBg = args.Bg
	}
	hdr := ui.Row(c.Key(args.Key)).FillWidth().MinWidth(0).Padding(padV, 12).Gap(8).
		AlignItems(ui.Center).Background(hdrBg)
	hdr.Children(func() {
		ui.Column(c.Key(args.Key + "-titles")).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c.Key(args.Key + "-title-row")).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(args.P.Text).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if args.Mode == genui.FragmentModeWide {
					ui.Box(c.Key(args.Key+"-wide-badge")).Padding(1, 6).Radius(5).Shrink(0).
						Background(args.P.Accent.Alpha(0.12)).Border(0.5, args.P.Accent.Alpha(0.28)).
						Children(func() {
							ui.Text(c, args.Tx.AgentCardWideBadge()).FontSize(10).FontWeight(500).
								TextColor(args.P.Accent).SingleLine()
						})
				}
			})
			if sub != "" {
				ui.Text(c, sub).FontSize(11).TextColor(args.Tones.Secondary).SingleLine().Ellipsis("…")
			}
		})
		if args.OnAction != nil {
			btnLabel := args.Tx.AgentCardExpand()
			if args.Expanded {
				btnLabel = args.Tx.AgentCardCollapse()
			}
			btn := ui.ButtonBase(c.Key(args.Key+"-btn")).Height(24).Padding(0, 9).
				Radius(6).Center().Shrink(0).Border(0.5, args.Tones.CardBorder).Label(btnLabel)
			switch {
			case btn.Pressed():
				btn.Background(args.P.Accent.Alpha(0.16))
			case kit.TouchHover(c, btn):
				btn.Background(args.P.Accent.Alpha(0.09))
			default:
				btn.Background(hdrBg)
			}
			btn.Children(func() {
				ui.Text(c, btnLabel).FontSize(11).FontWeight(500).TextColor(args.P.Accent).SingleLine()
			})
			btn.OnClick(args.OnAction)
		}
	})
}
