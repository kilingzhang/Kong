package room

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// dock is what stands above the composer: what waits on the person, Who's
// doing what, and Tasks; then the composer (docs/specs/hive.md 7.2).
func (v *view) dock(c *ui.Context) {
	e := v.e
	side := float32(20)
	if v.args.Phone {
		side = 12
	}
	ui.Column(c.Key("room-dock-"+v.args.BlockID)).FillWidth().Shrink(0).AlignItems(ui.Center).Padding(0, side, 12, side).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(contentMax).Gap(8).Children(func() {
			v.waiting(c)
			if e.Live() && len(v.activeMembers()) > 0 {
				v.whoCard(c)
			}
			if len(e.Tasks) > 0 {
				v.tasksCard(c)
			}
			v.composer(c)
		})
	})
}

// ---- Who's doing what ----

// activity is what one member does now, in a line.
type activity struct {
	m     agentproto.RoomMember
	busy  bool
	text  string
	since time.Duration
	quiet time.Duration
	warn  bool
}

// memberBusy reports whether a member's session has a turn going.
func (v *view) memberBusy(m agentproto.RoomMember) bool {
	if m.Left || m.SessionID == "" {
		return false
	}
	sess, ok := v.ctrl.host.FindSession(m.SessionID)
	return ok && sess.HasActiveWork()
}

// waitsOnPerson reports whether Waiting on you shows m already: its
// question, its trouble, or its approval. Who's doing what leaves it out,
// so nothing that waits on the person shows twice above the composer.
func (v *view) waitsOnPerson(m agentproto.RoomMember) bool {
	if a, ok := v.asked(); m.Trouble != "" || ok && a.ID == m.ID {
		return true
	}
	if sess, ok := v.ctrl.host.FindSession(m.SessionID); ok && sess.PendingApprovalCount > 0 {
		return true
	}
	for _, t := range v.e.Tasks {
		if t.Holder == m.ID && t.State == agentproto.RoomTaskAsking && strings.TrimSpace(t.Question) != "" {
			return true
		}
	}
	return false
}

// asked is the member whose word to the person ended the room's talk, while
// nobody works: the room waits on the person's answer.
func (v *view) asked() (agentproto.RoomMember, bool) {
	e := v.e
	if e.AskedBy == "" || e.State == agentproto.RoomStatePaused || !e.Live() {
		return agentproto.RoomMember{}, false
	}
	m, ok := e.Member(e.AskedBy)
	if !ok || m.Left {
		return agentproto.RoomMember{}, false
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
	asked, waits := v.asked()
	switch {
	case waits && asked.ID == m.ID:
		a.text = tx.RoomActivityWaitsAnswer()
	case m.Trouble != "":
		a.text, a.warn = tx.RoomActivityTroubleFmt(m.Trouble), true
	case ok && sess.PendingApprovalCount > 0:
		a.text, a.warn = tx.RoomActivityApproval(), true
	case holds && task.State == agentproto.RoomTaskAsking:
		a.text = tx.RoomActivityAskingFmt(task.Title)
	case holds && a.busy:
		a.text = task.Title
		if step := taskStep(task); step != "" {
			a.text += " · " + step
		}
	case a.busy && v.e.State == agentproto.RoomStateReviewing && m.ID == v.e.Reviewer:
		a.text = tx.RoomActivityReviewing()
	case a.busy:
		a.text = tx.RoomActivityWorking()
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

// lastActor is the member whose record came last.
func (v *view) lastActor() string {
	for i := len(v.e.Records) - 1; i >= 0; i-- {
		id := v.e.Records[i].Author
		if m, ok := v.e.Member(id); ok && !m.Left {
			return id
		}
	}
	return ""
}

// elapsed is a duration as a clock: 0:42, 12:05, 1:02:09.
func elapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int(d.Seconds())
	if s >= 3600 {
		return strconv.Itoa(s/3600) + ":" + pad2(s/60%60) + ":" + pad2(s%60)
	}
	return strconv.Itoa(s/60) + ":" + pad2(s%60)
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// whoCard is one line for the member that acted last and a count of the
// others; open, one line per member. A line opens that member's session.
func (v *view) whoCard(c *ui.Context) {
	p, tx, st := v.p, v.tx, v.st
	var acts []activity
	busy := 0
	for _, m := range v.activeMembers() {
		if v.waitsOnPerson(m) {
			continue
		}
		a := v.activityOf(m)
		if a.busy {
			busy++
		}
		acts = append(acts, a)
	}
	if len(acts) == 0 {
		return
	}
	// Busy members come first; the rest keep the room's order.
	ordered := make([]activity, 0, len(acts))
	for _, a := range acts {
		if a.busy {
			ordered = append(ordered, a)
		}
	}
	for _, a := range acts {
		if !a.busy {
			ordered = append(ordered, a)
		}
	}
	// The line leads with the member that acted last, among those at work
	// when anybody is, so it never names an idle member while others work.
	lead := ordered[0]
	if id := v.lastActor(); id != "" {
		for _, a := range ordered {
			if a.m.ID == id && (a.busy || busy == 0) {
				lead = a
				break
			}
		}
	}
	if busy > 0 {
		// The time on the lines moves while somebody works.
		c.After(time.Second)
	}
	v.dockCard(c, "room-who-"+v.args.BlockID, func() {
		head := ui.ButtonBase(c.Key("room-who-head")).FillWidth().Height(36).Padding(0, 10).Gap(8).AlignItems(ui.Center).
			Label(tx.RoomWhoTitle()).Expanded(st.shown.who)
		if kit.TouchHover(c, head) {
			head.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, head)
		head.Children(func() {
			if st.shown.who {
				ui.Text(c, tx.RoomWhoTitle()).FontSize(12).FontWeight(600).TextColor(v.tones.Secondary).Grow(1)
			} else {
				v.avatar(c, lead.m, 20, false)
				ui.Text(c, lead.m.Name).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
				v.activityText(c, lead, true)
			}
			others := busy
			if lead.busy {
				others--
			}
			if !st.shown.who && others > 0 {
				ui.Text(c, tx.RoomOthersWorkingFmt(others)).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(0)
			}
			v.chevron(c, st.shown.who)
		})
		head.OnClick(func() { st.shown.who = !st.shown.who })
		if !st.shown.who {
			return
		}
		ui.Column(c.Key("room-who-list")).FillWidth().Padding(0, 4, 6, 4).Children(func() {
			for _, a := range ordered {
				v.activityRow(c, a)
			}
		})
	})
}

// activityText is what a member does, and for how long; a quiet one says how
// long it has shown no sign of work.
func (v *view) activityText(c *ui.Context, a activity, grow bool) {
	p, tx := v.p, v.tx
	tone := v.tones.Secondary
	if a.warn {
		tone = p.Warning
	}
	text := ui.Text(c, a.text).FontSize(12.5).TextColor(tone).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	if grow {
		text.Grow(1)
	}
	switch {
	case a.quiet > 0:
		ui.Text(c, tx.RoomQuietFmt(max(1, int(a.quiet.Minutes())))).FontSize(11.5).TextColor(p.Warning).SingleLine().Shrink(0)
	case a.since > 0:
		ui.Text(c, elapsed(a.since)).FontSize(11.5).TextColor(p.Tertiary).SingleLine().Shrink(0)
	}
}

func (v *view) activityRow(c *ui.Context, a activity) {
	p := v.p
	row := ui.ButtonBase(c.Key("who-"+a.m.ID)).FillWidth().Height(32).Padding(0, 6).Radius(8).Gap(8).AlignItems(ui.Center).
		Label(a.m.Name).Tooltip(v.tx.RoomOpenSessionOfFmt(a.m.Name))
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, row)
	row.Children(func() {
		v.avatar(c, a.m, 20, false)
		ui.Text(c, a.m.Name).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
		if a.m.ComputerName != "" && v.multiComputer() {
			ui.Text(c, a.m.ComputerName).FontSize(11).TextColor(p.Tertiary).SingleLine().Shrink(0)
		}
		v.activityText(c, a, true)
	})
	id := a.m.SessionID
	row.OnClick(func() { v.ctrl.host.OpenSession(id) })
}

func (v *view) chevron(c *ui.Context, open bool) {
	deg := float32(0)
	if open {
		deg = 90
	}
	kit.RenderDisclosureChevron(c, 12, .8, deg, v.tones.Tertiary)
}

// dockCard is the surface of the two cards above the composer.
func (v *view) dockCard(c *ui.Context, key string, body func()) {
	ui.Column(c.Key(key)).FillWidth().Radius(13).Clip().Background(v.tones.CardBg).Border(1, v.tones.CardBorder).Children(body)
}

// ---- Tasks ----

// tasksCard is the progress; open, the whole list, where the person adds a
// task or gives a free one to a member.
func (v *view) tasksCard(c *ui.Context) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	done, total := e.DoneCount(), len(e.Tasks)
	v.dockCard(c, "room-tasks-"+v.args.BlockID, func() {
		head := ui.ButtonBase(c.Key("room-tasks-head")).FillWidth().Height(36).Padding(0, 10).Gap(10).AlignItems(ui.Center).
			Label(tx.RoomTasksTitle()).Expanded(st.shown.tasks)
		if kit.TouchHover(c, head) {
			head.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, head)
		head.Children(func() {
			ui.Text(c, tx.RoomTasksTitle()).FontSize(12).FontWeight(600).TextColor(v.tones.Secondary).Shrink(0)
			frac := float32(done) / float32(max(total, 1))
			ui.Box(c).Grow(1).Height(4).Radius(2).Background(p.Text.Alpha(.08)).Children(func() {
				ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).WidthPercent(frac * 100).Radius(2).Background(p.Success)
			})
			ui.Text(c, tx.RoomTasksProgressFmt(strconv.Itoa(done), strconv.Itoa(total))).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(0)
			v.chevron(c, st.shown.tasks)
		})
		head.OnClick(func() { st.shown.tasks = !st.shown.tasks })
		if !st.shown.tasks {
			return
		}
		// A long list, or a task opened to all it says, scrolls in the card
		// and leaves the conversation its room.
		_, winH := c.Size()
		ui.Scroll(c.Key("room-task-scroll-" + v.args.BlockID)).FillWidth().MaxHeight(max(180, winH*.42)).Children(func() {
			// The right side leaves the scroll bar its own room.
			ui.Column(c.Key("room-task-list")).FillWidth().Padding(0, 12, 8, 4).Gap(1).Children(func() {
				for _, t := range e.Tasks {
					v.taskRow(c, t)
				}
				if e.Live() {
					v.addTask(c)
				}
			})
		})
	})
}

func (v *view) taskRow(c *ui.Context, t agentproto.RoomTask) {
	p, tx, st := v.p, v.tx, v.st
	open := st.openTask == t.ID
	ui.Column(c.Key("task-" + t.ID)).FillWidth().Children(func() {
		ui.Row(c).FillWidth().MinHeight(30).Padding(5, 6).Gap(8).AlignItems(ui.Start).Children(func() {
			v.taskIcon(c, t)
			btn := ui.ButtonBase(c.Key("task-open-" + t.ID)).Grow(1).Shrink(1).MinWidth(0).Radius(6).
				AlignItems(ui.Start).Justify(ui.Start).Label(t.Title).Expanded(open)
			if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
					title := ui.Text(c, t.Title).FontSize(12.5).TextColor(p.Text).Shrink(1).MinWidth(0)
					if t.State == agentproto.RoomTaskDone {
						title.TextColor(v.tones.Secondary)
					}
					var sub string
					switch {
					case open:
						// The whole of it shows below.
					case t.State == agentproto.RoomTaskDone && t.Result != "":
						sub = firstLine(t.Result)
					case t.State == agentproto.RoomTaskAsking:
						sub = tx.RoomTaskAsking()
					case t.Waiting:
						sub = tx.RoomTaskWaiting()
						if t.Reason != "" {
							sub += " · " + t.Reason
						}
					default:
						sub = taskStep(t)
					}
					if sub != "" {
						ui.Text(c, sub).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
				})
			})
			id := t.ID
			btn.OnClick(func() {
				if st.openTask == id {
					st.openTask = ""
				} else {
					st.openTask = id
				}
			})
			if t.Holder != "" {
				if m, ok := v.e.Member(t.Holder); ok {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
						v.avatar(c, m, 16, false)
						ui.Text(c, m.Name).FontSize(11.5).TextColor(p.Muted).SingleLine()
					})
				}
				return
			}
			if t.State == agentproto.RoomTaskOpen && v.e.Live() {
				v.giveButton(c, t)
			}
		})
		if open {
			v.taskBody(c, t)
		}
	})
}

// taskBody is everything a task says: what it asks for, its result, the
// checks and files, and the way to it in the conversation.
func (v *view) taskBody(c *ui.Context, t agentproto.RoomTask) {
	p, tx := v.p, v.tx
	ui.Column(c.Key("task-body-"+t.ID)).FillWidth().MinWidth(0).Gap(7).Padding(0, 8, 10, 30).Children(func() {
		if d := strings.TrimSpace(t.Details); d != "" {
			v.markdown(c, d, v.tones.Secondary, 12.5, 0)
		}
		if step := taskStep(t); step != "" && t.State != agentproto.RoomTaskDone {
			ui.Text(c, step).FontSize(12.5).TextColor(p.Muted)
		}
		if t.State == agentproto.RoomTaskAsking && t.Question != "" {
			v.markdown(c, t.Question, p.Text, 12.5, 0)
		}
		if r := strings.TrimSpace(t.Result); r != "" {
			v.markdown(c, r, p.Text, 13, 0)
		}
		for _, note := range t.Notes {
			v.markdown(c, note, v.tones.Secondary, 12.5, 0)
		}
		v.checkChips(c, t.Checks)
		for i, f := range t.Changed {
			if i == 8 {
				ui.Text(c, tx.RoomMoreFilesFmt(len(t.Changed)-8)).FontSize(11.5).TextColor(p.Muted)
				break
			}
			ui.Text(c.Key(f), f).FontSize(11.5).TextColor(p.Muted).SingleLine().TruncateMiddle()
		}
		switch {
		case len(t.Conflicts) > 0:
			ui.Text(c, tx.RoomMergeConflictFmt(strings.Join(t.Conflicts, ", "))).FontSize(12).TextColor(p.Warning)
		case t.Merged && t.Commit != "":
			ui.Text(c, tx.RoomMergedFmt(shortCommit(t.Commit), len(t.Changed))).FontSize(12).TextColor(v.tones.Secondary)
		}
		v.linkButton(c, "task-show-"+t.ID, tx.RoomViewInRoom(), func() { v.show(v.taskRecord(t)) })
	})
}

// taskRecord is where the conversation tells of a task: its result, or else
// where it was added.
func (v *view) taskRecord(t agentproto.RoomTask) int64 {
	for i := len(v.e.Records) - 1; i >= 0; i-- {
		if ch := v.e.Records[i].Task; ch != nil && ch.Task == t.ID && ch.Action == agentproto.RoomTaskFinish {
			return v.e.Records[i].Seq
		}
	}
	return t.AddedSeq
}

// firstLine is the first line of a markdown result as plain text, for a
// one-line summary.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimLeft(s, "#> ")
	for _, mark := range []string{"- ", "* ", "+ "} {
		s = strings.TrimPrefix(s, mark)
	}
	if i := strings.Index(s, ". "); i > 0 && i <= 3 && strings.Trim(s[:i], "0123456789") == "" {
		s = s[i+2:]
	}
	return strings.TrimSpace(kit.MarkdownMarks.Replace(s))
}

func (v *view) taskIcon(c *ui.Context, t agentproto.RoomTask) {
	p := v.p
	ui.Box(c).Size(16, 16).Center().Shrink(0).Margin(1, 0, 0, 0).Children(func() {
		switch t.State {
		case agentproto.RoomTaskDone:
			kit.StatusDoneIcon.View(c, 14, p.Success)
		case agentproto.RoomTaskDoing:
			kit.StatusWorkingIcon.View(c, 14, p.Accent)
		case agentproto.RoomTaskAsking:
			kit.StatusBlockedIcon.View(c, 14, p.Warning)
		default:
			ui.Box(c).Size(11, 11).Radius(6).Border(1.3, p.Tertiary)
		}
	})
}

// giveButton gives a free task to one of the members.
func (v *view) giveButton(c *ui.Context, t agentproto.RoomTask) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	key := "give-" + t.ID
	btn := ui.ButtonBase(c.Key(key)).Height(22).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(0).
		Label(tx.RoomGiveTo()).Disabled(st.busy[key])
	if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	} else {
		btn.Background(p.Text.Alpha(.05))
	}
	btn.Children(func() { ui.Text(c, tx.RoomGiveTo()).FontSize(11.5).TextColor(p.Text).SingleLine() })
	v.ctrl.host.AttachMenu(c, p, btn, "room-give-menu-"+t.ID, tx.RoomGiveTaskFmt(t.Title), func() []kit.ActionSheetItem {
		var items []kit.ActionSheetItem
		for _, m := range v.activeMembers() {
			id := m.ID
			items = append(items, kit.ActionSheetItem{Label: m.Name, Subtitle: v.activityOf(m).text, Run: func() {
				st.busy[key] = true
				v.ctrl.host.Rooms().Assign(e.Key, t.ID, id, func(err error) {
					delete(st.busy, key)
					v.ctrl.fail(tx, err)
				})
			}})
		}
		return items
	})
}

func (v *view) addTask(c *ui.Context) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	add := func() {
		title := strings.TrimSpace(st.taskDraft)
		if title == "" || st.busy["add-task"] {
			return
		}
		st.busy["add-task"] = true
		v.ctrl.host.Rooms().AddTask(e.Key, title, "", func(err error) {
			delete(st.busy, "add-task")
			if err != nil {
				v.ctrl.fail(tx, err)
				return
			}
			st.taskDraft = ""
		})
	}
	ui.Row(c.Key("room-add-task")).FillWidth().Padding(4, 6, 0, 6).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() { kit.AddIcon.View(c, 12, p.Tertiary) })
		in := ui.TextInputBase(c.Key("room-add-task-in"), &st.taskDraft).Grow(1).MinWidth(0).Height(26).FontSize(12.5).
			TextColor(p.Text).PlaceholderColor(p.Tertiary).Placeholder(tx.RoomAddTaskPlaceholder()).Label(tx.RoomAddTask())
		if in.Submitted() {
			add()
		}
		if strings.TrimSpace(st.taskDraft) != "" {
			kit.SettingsButton(c, "room-add-task-ok-"+v.args.BlockID, p, tx.RoomAddTask()).Disabled(st.busy["add-task"]).OnClick(add)
		}
	})
}

// ---- Waiting on you ----

// waiting is what stands still until the person acts: the room paused,
// questions, approvals, tasks nobody can take, and members that stopped.
func (v *view) waiting(c *ui.Context) {
	e := v.e
	if e.State == agentproto.RoomStatePaused {
		v.pausedItem(c)
	}
	if !e.Live() {
		return
	}
	for _, t := range e.Tasks {
		if t.State == agentproto.RoomTaskAsking && strings.TrimSpace(t.Question) != "" {
			v.askItem(c, t)
		}
	}
	if m, ok := v.asked(); ok {
		v.answerItem(c, m)
	}
	for _, m := range v.activeMembers() {
		sess, ok := v.ctrl.host.FindSession(m.SessionID)
		switch {
		case m.Trouble != "":
			v.waitItem(c, "trouble-"+m.ID, &m, v.tx.RoomMemberStoppedFmt(m.Name, m.Trouble), v.tx.RoomOpenSession(), m.SessionID)
		case ok && sess.PendingApprovalCount > 0:
			v.waitItem(c, "approve-"+m.ID, &m, v.tx.RoomMemberApprovalFmt(m.Name), v.tx.RoomOpenSession(), m.SessionID)
		}
	}
	for _, t := range e.Tasks {
		if t.Waiting && t.State == agentproto.RoomTaskOpen {
			text := v.tx.RoomWaitsFmt(t.Title)
			if why := strings.TrimSpace(t.Reason); why != "" {
				text = v.tx.RoomWaitsWhyFmt(t.Title, why)
			}
			v.waitTaskItem(c, t, text)
		}
	}
}

// waitSurface is the look of everything that waits on the person.
func (v *view) waitSurface(c *ui.Context, key string, body func()) {
	p := v.p
	ui.Column(c.Key(key)).FillWidth().Padding(10, 12).Gap(8).Radius(13).
		Background(p.Accent.Alpha(.07)).Border(1, p.Accent.Alpha(.35)).Children(body)
}

func (v *view) pausedItem(c *ui.Context) {
	p, tx, e := v.p, v.tx, v.e
	text := tx.RoomPausedByFmt(v.names.of(e.PausedBy))
	if e.PausedBy == agentproto.RoomAuthorPerson {
		text = tx.RoomPausedByYou()
	}
	if why := strings.TrimSpace(e.PausedWhy); why != "" {
		text = tx.RoomPausedWhyFmt(why)
	}
	ui.Row(c.Key("room-paused-"+v.args.BlockID)).FillWidth().Padding(8, 8, 8, 12).Gap(10).AlignItems(ui.Center).Radius(13).
		Background(p.WarningContainer).Children(func() {
		kit.PauseIcon.View(c, 14, p.WarningOnContainer).Shrink(0)
		ui.Text(c, text).FontSize(12.5).TextColor(p.WarningOnContainer).Grow(1).Shrink(1).MinWidth(0)
		kit.SettingsPrimaryButton(c, "room-go-on-"+v.args.BlockID, p, tx.RoomGoOn()).Disabled(v.st.busy["room-resume"]).OnClick(func() {
			v.st.busy["room-resume"] = true
			v.ctrl.host.Rooms().Resume(e.Key, v.doneErr(func() { delete(v.st.busy, "room-resume") }))
		})
	})
}

// askItem is a member's question: its options as buttons, and a field for
// any other answer.
func (v *view) askItem(c *ui.Context, t agentproto.RoomTask) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	key := "answer-" + t.ID
	answer := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" || st.busy[key] {
			return
		}
		st.busy[key] = true
		v.ctrl.host.Rooms().Answer(e.Key, t.ID, text, func(err error) {
			delete(st.busy, key)
			if err != nil {
				v.ctrl.fail(tx, err)
				return
			}
			delete(st.answers, t.ID)
		})
	}
	v.waitSurface(c, "ask-"+t.ID, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if m, ok := e.Member(t.Holder); ok {
				v.avatar(c, m, 20, false)
				ui.Text(c, tx.RoomMemberAsksFmt(m.Name, t.Title)).FontSize(12).FontWeight(500).TextColor(v.tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, tx.RoomAsksYouFmt(t.Title)).FontSize(12).FontWeight(500).TextColor(v.tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
		})
		v.markdown(c, t.Question, p.Text, 13.5, 6)
		if len(t.Options) > 0 {
			ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
				for i, opt := range t.Options {
					kit.SettingsButton(c, "opt-"+t.ID+"-"+strconv.Itoa(i), p, opt).Disabled(st.busy[key]).OnClick(func() { answer(opt) })
				}
			})
		}
		draft := st.answers[t.ID]
		if draft == nil {
			draft = new(string)
			st.answers[t.ID] = draft
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			in := kit.SettingsTextField(c, "answer-in-"+t.ID+"-"+v.args.BlockID, draft, tx.RoomYourAnswer(), tx.RoomYourAnswer(), 0).Grow(1).MinWidth(0)
			if in.Submitted() {
				answer(*draft)
			}
			kit.SettingsPrimaryButton(c, "answer-ok-"+t.ID+"-"+v.args.BlockID, p, tx.RoomAnswer()).
				Disabled(st.busy[key] || strings.TrimSpace(*draft) == "").OnClick(func() { answer(*draft) })
		})
	})
}

// waitItem is a line about one member with a button that opens its session.
func (v *view) waitItem(c *ui.Context, key string, m *agentproto.RoomMember, text, action, sessionID string) {
	p := v.p
	v.waitSurface(c, key, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			v.avatar(c, *m, 20, false)
			ui.Text(c, text).FontSize(12.5).TextColor(p.Text).Grow(1).Shrink(1).MinWidth(0)
			kit.SettingsButton(c, key+"-open-"+v.args.BlockID, p, action).OnClick(func() { v.ctrl.host.OpenSession(sessionID) })
		})
	})
}

// answerItem is a member that said something to the person and waits for
// the answer: Reply starts it in the composer.
func (v *view) answerItem(c *ui.Context, m agentproto.RoomMember) {
	p, st := v.p, v.st
	key := "answer-" + m.ID
	v.waitSurface(c, key, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			v.avatar(c, m, 20, false)
			ui.Text(c, v.tx.RoomMemberWaitsAnswerFmt(m.Name)).FontSize(12.5).TextColor(p.Text).Grow(1).Shrink(1).MinWidth(0)
			kit.SettingsButton(c, key+"-reply-"+v.args.BlockID, p, v.tx.RoomReply()).OnClick(func() {
				if strings.TrimSpace(st.composer.draft) == "" {
					st.composer.put = "@" + m.Name + " "
				}
				st.composer.input.Focus(c)
			})
		})
	})
}

// waitTaskItem is a task nobody can take, which the person gives to somebody.
func (v *view) waitTaskItem(c *ui.Context, t agentproto.RoomTask, text string) {
	p := v.p
	v.waitSurface(c, "waits-"+t.ID, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			kit.StatusBlockedIcon.View(c, 14, p.Warning).Shrink(0)
			ui.Text(c, text).FontSize(12.5).TextColor(p.Text).Grow(1).Shrink(1).MinWidth(0)
			v.giveButton(c, t)
		})
	})
}

// ---- The composer ----

// mentioned reads a leading @name as a message to that member, and returns
// the member and the message without the name.
func (v *view) mentioned(text string) (agentproto.RoomMember, string, bool) {
	t := strings.TrimLeft(text, " \t")
	if !strings.HasPrefix(t, "@") {
		return agentproto.RoomMember{}, text, false
	}
	rest := t[1:]
	var best agentproto.RoomMember
	found := false
	for _, m := range v.activeMembers() {
		if len(rest) >= len(m.Name) && strings.EqualFold(rest[:len(m.Name)], m.Name) {
			after := rest[len(m.Name):]
			if after == "" || after[0] == ' ' || after[0] == '\n' || after[0] == ',' || after[0] == ':' {
				if !found || len(m.Name) > len(best.Name) {
					best, found = m, true
				}
			}
		}
	}
	if !found {
		return agentproto.RoomMember{}, text, false
	}
	return best, strings.TrimLeft(rest[len(best.Name):], " ,:\n"), true
}

func (v *view) composer(c *ui.Context) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	if e.State == agentproto.RoomStateEnded {
		ui.Row(c.Key("room-ended-note")).FillWidth().Justify(ui.Center).Padding(6, 0).Children(func() {
			ui.Text(c, tx.RoomEndedNote()).FontSize(12).TextColor(p.Muted)
		})
		return
	}
	to, body, mention := v.mentioned(st.composer.draft)
	send := func() {
		to, body, mention := v.mentioned(st.composer.draft)
		text := strings.TrimSpace(body)
		if text == "" || st.composer.sending {
			return
		}
		target := ""
		if mention {
			target = to.ID
		}
		st.composer.sending = true
		v.ctrl.host.Rooms().Say(e.Key, target, text, func(err error) {
			st.composer.sending = false
			if err != nil {
				v.ctrl.fail(tx, err)
				return
			}
			st.composer.draft = ""
			st.feed.pinned = true
		})
	}
	if st.composer.sendNow {
		st.composer.sendNow = false
		send()
	}
	placeholder := tx.RoomComposerPlaceholder()
	if e.State == agentproto.RoomStateFinished {
		placeholder = tx.RoomComposerFinishedPlaceholder()
	}
	box := ui.Column(c.Key("room-composer-"+v.args.BlockID)).FillWidth().Radius(13).Padding(8, 8, 8, 12).Gap(6).
		Background(p.SurfaceRaised).Border(1, p.Border)
	box.Children(func() {
		v.mentionList(c)
		if mention {
			ui.Row(c.Key("room-composer-to")).Gap(6).AlignItems(ui.Center).Children(func() {
				v.avatar(c, to, 16, false)
				v.toChip(c, to.ID)
			})
		}
		// Keyed: the lines that come and go above must not take the caret
		// out of the message being typed.
		ui.Row(c.Key("room-composer-row")).FillWidth().Gap(8).AlignItems(ui.End).Children(func() {
			in := ui.TextAreaBase(c.Key("room-composer-in-"+v.args.BlockID), &st.composer.draft).Bind(&st.composer.input).Grow(1).MinWidth(0).MinHeight(22).MaxHeight(160).
				FontSize(14).LineHeight(1.45).TextColor(p.Text).PlaceholderColor(p.Tertiary).Placeholder(placeholder).Label(tx.RoomComposerLabel()).
				Padding(3, 0)
			if put := st.composer.put; put != "" {
				st.composer.put = ""
				in.ReplaceText(0, math.MaxInt, put)
				st.composer.input.Focus(c)
			}
			in.OnTextKey(func(k ui.TextKey) bool {
				if v.mentionKey(k) {
					return true
				}
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					st.composer.draft, st.composer.sendNow = k.Text(), true
					return true
				}
				return false
			})
			side := v.ctrl.host.TouchControlSize(c, 28)
			ready := strings.TrimSpace(body) != "" && !st.composer.sending
			btn := ui.ButtonBase(c.Key("room-send-"+v.args.BlockID)).Size(side, side).Radius(side / 2).Center().Shrink(0).Label(tx.RoomSend()).Disabled(!ready)
			bg, fg := p.Text.Alpha(.08), p.Tertiary
			if ready {
				bg, fg = p.Accent, p.AccentOnSolid
			}
			btn.Background(bg)
			kit.ApplyTouchPressScale(c, btn, .92, v.still(c))
			btn.Children(func() { kit.AgentSendIcon.View(c, 14, fg) })
			btn.OnClick(send)
		})
	})
}
