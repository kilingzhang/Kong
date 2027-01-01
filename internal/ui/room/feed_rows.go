package room

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
)

const (
	// groupGap is how long one member's messages in a row stay one group.
	groupGap = 5 * time.Minute
	// messageLines is how much of a message shows before the rest folds, and
	// lastWordLines how much of a conclusion.
	messageLines  = 12
	lastWordLines = 18
)

// follows reports whether b goes on from a: the same speaker, soon after.
func follows(a, b feedRow) bool {
	return a.bubble() && b.bubble() && a.author == b.author && !kit.ChatTimeShows(a.atMs, b.atMs) &&
		time.Duration(b.atMs-a.atMs)*time.Millisecond < groupGap
}

// row draws row i of the conversation, with the time above it after a pause.
func (v *view) row(c *ui.Context, rows []feedRow, i int) {
	r := rows[i]
	after := i > 0 && follows(rows[i-1], r)
	before := i+1 < len(rows) && follows(r, rows[i+1])
	top := float32(12)
	switch {
	case i == 0 || kit.ChatTimeShows(rows[i-1].atMs, r.atMs):
		top = 0
		ui.Box(c.Key("time-" + strconv.FormatInt(r.seq, 10))).FillWidth().Unselectable().Children(func() {
			kit.RenderChatTime(c, v.tx, r.atMs, v.now, v.tones.Tertiary)
		})
	case after:
		top = kit.BotBubbleGap
	case !r.bubble() && !rows[i-1].bubble():
		top = 3
	}
	box := ui.Box(c.Key(r.seq)).FillWidth().MinWidth(0).Margin(top, 0, 0, 0)
	kit.FadeIn(c, box, !v.fresh(r.seq) || r.seq == v.st.composer.landed || v.still(c))
	lit := v.lit(c, r)
	box.Children(func() {
		switch r.kind {
		case rowPerson:
			v.personSays(c, r, after, before, lit)
		case rowSystem, rowWarn:
			v.eventLine(c, r, lit)
		default:
			v.says(c, says{
				key: strconv.FormatInt(r.seq, 10), who: r.author, after: after, before: before, lit: lit,
				wide: isWide(r.text), row: &rows[i],
			}, func() { v.rowBody(c, r) })
		}
	})
}

// rowBody is what stands in the bubble of a member's row.
func (v *view) rowBody(c *ui.Context, r feedRow) {
	switch r.kind {
	case rowTaskDone:
		v.taskDone(c, r)
	case rowQuestion:
		v.askedBody(c, r)
	case rowFinished:
		v.foldText(c, r, lastWordLines)
		if r.last {
			v.outcome(c)
		}
	default:
		v.foldText(c, r, messageLines)
		v.fileChips(c, r.files)
	}
}

// clock is a time of day, the same in every language.
func clock(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Format("15:04")
}

// ---- Bubbles ----

// says is how one thing a member says is drawn.
type says struct {
	key string
	who string
	// after and before say that the same member has a bubble right above, or
	// right under, this one.
	after, before bool
	wide          bool
	// lit marks the bubble the person was taken to.
	lit  bool
	mood pixelart.BotMood
	// acts lets the character move: it is at the end of the chat, at work.
	acts bool
	// row is the row of the conversation it draws, nil for what goes on now.
	row *feedRow
}

// says draws a member's bubble beside its character, and its name over the
// first of several.
func (v *view) says(c *ui.Context, s says, body func()) {
	m, known := v.e.Member(s.who)
	picture := func() {
		if !known {
			v.kongFace(c, kit.SpeakerSide)
			return
		}
		v.memberButton(c, "pic-"+s.key, m, func() { v.actingFace(c, m, kit.SpeakerSide, s.mood, !s.acts || v.still(c)) }).
			Radius(kit.BotPictureRadius(kit.SpeakerSide)).TabStop(false)
	}
	if s.after {
		picture = nil
	}
	kit.RenderSpeaker(c, false, picture, func() {
		if !s.after {
			v.speakerName(c, s.key, m, known)
		}
		row := ui.Row(c.Key("bubble-row-" + s.key)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center)
		row.Children(func() {
			bubble := kit.RenderChatBubble(c, "bubble-"+s.key, kit.ChatBubble{After: s.after, Before: s.before, Glass: v.glass()}).Shrink(1).Gap(6)
			if s.wide {
				bubble.MaxWidth(kit.BotChatColumn)
			}
			ink := v.p.Muted
			if known {
				ink = kit.HiveInk(lookOf(v.e, m.ID), v.args.Theme.Dark)
			}
			v.light(c, bubble, false, s.lit, ink)
			bubble.Children(body)
			if s.row != nil {
				v.aside(c, row, bubble, *s.row)
			}
		})
	})
}

// glass reports that the window's material shows behind the chat.
func (v *view) glass() bool { return v.ctrl.host.Material() == 0 && !v.args.Phone }

// speakerName is a member's name in its color, with its computer when the
// members are on several.
func (v *view) speakerName(c *ui.Context, key string, m agentproto.RoomMember, known bool) {
	ui.Row(c.Key("name-row-"+key)).Unselectable().MinWidth(0).Gap(6).AlignItems(ui.Baseline).Margin(0, 0, 2, kit.BubblePad).Children(func() {
		if !known {
			ui.Text(c, "Kong").FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(v.p.Muted).SingleLine()
			return
		}
		ink := kit.HiveInk(lookOf(v.e, m.ID), v.args.Theme.Dark)
		v.memberButton(c, "name-"+key, m, func() {
			// Lets a finger through to the button, which the name fills.
			ui.Text(c, m.Name).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(ink).SingleLine().PassThrough()
		})
		if m.ComputerName != "" && v.multiComputer() {
			ui.Text(c, m.ComputerName).FontSize(kit.FontLabel).TextColor(v.p.Tertiary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		}
	})
}

// personSays draws the person's own message, on the right.
func (v *view) personSays(c *ui.Context, r feedRow, after, before, lit bool) {
	v.personBubble(c, strconv.FormatInt(r.seq, 10), r, after, before, lit)
}

// personBubble is something the person said, with their picture beside the first
// of several. Until the conversation has it, it is nothing to copy or reply to.
func (v *view) personBubble(c *ui.Context, key string, r feedRow, after, before, lit bool) {
	picture := func() { kit.RenderUserPicture(c, v.ctrl.host.UserPicture(), kit.SpeakerSide) }
	if after {
		picture = nil
	}
	kit.RenderSpeaker(c, true, picture, func() { v.personWords(c, key, r, after, before, lit) })
}

func (v *view) personWords(c *ui.Context, key string, r feedRow, after, before, lit bool) {
	row := ui.Row(c.Key("bubble-row-" + key)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End)
	row.Children(func() {
		bubble := func() ui.Element {
			el := kit.RenderChatBubble(c, "bubble-"+key, kit.ChatBubble{Mine: true, After: after, Before: before}).Shrink(1)
			v.light(c, el, true, lit, ui.Hex("#ffffff"))
			return el.Children(func() {
				kit.InUserBubble(c, v.ctrl.host.DarkPalette(), func(t *ui.Theme, p kit.Palette) {
					in := *v
					in.p, in.tones, in.args.Theme, in.args.Palette = p, v.ctrl.host.AgentTones(t, p), t, p
					ui.Column(c).MinWidth(0).Gap(6).Children(func() {
						in.foldText(c, r, messageLines)
						in.fileChips(c, r.files)
					})
				})
			})
		}
		switch {
		case r.seq == 0:
			bubble().MaxWidthPercent(88)
		case v.touch(c):
			v.aside(c, row, bubble().MaxWidthPercent(88), r)
		default:
			v.aside(c, row, ui.Element{}, r)
			bubble()
		}
	})
}

// light tints the bubble the person was taken to with ink, for a moment.
func (v *view) light(c *ui.Context, bubble ui.Element, mine, lit bool, ink ui.Color) {
	kit.ApplyHoverColorTransition(c, bubble)
	switch bg, _ := kit.BubbleColors(v.args.Theme.Dark, mine); {
	case lit && mine:
		bubble.Background(bg.Mix(ink, .24))
	case lit:
		// Over the page and not over the bubble's own blue, which would dull it.
		bubble.Background(v.p.SurfaceRaised.Mix(ink, .22))
	}
}

func (v *view) touch(c *ui.Context) bool { return v.args.Phone || kit.UsesTouchControls(c) }

// aside puts a message's time and Reply next to its bubble while the pointer
// is over it; on a touch screen a long press on the bubble finds them.
func (v *view) aside(c *ui.Context, row, bubble ui.Element, r feedRow) {
	tx, p := v.tx, v.p
	key := strconv.FormatInt(r.seq, 10)
	m, known := v.e.Member(r.author)
	replies := known && !m.Left && v.e.State != agentproto.RoomStateEnded
	if v.touch(c) {
		text := r.text
		v.ctrl.host.AttachContextMenu(c, p, bubble, "room-bubble-menu-"+v.args.BlockID+"-"+key, clock(r.atMs), func() []kit.ActionSheetItem {
			icon := kit.CopyIcon
			items := []kit.ActionSheetItem{{Label: tx.AgentCopyMessage(), Icon: &icon, Run: func() { c.Services().WriteClipboard(text) }}}
			if replies {
				items = append(items, kit.ActionSheetItem{Label: tx.RoomReply(), Run: func() { v.talkTo(m) }})
			}
			return items
		})
		return
	}
	box := ui.Row(c.Key("beside-" + key)).Unselectable().Shrink(0).Gap(2).AlignItems(ui.Center)
	focused := false
	box.Children(func() {
		when := func() {
			ui.Text(c, clock(r.atMs)).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(v.tones.Tertiary).SingleLine().Margin(0, 3)
		}
		if replies {
			reply := ui.ButtonBase(c.Key("reply")).Padding(3, 8).Radius(8).Shrink(0).Label(tx.RoomReply())
			focused = reply.Focused()
			if kit.TouchHover(c, reply) || focused {
				reply.Background(p.Hover)
			}
			kit.ApplyHoverColorTransition(c, reply)
			reply.Children(func() {
				ui.Text(c, tx.RoomReply()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
			})
			reply.OnClick(func() { v.talkTo(m) })
		}
		when()
	})
	if !row.Hovered() && !focused {
		box.Opacity(0)
	}
}

// ---- What stands in a bubble ----

// taskDone is a member finishing a task: which, what came of it, and how its
// checks went. Everything else about the task is in the task list.
func (v *view) taskDone(c *ui.Context, r feedRow) {
	p, tx := v.p, v.tx
	task, _ := v.e.Task(r.task)
	ui.Row(c).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
		kit.RenderRingMark(c, pixelart.RingDone, 14, p.Success)
		ui.Text(c, tx.RoomFinishedTaskFmt(v.names.quoted(r.task))).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(v.tones.Secondary).Shrink(1).MinWidth(0)
	})
	if r.text != "" {
		v.foldText(c, r, messageLines)
	}
	if len(task.Checks) > 0 || len(task.Changed) > 0 {
		ui.Box(c).MinWidth(0).Margin(2, 0, 0, 0).Children(func() { v.checkedLine(c, task.Checks, len(task.Changed)) })
	}
}

// checkedLine says in a few words whether the checks passed and how many
// files changed.
func (v *view) checkedLine(c *ui.Context, checks []agentproto.RoomCheck, files int) {
	p, tx := v.p, v.tx
	checks = agentproto.LatestChecks(checks)
	if len(checks) == 0 && files == 0 {
		return
	}
	failed := 0
	var ran []string
	for _, ch := range checks {
		if !ch.Passed {
			failed++
		}
		ran = append(ran, ch.Command)
	}
	line := ui.Row(c.Key("checked")).Unselectable().MinWidth(0).Gap(5).AlignItems(ui.Center).Wrap()
	if len(ran) > 0 {
		line.Tooltip(strings.Join(ran, "\n"))
	}
	line.Children(func() {
		switch {
		case failed > 0:
			ui.Text(c, tx.RoomSummaryFailedChecksFmt(failed)).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Danger).SingleLine()
		case len(checks) > 0:
			ui.Text(c, tx.RoomChecksPassed()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Success).SingleLine()
		}
		if files > 0 {
			text := tx.RoomFilesChangedFmt(files)
			if len(checks) > 0 {
				text = "· " + text
			}
			ui.Text(c, text).FontSize(kit.FontLabel).TextColor(v.tones.Secondary).SingleLine()
		}
	})
}

// outcome closes the hive's last word: how the checks went, and the ways to
// see the changes and merge them.
func (v *view) outcome(c *ui.Context) {
	checks, files := v.e.Checks, len(v.changedFiles())
	if len(checks) == 0 && files == 0 {
		return
	}
	ui.Box(c).FillWidth().Height(1).Margin(4, 0, 3, 0).Background(v.p.Text.Alpha(.1))
	ui.Row(c.Key("outcome")).FillWidth().MinWidth(0).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
		v.checkedLine(c, checks, files)
		v.changeActions(c, "feed")
	})
	v.changeNote(c)
}

// askedBody is a member asking the person, with the answers it offers while
// the question is open.
func (v *view) askedBody(c *ui.Context, r feedRow) {
	v.foldText(c, r, messageLines)
	task, open := v.openQuestion(r)
	if !open || len(task.Options) == 0 {
		return
	}
	ui.Row(c.Key("options")).FillWidth().MinWidth(0).Gap(7).Wrap().Margin(3, 0, 2, 0).Children(func() {
		for i, option := range task.Options {
			pill := kit.ChatPill(c, "option-"+strconv.Itoa(i), option).Disabled(v.st.composer.sending)
			kit.BindTouchClick(c, pill, func() {
				m, _ := v.e.Member(task.Holder)
				v.say(option, hearers{to: m.ID, task: task.ID, who: []agentproto.RoomMember{m}, answers: true})
			})
		}
	})
}

// openQuestion is the task a question row asks about, while it waits for the
// answer to that very question.
func (v *view) openQuestion(r feedRow) (agentproto.RoomTask, bool) {
	task, ok := v.e.Task(r.task)
	return task, ok && v.e.Live() && asks(task) && strings.TrimSpace(task.Question) == strings.TrimSpace(r.text)
}

// asks reports whether a task waits for the person's answer.
func asks(t agentproto.RoomTask) bool {
	return t.State == agentproto.RoomTaskAsking && strings.TrimSpace(t.Question) != ""
}

// eventLine is a quiet line in the middle: joins, tasks added and started,
// pauses. One that needs a look stands in the color of a warning.
func (v *view) eventLine(c *ui.Context, r feedRow, lit bool) {
	tone := v.tones.Tertiary
	switch {
	case lit:
		tone = v.p.Accent
	case r.kind == rowWarn:
		tone = v.p.Warning
	}
	v.middle(c, func() {
		line := ui.Text(c, r.text).FontSize(v.lineSize()).LineHeight(1.45).TextColor(tone).TextAlign(ui.Center).MinWidth(0).MaxWidthPercent(92)
		line.Unselectable().Tooltip(clock(r.atMs))
	})
}

// lineSize is the size of the lines in the middle.
func (v *view) lineSize() float32 {
	if v.args.Phone {
		return 13
	}
	return 12
}

// middle centers body in the chat.
func (v *view) middle(c *ui.Context, body func()) {
	ui.Column(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(6).Children(body)
}

// ---- Long messages ----

// foldText shows the start of a long message, with a way to read all of it.
// Agents put their point first (docs/specs/hive.md 4.3), so the start says
// what the message is about.
func (v *view) foldText(c *ui.Context, r feedRow, lines int) {
	st, tx := v.st, v.tx
	head, hidden := preview(r.show, lines, float64(v.textWidth(isWide(r.text))/14))
	open := st.feed.expanded[r.seq]
	if hidden == 0 || open {
		head = r.show
	}
	v.markdown(c, head, v.p.Text, kit.FontReading, 0)
	if hidden == 0 {
		return
	}
	label := tx.RoomShowAllFmt(hidden)
	if open {
		label = tx.RoomShowLess()
	}
	v.linkButton(c, "more-"+strconv.FormatInt(r.seq, 10), label, func() {
		if !open {
			// Held at its end, the conversation would push the start of what
			// opens out of sight.
			st.feed.list.HoldPlace()
		}
		st.feed.expanded[r.seq] = !open
	})
}

// textWidth is the width of the text in a bubble, or in a wide one.
func (v *view) textWidth(wide bool) float32 {
	w := v.args.PaneW - 2*v.side()
	if v.st.shown.details && v.beside {
		w -= detailsWidth
	}
	w = min(w, kit.BotChatColumn) - kit.SpeakerSide - kit.SpeakerGap
	if !wide {
		w = min(w, kit.BotBubbleWidth)
	}
	return w - 2*kit.BubblePad
}

// linkButton is a small accent text button.
func (v *view) linkButton(c *ui.Context, key, label string, run func()) {
	p := v.p
	btn := ui.ButtonBase(c.Key(key)).AlignSelf(ui.Start).Padding(2, 0).Label(label)
	tone := p.Accent
	if kit.TouchHover(c, btn) {
		tone = p.Accent.Alpha(.8)
	}
	btn.Children(func() { ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tone) })
	btn.OnClick(run)
}

// multiComputer reports whether the members are on more than one computer,
// so that naming each one's computer says something.
func (v *view) multiComputer() bool {
	ms := v.e.Members
	return slices.ContainsFunc(ms, func(m agentproto.RoomMember) bool {
		// The project's own computer has no name here, and is one too.
		return kit.FirstNonEmptyString(m.Computer, m.ComputerName) != kit.FirstNonEmptyString(ms[0].Computer, ms[0].ComputerName)
	})
}
