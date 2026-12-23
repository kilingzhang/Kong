package room

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// textInset is where a member's text starts: past its logo and the gap.
const textInset = avatarSize + 10

// cardInset is the width a card's border and padding take from its text.
const cardInset = 26

// sameGroup reports whether row i follows a short row of the same member
// closely enough to leave out its name and logo. A long message always
// says who wrote it, so the reader knows whose words they are in.
func sameGroup(rows []feedRow, i int) bool {
	if i == 0 {
		return false
	}
	a, b := rows[i-1], rows[i]
	if a.author != b.author || !memberKind(a.kind) || !memberKind(b.kind) || isLong(a.text) || isLong(b.text) || a.to != b.to {
		return false
	}
	return time.Duration(b.atMs-a.atMs)*time.Millisecond < groupGap
}

// memberKind reports whether a row stands under a member's logo and name.
func memberKind(k rowKind) bool {
	return k == rowMember || k == rowStep || k == rowTaskDone || k == rowQuestion
}

func (v *view) row(c *ui.Context, rows []feedRow, i int) {
	r := rows[i]
	grouped := sameGroup(rows, i)
	top := float32(16)
	switch {
	case i == 0:
		top = 0
	case grouped:
		top = 4
	case r.kind == rowRound && rows[i-1].kind == rowRound:
		top = 6
	case r.kind == rowSystem || r.kind == rowWarn:
		top = 8
	}
	box := ui.Box(c.Key(r.seq)).FillWidth().Margin(top, 0, 0, 0)
	// A folded round's line has its question's number: the question, not
	// the line, is what the person is taken to.
	if r.kind != rowRound {
		v.markShown(c, box, r.seq)
	}
	box.Children(func() {
		switch r.kind {
		case rowPerson:
			v.personRow(c, r)
		case rowMember:
			v.memberRow(c, r, grouped, func() { v.message(c, r) })
		case rowStep:
			v.memberRow(c, r, grouped, func() { v.stepLine(c, r) })
		case rowTaskDone:
			v.memberRow(c, r, grouped, func() { v.taskDoneCard(c, r) })
		case rowQuestion:
			v.memberRow(c, r, grouped, func() { v.questionCard(c, r) })
		case rowFinished:
			v.conclusion(c, r)
		case rowRound:
			v.roundLine(c, r)
		case rowWarn:
			v.eventLine(c, r, true)
		default:
			v.eventLine(c, r, false)
		}
	})
}

// rowsIn draws rows folded under another row.
func (v *view) rowsIn(c *ui.Context, key string, rows []feedRow) {
	ui.Column(c.Key(key)).FillWidth().MinWidth(0).Children(func() {
		for i := range rows {
			v.row(c, rows, i)
		}
	})
}

// clock is a time of day, the same in every language.
func clock(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Format("15:04")
}

func (v *view) personRow(c *ui.Context, r feedRow) {
	p := v.p
	ui.Column(c).FillWidth().AlignItems(ui.End).Gap(4).Children(func() {
		switch {
		case r.all:
			v.chip(c, "→ "+v.tx.RoomCardEveryone())
		case r.task != "" && v.asker(r) != "":
			// An answer names whose question it answers.
			v.chip(c, "↩ "+v.tx.RoomAnswerToFmt(v.asker(r)))
		case r.to != "" && r.to != agentproto.RoomAuthorPerson:
			v.toChip(c, r.to)
		}
		bubble := ui.Column(c).MaxWidthPercent(82).MaxWidth(560).MinWidth(0).Shrink(1).Padding(8, 12).Radius(14).Background(v.tones.UserBubbleBg).Tooltip(clock(r.atMs))
		bubble.Children(func() {
			v.markdown(c, r.text, p.Text, 14, 0)
			v.fileChips(c, r.files)
		})
		if line := v.delivery(r); line != "" {
			ui.Text(c, line).FontSize(11.5).TextColor(p.Tertiary).SingleLine().Ellipsis("…").MaxWidth(560)
		}
	})
}

// asker names the member whose question about r's task the person answers.
func (v *view) asker(r feedRow) string {
	id := r.to
	if id == "" || id == agentproto.RoomAuthorPerson {
		if t, ok := v.e.Task(r.task); ok {
			id = t.Holder
		}
	}
	if m, ok := v.e.Member(id); ok {
		return m.Name
	}
	return ""
}

// delivery says under the person's word who answers it, and that the
// others read it when they next act (docs/specs/hive.md 4.3).
func (v *view) delivery(r feedRow) string {
	tx := v.tx
	if !r.said || r.task != "" {
		return ""
	}
	active := r.members
	if active == 0 {
		active = len(v.activeMembers())
	}
	if r.all {
		return tx.RoomDeliveredAllFmt(active)
	}
	to := r.to
	if to == "" {
		to = v.e.Lead
	}
	m, ok := v.e.Member(to)
	if !ok {
		return ""
	}
	if active <= 1 {
		return tx.RoomDeliveredAloneFmt(m.Name)
	}
	return tx.RoomDeliveredFmt(m.Name)
}

// memberRow puts a member's logo, name, agent, and time before the first of
// its rows in a group, and keeps the rest of the group under it.
func (v *view) memberRow(c *ui.Context, r feedRow, grouped bool, body func()) {
	p := v.p
	m, known := v.e.Member(r.author)
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Box(c).Width(avatarSize).Shrink(0).Children(func() {
			if !grouped {
				if known {
					v.memberButton(c, "row-"+strconv.FormatInt(r.seq, 10), m, func() { v.authorAvatar(c, m, known, avatarSize) }).TabStop(false)
				} else {
					v.authorAvatar(c, m, known, avatarSize)
				}
			}
		})
		col := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3)
		hovered := kit.TouchHover(c, col)
		col.Children(func() {
			if !grouped {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Baseline).Children(func() {
					name := func() {
						ui.Text(c, v.names.of(r.author)).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
					}
					if known {
						v.memberButton(c, "name-"+strconv.FormatInt(r.seq, 10), m, name)
					} else {
						name()
					}
					if known && m.ID == v.e.Lead {
						v.leadTag(c)
					}
					if known && m.Agent != "" && engineName(m.Agent) != m.Name {
						ui.Text(c, engineName(m.Agent)).FontSize(11.5).TextColor(p.Tertiary).SingleLine().Shrink(0)
					}
					if known && m.ComputerName != "" && v.multiComputer() {
						ui.Text(c, m.ComputerName).FontSize(11.5).TextColor(p.Tertiary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
					ui.Text(c, clock(r.atMs)).FontSize(11).TextColor(p.Tertiary).SingleLine().Shrink(0)
					if r.kind == rowMember && r.to != "" && r.to != agentproto.RoomAuthorPerson {
						v.toChip(c, r.to)
					}
					// Reply writes back to the member that said it.
					if known && !m.Left && r.kind == rowMember && v.e.State != agentproto.RoomStateEnded && !v.args.Phone {
						ui.Box(c).Grow(1)
						reply := ui.ButtonBase(c.Key("reply-"+strconv.FormatInt(r.seq, 10))).Padding(1, 7).Radius(6).Shrink(0).Label(v.tx.RoomReply())
						if !hovered && !reply.Focused() {
							reply.Opacity(0)
						} else if kit.TouchHover(c, reply) {
							reply.Background(p.Hover)
						}
						reply.Children(func() {
							ui.Text(c, v.tx.RoomReply()).FontSize(11.5).FontWeight(500).TextColor(p.Muted).SingleLine()
						})
						reply.OnClick(func() { v.talkTo(m) })
					}
				})
			}
			body()
		})
	})
}

// toChip names the one member a message is for.
func (v *view) toChip(c *ui.Context, to string) {
	v.chip(c, "→ "+v.names.of(to))
}

// chip is a small accent label above or beside a message.
func (v *view) chip(c *ui.Context, text string) {
	p := v.p
	ui.Box(c).Padding(0, 6).Radius(6).Background(p.Accent.Alpha(.12)).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(11.5).FontWeight(500).TextColor(p.Accent).SingleLine()
	})
}

// authorAvatar is a member's logo, or Kong's sign for anybody else.
func (v *view) authorAvatar(c *ui.Context, m agentproto.RoomMember, known bool, size float32) {
	if known {
		v.avatar(c, m, size, false)
		return
	}
	p := v.p
	ui.Box(c).Size(size, size).Radius(size / 2).Center().Background(p.SurfaceSubtle).Children(func() {
		kit.AgentCollabIcon.View(c, size/2, p.Muted)
	})
}

// multiComputer reports whether the members are on more than one computer,
// so that naming each one's computer says something.
func (v *view) multiComputer() bool {
	first := ""
	for _, m := range v.e.Members {
		name := kit.FirstNonEmptyString(m.Computer, m.ComputerName)
		if first == "" {
			first = name
		} else if name != first {
			return true
		}
	}
	return false
}

func (v *view) message(c *ui.Context, r feedRow) {
	text := r.text
	if r.to != "" {
		text = leadingMention(text, v.names.of(r.to))
	}
	v.foldText(c, r.seq, text, 14, 0, 5, false)
	v.fileChips(c, r.files)
}

func (v *view) stepLine(c *ui.Context, r feedRow) {
	p := v.p
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(5, 5).Radius(3).Background(p.Tertiary).Shrink(0)
		text := r.text
		if t := v.names.task(r.task); r.task != "" && t != "" {
			text = t + " · " + text
		}
		ui.Text(c, text).FontSize(12.5).TextColor(v.tones.Secondary).Shrink(1).MinWidth(0)
	})
}

// eventLine is a quiet line in line with the members' text: joins, tasks
// added and taken, pauses. A line that needs a look stands on a tint.
func (v *view) eventLine(c *ui.Context, r feedRow, warn bool) {
	p := v.p
	mark := "·"
	switch {
	case r.added > 0:
		mark = "+"
	case r.take:
		mark = "→"
	}
	ui.Row(c).FillWidth().MinWidth(0).Padding(0, 0, 0, textInset).Children(func() {
		line := ui.Row(c).MaxWidthPercent(100).MinWidth(0).Gap(7).AlignItems(ui.Start).Tooltip(clock(r.atMs))
		tone := v.tones.Secondary
		if warn {
			tone = p.WarningOnContainer
			line.Padding(4, 10).Radius(8).Background(p.WarningContainer)
		}
		line.Children(func() {
			if !warn {
				ui.Text(c, mark).FontSize(12.5).TextColor(p.Tertiary).Width(10).Shrink(0)
			}
			ui.Text(c, r.text).FontSize(12.5).TextColor(tone).Shrink(1).MinWidth(0)
		})
	})
}

// card is the surface of the rows that carry a result or a question.
func (v *view) card(c *ui.Context, key any, accent ui.Color, body func()) {
	card := ui.Column(c.Key(key)).FillWidth().Padding(10, 12).Gap(7).Radius(13).Background(v.tones.CardBg).Border(1, v.tones.CardBorder)
	if accent != (ui.Color{}) {
		card.Border(1, accent.Alpha(.4))
	}
	card.Children(body)
}

func (v *view) taskDoneCard(c *ui.Context, r feedRow) {
	p, tx := v.p, v.tx
	task, _ := v.e.Task(r.task)
	v.card(c, "done-card", ui.Color{}, func() {
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			kit.StatusDoneIcon.View(c, 14, p.Success).Shrink(0)
			ui.Text(c, tx.RoomFinishedTaskFmt(v.names.task(r.task))).FontSize(13).FontWeight(600).TextColor(p.Text).Shrink(1).MinWidth(0)
		})
		if strings.TrimSpace(r.text) != "" {
			v.foldText(c, r.seq, r.text, 13.5, cardInset, 5, false)
		}
		v.checkChips(c, task.Checks)
		switch {
		case len(task.Conflicts) > 0:
			ui.Text(c, tx.RoomMergeConflictFmt(strings.Join(task.Conflicts, ", "))).FontSize(12).TextColor(p.Warning)
		case task.Merged && task.Commit != "":
			ui.Text(c, tx.RoomMergedFmt(shortCommit(task.Commit), len(task.Changed))).FontSize(12).TextColor(v.tones.Secondary)
		}
	})
}

func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

// foldText shows the start of a long text, with a way to read all of it.
// Agents put their point first (docs/specs/hive.md 4.3), so the start says
// what the message is about. inset is the width the text gives up to what
// holds it.
func (v *view) foldText(c *ui.Context, seq int64, text string, size, inset float32, lines int, readAll bool) {
	p, st, tx := v.p, v.st, v.tx
	head, hidden := preview(text, lines, float64(v.textWidth(inset)/size))
	open := st.feed.expanded[seq]
	if hidden == 0 || open {
		head = text
	}
	v.markdown(c, head, p.Text, size, 0)
	if hidden == 0 {
		return
	}
	label := tx.RoomShowAllFmt(hidden)
	switch {
	case open:
		label = tx.RoomShowLess()
	case readAll:
		label = tx.RoomReadAll()
	}
	v.linkButton(c, "more-"+strconv.FormatInt(seq, 10), label, func() {
		if !open {
			v.holdPlace()
		}
		st.feed.expanded[seq] = !open
	})
}

// holdPlace keeps the conversation where it is while something in it opens:
// a feed held at its end would push the start of what opened out of sight.
func (v *view) holdPlace() {
	v.st.feed.pinned, v.st.feed.following = false, false
}

// textWidth is the width of the text of a feed row, less inset.
func (v *view) textWidth(inset float32) float32 {
	w := v.args.PaneW - 40
	if v.st.shown.details && !v.args.Phone && v.args.PaneW >= detailsBeside {
		w -= detailsWidth
	}
	return min(w, contentMax) - textInset - inset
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

// checkChips shows commands a member ran to check its work, passed or failed:
// each command once, as its latest run came out.
func (v *view) checkChips(c *ui.Context, checks []agentproto.RoomCheck) {
	checks = latestRuns(checks)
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
				ui.Text(c, ch.Command).FontSize(11.5).TextColor(tone).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
		}
	})
}

func (v *view) questionCard(c *ui.Context, r feedRow) {
	p, tx := v.p, v.tx
	task, _ := v.e.Task(r.task)
	open := task.State == agentproto.RoomTaskAsking && strings.TrimSpace(task.Question) == strings.TrimSpace(r.text)
	accent := ui.Color{}
	if open {
		accent = p.Accent
	}
	v.card(c, "ask-card", accent, func() {
		ui.Text(c, tx.RoomAsksYouFmt(v.names.task(r.task))).FontSize(12).FontWeight(500).TextColor(v.tones.Secondary)
		v.markdown(c, r.text, p.Text, 14, 0)
		if open {
			ui.Text(c, tx.RoomAnswerBelow()).FontSize(12).TextColor(p.Accent)
		}
	})
}

// ---- Rounds and conclusions ----

// chevronAngle turns a fold's chevron down once the fold is open.
func chevronAngle(open bool) float32 {
	if open {
		return 90
	}
	return 0
}

// foldOpen reports whether a fold of the conversation is open.
func (v *view) foldOpen(key string) bool { return v.st.feed.open[key] }

func (v *view) toggleFold(key string) {
	if v.st.feed.open == nil {
		v.st.feed.open = map[string]bool{}
	}
	if !v.st.feed.open[key] {
		v.holdPlace()
	}
	v.st.feed.open[key] = !v.st.feed.open[key]
}

// conclusion is a conclusion of the room: who wrote it and how many answers
// it stands for, its start, and the answers and the rest of its round
// folded under it. The latest one carries the room's checks and changes.
func (v *view) conclusion(c *ui.Context, r feedRow) {
	p, tx, e := v.p, v.tx, v.e
	name := v.names.of(r.author)
	ui.Column(c).FillWidth().MinWidth(0).Gap(8).Padding(0, 0, 0, textInset).Children(func() {
		v.card(c, "conclusion-"+strconv.FormatInt(r.seq, 10), p.Success, func() {
			ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				kit.AgentSettleCheckIcon.View(c, 14, p.Success).Shrink(0)
				ui.Text(c, tx.RoomConclusion()).FontSize(13).FontWeight(600).TextColor(p.Text).Shrink(0)
				by := "· " + name
				if len(r.answers) > 0 {
					by = "· " + tx.RoomConclusionByFmt(name, len(r.answers))
				}
				ui.Text(c, by).FontSize(12).TextColor(v.tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				ui.Box(c).Grow(1)
				ui.Text(c, clock(r.atMs)).FontSize(11).TextColor(p.Tertiary).SingleLine().Shrink(0)
			})
			if strings.TrimSpace(r.text) != "" {
				v.foldText(c, r.seq, r.text, 14, cardInset, 7, false)
			}
			if r.last {
				v.checkChips(c, e.Checks)
				v.changeActions(c, "feed")
			}
			if len(r.answers) > 0 {
				v.answers(c, r)
			}
		})
		if len(r.work) > 0 {
			v.workFold(c, r)
		}
	})
}

// answers folds the members' own answers under a conclusion: one line with
// their logos until opened, then each answer's start with a way to read all.
func (v *view) answers(c *ui.Context, r feedRow) {
	p, tx := v.p, v.tx
	key := "answers-" + strconv.FormatInt(r.seq, 10)
	open := v.foldOpen(key)
	var names []string
	var who []agentproto.RoomMember
	seen := map[string]bool{}
	for _, a := range r.answers {
		if seen[a.author] {
			continue
		}
		seen[a.author] = true
		names = append(names, v.names.of(a.author))
		if m, ok := v.e.Member(a.author); ok {
			who = append(who, m)
		}
	}
	ui.Box(c).FillWidth().Height(1).Background(v.tones.CardBorder)
	label := tx.RoomAnswersFmt(joinNames(tx, names), len(r.answers))
	btn := ui.ButtonBase(c.Key(key)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Justify(ui.Start).Padding(2, 0).Label(label).Expanded(open)
	btn.Children(func() {
		ui.Row(c).Shrink(0).Children(func() {
			for i, m := range who {
				ui.Box(c).Margin(0, 0, 0, float32(min(i, 1))*-5).Children(func() { v.avatar(c, m, 20, true) })
			}
		})
		tone := v.tones.Secondary
		if kit.TouchHover(c, btn) {
			tone = p.Text
		}
		ui.Text(c, label).FontSize(12.5).TextColor(tone).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		kit.RenderAgentTraceCompactChevron(c, chevronAngle(open), p.Tertiary)
	})
	btn.OnClick(func() { v.toggleFold(key) })
	if !open {
		return
	}
	ui.Column(c.Key(key + "-list")).FillWidth().MinWidth(0).Gap(10).Children(func() {
		for _, a := range r.answers {
			m, known := v.e.Member(a.author)
			row := ui.Row(c.Key(a.seq)).FillWidth().MinWidth(0).Gap(9).AlignItems(ui.Start)
			v.markShown(c, row, a.seq)
			row.Children(func() {
				v.authorAvatar(c, m, known, 20)
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Baseline).Children(func() {
						ui.Text(c, v.names.of(a.author)).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
						ui.Text(c, clock(a.atMs)).FontSize(11).TextColor(p.Tertiary).SingleLine()
					})
					v.foldText(c, a.seq, a.text, 13, cardInset+29, 2, true)
				})
			})
		}
	})
}

// workFold folds the rest of a concluded round: its tasks and messages.
func (v *view) workFold(c *ui.Context, r feedRow) {
	p, tx := v.p, v.tx
	key := "work-" + strconv.FormatInt(r.seq, 10)
	open := v.foldOpen(key)
	messages := 0
	for _, w := range r.work {
		if w.kind == rowMember || w.kind == rowPerson {
			messages++
		}
	}
	label := tx.RoomWorkFmt(r.tasks, messages)
	ui.Column(c.Key(key)).FillWidth().MinWidth(0).Radius(11).Border(1, v.tones.CardBorder).Padding(2, 12).Children(func() {
		btn := ui.ButtonBase(c.Key(key+"-toggle")).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Justify(ui.Start).Padding(6, 0).Label(label).Expanded(open)
		btn.Children(func() {
			tone := v.tones.Secondary
			if kit.TouchHover(c, btn) {
				tone = p.Text
			}
			ui.Text(c, label).FontSize(12.5).TextColor(tone).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			kit.RenderAgentTraceCompactChevron(c, chevronAngle(open), p.Tertiary)
		})
		btn.OnClick(func() { v.toggleFold(key) })
		if open {
			ui.Box(c).FillWidth().Padding(4, 0, 12, 0).Children(func() { v.rowsIn(c, key+"-rows", r.work) })
		}
	})
}

// roundLine is an earlier round in one line: the person's question, the
// start of its conclusion, and how many answers or tasks it had. Opened, it
// shows the round as it was.
func (v *view) roundLine(c *ui.Context, r feedRow) {
	p, tx := v.p, v.tx
	key := "round-" + strconv.FormatInt(r.seq, 10)
	open := v.foldOpen(key)
	meta := tx.RoomRoundAnswersFmt(len(r.answers))
	if r.tasks > 0 {
		meta = tx.RoomRoundTasksFmt(r.tasks)
	}
	question := firstLine(r.text)
	ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(4).Children(func() {
		btn := ui.ButtonBase(c.Key(key+"-line")).FillWidth().MinWidth(0).Gap(9).AlignItems(ui.Center).Justify(ui.Start).
			Padding(8, 12).Radius(11).Background(v.tones.CardBg).Border(1, v.tones.CardBorder).Label(question).Expanded(open)
		if kit.TouchHover(c, btn) {
			btn.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, btn)
		btn.Children(func() {
			kit.AgentSettleCheckIcon.View(c, 13, p.Success).Shrink(0)
			ui.Text(c, question).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").MaxWidthPercent(40).Shrink(0)
			ui.Text(c, r.summary).FontSize(12.5).TextColor(v.tones.Secondary).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			if v.args.PaneW > 520 {
				ui.Text(c, meta).FontSize(12).TextColor(p.Tertiary).SingleLine().Shrink(0)
			}
			kit.RenderAgentTraceCompactChevron(c, chevronAngle(open), p.Tertiary)
		})
		btn.OnClick(func() { v.toggleFold(key) })
		if open {
			ui.Box(c).FillWidth().Padding(6, 0, 14, 0).Children(func() { v.rowsIn(c, key+"-rows", r.inner) })
		}
	})
}

// latestRuns keeps each command's latest run, in the order the commands
// first ran, so a check run again after a fix shows once, as it ended.
func latestRuns(checks []agentproto.RoomCheck) []agentproto.RoomCheck {
	at := map[string]int{}
	var out []agentproto.RoomCheck
	for _, ch := range checks {
		k := strings.TrimSpace(ch.Command)
		if i, ok := at[k]; ok {
			out[i] = ch
			continue
		}
		at[k] = len(out)
		out = append(out, ch)
	}
	return out
}
