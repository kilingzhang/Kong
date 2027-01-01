package room

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// details is the panel on the right (docs/specs/hive.md 7.2): the hive as a
// whole, or the work of the member the person looks at.
func (v *view) details() {
	live.From(v.member, func(id string) {
		if id != "" {
			v.memberWork(id)
			return
		}
		v.overall()
	})
}

// member is the one whose work the panel shows, "" while it shows the hive.
func (v *view) member() string {
	m, ok := v.e().Member(v.st.shown.member)
	if !ok {
		return ""
	}
	return m.ID
}

// overall is what waits on the person, the goal, the tasks, the members, the
// checks, the changes, the files shared, and a thin timeline.
func (v *view) overall() {
	p, tx, st := v.p, v.tx, v.st
	ui.Column().Key("room-details-col").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(barHeight), s.NoShrink(true), s.Padding(0, 8, 0, 16), s.Align(s.Center)).Children(func() {
			ui.Text(tx.RoomDetails()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1))
			v.iconButton("room-details-close", kit.CloseIcon, tx.RoomDetailsClose()).OnClick(func() { st.shown.details = false })
		})
		ui.ScrollView().Key("room-details-scroll-"+v.args.BlockID).TrackScroll(&st.detailsScroll).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
			v.selectable(ui.Column().Key("text").Style(s.Width(s.Fill), s.Padding(4, 16, 20, 16), s.Gap(18))).Children(func() {
				v.waitsSection()
				v.section("goal", live.Just(tx.RoomGoal()), func() {
					v.markdown(live.Of(func() string { return keepLines(v.e().Goal, true) }), p.Text, kit.FontBody, 0)
				})
				live.From(func() string {
					if v.e().Bot != "" {
						return ""
					}
					return v.e().Home
				}, func(home string) {
					if home == "" {
						return
					}
					// Its lines have more room around them than those here.
					ui.Column().Key("sec-issue").Style(s.AlignSelf(s.Stretch), s.Margin(-6, -8)).Children(func() {
						v.ctrl.host.RenderChatTasks(v.args, home, detailsWidth-16)
					})
				})
				v.tasksSection("details")
				v.membersSection("details")
				v.checksSection()
				v.changesSection()
				v.filesSection()
				v.timeline()
			})
		})
	})
}

func (v *view) section(key string, title func() string, body func()) {
	ui.Column().Key("sec-"+key).Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text(live.Of(title)).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(v.p.Muted))
		body()
	})
}

// waits is what waits on the person, with the task conflicts to look at.
func (v *view) waits() []waitLine {
	lines := v.overviewWaiting()
	for _, t := range v.e().Tasks {
		if len(t.Conflicts) > 0 {
			lines = append(lines, waitLine{v.tx.RoomConflictFmt(v.names.quoted(t.ID), strings.Join(t.Conflicts, ", ")), func() { v.show(v.taskRecord(t)) }})
		}
	}
	return lines
}

// waitsSection is what waits on the person. A line leads to where it comes
// from.
func (v *view) waitsSection() {
	type line struct {
		text  string
		leads bool
	}
	lines := live.Of(func() []line {
		var lines []line
		for _, w := range v.waits() {
			lines = append(lines, line{w.text, w.open != nil})
		}
		return lines
	})
	live.Show(func() bool { return len(lines()) > 0 }, func() {
		v.section("waits", live.Just(v.tx.RoomWaitsTitle()), func() {
			ui.Column().Style(s.Width(s.Fill), s.Margin(-4, 0)).Children(func() {
				live.From(lines, func(lines []line) {
					for i, l := range lines {
						v.waitRow(i, l.text, l.leads)
					}
				})
			})
		})
	})
}

func (v *view) waitRow(i int, text string, leads bool) {
	p := v.p
	row := ui.ButtonBase().Key(i).Style(s.AlignSelf(s.Stretch), s.Margin(0, -rowBleed), s.Padding(5, rowBleed), s.Radius(8), s.Gap(9), s.Align(s.Center), s.Justify(s.Start)).
		Label(text).Disabled(!leads)
	kit.ApplyHoverColorTransition(row)
	row.Children(func() {
		kit.RenderStatusDot(6, kit.WaitingColor(kit.IsDark()))
		ui.Text(text).Style(s.FontSize(kit.FontBody), s.LineHeight(1.4), s.TextColor(p.Text), s.Grow(1), s.Shrink(1), s.MinWidth(0))
		if leads {
			kit.RenderDisclosureChevron(9, 1, 0, p.Tertiary)
		}
	})
	if leads {
		row.Style(kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).OnClick(func() {
			if lines := v.waits(); i < len(lines) && lines[i].open != nil {
				lines[i].open()
			}
		})
	}
}

// membersSection is who is in the hive and which agent each runs on; where
// names the place it stands in, so its buttons stay apart from the other's.
func (v *view) membersSection(where string) {
	v.section("members", live.Just(v.tx.RoomMembers()), func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(2), s.Margin(-4, 0, -6, 0)).Children(func() {
			live.Each(func() []agentproto.RoomMember { return v.e().Members }, func(m agentproto.RoomMember) string { return m.ID }, v.memberLine)
			// People join at any time until the hive ends, as from the @ card.
			live.Show(func() bool { return v.e().State != agentproto.RoomStateEnded && !v.e().Starting }, func() {
				v.addLine(where)
			})
		})
	})
}

// addLine, under the members, brings somebody new in.
func (v *view) addLine(where string) {
	kit.WhoAdd{Key: "room-invite-" + where + "-" + v.args.BlockID, Label: v.tx.RoomAddMembers(), Palette: v.p, Bleed: rowBleed}.Render().OnClick(v.bring)
}

// memberLine is who a member is and what it does. It opens the member's page.
func (v *view) memberLine(id string, now func() agentproto.RoomMember) {
	type line struct {
		name, tag, runs string
		face            kit.BotFace
		left, out       bool
	}
	live.From(func() line {
		m := now()
		l := line{name: m.Name, face: v.faceOf(m), left: m.Left, out: v.canRemove(m)}
		if id == v.e().Lead {
			l.tag = leadWords(v.tx, v.inChat())
		}
		does := v.tx.RoomMemberLeft()
		if !m.Left {
			does = v.activityOf(m).text
		}
		// Another computer comes first: it is what sets the member apart, and what
		// would be cut off at the end.
		l.runs = kit.JoinWords(m.ComputerName, agentLabel(m), does)
		return l
	}, func(l line) {
		who := kit.WhoLine{
			Key: "member-" + id, Palette: v.p, Look: kit.WhoLook{Face: &l.face}, Name: l.name, Tag: l.tag, Runs: l.runs, Faded: l.left, Bleed: rowBleed,
			Press: func() { v.seeWork(now()) },
		}
		if l.out {
			who.Out = &kit.WhoOut{Label: v.tx.RoomStartLeaveFmt(l.name), Busy: func() bool { return v.st.busy["remove-"+id] }, Run: func() { v.askRemove(now()) }}
		}
		who.Render()
	})
}

// agentLabel names a member's agent and model.
func agentLabel(m agentproto.RoomMember) string {
	name := kit.EngineName(m.Agent)
	if m.Model != "" {
		return name + " · " + m.Model
	}
	return name
}

// allChecks are the room's checks and every task's, each once.
func (v *view) allChecks() []agentproto.RoomCheck {
	seen := map[string]bool{}
	var out []agentproto.RoomCheck
	add := func(list []agentproto.RoomCheck) {
		for _, ch := range list {
			k := ch.Task + "\x00" + ch.Member + "\x00" + ch.Command + "\x00" + strconv.FormatInt(ch.AtMs, 10)
			if !seen[k] {
				seen[k] = true
				out = append(out, ch)
			}
		}
	}
	for _, t := range v.e().Tasks {
		add(t.Checks)
	}
	add(v.e().Checks)
	return out
}

func (v *view) checksSection() {
	checks := live.Memo(func() []agentproto.RoomCheck { return agentproto.LatestChecks(v.allChecks()) })
	live.Show(func() bool { return len(checks()) > 0 }, func() {
		v.section("checks", live.Just(v.tx.RoomChecks()), func() { live.From(checks, v.checkChips) })
	})
}

// filesListed is how many of the changed files show by name.
const filesListed = 12

func (v *view) changesSection() {
	p, tx, e := v.p, v.tx, v.e
	live.Show(func() bool { return e().Mode != agentproto.RoomModeEach && e().Branch != "" }, func() {
		v.section("changes", live.Just(tx.RoomChanges()), func() {
			live.From(v.changedFiles, func(files []string) {
				if len(files) == 0 {
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					for _, f := range files[:min(len(files), filesListed)] {
						ui.Text(f).Key(f).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.SingleLine(true)).TruncateMiddle()
					}
					if more := len(files) - filesListed; more > 0 {
						ui.Text(tx.RoomMoreFilesFmt(more)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
					}
				})
			})
			ui.Text(live.Of(func() string { return tx.RoomBranchFmt(e().Branch) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
			v.changeActions("details")
			v.changeNote()
		})
	})
}

// changedFiles are the files the hive's tasks changed.
func (v *view) changedFiles() []string {
	var files []string
	seen := map[string]bool{}
	for _, t := range v.e().Tasks {
		for _, f := range t.Changed {
			if !seen[f] {
				seen[f] = true
				files = append(files, f)
			}
		}
	}
	return files
}

// sentFiles are the files anybody shared, each once.
func (v *view) sentFiles() []agentproto.RoomFile {
	var files []agentproto.RoomFile
	seen := map[string]bool{}
	for _, rec := range v.e().Records {
		if rec.Say == nil {
			continue
		}
		for _, f := range rec.Say.Files {
			if !seen[f.Path] {
				seen[f.Path] = true
				files = append(files, f)
			}
		}
	}
	return files
}

func (v *view) filesSection() {
	files := live.Memo(v.sentFiles)
	live.Show(func() bool { return len(files()) > 0 }, func() {
		v.section("files", live.Just(v.tx.RoomFilesSent()), func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() { live.From(files, v.fileChips) })
		})
	})
}

// moments are the room's main moments: everything but what people said.
func (v *view) moments() []feedRow {
	st := v.st
	if rev := v.ctrl.host.Rooms().Rev(); st.timeline == nil || st.timelineRev != rev {
		out := []feedRow{}
		for _, r := range v.rows() {
			switch r.kind {
			case rowSystem, rowWarn, rowTaskDone, rowFinished:
				out = append(out, r)
			}
		}
		st.timeline, st.timelineRev = out, rev
	}
	return st.timeline
}

// momentsShown is how many of the latest moments the timeline has.
const momentsShown = 40

// moment is one in the timeline, and whether it is the first or the last.
type moment struct {
	seq, atMs   int64
	text        string
	tone        s.Color
	first, last bool
}

func (v *view) timelineOf(rows []feedRow) []moment {
	rows = rows[max(0, len(rows)-momentsShown):]
	out := make([]moment, len(rows))
	for i, r := range rows {
		m := moment{seq: r.seq, atMs: r.atMs, text: r.text, tone: v.p.Tertiary, first: i == 0, last: i == len(rows)-1}
		switch r.kind {
		case rowWarn:
			m.tone = v.p.Warning
		case rowTaskDone:
			m.text, m.tone = v.tx.RoomFinishedTaskByFmt(v.names.of(r.author), v.names.quoted(r.task)), v.p.Success
		case rowFinished:
			m.text, m.tone = v.tx.RoomFinishedTitle(), v.p.Accent
		}
		out[i] = m
	}
	return out
}

// timeline is a thin line of the room's main moments; one takes the
// conversation there.
func (v *view) timeline() {
	moments := live.Memo(func() []moment { return v.timelineOf(v.moments()) })
	live.Show(func() bool { return len(moments()) > 0 }, func() {
		v.section("timeline", live.Just(v.tx.RoomTimeline()), func() {
			ui.Column().Style(s.Width(s.Fill), s.Margin(-5, 0, 0, 0)).Children(func() {
				live.Each(moments, func(m moment) int64 { return m.seq }, func(_ int64, now func() moment) { live.From(now, v.momentRow) })
			})
		})
	})
}

func (v *view) momentRow(m moment) {
	p := v.p
	row := ui.ButtonBase().Key("moment-"+strconv.FormatInt(m.seq, 10)).Style(s.AlignSelf(s.Stretch), s.Margin(0, -rowBleed), s.Padding(0, rowBleed), s.Gap(9), s.Radius(8), s.Align(s.Start), s.Justify(s.Start), s.Hover(s.Background(p.Hover))).Label(m.text)
	kit.ApplyHoverColorTransition(row)
	row.Children(func() {
		ui.Column().Style(s.Width(9), s.NoShrink(true), s.Align(s.Center), s.Height(s.Fill)).Children(func() {
			// The line runs through the dots, from the first to the last.
			line := p.Border
			if m.first {
				line = s.Transparent
			}
			ui.Box().Style(s.Width(1), s.Height(11), s.NoShrink(true), s.Background(line))
			kit.RenderStatusDot(7, m.tone)
			if !m.last {
				ui.Box().Style(s.Width(1), s.Grow(1), s.Background(p.Border))
			}
		})
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Padding(6, 0), s.Gap(1)).Children(func() {
			ui.Text(m.text).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.45), s.TextColor(p.Text), s.Shrink(1), s.MinWidth(0))
			ui.Text(clock(m.atMs)).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(p.Tertiary))
		})
	})
	row.OnClick(func() { v.show(m.seq) })
}
