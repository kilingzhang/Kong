package streamreveal

import (
	"slices"
	"sort"
	"strings"
	"time"
)

// The effects change how the newest letters look, not where they stand. Those
// letters are laid out a moment before they show, unseen, and painted as they
// come in: a frame that only paints a paragraph costs a small part of one that
// lays it out, and a reply streams for minutes. The text is laid out when more
// of it arrives, or when the front reaches the end of what is laid out.

const (
	// tailRate is how many times a second the letters coming in are painted.
	// At 30 a reply visibly stuttered: a piece of text that arrives between two
	// steps moves the next one, and the gaps went from one refresh to three. The
	// shimmer of a working chat paints at the same rate, in the same frames.
	tailRate = 60
	// revealStep is when text nothing painted yet goes on: in the next frame.
	revealStep = 12 * time.Millisecond
	// unpaintedStep is when a reply that nothing paints, as one scrolled out of
	// view, goes on.
	unpaintedStep = 250 * time.Millisecond
	// aheadSec is how far ahead of the front text is laid out: a little more
	// than the time between two steps that take in what arrived.
	aheadSec = 0.25
)

// layAhead lays out what the front reaches next, up to the end of the line: a
// new line may start a block of another kind. Code goes on until its closing
// marks, so there the next line is laid out too, and the one after it as the
// front comes to that: the view scrolls a line at a time. What was laid out
// stays.
func (tr *Tracker) layAhead(ahead, code bool) {
	newLine := func(g revealGroup) bool { return g.Space && strings.ContainsRune(g.Text, '\n') }
	tr.laid, tr.nextLine = max(tr.laid, tr.visibleGroups), 0
	if i := slices.IndexFunc(tr.groups[tr.visibleGroups:tr.laid], newLine); i >= 0 {
		tr.nextLine = tr.visibleGroups + i + 1
	}
	for reach := tr.shown + max(tr.rate, defaultBaseCPS)*aheadSec; ahead && tr.laid < len(tr.groups); tr.laid++ {
		g := tr.groups[tr.laid]
		if g.RuneStart > reach {
			return
		}
		if newLine(g) {
			if !code || tr.nextLine > 0 || fenceLine(tr.src[g.ByteEnd:]) {
				return
			}
			tr.nextLine = tr.laid + 1
		}
	}
}

// laidByteEnd is where the text that is laid out ends.
func (tr *Tracker) laidByteEnd() int {
	switch {
	case tr.laid <= tr.visibleGroups:
		return tr.shownByteEnd()
	case tr.laid >= len(tr.groups):
		return len(tr.src)
	}
	return tr.groups[tr.laid-1].ByteEnd
}

// paintStep moves the front on in a frame that only paints, within what is laid
// out, and reports whether the window has to be built for it to go on.
func (tr *Tracker) paintStep(now time.Time, cfg Config) bool {
	if tr.settled || !now.After(tr.lastTick) {
		return false
	}
	tr.painted = true
	tr.move(now, cfg, tr.laid)
	return tr.needsMore()
}

// needsMore reports whether the front came to the end of what is laid out, or
// is done.
func (tr *Tracker) needsMore() bool {
	return tr.settled || tr.visibleGroups >= tr.laid && tr.laid < len(tr.groups) ||
		tr.nextLine > 0 && tr.visibleGroups >= tr.nextLine
}

// nextBuild is when text whose end nothing paints is built again: at the next
// step, but in a row of a table, which comes in whole, only as the front comes
// to its end. held is how much of the text shows.
func (tr *Tracker) nextBuild(held int) time.Duration {
	at := tr.shownByteEnd()
	if held >= at || !tableLine(tr.src[held:]) {
		return revealStep
	}
	end := strings.IndexByte(tr.src[at:], '\n')
	if end < 0 {
		return unpaintedStep // the text that ends it builds the window
	}
	row := sort.Search(len(tr.groups), func(i int) bool { return tr.groups[i].ByteEnd > at+end })
	if row == len(tr.groups) {
		return unpaintedStep
	}
	d := time.Duration((tr.groups[row].RuneEnd - tr.shown) / max(tr.rate, 1) * float64(time.Second))
	return min(max(d, revealStep), unpaintedStep)
}
