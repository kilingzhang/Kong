package room

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// seeWork shows a member's work in the panel beside the conversation.
func (v *view) seeWork(m agentproto.RoomMember) {
	v.st.shown.member, v.st.shown.details, v.st.shown.tasks = m.ID, true, false
}

// memberWork is one member's work in the group (docs/specs/hive.md 7.2):
// who it is, what it does now, its tasks, and what it said lately, with ways
// to write to it, to open its whole chat, and to take it out. The lead's says
// why it stays, and ends the hive instead.
func (v *view) memberWork(id string) {
	p, tx, st := v.p, v.tx, v.st
	member := func() agentproto.RoomMember { m, _ := v.e().Member(id); return m }
	ui.Column().Key("room-member-work-"+id).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(barHeight), s.NoShrink(true), s.Padding(0, 8, 0, 8), s.Gap(4), s.Align(s.Center)).Children(func() {
			v.iconButton("room-member-back", kit.BackIcon, tx.RoomDetails()).OnClick(func() { st.shown.member = "" })
			ui.Text(tx.RoomDetails()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			v.iconButton("room-member-close", kit.CloseIcon, tx.RoomDetailsClose()).OnClick(func() { st.shown.details, st.shown.member = false, "" })
		})
		ui.ScrollView().Key("room-member-scroll-"+v.args.BlockID).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
			v.selectable(ui.Column().Key("text").Style(s.Width(s.Fill), s.Padding(4, 16, 20, 16), s.Gap(18))).Children(func() {
				v.workHead(id)
				live.Show(func() bool { return member().Left }, func() {
					ui.Text(tx.RoomMemberLeft()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
				}, func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() { v.activityText(id) })
				})
				live.Show(func() bool { return v.endsWith(id) }, func() {
					ui.Text(tx.RoomLeadNote()).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Muted), s.MinWidth(0))
				})
				v.workActions(id, member)
				tasks := live.Of(func() []agentproto.RoomTask {
					return slices.DeleteFunc(slices.Clone(v.e().Tasks), func(t agentproto.RoomTask) bool { return t.Holder != id })
				})
				live.Show(func() bool { return len(tasks()) > 0 }, func() {
					v.section("tasks", live.Just(tx.RoomTasksTitle()), func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() { v.taskRows(tasks, "work") })
					})
				})
				v.saidSection(id)
			})
		})
	})
}

// endsWith reports that the hive ends with member id, which leads it: it stays
// until then.
func (v *view) endsWith(id string) bool {
	e := v.e()
	return id == e.Lead && e.Home != "" && !e.Starting && e.State != agentproto.RoomStateEnded
}

// workHead is who member id is.
func (v *view) workHead(id string) {
	p := v.p
	type head struct {
		m     agentproto.RoomMember
		leads bool
	}
	live.From(func() head { m, _ := v.e().Member(id); return head{m, id == v.e().Lead} }, func(h head) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			v.face(h.m, 36)
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(h.m.Name).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
					if h.leads {
						kit.RenderWhoTag(p, leadWords(v.tx, v.inChat()))
					}
				})
				ui.Text(kit.JoinWords(agentLabel(h.m), h.m.ComputerName)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
	})
}

// workActions are what the person can do with member id.
func (v *view) workActions(id string, member func() agentproto.RoomMember) {
	p, tx, st, name := v.p, v.tx, v.st, member().Name
	button := func(key, label string, run func()) ui.Element {
		return kit.SettingsButton("room-member-"+key+"-"+v.args.BlockID, p, label).OnClick(run)
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
		live.Show(func() bool { return !member().Left && v.e().State != agentproto.RoomStateEnded }, func() {
			button("msg", tx.RoomMessageFmt(name), func() { v.talkTo(member()) })
		})
		button("chat", tx.RoomOpenFullChat(), func() { v.ctrl.host.OpenSession(member().SessionID) })
		live.Show(func() bool { return v.canRemove(member()) }, func() {
			button("out", tx.RoomRemoveMember(), func() { v.askRemove(member()) }).Disabled(live.Of(func() bool { return st.busy["remove-"+id] }))
		})
		live.Show(func() bool { return v.endsWith(id) }, func() {
			button("end", tx.RoomEnd(), func() { st.confirmEnd = true })
		})
	})
}

// word is something a member said in the hive, conclusions included.
type word struct {
	seq, atMs  int64
	text       string
	conclusion bool
}

// saidBy is what member id said lately.
func (v *view) saidBy(id string) []word {
	var said []word
	for _, rec := range slices.Backward(v.e().Records) {
		if len(said) == 6 {
			break
		}
		w := word{seq: rec.Seq, atMs: rec.AtMs}
		switch {
		case rec.Author != id:
			continue
		case rec.Kind == agentproto.RoomRecordSay && rec.Say != nil:
			w.text = rec.Say.Text
		case rec.Kind == agentproto.RoomRecordFinished && rec.Finished != nil:
			w.text, w.conclusion = rec.Finished.Conclusion, true
		}
		if strings.TrimSpace(w.text) != "" {
			said = append(said, w)
		}
	}
	slices.Reverse(said)
	return said
}

func (v *view) saidSection(id string) {
	said := live.Memo(func() []word { return v.saidBy(id) })
	live.Show(func() bool { return len(said()) > 0 }, func() {
		v.section("said", live.Just(v.tx.RoomMemberSaid()), func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				live.Each(said, func(w word) int64 { return w.seq }, func(seq int64, now func() word) {
					w := now()
					ui.Column().Key(seq).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						when := clock(w.atMs)
						if w.conclusion {
							when += " · " + v.tx.RoomConclusion()
						}
						ui.Text(when).Style(s.FontSize(kit.FontCaption), s.TextColor(v.p.Tertiary))
						v.markdown(live.Just(w.text), v.p.Text, kit.FontBody, 4)
					})
				})
			})
		})
	})
}
