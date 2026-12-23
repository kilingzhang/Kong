package room

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// details is the panel on the right (docs/specs/hive.md 7.2): what waits on the
// person, the goal, the tasks, the members, the checks, the changes, the files
// shared, and a thin timeline.
func (v *view) details(c *ui.Context) {
	p, tx, st := v.p, v.tx, v.st
	if m, ok := v.e.Member(st.shown.member); ok {
		v.memberWork(c, m)
		return
	}
	ui.Column(c.Key("room-details-col")).Fill().MinHeight(0).Children(func() {
		ui.Row(c).FillWidth().Height(barHeight).Shrink(0).Padding(0, 8, 0, 16).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.RoomDetails()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1)
			close := v.iconButton(c, "room-details-close", kit.CloseIcon, tx.RoomDetailsClose(), false)
			close.OnClick(func() { st.shown.details = false })
		})
		ui.Scroll(c.Key("room-details-scroll-" + v.args.BlockID)).Grow(1).FillWidth().MinHeight(0).Children(func() {
			v.selectable(c, ui.Column(c.Key("text")).FillWidth().Padding(4, 16, 20, 16).Gap(18)).Children(func() {
				v.waitsSection(c)
				v.section(c, "goal", tx.RoomGoal(), func() { v.markdown(c, keepLines(v.e.Goal, true), p.Text, kit.FontBody, 0) })
				v.tasksSection(c, "details")
				v.membersSection(c, "details")
				v.checksSection(c)
				v.changesSection(c)
				v.filesSection(c)
				v.timeline(c)
			})
		})
	})
}

func (v *view) section(c *ui.Context, key, title string, body func()) {
	p := v.p
	ui.Column(c.Key("sec-" + key)).FillWidth().Gap(8).Children(func() {
		ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Muted)
		body()
	})
}

// waitsSection is what waits on the person, with the task conflicts to look
// at. A line leads to where it comes from.
func (v *view) waitsSection(c *ui.Context) {
	p, tx := v.p, v.tx
	lines := v.overviewWaiting()
	for _, t := range v.e.Tasks {
		if len(t.Conflicts) > 0 {
			lines = append(lines, waitLine{tx.RoomConflictFmt(v.names.quoted(t.ID), strings.Join(t.Conflicts, ", ")), func() { v.show(v.taskRecord(t)) }})
		}
	}
	if len(lines) == 0 {
		return
	}
	v.section(c, "waits", tx.RoomWaitsTitle(), func() {
		ui.Column(c).FillWidth().Margin(-4, 0).Children(func() {
			for i, line := range lines {
				row := ui.ButtonBase(c.Key(i)).AlignSelf(ui.Stretch).Margin(0, -rowBleed).Padding(5, rowBleed).Radius(8).Gap(9).AlignItems(ui.Center).Justify(ui.Start).
					Label(line.text).Disabled(line.open == nil)
				switch {
				case line.open == nil:
				case row.Pressed():
					row.Background(p.Pressed)
				case kit.TouchHover(c, row):
					row.Background(p.Hover)
				}
				kit.ApplyHoverColorTransition(c, row)
				row.Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(p.Accent)
					ui.Text(c, line.text).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Text).Grow(1).Shrink(1).MinWidth(0)
					if line.open != nil {
						kit.RenderDisclosureChevron(c, 9, 1, 0, p.Tertiary)
					}
				})
				if line.open != nil {
					row.OnClick(line.open)
				}
			}
		})
	})
}

// membersSection is who is in the hive and which agent each runs on; where
// names the place it stands in, so its buttons stay apart from the other's.
func (v *view) membersSection(c *ui.Context, where string) {
	tx, e := v.tx, v.e
	v.section(c, "members", tx.RoomMembers(), func() {
		ui.Column(c).FillWidth().Gap(2).Margin(-4, 0, -6, 0).Children(func() {
			for _, m := range e.Members {
				v.memberLine(c, m)
			}
			// People join at any time until the hive ends, as from the @ card.
			if e.State != agentproto.RoomStateEnded && !e.Starting {
				v.addLine(c, where)
			}
		})
	})
}

// addLine, under the members, brings somebody new in.
func (v *view) addLine(c *ui.Context, where string) {
	p, label := v.p, v.tx.RoomAddMembers()
	row := ui.ButtonBase(c.Key("room-invite-"+where+"-"+v.args.BlockID)).AlignSelf(ui.Stretch).MinHeight(40).Margin(0, -rowBleed).Padding(5, rowBleed).Radius(9).Gap(9).
		AlignItems(ui.Center).Justify(ui.Start).Label(label)
	tone := p.Muted
	switch {
	case row.Pressed():
		row.Background(p.Pressed)
		tone = p.Text
	case kit.TouchHover(c, row):
		row.Background(p.Hover)
		tone = p.Text
	}
	kit.ApplyHoverColorTransition(c, row)
	row.Children(func() {
		ui.Box(c).Size(28, 28).Radius(kit.BotPictureRadius(28)).Center().Shrink(0).Background(p.Text.Alpha(.055)).Children(func() { kit.NewTabIcon.View(c, 12, tone) })
		ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine()
	})
	row.OnClick(v.bring)
}

func (v *view) memberLine(c *ui.Context, m agentproto.RoomMember) {
	p, tx := v.p, v.tx
	whole := ui.Row(c.Key("member-"+m.ID)).AlignSelf(ui.Stretch).Margin(0, -rowBleed).Radius(9).AlignItems(ui.Center)
	if kit.TouchHover(c, whole) {
		whole.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, whole)
	if m.Left {
		whole.Opacity(.55)
	}
	whole.Children(func() {
		v.memberRow(c, m)
		if v.canRemove(m) {
			removeButton(c, p, "member-out", tx.RoomStartLeaveFmt(m.Name)).Margin(0, rowBleed, 0, 0).Disabled(v.st.busy["remove-"+m.ID]).
				OnClick(func() { v.askRemove(m) })
		}
	})
}

// memberRow is who a member is and what it does. It opens the member's page.
func (v *view) memberRow(c *ui.Context, m agentproto.RoomMember) {
	p, tx, e := v.p, v.tx, v.e
	row := ui.ButtonBase(c.Key("member-who")).Grow(1).Shrink(1).MinWidth(0).MinHeight(40).Padding(5, rowBleed).Radius(9).Gap(9).AlignItems(ui.Center).
		Label(m.Name)
	if row.Pressed() {
		row.Background(p.Pressed)
	}
	row.Children(func() {
		v.face(c, m, 28)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, m.Name).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if m.ID == e.Lead {
					leadTag(c, p, tx, v.inChat())
				}
			})
			sub := []string{agentLabel(m)}
			if m.ComputerName != "" {
				sub = append(sub, m.ComputerName)
			}
			if m.Left {
				sub = append(sub, tx.RoomMemberLeft())
			} else {
				sub = append(sub, v.activityOf(m).text)
			}
			ui.Text(c, strings.Join(sub, " · ")).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
	})
	row.OnClick(func() { v.seeWork(m) })
}

// agentLabel names a member's agent and model.
func agentLabel(m agentproto.RoomMember) string {
	name := engineName(m.Agent)
	if m.Model != "" {
		return name + " · " + m.Model
	}
	return name
}

// engineName is an agent's product name.
func engineName(engine string) string {
	switch agentproto.NormalizeEngine(engine) {
	case agentproto.EngineClaude:
		return "Claude"
	case agentproto.EngineCodex:
		return "Codex"
	case agentproto.EngineAntigravity:
		return "Antigravity"
	case agentproto.EngineOpenCode:
		return "OpenCode"
	case agentproto.EnginePi:
		return "Pi"
	case agentproto.EngineGrok:
		return "Grok"
	case agentproto.EngineKimi:
		return "Kimi"
	case agentproto.EngineCursor:
		return "Cursor"
	}
	return engine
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
	for _, t := range v.e.Tasks {
		add(t.Checks)
	}
	add(v.e.Checks)
	return out
}

func (v *view) checksSection(c *ui.Context) {
	checks := agentproto.LatestChecks(v.allChecks())
	if len(checks) == 0 {
		return
	}
	v.section(c, "checks", v.tx.RoomChecks(), func() { v.checkChips(c, checks) })
}

func (v *view) changesSection(c *ui.Context) {
	p, tx, e := v.p, v.tx, v.e
	if e.Mode == agentproto.RoomModeEach || e.Branch == "" {
		return
	}
	v.section(c, "changes", tx.RoomChanges(), func() {
		files := v.changedFiles()
		if len(files) > 0 {
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				for i, f := range files {
					if i == 12 {
						ui.Text(c, tx.RoomMoreFilesFmt(len(files)-12)).FontSize(kit.FontLabel).TextColor(p.Muted)
						break
					}
					ui.Text(c.Key(f), f).FontSize(kit.FontLabel).TextColor(p.Text).SingleLine().TruncateMiddle()
				}
			})
		}
		ui.Text(c, tx.RoomBranchFmt(e.Branch)).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
		v.changeActions(c, "details")
		v.changeNote(c)
	})
}

// changedFiles are the files the hive's tasks changed.
func (v *view) changedFiles() []string {
	var files []string
	seen := map[string]bool{}
	for _, t := range v.e.Tasks {
		for _, f := range t.Changed {
			if !seen[f] {
				seen[f] = true
				files = append(files, f)
			}
		}
	}
	return files
}

func (v *view) filesSection(c *ui.Context) {
	var files []agentproto.RoomFile
	seen := map[string]bool{}
	for _, rec := range v.e.Records {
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
	if len(files) == 0 {
		return
	}
	v.section(c, "files", v.tx.RoomFilesSent(), func() {
		ui.Column(c).FillWidth().Children(func() { v.fileChips(c, files) })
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

// timeline is a thin line of the room's main moments; one takes the
// conversation there.
func (v *view) timeline(c *ui.Context) {
	p, tx := v.p, v.tx
	list := v.moments()
	if len(list) == 0 {
		return
	}
	if len(list) > 40 {
		list = list[len(list)-40:]
	}
	v.section(c, "timeline", tx.RoomTimeline(), func() {
		ui.Column(c).FillWidth().Margin(-5, 0, 0, 0).Children(func() {
			for i, m := range list {
				text, tone := m.text, p.Tertiary
				switch m.kind {
				case rowWarn:
					tone = p.Warning
				case rowTaskDone:
					text, tone = tx.RoomFinishedTaskByFmt(v.names.of(m.author), v.names.quoted(m.task)), p.Success
				case rowFinished:
					text, tone = tx.RoomFinishedTitle(), p.Accent
				}
				row := ui.ButtonBase(c.Key("moment-"+strconv.FormatInt(m.seq, 10))).AlignSelf(ui.Stretch).Margin(0, -rowBleed).Padding(0, rowBleed).Gap(9).Radius(8).AlignItems(ui.Start).Justify(ui.Start).Label(text)
				if kit.TouchHover(c, row) {
					row.Background(p.Hover)
				}
				kit.ApplyHoverColorTransition(c, row)
				row.Children(func() {
					ui.Column(c).Width(9).Shrink(0).AlignItems(ui.Center).FillHeight().Children(func() {
						// The line runs through the dots, from the first to the last.
						line := p.Border
						if i == 0 {
							line = ui.Transparent
						}
						ui.Box(c).Size(1, 11).Shrink(0).Background(line)
						ui.Box(c).Size(7, 7).Radius(4).Shrink(0).Background(tone)
						if i < len(list)-1 {
							ui.Box(c).Width(1).Grow(1).Background(p.Border)
						}
					})
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Padding(6, 0).Gap(1).Children(func() {
						ui.Text(c, text).FontSize(kit.FontLabel).LineHeight(1.45).TextColor(p.Text).Shrink(1).MinWidth(0)
						ui.Text(c, clock(m.atMs)).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(p.Tertiary)
					})
				})
				seq := m.seq
				row.OnClick(func() { v.show(seq) })
			}
		})
	})
}
