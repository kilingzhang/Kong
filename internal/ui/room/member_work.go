package room

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// seeWork shows a member's work in the panel beside the conversation.
func (v *view) seeWork(m agentproto.RoomMember) {
	v.st.shown.member, v.st.shown.details, v.st.shown.tasks = m.ID, true, false
}

// memberWork is one member's work in the group (docs/specs/hive.md 7.2):
// who it is, what it does now, its tasks, and what it said lately, with ways
// to write to it, to open its whole chat, and to take it out. The lead's says
// why it stays, and ends the hive instead.
func (v *view) memberWork(c *ui.Context, m agentproto.RoomMember) {
	p, tx, st, e := v.p, v.tx, v.st, v.e
	ends := m.ID == e.Lead && e.Home != "" && !e.Starting && e.State != agentproto.RoomStateEnded
	ui.Column(c.Key("room-member-work-" + m.ID)).Fill().MinHeight(0).Children(func() {
		ui.Row(c).FillWidth().Height(barHeight).Shrink(0).Padding(0, 8, 0, 8).Gap(4).AlignItems(ui.Center).Children(func() {
			back := v.iconButton(c, "room-member-back", kit.BackIcon, tx.RoomDetails(), false)
			back.OnClick(func() { st.shown.member = "" })
			ui.Text(c, tx.RoomDetails()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine().Grow(1).MinWidth(0)
			close := v.iconButton(c, "room-member-close", kit.CloseIcon, tx.RoomDetailsClose(), false)
			close.OnClick(func() { st.shown.details, st.shown.member = false, "" })
		})
		ui.Scroll(c.Key("room-member-scroll-" + v.args.BlockID)).Grow(1).FillWidth().MinHeight(0).Children(func() {
			v.selectable(c, ui.Column(c.Key("text")).FillWidth().Padding(4, 16, 20, 16).Gap(18)).Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					v.face(c, m, 36)
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, m.Name).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
							if m.ID == e.Lead {
								kit.RenderWhoTag(c, p, leadWords(tx, v.inChat()))
							}
						})
						sub := []string{agentLabel(m)}
						if m.ComputerName != "" {
							sub = append(sub, m.ComputerName)
						}
						ui.Text(c, strings.Join(sub, " · ")).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
					})
				})
				if m.Left {
					ui.Text(c, tx.RoomMemberLeft()).FontSize(kit.FontBody).TextColor(p.Muted)
				} else {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						v.activityText(c, v.activityOf(m), true)
					})
				}
				if ends {
					ui.Text(c, tx.RoomLeadNote()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).MinWidth(0)
				}
				ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
					if !m.Left && e.State != agentproto.RoomStateEnded {
						kit.SettingsButton(c, "room-member-msg-"+v.args.BlockID, p, tx.RoomMessageFmt(m.Name)).OnClick(func() { v.talkTo(m) })
					}
					kit.SettingsButton(c, "room-member-chat-"+v.args.BlockID, p, tx.RoomOpenFullChat()).OnClick(func() {
						v.ctrl.host.OpenSession(m.SessionID)
					})
					if v.canRemove(m) {
						kit.SettingsButton(c, "room-member-out-"+v.args.BlockID, p, tx.RoomRemoveMember()).Disabled(st.busy["remove-"+m.ID]).OnClick(func() { v.askRemove(m) })
					}
					if ends {
						kit.SettingsButton(c, "room-member-end-"+v.args.BlockID, p, tx.RoomEnd()).OnClick(func() { st.confirmEnd = true })
					}
				})
				var tasks []agentproto.RoomTask
				for _, t := range e.Tasks {
					if t.Holder == m.ID {
						tasks = append(tasks, t)
					}
				}
				if len(tasks) > 0 {
					v.section(c, "tasks", tx.RoomTasksTitle(), func() {
						ui.Column(c).FillWidth().Gap(2).Children(func() {
							for _, t := range tasks {
								v.taskRow(c, t, "work")
							}
						})
					})
				}
				// What it said in the hive, its conclusions included.
				type word struct {
					seq, atMs  int64
					text       string
					conclusion bool
				}
				var said []word
				for _, rec := range e.Records {
					if rec.Author != m.ID {
						continue
					}
					switch {
					case rec.Kind == agentproto.RoomRecordSay && rec.Say != nil && strings.TrimSpace(rec.Say.Text) != "":
						said = append(said, word{seq: rec.Seq, atMs: rec.AtMs, text: rec.Say.Text})
					case rec.Kind == agentproto.RoomRecordFinished && rec.Finished != nil && strings.TrimSpace(rec.Finished.Conclusion) != "":
						said = append(said, word{seq: rec.Seq, atMs: rec.AtMs, text: rec.Finished.Conclusion, conclusion: true})
					}
				}
				if len(said) > 0 {
					said = said[max(0, len(said)-6):]
					v.section(c, "said", tx.RoomMemberSaid(), func() {
						ui.Column(c).FillWidth().Gap(10).Children(func() {
							for _, r := range said {
								ui.Column(c.Key(r.seq)).FillWidth().Gap(2).Children(func() {
									when := clock(r.atMs)
									if r.conclusion {
										when += " · " + tx.RoomConclusion()
									}
									ui.Text(c, when).FontSize(kit.FontCaption).TextColor(p.Tertiary)
									v.markdown(c, r.text, p.Text, kit.FontBody, 4)
								})
							}
						})
					})
				}
			})
		})
	})
}
