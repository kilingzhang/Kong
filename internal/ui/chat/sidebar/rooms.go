package sidebar

import (
	"cmp"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RoomRow is a room as the sidebar shows it: the row of the chat it lives
// in, with its members inside it rather than under it (docs/specs/hive.md
// 7.3).
type RoomRow struct {
	// Key is the room's id in the app; Home is the session of the chat the
	// room lives in, whose row stands for the room.
	Key       string
	Home      string
	Title     string
	ProjectID string
	State     string
	// Looks are the characters of the members still in the room.
	Looks []agentproto.BotAvatar
	Busy  bool
	// BusySinceMs is when the member longest at work started its turn, and
	// ChangedMs when anything last happened in the room.
	BusySinceMs int64
	ChangedMs   int64
	Done, Total int
	Waiting     int
	// Status says in a few words how the room is doing, for the row's
	// second line.
	Status string
}

// noteRooms notes which chats a room lives in, so that their rows stand for it.
// An ended group hands its chat back: the row is the chat's own.
func (ctl *Controller) noteRooms() {
	rooms := make(map[string]RoomRow)
	for _, r := range ctl.h.SidebarRooms() {
		if r.State != agentproto.RoomStateEnded {
			rooms[r.Home] = r
		}
	}
	ctl.rooms = rooms
}

// roomRow is the room a sidebar row stands for, if it stands for one.
func (ctl *Controller) roomRow(id string) (RoomRow, bool) {
	r, ok := ctl.rooms[id]
	return r, ok
}

// hiveRow draws the chat a group lives in: the group's picture, the chat's
// title, and how the group is doing. Its right end is that of any chat's row. A
// click opens the group.
func (d *pen) hiveRow(id string, sp rowSpec, now func() *agentproto.Session) {
	room := live.Memo(func() RoomRow { r, _ := d.ctl.roomRow(id); return r })
	if sp.density == settledRow {
		sp.density = d.rowDensity(false)
	}
	// The group is the chat it grew out of, so the row keeps the chat's title.
	live.From(func() string { return cmp.Or(now().Title, room().Title, d.tx.RoomOpenTitle()) }, func(title string) {
		r := d.newRow(id, title, sp, now)
		r.room = room
		r.facts = live.Memo(func() rowFacts { return d.hiveFacts(now(), room()) })
		r.draw(nil)
	})
}

// hiveFacts is what the row of a hive says. The room speaks for its members, so
// it reads as one chat that works as long as any of them does.
func (d *pen) hiveFacts(sess *agentproto.Session, room RoomRow) rowFacts {
	f := rowFacts{
		rowAsks: rowAsks{pending: room.Waiting}, rowWork: rowWork{running: room.Busy, since: room.BusySinceMs}, rowPlace: placeOf(sess), help: room.Status,
		devices: d.ctl.h.SessionDevices(d.tx, *sess), engine: d.ctl.effectiveSessionEngine(*sess),
	}
	f.engineLabel = d.ctl.h.EngineDisplayLabel(d.tx, f.engine)
	return f
}

// hiveSays writes on the row of a hive.
func (r *chatRow) hiveSays() {
	side := float32(24)
	switch {
	case r.phone:
		side = 36
	case r.density == shortRow:
		side = 22
	}
	live.From(func() []agentproto.BotAvatar { return r.room().Looks }, func(looks []agentproto.BotAvatar) { kit.RenderHivePicture(looks, side) })
	if r.density == shortRow {
		live.From(r.facts, func(f rowFacts) {
			r.titleText(f)
			live.Show(func() bool { return !r.acts() }, func() { r.shortEnd(f) })
		})
		return
	}
	ui.Column().Style(takes, s.Height(s.Fill), s.Justify(s.Center), s.Gap(r.gap)).Children(func() {
		live.From(r.facts, func(f rowFacts) {
			r.titleLine(f)
			ui.Row().Style(wide, stays, s.Height(r.metaHigh), s.Margin(1, 0, 0, 0), middle, s.Gap(5), s.MinWidth(0)).Children(func() {
				tone := r.tones.Meta
				if f.pending > 0 {
					tone = kit.WaitingColor(r.t.Dark)
				}
				r.line(f.help, r.metaSize, kit.WeightRegular, tone).Style(takes, s.Y(-.75)).Tooltip(f.help)
				if f.pending > 0 {
					r.pendingBadge(f, 5, 3, 9)
				}
				r.agent(f)
			})
		})
	})
}

// hiveMenu is the menu of a room's row.
func (r *chatRow) hiveMenu() []kit.ActionSheetItem {
	ctl, tx, room := r.ctl, r.tx, r.room()
	leave := func(then func(string)) func() {
		return func() {
			ctl.h.SetCompactSidebarOpen(false)
			ctl.h.EnterPhoneThreadView()
			then(room.Key)
		}
	}
	trash := kit.AgentTrashIcon
	items := append([]kit.ActionSheetItem{{Label: tx.RoomOpenRoom(), Run: r.press}}, ctl.pinMenu(tx, *r.now())...)
	items = append(items, kit.ActionSheetItem{Separator: true})
	if room.State != agentproto.RoomStateEnded {
		items = append(items, kit.ActionSheetItem{Label: tx.RoomEnd(), Destructive: true, Run: leave(ctl.h.EndRoom)})
	}
	return append(items, kit.ActionSheetItem{Label: tx.RoomDelete(), Icon: &trash, Destructive: true, Run: leave(ctl.h.DeleteRoom)})
}
