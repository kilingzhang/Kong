package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// A room a bot opens for the person shows only in the bot's chat, as a card
// where the bot opened it (docs/specs/hive.md 7.6).

// botRoomOpened returns the room a bot's room_open step opened, and the title
// it gave it. A step that failed or still runs opened none.
func botRoomOpened(it *AgentRenderItem) (roomID, title string, ok bool) {
	if it == nil || it.Kind != "mcp_tool" || !it.Completed || it.Status == "failed" || it.Status == "declined" {
		return "", "", false
	}
	if name, kong := NormalizeControlMCPToolName(it.ToolServer, it.ToolName); !kong || name != agentproto.CtrlMCPToolRoomOpen {
		return "", "", false
	}
	roomID = jsonMapString(parseControlMCPJSONMap(controlMCPResult(it)), "room_id")
	title = jsonMapString(parseControlMCPJSONMap(it.Query), "title")
	return roomID, title, roomID != ""
}

// room draws the card of a room the bot opened.
func (b *botTurn) room(roomID, title string) {
	rc := b.rc
	key := kit.QualifyServerEntityID(kit.AgentSessionServerID(rc.Sess), roomID)
	b.lines = append(b.lines, botLine{kind: botLineCard, draw: func(c *ui.Context, _, _ bool) {
		b.a.Host.RenderBotRoomCard(c, BotRoomCardOpts{
			Theme: rc.T, Palette: rc.P, Tones: rc.Tones, Tx: rc.Tx, RoomKey: key, Title: title, FontSize: b.a.cardText(c),
		})
	}})
}

// botOpenedRoom reports a bot's room_open step that opened a room: the
// room's card stands for it. One that failed is a step like any other.
func botOpenedRoom(it *AgentRenderItem) bool {
	_, _, ok := botRoomOpened(it)
	return ok
}
