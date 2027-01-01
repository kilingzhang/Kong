package room

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
)

// revealRow finds the line that shows record seq, or the last one before it.
func revealRow(lines []line, seq int64) int64 {
	at := int64(0)
	for _, l := range lines {
		if l.key <= seq && l.key > at {
			at = l.key
		}
	}
	return at
}

// show takes the conversation to record seq: it scrolls to the record's row
// and lights it for a moment.
func (v *view) show(seq int64) {
	lines, f := v.lines(), &v.st.feed
	at := revealRow(lines, seq)
	i := slices.IndexFunc(lines, func(l line) bool { return l.key == at })
	if i < 0 || f.list == nil {
		return
	}
	f.reveal, f.revealAt = at, v.now()
	align := style.Center
	if utf8.RuneCountInString(lines[i].row.text) > 400 {
		// A long message reads from its start.
		align = style.Start
	}
	f.list.ScrollTo(i, align)
	v.st.shown.tasks = false
	if !v.beside() {
		// The details lie over the conversation: out of the way.
		v.st.shown.details = false
	}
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

// jumpPill floats over a conversation in wrap that is scrolled away from its end:
// it says how much came in since, and goes back there.
func (v *view) jumpPill(wrap ui.Element) {
	p, tx, f, size := v.p, v.tx, &v.st.feed, kit.WorkspaceControlSize(32)
	room := wrap.Size()
	ui.Show(func() bool {
		// A sliver of conversation has no place for the button.
		return !f.list.AtEnd() && f.scroll.MaxY()-f.scroll.Y() > awayFromEnd && room.Get().Height >= jumpNeeds
	}, func() {
		n := live.Of(func() int { return unseen(v.e().Records, f.seen.Get()) })
		btn := ui.ButtonBase().Key("room-jump-"+v.args.BlockID).Style(style.Position(style.Absolute), style.Bottom(10), style.Left(style.Percent(50)), style.ZIndex(6), style.Height(size), style.MinWidth(size), style.Padding(0, 9), style.Gap(6), style.Align(style.Center), style.Justify(style.Center), style.TranslatePercent(-50, 0)).
			Label(tx.AgentJumpToLatest())
		btn.KeepFocus()
		kit.ApplyPillSurfaceSolid(btn, p, size/2, btn)
		kit.ApplyTouchPressScale(btn, .94, v.still())
		btn.Children(func() {
			live.Show(func() bool { return n() > 0 }, func() {
				ui.Text(live.Of(func() string { return tx.RoomNewMessagesFmt(n()) })).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true))
			})
			ui.Box().Style(style.Width(15), style.Height(15), style.Align(style.Center), style.Justify(style.Center), style.Rotate(90)).Children(func() {
				kit.AgentChevronRight.StandardView(p.Text)
			})
		})
		btn.OnClick(func() {
			if v.still() {
				f.list.ScrollToEnd()
				return
			}
			f.list.ScrollTo(len(v.lines())-1, style.End, kit.MotionDisclosureAnimForMode(kit.MotionContextMode()))
		})
	})
}
