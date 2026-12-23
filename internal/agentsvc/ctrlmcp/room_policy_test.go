//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"slices"
	"testing"

	"kong/internal/agentproto"
)

// TestRoomToolsReachWhoUsesThem checks docs/specs/hive.md 6: room_open for
// the person's chats outside rooms and for a bot's chat, room_say and
// room_read for members and the bot's chat, the rest for members only, all on
// the command line as `kong room <action>` and loaded without a tool search.
// Only a bot's room_open is checked before it runs.
func TestRoomToolsReachWhoUsesThem(t *testing.T) {
	root := &agentproto.Session{ID: "root"}
	member := &agentproto.Session{ID: "member", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember},
		Schedulers: agentproto.SessionSchedulers{Room: &agentproto.RoomBinding{RoomID: "room-1", MemberID: "m2"}}}
	opener := &agentproto.Session{ID: "opener", Schedulers: agentproto.SessionSchedulers{Room: &agentproto.RoomBinding{RoomID: "room-1", MemberID: "m1"}}}
	bot := &agentproto.Session{ID: "bot", BotID: "b1", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	botWork := &agentproto.Session{ID: "bot-work", BotID: "b1"}
	aside := &agentproto.Session{ID: "aside", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: "root"}}

	for _, c := range []struct {
		tool, action string
		risk         agentproto.CapabilityRisk
		gets         []*agentproto.Session
	}{
		{ToolRoomOpen, "open", agentproto.CapabilityRiskWrite, []*agentproto.Session{root, bot}},
		{ToolRoomInvite, "invite", agentproto.CapabilityRiskWrite, []*agentproto.Session{member, opener}},
		{ToolRoomSay, "say", agentproto.CapabilityRiskWrite, []*agentproto.Session{member, opener, bot}},
		{ToolRoomTask, "task", agentproto.CapabilityRiskWrite, []*agentproto.Session{member, opener}},
		{ToolRoomRead, "read", agentproto.CapabilityRiskRead, []*agentproto.Session{member, opener, bot}},
	} {
		decl, ok := builtInDeclByName(c.tool)
		if !ok {
			t.Fatalf("%s is not a built-in tool", c.tool)
		}
		if decl.Domain != "room" || decl.Action != c.action || !decl.CLIExposed || decl.Risk != c.risk || !json.Valid(decl.InputSchema) {
			t.Fatalf("decl = %+v", decl)
		}
		if startsSessions := c.tool == ToolRoomOpen || c.tool == ToolRoomInvite; decl.NoBotCheck == startsSessions {
			t.Errorf("%s NoBotCheck = %v", c.tool, decl.NoBotCheck)
		}
		if !slices.Contains(DirectToolNames(), c.tool) {
			t.Errorf("%s must be a direct tool: a member's brief tells it to use it straight away", c.tool)
		}
		for _, sess := range []*agentproto.Session{root, member, opener, bot, botWork, aside, nil} {
			want := slices.Contains(c.gets, sess)
			if got := decl.ExposeToModel(sess); got != want {
				id := "no session"
				if sess != nil {
					id = sess.ID
				}
				t.Errorf("%s offered to %s: %v, want %v", c.tool, id, got, want)
			}
		}
	}
}
