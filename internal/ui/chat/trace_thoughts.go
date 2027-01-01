package chat

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/streamreveal"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

const (
	agentLiveThoughtMaxHeight        float32 = 180
	agentLiveThoughtCompactMaxHeight float32 = 112
	agentThoughtExpandedMaxHeight    float32 = 320
)

// thoughtFold is a line that says how long the agent thinks or thought, over what
// it thought.
type thoughtFold struct {
	chatPane
	// Key is that of its group, see chatPane.group.
	Key   string
	Items func() []*AgentRenderItem
	Runs  func() bool
	// Ms is how long it took once it is over.
	Ms func() int64
	// Opens says that it is open while nobody closed it, and Short that it then
	// has little room.
	Opens, Short func() bool
}

// thoughtsSay reports whether there is anything to read.
func thoughtsSay(items []*AgentRenderItem) bool {
	for _, item := range items {
		if agentThoughtHasRenderableContent(item) {
			return true
		}
	}
	return false
}

// isOpen follows what the user wants, and otherwise what the trace does.
func (th thoughtFold) isOpen() bool {
	return AgentResolveGroupExpanded(th.group(th.Key), th.Opens()) && thoughtsSay(th.Items())
}

// pulls loads what of the thoughts did not come with the chat, while open says
// that they show. A quote of one opens it.
func (th thoughtFold) pulls(open func() bool) {
	live.Sync(func() {
		if th.Pv.Reveal.waitsFor(th.Items()) {
			th.group(th.Key).Override = 1
		}
		if !open() || th.sid() == "" {
			return
		}
		for _, item := range th.Items() {
			if item != nil && item.DetailMeta.DetailTruncated && !item.DetailMeta.DetailLoading && !item.DetailMeta.DetailError {
				th.agentPullItemDetailDeferred(th.sid(), item.TurnID, item.ID)
			}
		}
	})
}

func (th thoughtFold) render() {
	gs, clock := th.group(th.Key), ticks(th.Runs)
	open := live.Of(th.isOpen)
	th.pulls(open)
	ui.Column().Style(s.MinWidth(0)).Children(func() {
		row := foldLine{
			chatPane: th.chatPane, Key: "work-label-" + th.Key, Shines: th.Runs, Open: open, Turn: th.turn,
			Can: live.Of(func() bool { return thoughtsSay(th.Items()) }),
			Label: live.Of(func() string {
				if th.Runs() {
					return th.thinkingFor(th.runsFor(gs, clock))
				}
				if ms := th.Ms(); ms > 0 {
					return th.Tx.AgentThoughtFor(FormatAgentWorkDuration(ms))
				}
				return th.Tx.AgentThoughtDone()
			}),
			Before: func() { live.Show(th.Runs, func() { th.traceLoader(tracePlain) }) },
		}.render()
		th.Pv.showsSteps(row, th.Items)
		th.traceBody("body", open, func() {
			th.scroller(3, func() float32 {
				if th.Short() && gs.Override <= 0 {
					return agentLiveThoughtMaxHeight
				}
				return agentThoughtExpandedMaxHeight
			}, th.Runs)
		})
	})
}

// runsFor is how long the last of the thoughts goes on.
func (th thoughtFold) runsFor(gs *AgentTimelineGroupState, clock func() time.Time) int64 {
	items, last := th.Items(), ""
	if n := len(items); n > 0 && items[n-1] != nil {
		last = agentchat.ItemKey(items[n-1])
	}
	return gs.thinksFor(clock(), last, items)
}

func (th thoughtFold) turn(open bool) {
	th.group(th.Key).turn(open)
	if !open || th.sid() == "" {
		return
	}
	for _, item := range th.Items() {
		if item != nil && item.DetailMeta.DetailTruncated {
			item.DetailMeta.DetailError = false
			th.AgentPullItemDetail(th.sid(), item.TurnID, item.ID)
		}
	}
}

// scroller is what the agent thought, in a box of its own that scrolls.
// Comes says that it shows the end as more comes.
func (th thoughtFold) scroller(gap float32, high func() float32, comes func() bool) *ui.ScrollState {
	at := th.boxScroll(th.Key)
	kit.FollowsEnd(at, comes)
	view := ui.ScrollView().TrackScroll(at).ScrollbarAxes(false, true).ScrollbarStyle(kit.AgentReqScrollbarStyle(th.Tones))
	box := view.Style(s.MinWidth(0), s.MaxHeight(live.Of(high)))
	th.Pv.scrolls(box, at, th.Items)
	// What the user opened is there to read at once.
	th.Written = th.Written || th.group(th.Key).Override > 0
	box.Children(func() {
		ui.Column().Style(s.MinWidth(0), s.Gap(gap)).Children(func() {
			th.quietText(th.Items, th.Runs)
			live.Show(func() bool { return agentAnyItemDetailTruncated(th.Items()) != nil }, func() {
				if short := live.Which(func() *AgentRenderItem { return agentAnyItemDetailTruncated(th.Items()) }); short != nil {
					th.itemPullStatus(short)
				}
			})
		})
	})
	return at
}

func agentAnyItemDetailTruncated(items []*AgentRenderItem) *AgentRenderItem {
	for _, it := range items {
		if it != nil && it.DetailMeta.DetailTruncated {
			return it
		}
	}
	return nil
}

// quietMarkdown is how the thoughts of an agent read: smaller and paler than what
// it says.
func (l look) quietMarkdown(at textPlace) *markdown.Options {
	opts, p := l.traceMarkdown(at), l.P
	quiet := *opts.Theme
	quiet.FontSize, quiet.LineHeight, quiet.CodeSize = l.Host.ScaledDocFont(kit.FontLabel), 1.52, 0.88
	quiet.Text, quiet.Strong, quiet.Code = p.Text.Alpha(0.54), p.Text.Alpha(0.72), p.Text.Alpha(0.64)
	if l.T.Dark {
		quiet.Text, quiet.Strong, quiet.Code = p.Text.Alpha(0.58), p.Text.Alpha(0.76), p.Text.Alpha(0.68)
	}
	quiet.CodeBackground = s.Transparent
	quiet.BlockSpacing, quiet.ItemSpacing, quiet.ListIndent = 0.42, 0.2, 0.95
	opts.Theme = &quiet
	return opts
}

// quietText is what the agent thought. Every thought is a text of its own: a quote
// is of one of them.
func (cp chatPane) quietText(items func() []*AgentRenderItem, comes func() bool) {
	opts := cp.quietMarkdown(cp.place())
	said := live.Of(func() []*AgentRenderItem {
		var said []*AgentRenderItem
		for _, item := range items() {
			if item != nil && item.ID != "" && agentThoughtItemBody(item) != "" {
				said = append(said, item)
			}
		}
		return said
	})
	ui.Column().Style(s.MinWidth(0), s.Gap(max(2, opts.Theme.BlockSpacing*opts.Theme.FontSize))).Children(func() {
		live.Each(said, agentchat.ItemKey, func(_ string, item func() *AgentRenderItem) {
			it := live.Which(item)
			if it == nil {
				return
			}
			reply := workbench.RenderReply(live.Of(func() string { return citation.ReadableLinks(agentThoughtItemBody(it)) }), comes, streamreveal.Options{Markdown: opts, Written: cp.Written})
			cp.quotable(it, reply.Element.Style(s.MinWidth(0)))
		})
	})
}
