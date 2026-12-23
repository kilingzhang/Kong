package room

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

const (
	// revealFor is how long a row the person was taken to stays marked.
	revealFor = 2 * time.Second
	// awayFromEnd is how far above its end the conversation offers the way
	// back.
	awayFromEnd = float32(80)
	// jumpNeeds is the height of conversation the way back needs to float in.
	jumpNeeds = float32(64)
)

// revealPath finds the row that shows record seq, or the last one before it,
// and the folds it stands under.
func revealPath(rows []feedRow, seq int64) (at int64, folds []string) {
	var walk func(list []feedRow, path []string)
	walk = func(list []feedRow, path []string) {
		for _, r := range list {
			// A later visit wins a tie: a folded round's own question stands
			// under the round's line.
			if r.seq <= seq && r.seq >= at {
				at, folds = r.seq, path
			}
			key := strconv.FormatInt(r.seq, 10)
			under := func(fold string, rows []feedRow) {
				if len(rows) > 0 {
					walk(rows, append(slices.Clip(path), fold+key))
				}
			}
			switch r.kind {
			case rowRound:
				under("round-", r.inner)
			case rowFinished:
				under("answers-", r.answers)
				under("work-", r.work)
			}
		}
	}
	walk(rows, nil)
	return at, folds
}

// show takes the conversation to record seq: it opens the folds the record's
// row is under, scrolls to the row and marks it for a moment.
func (v *view) show(seq int64) {
	at, folds := revealPath(v.rows(), seq)
	if at == 0 {
		return
	}
	f := &v.st.feed
	if f.open == nil {
		f.open = map[string]bool{}
	}
	for _, key := range folds {
		f.open[key] = true
	}
	v.holdPlace()
	f.reveal, f.revealAt, f.revealScroll = at, v.now, true
	// The open task list takes the room the row is to show in.
	v.st.shown.tasks = false
	if !v.beside {
		// The details lie over the conversation: out of the way.
		v.st.shown.details = false
	}
}

// markShown scrolls to the row the person asked for and marks it.
func (v *view) markShown(c *ui.Context, box ui.Element, seq int64) {
	f := &v.st.feed
	if f.reveal != seq {
		return
	}
	if f.revealScroll {
		f.revealScroll = false
		box.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
	}
	left := revealFor - v.now.Sub(f.revealAt)
	if left <= 0 {
		f.reveal = 0
		return
	}
	box.Background(v.p.Accent.Alpha(.10)).Radius(10)
	c.After(left)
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
	if f.pinned || f.following || f.scroll.MaxY-f.scroll.Y <= awayFromEnd {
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
		f.pinned = true
		if v.still(c) {
			f.scroll.Y = math.MaxFloat32
			return
		}
		f.scroll.ScrollTo(0, math.MaxFloat32, kit.MotionDisclosureAnimForMode(kit.MotionContextMode(c)))
		f.following = true
	})
}
