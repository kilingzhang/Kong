package room

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// row draws a row of the conversation, with the time above it after a pause.
// fresh says that it came in just now.
func (v *view) row(l line, fresh bool) {
	r := l.row
	if l.timed {
		ui.Box().Style(style.Width(style.Fill)).Unselectable().Children(func() { v.when(r.atMs) })
	}
	box := ui.Box().Key(r.seq).Style(style.Width(style.Fill), style.MinWidth(0), style.Margin(l.top, 0, 0, 0))
	// The person's own words stood here already, before they had a record.
	kit.FadeIn(box, !fresh || r.seq == v.st.composer.landed || v.still())
	key, lit := strconv.FormatInt(r.seq, 10), live.Of(func() bool { return v.st.feed.reveal == r.seq })
	box.Children(func() {
		switch r.kind {
		case rowPerson:
			v.personSays(key, l, lit)
		case rowSystem, rowWarn:
			v.eventLine(r, lit)
		default:
			v.says(says{key: key, who: r.author, after: l.after, more: v.saysMore(r.seq), wide: isWide(r.text), lit: lit, row: &r}, func() { v.rowBody(r) })
		}
	})
}

// when tells the time in the middle of the chat.
func (v *view) when(ms int64) {
	live.From(func() string { return kit.ChatTime(v.tx, time.UnixMilli(ms), v.now()) }, func(text string) {
		kit.RenderChatNote(text, v.tones.Tertiary)
	})
}

// rowBody is what stands in the bubble of a member's row.
func (v *view) rowBody(r feedRow) {
	switch r.kind {
	case rowTaskDone:
		v.taskDone(r)
	case rowQuestion:
		v.askedBody(r)
	case rowFinished:
		v.foldText(r, lastWordLines)
		if r.last {
			v.outcome()
		}
	default:
		v.foldText(r, messageLines)
		v.fileChips(r.files)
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
	// after says that the same member has a bubble right above this one, and
	// more that it has one right under it, nil for never.
	after bool
	more  func() bool
	wide  bool
	// lit tells while the bubble is the one the person was taken to.
	lit  func() bool
	mood pixelart.BotMood
	// acts lets the character move: it is at the end of the chat, at work.
	acts bool
	// row is the row of the conversation it draws, nil for what goes on now.
	row *feedRow
}

// speaker is what the chat shows of who speaks.
type speaker struct {
	known bool
	name  string
	// on is the computer it runs on, when the members are on several.
	on   string
	look agentproto.BotAvatar
	face string
}

func (v *view) speaker(id string) speaker {
	m, known := v.e().Member(id)
	who := speaker{known: known, name: m.Name}
	if known {
		face := v.faceOf(m)
		who.look, who.face = face.BotAvatar, face.ID
		if v.multiComputer() {
			who.on = m.ComputerName
		}
	}
	return who
}

// says draws a member's bubble beside its character, and its name over the
// first of several.
func (v *view) says(o says, body func()) {
	live.From(func() speaker { return v.speaker(o.who) }, func(who speaker) {
		dark := v.args.Theme.Dark
		var picture func()
		switch {
		case o.after:
		case !who.known:
			picture = func() { v.kongFace(kit.SpeakerSide) }
		default:
			picture = func() {
				v.memberButton("pic-"+o.key, o.who, who.name, func() {
					kit.RenderHiveFace(kit.BotFace{BotAvatar: who.look, ID: who.face, Mood: o.mood, Still: !o.acts || v.still()}, kit.SpeakerSide)
				}).Style(style.Radius(kit.BotPictureRadius(kit.SpeakerSide))).TabStop(false)
			}
		}
		kit.RenderSpeaker(false, picture, func() {
			if !o.after {
				v.speakerName(o.key, o.who, who)
			}
			row := ui.Row().Key("bubble-row-"+o.key).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(6), style.Align(style.Center))
			row.Children(func() {
				bubble := kit.RenderChatBubble("bubble-"+o.key, kit.ChatBubble{After: o.after, Glass: v.glass()}).Style(style.Shrink(1), style.Gap(6))
				if o.more != nil {
					bubble.Style(style.When(o.more, kit.BubbleCorners(false, o.after, true)))
				}
				if o.wide {
					bubble.Style(style.MaxWidth(kit.BotChatColumn))
				}
				if o.lit != nil {
					ink := v.p.Muted
					if who.known {
						ink = kit.HiveInk(who.look, dark)
					}
					// Over the page and not over the bubble's own blue, which would dull it.
					v.light(bubble, o.lit, v.p.SurfaceRaised.Mix(ink, .22))
				}
				bubble.Children(body)
				if o.row != nil {
					v.aside(row, bubble, *o.row)
				}
			})
		})
	})
}

// glass reports that the window's material shows behind the chat.
func (v *view) glass() bool { return v.ctrl.host.Material() == 0 && !v.args.Phone }

// speakerName is a member's name in its color, with its computer when the
// members are on several.
func (v *view) speakerName(key, id string, who speaker) {
	ui.Row().Key("name-row-"+key).Unselectable().Style(style.MinWidth(0), style.Gap(6), style.Align(style.Baseline), style.Margin(0, 0, 2, kit.BubblePad)).Children(func() {
		name := func(words string, ink style.Color) ui.Element {
			return ui.Text(words).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightStrong), style.TextColor(ink), style.SingleLine(true))
		}
		if !who.known {
			name("Kong", v.p.Muted)
			return
		}
		v.memberButton("name-"+key, id, who.name, func() {
			// Lets a finger through to the button, which the name fills.
			name(who.name, kit.HiveInk(who.look, v.args.Theme.Dark)).PassThrough(true)
		})
		if who.on != "" {
			ui.Text(who.on).Style(style.FontSize(kit.FontLabel), style.TextColor(v.p.Tertiary), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
		}
	})
}

// personSays is something the person said, on the right, with their picture
// beside the first of several. Until the conversation has it, it is nothing to
// copy or reply to: it has no record yet.
func (v *view) personSays(key string, l line, lit func() bool) {
	r := l.row
	var picture func()
	if !l.after {
		picture = func() {
			live.From(v.ctrl.host.UserPicture, func(u kit.UserPicture) { kit.RenderUserPicture(u, kit.SpeakerSide) })
		}
	}
	kit.RenderSpeaker(true, picture, func() {
		row := ui.Row().Key("bubble-row-"+key).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(6), style.Align(style.Center), style.Justify(style.End))
		row.Children(func() {
			if r.seq != 0 && !v.touch() {
				v.aside(row, ui.Element{}, r)
			}
			bubble := kit.RenderChatBubble("bubble-"+key, kit.ChatBubble{Mine: true, After: l.after}).Style(style.Shrink(1), style.When(v.saysMore(r.seq), kit.BubbleCorners(true, l.after, true)))
			if v.touch() || r.seq == 0 {
				bubble.Style(style.MaxWidth(style.Percent(88)))
			}
			if lit != nil {
				ground, _ := kit.BubbleColors(v.args.Theme.Dark, true)
				v.light(bubble, lit, ground.Mix(style.Hex("#ffffff"), .24))
			}
			bubble.Children(func() {
				kit.InUserBubble(v.ctrl.host.DarkPalette(), func(t *ui.Theme, p kit.Palette) {
					in := *v
					in.p, in.tones, in.args.Theme, in.args.Palette = p, v.ctrl.host.AgentTones(t, p), t, p
					ui.Column().Style(style.MinWidth(0), style.Gap(6)).Children(func() {
						in.foldText(r, messageLines)
						in.fileChips(r.files)
					})
				})
			})
			if r.seq != 0 && v.touch() {
				v.aside(row, bubble, r)
			}
		})
	})
}

// light has the bubble the person was taken to take on color for a moment.
func (v *view) light(bubble ui.Element, lit func() bool, color style.Color) {
	kit.ApplyHoverColorTransition(bubble)
	bubble.Style(style.When(lit, style.Background(color)))
}

func (v *view) touch() bool { return v.args.Phone || kit.UsesTouchControls() }

// aside puts a message's time and Reply next to its bubble while the pointer
// is over it; on a touch screen a long press on the bubble finds them.
func (v *view) aside(row, bubble ui.Element, r feedRow) {
	c, tx, p, key := ui.Current(), v.tx, v.p, strconv.FormatInt(r.seq, 10)
	replies := live.Of(func() bool {
		m, known := v.e().Member(r.author)
		return known && !m.Left && v.e().State != agentproto.RoomStateEnded
	})
	reply := func() {
		if m, ok := v.e().Member(r.author); ok {
			v.talkTo(m)
		}
	}
	if v.touch() {
		v.ctrl.host.AttachContextMenu(p, bubble, "room-bubble-menu-"+v.args.BlockID+"-"+key, clock(r.atMs), func() []kit.ActionSheetItem {
			icon := kit.CopyIcon
			items := []kit.ActionSheetItem{{Label: tx.AgentCopyMessage(), Icon: &icon, Run: func() { c.WriteClipboard(r.text) }}}
			if replies() {
				items = append(items, kit.ActionSheetItem{Label: tx.RoomReply(), Run: reply})
			}
			return items
		})
		return
	}
	box := ui.Row().Key("beside-" + key).Unselectable()
	over := kit.Over(row)
	box.Style(style.NoShrink(true), style.Gap(2), style.Align(style.Center), style.Opacity(0),
		style.When(func() bool { return over() || box.FocusWithin() }, style.Opacity(1)))
	box.Children(func() {
		live.Show(replies, func() {
			look := style.Background(p.Hover)
			btn := ui.ButtonBase().Key("reply").Style(style.Padding(3, 8), style.Radius(8), style.NoShrink(true), kit.Hovered(look), style.Focused(look)).Label(tx.RoomReply())
			kit.ApplyHoverColorTransition(btn)
			btn.Children(func() {
				ui.Text(tx.RoomReply()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
			})
			btn.OnClick(reply)
		})
		ui.Text(clock(r.atMs)).Style(style.FontSize(kit.FontCaption), style.FontFeatures("tnum"), style.TextColor(v.tones.Tertiary), style.SingleLine(true), style.Margin(0, 3))
	})
}

// ---- What stands in a bubble ----

// taskDone is a member finishing a task: which, what came of it, and how its
// checks went. Everything else about the task is in the task list.
func (v *view) taskDone(r feedRow) {
	ui.Row().Style(style.MinWidth(0), style.Gap(6), style.Align(style.Center)).Children(func() {
		kit.RenderRingMark(pixelart.RingDone, 14, v.p.Success)
		ui.Text(live.Of(func() string { return v.tx.RoomFinishedTaskFmt(v.names.quoted(r.task)) })).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(v.tones.Secondary), style.Shrink(1), style.MinWidth(0))
	})
	if r.text != "" {
		v.foldText(r, messageLines)
	}
	live.From(func() checked {
		task, _ := v.e().Task(r.task)
		return checkedOf(task.Checks, len(task.Changed))
	}, func(c checked) {
		if c != (checked{}) {
			ui.Box().Style(style.MinWidth(0), style.Margin(2, 0, 0, 0)).Children(func() { v.checkedLine(c) })
		}
	})
}

// checked is how checks went and how many files changed. ran are the commands
// of the checks, a line each.
type checked struct {
	checks, failed, files int
	ran                   string
}

func checkedOf(checks []agentproto.RoomCheck, files int) checked {
	checks = agentproto.LatestChecks(checks)
	out, ran := checked{checks: len(checks), files: files}, make([]string, len(checks))
	for i, ch := range checks {
		if ran[i] = ch.Command; !ch.Passed {
			out.failed++
		}
	}
	out.ran = strings.Join(ran, "\n")
	return out
}

// checkedLine says in a few words whether the checks passed and how many
// files changed.
func (v *view) checkedLine(c checked) {
	p, tx := v.p, v.tx
	line := ui.Row().Key("checked").Unselectable().Style(style.MinWidth(0), style.Gap(5), style.Align(style.Center), style.Wrap(true))
	if c.ran != "" {
		line.Tooltip(c.ran)
	}
	line.Children(func() {
		switch {
		case c.failed > 0:
			ui.Text(tx.RoomSummaryFailedChecksFmt(c.failed)).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightStrong), style.TextColor(p.Danger), style.SingleLine(true))
		case c.checks > 0:
			ui.Text(tx.RoomChecksPassed()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightStrong), style.TextColor(p.Success), style.SingleLine(true))
		}
		if c.files > 0 {
			text := tx.RoomFilesChangedFmt(c.files)
			if c.checks > 0 {
				text = "· " + text
			}
			ui.Text(text).Style(style.FontSize(kit.FontLabel), style.TextColor(v.tones.Secondary), style.SingleLine(true))
		}
	})
}

// outcome closes the hive's last word: how the checks went, and the ways to
// see the changes and merge them.
func (v *view) outcome() {
	all := live.Of(func() checked { return checkedOf(v.e().Checks, len(v.changedFiles())) })
	live.Show(func() bool { return all() != (checked{}) }, func() {
		ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Margin(4, 0, 3, 0), style.Background(v.p.Text.Alpha(.1)))
		ui.Row().Key("outcome").Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(12), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Wrap(true)).Children(func() {
			live.From(all, v.checkedLine)
			v.changeActions("feed")
		})
		v.changeNote()
	})
}

// askedBody is a member asking the person, with the answers it offers while
// the question is open.
func (v *view) askedBody(r feedRow) {
	v.foldText(r, messageLines)
	live.From(func() []string {
		if task, open := v.openQuestion(r); open {
			return task.Options
		}
		return nil
	}, func(options []string) {
		if len(options) == 0 {
			return
		}
		ui.Row().Key("options").Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(7), style.Wrap(true), style.Margin(3, 0, 2, 0)).Children(func() {
			for i, option := range options {
				pill := kit.ChatPill("option-"+strconv.Itoa(i), option).Disabled(live.Of(func() bool { return v.st.composer.sending }))
				kit.BindTouchClick(pill, func() {
					task, _ := v.openQuestion(r)
					m, _ := v.e().Member(task.Holder)
					v.say(option, hearers{to: m.ID, task: task.ID, who: []agentproto.RoomMember{m}, answers: true})
				})
			}
		})
	})
}

// openQuestion is the task a question row asks about, while it waits for the
// answer to that very question.
func (v *view) openQuestion(r feedRow) (agentproto.RoomTask, bool) {
	task, ok := v.e().Task(r.task)
	return task, ok && v.e().Live() && asks(task) && strings.TrimSpace(task.Question) == strings.TrimSpace(r.text)
}

// asks reports whether a task waits for the person's answer.
func asks(t agentproto.RoomTask) bool {
	return t.State == agentproto.RoomTaskAsking && strings.TrimSpace(t.Question) != ""
}

// eventLine is a quiet line in the middle: joins, tasks added and started,
// pauses. One that needs a look stands in the color of a warning.
func (v *view) eventLine(r feedRow, lit func() bool) {
	tone := v.tones.Tertiary
	if r.kind == rowWarn {
		tone = v.p.Warning
	}
	v.middle(func() {
		v.quietLine(r.text, tone).Style(style.When(lit, style.TextColor(v.p.Accent))).Unselectable().Tooltip(clock(r.atMs))
	})
}

// quietLine is a small line of words in the middle.
func (v *view) quietLine(text string, tone style.Color) ui.Element {
	return ui.Text(text).Style(style.FontSize(v.lineSize()), style.LineHeight(1.45), style.TextColor(tone), style.TextAlign(style.Center), style.MinWidth(0), style.MaxWidth(style.Percent(92)))
}

// lineSize is the size of the lines in the middle.
func (v *view) lineSize() float32 {
	if v.args.Phone {
		return 13
	}
	return 12
}

// middle centers body in the chat.
func (v *view) middle(body func()) {
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Align(style.Center), style.Gap(6)).Children(body)
}

// ---- Long messages ----

// foldText shows the start of a long message, with a way to read all of it.
// Agents put their point first (docs/specs/hive.md 4.3), so the start says
// what the message is about.
func (v *view) foldText(r feedRow, lines int) {
	st, tx := v.st, v.tx
	type start struct {
		text   string
		hidden int
	}
	perLine := ui.NewMemo(live.Of(func() float64 { return float64(v.textWidth(isWide(r.text)) / 14) }))
	short := ui.NewMemo(func() start {
		text, hidden := preview(r.show, lines, perLine.Get())
		return start{text, hidden}
	})
	open := live.Of(func() bool { return st.feed.expanded[r.seq] })
	v.markdown(func() string {
		if s := short.Get(); s.hidden > 0 && !open() {
			return s.text
		}
		return r.show
	}, v.p.Text, kit.FontReading, 0)
	ui.Show(func() bool { return short.Get().hidden > 0 }, func() {
		v.linkButton("more-"+strconv.FormatInt(r.seq, 10), func() string {
			if open() {
				return tx.RoomShowLess()
			}
			return tx.RoomShowAllFmt(short.Get().hidden)
		}, func() {
			if !open() && st.feed.list != nil {
				// Held at its end, the conversation would push the start of what
				// opens out of sight.
				st.feed.list.HoldPlace()
			}
			st.feed.expanded[r.seq] = !open()
		})
	})
}

// textWidth is the width of the text in a bubble, or in a wide one.
func (v *view) textWidth(wide bool) float32 {
	w := v.args.PaneW() - 2*v.side()
	if v.st.shown.details && v.beside() {
		w -= detailsWidth
	}
	w = min(w, kit.BotChatColumn) - kit.SpeakerSide - kit.SpeakerGap
	if !wide {
		w = min(w, kit.BotBubbleWidth)
	}
	return w - 2*kit.BubblePad
}

// linkButton is a small accent text button.
func (v *view) linkButton(key string, label func() string, run func()) {
	btn := ui.ButtonBase().Key(key).Style(style.AlignSelf(style.Start), style.Padding(2, 0), style.TextColor(v.p.Accent), kit.Hovered(style.TextColor(v.p.Accent.Alpha(.8)))).Label(label)
	btn.Children(func() {
		ui.Text(label).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium))
	})
	btn.OnClick(run)
}

// multiComputer reports whether the members are on more than one computer,
// so that naming each one's computer says something.
func (v *view) multiComputer() bool {
	ms := v.e().Members
	return slices.ContainsFunc(ms, func(m agentproto.RoomMember) bool {
		// The project's own computer has no name here, and is one too.
		return kit.FirstNonEmptyString(m.Computer, m.ComputerName) != kit.FirstNonEmptyString(ms[0].Computer, ms[0].ComputerName)
	})
}
