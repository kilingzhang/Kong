package room

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	e := v.e()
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
	for _, t := range v.e().Tasks {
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
	if !v.e().Live() {
		switch {
		case m.ID == v.e().Reviewer:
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
		a.text = tx.RoomActivityAskingFmt(taskTitle(tx, v.e(), task))
	case holds && a.busy && v.e().Mode == agentproto.RoomModeEach && task.For == m.ID:
		a.text = tx.RoomActivityAnswering()
		a.doing = a.text
	case holds && a.busy:
		a.text = taskTitle(tx, v.e(), task)
		a.doing = a.text
		if step := taskStep(task); step != "" {
			a.text += " · " + step
			a.doing = step
		}
	case a.busy && v.e().State == agentproto.RoomStateReviewing && m.ID == v.e().Reviewer:
		a.text = tx.RoomActivityReviewing()
		if v.e().Mode == agentproto.RoomModeEach {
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
			a.since = v.now().Sub(time.UnixMilli(*sess.TurnStartedAt))
		}
		if st := sess.TurnStall; st != nil && st.SinceMs > 0 {
			if q := v.now().Sub(time.UnixMilli(st.SinceMs)); q >= quietAfter {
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
	e := v.e()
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
		left := putsAway - v.now().Sub(time.UnixMilli(r.AtMs))
		return left <= 0, max(left, 0)
	}
	return true, 0
}

// splitting reports the lead of a hive with no tasks yet: it works out who
// does what.
func (v *view) splitting(m agentproto.RoomMember) bool {
	e := v.e()
	return m.ID == e.Lead && len(e.Tasks) == 0 && e.Mode != agentproto.RoomModeEach && e.State == agentproto.RoomStateWorking &&
		!slices.ContainsFunc(e.Records, func(r agentproto.RoomRecord) bool { return r.Say != nil && r.Author == m.ID })
}

// lasts says how long a member shows no sign of work, or else how long it has
// been at it, "" for less than a minute.
func (a activity) lasts(tx locales.Messages) (text string, quiet bool) {
	switch {
	case a.quiet > 0:
		return tx.RoomQuietFmt(max(1, int(a.quiet.Minutes()))), true
	case a.since >= time.Minute:
		return workedFor(tx, a.since), false
	}
	return "", false
}

// activityText is what a member does, and for how long; a quiet one says how
// long it has shown no sign of work.
func (v *view) activityText(id string) {
	p, now := v.p, live.Of(func() activity {
		m, _ := v.e().Member(id)
		return v.activityOf(m)
	})
	ui.Text(live.Of(func() string { return now().text })).Style(style.FontSize(kit.FontBody), style.TextColor(v.tones.Secondary), style.When(func() bool { return now().warn }, style.TextColor(p.Warning)), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.Shrink(1), style.MinWidth(0))
	v.lastsText(func() (string, bool) { return now().lasts(v.tx) }, p.Tertiary)
}

// lastsText shows for how long, in tone, or as a warning once it is quiet.
func (v *view) lastsText(lasts func() (string, bool), tone style.Color) {
	text, quiet := live.Two(lasts)
	live.Show(func() bool { return text() != "" }, func() {
		ui.Text(text).Style(style.FontSize(kit.FontLabel), style.TextColor(tone), style.When(quiet, style.TextColor(v.p.Warning)), style.SingleLine(true), style.NoShrink(true))
	})
}

// turns is when what the room says next changes by the time alone, 0 for never:
// the minutes somebody works, or what the person said being taken up.
func (v *view) turns() time.Duration {
	next := v.startsIn()
	soonest := func(d time.Duration) {
		if d > 0 && (next == 0 || d < next) {
			next = d
		}
	}
	if !v.e().Live() {
		return 0
	}
	for _, m := range v.activeMembers() {
		a := v.activityOf(m)
		if !a.busy {
			continue
		}
		_, again := v.types(a)
		soonest(again)
		if a.since > 0 {
			soonest(time.Minute - a.since%time.Minute)
		}
		if sess, ok := v.ctrl.host.FindSession(m.SessionID); ok && sess.TurnStall != nil && sess.TurnStall.SinceMs > 0 {
			quiet := v.now().Sub(time.UnixMilli(sess.TurnStall.SinceMs))
			if quiet < quietAfter {
				soonest(quietAfter - quiet)
			} else {
				soonest(time.Minute - quiet%time.Minute)
			}
		}
	}
	return next
}

// ---- The end of the chat ----

// shown are the conversation's rows without the lines about what still goes
// on: the end of the chat says those, with what the person can do.
func (v *view) shown(rows []feedRow) []feedRow {
	e := v.e()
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
func (v *view) ending() {
	e := v.e
	live.From(func() *sentWords { return v.st.composer.sent }, func(sent *sentWords) {
		if sent != nil {
			v.sentBubble(sent)
		}
	})
	live.Show(func() bool { return e().State == agentproto.RoomStatePaused }, v.pausedLine)
	waiting := func() []agentproto.RoomTask {
		if !e().Live() {
			return nil
		}
		return slices.DeleteFunc(slices.Clone(e().Tasks), func(t agentproto.RoomTask) bool { return !waits(t) })
	}
	live.Each(waiting, func(t agentproto.RoomTask) string { return t.ID }, func(id string, now func() agentproto.RoomTask) { v.waitingTask(id, now) })
	live.Each(v.goesOn, func(g goingOn) string { return g.id }, v.goingLine)
}

// goingOn is what the end of the chat says of a member: what it does, or what
// keeps it from going on.
type goingOn struct {
	id, name, session string
	// why says what it cannot go on without the person for, "" while it works,
	// and warns that something went wrong.
	why   string
	warns bool
	// doing is what it works on, "" when all there is to say is that it does, and
	// lasts for how long; quiet says that it has shown no sign of it since.
	doing, lasts string
	quiet        bool
	// after says that it goes on from its own words right above, which needs no
	// second picture.
	after bool
}

// goesOn are the members the end of the chat says something of.
func (v *view) goesOn() []goingOn {
	e, tx := v.e(), v.tx
	if !e.Live() {
		return nil
	}
	reading, soon, last := v.reading(), v.startsIn() > 0, v.lastSaid()
	var out []goingOn
	for _, m := range v.activeMembers() {
		a := v.activityOf(m)
		g := goingOn{id: m.ID, name: m.Name, session: m.SessionID}
		switch {
		case m.Trouble != "":
			g.why, g.warns = tx.RoomActivityTroubleFmt(v.names.why(m.Trouble)), true
		case a.approval:
			g.why = tx.RoomActivityApproval()
		case a.busy:
			if on, _ := v.types(a); !on {
				continue
			}
			g.doing = a.doing
			g.lasts, g.quiet = a.lasts(tx)
		case reading[m.ID] && soon && e.State != agentproto.RoomStatePaused:
			// Its session is about to start on what the person said.
			if g.doing = tx.RoomActivityReading(); v.splitting(m) {
				g.doing = tx.RoomActivitySplitting()
			}
		default:
			continue
		}
		g.after = len(out) == 0 && follows(last, feedRow{kind: rowMember, author: m.ID, atMs: v.now().UnixMilli()})
		out = append(out, g)
	}
	return out
}

// lastSaid is the row the end of the chat goes on from.
func (v *view) lastSaid() feedRow {
	lines := v.lines()
	if len(lines) == 0 || v.st.composer.sent != nil {
		return feedRow{kind: rowSystem}
	}
	return lines[len(lines)-2].row
}

// goingLine is a member at the end of the chat, as somebody typing, or as
// somebody who waits for the person.
func (v *view) goingLine(id string, now func() goingOn) {
	after := func() bool { return now().after }
	box := ui.Box().Key("now-"+id).Style(style.Width(style.Fill), style.MinWidth(0), style.Margin(12, 0, 0, 0), style.When(after, style.Margin(kit.BotBubbleGap, 0, 0, 0)))
	if !v.still() {
		box.Style(ui.Animate(&ui.Transition{
			Position: true, Pose: true, Opacity: true, Animation: kit.MotionSelectionGlideAnim(kit.MotionContextMode()),
			ExitDuration: 90 * time.Millisecond, ExitDelay: -1,
		}), style.Enter(style.Y(10), style.Scale(.96), style.Opacity(0)), style.Exit(style.Opacity(0)))
	}
	box.Children(func() {
		live.From(func() says {
			o := says{key: "now-" + id, who: id, after: after(), acts: true, mood: pixelart.BotWorking}
			if now().why != "" {
				o.mood = pixelart.BotNeedsYou
			}
			return o
		}, func(o says) {
			open := func() { v.ctrl.host.OpenSession(now().session) }
			v.says(o, func() {
				if o.mood == pixelart.BotNeedsYou {
					v.stopped(now, open)
				} else {
					v.typing(now, open)
				}
			})
		})
	})
}

// typing is a member at work: the dots, what it is on, and for how long. It
// opens the member's own chat.
func (v *view) typing(now func() goingOn, open func()) {
	name := live.Of(func() string { return v.tx.RoomOpenSessionOfFmt(now().name) })
	btn := ui.ButtonBase().Key("typing").Style(style.MinWidth(0), style.Gap(9), style.Align(style.Center), style.Justify(style.Start), style.Padding(1, 0),
		style.TextColor(v.tones.Secondary), kit.Hovered(style.TextColor(v.p.Text))).Label(name).Tooltip(name)
	// Until it has a chat of its own, there is nothing to open.
	btn.Disabled(live.Of(func() bool { return now().session == "" }))
	btn.OnClick(open)
	btn.Children(func() {
		kit.RenderTypingDots(v.tones.Tertiary, v.still())
		live.Show(func() bool { return now().doing != "" }, func() {
			ui.Text(live.Of(func() string { return now().doing })).Style(style.FontSize(kit.FontBody), style.LineHeight(1.4), style.MaxLines(2), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
		})
		v.lastsText(func() (string, bool) { return now().lasts, now().quiet }, v.tones.Tertiary)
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
func (v *view) stopped(now func() goingOn, open func()) {
	ui.Text(live.Of(func() string { return now().why })).Style(style.FontSize(kit.FontReading), style.LineHeight(1.45), style.TextColor(v.p.Text), style.When(live.Of(func() bool { return now().warns }), style.TextColor(v.p.Warning)), style.MinWidth(0))
	ui.Row().Style(style.Margin(2, 0, 2, 0)).Children(func() {
		kit.BindTouchClick(kit.ChatPill("open", v.tx.RoomOpenSession()), open)
	})
}

// pausedLine says who paused the hive or why, and lets it go on.
func (v *view) pausedLine() {
	tx, st := v.tx, v.st
	ui.Box().Key("now-paused").Style(style.Width(style.Fill), style.Margin(14, 0, 0, 0)).Children(func() {
		v.middle(func() {
			live.View(func() {
				by, why := live.Pair(func() (string, string) { return v.e().PausedBy, strings.TrimSpace(v.e().PausedWhy) })
				switch {
				case why != "":
					v.quietLine(tx.RoomPausedWhyFmt(v.names.why(why)), v.p.Warning)
				case by == agentproto.RoomAuthorPerson:
					v.quietLine(tx.RoomPausedByYou(), v.tones.Tertiary)
				default:
					v.quietLine(tx.RoomPausedByFmt(v.names.of(by)), v.tones.Tertiary)
				}
			})
			kit.BindTouchClick(kit.ChatPill("go-on", tx.RoomGoOn()).Disabled(live.Of(func() bool { return st.busy["resume"] })), func() {
				v.once("resume", v.ctrl.host.Rooms().Resume)
			})
		})
	})
}

// waitingTask is a task nobody can take, which the person gives to somebody.
func (v *view) waitingTask(id string, now func() agentproto.RoomTask) {
	ui.Box().Key("now-waits-"+id).Style(style.Width(style.Fill), style.Margin(14, 0, 0, 0)).Children(func() {
		v.middle(func() {
			live.From(func() string {
				if why := strings.TrimSpace(now().Reason); why != "" {
					return v.tx.RoomWaitsWhyFmt(v.names.quoted(id), v.names.why(why))
				}
				return v.tx.RoomWaitsFmt(v.names.quoted(id))
			}, func(text string) { v.quietLine(text, v.p.Warning) })
			v.giveMenu(kit.ChatPill("give", v.tx.RoomGiveTo()), id, "now")
		})
	})
}
