package room

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (v *view) face(m agentproto.RoomMember, size float32) {
	live.From(func() kit.BotFace { return v.faceOf(m) }, func(f kit.BotFace) { kit.RenderHiveFace(f, size) })
}

// faceOf is a member's character at rest.
func (v *view) faceOf(m agentproto.RoomMember) kit.BotFace {
	return kit.BotFace{BotAvatar: lookOf(v.e(), m.ID), ID: v.e().ID + m.ID, Still: true}
}

// kongFace is Kong's sign, for what no member said.
func (v *view) kongFace(size float32) {
	p := v.p
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(kit.BotPictureRadius(size)), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Text.Alpha(.07))).Children(func() {
		kit.AgentCollabIcon.View(size/2, p.Muted)
	})
}
