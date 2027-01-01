package room

import (
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// memberActions are what the person can do with a member from the room:
// write to it, see its work, open its whole chat, or take it out.
func (v *view) memberActions(m agentproto.RoomMember) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	if !m.Left && v.e().State != agentproto.RoomStateEnded {
		items = append(items, kit.ActionSheetItem{Label: v.tx.RoomTalkTo(), Run: func() { v.talkTo(m) }})
	}
	items = append(items, kit.ActionSheetItem{Label: v.tx.RoomCardSeeWork(), Run: func() { v.seeWork(m) }})
	items = append(items, kit.ActionSheetItem{Label: v.tx.RoomOpenFullChat(), Run: func() { v.ctrl.host.OpenSession(m.SessionID) }})
	if v.canRemove(m) {
		items = append(items, kit.ActionSheetItem{Separator: true}, kit.ActionSheetItem{Label: v.tx.RoomRemoveMember(), Destructive: true, Run: func() { v.askRemove(m) }})
	}
	return items
}

// canRemove reports whether the person can take m out. The lead is the chat
// the hive lives in: it stays until the hive ends.
func (v *view) canRemove(m agentproto.RoomMember) bool {
	return !m.Left && !v.e().Starting && v.e().State != agentproto.RoomStateEnded && (m.ID != v.e().Lead || v.e().Home == "")
}

// inChat reports a hive that lives in a chat, which its lead is. A Bot's hive
// lives in none.
func (v *view) inChat() bool { return v.e().Bot == "" }

// lastHelper reports that m is the only one beside the lead: a chat alone is no
// hive, so taking m out ends the hive.
func (v *view) lastHelper(m agentproto.RoomMember) bool {
	return v.e().Home != "" && m.ID != v.e().Lead && len(v.activeMembers()) == 2
}

// unmerged are the files of finished work that would stay behind on the hive's
// branch once m, its last helper, is taken out.
func (v *view) unmerged(m agentproto.RoomMember) []string {
	if !v.lastHelper(m) || v.e().BaseBranch == "" {
		return nil
	}
	return v.e().FilesToBring()
}

// askRemove takes m out, and asks first when that stops it in its work, or
// leaves finished work behind.
func (v *view) askRemove(m agentproto.RoomMember) {
	if _, holds := v.heldTask(m.ID); holds || v.memberBusy(m) || len(v.unmerged(m)) > 0 {
		v.st.shown.tasks = false
		v.st.confirmRemove = removing{open: true, member: m.ID}
		return
	}
	v.remove(m)
}

// remove takes m out. After the last helper its chat goes on as it was before.
func (v *view) remove(m agentproto.RoomMember) {
	st, tx, key, last := v.st, v.tx, "remove-"+m.ID, v.lastHelper(m)
	if st.busy[key] {
		return
	}
	st.busy[key] = true
	v.ctrl.host.Rooms().Remove(v.e().Key, m.ID, func(err error) {
		delete(st.busy, key)
		st.confirmRemove.open = false
		if err != nil {
			v.ctrl.fail(tx, err)
			return
		}
		if last {
			v.ctrl.host.MarkRead(m.SessionID)
			v.backToChat()
		}
	})
}

// mergeAndRemove brings the finished work into the person's branch, then takes
// m out. Work that does not go in keeps m where it is, and the question open.
func (v *view) mergeAndRemove(m agentproto.RoomMember) {
	st, tx, key := v.st, v.tx, "remove-"+m.ID
	if st.busy[key] {
		return
	}
	st.busy[key], st.confirmRemove.problem = true, ""
	v.bringIn(func(err error) {
		delete(st.busy, key)
		switch {
		case err != nil:
			v.ctrl.fail(tx, err)
		case st.bringConflict != "":
			st.confirmRemove.problem = st.bringConflict
		default:
			v.remove(m)
		}
	})
}

// confirmRemove asks before a member at work, or the last helper with work that
// is not merged yet, is taken out.
func (v *view) confirmRemove() {
	st := v.st
	v.ctrl.confirm(v.p, v.tx, "room-remove-"+v.args.BlockID, &st.confirmRemove.open, func() confirmSpec {
		if m, ok := v.e().Member(st.confirmRemove.member); ok && !m.Left {
			st.confirmRemove.asked = v.removal(m)
		}
		return st.confirmRemove.asked
	})
}

// removal is the question whether to take m out.
func (v *view) removal(m agentproto.RoomMember) confirmSpec {
	tx, base, last, files := v.tx, v.e().BaseBranch, v.lastHelper(m), v.unmerged(m)
	q := confirmSpec{
		title: tx.RoomRemoveTitleFmt(m.Name), ok: tx.RoomRemoveMember(), danger: true, run: func() { v.remove(m) },
		busy: v.st.busy["remove-"+m.ID], problem: v.st.confirmRemove.problem,
	}
	if last {
		q.title = tx.RoomRemoveLastTitleFmt(m.Name)
	}
	if len(files) > 0 {
		q.other, q.runOther = tx.RoomRemoveUnmerged(), q.run
		q.ok, q.danger, q.run = tx.RoomRemoveMergeFmt(base), false, func() { v.mergeAndRemove(m) }
		if utf8.RuneCountInString(base) > 12 {
			q.ok = tx.RoomRemoveMerge()
		}
	}
	var desc []string
	switch task, holds := v.heldTask(m.ID); {
	case holds && !last:
		desc = append(desc, tx.RoomRemoveTaskFmt(m.Name, task.Title))
	case holds || v.memberBusy(m) || len(files) == 0:
		desc = append(desc, tx.RoomRemoveBusyFmt(m.Name))
	}
	if len(files) > 0 {
		desc = append(desc, tx.RoomRemoveLastUnmergedFmt(len(files), base))
	}
	q.desc = strings.Join(desc, "\n")
	return q
}

// memberButton wraps a member's character or name in the menu of what to do with it.
func (v *view) memberButton(key, id, name string, body func()) ui.Element {
	btn := ui.ButtonBase().Key(key).Style(s.NoShrink(true), s.Radius(7), s.Align(s.Center), kit.Hovered(s.Opacity(.8))).Label(v.tx.RoomMemberOptionsFmt(name))
	btn.Children(body)
	v.ctrl.host.AttachMenu(v.p, btn, "room-member-is-"+key+"-"+v.args.BlockID, name, func() []kit.ActionSheetItem {
		m, _ := v.e().Member(id)
		return v.memberActions(m)
	})
	return btn
}
