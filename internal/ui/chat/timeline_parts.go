package chat

import (
	"strconv"

	"github.com/egoist/mygo/ui"
)

// turnPartSize is how many segments of a turn are drawn, or left out while
// they are off screen, together. An agent that wakes by itself puts hundreds of
// replies into the turn of one message, so leaving out whole turns is not enough.
const turnPartSize = 8

// turnParts splits the segments from up to to of a turn into parts. They start
// at fixed places, so that a growing turn only ever changes its last part.
func turnParts(from, to int, yield func(from, to int)) {
	for from < to {
		next := min(to, (from/turnPartSize+1)*turnPartSize)
		yield(from, next)
		from = next
	}
}

func turnPartKey(turnKey string, from int) string {
	return turnKey + "#" + strconv.Itoa(from)
}

// turnMount is a turn, or a part of one, that came back on screen in place of
// a box of height was.
type turnMount struct {
	handle ui.Handle
	was    float32
}

// noteTurnMount remembers a turn that comes back until the frame is laid out,
// when keepPlaceOnMount learns how tall it really is.
func (pv *PaneView) noteTurnMount(key string, prevState uint8, col ui.Element) {
	mount := pv.ScrollAnchor.turnMounts[key]
	if mount == nil {
		if prevState != turnVirtCollapsed || pv.MdLayout.TurnHeights[key] <= 0 {
			return
		}
		if pv.ScrollAnchor.turnMounts == nil {
			pv.ScrollAnchor.turnMounts = make(map[string]*turnMount)
		}
		mount = &turnMount{was: pv.MdLayout.TurnHeights[key]}
		pv.ScrollAnchor.turnMounts[key] = mount
	}
	col.Bind(&mount.handle)
}

// keepPlaceOnMount returns how far the text on screen moved because turns
// above it are not as tall as the boxes that stood for them.
func (pv *PaneView) keepPlaceOnMount(c *ui.Context, viewTop float32) float32 {
	var moved float32
	for _, mount := range pv.ScrollAnchor.turnMounts {
		if b := mount.handle.Bounds(c); b.H > 0 && b.Y < viewTop {
			moved += b.H - mount.was
		}
	}
	clear(pv.ScrollAnchor.turnMounts)
	return moved
}

// forParts is where the parts of the turn that comes next stand. Its first and
// last part always stay: a message held at the top, and the reply being written.
func (st displayTurnLoopState) forParts(segments int, gap float32) displayTurnLoopState {
	st.gap, st.keepEdges = gap, 1
	st.totalTurns = (segments + turnPartSize - 1) / turnPartSize
	return st
}

type turnPartsArgs struct {
	turn     []AgentTurnSegment
	st       *chatTurnSegState
	from, to int
	segIdx   *int
	draw     func(pos int)
	skip     func(seg AgentTurnSegment) // for a segment that is not drawn
}

// renderTurnParts draws the segments from up to to of a turn, with a box in
// place of each part that is off screen.
func (a *Controller) renderTurnParts(c *ui.Context, rc *chatPaneRenderCtx, args turnPartsArgs) {
	pv, sv, st := rc.Pv, rc.Sv, args.st
	turnParts(args.from, args.to, func(from, to int) {
		if from < turnPartSize {
			// The first part always stays, so it needs no column of its own: most
			// turns have no other, and each level makes the layout slower.
			if from == 0 {
				first := turnPartKey(st.turnGroupKey, 0)
				pv.MdLayout.expectPart(first, args.turn[:to], rc.ColMaxW)
				st.parts.estY += pv.MdLayout.TurnHeights[first] + st.parts.gap
			}
			for pos := from; pos < to; pos++ {
				args.draw(pos)
			}
			return
		}
		part := args.turn[from:to]
		key := turnPartKey(st.turnGroupKey, from)
		pv.MdLayout.expectPart(key, part, rc.ColMaxW)
		prevState := pv.MdLayout.turnVirtState[key]
		if h, collapse := shouldCollapseDisplayTurn(pv, sv, part, key, from/turnPartSize, &st.parts); collapse {
			ph := ui.Box(c.Key("turn-part-ph-" + key)).FillWidth().Height(h).Shrink(0)
			pv.MdLayout.measureFirstPart(st, from, ph)
			pv.MdLayout.turnVirtState[key] = turnVirtCollapsed
			agentAdvanceCollapsedTurnBookkeeping(sv, part, st.seenTraceKeys, args.segIdx, st.seenAnswered)
			for _, seg := range part {
				args.skip(seg)
			}
			st.parts.estY += h + st.parts.gap
			return
		}
		col := ui.Column(c.Key("turn-part-" + key)).FillWidth().MinWidth(0).Gap(st.parts.gap).PassThrough()
		pv.MdLayout.measureFirstPart(st, from, col)
		pv.MdLayout.turnElementKeys[col.ID()] = key
		if pv.ScrollAnchor.turnMounts[st.turnGroupKey] == nil { // the turn that comes back counts its parts
			pv.noteTurnMount(key, prevState, col)
		}
		col.Children(func() {
			for pos := from; pos < to; pos++ {
				args.draw(pos)
			}
		})
		recordLiveDisplayTurnHeight(pv, key, len(part), prevState, col, &st.parts)
	})
}

// measureFirstPart learns the height of the first part of a turn from where the
// second one, el, stood in the last frame.
func (m *paneMarkdownLayoutCache) measureFirstPart(st *chatTurnSegState, from int, el ui.Element) {
	if from != turnPartSize {
		return
	}
	at, turn := el.LayoutBounds(), st.bounds()
	if h := at.Y - turn.Y - st.parts.gap; at.W > 0 && turn.W > 0 && h > 0 {
		key := turnPartKey(st.turnGroupKey, 0)
		m.TurnHeights[key], m.turnHeightSegCounts[key] = h, turnPartSize
	}
}

// expectPart counts a part that this chat did not show yet as off screen until
// its place says otherwise, with the height it had or a guess.
func (m *paneMarkdownLayoutCache) expectPart(key string, part []AgentTurnSegment, colW float32) {
	m.expect(key, len(part), func() float32 { return estimateSegmentsHeight(part, colW) })
}

// expectTurn does the same for a turn, such as an older one that just came in.
func (m *paneMarkdownLayoutCache) expectTurn(key string, turn []AgentTurnSegment, colW, segmentGap float32) {
	m.expect(key, len(turn), func() float32 { return m.estimateDisplayTurnHeight(key, turn, colW, segmentGap) })
}

func (m *paneMarkdownLayoutCache) expect(key string, segments int, guess func() float32) {
	if _, shown := m.turnVirtState[key]; shown {
		return
	}
	if m.TurnHeights == nil {
		m.TurnHeights = make(map[string]float32)
		m.turnHeightSegCounts = make(map[string]int)
	}
	if m.turnVirtState == nil {
		m.turnVirtState = make(map[string]uint8)
	}
	if m.TurnHeights[key] <= 0 || m.turnHeightSegCounts[key] != segments {
		m.TurnHeights[key] = guess()
		m.turnHeightSegCounts[key] = segments
	}
	m.turnVirtState[key] = turnVirtCollapsed
}
