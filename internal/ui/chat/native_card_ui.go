package chat

import (
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui"
	"kong/internal/genui/answerui"
	"kong/internal/ui/chat/answerview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// nativeCardTitle is the title a loaded card shows.
func nativeCardTitle(spec *genui.UISpec, fallback string) string {
	if spec != nil {
		if title := strings.TrimSpace(spec.Title); title != "" {
			return title
		}
	}
	return fallback
}

type answerViewHost struct {
	look
	block string
}

func (h answerViewHost) Invalidate() { h.Host.InvalidateAllWindows() }

func (h answerViewHost) FollowUp(prompt string) {
	h.fillAgentVisualFollowup(h.block, prompt)
	h.closeCardFullscreen()
}

func (h answerViewHost) CardHeader(key, title, subtitle string, onFullscreen func()) {
	h.cardHeader(key, title, subtitle, s.Color{}, onFullscreen)
}

// answerView is how the components of an answer draw in the chat of a block.
func (l look) answerView(block string, state *answerview.State) answerview.View {
	return answerview.View{
		Host: answerViewHost{l, block}, State: state, T: l.T, P: l.P, Tones: l.Tones, Tx: l.Tx,
		Touch: kit.UsesTouchControls(), Surface: l.P.Pane, Scale: l.agentCardTextScale(),
	}
}

// nativeCardNow is how far a card render_ui saved has come.
type nativeCardNow struct {
	Failed, Loaded  bool
	Title, Subtitle string
}

func (v visualCard) native() {
	server := v.visualCardServerID(v.Blk.ID)
	st := live.Keep(v.Key+":"+v.Path, func() agentNativeCardState {
		return agentNativeCardState{serverID: server, path: v.Path, title: v.Title}
	})
	live.Sync(func() {
		if gen, ok := st.beginLoad(); ok {
			v.startAgentNativeCardLoad(st, gen)
		}
	})
	now := func() nativeCardNow {
		spec, _, failed := st.snapshot()
		now := nativeCardNow{Failed: failed, Loaded: spec != nil, Title: nativeCardTitle(spec, v.Title)}
		if spec != nil {
			now.Subtitle = spec.Subtitle
		}
		return now
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		room := kit.Space()
		live.From(now, func(now nativeCardNow) {
			if now.Failed || !now.Loaded {
				v.nativeNotice(st, v.Title, now.Failed)
				return
			}
			view := v.answerView(v.Blk.ID, &st.view)
			view.MdOpts, view.KeyPfx = v.MdOpts, v.Key+"-nb"
			if view.MdOpts == nil {
				view.MdOpts = v.answerMarkdown(v.place())
			}
			view.Width = func() float32 { return room().Width }
			view.OnFullscreen = func(path string) {
				v.openCardFullscreen(&agentCardFullscreen{
					blockID: v.Blk.ID, projectRoot: v.Root, title: now.Title, subtitle: now.Subtitle, native: st, nativePath: path,
				})
			}
			answerview.Draw(view, func() []answerui.Node {
				_, nodes, _ := st.snapshot()
				return nodes
			})
		})
	})
}

// nativeNotice says that a card of components loads, or that it could not.
func (l look) nativeNotice(source nativeCardSource, title string, failed bool) {
	if !failed {
		l.cardNotice(title, l.Tx.AgentNativeCardLoading())
		return
	}
	l.cardProblem(title, l.Tx.AgentNativeCardFailed(), source.retry)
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
