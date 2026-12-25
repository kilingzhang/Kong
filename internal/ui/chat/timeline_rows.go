package chat

import (
	"math"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// turnsTop is where the turns begin in the scrolled part of a chat.
const turnsTop = 18

// paneTurnsView is what of the turns is in view in the frame being built.
type paneTurnsView struct {
	h       float32
	drawAll bool // something in a turn is about to be scrolled to
	holds   bool // a line that was clicked keeps its place
}

// timelineRows is a list inside a turn that can be as long as the work was: the
// steps of an agent, or what a bot said on its own.
type timelineRows struct {
	key   string
	first string // names the first row: with another one, all rows move
	n     int
	gap   float32
	est   func(i int) float32
	draw  func(i int)
}

// renderRows draws the rows that are in view or close to it.
func (pv *PaneView) renderRows(c *ui.Context, rows timelineRows) {
	box := ui.Column(c.Key("rows-" + rows.key)).FillWidth().MinWidth(0).PassThrough()
	view := pv.ScrollAnchor.view
	at, turns := box.Bounds(), pv.ScrollAnchor.turnsHandle.Bounds(c)
	placed := at.W > 0 && turns.W > 0
	opts := kit.VirtualChunkOpts{
		CacheKey: rows.key, KeySig: rows.first, Total: rows.n, Gap: rows.gap,
		ViewH: view.h, FillWidth: true,
		KeepAll:  view.drawAll,
		KeepLive: view.holds || pv.MdLayout.HasChatSelection,
		EstRowH:  rows.est, RenderRow: rows.draw,
	}
	if placed {
		opts.Scroll, opts.ListY = &pv.Scroll, turnsTop+at.Y-turns.Y
		opts.Moved = func(by float32) { pv.scrollAlong(c, by) }
	} else {
		// Where the list stands is known once it is laid out. The turn it came
		// with counts its height until then.
		box.Draw(func(*ui.Painter, ui.Rect) { c.Invalidate() })
	}
	box.Children(func() { kit.RenderVirtualChunks(c, opts) })
}

// scrollAlong keeps what is in view in its place after the text above it turned
// out taller by than expected.
func (pv *PaneView) scrollAlong(c *ui.Context, by float32) {
	sc := &pv.Scroll
	if math.Abs(float64(by)) <= 0.5 || pv.ScrollAnchor.view.holds || sc.Scrolling() ||
		pv.Creating.PinnedBottom || pv.ScrollAnchor.PinnedTopFollow || pv.ScrollAnchor.prependAnchor {
		return
	}
	sc.Y = max(0, min(sc.Y+by, sc.MaxY))
	pv.ScrollAnchor.LastRenderedScrollY += by
	c.Invalidate()
}

func (a *Controller) renderAgentTimelineGroups(c *ui.Context, tc AgentTimelineTraceCtx, groups []AgentTimelineGroup, forceOpen, flattenTools bool, glintProg float32) {
	drawGroup := func(i int) {
		gp := float32(0)
		if i == 0 {
			gp = glintProg
		}
		a.RenderAgentTimelineGroup(c, tc, groups[i], forceOpen, flattenTools, gp)
	}
	if tc.rowGap <= 0 || tc.Pv == nil || len(groups) == 0 {
		for i := range groups {
			drawGroup(i)
		}
		return
	}
	rowH := kit.TraceRowSize(c, 26)
	tc.Pv.renderRows(c, timelineRows{
		key: tc.BlockID + ":" + tc.TraceKey + ":groups:" + groups[0].Key, first: groups[0].Key, n: len(groups), gap: tc.rowGap,
		est: func(i int) float32 {
			switch g := groups[i]; {
			case g.Kind == AgentTimelineText && len(g.Items) > 0 && g.Items[0] != nil:
				return estimateTextHeight(g.Items[0].Text, tc.Pv.MdLayout.ChatViewportBounds.W)
			case g.Kind == AgentTimelineTools && flattenTools:
				return float32(len(g.Items)) * (rowH + tc.rowGap)
			}
			return rowH
		},
		draw: drawGroup,
	})
}

// beginTurns forgets which turns the last frame drew, before drawing n of them.
func (m *paneMarkdownLayoutCache) beginTurns(n int) {
	if m.turnElementKeys == nil {
		m.turnElementKeys = make(map[uint64]string, n)
		m.seenTurnKeys = make(map[string]int, n)
		m.seenTraceKeys = make(map[string]int, n)
		return
	}
	clear(m.turnElementKeys)
	clear(m.seenTurnKeys)
	clear(m.seenTraceKeys)
}
