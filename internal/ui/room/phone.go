package room

import (
	"strconv"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The phone's header stands in for a room's bar (docs/specs/hive.md 7.2): its
// title line says how the room is, and its menu holds the room's actions.

// PhoneStatus is a room's state and progress, under its title.
func (ctrl *Controller) PhoneStatus(roomKey string, tx locales.Messages) string {
	e, ok := ctrl.host.Rooms().Room(roomKey)
	if !ok {
		return ""
	}
	if e.Starting {
		return tx.RoomStartCalling()
	}
	status := stateLabel(tx, e.State)
	if n := len(e.Tasks); n > 0 {
		status += " · " + tx.RoomTasksProgressFmt(strconv.Itoa(e.DoneCount()), strconv.Itoa(n))
	}
	return status
}

// ShowDetails opens the details of the room a block's pane shows.
func (ctrl *Controller) ShowDetails(blockID, roomKey string) {
	ctrl.pane(blockID, roomKey).shown.details = true
}

// PhoneActions are the room's own actions, for the header's menu: those at its
// top, and at its end those that end or delete the room.
func (ctrl *Controller) PhoneActions(blockID, roomKey string, tx locales.Messages) (items, last []kit.ActionSheetItem) {
	e, ok := ctrl.host.Rooms().Room(roomKey)
	if !ok || e.Starting {
		return nil, nil
	}
	st := ctrl.pane(blockID, roomKey)
	if e.Live() {
		label, icon, act := tx.RoomPause(), kit.PauseIcon, ctrl.host.Rooms().Pause
		if e.State == agentproto.RoomStatePaused {
			label, icon, act = tx.RoomGoOn(), kit.PlayIcon, ctrl.host.Rooms().Resume
		}
		items = append(items, kit.ActionSheetItem{Label: label, Icon: &icon, Run: func() {
			act(e.Key, func(err error) { ctrl.fail(tx, err) })
		}})
	}
	details, chat := kit.AgentCollabIcon, kit.AgentSideChatIcon
	items = append(items, kit.ActionSheetItem{Label: tx.RoomDetails(), Icon: &details, Run: func() { st.shown.details = true }})
	if home := e.Home; home != "" {
		items = append(items, kit.ActionSheetItem{Label: tx.RoomOpenFullChat(), Icon: &chat, Run: func() { ctrl.host.OpenSession(home) }})
	}
	return items, removals(tx, e, st)
}
