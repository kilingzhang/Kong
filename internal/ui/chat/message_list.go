package chat

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// messageList is the messages of a chat as they scroll. It opens at its end and
// goes on with what comes in until the reader scrolls away. A message that was
// just sent stands at its top, and the answer grows below it.
type messageList struct {
	chatPane
	// Preview is a small picture of the chat, which cannot be worked with.
	Preview bool

	rows chatRows
	// at is where each row is in the list, by its key, and held the one that
	// stands at the top, -1 for none.
	at   map[string]int
	held int
	list *ui.ListElement[string, string]
	// top is what stands before the first turn.
	top ui.Element
	// column is where the messages stand in the pane.
	column func() messageColumn
	// over is the turn under the pointer, -1 for none.
	over *ui.Signal[int]
	// keepsUntil is when the list may follow its end again: while something that
	// was pressed opens or closes, it stays.
	keepsUntil time.Time
	now        func() time.Time
	// scrolled counts how often the user scrolled.
	scrolled int
	// stands says that a few messages stand at the bottom.
	stands bool
	// newest is the newest thing in the chat of a Bot.
	newest string
	frames int
	// drawn are the rows that are made, and drawnSeq what of the chat they were
	// last drawn with. stays is the step that stays where it is as earlier ones
	// come in above it.
	drawn    map[string]ui.Element
	drawnSeq uint64
	stays    stepStay
	// came is when each row, and the answer in it, first came while the pane
	// showed the chat, and seen how much had been said by then.
	came map[string]time.Time
	seen uint64
}

// messageColumn is the column that the messages stand in.
type messageColumn struct {
	Left, Right, Width float32
	// Most is how wide it may be, and Lane where it is beside a panel.
	Most float32
	Lane kit.ChatCanvasLane
}

const (
	messagesSidePad = float32(16)
	previewSidePad  = float32(12)
	// keepsFor is how long the list stays as a fold opens or closes.
	keepsFor = 500 * time.Millisecond
)

func (cp chatPane) messages(preview bool) *messageList {
	m := &messageList{chatPane: cp, Preview: preview, held: -1, over: ui.NewSignal(-1), now: ui.Current().Now, drawn: map[string]ui.Element{}}
	m.column = live.Memo(m.columnNow)
	return m
}

func (m *messageList) columnNow() messageColumn {
	w := m.PaneW()
	if m.Preview {
		most := m.Host.AgentChatColumnMaxWidth(w)
		if most <= 0 {
			most = w
		}
		width := min(most, max(80, w-2*previewSidePad))
		side := max(previewSidePad, (w-width)/2)
		return messageColumn{Left: side, Right: side, Width: width, Most: width}
	}
	most := m.chatColumnMaxWidth(m.Bot, w)
	lane := m.Host.ResolveTDChatLane(m.Blk, w, messagesSidePad, most)
	left, right := messagesSidePad+lane.InsetStart, messagesSidePad+lane.InsetEnd
	room := max(0, w-left-right)
	width := min(room, most)
	spare := (room - width) / 2
	return messageColumn{Left: left + spare, Right: right + spare, Width: width, Most: most, Lane: lane}
}

// atTop is how far the message held at the top stands below it.
const heldBelowTop = float32(8)

func (m *messageList) render() {
	pv, c, still := m.Pv, ui.Current(), kit.MotionContextDisabled()
	m.open()
	live.Sync(m.follow)
	ui.Watch(live.Of(func() float32 { return m.column().Width }), func(w, _ float32) { pv.Column.Set(w) })
	list := live.Rows(func() []chatRow { return m.rows.List }, func(r chatRow) string { return r.Key }, m.row)
	m.list = list
	list.EstimatedRowHeight(120).
		RowStyle(s.Of(s.Radius(0), s.Padding(0))).
		FollowEnd().
		KeepBelow(func(key string) bool {
			part := m.rowOf(key).Line.Part
			return key == "top" || part == botPartEarlier || part == botPartTime
		}).
		HoldRow(m.stepStays).HoldAtTop().
		RowText(func(key string) []string { return m.rowOf(key).texts() }).
		Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), live.Style(func() s.Attr {
			if m.stands || m.sid() == "" { // a chat not begun says so right over the message box
				return s.Justify(s.End)
			}
			return s.Attr{}
		}))
	if !still {
		list.FollowAnimation(comesUp, func() bool { return c.Now().Sub(pv.Reading.came) < carryLasts })
	}
	if m.Preview {
		list.Passive().TrackScroll(&pv.Scroll)
		pv.Messages = list.Element
		m.previews()
		return
	}
	list.FollowWhile(func() bool { return !m.keeps() && !pv.Citations.Selecting }).Stage(m.stage)
	list.FocusRing(false).TabStop(false).TrackScroll(&pv.Scroll).Selectable()
	pv.Messages = list.Element
	m.answersPane()
	m.reveals()
	m.loadsAhead()
	m.tapsAsItWrites()
	if m.Bot {
		m.followBot()
	}
}

// comesUp is how a message comes up from below: most of the way at once, and
// then ever more slowly.
var comesUp = ui.Animation{Duration: 450 * time.Millisecond, Ease: func(x float32) float32 {
	const k = 7
	return float32((1 - math.Exp(-k*float64(x))) / (1 - math.Exp(-k)))
}}

// open begins with the chat that the pane shows from now on.
func (m *messageList) open() {
	pv := m.Pv
	if pv.Shown == m.sid() && pv.Shown != "" {
		return
	}
	pv.Shown = m.sid()
	if !pv.Reveal.Pending {
		pv.Reveal = paneReveal{}
	}
	pv.Scroll.ScrollTo(0, math.MaxFloat32)
	if !m.Preview {
		m.Host.Markdown().CloseInlineVideo()
	}
}

// follow lays out the rows as the chat is now.
func (m *messageList) follow() {
	sess, sv, pv := m.Sess(), m.Sv, m.Pv
	turns := m.turns()
	if pv.Shown != sess.ID {
		pv.Shown = sess.ID // it has a name now
	}
	pv.settleHeld(sv, sess, turns)
	// Older turns come in above these, which must not move for them.
	m.stands = !m.Preview && (m.stands || m.Bot || sv.Truncated)
	m.rows = m.rowsOf(turns)
	m.at, m.held = make(map[string]int, len(m.rows.List)), -1
	for i, r := range m.rows.List {
		m.at[r.Key] = i
		if (r.Latest || r.Unsent != "") && r.message() != "" && r.message() == pv.Reading.Held {
			m.held = i
		}
	}
	if m.Bot {
		m.carryWhatIsSaid()
	}
	m.noteWhatCame()
}

// noteWhatCame notes what is said while the pane is open. What was there before,
// or was loaded later, was written at another time.
func (m *messageList) noteWhatCame() {
	now, was := ui.Current().Now(), m.came
	if was == nil || m.Sv.Hydration.LoadedContentSeq > m.seen {
		now = time.Time{}
	}
	m.seen, m.came = m.Sv.ContentSeq, make(map[string]time.Time, len(m.rows.List))
	note := func(name string) {
		at, ok := was[name]
		if !ok {
			at = now
		}
		m.came[name] = at
	}
	for _, r := range m.rows.List {
		note(r.Key)
		if r.Answers {
			note(r.Key + "/answer")
		}
	}
}

// writtenBefore is the pane for a row, or for the answer in it, that may have
// been there for longer: its words are not written once more.
func (m *messageList) writtenBefore(name string) chatPane {
	cp := m.chatPane
	cp.Written = ui.Current().Now().Sub(m.came[name]) > time.Second
	return cp
}

// carryWhatIsSaid has the chat with a Bot, a messenger with the newest at the
// bottom, move up for each thing that comes in while it is read.
func (m *messageList) carryWhatIsSaid() {
	was := m.newest
	m.newest = ""
	if n := len(m.Sv.Items); n > 0 {
		m.newest = m.Sv.Status
		if last := m.Sv.Items[n-1]; last != nil {
			m.newest += " " + agentchat.ItemKey(last)
		}
	}
	if was != "" && m.newest != "" && was != m.newest && m.Pv.Reading.list != nil && m.Pv.Follows() {
		m.Pv.Reading.came = ui.Current().Now()
	}
}

func (m *messageList) rowOf(key string) chatRow {
	if i, ok := m.at[key]; ok {
		return m.rows.List[i]
	}
	return chatRow{}
}

// stage is the message that stands at the top, and how much of its row is above
// that: the room over it.
func (m *messageList) stage() (int, float32, bool) {
	if m.held < 0 || m.held >= len(m.rows.List) {
		return 0, 0, false
	}
	below := heldBelowTop
	if m.held == 1 && m.beginsBare() {
		below = chatTop // the first thing in the chat
	}
	return m.held, m.rows.List[m.held].Top - below, true
}

func (m *messageList) keeps() bool { return m.now().Before(m.keepsUntil) }

// atEnd reports whether the list shows its end, now.
func (m *messageList) atEnd() bool { return ui.Untrack(m.list.AtEnd) }

// answersPane tells the rest of the pane how to move the list.
func (m *messageList) answersPane() {
	pv, c, still := m.Pv, ui.Current(), kit.MotionContextDisabled()
	at := &paneList{
		toNewest: func(glide bool) {
			m.keepsUntil = time.Time{}
			if glide && !still {
				m.list.GlideToEnd()
			} else {
				m.list.ScrollToEnd()
			}
		},
		follows: func() bool { return m.list.Staged() || m.atEnd() },
		now:     c.Now,
	}
	pv.Reading.list = at
	hold := func() {
		if still {
			m.keepsUntil = c.Now().Add(50 * time.Millisecond)
			return
		}
		m.keepsUntil = c.Now().Add(keepsFor)
	}
	pv.Hold = paneHold{hold: hold, holds: m.keeps, lift: func(row ui.Element) {
		hold()
		m.lift(row)
	}}
	ui.OnCleanup(func() {
		if pv.Reading.list == at {
			pv.Reading.list, pv.Hold = nil, paneHold{}
		}
	})
}

// shownBelowTop is how far below the top of the view something stands that the
// list goes to.
func (m *messageList) shownBelowTop() float32 {
	return max(24, min(120, m.list.LayoutBounds().H*.3))
}

// lift brings row up as far as what opens beneath it makes room for.
func (m *messageList) lift(row ui.Element) {
	c, scrolled := ui.Current(), m.scrolled
	until := c.Now().Add(keepsFor + 100*time.Millisecond)
	ui.OnFrame(func(f ui.Frame) bool {
		if m.scrolled != scrolled || !row.Valid() || !m.list.Valid() {
			return false
		}
		if over := row.LayoutBounds().Y - m.list.LayoutBounds().Y - m.shownBelowTop(); over > .5 {
			m.list.ScrollBy(over)
		}
		return f.Now.Before(until)
	}).Start()
}

// onScroll puts the keyboard of a phone away as the reader goes up in the chat.
func (m *messageList) onScroll() func(ui.ScrollEvent) bool {
	const enough, pause = 24, 250 * time.Millisecond
	c, touch := ui.Current(), kit.UsesTouchControls()
	var last time.Time
	var x, y float32
	return func(ev ui.ScrollEvent) bool {
		live.Quiet()
		m.scrolled++
		if !touch || !m.Pv.CompFocus.ComposerFocused {
			x, y = 0, 0
			return false
		}
		now := c.Now()
		if now.Sub(last) > pause || ev.DY > 0 {
			x, y = 0, 0
		}
		last = now
		x, y = x+ev.DX, y-ev.DY
		if y > enough && y > 1.5*max(x, -x) {
			x, y = 0, 0
			live.Changed()
			m.Host.BlurFocusedInputs()
		}
		return false
	}
}

// loadsAhead gets what the reader comes to next: what the steps in view have
// beneath them, and older turns.
func (m *messageList) loadsAhead() {
	pv := m.Pv
	ui.AfterFrame(func() {
		live.Quiet()
		pv.Reading.justHeld = false
		m.drawnSeq = m.Sv.ContentSeq
		m.frames++
		m.load()
	})
	ui.Watch(pv.Scroll.Active, func(on, _ bool) {
		if !on {
			m.load()
		}
	})
}

func (m *messageList) load() {
	sid, sv, pv := m.sid(), m.Sv, m.Pv
	view := m.list.LayoutBounds()
	if sid == "" || view.H <= 0 {
		return
	}
	m.loadStepsOnScreen(sid, sv, pv.closedStepsIn(view))
	if older := sv.OlderPull.PendingOlder; older != nil {
		// What came stays out while the reader scrolls.
		if !ui.Untrack(pv.Scroll.Active) {
			sv.OlderPull.PendingOlder = nil
			m.Host.PostHubUIUpdate(func() { m.ApplyAgentOlderTurns(sid, *older) })
		}
		return
	}
	if m.frames > 1 && !m.keeps() && !m.list.Staged() {
		m.keepHistoryAhead(sid, sv, ui.Untrack(pv.Scroll.Y), view.H)
	}
}

// clearance is the room that a phone leaves under the messages, for what floats
// over them.
func (m *messageList) clearance() float32 {
	vp := m.Host.Viewport()
	if !vp.DockedComposer {
		return 20
	}
	room := float32(20)
	switch {
	case vp.IsShort() && vp.KeyboardOpen:
		room = 8
	case vp.KeyboardOpen:
		room = 14
	}
	return room + m.mobileFloatingBottomClearance(m.Tx, m.Blk, m.Pv, m.Sv, m.sid())
}

// pointed says for a row that the pointer is over its turn, and not while the
// messages move under it.
func (m *messageList) pointed(row func() chatRow) func() bool {
	return func() bool {
		return m.over.Get() >= 0 && m.over.Get() == row().Turn && !m.Pv.Scroll.Active() && !kit.WorkspaceResizeMoving()
	}
}

// answered are the questions of the chat that were answered.
func (m *messageList) answered(id string) bool { return m.rows.Answered[strings.TrimSpace(id)] }
