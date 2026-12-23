package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// A room a bot opens for the person shows only in the bot's chat, as a card
// where the bot opened it (docs/specs/hive.md 7.6).

// openedRoom is a room that a bot's room_open step opened.
type openedRoom struct {
	ID string
	// Host is the computer it is on when that is not the bot's.
	Host string
	// Title is the one the bot gave it.
	Title string
}

// botRoomOpened returns the room a bot's step opened. A step that failed or
// still runs opened none.
func botRoomOpened(it *AgentRenderItem) (openedRoom, bool) {
	if it == nil || it.Kind != "mcp_tool" || !it.Completed || it.Status == "failed" || it.Status == "declined" {
		return openedRoom{}, false
	}
	if name, kong := NormalizeControlMCPToolName(it.ToolServer, it.ToolName); !kong || name != agentproto.CtrlMCPToolRoomOpen {
		return openedRoom{}, false
	}
	result := parseControlMCPJSONMap(controlMCPResult(it))
	r := openedRoom{
		ID:    jsonMapString(result, "room_id"),
		Host:  jsonMapString(result, "room_host"),
		Title: jsonMapString(parseControlMCPJSONMap(it.Query), "title"),
	}
	return r, r.ID != ""
}

// room draws the card of a room the bot opened.
func (b *botTurn) room(r openedRoom) {
	rc := b.rc
	server := kit.AgentSessionServerID(rc.Sess)
	if r.Host != "" && b.a.gwMgr != nil {
		server = b.a.gwMgr.ServerIDForDevice(r.Host)
	}
	key := kit.QualifyServerEntityID(server, r.ID)
	b.lines = append(b.lines, botLine{kind: botLineCard, draw: func(c *ui.Context, _, _ bool) {
		b.a.Host.RenderBotRoomCard(c, BotRoomCardOpts{
			Theme: rc.T, Palette: rc.P, Tones: rc.Tones, Tx: rc.Tx, RoomKey: key, Title: r.Title, FontSize: b.a.cardText(c),
		})
	}})
}

// botOpenedRoom reports a bot's room_open step that opened a room: the
// room's card stands for it. One that failed is a step like any other.
func botOpenedRoom(it *AgentRenderItem) bool {
	_, ok := botRoomOpened(it)
	return ok
}
