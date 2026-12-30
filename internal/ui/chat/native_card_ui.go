package chat

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/genui"
	"kong/internal/genui/answerui"
	"kong/internal/ui/chat/answerview"
	"kong/internal/ui/kit"
	"kong/locales"
)

// agentNativeCardState loads a card render_ui saved, reads it into the
// answer UI component tree, and keeps the state its components share
// between the card in the conversation and the full screen viewer.
type agentNativeCardState struct {
	mu       sync.Mutex
	gen      uint64
	started  bool
	failed   bool
	spec     *genui.UISpec
	nodes    []answerui.Node
	blockID  string
	serverID string
	path     string
	title    string

	view answerview.State
}

func (s *agentNativeCardState) beginLoad() (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return 0, false
	}
	s.started = true
	return s.gen, true
}

func (s *agentNativeCardState) finishLoad(gen uint64, spec *genui.UISpec, nodes []answerui.Node, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != gen {
		return false
	}
	if err != nil {
		s.failed = true
		return true
	}
	s.spec, s.nodes = spec, nodes
	s.failed = false
	return true
}

// retry reads a card that could not load again.
func (s *agentNativeCardState) retry() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.failed {
		return
	}
	s.gen++
	s.started = false
	s.failed = false
}

func (s *agentNativeCardState) snapshot() (spec *genui.UISpec, nodes []answerui.Node, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spec, s.nodes, s.failed
}

// nativeCardSource is a tree of answer UI components the full screen viewer
// shows: a card render_ui saved, or a kong-ui block of an answer.
type nativeCardSource interface {
	// nativeSnapshot returns the tree, or whether it is still loading or
	// failed to.
	nativeSnapshot() (nodes []answerui.Node, loading, failed bool)
	viewState() *answerview.State
	// dispatcher runs the tree's event handlers; nil for a saved card.
	dispatcher() func(id int, arg any)
	retry()
}

func (s *agentNativeCardState) nativeSnapshot() ([]answerui.Node, bool, bool) {
	spec, nodes, failed := s.snapshot()
	return nodes, spec == nil && !failed, failed
}

func (s *agentNativeCardState) viewState() *answerview.State      { return &s.view }
func (s *agentNativeCardState) dispatcher() func(id int, arg any) { return nil }

func (a *Controller) ensureNativeCardState(el ui.Element, path, blockID, serverID, title string) *agentNativeCardState {
	return ui.Local(el, "agent-native-state:"+path, func() agentNativeCardState {
		return agentNativeCardState{blockID: blockID, serverID: serverID, path: path, title: title}
	})
}

// nativeCardTitle is the title a loaded card shows.
func nativeCardTitle(spec *genui.UISpec, fallback string) string {
	if spec != nil {
		if title := strings.TrimSpace(spec.Title); title != "" {
			return title
		}
	}
	return fallback
}

// agentNativeCardMarkdown is how text inside a card renders: as the
// conversation's Markdown.
func (a *Controller) agentNativeCardMarkdown(c *ui.Context, t *ui.Theme, pv *PaneView, blockID, projectRoot string, tx locales.Messages) *markdown.Options {
	return a.AgentMarkdownOptions(c, t, pv, blockID, projectRoot, tx, AgentMarkdownChatStyle)
}

// answerViewHost is what an answer's components need from the chat: the
// conversation's composer, haptics, and its cards' header.
type answerViewHost struct {
	a       *Controller
	blockID string
	t       *ui.Theme
	p       kit.Palette
	tones   kit.AgentTones
	tx      locales.Messages
}

func (h answerViewHost) Invalidate()                   { h.a.Host.InvalidateAllWindows() }
func (h answerViewHost) HapticSelection(c *ui.Context) { h.a.Host.TouchHapticSelection(c) }
func (h answerViewHost) HapticSuccess(c *ui.Context)   { h.a.Host.TouchHapticSuccess(c) }
func (h answerViewHost) GlideAnim() ui.Animation       { return h.a.Host.AgentScrollGlideAnim() }
func (h answerViewHost) MotionDisabled(c *ui.Context) bool {
	return h.a.Host.AgentMotionDisabled(c)
}
func (h answerViewHost) ControlSize(c *ui.Context, base float32) float32 {
	return h.a.Host.TouchControlSize(c, base)
}

func (h answerViewHost) FollowUp(prompt string) {
	h.a.fillAgentVisualFollowup(h.blockID, prompt)
	h.a.closeCardFullscreen()
}

func (h answerViewHost) CardHeader(c *ui.Context, key, title, subtitle string, onFullscreen func()) {
	h.a.renderAgentVisualCardHeader(c, agentVisualHeaderArgs{
		T: h.t, P: h.p, Tones: h.tones, Tx: h.tx, Key: key, Title: title, Subtitle: subtitle,
		OnFullscreen: onFullscreen,
	})
}

func (a *Controller) renderAgentNativeCard(c *ui.Context, args agentVisualCardArgs) {
	box := ui.Column(c.Key(args.Key)).FillWidth().MinWidth(0)
	serverID := a.visualCardServerID(args.BlockID)
	st := a.ensureNativeCardState(box, args.Path, args.BlockID, serverID, args.Title)
	if st == nil {
		return
	}
	if gen, ok := st.beginLoad(); ok {
		a.startAgentNativeCardLoad(st, gen)
	}
	spec, nodes, failed := st.snapshot()
	box.Children(func() {
		switch {
		case failed:
			a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
				T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Key: args.Key + "-failed",
				Title: args.Title, Note: args.Tx.AgentNativeCardFailed(), Failed: true,
				OnRetry: func() {
					st.retry()
					a.Host.InvalidateAllWindows()
				},
			})
		case spec == nil:
			a.renderAgentVisualNotice(c, agentVisualNoticeArgs{
				T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Key: args.Key + "-loading",
				Title: args.Title, Note: args.Tx.AgentNativeCardLoading(),
			})
		default:
			title := nativeCardTitle(spec, args.Title)
			mdOpts := args.MdOpts
			if mdOpts == nil {
				mdOpts = a.agentNativeCardMarkdown(c, args.T, args.Pv, args.BlockID, args.ProjectRoot, args.Tx)
			}
			openFullscreen := func(path string) {
				a.openCardFullscreen(&agentCardFullscreen{
					blockID: args.BlockID, projectRoot: args.ProjectRoot,
					title: title, subtitle: spec.Subtitle, native: st, nativePath: path,
				})
			}
			answerview.Draw(c, answerview.View{
				Host:  answerViewHost{a: a, blockID: args.BlockID, t: args.T, p: args.P, tones: args.Tones, tx: args.Tx},
				State: &st.view, T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, MdOpts: mdOpts,
				Width: a.nativeInlineContentWidth(box.Bounds().W), Touch: a.Host.UseTouchUI(c),
				Surface: args.P.Pane, Scale: a.agentCardTextScale(), KeyPfx: args.Key + "-nb",
				OnFullscreen: openFullscreen,
			}, nodes)
		}
	})
}

// nativeInlineContentWidth is the width a card has: what it measured in the
// frame before, or, for its first layout, the answer column's width as the
// viewport suggests. MyGo builds the frame again when the measure changes,
// so the estimate never shows.
func (a *Controller) nativeInlineContentWidth(measured float32) float32 {
	if measured > 1 {
		return measured
	}
	vp := a.Host.Viewport()
	if vp.PhoneLayout || (vp.WindowW > 0 && vp.WindowW < 600) {
		return max(240, vp.WindowW-32)
	}
	return 720
}

func (a *Controller) startAgentNativeCardLoad(st *agentNativeCardState, gen uint64) {
	go func() {
		raw, err := a.readAgentVisualFragment(st.serverID, st.path)
		var spec *genui.UISpec
		var nodes []answerui.Node
		if err == nil {
			spec, err = genui.ValidateUISpec(raw)
		}
		if err == nil {
			var r *answerui.Render
			if r, err = answerui.FromUISpec(spec); err == nil {
				nodes = r.Nodes
				// A card saved without a title takes the one its tool
				// call showed.
				if len(nodes) == 1 && nodes[0].String("title") == "" && st.title != "" {
					nodes[0].Props["title"] = st.title
				}
			}
		}
		a.Host.AgentRunOnMain(func() {
			if st.finishLoad(gen, spec, nodes, err) {
				a.Host.InvalidateAllWindows()
			}
		})
	}()
}

// agentCardTextScale is how much larger than the default the user set the
// conversation's text, which cards follow.
func (a *Controller) agentCardTextScale() float32 {
	size := a.Host.ContentFontSize()
	if size <= 0 {
		return 1
	}
	return max(0.85, min(1.45, size/agentChatDefaultFontSize))
}
