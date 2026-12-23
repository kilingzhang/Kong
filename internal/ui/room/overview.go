package room

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// OverviewArgs place a room's card body in the session overview.
type OverviewArgs struct {
	Theme         *ui.Theme
	Palette       kit.Palette
	Tones         kit.AgentTones
	Tx            locales.Messages
	RoomKey       string
	Width, Height float32
}

// RenderOverview is the body of a room's card in the session overview: what
// waits on the person, what each member does now, and how far the tasks got
// (docs/specs/hive.md 7.5). The card itself opens the room, so nothing here
// takes a click.
func (ctrl *Controller) RenderOverview(c *ui.Context, args OverviewArgs) {
	e, ok := ctrl.host.Rooms().Room(args.RoomKey)
	if !ok {
		return
	}
	p, tx := args.Palette, args.Tx
	v := &view{ctrl: ctrl, p: p, tx: tx, tones: args.Tones, e: e, now: ctrl.now(), names: names{e: e, tx: tx},
		args: Args{Theme: args.Theme, Palette: p, Tx: tx, BlockID: "overview-" + e.Key, RoomKey: e.Key, PaneW: args.Width}}
	ui.Column(c.Key("room-overview-"+e.Key)).Width(args.Width).Height(args.Height).Padding(10, 12).Gap(3).Clip().Children(func() {
		v.glance(c, kit.FontLabel, 0)
	})
}

// glance is how a room goes at a glance: what waits on the person, what each
// member does now, and how far the tasks got. maxMembers > 0 keeps the
// member lines to that many.
func (v *view) glance(c *ui.Context, size float32, maxMembers int) {
	p, tx, e := v.p, v.tx, v.e
	for _, line := range v.overviewWaiting() {
		ui.Row(c).FillWidth().MinHeight(size + 10).Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(p.Accent)
			ui.Text(c, line.text).FontSize(size).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		})
	}
	for i, m := range v.activeMembers() {
		if maxMembers > 0 && i == maxMembers {
			break
		}
		a := v.activityOf(m)
		ui.Row(c.Key("room-glance-member-" + v.args.BlockID + "-" + m.ID)).FillWidth().Height(size + 14).Gap(7).AlignItems(ui.Center).Children(func() {
			v.face(c, m, size+6)
			ui.Text(c, m.Name).FontSize(size).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0)
			v.activityText(c, a, true)
		})
	}
	if total := len(e.Tasks); total > 0 {
		done := e.DoneCount()
		ui.Row(c).FillWidth().Height(24).Gap(8).AlignItems(ui.Center).Margin(4, 0, 0, 0).Children(func() {
			track := ui.Box(c).Grow(1).Height(4).Radius(2).Background(p.Border).Clip()
			track.Children(func() {
				ui.Box(c).WidthPercent(float32(done) * 100 / float32(total)).FillHeight().Radius(2).Background(p.Success)
			})
			ui.Text(c, tx.RoomTasksProgressFmt(strconv.Itoa(done), strconv.Itoa(total))).FontSize(kit.Smaller(size)).TextColor(p.Muted).SingleLine().Shrink(0)
		})
	}
}

// NeedsYou counts what in a room waits on the person, besides a pause of
// their own: what the sidebar and the overview flag.
func (ctrl *Controller) NeedsYou(e *agentchat.RoomEntry, tx locales.Messages) int {
	v := &view{ctrl: ctrl, tx: tx, e: e, names: names{e: e, tx: tx}}
	n := len(v.overviewWaiting())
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
	e, tx := v.e, v.tx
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
	v := &view{ctrl: ctrl, tx: tx, e: e, now: ctrl.now(), names: names{e: e, tx: tx}}
	text, _ := v.status(true)
	return text
}

// status says in a line how the hive goes, and whether it waits on the
// person. full adds the progress and the conclusion, for a place that shows
// neither.
func (v *view) status(full bool) (text string, waiting bool) {
	e, tx := v.e, v.tx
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
	progress := ""
	if total := len(e.Tasks); total > 0 && full {
		progress = tx.RoomTasksProgressFmt(strconv.Itoa(e.DoneCount()), strconv.Itoa(total))
	}
	switch {
	case len(busy) > 0 && progress != "":
		return work + " · " + progress, false
	case len(busy) > 0:
		return work, false
	case progress != "":
		return progress, false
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
