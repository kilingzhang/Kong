package room

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
)

// Every member has a character of its own (docs/specs/hive.md 7.2), so the
// person tells them apart at a glance. Which agent a member runs on stands in
// the member list.

// lookOf is the character of a member of a room.
func lookOf(e *agentchat.RoomEntry, id string) agentproto.BotAvatar {
	at := slices.IndexFunc(e.Members, func(m agentproto.RoomMember) bool { return m.ID == id })
	if at < 0 {
		return agentproto.BotAvatar{}
	}
	return allLooks(e)[at]
}

// allLooks are the characters of everybody who was ever in the room.
func allLooks(e *agentchat.RoomEntry) []agentproto.BotAvatar {
	names := make([]string, len(e.Members))
	for i, m := range e.Members {
		names[i] = m.Name
	}
	return kit.HiveLooks(e.NameSeed(), names)
}

// Looks are the characters of the members still in the room.
func Looks(e *agentchat.RoomEntry) []agentproto.BotAvatar {
	var out []agentproto.BotAvatar
	for i, look := range allLooks(e) {
		if !e.Members[i].Left {
			out = append(out, look)
		}
	}
	return out
}

// face is a member's character. Only one at the end of the chat moves.
func (v *view) face(c *ui.Context, m agentproto.RoomMember, size float32) {
	kit.RenderHiveFace(c, v.faceOf(m), size)
}

// faceOf is a member's character at rest.
func (v *view) faceOf(m agentproto.RoomMember) kit.BotFace {
	return kit.BotFace{BotAvatar: lookOf(v.e, m.ID), ID: v.e.ID + m.ID, Still: true}
}

// actingFace is a member's character acting out what it does.
func (v *view) actingFace(c *ui.Context, m agentproto.RoomMember, size float32, mood pixelart.BotMood, still bool) {
	face := v.faceOf(m)
	face.Mood, face.Still = mood, still
	kit.RenderHiveFace(c, face, size)
}

// kongFace is Kong's sign, for what no member said.
func (v *view) kongFace(c *ui.Context, size float32) {
	p := v.p
	ui.Box(c).Size(size, size).Radius(kit.BotPictureRadius(size)).Center().Background(p.Text.Alpha(.07)).Children(func() {
		kit.AgentCollabIcon.View(c, size/2, p.Muted)
	})
}
