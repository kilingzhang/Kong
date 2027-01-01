package room

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// OverviewArgs place a room's card body in the session overview.
type OverviewArgs struct {
	Theme         *ui.Theme
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	RoomKey       string
	Width, Height func() float32
}

// RenderOverview is the body of a room's card in the session overview: what
// waits on the person, what each member does now, and how far the tasks got
// (docs/specs/hive.md 7.5). The card itself opens the room, so nothing here
// takes a click.
func (ctrl *Controller) RenderOverview(args OverviewArgs) {
	e, ok := live.Two(func() (*agentchat.RoomEntry, bool) { return ctrl.host.Rooms().Room(args.RoomKey) })
	live.Show(ok, func() {
		p, tx, blockID := args.Palette, args.Tx, "overview-"+args.RoomKey
		v := &view{ctrl: ctrl, p: p, tx: tx, tones: args.Tones, e: e, now: ctrl.now, names: names{e: e, tx: tx},
			args: Args{Theme: args.Theme, Palette: p, Tx: tx, BlockID: blockID, RoomKey: args.RoomKey, PaneW: args.Width}}
		ui.Column().Key("room-"+blockID).Style(s.Width(args.Width), s.Height(args.Height), s.Padding(10, 12), s.Gap(3), s.Overflow(s.Clip)).Children(func() {
			v.glance(kit.FontLabel, 0)
		})
	})
}

// glance is how a room goes at a glance: what waits on the person, what each
// member does now, and how far the tasks got. most > 0 keeps the member lines
// to that many.
func (v *view) glance(size float32, most int) {
	p, tx, e := v.p, v.tx, v.e
	live.Sync(func() {
		if d := v.turns(); d > 0 {
			live.Again(d)
		}
	})
	live.From(func() []string {
		var texts []string
		for _, line := range v.overviewWaiting() {
			texts = append(texts, line.text)
		}
		return texts
	}, func(texts []string) {
		for _, text := range texts {
			ui.Row().Style(s.Width(s.Fill), s.MinHeight(size+10), s.Gap(7), s.Align(s.Center)).Children(func() {
				kit.RenderStatusDot(6, kit.WaitingColor(kit.IsDark()))
				ui.Text(text).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			})
		}
	})
	live.Each(func() []agentproto.RoomMember {
		all := v.activeMembers()
		if most > 0 && len(all) > most {
			all = all[:most]
		}
		return all
	}, func(m agentproto.RoomMember) string { return m.ID }, func(id string, now func() agentproto.RoomMember) {
		ui.Row().Key("room-glance-member-"+v.args.BlockID+"-"+id).Style(s.Width(s.Fill), s.Height(size+14), s.Gap(7), s.Align(s.Center)).Children(func() {
			v.face(now(), size+6)
			ui.Text(live.Of(func() string { return now().Name })).Style(s.FontSize(size), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
			v.activityText(id)
		})
	})
	live.Show(func() bool { return len(e().Tasks) > 0 }, func() {
		done := live.Of(func() float32 { return float32(e().DoneCount()) / float32(max(1, len(e().Tasks))) })
		ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Gap(8), s.Align(s.Center), s.Margin(4, 0, 0, 0)).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() { kit.RenderShareBar("tasks", p, done, p.Success) })
			ui.Text(live.Of(func() string { return progress(tx, e()) })).Style(s.FontSize(kit.Smaller(size)), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
		})
	})
}

// progress says how many of the tasks are done.
func progress(tx locales.Messages, e *agentchat.RoomEntry) string {
	return tx.RoomTasksProgressFmt(strconv.Itoa(e.DoneCount()), strconv.Itoa(len(e.Tasks)))
}

// NeedsYou counts what in a room waits on the person, besides a pause of
// their own: what the sidebar and the overview flag.
func (ctrl *Controller) NeedsYou(e *agentchat.RoomEntry, tx locales.Messages) int {
	n := len(ctrl.glimpse(e, tx).overviewWaiting())
	if e.State == agentproto.RoomStatePaused && e.PausedBy == agentproto.RoomAuthorPerson {
		n--
	}
	return n
}

// waitLine is something that waits on the person, in words, and what takes the
// person to it, nil for what has no place of its own.
type waitLine struct {
	text string
	open func()
}

func (v *view) overviewWaiting() []waitLine {
	e, tx := v.e(), v.tx
	var out []waitLine
	add := func(text string, open func()) { out = append(out, waitLine{text, open}) }
	atTask := func(t agentproto.RoomTask) func() { return func() { v.show(v.taskRecord(t)) } }
	if e.State == agentproto.RoomStatePaused {
		if e.PausedBy == agentproto.RoomAuthorPerson {
			add(tx.RoomPausedByYou(), nil)
		} else {
			add(tx.RoomPausedByFmt(v.names.of(e.PausedBy)), nil)
		}
	}
	if !e.Live() {
		return out
	}
	for _, t := range e.Tasks {
		if !asks(t) {
			continue
		}
		if m, ok := e.Member(t.Holder); ok {
			add(tx.RoomMemberAsksFmt(m.Name, taskTitle(tx, e, t)), atTask(t))
		} else {
			add(tx.RoomAsksYouFmt(taskTitle(tx, e, t)), atTask(t))
		}
	}
	if m, ok := v.asked(); ok {
		add(tx.RoomMemberWaitsAnswerFmt(m.Name), func() { v.show(v.askedAt(hearers{to: m.ID})) })
	}
	for _, m := range v.activeMembers() {
		sess, ok := v.ctrl.host.FindSession(m.SessionID)
		chat := func() { v.ctrl.host.OpenSession(m.SessionID) }
		switch {
		case m.Trouble != "":
			add(tx.RoomMemberStoppedFmt(m.Name, v.names.why(m.Trouble)), chat)
		case ok && sess.PendingApprovalCount > 0:
			add(tx.RoomMemberApprovalFmt(m.Name), chat)
		}
	}
	for _, t := range e.Tasks {
		if waits(t) {
			add(tx.RoomWaitsFmt(v.names.quoted(t.ID)), atTask(t))
		}
	}
	return out
}

// SidebarStatus is the group's line under its chat in the sidebar: what
// waits on the person first, then who works and how far the tasks got, or
// how the group ended.
func (ctrl *Controller) SidebarStatus(e *agentchat.RoomEntry, tx locales.Messages) string {
	text, _ := ctrl.glimpse(e, tx).status(true)
	return text
}

// status says in a line how the hive goes, and whether it waits on the
// person. full adds the progress and the conclusion, for a place that shows
// neither.
func (v *view) status(full bool) (text string, waiting bool) {
	e, tx := v.e(), v.tx
	if e.Starting {
		return tx.RoomStartCalling(), false
	}
	if e.State != agentproto.RoomStatePaused || e.PausedBy != agentproto.RoomAuthorPerson {
		if w := v.overviewWaiting(); len(w) > 0 {
			return w[0].text, true
		}
	}
	switch e.State {
	case agentproto.RoomStateEnded:
		return tx.RoomStateEnded(), false
	case agentproto.RoomStateFinished:
		if c := firstLine(e.Conclusion); c != "" && full {
			return tx.RoomSidebarDoneFmt(c), false
		}
		return tx.RoomStateFinished(), false
	case agentproto.RoomStatePaused:
		return tx.RoomStatePaused(), false
	}
	active := v.activeMembers()
	var busy []string
	for _, m := range active {
		// Whoever shows as typing in the conversation: one about to stop does not
		// count.
		if v.memberBusy(m) {
			if on, _ := v.types(v.activityOf(m)); on {
				busy = append(busy, m.Name)
			}
		}
	}
	work := tx.RoomSidebarWorkingFmt(joinNames(tx, busy))
	if full && len(busy) > 2 {
		// A narrow line has no room for all their names and the progress.
		work = tx.RoomSidebarWorkingManyFmt(len(busy))
	}
	got := ""
	if len(e.Tasks) > 0 && full {
		got = progress(tx, e)
	}
	switch {
	case len(busy) > 0:
		return kit.JoinWords(work, got), false
	case got != "":
		return got, false
	}
	return tx.RoomSidebarMetaFmt(len(active)), false
}

// title names a hive: one that lives in a chat goes by that chat's title,
// as its row in the sidebar does.
func (c *Controller) title(e *agentchat.RoomEntry) string {
	if e.Home != "" {
		if sess, ok := c.host.FindSession(e.Home); ok && strings.TrimSpace(sess.Title) != "" {
			return sess.Title
		}
	}
	return e.Title
}
