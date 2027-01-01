package room

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (v *view) tasksRing() {
	p, tx, st, c := v.p, v.tx, v.st, ui.Current()
	done := live.Of(func() int { return v.e().DoneCount() })
	total := live.Of(func() int { return len(v.e().Tasks) })
	none := live.Of(func() bool { return total() == 0 })
	shown := live.Of(func() bool { return st.shown.tasks })
	btn := ui.ButtonBase().Key("room-ring-"+v.args.BlockID).Style(style.Height(kit.WorkspaceControlSize(28)), style.Padding(0, 10, 0, 8), style.Radius(14), style.Gap(7), style.Align(style.Center), style.NoShrink(true),
		style.When(shown, style.Background(p.Hover)), kit.Hovered(style.Background(p.Hover)), style.Pressed(style.Background(p.Pressed))).
		Label(live.Of(func() string {
			if none() {
				return tx.RoomMembers()
			}
			return tx.RoomTasksTitle()
		})).Expanded(shown)
	btn.Tooltip(live.Of(func() string {
		if none() {
			return ""
		}
		return progress(tx, v.e())
	}))
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyTouchPressScale(btn, .96, v.still())
	btn.Children(func() {
		live.Show(none, func() {
			// Nothing on the list yet: the button is for the members.
			kit.PersonIcon.DrawView(14, p.Muted, 0, true)
			ui.Text(live.Of(func() string { return strconv.Itoa(len(v.activeMembers())) })).Style(style.FontSize(kit.FontBody), style.TextColor(p.Muted), style.SingleLine(true))
		}, func() {
			live.From(func() [2]int { return [2]int{done(), total()} }, func(got [2]int) { kit.RenderRingPart(got[0], got[1], 16, p.Success).AccessHidden(true) })
			ui.Text(live.Of(func() string { return strconv.Itoa(done()) + "/" + strconv.Itoa(total()) })).Style(style.FontSize(kit.FontBody), style.FontFeatures("tnum"), style.TextColor(p.Muted), style.SingleLine(true))
		})
	})
	btn.OnClick(func() { st.shown.tasks = !st.shown.tasks })
	surf := kit.AgentSurfaces(v.ctrl.host.Material(), v.args.Theme, p)
	kit.AnchoredCard{Key: "room-tasks-" + v.args.BlockID, Open: live.Field(func() *bool { return &st.shown.tasks }), Width: panelWidth, Surface: surf}.Show(btn, func() {
		// The scroll bar runs beside the names, not on them.
		ui.ScrollView().Key("room-tasks-scroll-"+v.args.BlockID).Style(style.AlignSelf(style.Stretch), style.Margin(0, -5, 0, 0), style.MaxHeight(func() float32 { return max(200, c.Size().Get().Height*.7) })).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(8, 15, 10, 10), style.Gap(18)).Children(func() {
				v.tasksSection("ring")
				v.membersSection("ring")
			})
		})
	})
}

// tasksSection is the whole list, where the person adds a task or gives a free
// one to a member.
func (v *view) tasksSection(where string) {
	e, tx := v.e, v.tx
	live.Show(func() bool { return len(e().Tasks) != 0 || e().Live() }, func() {
		v.section("tasks", func() string {
			if len(e().Tasks) == 0 {
				return tx.RoomTasksTitle()
			}
			return kit.JoinWords(tx.RoomTasksTitle(), progress(tx, e()))
		}, func() {
			ui.Column().Key("room-task-list").Style(style.Width(style.Fill), style.Gap(1), style.Margin(-3, 0, -5, 0)).Children(func() {
				v.taskRows(func() []agentproto.RoomTask { return e().Tasks }, where)
				live.Show(func() bool { return e().Live() }, func() { v.addTask(where) })
			})
		})
	})
}

// taskRows are tasks in a list; where names the list, so its menus stay apart
// from those of the other.
func (v *view) taskRows(tasks func() []agentproto.RoomTask, where string) {
	live.Each(tasks, func(t agentproto.RoomTask) string { return t.ID }, func(id string, now func() agentproto.RoomTask) {
		open := live.Of(func() bool { return v.st.openTask == id })
		ui.Column().Key("task-" + id).Style(style.Width(style.Fill)).Children(func() {
			ui.Row().Style(style.AlignSelf(style.Stretch), style.Align(style.Start), style.Margin(0, -rowBleed)).Children(func() {
				v.taskRow(id, now, open, where)
				// Nobody can start a task that needs others done first.
				live.Show(func() bool {
					t := now()
					return t.Holder == "" && t.State == agentproto.RoomTaskOpen && v.e().Live() && v.taskNeeds(t) == ""
				}, func() { v.giveButton(id, where) })
			})
			live.Show(open, func() { live.From(now, v.taskBody) })
		})
	})
}

// taskLine is what a task says in its row.
type taskLine struct {
	title, sub, state string
	// holder is who has it, where that is worth a word.
	holder agentproto.RoomMember
}

func (v *view) taskLine(t agentproto.RoomTask, open bool, where string) taskLine {
	tx := v.tx
	l := taskLine{title: taskTitle(tx, v.e(), t), state: t.State}
	if where != "work" && t.Holder != "" {
		l.holder, _ = v.e().Member(t.Holder)
	}
	switch {
	case open:
	case t.State == agentproto.RoomTaskDone && t.Result != "":
		l.sub = firstLine(t.Result)
	case t.State == agentproto.RoomTaskAsking:
		l.sub = tx.RoomTaskAsking()
	case t.Waiting:
		l.sub = tx.RoomTaskWaiting()
		if t.Reason != "" {
			l.sub = kit.JoinWords(l.sub, v.names.why(t.Reason))
		}
	case t.State == agentproto.RoomTaskOpen && v.taskNeeds(t) != "":
		l.sub = tx.RoomTaskNeedsFmt(v.taskNeeds(t))
	default:
		l.sub = taskStep(t)
	}
	return l
}

// taskRow is a task in one or two lines. It opens to everything about it.
func (v *view) taskRow(id string, now func() agentproto.RoomTask, open func() bool, where string) {
	p, st := v.p, v.st
	btn := ui.ButtonBase().Key("task-open-"+id).Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.MinHeight(30), style.Padding(6, rowBleed), style.Radius(8), style.Align(style.Start), style.Justify(style.Start), style.Hover(style.Background(p.Hover))).
		Label(live.Of(func() string { return taskTitle(v.tx, v.e(), now()) })).Expanded(open)
	kit.ApplyHoverColorTransition(btn)
	btn.Children(func() {
		live.From(func() taskLine { return v.taskLine(now(), open(), where) }, func(l taskLine) {
			v.taskIcon(l.state)
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				tone := p.Text
				if l.state == agentproto.RoomTaskDone {
					tone = v.tones.Secondary
				}
				ui.Text(l.title).Style(style.FontSize(kit.FontBody), style.TextColor(tone), style.Shrink(1), style.MinWidth(0))
				if l.sub != "" {
					ui.Text(l.sub).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
				}
			})
			if l.holder.ID != "" {
				ui.Row().Style(style.Gap(5), style.Align(style.Center), style.NoShrink(true), style.Margin(0, 0, 0, 10)).Children(func() {
					v.face(l.holder, 16)
					ui.Text(l.holder.Name).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
				})
			}
		})
	})
	btn.OnClick(func() {
		if st.openTask == id {
			st.openTask = ""
			return
		}
		st.openTask = id
	})
}

// taskNeeds names the tasks that have to be done before t can start.
func (v *view) taskNeeds(t agentproto.RoomTask) string {
	var names []string
	for _, id := range t.Needs {
		if n, ok := v.e().Task(id); ok && n.State != agentproto.RoomTaskDone {
			names = append(names, v.tx.RoomTaskQuoteFmt(taskTitle(v.tx, v.e(), n)))
		}
	}
	return joinNames(v.tx, names)
}

// taskBody is everything a task says: what it asks for, its result, the
// checks and files, and the way to it in the conversation.
func (v *view) taskBody(t agentproto.RoomTask) {
	p, tx := v.p, v.tx
	ui.Column().Key("task-body-"+t.ID).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(7), style.Padding(1, 0, 10, taskText)).Children(func() {
		if d := strings.TrimSpace(t.Details); d != "" {
			v.markdown(live.Just(d), v.tones.Secondary, kit.FontBody, 0)
		}
		if step := taskStep(t); step != "" && t.State != agentproto.RoomTaskDone {
			ui.Text(step).Style(style.FontSize(kit.FontBody), style.TextColor(p.Muted))
		}
		if t.State == agentproto.RoomTaskAsking && t.Question != "" {
			v.markdown(live.Just(t.Question), p.Text, kit.FontBody, 0)
		}
		if r := strings.TrimSpace(t.Result); r != "" {
			v.markdown(live.Just(r), p.Text, kit.FontBody, 0)
		}
		for _, note := range t.Notes {
			v.markdown(func() string { return v.names.why(note) }, v.tones.Secondary, kit.FontBody, 0)
		}
		v.checkChips(t.Checks)
		for i, f := range t.Changed {
			if i == 8 {
				ui.Text(tx.RoomMoreFilesFmt(len(t.Changed)-8)).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
				break
			}
			ui.Text(f).Key(f).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true)).TruncateMiddle()
		}
		switch {
		case len(t.Conflicts) > 0:
			ui.Text(tx.RoomMergeConflictFmt(strings.Join(t.Conflicts, ", "))).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Warning))
		case t.Merged && t.Commit != "":
			ui.Text(tx.RoomMergedFmt(shortCommit(t.Commit), len(t.Changed))).Style(style.FontSize(kit.FontLabel), style.TextColor(v.tones.Secondary))
		}
		v.linkButton("task-show-"+t.ID, live.Just(tx.RoomViewInRoom()), func() { v.show(v.taskRecord(t)) })
	})
}

// taskRecord is where the conversation last tells of a task: its result, its
// question or its conflict, or else where it was added.
func (v *view) taskRecord(t agentproto.RoomTask) int64 {
	for i := len(v.e().Records) - 1; i >= 0; i-- {
		rec := v.e().Records[i]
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
func taskMark() ui.Element {
	return ui.Box().Style(style.Width(16), style.Height(16), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true))
}

func (v *view) taskIcon(state string) {
	p, dark := v.p, kit.IsDark()
	taskMark().Style(style.Margin(0, taskText-14, 0, -2)).Children(func() {
		switch state {
		case agentproto.RoomTaskDone:
			kit.RenderRingMark(pixelart.RingDone, 14, p.Success)
		case agentproto.RoomTaskDoing:
			kit.RenderPixelOrbitSpinner(12, dark, kit.SidebarStatusSpritePalette(kit.SidebarSessionStatusColors(dark).Running), v.still())
		case agentproto.RoomTaskAsking:
			kit.RenderPixelPendingBeacon(14, kit.WaitingColor(dark))
		default:
			kit.RenderRingMark(pixelart.RingNew, 14, p.Text.Alpha(.55))
		}
	})
}

// giveButton gives a free task to one of the members.
func (v *view) giveButton(id, where string) {
	p, tx := v.p, v.tx
	btn := ui.ButtonBase().Key("give-"+id).Style(style.Height(22), style.Margin(3, rowBleed, 0, 4), style.Padding(0, 8), style.Radius(6), style.Gap(4), style.Align(style.Center), style.NoShrink(true), style.Background(p.Text.Alpha(.05)), style.Hover(style.Background(p.Hover))).Label(tx.RoomGiveTo())
	btn.Children(func() {
		ui.Text(tx.RoomGiveTo()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Text), style.SingleLine(true))
	})
	v.giveMenu(btn, id, where)
}

// giveMenu has btn offer the members the free task id can go to.
func (v *view) giveMenu(btn ui.Element, id, where string) {
	tx, st, key := v.tx, v.st, "give-"+id
	btn.Disabled(live.Of(func() bool { return st.busy[key] }))
	v.ctrl.host.AttachMenu(v.p, btn, "room-give-menu-"+where+"-"+v.args.BlockID+"-"+id, tx.RoomGiveTaskFmt(v.names.quoted(id)), func() []kit.ActionSheetItem {
		var items []kit.ActionSheetItem
		for _, m := range v.activeMembers() {
			items = append(items, kit.ActionSheetItem{Label: m.Name, Subtitle: v.activityOf(m).text, Run: func() {
				st.busy[key] = true
				v.ctrl.host.Rooms().Assign(v.e().Key, id, m.ID, func(err error) {
					delete(st.busy, key)
					v.ctrl.fail(tx, err)
				})
			}})
		}
		return items
	})
}

// addTask is the line that puts a task of the person on the list.
func (v *view) addTask(where string) {
	p, tx, st := v.p, v.tx, v.st
	add := func() {
		title := strings.TrimSpace(st.taskDraft)
		if title == "" || st.busy["add-task"] {
			return
		}
		st.busy["add-task"] = true
		v.ctrl.host.Rooms().AddTask(v.e().Key, title, "", func(err error) {
			delete(st.busy, "add-task")
			if err != nil {
				v.ctrl.fail(tx, err)
				return
			}
			st.taskDraft = ""
		})
	}
	ui.Row().Key("room-add-task").Style(style.Width(style.Fill), style.Padding(2, 0), style.Align(style.Center)).Children(func() {
		taskMark().Style(style.Margin(0, taskText-14, 0, -2)).Children(func() { kit.AddIcon.View(12, p.Tertiary) })
		ui.TextInputBase(live.Field(func() *string { return &st.taskDraft })).Placeholder(tx.RoomAddTaskPlaceholder()).OnSubmit(add).
			Key("room-add-task-in").Style(style.Grow(1), style.MinWidth(0), style.Height(26), style.FontSize(kit.FontBody), style.TextColor(p.Text), style.PlaceholderColor(p.Tertiary)).Label(tx.RoomAddTask())
		live.Show(func() bool { return strings.TrimSpace(st.taskDraft) != "" }, func() {
			kit.SettingsButton("room-add-task-ok-"+where+"-"+v.args.BlockID, p, tx.RoomAddTask()).Disabled(live.Of(func() bool { return st.busy["add-task"] })).OnClick(add)
		})
	})
}

// checkChips shows commands a member ran to check its work, passed or failed:
// each command once, as its latest run came out.
func (v *view) checkChips(checks []agentproto.RoomCheck) {
	checks = agentproto.LatestChecks(checks)
	if len(checks) == 0 {
		return
	}
	p := v.p
	ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true)).Children(func() {
		for i, ch := range checks {
			tone, mark := p.Success, pixelart.RingDone
			if !ch.Passed {
				tone, mark = p.Danger, pixelart.RingDropped
			}
			chip := ui.Row().Key(i).Style(style.Height(22), style.Padding(0, 8, 0, 6), style.Radius(6), style.Gap(5), style.Align(style.Center), style.MinWidth(0), style.MaxWidth(style.Percent(100)), style.Background(tone.Alpha(.10)))
			if out := strings.TrimSpace(ch.Output); out != "" {
				chip.Tooltip(agentproto.TruncateRunes(out, 600))
			}
			chip.Children(func() {
				kit.RenderRingMark(mark, 14, tone)
				ui.Text(ch.Command).Style(style.FontSize(kit.FontLabel), style.TextColor(tone), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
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
