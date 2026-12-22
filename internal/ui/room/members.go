package room

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// memberActions are what the person can do with a member from the room:
// write to it, see its work, or open its whole chat.
func (v *view) memberActions(m agentproto.RoomMember) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	if !m.Left && v.e.State != agentproto.RoomStateEnded {
		items = append(items, kit.ActionSheetItem{Label: v.tx.RoomTalkTo(), Run: func() { v.talkTo(m) }})
	}
	items = append(items, kit.ActionSheetItem{Label: v.tx.RoomCardSeeWork(), Run: func() { v.seeWork(m) }})
	return append(items, kit.ActionSheetItem{Label: v.tx.RoomOpenFullChat(), Run: func() { v.ctrl.host.OpenSession(m.SessionID) }})
}

// memberButton wraps a member's logo or name in the menu of what to do with it.
func (v *view) memberButton(c *ui.Context, key string, m agentproto.RoomMember, body func()) ui.Element {
	label := v.tx.RoomMemberOptionsFmt(m.Name)
	btn := ui.ButtonBase(c.Key(key)).Shrink(0).Radius(7).AlignItems(ui.Center).Label(label)
	if kit.TouchHover(c, btn) {
		btn.Background(v.p.Hover)
	}
	btn.Children(body)
	v.ctrl.host.AttachMenu(c, v.p, btn, "room-member-is-"+key+"-"+v.args.BlockID, m.Name, func() []kit.ActionSheetItem {
		return v.memberActions(m)
	})
	return btn
}
