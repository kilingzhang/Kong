package room

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

const (
	// revealFor is how long what the person was taken to stays lit.
	revealFor = 2 * time.Second
	// awayFromEnd is how far above its end the conversation offers the way
	// back.
	awayFromEnd = float32(80)
	// jumpNeeds is the height of conversation the way back needs to float in.
	jumpNeeds = float32(64)
	// freshFor is how long a message that came in takes to appear.
	freshFor = 400 * time.Millisecond
	// landStep is how long each line of a hive that just started waits for the
	// one above it, and landsFor how long they all take at most.
	landStep = 60 * time.Millisecond
	landsFor = time.Second
	// maxBackGlides is how many glides the way back takes at most before it
	// goes to the end at once, and backSettles how long a glide's last bit
	// takes.
	maxBackGlides = 3
	backSettles   = 40 * time.Millisecond
)

// revealRow finds the row that shows record seq, or the last one before it.
func revealRow(rows []feedRow, seq int64) int64 {
	at := int64(0)
	for _, r := range rows {
		if r.seq <= seq && r.seq > at {
			at = r.seq
		}
	}
	return at
}

// show takes the conversation to record seq: it scrolls to the record's row
// and lights it for a moment.
func (v *view) show(seq int64) {
	rows := v.shown(v.rows())
	at := revealRow(rows, seq)
	i := slices.IndexFunc(rows, func(r feedRow) bool { return r.seq == at })
	if i < 0 {
		return
	}
	f := &v.st.feed
	f.reveal, f.revealAt = at, v.now
	align := ui.Center
	if utf8.RuneCountInString(rows[i].text) > 400 {
		// A long message reads from its start.
		align = ui.Start
	}
	// The line that leads to what was said before stands over the rows.
	f.list.ScrollTo(i+1, align)
	v.st.shown.tasks = false
	if !v.beside {
		// The details lie over the conversation: out of the way.
		v.st.shown.details = false
	}
}

// lit reports whether r is the row the person was taken to, and still lit.
func (v *view) lit(c *ui.Context, r feedRow) bool {
	f := &v.st.feed
	if f.reveal != r.seq {
		return false
	}
	left := revealFor - v.now.Sub(f.revealAt)
	if left <= 0 {
		f.reveal = 0
		return false
	}
	c.After(left)
	return true
}

// ShowRecord has the pane that shows roomKey go to the record find picks, once
// the room's records are in.
func (ctrl *Controller) ShowRecord(roomKey string, find func(*agentchat.RoomEntry) int64) {
	if ctrl.jumps == nil {
		ctrl.jumps = map[string]func(*agentchat.RoomEntry) int64{}
	}
	ctrl.jumps[roomKey] = find
}

// wakeRecord is the record a room wake came from: what its sender said or
// answered, or for Kong's wakes the task or review they are about, and else
// the last record before the wake.
func wakeRecord(e *agentchat.RoomEntry, note agentproto.RoomWakeNote, atMs int64) int64 {
	limit := int64(math.MaxInt64)
	if atMs > 0 {
		// The wake's time and the records' come from two writes.
		limit = atMs + 5000
	}
	from := note.From
	for _, m := range e.Members {
		if m.Name == note.From {
			from = m.ID
		}
	}
	task := ""
	for _, t := range e.Tasks {
		if note.Arg != "" && t.Title == note.Arg {
			task = t.ID
		}
	}
	said := func(s string) string {
		s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
		return agentproto.TruncateRunes(strings.TrimSpace(s), 120)
	}
	matches := func(rec agentproto.RoomRecord) bool {
		if note.From == agentproto.RoomWakeFromKong {
			switch {
			case task != "":
				return rec.Task != nil && rec.Task.Task == task || rec.TaskAdd != nil && rec.TaskAdd.ID == task
			case strings.HasPrefix(note.Text, "review"):
				return rec.Review != nil
			}
			return false
		}
		if rec.Author != from {
			return false
		}
		want := said(note.Text)
		return rec.Say != nil && said(rec.Say.Text) == want || rec.Task != nil && rec.Task.Answer != "" && said(rec.Task.Answer) == want
	}
	last := int64(0)
	for i := len(e.Records) - 1; i >= 0; i-- {
		rec := e.Records[i]
		if rec.AtMs > limit {
			continue
		}
		if last == 0 {
			last = rec.Seq
		}
		if matches(rec) {
			return rec.Seq
		}
	}
	return last
}

// unseen counts what was said to the room or concluded since the person was
// at its end.
func unseen(records []agentproto.RoomRecord, since int64) int {
	n := 0
	for _, rec := range records {
		if rec.Seq <= since {
			continue
		}
		asks := rec.Task != nil && rec.Task.Action == agentproto.RoomTaskAsk
		said := rec.Say != nil && rec.Author != agentproto.RoomAuthorPerson
		if said || asks || rec.Finished != nil {
			n++
		}
	}
	return n
}

// jumpPill floats over a conversation scrolled away from its end: it says how
// much came in since, and goes back there.
func (v *view) jumpPill(c *ui.Context) {
	p, tx, f := v.p, v.tx, &v.st.feed
	if f.list.AtEnd() || f.scroll.MaxY-f.scroll.Y <= awayFromEnd {
		return
	}
	size := kit.WorkspaceControlSize(c, 32)
	n := unseen(v.e.Records, f.seen)
	btn := ui.ButtonBase(c.Key("room-jump-"+v.args.BlockID)).Absolute().Bottom(10).LeftPercent(50).TranslatePercent(-50, 0).ZIndex(6).
		Height(size).MinWidth(size).Radius(size/2).Padding(0, 9).Gap(6).AlignItems(ui.Center).Justify(ui.Center).Label(tx.AgentJumpToLatest())
	btn.KeepFocus()
	kit.ApplyPillSurfaceSolid(btn, c, p, size/2, btn.Hovered(), btn.Pressed(), v.ctrl.host.Material() == 0)
	kit.ApplyTouchPressScale(c, btn, .94, v.still(c))
	btn.Children(func() {
		if n > 0 {
			ui.Text(c, tx.RoomNewMessagesFmt(n)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		}
		ui.Box(c).Size(15, 15).Center().Rotate(90).Children(func() {
			kit.AgentChevronRight.StandardView(c, p.Text)
		})
	})
	btn.OnClick(func() {
		if v.still(c) {
			f.list.ScrollToEnd()
			return
		}
		f.back = maxBackGlides
		v.glideBack(c)
	})
}

// glideBack glides toward the end of the conversation. The height of messages
// not drawn yet is a guess, so the end may have moved when the glide lands:
// backLands goes on from there.
func (v *view) glideBack(c *ui.Context) {
	f := &v.st.feed
	anim := kit.MotionDisclosureAnimForMode(kit.MotionContextMode(c))
	f.back--
	f.backAt = c.Now().Add(anim.Spring.Duration + backSettles)
	f.scroll.ScrollTo(0, math.MaxFloat32, anim)
}

// backLands sees to it that the way back ends at the end.
func (v *view) backLands(c *ui.Context) {
	f := &v.st.feed
	if f.backAt.IsZero() {
		return
	}
	if left := f.backAt.Sub(c.Now()); left > 0 {
		c.After(left)
		return
	}
	f.backAt = time.Time{}
	switch {
	case f.list.AtEnd():
	case f.back > 0:
		v.glideBack(c)
		c.After(f.backAt.Sub(c.Now()))
	default:
		f.list.ScrollToEnd()
	}
}
