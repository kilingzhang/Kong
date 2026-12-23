package room

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// panelWidth is the width of the panel under the ring.
const panelWidth = float32(340)

const (
	// rowBleed is how far the background of a row in a panel reaches past its
	// words on either side, which stand in line with the section's title.
	rowBleed = float32(8)
	// taskText is where a task's words start, right of its mark.
	taskText = float32(24)
)

// tasksRing is how far the tasks got, as a small ring at the top of the chat.
// It opens the tasks and the members (docs/specs/hive.md 7.2).
func (v *view) tasksRing(c *ui.Context) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	done, total := e.DoneCount(), len(e.Tasks)
	label := tx.RoomTasksTitle()
	btn := ui.ButtonBase(c.Key("room-ring-"+v.args.BlockID)).Height(v.ctrl.host.TouchControlSize(c, 28)).Padding(0, 10, 0, 8).Radius(14).Gap(7).
		AlignItems(ui.Center).Shrink(0).Label(label).Expanded(st.shown.tasks)
	if total == 0 {
		btn.Label(tx.RoomMembers())
	}
	switch {
	case btn.Pressed():
		btn.Background(p.Pressed)
	case kit.TouchHover(c, btn) || st.shown.tasks:
		btn.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, btn)
	kit.ApplyTouchPressScale(c, btn, .96, v.still(c))
	btn.Children(func() {
		if total == 0 {
			// Nothing on the list yet: the button is for the members.
			kit.PersonIcon.DrawView(c, 14, p.Muted, 0, true)
			ui.Text(c, strconv.Itoa(len(v.activeMembers()))).FontSize(kit.FontBody).TextColor(p.Muted).SingleLine()
			return
		}
		btn.Tooltip(tx.RoomTasksProgressFmt(strconv.Itoa(done), strconv.Itoa(total)))
		ring(c, float32(done)/float32(total), p.Success, p.Text.Alpha(.14))
		ui.Text(c, strconv.Itoa(done)+"/"+strconv.Itoa(total)).FontSize(kit.FontBody).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
	})
	btn.OnClick(func() { st.shown.tasks = !st.shown.tasks })
	surf := kit.AgentSurfaces(v.ctrl.host.Material(), v.args.Theme, p)
	kit.AnchoredPopover(c, "room-tasks-"+v.args.BlockID, btn, &st.shown.tasks, panelWidth, surf, func() {
		_, winH := c.Size()
		// The scroll bar runs beside the names, not on them.
		ui.Scroll(c.Key("room-tasks-scroll-"+v.args.BlockID)).AlignSelf(ui.Stretch).Margin(0, -5, 0, 0).MaxHeight(max(200, winH*.7)).Children(func() {
			ui.Column(c).FillWidth().Padding(8, 15, 10, 10).Gap(18).Children(func() {
				v.tasksSection(c, "ring")
				v.membersSection(c, "ring")
			})
		})
	})
}

// ring is a round progress mark, filled from the top to frac of the way.
func ring(c *ui.Context, frac float32, tone, track ui.Color) {
	const width = float32(2.6)
	ui.Box(c).Size(17, 17).Shrink(0).AccessHidden(true).Draw(func(pt *ui.Painter, r ui.Rect) {
		x, y, radius := r.X+r.W/2, r.Y+r.H/2, r.W/2-width/2
		pt.StrokePath(new(ui.Path).Circle(x, y, radius), width, track)
		if frac <= 0 {
			return
		}
		if frac >= 1 {
			pt.StrokePath(new(ui.Path).Circle(x, y, radius), width, tone)
			return
		}
		const steps = 40
		arc := new(ui.Path).Cap(ui.RoundCap)
		for i := range steps + 1 {
			sin, cos := math.Sincos(float64(frac) * 2 * math.Pi * float64(i) / steps)
			at := [2]float32{x + radius*float32(sin), y - radius*float32(cos)}
			if i == 0 {
				arc.MoveTo(at[0], at[1])
			} else {
				arc.LineTo(at[0], at[1])
			}
		}
		pt.StrokePath(arc, width, tone)
	})
}

// tasksSection is the whole list, where the person adds a task or gives a free
// one to a member.
func (v *view) tasksSection(c *ui.Context, where string) {
	e, tx := v.e, v.tx
	if len(e.Tasks) == 0 && !e.Live() {
		return
	}
	title := tx.RoomTasksTitle()
	if n := len(e.Tasks); n > 0 {
		title += " · " + tx.RoomTasksProgressFmt(strconv.Itoa(e.DoneCount()), strconv.Itoa(n))
	}
	v.section(c, "tasks", title, func() {
		ui.Column(c.Key("room-task-list")).FillWidth().Gap(1).Margin(-3, 0, -5, 0).Children(func() {
			for _, t := range e.Tasks {
				v.taskRow(c, t, where)
			}
			if e.Live() {
				v.addTask(c, where)
			}
		})
	})
}

// taskRow is a task in a list; where names the list, so its menus stay apart
// from those of the other.
func (v *view) taskRow(c *ui.Context, t agentproto.RoomTask, where string) {
	p, tx, st := v.p, v.tx, v.st
	open := st.openTask == t.ID
	ui.Column(c.Key("task-" + t.ID)).FillWidth().Children(func() {
		ui.Row(c).AlignSelf(ui.Stretch).AlignItems(ui.Start).Margin(0, -rowBleed).Children(func() {
			btn := ui.ButtonBase(c.Key("task-open-"+t.ID)).Grow(1).Shrink(1).MinWidth(0).MinHeight(30).Padding(6, rowBleed).Radius(8).
				AlignItems(ui.Start).Justify(ui.Start).Label(taskTitle(tx, v.e, t)).Expanded(open)
			if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			kit.ApplyHoverColorTransition(c, btn)
			btn.Children(func() {
				v.taskIcon(c, t)
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
					title := ui.Text(c, taskTitle(tx, v.e, t)).FontSize(kit.FontBody).TextColor(p.Text).Shrink(1).MinWidth(0)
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
							sub += " · " + v.names.why(t.Reason)
						}
					case t.State == agentproto.RoomTaskOpen && v.taskNeeds(t) != "":
						sub = tx.RoomTaskNeedsFmt(v.taskNeeds(t))
					default:
						sub = taskStep(t)
					}
					if sub != "" {
						ui.Text(c, sub).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
				})
				if m, ok := v.e.Member(t.Holder); ok && t.Holder != "" && where != "work" {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Margin(0, 0, 0, 10).Children(func() {
						v.face(c, m, 16)
						ui.Text(c, m.Name).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
					})
				}
			})
			id := t.ID
			btn.OnClick(func() {
				if st.openTask == id {
					st.openTask = ""
				} else {
					st.openTask = id
				}
			})
			// Nobody can start a task that needs others done first.
			if t.Holder == "" && t.State == agentproto.RoomTaskOpen && v.e.Live() && v.taskNeeds(t) == "" {
				v.giveButton(c, t, where)
			}
		})
		if open {
			v.taskBody(c, t)
		}
	})
}

// taskNeeds names the tasks that have to be done before t can start.
func (v *view) taskNeeds(t agentproto.RoomTask) string {
	var names []string
	for _, id := range t.Needs {
		if n, ok := v.e.Task(id); ok && n.State != agentproto.RoomTaskDone {
			names = append(names, v.tx.RoomTaskQuoteFmt(taskTitle(v.tx, v.e, n)))
		}
	}
	return joinNames(v.tx, names)
}

// taskBody is everything a task says: what it asks for, its result, the
// checks and files, and the way to it in the conversation.
func (v *view) taskBody(c *ui.Context, t agentproto.RoomTask) {
	p, tx := v.p, v.tx
	ui.Column(c.Key("task-body-"+t.ID)).FillWidth().MinWidth(0).Gap(7).Padding(1, 0, 10, taskText).Children(func() {
		if d := strings.TrimSpace(t.Details); d != "" {
			v.markdown(c, d, v.tones.Secondary, kit.FontBody, 0)
		}
		if step := taskStep(t); step != "" && t.State != agentproto.RoomTaskDone {
			ui.Text(c, step).FontSize(kit.FontBody).TextColor(p.Muted)
		}
		if t.State == agentproto.RoomTaskAsking && t.Question != "" {
			v.markdown(c, t.Question, p.Text, kit.FontBody, 0)
		}
		if r := strings.TrimSpace(t.Result); r != "" {
			v.markdown(c, r, p.Text, kit.FontBody, 0)
		}
		for _, note := range t.Notes {
			v.markdown(c, v.names.why(note), v.tones.Secondary, kit.FontBody, 0)
		}
		v.checkChips(c, t.Checks)
		for i, f := range t.Changed {
			if i == 8 {
				ui.Text(c, tx.RoomMoreFilesFmt(len(t.Changed)-8)).FontSize(kit.FontLabel).TextColor(p.Muted)
				break
			}
			ui.Text(c.Key(f), f).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().TruncateMiddle()
		}
		switch {
		case len(t.Conflicts) > 0:
			ui.Text(c, tx.RoomMergeConflictFmt(strings.Join(t.Conflicts, ", "))).FontSize(kit.FontLabel).TextColor(p.Warning)
		case t.Merged && t.Commit != "":
			ui.Text(c, tx.RoomMergedFmt(shortCommit(t.Commit), len(t.Changed))).FontSize(kit.FontLabel).TextColor(v.tones.Secondary)
		}
		v.linkButton(c, "task-show-"+t.ID, tx.RoomViewInRoom(), func() { v.show(v.taskRecord(t)) })
	})
}

// taskRecord is where the conversation last tells of a task: its result, its
// question or its conflict, or else where it was added.
func (v *view) taskRecord(t agentproto.RoomTask) int64 {
	for i := len(v.e.Records) - 1; i >= 0; i-- {
		rec := v.e.Records[i]
		if ch := rec.Task; ch != nil && ch.Task == t.ID && (ch.Action == agentproto.RoomTaskFinish || ch.Action == agentproto.RoomTaskAsk) ||
			rec.Conflict != nil && rec.Conflict.Task == t.ID {
			return rec.Seq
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

// taskMark is the place of the mark before a task. Its glyph is smaller than
// the place, so the place starts a little before the words above it.
func taskMark(c *ui.Context) ui.Element {
	return ui.Box(c).Size(16, 16).Center().Shrink(0)
}

func (v *view) taskIcon(c *ui.Context, t agentproto.RoomTask) {
	p := v.p
	taskMark(c).Margin(0, taskText-14, 0, -2).Children(func() {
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
func (v *view) giveButton(c *ui.Context, t agentproto.RoomTask, where string) {
	p, tx := v.p, v.tx
	btn := ui.ButtonBase(c.Key("give-"+t.ID)).Height(22).Margin(3, rowBleed, 0, 4).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(0).Label(tx.RoomGiveTo())
	if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	} else {
		btn.Background(p.Text.Alpha(.05))
	}
	btn.Children(func() { ui.Text(c, tx.RoomGiveTo()).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine() })
	v.giveMenu(c, btn, t, where)
}

// giveMenu has btn offer the members a free task can go to.
func (v *view) giveMenu(c *ui.Context, btn ui.Element, t agentproto.RoomTask, where string) {
	tx, e, st := v.tx, v.e, v.st
	key := "give-" + t.ID
	btn.Disabled(st.busy[key])
	v.ctrl.host.AttachMenu(c, v.p, btn, "room-give-menu-"+where+"-"+v.args.BlockID+"-"+t.ID, tx.RoomGiveTaskFmt(v.names.quoted(t.ID)), func() []kit.ActionSheetItem {
		var items []kit.ActionSheetItem
		for _, m := range v.activeMembers() {
			items = append(items, kit.ActionSheetItem{Label: m.Name, Subtitle: v.activityOf(m).text, Run: func() {
				st.busy[key] = true
				v.ctrl.host.Rooms().Assign(e.Key, t.ID, m.ID, func(err error) {
					delete(st.busy, key)
					v.ctrl.fail(tx, err)
				})
			}})
		}
		return items
	})
}

// addTask is the line that puts a task of the person on the list.
func (v *view) addTask(c *ui.Context, where string) {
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
	ui.Row(c.Key("room-add-task")).FillWidth().Padding(2, 0).AlignItems(ui.Center).Children(func() {
		taskMark(c).Margin(0, taskText-14, 0, -2).Children(func() { kit.AddIcon.View(c, 12, p.Tertiary) })
		in := ui.TextInputBase(c.Key("room-add-task-in"), &st.taskDraft).Grow(1).MinWidth(0).Height(26).FontSize(kit.FontBody).
			TextColor(p.Text).PlaceholderColor(p.Tertiary).Placeholder(tx.RoomAddTaskPlaceholder()).Label(tx.RoomAddTask())
		if in.Submitted() {
			add()
		}
		if strings.TrimSpace(st.taskDraft) != "" {
			kit.SettingsButton(c, "room-add-task-ok-"+where+"-"+v.args.BlockID, p, tx.RoomAddTask()).Disabled(st.busy["add-task"]).OnClick(add)
		}
	})
}

// checkChips shows commands a member ran to check its work, passed or failed:
// each command once, as its latest run came out.
func (v *view) checkChips(c *ui.Context, checks []agentproto.RoomCheck) {
	checks = agentproto.LatestChecks(checks)
	if len(checks) == 0 {
		return
	}
	p := v.p
	ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
		for i, ch := range checks {
			tone, icon := p.Success, kit.StatusDoneIcon
			if !ch.Passed {
				tone, icon = p.Danger, kit.StatusErrorIcon
			}
			chip := ui.Row(c.Key(i)).Height(22).Padding(0, 8, 0, 6).Radius(6).Gap(5).AlignItems(ui.Center).MinWidth(0).MaxWidthPercent(100).
				Background(tone.Alpha(.10))
			if out := strings.TrimSpace(ch.Output); out != "" {
				chip.Tooltip(agentproto.TruncateRunes(out, 600))
			}
			chip.Children(func() {
				icon.View(c, 12, tone).Shrink(0)
				ui.Text(c, ch.Command).FontSize(kit.FontLabel).TextColor(tone).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
		}
	})
}

func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}
