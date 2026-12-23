package room

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ---- What a member does ----

// activity is what one member does now, in a line.
type activity struct {
	m     agentproto.RoomMember
	busy  bool
	text  string
	since time.Duration
	quiet time.Duration
	warn  bool
	// doing is what it works on in its own words, "" when all there is to
	// say is that it works.
	doing string
	// approval says it waits for the person to approve something.
	approval bool
}

// memberBusy reports whether a member's session has a turn going.
func (v *view) memberBusy(m agentproto.RoomMember) bool {
	if m.Left || m.SessionID == "" {
		return false
	}
	sess, ok := v.ctrl.host.FindSession(m.SessionID)
	return ok && sess.HasActiveWork()
}

// asked is the member whose word to the person ended the room's talk, while
// nobody works and no question of its task already asks the person: the
// room waits on the person's answer.
func (v *view) asked() (agentproto.RoomMember, bool) {
	e := v.e
	if e.AskedBy == "" || e.State == agentproto.RoomStatePaused || !e.Live() {
		return agentproto.RoomMember{}, false
	}
	m, ok := e.Member(e.AskedBy)
	if !ok || m.Left {
		return agentproto.RoomMember{}, false
	}
	// A question of its task stands for it already, with its answer box.
	for _, t := range e.Tasks {
		if t.Holder == m.ID && asks(t) {
			return agentproto.RoomMember{}, false
		}
	}
	for _, other := range v.activeMembers() {
		if v.memberBusy(other) {
			return agentproto.RoomMember{}, false
		}
	}
	return m, true
}

// heldTask is the task a member works on or asks about.
func (v *view) heldTask(id string) (agentproto.RoomTask, bool) {
	for _, t := range v.e.Tasks {
		if t.Holder == id && (t.State == agentproto.RoomTaskDoing || t.State == agentproto.RoomTaskAsking) {
			return t, true
		}
	}
	return agentproto.RoomTask{}, false
}

// taskStep is the step a task is on: its own words, or the step in progress.
func taskStep(t agentproto.RoomTask) string {
	if s := strings.TrimSpace(t.Step); s != "" {
		return s
	}
	for _, s := range t.Steps {
		if s.State == agentproto.RoomStepDoing {
			return s.Text
		}
	}
	return ""
}

func (v *view) activityOf(m agentproto.RoomMember) activity {
	tx := v.tx
	a := activity{m: m}
	// Once the room is over, what each member did there.
	if !v.e.Live() {
		switch {
		case m.ID == v.e.Reviewer:
			a.text = tx.RoomActivityReviewed()
		case m.Done == 0:
			a.text = tx.RoomActivityNoTasks()
		default:
			a.text = tx.RoomActivityDoneFmt(m.Done)
		}
		return a
	}
	sess, ok := v.ctrl.host.FindSession(m.SessionID)
	a.busy = ok && sess.HasActiveWork()
	task, holds := v.heldTask(m.ID)
	asked, waiting := v.asked()
	switch {
	case waiting && asked.ID == m.ID:
		a.text = tx.RoomActivityWaitsAnswer()
	case m.Trouble != "":
		a.text, a.warn = tx.RoomActivityTroubleFmt(v.names.why(m.Trouble)), true
	case ok && sess.PendingApprovalCount > 0:
		a.text, a.warn, a.approval = tx.RoomActivityApproval(), true, true
	case holds && task.State == agentproto.RoomTaskAsking:
		a.text = tx.RoomActivityAskingFmt(taskTitle(tx, v.e, task))
	case holds && a.busy && v.e.Mode == agentproto.RoomModeEach && task.For == m.ID:
		a.text = tx.RoomActivityAnswering()
		a.doing = a.text
	case holds && a.busy:
		a.text = taskTitle(tx, v.e, task)
		a.doing = a.text
		if step := taskStep(task); step != "" {
			a.text += " · " + step
			a.doing = step
		}
	case a.busy && v.e.State == agentproto.RoomStateReviewing && m.ID == v.e.Reviewer:
		a.text = tx.RoomActivityReviewing()
		if v.e.Mode == agentproto.RoomModeEach {
			a.text = tx.RoomActivityComparing()
		}
		a.doing = a.text
	case a.busy && v.reading()[m.ID]:
		a.text = tx.RoomActivityReading()
		if v.splitting(m) {
			a.text = tx.RoomActivitySplitting()
		}
		a.doing = a.text
	case a.busy && v.splitting(m):
		a.text = tx.RoomActivitySplitting()
		a.doing = a.text
	case a.busy:
		a.text = tx.RoomActivityWorking()
	case m.Stuck != "":
		a.text, a.warn = tx.RoomActivityTroubleFmt(v.names.why(m.Stuck)), true
	case m.Done > 0:
		a.text = tx.RoomActivityDoneFmt(m.Done)
	default:
		a.text = tx.RoomActivityIdle()
	}
	if a.busy && ok {
		if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			a.since = v.now.Sub(time.UnixMilli(*sess.TurnStartedAt))
		}
		if st := sess.TurnStall; st != nil && st.SinceMs > 0 {
			if q := v.now.Sub(time.UnixMilli(st.SinceMs)); q >= quietAfter {
				a.quiet = q
			}
		}
	}
	return a
}

// putsAway is how long a member that said its piece and has nothing more on it
// is taken to be only ending its turn.
const putsAway = time.Minute

// types reports whether a member at work shows as somebody typing, and
// otherwise when to look again. One whose question stands in the chat waits for
// the person, one that just said its piece is about to stop, and in a paused
// hive everybody stops.
func (v *view) types(a activity) (bool, time.Duration) {
	e := v.e
	if t, ok := v.heldTask(a.m.ID); e.State == agentproto.RoomStatePaused || ok && t.State == agentproto.RoomTaskAsking {
		return false, 0
	}
	if a.doing != "" || a.quiet > 0 {
		return true, 0
	}
	for i := len(e.Records) - 1; i >= 0; i-- {
		r := e.Records[i]
		if r.Author != a.m.ID || r.Kind != agentproto.RoomRecordSay && r.Kind != agentproto.RoomRecordTask && r.Kind != agentproto.RoomRecordFinished {
			continue
		}
		left := putsAway - v.now.Sub(time.UnixMilli(r.AtMs))
		return left <= 0, max(left, 0)
	}
	return true, 0
}

// splitting reports the lead of a hive with no tasks yet: it works out who
// does what.
func (v *view) splitting(m agentproto.RoomMember) bool {
	e := v.e
	return m.ID == e.Lead && len(e.Tasks) == 0 && e.Mode != agentproto.RoomModeEach && e.State == agentproto.RoomStateWorking &&
		!slices.ContainsFunc(e.Records, func(r agentproto.RoomRecord) bool { return r.Say != nil && r.Author == m.ID })
}

// activityText is what a member does, and for how long; a quiet one says how
// long it has shown no sign of work.
func (v *view) activityText(c *ui.Context, a activity, grow bool) {
	p, tx := v.p, v.tx
	tone := v.tones.Secondary
	if a.warn {
		tone = p.Warning
	}
	text := ui.Text(c, a.text).FontSize(kit.FontBody).TextColor(tone).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	if grow {
		text.Grow(1)
	}
	switch {
	case a.quiet > 0:
		ui.Text(c, tx.RoomQuietFmt(max(1, int(a.quiet.Minutes())))).FontSize(kit.FontLabel).TextColor(p.Warning).SingleLine().Shrink(0)
	case a.since >= time.Minute:
		ui.Text(c, workedFor(tx, a.since)).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine().Shrink(0)
	}
}

// ---- The end of the chat ----

// shown are the conversation's rows without the lines about what still goes
// on: the end of the chat says those, with what the person can do.
func (v *view) shown(rows []feedRow) []feedRow {
	e := v.e
	if !e.Live() {
		return rows
	}
	on := map[stands]bool{{paused: true}: e.State == agentproto.RoomStatePaused}
	for _, m := range e.Members {
		on[stands{member: m.ID}] = m.Trouble != "" && !m.Left
	}
	for _, t := range e.Tasks {
		on[stands{task: t.ID}] = waits(t)
	}
	var out []feedRow
	for i := len(rows) - 1; i >= 0; i-- {
		if s := rows[i].stands; s != (stands{}) && on[s] {
			// Only the latest line about it: earlier ones are history.
			on[s] = false
			if out == nil {
				out = slices.Clone(rows)
			}
			out = slices.Delete(out, i, i+1)
		}
	}
	if out == nil {
		return rows
	}
	return out
}

// waits reports a free task nobody could take.
func waits(t agentproto.RoomTask) bool {
	return t.Waiting && t.State == agentproto.RoomTaskOpen
}

// ending is the end of the chat: what the person just said, what stands still
// until the person acts, and whoever is at work, as people typing
// (docs/specs/hive.md 7.2).
func (v *view) ending(c *ui.Context, rows []feedRow) {
	e, tx := v.e, v.tx
	last := feedRow{kind: rowSystem}
	if len(rows) > 0 {
		last = rows[len(rows)-1]
	}
	if s := v.sent(c); s != nil {
		v.sentBubble(c, s, last)
		last = feedRow{kind: rowSystem}
	}
	if !e.Live() {
		return
	}
	if e.State == agentproto.RoomStatePaused {
		v.pausedLine(c)
	}
	for _, t := range e.Tasks {
		if waits(t) {
			v.waitingTask(c, t)
		}
	}
	reading, soon := v.reading(), v.startsSoon(c)
	next := time.Duration(0)
	for _, m := range v.activeMembers() {
		a := v.activityOf(m)
		s := says{key: "now-" + m.ID, who: m.ID, acts: true, mood: pixelart.BotNeedsYou}
		open := func() { v.ctrl.host.OpenSession(m.SessionID) }
		var body func()
		switch {
		case m.Trouble != "":
			body = func() { v.stopped(c, tx.RoomActivityTroubleFmt(v.names.why(m.Trouble)), v.p.Warning, open) }
		case a.approval:
			body = func() { v.stopped(c, tx.RoomActivityApproval(), v.p.Text, open) }
		case a.busy:
			on, again := v.types(a)
			if again > 0 && (next == 0 || again < next) {
				next = again
			}
			if !on {
				continue
			}
			s.mood = pixelart.BotWorking
			body = func() { v.typing(c, a, open) }
			if left := time.Minute - a.since%time.Minute; a.since > 0 && (next == 0 || left < next) {
				next = left
			}
		case reading[m.ID] && soon && e.State != agentproto.RoomStatePaused:
			// Its session is about to start on what the person said.
			s.mood = pixelart.BotWorking
			if a.doing = tx.RoomActivityReading(); v.splitting(m) {
				a.doing = tx.RoomActivitySplitting()
			}
			body = func() { v.typing(c, a, open) }
		default:
			continue
		}
		// Going on from its own words right above needs no second picture.
		s.after = follows(last, feedRow{kind: rowMember, author: m.ID, atMs: v.now.UnixMilli()})
		last = feedRow{kind: rowSystem}
		top := float32(12)
		if s.after {
			top = kit.BotBubbleGap
		}
		box := ui.Box(c.Key("now-"+m.ID)).FillWidth().MinWidth(0).Margin(top, 0, 0, 0)
		if !v.still(c) {
			anim := kit.MotionSelectionGlideAnim(kit.MotionContextMode(c))
			box.Transition(ui.ElementTransition{
				Position: true, Animation: &anim, ExitDuration: 90 * time.Millisecond, ExitDelay: -1,
				Enter: &ui.Motion{Y: 10, Scale: .96, Opacity: 0}, Exit: &ui.Motion{Opacity: 0},
			})
		}
		box.Children(func() { v.says(c, s, body) })
	}
	if next > 0 {
		// The minutes on the bubbles move while somebody works.
		c.After(next)
	}
}

// typing is a member at work: the dots, what it is on, and for how long. It
// opens the member's own chat.
func (v *view) typing(c *ui.Context, a activity, open func()) {
	p, tx := v.p, v.tx
	btn := ui.ButtonBase(c.Key("typing")).MinWidth(0).Gap(9).AlignItems(ui.Center).Justify(ui.Start).Padding(1, 0).
		Label(tx.RoomOpenSessionOfFmt(a.m.Name)).Tooltip(tx.RoomOpenSessionOfFmt(a.m.Name))
	// Until it has a chat of its own, there is nothing to open.
	btn.Disabled(a.m.SessionID == "")
	btn.OnClick(open)
	btn.Children(func() {
		kit.RenderTypingDots(c, v.tones.Tertiary, v.still(c))
		tone := v.tones.Secondary
		if kit.TouchHover(c, btn) {
			tone = p.Text
		}
		if a.doing != "" {
			ui.Text(c, a.doing).FontSize(kit.FontBody).LineHeight(1.4).TextColor(tone).MaxLines(2).Ellipsis("…").Shrink(1).MinWidth(0)
		}
		switch {
		case a.quiet > 0:
			ui.Text(c, tx.RoomQuietFmt(max(1, int(a.quiet.Minutes())))).FontSize(kit.FontLabel).TextColor(p.Warning).SingleLine().Shrink(0)
		case a.since >= time.Minute:
			ui.Text(c, workedFor(tx, a.since)).FontSize(kit.FontLabel).TextColor(v.tones.Tertiary).SingleLine().Shrink(0)
		}
	})
}

// workedFor is a time in minutes, or in hours and minutes.
func workedFor(tx locales.Messages, d time.Duration) string {
	m := int(d.Minutes())
	if m < 60 {
		return tx.RoomMinutesFmt(m)
	}
	return tx.RoomHoursFmt(m/60, m%60)
}

// stopped is a member that cannot go on until the person looks at its chat.
func (v *view) stopped(c *ui.Context, text string, tone ui.Color, open func()) {
	ui.Text(c, text).FontSize(kit.FontReading).LineHeight(1.45).TextColor(tone).MinWidth(0)
	ui.Row(c).Margin(2, 0, 2, 0).Children(func() {
		kit.BindTouchClick(c, kit.ChatPill(c, "open", v.tx.RoomOpenSession()), open)
	})
}

// pausedLine says who paused the hive or why, and lets it go on.
func (v *view) pausedLine(c *ui.Context) {
	tx, e, st := v.tx, v.e, v.st
	text := tx.RoomPausedByFmt(v.names.of(e.PausedBy))
	if e.PausedBy == agentproto.RoomAuthorPerson {
		text = tx.RoomPausedByYou()
	}
	tone := v.tones.Tertiary
	if why := strings.TrimSpace(e.PausedWhy); why != "" {
		text, tone = tx.RoomPausedWhyFmt(v.names.why(why)), v.p.Warning
	}
	ui.Box(c.Key("now-paused")).FillWidth().Margin(14, 0, 0, 0).Children(func() {
		v.middle(c, func() {
			ui.Text(c, text).FontSize(v.lineSize()).LineHeight(1.45).TextColor(tone).TextAlign(ui.Center).MinWidth(0).MaxWidthPercent(92)
			kit.BindTouchClick(c, kit.ChatPill(c, "go-on", tx.RoomGoOn()).Disabled(st.busy["resume"]), func() {
				st.busy["resume"] = true
				v.ctrl.host.Rooms().Resume(e.Key, v.doneErr(func() { delete(st.busy, "resume") }))
			})
		})
	})
}

// waitingTask is a task nobody can take, which the person gives to somebody.
func (v *view) waitingTask(c *ui.Context, t agentproto.RoomTask) {
	text := v.tx.RoomWaitsFmt(v.names.quoted(t.ID))
	if why := strings.TrimSpace(t.Reason); why != "" {
		text = v.tx.RoomWaitsWhyFmt(v.names.quoted(t.ID), v.names.why(why))
	}
	ui.Box(c.Key("now-waits-"+t.ID)).FillWidth().Margin(14, 0, 0, 0).Children(func() {
		v.middle(c, func() {
			ui.Text(c, text).FontSize(v.lineSize()).LineHeight(1.45).TextColor(v.p.Warning).TextAlign(ui.Center).MinWidth(0).MaxWidthPercent(92)
			v.giveMenu(c, kit.ChatPill(c, "give", v.tx.RoomGiveTo()), t, "now")
		})
	})
}
