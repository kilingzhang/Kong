package chat

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	turnVirtLiveUnmeasured uint8 = 0
	turnVirtLiveMeasured   uint8 = 1
	turnVirtCollapsed      uint8 = 2
)

type displayTurnLoopState struct {
	bandTop               float32
	bandBot               float32
	collapseTop           float32
	collapseBot           float32
	estY                  float32
	gap                   float32
	keepEdges             int
	totalTurns            int
	canCollapse           bool
	deferLiveCollapse     bool
	deferTrailingCollapse bool
	estYValid             bool
}

// estimateDisplayTurnHeight guesses the height of a turn from what is known of
// its parts, so that the turn and its parts agree on where things stand.
func (m *paneMarkdownLayoutCache) estimateDisplayTurnHeight(key string, turn []AgentTurnSegment, colW, segmentGap float32) float32 {
	var h float32
	turnParts(0, len(turn), func(from, to int) {
		if from > 0 {
			h += segmentGap
		}
		partKey := turnPartKey(key, from)
		if known := m.TurnHeights[partKey]; known > 0 && m.turnHeightSegCounts[partKey] == to-from {
			h += known
		} else {
			h += estimateSegmentsHeight(turn[from:to], colW)
		}
	})
	return h
}

func estimateCharsPerLine(colW float32) float32 {
	return max(float32(28), (max(colW, 240)-44)/8.2)
}

func estimateTextHeight(text string, colW float32) float32 {
	lines := float32(1+strings.Count(text, "\n")) + float32(len(text))/estimateCharsPerLine(colW)
	return max(float32(56), 24+lines*21)
}

func estimateSegmentsHeight(turn []AgentTurnSegment, colW float32) float32 {
	charsPerLine := estimateCharsPerLine(colW)
	var h float32
	for i, seg := range turn {
		if i > 0 {
			h += 10
		}
		if seg.UserItem != nil {
			lines := min(float32(7), float32(1+len(seg.UserItem.Text)/int(charsPerLine)+strings.Count(seg.UserItem.Text, "\n")))
			h += 34 + lines*20
			if len(seg.UserItem.Attachments) > 0 || len(seg.UserItem.Media) > 0 {
				h += 44
			}
		}
		if seg.CompactionItem != nil {
			h += 32
		}
		if seg.NotificationItem != nil {
			h += 48
		}
		if len(seg.TraceItems) > 0 {
			h += 28
		}
		if seg.AnswerItem != nil {
			h += estimateTextHeight(seg.AnswerItem.Text, colW)
		}
	}
	return max(float32(56), min(h, 2400))
}

type seedTurnHeightOpts struct {
	pv           *PaneView
	sv           *SessionView
	displayTurns [][]AgentTurnSegment
	colW         float32
	viewH        float32
	bottomPad    float32
	overscan     float32
	keepEdges    int
	seenKeys     map[string]int
	gap          float32
	segmentGap   float32
}

func seedEstimatedTurnHeights(o seedTurnHeightOpts) (seeded bool, seededScrollY float32) {
	pv, displayTurns := o.pv, o.displayTurns
	n := len(displayTurns)
	if pv == nil || n == 0 {
		return false, 0
	}
	if pv.MdLayout.TurnHeights == nil {
		pv.MdLayout.TurnHeights = make(map[string]float32, n)
	}
	if pv.MdLayout.turnHeightSegCounts == nil {
		pv.MdLayout.turnHeightSegCounts = make(map[string]int, n)
	}
	if pv.MdLayout.turnVirtState == nil {
		pv.MdLayout.turnVirtState = make(map[string]uint8, n)
	}
	clear(o.seenKeys)
	keys := make([]string, n)
	estHeights := make([]float32, n)
	var totalH float32 = turnsTop
	for i, turn := range displayTurns {
		k := agentDisplayTurnKey(turn, i)
		if count := o.seenKeys[k]; count > 0 {
			o.seenKeys[k] = count + 1
			k = k + "-" + strconv.Itoa(count)
		} else {
			o.seenKeys[k] = 1
		}
		keys[i] = k
		eh := pv.MdLayout.TurnHeights[k]
		if eh <= 0 || pv.MdLayout.turnHeightSegCounts[k] != len(turn) {
			eh = pv.MdLayout.estimateDisplayTurnHeight(k, turn, o.colW, o.segmentGap)
			pv.MdLayout.TurnHeights[k] = eh
			pv.MdLayout.turnHeightSegCounts[k] = len(turn)
		}
		estHeights[i] = eh
		totalH += eh
		if i > 0 {
			totalH += o.gap
		}
	}
	estMaxY := max(float32(0), totalH+o.bottomPad-o.viewH)
	if pv.Creating.PinnedBottom {
		seededScrollY = estMaxY
	} else {
		seededScrollY = min(pv.Scroll.Y, estMaxY)
	}
	bandTop := seededScrollY - o.overscan
	bandBot := seededScrollY + o.viewH + o.overscan
	tailKeep := o.keepEdges
	if pv.Creating.PinnedBottom && tailKeep < 3 {
		tailKeep = 3
	}
	var curY float32 = turnsTop
	for i, turn := range displayTurns {
		eh := estHeights[i]
		k := keys[i]
		if i >= o.keepEdges && i < n-tailKeep &&
			(curY+eh < bandTop || curY > bandBot) &&
			agentDisplayTurnSettledMode(o.sv, turn, false) {
			pv.MdLayout.turnVirtState[k] = turnVirtCollapsed
		} else if pv.MdLayout.turnVirtState[k] == turnVirtCollapsed {
			pv.MdLayout.turnVirtState[k] = turnVirtLiveUnmeasured
		}
		curY += eh + o.gap
	}
	return true, seededScrollY
}

func shouldCollapseDisplayTurn(
	pv *PaneView, sv *SessionView, turn []AgentTurnSegment,
	key string, turnIdx int, st *displayTurnLoopState,
) (float32, bool) {
	if _, keepLive := pv.MdLayout.selectedTurnKeys[key]; keepLive {
		return 0, false
	}
	if !st.canCollapse || !st.estYValid || turnIdx < st.keepEdges || turnIdx >= st.totalTurns-st.keepEdges {
		return 0, false
	}
	cachedH := pv.MdLayout.TurnHeights[key]
	state := pv.MdLayout.turnVirtState[key]
	settled := agentDisplayTurnSettledMode(sv, turn, state != turnVirtCollapsed)
	if cachedH <= 0 || pv.MdLayout.turnHeightSegCounts[key] != len(turn) || !settled {
		return 0, false
	}
	switch state {
	case turnVirtCollapsed:
		return cachedH, st.estY+cachedH < st.bandTop || st.estY > st.bandBot
	case turnVirtLiveMeasured:
		if st.deferLiveCollapse {
			return 0, false
		}
		if st.deferTrailingCollapse && st.estY+cachedH >= st.collapseTop {
			return 0, false
		}
		return cachedH, st.estY+cachedH < st.collapseTop || st.estY > st.collapseBot
	default:
		// Newly expanded or unmeasured live turns stay mounted until laid out.
		return 0, false
	}
}

func recordLiveDisplayTurnHeight(
	pv *PaneView, key string, segCount int, prevState uint8,
	turnCol ui.Element, st *displayTurnLoopState,
) {
	if pv.MdLayout.TurnHeights == nil {
		n := max(8, st.totalTurns)
		pv.MdLayout.TurnHeights = make(map[string]float32, n)
		pv.MdLayout.turnHeightSegCounts = make(map[string]int, n)
		pv.MdLayout.turnVirtState = make(map[string]uint8, n)
	} else if pv.MdLayout.turnVirtState == nil {
		pv.MdLayout.turnVirtState = make(map[string]uint8, len(pv.MdLayout.TurnHeights))
	}
	if prevState == turnVirtCollapsed {
		// On the expansion frame LayoutBounds still holds no live measurement for turnCol;
		// wait one frame so turnCol settles before updating TurnHeights.
		pv.MdLayout.turnHeightSegCounts[key] = segCount
		pv.MdLayout.turnVirtState[key] = turnVirtLiveUnmeasured
		if prevH := pv.MdLayout.TurnHeights[key]; prevH > 0 {
			st.estY += prevH + st.gap
		} else {
			st.estYValid = false
		}
		return
	}
	bH := turnCol.LayoutBounds().H
	if bH <= 0 {
		bH = turnCol.Bounds().H
	}
	if pv.MdLayout.turnHeightSegCounts[key] != segCount {
		pv.MdLayout.turnHeightSegCounts[key] = segCount
		pv.MdLayout.turnVirtState[key] = turnVirtLiveUnmeasured
		if bH > 0 {
			st.estY += bH + st.gap
		} else if prevH := pv.MdLayout.TurnHeights[key]; prevH > 0 {
			st.estY += prevH + st.gap
		} else {
			st.estYValid = false
		}
		return
	}
	if bH > 0 {
		pv.MdLayout.TurnHeights[key] = bH
		pv.MdLayout.turnHeightSegCounts[key] = segCount
		pv.MdLayout.turnVirtState[key] = turnVirtLiveMeasured
		st.estY += bH + st.gap
	} else if prevH := pv.MdLayout.TurnHeights[key]; prevH > 0 {
		pv.MdLayout.turnVirtState[key] = turnVirtLiveUnmeasured
		st.estY += prevH + st.gap
	} else {
		pv.MdLayout.turnVirtState[key] = turnVirtLiveUnmeasured
		st.estYValid = false
	}
}
