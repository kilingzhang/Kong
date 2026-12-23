package room

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// details is the panel on the right (docs/specs/hive.md 7.2): a summary
// worked out from the records, the goal, the members, the checks, the
// changes, the files shared, and a thin timeline.
func (v *view) details(c *ui.Context) {
	p, tx, st := v.p, v.tx, v.st
	if m, ok := v.e.Member(st.shown.member); ok {
		v.memberWork(c, m)
		return
	}
	ui.Column(c.Key("room-details-col")).Fill().MinHeight(0).Children(func() {
		ui.Row(c).FillWidth().Height(40).Shrink(0).Padding(0, 8, 0, 16).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.RoomDetails()).FontSize(13).FontWeight(600).TextColor(p.Text).Grow(1)
			close := v.iconButton(c, "room-details-close", kit.CloseIcon, tx.RoomDetailsClose(), false)
			close.OnClick(func() { st.shown.details = false })
		})
		ui.Scroll(c.Key("room-details-scroll-" + v.args.BlockID)).Grow(1).FillWidth().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(4, 16, 20, 16).Gap(18).Children(func() {
				v.summary(c)
				v.section(c, tx.RoomGoal(), func() { v.markdown(c, v.e.Goal, p.Text, 13, 0) })
				v.membersSection(c)
				v.checksSection(c)
				v.changesSection(c)
				v.filesSection(c)
				v.timeline(c)
			})
		})
	})
}

func (v *view) section(c *ui.Context, title string, body func()) {
	p := v.p
	ui.Column(c.Key("sec-" + title)).FillWidth().Gap(8).Children(func() {
		ui.Text(c, title).FontSize(11.5).FontWeight(600).TextColor(p.Muted)
		body()
	})
}

// summaryLines say, without a model, what is done, what is stuck and where,
// and what waits on the person.
func (v *view) summaryLines() []string {
	tx, e := v.tx, v.e
	var out []string
	if n := len(e.Tasks); n > 0 {
		out = append(out, tx.RoomSummaryTasksFmt(strconv.Itoa(e.DoneCount()), strconv.Itoa(n)))
	}
	asking, waiting, conflicts := 0, 0, 0
	for _, t := range e.Tasks {
		switch {
		case t.State == agentproto.RoomTaskAsking:
			asking++
		case t.Waiting && t.State == agentproto.RoomTaskOpen:
			waiting++
		}
		if len(t.Conflicts) > 0 {
			conflicts++
		}
	}
	if asking > 0 {
		out = append(out, tx.RoomSummaryAskingFmt(asking))
	}
	if waiting > 0 {
		out = append(out, tx.RoomSummaryWaitingFmt(waiting))
	}
	if conflicts > 0 {
		out = append(out, tx.RoomSummaryConflictsFmt(conflicts))
	}
	for _, m := range e.Members {
		if !m.Left && m.Trouble != "" {
			out = append(out, tx.RoomMemberStoppedFmt(m.Name, m.Trouble))
		}
	}
	failed := 0
	for _, ch := range e.Checks {
		if !ch.Passed {
			failed++
		}
	}
	if failed > 0 {
		out = append(out, tx.RoomSummaryFailedChecksFmt(failed))
	}
	switch e.State {
	case agentproto.RoomStateReviewing:
		if m, ok := e.Member(e.Reviewer); ok {
			out = append(out, tx.RoomReviewFmt(m.Name))
		}
	case agentproto.RoomStateFinished:
		out = append(out, tx.RoomSummaryFinished())
	case agentproto.RoomStateEnded:
		out = append(out, tx.RoomEndedLine())
	}
	return out
}

func (v *view) summary(c *ui.Context) {
	p := v.p
	lines := v.summaryLines()
	if len(lines) == 0 {
		return
	}
	v.section(c, v.tx.RoomSummary(), func() {
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			for i, line := range lines {
				ui.Row(c.Key(i)).FillWidth().Gap(7).AlignItems(ui.Start).Children(func() {
					ui.Box(c).Size(4, 4).Radius(2).Background(p.Tertiary).Margin(7, 0, 0, 0).Shrink(0)
					ui.Text(c, line).FontSize(12.5).LineHeight(1.4).TextColor(p.Text).Shrink(1).MinWidth(0)
				})
			}
		})
	})
}

func (v *view) membersSection(c *ui.Context) {
	p, tx, e := v.p, v.tx, v.e
	v.section(c, tx.RoomMembers(), func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			for _, m := range e.Members {
				v.memberLine(c, m)
			}
		})
		// People join at any time until the hive ends, as from the @ card.
		if e.State != agentproto.RoomStateEnded {
			kit.SettingsButton(c, "room-invite-"+v.args.BlockID, p, tx.RoomAddMembers()).AlignSelf(ui.Start).OnClick(func() {
				v.ctrl.OpenInvite(e.Key)
			})
		}
	})
}

func (v *view) memberLine(c *ui.Context, m agentproto.RoomMember) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	row := ui.ButtonBase(c.Key("member-"+m.ID)).FillWidth().MinHeight(40).Padding(4, 6).Radius(8).Gap(9).AlignItems(ui.Center).
		Label(m.Name).Role(ui.RolePopUpButton)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, row)
	if m.Left {
		row.Opacity(.55)
	}
	row.Children(func() {
		v.avatar(c, m, 26, false)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, m.Name).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				if m.ID == e.Lead {
					v.leadTag(c)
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
	v.ctrl.host.AttachMenu(c, p, row, "room-member-menu-"+m.ID, m.Name, func() []kit.ActionSheetItem {
		items := v.memberActions(m)
		// The lead is the chat the group lives in: it stays until the group ends.
		if m.Left || !e.Live() || (m.ID == e.Lead && e.Home != "") {
			return items
		}
		items = append(items, kit.ActionSheetItem{Separator: true}, kit.ActionSheetItem{Label: tx.RoomRemoveMember(), Destructive: true, Run: func() {
			key := "remove-" + m.ID
			st.busy[key] = true
			v.ctrl.host.Rooms().Remove(e.Key, m.ID, func(err error) {
				delete(st.busy, key)
				v.ctrl.fail(tx, err)
			})
		}})
		return items
	})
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
	checks := v.allChecks()
	if len(checks) == 0 {
		return
	}
	v.section(c, v.tx.RoomChecks(), func() { v.checkChips(c, checks) })
}

func (v *view) changesSection(c *ui.Context) {
	p, tx, e := v.p, v.tx, v.e
	if e.Mode == agentproto.RoomModeEach || e.Branch == "" {
		return
	}
	v.section(c, tx.RoomChanges(), func() {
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
	v.section(c, v.tx.RoomFilesShared(), func() {
		ui.Column(c).FillWidth().Children(func() { v.fileChips(c, files) })
	})
}

// moments are the room's main moments, from every record: what the
// conversation folds away is still in the timeline.
func (v *view) moments() []feedRow {
	st := v.st
	if rev := v.ctrl.host.Rooms().Rev(); st.timeline == nil || st.timelineRev != rev {
		out := []feedRow{}
		for _, r := range buildChatFeed(v.e, v.tx, v.fromChat()) {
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
	v.section(c, tx.RoomTimeline(), func() {
		ui.Column(c).FillWidth().Children(func() {
			for i, m := range list {
				text, tone := m.text, p.Tertiary
				switch m.kind {
				case rowWarn:
					tone = p.Warning
				case rowTaskDone:
					text, tone = tx.RoomFinishedTaskByFmt(v.names.of(m.author), v.names.task(m.task)), p.Success
				case rowFinished:
					text, tone = tx.RoomFinishedTitle(), p.Accent
				}
				row := ui.ButtonBase(c.Key("moment-" + strconv.FormatInt(m.seq, 10))).FillWidth().Gap(8).Radius(6).AlignItems(ui.Start).Justify(ui.Start).Label(text)
				if kit.TouchHover(c, row) {
					row.Background(p.Hover)
				}
				row.Children(func() {
					ui.Column(c).Width(9).Shrink(0).AlignItems(ui.Center).FillHeight().Children(func() {
						ui.Box(c).Size(7, 7).Radius(4).Background(tone).Margin(5, 0, 0, 0)
						if i < len(list)-1 {
							ui.Box(c).Width(1).Grow(1).MinHeight(8).Background(p.Border)
						}
					})
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Padding(0, 0, 8, 0).Children(func() {
						ui.Text(c, text).FontSize(12).TextColor(p.Text).Shrink(1).MinWidth(0)
						ui.Text(c, clock(m.atMs)).FontSize(10.5).TextColor(p.Tertiary)
					})
				})
				seq := m.seq
				row.OnClick(func() { v.show(seq) })
			}
		})
	})
}
